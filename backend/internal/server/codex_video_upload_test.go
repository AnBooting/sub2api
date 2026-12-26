//go:build unit

package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

// videoUploadUpstream 与真实的 HTTP 客户端一样：请求体由另一个 goroutine 读取，取消时立即返回。
type videoUploadUpstream struct {
	received atomic.Int64
	finished atomic.Int32
	aborted  atomic.Int32
	mu       sync.Mutex
	digest   string
}

func (u *videoUploadUpstream) DoWithTLS(req *http.Request, proxy string, id int64, n int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return u.Do(req, proxy, id, n)
}

func (u *videoUploadUpstream) Do(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	reply := func(status int, body string) (*http.Response, error) {
		return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
	}
	switch {
	case strings.HasSuffix(req.URL.Path, "/files"):
		return reply(200, `{"file_id":"file_00000001","upload_url":"https://a.blob.core.windows.net/up?sig=canary-signature"}`)
	case strings.HasSuffix(req.URL.Path, "/uploaded"):
		u.finished.Add(1)
		return reply(200, `{"status":"success"}`)
	}
	done := make(chan error, 1)
	go func() {
		sum, buffer := sha256.New(), make([]byte, 64<<10)
		for {
			n, err := req.Body.Read(buffer)
			u.received.Add(int64(n))
			_, _ = sum.Write(buffer[:n])
			if err == nil {
				continue
			}
			if errors.Is(err, io.EOF) {
				err = nil
			}
			u.mu.Lock()
			u.digest = hex.EncodeToString(sum.Sum(nil))
			u.mu.Unlock()
			done <- err
			return
		}
	}()
	select {
	case <-req.Context().Done():
		u.aborted.Add(1)
		return nil, req.Context().Err()
	case err := <-done:
		if err != nil {
			u.aborted.Add(1)
			return nil, err
		}
		return reply(201, "")
	}
}

type videoUploadSettings struct {
	service.SettingRepository
	values map[string]string
}

func (r videoUploadSettings) GetValue(_ context.Context, key string) (string, error) {
	if value, ok := r.values[key]; ok {
		return value, nil
	}
	return "", service.ErrSettingNotFound
}

type videoUploadAccounts struct{ service.AccountRepository }

func (videoUploadAccounts) GetByID(_ context.Context, id int64) (*service.Account, error) {
	return &service.Account{ID: id, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Status: service.StatusActive, Schedulable: true,
		Credentials: map[string]any{"access_token": "canary-upstream-token", "chatgpt_account_id": "canary-account"}}, nil
}

type videoUploadKeys struct {
	service.APIKeyRepository
	key *service.APIKey
}

// GetByID 与生产一致：不带用户获准使用的专属分组，只有鉴权用的 GetByKeyForAuth 才有。
func (r videoUploadKeys) GetByID(context.Context, int64) (*service.APIKey, error) {
	key, user := *r.key, *r.key.User
	user.AllowedGroups, key.User = nil, &user
	return &key, nil
}

func (r videoUploadKeys) GetByKeyForAuth(context.Context, string) (*service.APIKey, error) {
	return r.key, nil
}

type videoUploadServer struct {
	addr     string
	upstream *videoUploadUpstream
	settings *service.SettingService
	key      *service.APIKey
	redis    *miniredis.Miniredis
	handler  http.Handler
	tokens   int
}

func newVideoUploadServer(t *testing.T, overrides string) *videoUploadServer {
	t.Helper()
	gin.SetMode(gin.TestMode)
	cfg := ingressTestConfig()
	cfg.Gateway.RequestBodyReadTimeoutSeconds = 120
	cfg.Gateway.DownstreamWriteTimeoutSeconds = 120
	cfg.Server.H2C = config.H2CConfig{Enabled: true, MaxConcurrentStreams: 25, IdleTimeout: 30, MaxReadFrameSize: 64 << 10, MaxUploadBufferPerConnection: 1 << 20, MaxUploadBufferPerStream: 256 << 10}
	s := &videoUploadServer{upstream: &videoUploadUpstream{}, redis: miniredis.RunT(t),
		key: &service.APIKey{ID: 8, UserID: 7, Key: "sk-video-upload-test", Status: service.StatusActive, User: &service.User{ID: 7, Status: service.StatusActive}}}
	s.settings = service.NewSettingService(videoUploadSettings{values: map[string]string{
		service.SettingKeyCodexVideoViewSettings: overrides, service.SettingKeyAPIBaseURL: "https://gw.example",
	}}, cfg)
	client := redis.NewClient(&redis.Options{Addr: s.redis.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	gateway := service.NewOpenAIGatewayService(videoUploadAccounts{}, nil, nil, nil, nil, nil, repository.NewGatewayCache(client), cfg, nil, nil, nil, nil, nil,
		s.upstream, nil, nil, nil, nil, nil, nil, s.settings, nil)
	h := handler.NewOpenAIGatewayHandler(gateway, nil, nil, service.NewAPIKeyService(videoUploadKeys{key: s.key}, nil, nil, nil, nil, nil, cfg), nil, nil, nil, nil, cfg)
	r := gin.New()
	r.Use(middleware.RequestLogger(), middleware.Logger())
	r.GET(service.CodexVideoUploadPath, h.CodexVideoUpload)
	r.PUT(service.CodexVideoUploadPath, h.CodexVideoUpload)
	r.NoRoute(func(c *gin.Context) {
		if _, err := io.Copy(io.Discard, c.Request.Body); err != nil {
			c.Status(http.StatusRequestEntityTooLarge)
		}
	})
	srv := ProvideHTTPServer(cfg, r)
	addr, stop := serveIngressTestServer(t, srv)
	t.Cleanup(stop)
	s.addr, s.handler = addr, srv.Handler
	return s
}

const videoUploadOn = `{"enabled":true,"direct_upload_enabled":true,"direct_max_bytes":536870912,"direct_max_bytes_per_second":10737418240}`

func (s *videoUploadServer) token(t *testing.T) string {
	t.Helper()
	s.tokens++
	token := fmt.Sprintf("%043d", s.tokens)
	digest := sha256.Sum256([]byte(token))
	require.NoError(t, s.redis.Set("codex_video_upload:"+hex.EncodeToString(digest[:]), `{"user":7,"key":8,"account":1,"model":"m","max":536870912}`))
	return token
}

// videoUploadBody 生成任意大小的 MP4，不在内存中保存。
func videoUploadBody(size int64) io.Reader {
	head := []byte("\x00\x00\x00\x10ftypisom0000\x00\x00\x00\x00mdat")
	return io.LimitReader(io.MultiReader(bytes.NewReader(head), videoUploadFill{}), size)
}

type videoUploadFill struct{}

func (videoUploadFill) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = byte(i)
	}
	return len(p), nil
}

func (s *videoUploadServer) put(t *testing.T, client *http.Client, method, path, token, digest string, body io.Reader, size int64) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, "http://"+s.addr+path, body)
	require.NoError(t, err)
	req.ContentLength = size
	req.Header.Set(service.CodexVideoUploadTokenHeader, token)
	req.Header.Set(service.CodexVideoUploadDigestHeader, digest)
	resp, err := client.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

func videoUploadClient(h2c bool) *http.Client {
	transport := &http.Transport{ExpectContinueTimeout: time.Second}
	if h2c {
		transport.Protocols = new(http.Protocols)
		transport.Protocols.SetUnencryptedHTTP2(true)
	}
	return &http.Client{Transport: transport, Timeout: time.Minute}
}

type videoUploadLogs struct {
	mu  sync.Mutex
	all strings.Builder
}

func (l *videoUploadLogs) WriteLogEvent(event *logger.LogEvent) {
	l.mu.Lock()
	defer l.mu.Unlock()
	fmt.Fprintf(&l.all, "%+v\n", *event)
}

// 全局请求体上限只有 1 KiB，直传 256 MiB 仍然成功，且堆内存不随文件增长。
func TestCodexVideoUploadStreamsThroughHTTPServer(t *testing.T) {
	const size = 256 << 20
	require.NoError(t, logger.Init(logger.InitOptions{Level: "debug", Format: "json", ServiceName: "test", Output: logger.OutputOptions{ToStdout: true}}))
	sum := sha256.New()
	_, _ = io.Copy(sum, videoUploadBody(size))
	digest := hex.EncodeToString(sum.Sum(nil))
	for _, h2c := range []bool{false, true} {
		t.Run(fmt.Sprintf("h2c=%t", h2c), func(t *testing.T) {
			logs := &videoUploadLogs{}
			logger.SetSink(logs)
			defer logger.SetSink(nil)
			s, client := newVideoUploadServer(t, videoUploadOn), videoUploadClient(h2c)
			token := s.token(t)
			status, body := s.put(t, client, http.MethodGet, service.CodexVideoUploadPath, token, "", nil, 0)
			require.Equal(t, 200, status)
			require.JSONEq(t, `{"video_view_upload":"ready"}`, body)

			runtime.GC()
			var before runtime.MemStats
			runtime.ReadMemStats(&before)
			stop, peak := make(chan struct{}), make(chan uint64, 1)
			go func() {
				highest := uint64(0)
				for {
					var now runtime.MemStats
					runtime.ReadMemStats(&now)
					highest = max(highest, now.HeapAlloc)
					select {
					case <-stop:
						peak <- highest
						return
					case <-time.After(5 * time.Millisecond):
					}
				}
			}()
			status, body = s.put(t, client, http.MethodPut, service.CodexVideoUploadPath, token, digest, videoUploadBody(size), size)
			close(stop)
			grown := int64(<-peak) - int64(before.HeapAlloc)
			require.Equal(t, 200, status, body)
			require.JSONEq(t, `{"video_view_sha256":"`+digest+`"}`, body)
			require.Equal(t, digest, s.upstream.digest)
			require.Equal(t, int64(size), s.upstream.received.Load())
			require.Less(t, grown, int64(32<<20), "堆内存增长")
			t.Logf("peak heap growth %d KiB", grown>>10)
			require.True(t, s.redis.Exists("codex_video_file:7:1:"+digest))
			require.Equal(t, 24*time.Hour, s.redis.TTL("codex_video_file:7:1:"+digest))

			status, body = s.put(t, client, http.MethodPut, service.CodexVideoUploadPath, token, digest, videoUploadBody(size), size)
			require.Equal(t, http.StatusGone, status, body)
			require.Contains(t, logs.all.String(), service.CodexVideoUploadPath, "访问日志有这个请求")
			for _, secret := range []string{token, "canary", "file_0000", "ftyp"} {
				require.NotContains(t, logs.all.String(), secret)
			}
		})
	}
}

// 只有这条路径的 PUT 放宽了上限；关闭时与没有这条路由时相同，也不读取请求体。
func TestCodexVideoUploadLeavesOtherRoutesLimited(t *testing.T) {
	s := newVideoUploadServer(t, videoUploadOn)
	for _, target := range [][2]string{{"POST", service.CodexVideoUploadPath}, {"PUT", service.CodexVideoUploadPath + "/x"}, {"PUT", "/v1/responses"}, {"PUT", "/v1//codex-video-uploads"}} {
		rec := httptest.NewRecorder()
		s.handler.ServeHTTP(rec, httptest.NewRequest(target[0], target[1], strings.NewReader(strings.Repeat("x", 1025))))
		require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code, target)
	}
	s.key.Status = service.StatusDisabled
	status, body := s.put(t, videoUploadClient(false), http.MethodPut, service.CodexVideoUploadPath, s.token(t), strings.Repeat("0", 64), videoUploadBody(5000), 5000)
	require.Equal(t, http.StatusForbidden, status, body)

	for _, overrides := range []string{``, `{"enabled":true}`, `{"direct_upload_enabled":true}`} {
		off := newVideoUploadServer(t, overrides)
		for _, method := range []string{"GET", "PUT"} {
			status, body := off.put(t, videoUploadClient(false), method, service.CodexVideoUploadPath, off.token(t), "", strings.NewReader("x"), 1)
			require.Equal(t, 404, status)
			require.Equal(t, "404 page not found", body)
		}
	}
}

// 真实连接上的中断与停滞：上游上传被取消，名额释放，处理函数不会卡在读取请求体上。
func TestCodexVideoUploadDisconnectAndStall(t *testing.T) {
	for _, stall := range []bool{false, true} {
		t.Run(fmt.Sprintf("stall=%t", stall), func(t *testing.T) {
			s := newVideoUploadServer(t, `{"enabled":true,"direct_upload_enabled":true,"direct_stall_timeout_seconds":5}`)
			conn, err := net.Dial("tcp", s.addr)
			require.NoError(t, err)
			defer func() { _ = conn.Close() }()
			_, err = fmt.Fprintf(conn, "PUT %s HTTP/1.1\r\nHost: x\r\n%s: %s\r\n%s: %s\r\nContent-Length: 10000000\r\n\r\n", service.CodexVideoUploadPath,
				service.CodexVideoUploadTokenHeader, s.token(t), service.CodexVideoUploadDigestHeader, strings.Repeat("0", 64))
			require.NoError(t, err)
			_, err = io.Copy(conn, videoUploadBody(1<<20))
			require.NoError(t, err)
			require.Eventually(t, func() bool { return s.upstream.received.Load() == 1<<20 }, 5*time.Second, 5*time.Millisecond)
			require.Equal(t, int64(1), s.settings.CodexVideoViewLoad().DirectInProgress)
			if !stall {
				require.NoError(t, conn.Close())
			} else {
				started := time.Now()
				_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
				answer, err := io.ReadAll(conn)
				require.False(t, errors.Is(err, os.ErrDeadlineExceeded), "服务器关闭了连接")
				require.Contains(t, string(answer), "408 Request Timeout")
				require.Contains(t, string(answer), "stalled for 5 seconds")
				require.InDelta(t, 5, time.Since(started).Seconds(), 2)
			}
			require.Eventually(t, func() bool { return s.settings.CodexVideoViewLoad().DirectInProgress == 0 }, 3*time.Second, 5*time.Millisecond)
			require.Equal(t, int32(1), s.upstream.aborted.Load())
			require.Zero(t, s.upstream.finished.Load())
			require.Equal(t, int64(1), s.settings.CodexVideoViewLoad().DirectFailures)
		})
	}
}

// 上传时重新按 API Key 鉴权的规则检查签发许可的 Key。
func TestCodexVideoUploadRechecksKey(t *testing.T) {
	group := func(edit func(*service.Group)) func(*service.APIKey) {
		return func(k *service.APIKey) {
			id := int64(5)
			k.GroupID, k.Group = &id, &service.Group{ID: id, Platform: service.PlatformOpenAI, Status: service.StatusActive, Hydrated: true}
			edit(k.Group)
		}
	}
	past := time.Now().Add(-time.Minute)
	for name, tc := range map[string]struct {
		edit func(*service.APIKey)
		want int
	}{
		"ok":                {func(*service.APIKey) {}, 200},
		"other user":        {func(k *service.APIKey) { k.UserID, k.User.ID = 9, 9 }, 403},
		"expired":           {func(k *service.APIKey) { k.ExpiresAt = &past }, 403},
		"key disabled":      {func(k *service.APIKey) { k.Status = service.StatusDisabled }, 403},
		"user disabled":     {func(k *service.APIKey) { k.User.Status = service.StatusDisabled }, 403},
		"ip not in list":    {func(k *service.APIKey) { k.IPWhitelist = []string{"10.0.0.0/8"} }, 403},
		"ip in list":        {func(k *service.APIKey) { k.IPWhitelist = []string{"127.0.0.0/8"} }, 200},
		"ip blocked":        {func(k *service.APIKey) { k.IPBlacklist = []string{"127.0.0.1"} }, 403},
		"group ok":          {group(func(*service.Group) {}), 200},
		"group disabled":    {group(func(g *service.Group) { g.Status = service.StatusDisabled }), 403},
		"group not granted": {group(func(g *service.Group) { g.IsExclusive = true }), 403},
		"group granted": {func(k *service.APIKey) {
			group(func(g *service.Group) { g.IsExclusive = true })(k)
			k.User.AllowedGroups = []int64{5}
		}, 200},
		"no balance or quota left": {func(k *service.APIKey) { k.User.Balance, k.Quota, k.QuotaUsed = 0, 1, 2 }, 200},
	} {
		t.Run(name, func(t *testing.T) {
			s := newVideoUploadServer(t, videoUploadOn)
			tc.edit(s.key)
			sum := sha256.New()
			_, _ = io.Copy(sum, videoUploadBody(5000))
			status, body := s.put(t, videoUploadClient(false), http.MethodPut, service.CodexVideoUploadPath, s.token(t), hex.EncodeToString(sum.Sum(nil)), videoUploadBody(5000), 5000)
			require.Equal(t, tc.want, status, body)
			if tc.want == 403 {
				require.Contains(t, body, "no longer valid")
				require.Zero(t, s.upstream.received.Load(), "没有联系上游")
			}
		})
	}
}

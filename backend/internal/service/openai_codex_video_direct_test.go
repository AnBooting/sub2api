//go:build unit

package service

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// 直传许可与文件映射放在同一个缓存桩里，多个实例共用。
func (f *videoTestFileCache) SetCodexVideoUpload(_ context.Context, digest, permit string, ttl time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.permitErr != nil {
		return f.permitErr
	}
	f.permits[digest], f.permitTTL = permit, ttl
	return nil
}

func (f *videoTestFileCache) GetCodexVideoUpload(_ context.Context, digest string, take bool) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	permit := f.permits[digest]
	if take {
		delete(f.permits, digest)
	}
	return permit, f.permitErr
}

type directTestAccounts struct {
	AccountRepository
	accounts map[int64]*Account
}

func (r directTestAccounts) GetByID(_ context.Context, id int64) (*Account, error) {
	if account := r.accounts[id]; account != nil {
		return account, nil
	}
	return nil, ErrAccountNotFound
}

type directTestEnv struct {
	*videoTestEnv
	repo     *codexVideoSettingRepo
	accounts map[int64]*Account
}

func newDirectTestEnv(t *testing.T, changes string) *directTestEnv {
	d := &directTestEnv{videoTestEnv: newVideoTestEnv(t), accounts: map[int64]*Account{1: videoTestOAuthAccount(1), 2: videoTestOAuthAccount(2)}}
	d.cache.permits = map[string]string{}
	d.repo = &codexVideoSettingRepo{gatewayTTLSettingRepo: gatewayTTLSettingRepo{data: map[string]string{SettingKeyAPIBaseURL: "https://gw.example/v1/"}}}
	d.instance()
	require.NoError(t, d.svc.settingService.UpdateCodexVideoViewSettings(context.Background(), codexVideoChanges(t, `{"inline_max_bytes":100,"direct_upload_enabled":true}`)))
	if changes != "" {
		require.NoError(t, d.svc.settingService.UpdateCodexVideoViewSettings(context.Background(), codexVideoChanges(t, changes)))
	}
	return d
}

// instance 换到一个新的网关实例：进程内状态全部清空，Redis 与数据库保留。
func (d *directTestEnv) instance() {
	d.restart()
	d.svc.settingService = NewSettingService(d.repo, d.cfg)
	d.svc.accountRepo = directTestAccounts{accounts: d.accounts}
}

var directTokenPattern = regexp.MustCompile(`"token":"([A-Za-z0-9_-]{43})"`)

// offer 让模型调用一次 video_view，返回脚本与其中的令牌。
func (d *directTestEnv) offer(callID string, opts videoTestSend) (script, token string) {
	d.t.Helper()
	d.backend.respond = func([]byte) *http.Response { return videoTestStream(videoTestCall(callID, `{"path":"big.mp4"}`)) }
	defer func() { d.backend.respond = nil }()
	rec, _, err := d.send(videoTestBody(), opts)
	require.NoError(d.t, err)
	script = gjson.Get(execCalls(rec)[0], "input").String()
	match := directTokenPattern.FindStringSubmatch(script)
	require.NotNil(d.t, match, script)
	completed := rec.Body.String()[strings.Index(rec.Body.String(), "event: response.completed"):]
	require.Contains(d.t, completed, match[1], "同一调用在流中各处使用同一个令牌")
	return script, match[1]
}

func directUpload(token string, video []byte) CodexVideoUpload {
	return CodexVideoUpload{Token: token, Digest: videoTestDigest(video), Size: int64(len(video)), Body: bytes.NewReader(video), Unblock: func() {},
		Authorize: func(context.Context, int64, int64) bool { return true }}
}

func (d *directTestEnv) execItem(callID, script string) string {
	raw, err := json.Marshal(map[string]any{"type": "custom_tool_call", "id": "ctc_" + callID, "call_id": callID, "name": "exec", "status": "completed", "input": script})
	require.NoError(d.t, err)
	return string(raw)
}

func (d *directTestEnv) finished() int {
	return len(d.backend.find(func(r videoTestRequest) bool { return strings.HasSuffix(r.url, "/uploaded") }))
}

func requireUploadError(t *testing.T, err error, status int, text string) {
	t.Helper()
	var uploadErr *CodexVideoUploadError
	require.ErrorAs(t, err, &uploadErr)
	require.Equal(t, status, uploadErr.Status, uploadErr.Message)
	require.Contains(t, uploadErr.Message, text)
	require.NotContains(t, uploadErr.Message, "file_0")
	require.NotContains(t, uploadErr.Message, "://")
}

func TestCodexVideoDirectFlow(t *testing.T) {
	sink, restoreLogs := captureStructuredLog(t)
	defer restoreLogs()
	ctx := context.Background()
	d := newDirectTestEnv(t, "")
	video := append(videoTestMP4("direct"), make([]byte, 300<<10)...)
	script, token := d.offer("call_1", videoTestSend{user: 77})
	require.Contains(t, d.backend.lastInference(t).Get("input.0.tools.0.tools.2.description").String(), "Larger files up to 100 MiB")
	require.Contains(t, script, `"url":"https://gw.example/v1/codex-video-uploads"`)
	for _, secret := range []string{videoTestToken, videoTestAccount, "blob.core", "sk-"} {
		require.NotContains(t, script, secret)
	}
	require.Equal(t, map[string]string{codexVideoTokenDigest(token): `{"user":77,"key":177,"account":1,"model":"` + videoTestModel + `","max":104857600}`}, d.cache.permits)
	require.Equal(t, 10*time.Minute, d.cache.permitTTL)

	// 上传落在另一个实例；第三个实例处理之后的请求。
	d.instance()
	require.NoError(t, d.svc.CheckCodexVideoUpload(ctx, token))
	upload := directUpload(token, video)
	upload.Authorize = func(_ context.Context, user, key int64) bool { return user == 77 && key == 177 }
	require.NoError(t, d.svc.ReceiveCodexVideoUpload(ctx, upload))
	require.Equal(t, video, d.backend.files["file_00000001"])
	require.Equal(t, map[string]string{"77:1:" + videoTestDigest(video): fmt.Sprintf(`{"id":"file_00000001","size":%d,"duration":8,"unread":true}`, len(video))}, d.cache.files)
	load := d.svc.codexVideoState().load()
	require.Equal(t, [5]int64{0, 0, 1, int64(len(video)), 0}, [5]int64{load.DirectInProgress, load.DirectWaiting, load.DirectUploads, load.DirectBytes, load.DirectFailures})
	put := d.backend.find(func(r videoTestRequest) bool { return r.method == http.MethodPut })[0]
	require.Empty(t, put.header.Get("Authorization"))
	require.True(t, put.redirectsDisabled)

	d.instance()
	digest := videoTestDigest(video)
	body := videoTestBody(d.execItem("call_1", script), videoTestMarker("call_1", digest))
	for range 2 { // 重放
		_, _, err := d.send(body, videoTestSend{user: 77})
		require.NoError(t, err)
		sent := d.backend.lastInference(t)
		require.Contains(t, videoOutputs(t, d.videoTestEnv)[`{"path":"big.mp4"}`], "QVVESU8=")
		for _, hidden := range []string{token, CodexVideoUploadPath, "file_0000", digest, codexVideoMarker} {
			require.NotContains(t, sent.Raw, hidden)
		}
	}
	require.Contains(t, offeredKnown(t, d.videoTestEnv, body, videoTestSend{user: 77}), digest, "再次查看时脚本只回传摘要")
	require.Equal(t, 1, d.backend.uploads())

	// 其他用户、其他账号用同一摘要都取不到这个文件。
	for _, opts := range []videoTestSend{{user: 78}, {user: 77, account: d.accounts[2]}} {
		_, _, err := d.send(body, opts)
		require.NoError(t, err)
		require.Contains(t, videoOutputs(t, d.videoTestEnv)[`{"path":"big.mp4"}`], "Call video_view again")
	}
	require.True(t, sink.contains("openai.codex_video_direct_upload"))
	require.False(t, sink.contains(token), "日志不记录令牌")
	require.False(t, sink.contains("file_00000001"))
}

func TestCodexVideoDirectPermitIsSingleUse(t *testing.T) {
	ctx := context.Background()
	d := newDirectTestEnv(t, "")
	video := videoTestMP4("once")
	_, token := d.offer("call_1", videoTestSend{})
	require.NoError(t, d.svc.ReceiveCodexVideoUpload(ctx, directUpload(token, video)))
	requireUploadError(t, d.svc.ReceiveCodexVideoUpload(ctx, directUpload(token, video)), 410, "already used")
	requireUploadError(t, d.svc.CheckCodexVideoUpload(ctx, token), 410, "expired")
	for _, bad := range []string{"", "x", strings.Repeat("A", 43), token + "\n"} {
		requireUploadError(t, d.svc.ReceiveCodexVideoUpload(ctx, directUpload(bad, video)), 410, "expired")
	}
	require.Equal(t, int64(6), d.svc.codexVideoState().load().Rejections["upload_url_ttl_seconds"])

	// 两个请求同时使用一个令牌，只有一个成功。
	_, token = d.offer("call_2", videoTestSend{})
	var wins atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if d.svc.ReceiveCodexVideoUpload(ctx, directUpload(token, video)) == nil {
				wins.Add(1)
			}
		})
	}
	wg.Wait()
	require.Equal(t, int32(1), wins.Load())
	require.Equal(t, 2, d.backend.uploads())

	// 上传之前 Key 被停用、账号被停用。
	_, token = d.offer("call_3", videoTestSend{})
	revoked := directUpload(token, video)
	revoked.Authorize = func(context.Context, int64, int64) bool { return false }
	requireUploadError(t, d.svc.ReceiveCodexVideoUpload(ctx, revoked), 403, "no longer valid")
	_, token = d.offer("call_4", videoTestSend{})
	d.accounts[1].Status = StatusDisabled
	requireUploadError(t, d.svc.ReceiveCodexVideoUpload(ctx, directUpload(token, video)), 409, "no longer available")
	require.Equal(t, 2, d.backend.uploads())
}

func TestCodexVideoDirectRejectsWrongContent(t *testing.T) {
	video := append(videoTestMP4("wrong"), make([]byte, 100<<10)...)
	changed := bytes.Clone(video)
	changed[len(changed)-1]++
	for name, tc := range map[string]struct {
		edit   func(*CodexVideoUpload)
		status int
		text   string
		unused bool // 许可没有用掉
	}{
		"changed":    {func(u *CodexVideoUpload) { u.Body = bytes.NewReader(changed) }, 400, "does not match its SHA-256", false},
		"short":      {func(u *CodexVideoUpload) { u.Body = bytes.NewReader(video[:50<<10]) }, 400, "before the whole file arrived", false},
		"wrong size": {func(u *CodexVideoUpload) { u.Size-- }, 400, "does not match its SHA-256", false},
		"no size":    {func(u *CodexVideoUpload) { u.Size = -1 }, 411, "size", true},
		"too large":  {func(u *CodexVideoUpload) { u.Size = 200<<10 + 1 }, 413, "the current limit is 204800 bytes", true},
		"no digest":  {func(u *CodexVideoUpload) { u.Digest = "" }, 400, "SHA-256", true},
		"not a video": {func(u *CodexVideoUpload) {
			*u = directUpload(u.Token, []byte(strings.Repeat("root:x:0:0\n", 300)))
		}, 400, "not a recognized video", false},
	} {
		t.Run(name, func(t *testing.T) {
			d := newDirectTestEnv(t, `{"direct_max_bytes":204800}`)
			_, token := d.offer("call_1", videoTestSend{})
			upload := directUpload(token, video)
			tc.edit(&upload)
			requireUploadError(t, d.svc.ReceiveCodexVideoUpload(context.Background(), upload), tc.status, tc.text)
			require.Empty(t, d.cache.files, "没有登记")
			require.Zero(t, d.finished(), "没有向后端确认上传")
			require.Empty(t, d.backend.files, "上游没有收到完整的文件")
			require.Equal(t, tc.unused, len(d.cache.permits) == 1)
			if name == "not a video" {
				require.Len(t, d.backend.requests, 1, "只有推理请求，没有联系上传接口")
			}
			inProgress, _ := d.svc.codexVideoState().direct.counts()
			require.Zero(t, inProgress)
		})
	}
}

// directSlowBody 先给出一段内容，之后阻塞到 Unblock。
type directSlowBody struct {
	io.Reader
	entered chan struct{}
	stop    chan struct{}
	once    sync.Once
}

func newDirectSlowBody(head []byte) *directSlowBody {
	return &directSlowBody{Reader: bytes.NewReader(head), entered: make(chan struct{}), stop: make(chan struct{})}
}

func (b *directSlowBody) Read(p []byte) (int, error) {
	if n, err := b.Reader.Read(p); err == nil {
		return n, nil
	}
	b.once.Do(func() { close(b.entered) })
	<-b.stop
	return 0, os.ErrDeadlineExceeded
}

func (d *directTestEnv) slowUpload(ctx context.Context, token string, video []byte) (*directSlowBody, <-chan error) {
	upload := directUpload(token, video)
	body := newDirectSlowBody(video[:len(video)/2])
	upload.Body, upload.Unblock = body, sync.OnceFunc(func() { close(body.stop) })
	done := make(chan error, 1)
	go func() { done <- d.svc.ReceiveCodexVideoUpload(ctx, upload) }()
	return body, done
}

func TestCodexVideoDirectAbortsReleaseEverything(t *testing.T) {
	video := append(videoTestMP4("abort"), make([]byte, 200<<10)...)
	for name, tc := range map[string]struct {
		disconnect bool
		edit       func(*videoTestEnv)
		limit      string
	}{
		"client disconnects": {disconnect: true},
		"stall":              {limit: "direct_stall_timeout_seconds"},
		"total time":         {limit: "direct_upload_timeout_seconds"},
	} {
		t.Run(name, func(t *testing.T) {
			d := newDirectTestEnv(t, "")
			_, token := d.offer("call_1", videoTestSend{})
			// 管理接口的下限是 5 秒与 60 秒，测试直接写入更短的值。
			settings := d.svc.codexVideoSettings(context.Background())
			switch tc.limit {
			case "direct_stall_timeout_seconds":
				settings.DirectStallTimeoutSeconds = 1
			case "direct_upload_timeout_seconds":
				settings.DirectUploadTimeoutSeconds = 1
			}
			d.svc.settingService.codexVideoSettingsCache.Store(&cachedCodexVideoSettings{settings: settings, expiresAt: time.Now().Add(time.Hour)})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			body, done := d.slowUpload(ctx, token, video)
			<-body.entered
			require.Equal(t, int64(1), d.svc.codexVideoState().load().DirectInProgress)
			if tc.disconnect {
				cancel()
			}
			select {
			case err := <-done:
				if tc.disconnect {
					require.ErrorIs(t, err, context.Canceled)
				} else {
					requireUploadError(t, err, 408, "1 seconds")
				}
			case <-time.After(5 * time.Second):
				t.Fatal("上传没有中止")
			}
			<-body.stop // 阻塞的读取被解除
			load := d.svc.codexVideoState().load()
			require.Zero(t, load.DirectInProgress)
			require.Equal(t, int64(1), load.DirectFailures)
			if tc.limit != "" {
				require.Equal(t, int64(1), load.Rejections[tc.limit])
			}
			require.Empty(t, d.backend.files)
			require.Empty(t, d.cache.files)
			require.Zero(t, d.finished())
		})
	}
}

// 每个周期都有少量数据，但达不到 64 KiB，仍视为停滞。
func TestCodexVideoDirectTricklingClientIsStalled(t *testing.T) {
	d := newDirectTestEnv(t, "")
	settings := d.svc.codexVideoSettings(context.Background())
	settings.DirectStallTimeoutSeconds = 1
	d.svc.settingService.codexVideoSettingsCache.Store(&cachedCodexVideoSettings{settings: settings, expiresAt: time.Now().Add(time.Hour)})
	_, token := d.offer("call_1", videoTestSend{})
	video := append(videoTestMP4("slow"), make([]byte, 200<<10)...)
	upload := directUpload(token, video)
	reader, writer := io.Pipe()
	upload.Body, upload.Unblock = reader, func() { _ = reader.CloseWithError(os.ErrDeadlineExceeded) }
	go func() {
		for i := 0; ; i += 1000 {
			if _, err := writer.Write(video[i : i+1000]); err != nil {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
	}()
	started := time.Now()
	requireUploadError(t, d.svc.ReceiveCodexVideoUpload(context.Background(), upload), 408, "stalled")
	require.Less(t, time.Since(started), 3*time.Second)
}

func TestCodexVideoDirectConcurrency(t *testing.T) {
	wait := codexVideoSlotWait
	codexVideoSlotWait = 50 * time.Millisecond
	t.Cleanup(func() { codexVideoSlotWait = wait })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d := newDirectTestEnv(t, `{"direct_max_concurrent_per_instance":2,"direct_max_concurrent_per_user":1}`)
	video := append(videoTestMP4("busy"), make([]byte, 200<<10)...)
	var running []<-chan error
	for user := int64(1); user <= 2; user++ {
		_, token := d.offer("call_1", videoTestSend{user: user})
		body, done := d.slowUpload(ctx, token, video)
		<-body.entered
		running = append(running, done)
		if user == 1 {
			_, again := d.offer("call_2", videoTestSend{user: 1})
			requireUploadError(t, d.svc.ReceiveCodexVideoUpload(ctx, directUpload(again, video)), 429, "permission was consumed while waiting")
		}
	}
	_, token := d.offer("call_3", videoTestSend{user: 3})
	requireUploadError(t, d.svc.ReceiveCodexVideoUpload(ctx, directUpload(token, video)), 429, "permission was consumed while waiting")
	load := d.svc.codexVideoState().load()
	require.Equal(t, int64(2), load.DirectInProgress)
	require.Zero(t, load.InProgress, "直传不占用视频步骤的名额")
	require.Equal(t, int64(1), load.Rejections["direct_max_concurrent_per_user"])
	require.Equal(t, int64(1), load.Rejections["direct_max_concurrent_per_instance"])

	cancel()
	for _, done := range running {
		require.ErrorIs(t, <-done, context.Canceled)
	}
	requireUploadError(t, d.svc.ReceiveCodexVideoUpload(context.Background(), directUpload(token, video)), http.StatusGone, "already used")
}

func TestCodexVideoDirectPermitClaimBoundsWaitingRequests(t *testing.T) {
	previousWait := codexVideoSlotWait
	codexVideoSlotWait = time.Second
	t.Cleanup(func() { codexVideoSlotWait = previousWait })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d := newDirectTestEnv(t, `{"direct_max_concurrent_per_instance":1,"direct_max_concurrent_per_user":1}`)
	video := append(videoTestMP4("permit-wait"), make([]byte, 200<<10)...)
	_, occupyingToken := d.offer("occupying", videoTestSend{user: 1})
	occupyingBody, occupyingDone := d.slowUpload(ctx, occupyingToken, video)
	<-occupyingBody.entered
	uploadsBefore := d.backend.uploads()
	finishedBefore := d.finished()

	_, token := d.offer("contended", videoTestSend{user: 2})
	start := make(chan struct{})
	results := make(chan error, 2)
	for range 2 {
		go func() {
			<-start
			results <- d.svc.ReceiveCodexVideoUpload(context.Background(), directUpload(token, video))
		}()
	}
	close(start)

	// One request may wait for the occupied slot; the other use of the same
	// one-time token must fail immediately instead of joining the queue.
	var rejected error
	deadline := time.After(2 * time.Second)
	for rejected == nil {
		_, waiting := d.svc.codexVideoState().direct.counts()
		if waiting > 1 {
			t.Fatalf("same-token requests both entered the waiting queue: %d", waiting)
		}
		select {
		case err := <-results:
			if err != nil {
				rejected = err
			}
		case <-deadline:
			t.Fatalf("requests did not produce an immediate used-token rejection; waiting=%d", waiting)
		default:
			time.Sleep(time.Millisecond)
		}
	}
	requireUploadError(t, rejected, http.StatusGone, "already used")
	require.Eventually(t, func() bool { _, waiting := d.svc.codexVideoState().direct.counts(); return waiting == 1 }, time.Second, time.Millisecond)

	cancel() // release the occupied slot so the one accepted waiter can proceed
	require.ErrorIs(t, <-occupyingDone, context.Canceled)
	select {
	case err := <-results:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("the single accepted waiter did not upload after the slot was released")
	}
	require.Equal(t, uploadsBefore+1, d.backend.uploads(), "the contended permit can upload at most once")
	require.Equal(t, finishedBefore+1, d.finished(), "only one upload may be finalized")
	require.Zero(t, d.svc.codexVideoState().load().DirectWaiting)
}

func TestCodexVideoDirectPreflightFailureDoesNotConsumePermit(t *testing.T) {
	d := newDirectTestEnv(t, "")
	video := append(videoTestMP4("preflight"), make([]byte, 100<<10)...)
	_, token := d.offer("preflight", videoTestSend{})
	invalid := directUpload(token, video)
	invalid.Digest = strings.Repeat("x", 64)
	requireUploadError(t, d.svc.ReceiveCodexVideoUpload(context.Background(), invalid), http.StatusBadRequest, "does not state its SHA-256")
	require.NoError(t, d.svc.ReceiveCodexVideoUpload(context.Background(), directUpload(token, video)), "a digest preflight failure must leave the permit available")
	requireUploadError(t, d.svc.ReceiveCodexVideoUpload(context.Background(), directUpload(token, video)), http.StatusGone, "already used")
}

type directFailBackend struct {
	*videoTestBackend
	fail func(*http.Request) *http.Response
}

func (b *directFailBackend) Do(req *http.Request, proxy string, id int64, n int) (*http.Response, error) {
	if resp := b.fail(req); resp != nil {
		return resp, nil
	}
	return b.videoTestBackend.Do(req, proxy, id, n)
}

func TestCodexVideoDirectUpstreamFailures(t *testing.T) {
	ctx := context.Background()
	video := append(videoTestMP4("upstream"), make([]byte, 100<<10)...)
	answer := func(suffix, method string, status int, body string) func(*http.Request) *http.Response {
		return func(req *http.Request) *http.Response {
			if req.Method == method && strings.HasSuffix(req.URL.Path, suffix) {
				return videoTestResponse(status, "application/json", body)
			}
			return nil
		}
	}
	for name, tc := range map[string]struct {
		fail func(*http.Request) *http.Response
		text string
	}{
		"create":        {answer("/files", "POST", 429, `{"error":{"code":"rate_limited"}}`), "upload create: HTTP 429 (rate_limited)"},
		"put":           {answer("", "PUT", 403, `<Error>https://acct.blob.core.windows.net/up?sig=secret</Error>`), "upload: HTTP 403"},
		"put 2xx early": {answer("", "PUT", 201, ""), "answered before the whole file was sent"},
		"finish":        {answer("/uploaded", "POST", 200, `{"status":"error"}`), "the file was not accepted"},
	} {
		t.Run(name, func(t *testing.T) {
			d := newDirectTestEnv(t, "")
			_, token := d.offer("call_1", videoTestSend{})
			d.svc.httpUpstream = &directFailBackend{d.backend, tc.fail}
			requireUploadError(t, d.svc.ReceiveCodexVideoUpload(ctx, directUpload(token, video)), 502, tc.text)
			require.Empty(t, d.cache.files)
		})
	}
	t.Run("connection", func(t *testing.T) {
		d := newDirectTestEnv(t, "")
		_, token := d.offer("call_1", videoTestSend{})
		d.backend.putErrors = 1
		requireUploadError(t, d.svc.ReceiveCodexVideoUpload(ctx, directUpload(token, video)), 502, "connection failed")
		require.Equal(t, 1, d.backend.uploads(), "内容只能读一次，不重发")
	})
	t.Run("redis", func(t *testing.T) {
		d := newDirectTestEnv(t, "")
		d.cache.permitErr = errors.New("redis down")
		d.backend.respond = func([]byte) *http.Response { return videoTestStream(videoTestCall("call_1", `{"path":"big.mp4"}`)) }
		rec, _, err := d.send(videoTestBody(), videoTestSend{})
		require.NoError(t, err)
		require.Contains(t, gjson.Get(execCalls(rec)[0], "input").String(), `"token":""`)
		requireUploadError(t, d.svc.CheckCodexVideoUpload(ctx, strings.Repeat("A", 43)), 503, "at the moment")
		d.cache.permitErr = nil

		_, token := d.offer("call_2", videoTestSend{})
		d.cache.fileErr = errors.New("redis down")
		requireUploadError(t, d.svc.ReceiveCodexVideoUpload(ctx, directUpload(token, video)), 503, "could not record")
	})
}

// 关闭、没有可用地址，或上限不高于内联上限时，请求与脚本都和没有直传时逐字节相同。
func TestCodexVideoDirectOffIsByteIdentical(t *testing.T) {
	run := func(edit func(*directTestEnv)) (string, string) {
		d := newDirectTestEnv(t, "")
		edit(d)
		d.instance()
		d.backend.respond = func([]byte) *http.Response { return videoTestStream(videoTestCall("call_1", `{"path":"big.mp4"}`)) }
		rec, _, err := d.send(videoTestBody(), videoTestSend{})
		require.NoError(t, err)
		require.Empty(t, d.cache.permits)
		require.False(t, d.svc.settingService.CodexVideoDirectStatus(context.Background()).Active)
		return d.backend.lastInference(t).Raw, regexp.MustCompile(`"created_at":\d+`).ReplaceAllString(rec.Body.String(), `"created_at":0`) // 可能跨秒
	}
	change := func(d *directTestEnv, raw string) {
		require.NoError(t, d.svc.settingService.UpdateCodexVideoViewSettings(context.Background(), codexVideoChanges(t, raw)))
	}
	sent, received := run(func(d *directTestEnv) { change(d, `{"direct_upload_enabled":false}`) })
	script, err := codexVideoScript{maxBytes: 100}.build("call_1", `{"path":"big.mp4"}`)
	require.NoError(t, err)
	encoded, _ := marshalOpenAIUpstreamJSON(script)
	require.Contains(t, received, string(encoded))
	require.NotContains(t, script, "curl")
	require.True(t, strings.HasPrefix(script, "// @exec: {\"yield_time_ms\": 300000}\n"))

	for _, base := range []string{"", "gw.example", "/v1", "ftp://gw.example", "https://user:pw@gw.example", "https://gw.example?x=1", "https://gw.example#x"} {
		gotSent, gotReceived := run(func(d *directTestEnv) { d.repo.data[SettingKeyAPIBaseURL] = base })
		require.Equal(t, sent, gotSent, base)
		require.Equal(t, received, gotReceived, base)
	}
	gotSent, _ := run(func(d *directTestEnv) { change(d, `{"direct_max_bytes":100}`) })
	require.Equal(t, sent, gotSent)
	for base, want := range map[string]string{
		"https://gw.example": "https://gw.example/v1/codex-video-uploads", " http://10.0.0.1:8080/v1 ": "http://10.0.0.1:8080/v1/codex-video-uploads",
		"https://gw.example/api/": "https://gw.example/api/v1/codex-video-uploads",
	} {
		require.Equal(t, want, codexVideoUploadURL(base))
	}
}

func TestCodexVideoDirectHistoryMessages(t *testing.T) {
	d := newDirectTestEnv(t, "")
	script, _ := d.offer("call_1", videoTestSend{})
	run := func(output string) string {
		_, _, err := d.send(videoTestBody(d.execItem("call_1", script), `{"type":"custom_tool_call_output","call_id":"call_1","output":`+output+`}`), videoTestSend{})
		require.NoError(t, err)
		return videoOutputs(t, d.videoTestEnv)[`{"path":"big.mp4"}`]
	}
	record := func(message, limit string) string {
		raw := fmt.Sprintf(`{"video_view_error":%q,"limit":%q}`, message, limit)
		out, _ := json.Marshal([]map[string]string{{"type": "input_text", "text": raw}})
		return string(out)
	}
	for _, got := range []string{run(`"aborted by user after 3.2s"`), run(record("the user declined the upload", codexVideoApprovalLimit))} {
		require.Contains(t, got, "the user")
		require.Contains(t, got, "Do not request this upload again unless the user asks for it")
		require.Contains(t, got, "work on the file locally")
	}
	require.NotContains(t, run(record("the upload stalled", codexVideoDirectFailed)), "Do not request")
	require.Contains(t, run(record("file too large: 9 bytes", "direct_max_bytes")), "trim or split")
	require.Equal(t, map[string]int64{codexVideoApprovalLimit: 2, "direct_max_bytes": 1}, d.svc.codexVideoState().load().Rejections)

	// 没有直传的脚本保持原来的说明。
	_, _, err := d.send(videoTestBody(videoTestExecCall(t, "call_1", `{"path":"big.mp4"}`), `{"type":"custom_tool_call_output","call_id":"call_1","output":"aborted by user after 3.2s"}`), videoTestSend{})
	require.NoError(t, err)
	require.Contains(t, videoOutputs(t, d.videoTestEnv)[`{"path":"big.mp4"}`], "the file could not be read. aborted by user after 3.2s")
}

func TestCodexVideoMovieDuration(t *testing.T) {
	box := func(kind string, size int, body []byte) []byte {
		return append(append(binary.BigEndian.AppendUint32(nil, uint32(size)), kind...), body...)
	}
	plain := videoTestMP4("m")
	moov := plain[16 : 16+116]
	require.Equal(t, "moov", string(moov[4:8]))
	wide := append(append(box("mdat", 1, binary.BigEndian.AppendUint64(nil, 16+5000)), make([]byte, 5000)...), moov...)
	long := bytes.Clone(moov)
	binary.BigEndian.PutUint32(long, uint32(len(moov)+200<<10))
	for name, tc := range map[string]struct {
		data []byte
		want float64
	}{
		"plain":                  {plain, 8},
		"moov at the end":        {append(box("wide", 8, nil), wide...), 8},
		"large moov":             {append(long, make([]byte, 200<<10)...), 8},
		"cut moov":               {moov[:30], 0},
		"no moov":                {box("ftyp", 16, make([]byte, 8)), 0},
		"last box is open ended": {append(box("mdat", 0, nil), moov...), 0},
		"matroska":               {append([]byte("\x1a\x45\xdf\xa3"), make([]byte, 100)...), 0},
	} {
		for _, step := range []int{1, 7, 1 << 20} {
			movie := codexVideoMovie{}
			for rest := tc.data; len(rest) > 0; {
				n := min(step, len(rest))
				movie.write(rest[:n])
				rest = rest[n:]
			}
			require.InDelta(t, tc.want, movie.duration(), 0.001, "%s step %d", name, step)
			require.LessOrEqual(t, cap(movie.head), 2*codexVideoMoovWindow)
		}
	}
}

func TestCodexVideoPacerLimitsTotalBandwidth(t *testing.T) {
	var pacer codexVideoPacer
	started := time.Now()
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 8 {
				_ = pacer.wait(context.Background(), 32<<10, 4<<20)
			}
		})
	}
	wg.Wait()
	require.InDelta(t, 250, time.Since(started).Milliseconds(), 120, "4 个上传共 1 MiB，共用 4 MiB/s")
}

// directRunner 模拟 Codex 的 exec：MODE 决定沙箱是否断网以及审批结果；SLOW 使命令先返回会话再给出其余输出。
const directRunner = `const {spawnSync}=require('child_process'),fs=require('fs');
const [,,file]=process.argv,out=[],cmds=[],asks=[],mode=process.env.MODE,open=mode==='full';class Exit extends Error{};let n=0,held={};
const run=cmd=>{const r=spawnSync('bash',['-c',cmd],{maxBuffer:1<<28,encoding:'utf8'});return {output:(r.stdout||'')+(r.stderr||''),exit_code:r.status}};
const tools={exec_command:async a=>{
if(a.sandbox_permissions){if(mode==='never'||open)throw new Error('approval policy is Never; reject command — you cannot ask for escalated permissions if the approval policy is Never');
asks.push(a.justification);if(mode==='decline')throw new Error('exec_command failed: CreateProcess { message: "Rejected(\\"rejected by user\\")" }')}
else if(process.env.BLOCK){cmds.push(a.cmd);return run('export http_proxy='+process.env.BLOCK+' https_proxy='+process.env.BLOCK+' no_proxy= NO_PROXY=;'+a.cmd)}
else if(a.cmd.startsWith('curl')&&!open){cmds.push(a.cmd);return {output:'curl: (6) Could not resolve host: gw\n',exit_code:6}}
cmds.push(a.cmd);const r=run(a.cmd);if(!process.env.SLOW||!a.cmd.startsWith('curl'))return r;held[++n]=r;return {output:'',session_id:n}},
write_stdin:async({session_id})=>{const r=held[session_id];if(!r.polled){r.polled=true;return {output:'',session_id}}return r}};
const F=Object.getPrototypeOf(async()=>{}).constructor;
new F('tools','text','audio','exit',fs.readFileSync(file,'utf8'))(tools,t=>out.push({type:'input_text',text:t}),a=>out.push({type:'input_audio',audio_url:a}),()=>{throw new Exit()})
.catch(e=>{if(!(e instanceof Exit))throw e}).then(()=>process.stdout.write(JSON.stringify({out,cmds,asks})));`

func TestCodexVideoDirectScript(t *testing.T) {
	for _, name := range []string{"node", "bash", "curl", "sha256sum"} {
		if _, err := exec.LookPath(name); err != nil {
			t.Skipf("%s is not installed", name)
		}
	}
	d := newDirectTestEnv(t, "")
	broken, probe := "", ""
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, CodexVideoUploadPath, r.URL.Path)
		require.Empty(t, r.URL.RawQuery)
		if broken != "" && r.Method == http.MethodPut {
			w.WriteHeader(413)
			_, _ = io.WriteString(w, broken)
			return
		}
		if probe != "" && r.Method == http.MethodGet {
			w.WriteHeader(502)
			_, _ = io.WriteString(w, probe)
			return
		}
		token := r.Header.Get(CodexVideoUploadTokenHeader)
		err, reply := d.svc.CheckCodexVideoUpload(r.Context(), token), `{"video_view_upload":"ready"}`
		if r.Method == http.MethodPut {
			upload := directUpload(token, nil)
			upload.Digest, upload.Size, upload.Body = r.Header.Get(CodexVideoUploadDigestHeader), r.ContentLength, r.Body
			err, reply = d.svc.ReceiveCodexVideoUpload(r.Context(), upload), fmt.Sprintf(`{"video_view_sha256":%q}`, upload.Digest)
		}
		if err != nil {
			raw, _ := json.Marshal(map[string]string{"video_view_error": err.Error()})
			w.WriteHeader(400)
			reply = string(raw)
		}
		_, _ = io.WriteString(w, reply)
	}))
	defer server.Close()
	dir := t.TempDir()
	run := func(t *testing.T, script string, env ...string) (gjson.Result, codexVideoOutput) {
		t.Helper()
		tmp := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(tmp, "run.cjs"), []byte(directRunner), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(tmp, "script.js"), []byte(script), 0o600))
		cmd := exec.Command("node", filepath.Join(tmp, "run.cjs"), filepath.Join(tmp, "script.js"))
		cmd.Dir, cmd.Env = dir, append(append(os.Environ(), "NO_PROXY=*"), env...)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
		got := gjson.ParseBytes(out)
		require.Len(t, got.Get("out").Array(), 1, got.Raw)
		require.Less(t, len(got.Get("out").Raw), 600, "会话中只留短标记")
		return got, parseCodexVideoOutput(got.Get("out"))
	}
	tokens := 0
	build := func(t *testing.T, path string, edit func(*codexVideoScript)) string {
		t.Helper()
		tokens++
		token := fmt.Sprintf("%043d", tokens)
		require.NoError(t, d.cache.SetCodexVideoUpload(context.Background(), codexVideoTokenDigest(token), `{"user":7,"key":8,"account":1,"model":"m","max":536870912}`, time.Minute))
		script := codexVideoScript{maxBytes: 100, direct: &codexVideoDirect{Max: 1 << 20, URL: server.URL + CodexVideoUploadPath, Token: token, Seconds: 20, Small: "100 bytes"}}
		if edit != nil {
			edit(&script)
		}
		arguments, _ := json.Marshal(map[string]string{"path": path})
		source, err := script.build("call_1", string(arguments))
		require.NoError(t, err)
		return source
	}

	pwned := filepath.Join(dir, "pwned")
	for i, name := range []string{"clip.mp4", "it's \"quoted\".mp4", "视频 素材.mp4", "-", "-K.mp4", "$(touch pwned).mp4", "`touch pwned`;touch pwned.mp4", "a{1,2}[3-4],b.mp4", "a\nb.mp4", "__UP__${q}.mp4", "back\\slash.mp4"} {
		video := append(videoTestMP4(name), make([]byte, 150<<10)...)
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), video, 0o600))
		for _, path := range []string{name, filepath.Join(dir, name)} {
			mode := []string{"MODE=approve", "MODE=full"}[i%2]
			got, result := run(t, build(t, path, nil), mode, "SLOW=1")
			require.Equal(t, videoTestDigest(video), result.digest, "%q: %s", path, got.Raw)
			require.Contains(t, d.cache.files, "7:1:"+result.digest)
			asks := got.Get("asks").Array()
			if mode == "MODE=full" {
				require.Empty(t, asks, "能直接联网时不打扰用户")
				continue
			}
			require.Len(t, asks, 1, "只询问一次")
			require.Contains(t, asks[0].String(), "Upload "+name+" (1 MiB) to OpenAI through your API gateway 127.0.0.1:")
		}
	}
	require.NoFileExists(t, pwned)
	require.NoFileExists(t, pwned+".mp4")

	uploads := d.backend.uploads()
	digest := videoTestDigest(append(videoTestMP4("clip.mp4"), make([]byte, 150<<10)...))
	unreachable := func(s *codexVideoScript) { s.direct.URL = "http://127.0.0.1:1" + CodexVideoUploadPath }
	noCurl := t.TempDir()
	for _, name := range []string{"bash", "wc", "sha256sum", "node"} {
		target, err := exec.LookPath(name)
		require.NoError(t, err)
		require.NoError(t, os.Symlink(target, filepath.Join(noCurl, name)))
	}
	for name, tc := range map[string]struct {
		mode string
		edit func(*codexVideoScript)
		want string // 空表示只回传摘要
		asks int
		path string
	}{
		"declined":    {"decline", nil, "the user declined the upload; files up to 100 bytes", 1, ""},
		"never":       {"never", nil, "does not allow the upload command: Error: approval policy is Never", 0, ""},
		"unreachable": {"approve", unreachable, "the upload failed: curl: (7)", 1, ""},
		"used":        {"full", func(s *codexVideoScript) { s.direct.Token = strings.Repeat("z", 43) }, "already used", 0, ""},
		"used, asked": {"approve", func(s *codexVideoScript) { s.direct.Token = strings.Repeat("z", 43) }, "already used", 1, ""},
		"no permit":   {"approve", func(s *codexVideoScript) { s.direct.Token = "" }, "cannot accept large uploads at the moment", 0, ""},
		"too large":   {"approve", func(s *codexVideoScript) { s.direct.Max = 1000 }, "the current limit is 1000 bytes", 0, ""},
		"no curl":     {"full", nil, "curl is needed", 0, noCurl},
		"known":       {"approve", func(s *codexVideoScript) { s.known = []string{digest} }, "", 0, ""},
		"second call": {"approve", func(s *codexVideoScript) { s.digestOnly = true }, "", 0, ""},
	} {
		t.Run(name, func(t *testing.T) {
			env := []string{"MODE=" + tc.mode}
			if tc.path != "" {
				env = append(env, "PATH="+tc.path)
			}
			got, result := run(t, build(t, "clip.mp4", tc.edit), env...)
			require.Len(t, got.Get("asks").Array(), tc.asks)
			if tc.want == "" {
				require.Equal(t, digest, result.digest)
				return
			}
			require.Contains(t, result.reason, tc.want)
			require.Equal(t, tc.mode == "decline" || tc.mode == "never", strings.Contains(result.reason, "curl: (6) Could not resolve host"), "被拒时说明沙箱内为什么连不上")
			require.Equal(t, name == "declined" || name == "never", strings.Contains(result.reason, codexVideoNoRepeat))
		})
	}
	for _, answer := range []string{"<html><h1>502 Bad Gateway</h1></html>", `{"error":"other service"}`, " "} {
		t.Run("probe answered by something else", func(t *testing.T) {
			probe = answer
			defer func() { probe = "" }()
			got, result := run(t, build(t, "clip.mp4", nil), "MODE=full")
			require.Contains(t, result.reason, "HTTP 502")
			require.Contains(t, result.reason, strings.TrimSpace(answer))
			require.NotContains(t, got.Get("cmds").Raw, " -T ", "不再上传，也不申请")
			require.Empty(t, got.Get("asks").Array())
		})
	}
	// 沙箱内的 curl 经过会拦截的代理；提权后的 curl 直连。正文取自 Codex 0.180.0 的 network-proxy：http:// 请求
	// 得到 http_proxy.rs 的 json_blocked，其余路径得到 responses.rs 的文本。
	for name, tc := range map[string]struct {
		status int
		body   string
		why    string // 空表示不应申请提权
		https  bool
	}{
		"403 json":       {403, `{"status":"blocked","host":"127.0.0.1","reason":"not_allowed_local","decision":"deny","source":"baseline_policy","protocol":"http","port":80,"message":"Sandbox policy blocks local/private network addresses."}`, "HTTP 403 Sandbox policy blocks local/private network addresses.", false},
		"403 text":       {403, "Domain not in allowlist.", "HTTP 403 Domain not in allowlist.", false},
		"407":            {407, "", "HTTP 407", false},
		"connect denied": {403, "MITM required for limited HTTPS.", "curl: (", true},
		"502 html":       {502, "<html><h1>502 Bad Gateway</h1></html>", "", false},
		"404":            {404, "404 page not found", "", false},
		"own 403":        {403, `{"video_view_error":"refused by the gateway"}`, "", false},
	} {
		proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("x-proxy-error", "blocked-by-allowlist")
			w.WriteHeader(tc.status)
			_, _ = io.WriteString(w, tc.body)
		}))
		defer proxy.Close()
		for _, mode := range []string{"approve", "decline", "never"} {
			t.Run("sandbox proxy "+name+" "+mode, func(t *testing.T) {
				before := d.backend.uploads()
				got, result := run(t, build(t, "clip.mp4", func(s *codexVideoScript) {
					if tc.https {
						s.direct.URL = strings.Replace(s.direct.URL, "http://", "https://", 1)
					}
				}), "MODE="+mode, "BLOCK="+proxy.URL)
				if tc.why == "" {
					require.Empty(t, got.Get("asks").Array())
					require.NotContains(t, got.Get("cmds").Raw, " -T ")
					require.NotEmpty(t, result.reason)
					require.NotContains(t, result.reason, "without approval")
					return
				}
				require.Len(t, got.Get("asks").Array(), map[string]int{"approve": 1, "decline": 1, "never": 0}[mode])
				if mode == "approve" {
					if tc.https { // 测试服务器没有 TLS，只看是否申请
						return
					}
					require.Equal(t, digest, result.digest, got.Raw)
					require.Equal(t, before+1, d.backend.uploads())
					return
				}
				require.Contains(t, result.reason, "; without approval: "+tc.why)
				require.Contains(t, result.reason, map[string]string{"decline": "the user declined the upload", "never": "does not allow the upload command"}[mode])
				require.Contains(t, result.reason, codexVideoNoRepeat)
			})
		}
	}
	uploads = d.backend.uploads()
	t.Run("proxy limit", func(t *testing.T) {
		broken = "<html><h1>413 Request Entity Too Large</h1></html>"
		defer func() { broken = "" }()
		_, result := run(t, build(t, "clip.mp4", nil), "MODE=approve")
		require.Contains(t, result.reason, "413 Request Entity Too Large")
	})
	require.Equal(t, uploads, d.backend.uploads())

	// 小文件仍然内联，不联网也不询问。
	small := videoTestMP4("s")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "small.mp4"), small, 0o600))
	inline := runCodexVideoScript(t, dir, "bash", build(t, "small.mp4", func(s *codexVideoScript) { s.maxBytes = 1000 }))
	require.NotContains(t, inline.Get("cmds").Raw, "curl")
	require.NotNil(t, parseCodexVideoOutput(inline.Get("out")).file)
}

// directAsyncBackend 与真实的 HTTP 客户端一样在另一个 goroutine 中读取请求体，取消时不等它结束就返回。
type directAsyncBackend struct{ *videoTestBackend }

func (b directAsyncBackend) Do(req *http.Request, proxy string, id int64, n int) (*http.Response, error) {
	if req.Method != http.MethodPut {
		return b.videoTestBackend.Do(req, proxy, id, n)
	}
	go func() { _, _ = io.Copy(io.Discard, req.Body) }()
	<-req.Context().Done()
	return nil, req.Context().Err()
}

// 返回之后连接归还给 HTTP 服务器：仍在进行的读取会让连接一直被占用，因此必须先等它结束。第一次 Unblock
// 不起作用，模拟读取恰好在此时重新设置了截止时间。
func TestCodexVideoDirectWaitsForPendingRead(t *testing.T) {
	d := newDirectTestEnv(t, "")
	d.svc.httpUpstream = directAsyncBackend{d.backend}
	_, token := d.offer("call_1", videoTestSend{})
	video := append(videoTestMP4("pending"), make([]byte, 200<<10)...)
	upload := directUpload(token, video)
	body := newDirectSlowBody(video[:len(video)/2])
	var returned atomic.Bool
	var unblocks atomic.Int32
	upload.Body = readerFunc(func(p []byte) (int, error) {
		n, err := body.Read(p)
		if err != nil {
			time.Sleep(50 * time.Millisecond)
			returned.Store(true)
		}
		return n, err
	})
	upload.Unblock = func() {
		if unblocks.Add(1) == 2 {
			close(body.stop)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- d.svc.ReceiveCodexVideoUpload(ctx, upload) }()
	<-body.entered
	cancel()
	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled)
		require.True(t, returned.Load(), "读取尚未结束")
	case <-time.After(5 * time.Second):
		t.Fatal("上传没有中止")
	}
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

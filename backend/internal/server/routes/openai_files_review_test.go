//go:build unit

package routes

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// OpenAIFilesTestHTTPServer 由外部测试包设为 server.ProvideHTTPServer。
var OpenAIFilesTestHTTPServer func(*config.Config, *gin.Engine) *http.Server

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) { clear(p); return len(p), nil }

// serveReal 用生产的 HTTP 服务器（全局请求体上限、读写超时）承载真实路由。
func (f *openAIFilesFixture) serveReal() string {
	f.t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(f.t, err)
	srv := OpenAIFilesTestHTTPServer(f.cfg, f.router)
	go func() { _ = srv.Serve(listener) }()
	f.t.Cleanup(func() { _ = srv.Close() })
	return listener.Addr().String()
}

const uploadHead = "--B\r\nContent-Disposition: form-data; name=\"purpose\"\r\n\r\nuser_data\r\n" +
	"--B\r\nContent-Disposition: form-data; name=\"file\"; filename=\"a.mp4\"\r\n\r\n"

// encoding/json 解码结构体时忽略键的大小写，协议转换会把变体改写成规范的 file_id。
func TestOpenAIFilesReferenceKeysIgnoreCase(t *testing.T) {
	f := newOpenAIFilesFixture(t, true, filesAccount(1, "k1", officialBase))
	id := f.mustUpload("alice", "secret")
	entries := map[string]string{
		"/v1/chat/completions":             chatFileBody(id),
		"/chat/completions":                chatFileBody(id),
		"/v1/messages":                     `{"model":"gpt-5.1","max_tokens":9,"messages":[{"role":"user","content":[{"type":"document","source":{"type":"file","file_id":"` + id + `"}}]}]}`,
		"/v1/messages/count_tokens":        `{"model":"gpt-5.1","messages":[{"role":"user","content":[{"type":"document","source":{"type":"file","file_id":"` + id + `"}}]}]}`,
		"/v1/responses":                    `{"model":"gpt-5.1","input":` + fileInput(id) + `}`,
		"/v1/responses/compact":            `{"model":"gpt-5.1","input":` + fileInput(id) + `}`,
		"/v1/responses/input_tokens":       `{"model":"gpt-5.1","input":` + fileInput(id) + `}`,
		"/backend-api/codex/responses":     `{"model":"gpt-5.1","input":` + fileInput(id) + `}`,
		"/v1/embeddings":                   `{"model":"gpt-5.1","input":[{"file_id":"` + id + `"}]}`,
		"/v1/images/edits":                 `{"model":"gpt-image-2","prompt":"p","images":[{"file_id":"` + id + `"}]}`,
		"/v1/images/generations":           `{"model":"gpt-image-2","prompt":"p","mask":{"file_id":"` + id + `"}}`,
		"/v1/alpha/search":                 `{"model":"gpt-5.1","input":` + fileInput(id) + `}`,
		"/v1/responses/input_tokens?tools": `{"model":"gpt-5.1","input":"summarize the report","tools":[{"type":"code_interpreter","container":{"type":"auto","file_ids":["` + id + `"]}}]}`,
	}
	for path, body := range entries {
		for _, key := range []string{"File_ID", "FILE_ID", "fIlE_iD", `FILE\u005fid`} {
			variants := []string{strings.ReplaceAll(body, "file_id", key)}
			if strings.Contains(body, "file_ids") {
				// U+017F 与 s 等价，encoding/json 同样接受。
				variants = append(variants, strings.ReplaceAll(body, "file_ids", key+"\u017f"), strings.ReplaceAll(body, "file_ids", key+`\u017F`))
			}
			for _, variant := range variants {
				status, _, payload := f.do("bob", http.MethodPost, path, "application/json", strings.NewReader(variant))
				require.Equal(t, http.StatusNotFound, status, "%s %s: %s", path, key, payload)
				require.Equal(t, "No such File object: "+id, gjson.Get(payload, "error.message").String())
			}
		}
	}
	contentType, form := uploadForm(formField{"model", "gpt-image-2"}, formField{"prompt", "p"}, formField{"file", "x"}, formField{"mask[File_ID]", id})
	status, _, payload := f.do("bob", http.MethodPost, "/v1/images/edits", contentType, form)
	require.Equal(t, http.StatusNotFound, status, payload)
	// 整个表单里都没有字面的 file_id：键名转义在 JSON 字段内。
	contentType, form = uploadForm(formField{"model", "gpt-image-2"}, formField{"prompt", "p"}, formField{"file", "x"}, formField{"mask", `{"file\u005fid":"` + id + `"}`})
	status, _, payload = f.do("bob", http.MethodPost, "/v1/images/edits", contentType, form)
	require.Equal(t, http.StatusNotFound, status, payload)
	require.Empty(t, f.fake.responseCalls())
}

// 不经过入口检查，直接调用转发：发往官方账号之前的第二道检查仍要拦住。
func TestOpenAIFilesUpstreamGuard(t *testing.T) {
	account := filesAccount(1, "k1", officialBase)
	f := newOpenAIFilesFixture(t, true, account)
	id := f.mustUpload("alice", "secret")
	forward := func(ctx context.Context) (string, error) {
		body := `{"model":"gpt-5.1","input":` + fileInput(id) + `}`
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(body)).WithContext(ctx)
		_, err := f.gateway.Forward(ctx, c, account, []byte(body))
		return w.Body.String(), err
	}
	ctx := context.Background()
	for name, denied := range map[string]context.Context{
		"not pinned":      ctx,
		"another user":    service.WithOpenAIFilePin(ctx, 2, 1),
		"another account": service.WithOpenAIFilePin(ctx, 1, 9),
	} {
		payload, err := forward(denied)
		require.Error(t, err, name)
		require.NotContains(t, payload, `"ok"`, name)
		require.Empty(t, f.fake.responseCalls(), name)
	}
	_, err := forward(service.WithOpenAIFilePin(ctx, 1, 1))
	require.NoError(t, err)
	require.Len(t, f.fake.responseCalls(), 1)

	// 关闭功能后仍检查已登记文件的归属：未固定账号时按他人文件拒绝，固定到自有账号时明确拒绝转发。
	f.repo.lookups = 0
	f.set(`{"enabled":false}`)
	_, err = forward(ctx)
	require.Error(t, err)
	require.Contains(t, err.Error(), "No such File object: "+id)
	require.Len(t, f.fake.responseCalls(), 1, "关闭后不得再把已登记文件转发给上游")
	require.Greater(t, f.repo.lookups, 0)
	_, err = forward(service.WithOpenAIFilePin(ctx, 1, 1))
	require.Error(t, err)
	require.Contains(t, err.Error(), "OpenAI Files is disabled")
	require.Len(t, f.fake.responseCalls(), 1)
}

func TestOpenAIFilesUploadThroughRealServer(t *testing.T) {
	f := newOpenAIFilesFixture(t, true, filesAccount(1, "k1", officialBase))
	require.Equal(t, int64(256<<20), f.cfg.Server.MaxRequestBodySize, "生产默认值")
	addr := f.serveReal()
	post := func(path string, size int64) (int, string) {
		body := io.MultiReader(strings.NewReader(uploadHead), io.LimitReader(zeroReader{}, size), strings.NewReader("\r\n--B--\r\n"))
		req, err := http.NewRequest(http.MethodPost, "http://"+addr+path, body)
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer alice")
		req.Header.Set("Content-Type", "multipart/form-data; boundary=B")
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		payload, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(payload)
	}
	for _, path := range []string{"/v1/files", "/files"} {
		status, payload := post(path, 300<<20)
		require.Equal(t, http.StatusOK, status, payload)
		require.Equal(t, int64(300<<20), gjson.Get(payload, "bytes").Int())
	}
	status, payload := post("/v1/files", service.OpenAIFileMaxBytes)
	require.Equal(t, http.StatusOK, status, payload)
	status, payload = post("/v1/files", service.OpenAIFileMaxBytes+1)
	require.Equal(t, http.StatusRequestEntityTooLarge, status, payload)
	require.Equal(t, "file_too_large", gjson.Get(payload, "error.code").String())
	// 其他入口仍受全局上限约束。
	req, _ := http.NewRequest(http.MethodPost, "http://"+addr+"/v1/responses", io.LimitReader(zeroReader{}, 257<<20))
	req.Header.Set("Authorization", "Bearer alice")
	if resp, err := http.DefaultClient.Do(req); err == nil {
		_ = resp.Body.Close()
		require.Equal(t, http.StatusRequestEntityTooLarge, resp.StatusCode)
	}
}

// 超过传输层上限的错误必须是 413，而不是「multipart 不完整」。
func TestOpenAIFilesBodyLimitErrorIs413(t *testing.T) {
	f := newOpenAIFilesFixture(t, true, filesAccount(1, "k1", officialBase))
	req := httptest.NewRequest(http.MethodPost, "/v1/files", io.MultiReader(strings.NewReader(uploadHead), io.LimitReader(zeroReader{}, 4096), strings.NewReader("\r\n--B--\r\n")))
	req.ContentLength = -1
	req.Header.Set("Authorization", "Bearer alice")
	req.Header.Set("Content-Type", "multipart/form-data; boundary=B")
	w := httptest.NewRecorder()
	req.Body = http.MaxBytesReader(w, req.Body, 2048)
	f.router.ServeHTTP(w, req)
	require.Equal(t, http.StatusRequestEntityTooLarge, w.Code, w.Body.String())
	require.Equal(t, "file_too_large", gjson.Get(w.Body.String(), "error.code").String())
	require.Empty(t, f.fake.fileIDs())
}

func TestOpenAIFilesOwningAccountGone(t *testing.T) {
	k1, k2 := filesAccount(1, "k1", officialBase), filesAccount(2, "k2", officialBase)
	f := newOpenAIFilesFixture(t, true, k1, k2)
	id := f.mustUpload("alice", "x")
	f.set(`{"max_active_files_per_user":1,"max_active_bytes_per_user":1024}`)
	full := func(want string) {
		t.Helper()
		_, payload := f.upload("alice", "y")
		require.Equal(t, want, gjson.Get(payload, "error.code").String(), payload)
	}
	full("user_file_limit")

	// 账号停用或改指第三方时文件无法使用，不占配额；此处上传后立即移除，避免互相影响。
	unusable := func(change, restore func()) {
		t.Helper()
		change()
		status, payload := f.upload("alice", "y")
		require.Equal(t, http.StatusOK, status, payload)
		now := time.Now()
		f.repo.update(gjson.Get(payload, "id").String(), func(file *service.OpenAIFile) { file.DeletedAt = &now })
		restore()
		full("user_file_limit")
	}
	unusable(func() { k1.Status = service.StatusDisabled }, func() { k1.Status = service.StatusActive })
	unusable(func() { k1.Credentials["base_url"] = "https://relay.example.com" }, func() { k1.Credentials["base_url"] = officialBase })

	// 数据库错误不能当成账号不存在。
	f.accounts.getErr(errors.New("db down"))
	status, _, payload := f.do("alice", http.MethodDelete, "/v1/files/"+id, "", nil)
	require.Equal(t, http.StatusServiceUnavailable, status, payload)
	require.Nil(t, f.repo.snapshot()[0].DeletedAt)
	f.accounts.getErr(nil)

	k1.ID = 99 // 账号 1 不再存在
	status, _, payload = f.do("bob", http.MethodDelete, "/v1/files/"+id, "", nil)
	require.Equal(t, http.StatusNotFound, status, payload)
	status, _, payload = f.do("alice", http.MethodDelete, "/v1/files/"+id, "", nil)
	require.Equal(t, http.StatusOK, status, payload)
	require.JSONEq(t, fmt.Sprintf(`{"id":%q,"object":"file","deleted":true,"upstream_deleted":false}`, id), payload)
	require.Empty(t, f.fake.deletes)
	require.NotNil(t, f.repo.snapshot()[0].DeletedAt)
	status, payload = f.upload("alice", "y")
	require.Equal(t, http.StatusOK, status, payload)
}

// 设置读不出来时不知道功能是否开启：带 file_id 的请求必须拒绝，不能跳过归属检查。
func TestOpenAIFilesUnreadableSettingFailsClosed(t *testing.T) {
	for name, break_ := range map[string]func(*memorySettingRepo){
		"unparsable": func(r *memorySettingRepo) { r.values[service.SettingKeyOpenAIFilesSettings] = "{broken" },
		"db error":   func(r *memorySettingRepo) { r.readErr = io.ErrUnexpectedEOF },
	} {
		t.Run(name, func(t *testing.T) {
			f := newOpenAIFilesFixture(t, false, filesAccount(1, "k1", officialBase))
			f.set(`{"enabled":true}`)
			id := f.mustUpload("alice", "x")
			f.stored.mu.Lock() // 其他设置的后台刷新可能仍在读
			break_(f.stored)
			f.stored.mu.Unlock()
			f.restart()
			for path, body := range map[string]string{
				"/v1/responses":              `{"model":"gpt-5.1","input":` + fileInput(id) + `}`,
				"/v1/responses/input_tokens": `{"model":"gpt-5.1","input":` + fileInput(id) + `}`,
				"/v1/chat/completions":       chatFileBody(id),
			} {
				status, _, payload := f.do("bob", http.MethodPost, path, "application/json", strings.NewReader(body))
				require.Equal(t, http.StatusServiceUnavailable, status, "%s: %s", path, payload)
			}
			require.Empty(t, f.fake.responseCalls())
			status, payload := f.respond("bob", `"summarize the quarterly report"`)
			require.Equal(t, http.StatusOK, status, "不带 file_id 的请求不受影响：%s", payload)
		})
	}
}

func TestOpenAIFilesTrailingSlash(t *testing.T) {
	f := newOpenAIFilesFixture(t, false, filesAccount(1, "k1", officialBase))
	paths := [][2]string{{"GET", "/v1/files/"}, {"POST", "/v1/files/"}, {"GET", "/files/"}, {"GET", "/v1/files/a/"}, {"DELETE", "/files/a/"}, {"GET", "/v1/files/a/content/"}}
	call := func(target [2]string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		f.router.ServeHTTP(w, httptest.NewRequest(target[0], target[1], nil))
		return w
	}
	for _, target := range paths {
		w := call(target)
		require.Equal(t, []any{http.StatusNotFound, "404 page not found", ""}, []any{w.Code, w.Body.String(), w.Header().Get("Location")}, "%v 关闭时与未注册路由相同", target)
	}
	f.set(`{"enabled":true}`)
	for _, target := range paths {
		w := call(target)
		require.Contains(t, []int{http.StatusMovedPermanently, http.StatusTemporaryRedirect}, w.Code)
		require.Equal(t, strings.TrimSuffix(target[1], "/"), w.Header().Get("Location"))
	}
}

func TestOpenAIFilesReferencesNestedTooDeep(t *testing.T) {
	f := newOpenAIFilesFixture(t, true, filesAccount(1, "k1", officialBase))
	id := f.mustUpload("alice", "x")
	nested := func(depth int, leaf string) string {
		return `{"model":"gpt-5.1","input":[{"role":"user","content":"summarize the report"},{"x":` + strings.Repeat("[", depth) + leaf + strings.Repeat("]", depth) + `}]}`
	}
	post := func(body string) (int, string) {
		status, _, payload := f.do("bob", http.MethodPost, "/v1/responses", "application/json", strings.NewReader(body))
		return status, payload
	}
	status, payload := post(nested(200, `{"file_id":"`+id+`"}`))
	require.Equal(t, http.StatusBadRequest, status, payload)
	require.Contains(t, gjson.Get(payload, "error.message").String(), "nested")
	status, payload = post(nested(40, `{"file_id":"`+id+`"}`))
	require.Equal(t, http.StatusNotFound, status, payload)
	require.Empty(t, f.fake.responseCalls())
}

type uploadSlotCache struct {
	service.ConcurrencyCache
	held, total atomic.Int64
	// account、user 分别统计仍被占用的槽位；accountReleases 统计释放次数。
	account, user, accountReleases atomic.Int64
}

func (c *uploadSlotCache) GetAccountsLoadBatch(context.Context, []service.AccountWithConcurrency) (map[int64]*service.AccountLoadInfo, error) {
	return map[int64]*service.AccountLoadInfo{}, nil
}
func (c *uploadSlotCache) take() (bool, error) { c.held.Add(1); c.total.Add(1); return true, nil }
func (c *uploadSlotCache) AcquireAccountSlot(context.Context, int64, int, string) (bool, error) {
	c.account.Add(1)
	return c.take()
}
func (c *uploadSlotCache) ReleaseAccountSlot(context.Context, int64, string) error {
	c.account.Add(-1)
	c.accountReleases.Add(1)
	c.held.Add(-1)
	return nil
}
func (c *uploadSlotCache) AcquireUserSlot(context.Context, int64, int, string) (bool, error) {
	c.user.Add(1)
	return c.take()
}
func (c *uploadSlotCache) ReleaseUserSlot(context.Context, int64, string) error {
	c.user.Add(-1)
	c.held.Add(-1)
	return nil
}

func TestOpenAIFilesUploadHoldsNoInferenceSlot(t *testing.T) {
	account := filesAccount(1, "k1", officialBase)
	account.Concurrency = 1
	f := newOpenAIFilesFixture(t, true, account)
	cache := &uploadSlotCache{}
	f.slots = service.NewConcurrencyService(cache)
	f.restart()
	during := int64(-1)
	f.fake.beforeAccept = func() { during = cache.held.Load() }
	f.mustUpload("alice", "x")
	require.Zero(t, during, "上传期间不占推理槽位，只受上传并发限制")
	require.NotZero(t, cache.total.Load(), "对照：槽位统计确实接通")
}

// 停住或极慢的客户端不能占着上传名额，即使读超时被关闭。
func TestOpenAIFilesStalledClientIsCutOff(t *testing.T) {
	for _, tc := range []struct {
		name         string
		readTimeout  int
		uploadStatus int
		want         string
		trickle      bool
		noAccount    bool
	}{
		{name: "stalled, no read timeout", want: "408"},
		{name: "stalled, default read timeout", readTimeout: 120, want: "408"},
		{name: "upstream refused, client stalled", uploadStatus: 500, want: "500"},
		// 转发协程因写入失败先退出，之后 net/http 写响应前还会排空请求体。
		{name: "upstream refused, client sends a little more then stalls", uploadStatus: 500, want: "500", trickle: true},
		{name: "refused with default read timeout", readTimeout: 120, uploadStatus: 500, want: "500", trickle: true},
		{name: "no eligible account, client stalled", want: "503", noAccount: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newOpenAIFilesFixture(t, true, filesAccount(1, "k1", officialBase))
			f.cfg.Gateway.RequestBodyReadTimeoutSeconds = tc.readTimeout
			f.set(`{"upload_stall_timeout_seconds":5}`)
			f.fake.uploadStatus = tc.uploadStatus
			if tc.noAccount {
				f.accounts.accounts[0].Schedulable = false
			}
			conn, err := net.Dial("tcp", f.serveReal())
			require.NoError(t, err)
			defer func() { _ = conn.Close() }()
			_, _ = fmt.Fprintf(conn, "POST /v1/files HTTP/1.1\r\nHost: x\r\nAuthorization: Bearer alice\r\nContent-Type: multipart/form-data; boundary=B\r\nContent-Length: 100000\r\n\r\n%sabc", uploadHead)
			if tc.trickle {
				time.Sleep(300 * time.Millisecond)
				_, _ = io.WriteString(conn, "more")
			}
			start := time.Now()
			require.NoError(t, conn.SetReadDeadline(time.Now().Add(20*time.Second)))
			buf := make([]byte, 1024)
			n, err := conn.Read(buf)
			require.NoError(t, err)
			require.Contains(t, string(buf[:n]), "HTTP/1.1 "+tc.want)
			require.Less(t, time.Since(start), 10*time.Second)
			require.Eventually(t, func() bool { return f.gateway.OpenAIFilesLoadStats().UploadsInProgress == 0 }, 3*time.Second, 5*time.Millisecond)
		})
	}
}

func TestOpenAIFilesUploadsPaused(t *testing.T) {
	f := newOpenAIFilesFixture(t, true, filesAccount(1, "k1", officialBase), filesAccount(2, "k2", officialBase))
	f.fake.contentHandler = func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "secret") }
	id := f.mustUpload("alice", "x")
	f.set(`{"uploads_enabled":false}`)
	status, payload := f.upload("alice", "y")
	require.Equal(t, http.StatusServiceUnavailable, status, payload)
	requireOpenAIErrorShape(t, payload)
	require.Equal(t, "uploads_disabled", gjson.Get(payload, "error.code").String())
	require.Equal(t, 1, f.fake.uploads)
	require.Equal(t, int64(1), f.gateway.OpenAIFilesLoadStats().Rejections["uploads_disabled"])

	// 已有文件的一切操作与检查照常。
	for _, path := range []string{"/v1/files", "/v1/files/" + id, "/v1/files/" + id + "/content"} {
		status, _, payload := f.do("alice", http.MethodGet, path, "", nil)
		require.Equal(t, http.StatusOK, status, payload)
	}
	f.repo.update(id, func(file *service.OpenAIFile) { file.AccountID = 2 })
	status, payload = f.respond("alice", fileInput(id))
	require.Equal(t, http.StatusOK, status, payload)
	require.Equal(t, "k2", f.fake.responseCalls()[0].key, "固定账号仍然有效")
	f.repo.update(id, func(file *service.OpenAIFile) { file.AccountID = 1 })
	status, _ = f.respond("bob", fileInput(id))
	require.Equal(t, http.StatusNotFound, status)
	status, _, _ = f.do("bob", http.MethodPost, "/v1/chat/completions", "application/json", strings.NewReader(chatFileBody(id)))
	require.Equal(t, http.StatusNotFound, status)
	status, _, _ = f.do("alice", http.MethodDelete, "/v1/files/"+id, "", nil)
	require.Equal(t, http.StatusOK, status)

	f.set(`{"uploads_enabled":null}`)
	status, payload = f.upload("alice", "y")
	require.Equal(t, http.StatusOK, status, payload, "默认允许上传")
}

func captureOpenAIFilesLogs(t *testing.T) func() string {
	t.Helper()
	require.NoError(t, logger.Init(logger.InitOptions{Level: "debug", Format: "json", Output: logger.OutputOptions{ToStdout: true}}))
	sink := &recordingLogSink{}
	logger.SetSink(sink)
	t.Cleanup(func() { logger.SetSink(nil) })
	return func() string {
		sink.mu.Lock()
		defer sink.mu.Unlock()
		return sink.buf.String()
	}
}

// 标准库的解析错误会引用出错的原文，也就是上传正文；日志会入库，响应会进运维错误记录。
func TestOpenAIFilesParseErrorsNeverQuoteContent(t *testing.T) {
	f := newOpenAIFilesFixture(t, true, filesAccount(1, "k1", officialBase))
	logs := captureOpenAIFilesLogs(t)
	marker := "TUVESUEtTUFSS0VS" // base64 形式的正文
	line := strings.Repeat(marker, 40)
	file := uploadHead + marker + "\r\n"
	for name, tc := range map[string]struct{ body, kind string }{
		"first part malformed":      {"--B\r\n" + line + "\r\n\r\n", "malformed"},
		"part after file malformed": {file + "--B\r\n" + line + "\r\n\r\n", "malformed"},
		"bad header value":          {"--B\r\nContent-Disposition: form-data; name=\"file\"; filename=\"a\"\r\n" + line + "\r\n\r\nx\r\n--B--\r\n", "malformed"},
		"truncated file":            {uploadHead + line, "unexpected_eof"},
		"unknown field name":        {"--B\r\nContent-Disposition: form-data; name=\"" + line + "\"\r\n\r\nx\r\n--B--\r\n", "Unknown form field"},
		"purpose value":             {"--B\r\nContent-Disposition: form-data; name=\"purpose\"\r\n\r\n" + marker + "\r\n--B--\r\n", "Only purpose=user_data"},
	} {
		before := len(logs())
		status, _, payload := f.do("alice", http.MethodPost, "/v1/files", "multipart/form-data; boundary=B", strings.NewReader(tc.body))
		require.Equal(t, http.StatusBadRequest, status, "%s: %s", name, payload)
		require.NotContains(t, payload, marker, name)
		written := logs()[before:]
		require.Contains(t, written, tc.kind, "%s: 日志仍要能区分原因", name)
		require.False(t, strings.Contains(written, marker), "%s: 正文进入日志", name)
	}

	// 上游应答无法解析时，net/http 的错误同样引用原文。
	f.fake.configure(func() { f.fake.rawUploadResponse = line + "\r\n\r\n" })
	before := len(logs())
	status, payload := f.upload("alice", "x")
	require.Equal(t, http.StatusBadGateway, status, payload)
	written := logs()[before:]
	require.Contains(t, written, "upload_outcome_unknown")
	require.NotContains(t, payload+written, marker)
	require.Empty(t, f.repo.snapshot())
}

// 慢速下载只占用户槽位：账号槽位与推理共用的连接池都在拿到响应头后让出。
func TestOpenAIFilesSlowDownloadFreesAccountSlot(t *testing.T) {
	account := filesAccount(1, "k1", officialBase)
	account.Concurrency = 1
	f := newOpenAIFilesFixture(t, true, account)
	id := f.mustUpload("alice", "x")
	cache := &uploadSlotCache{}
	f.slots, f.userConcurrency = service.NewConcurrencyService(cache), 1
	f.restart()
	var duringHeaders atomic.Int64
	sent, release := make(chan struct{}), make(chan struct{})
	finish := sync.OnceFunc(func() { close(release) })
	t.Cleanup(finish) // 断言失败时也要放行，否则假上游无法关闭
	f.fake.contentHandler = func(w http.ResponseWriter, _ *http.Request) {
		duringHeaders.Store(cache.account.Load())
		_, _ = io.WriteString(w, "head")
		w.(http.Flusher).Flush()
		close(sent)
		<-release
		_, _ = io.WriteString(w, "tail")
	}
	done := make(chan string, 1)
	go func() {
		_, _, payload := f.do("alice", http.MethodGet, "/v1/files/"+id+"/content", "", nil)
		done <- payload
	}()
	<-sent
	require.Equal(t, int64(1), duringHeaders.Load(), "等待上游应答期间占用账号槽位")
	require.Eventually(t, func() bool { return cache.account.Load() == 0 }, 3*time.Second, 5*time.Millisecond, "传输期间不得占用账号槽位")
	require.Equal(t, int64(1), cache.user.Load(), "用户槽位保持到下载结束")
	require.Negative(t, f.fake.lastPoolID.Load(), "传输使用独立连接池，不占推理请求的连接")
	finish()
	require.Equal(t, "headtail", <-done)
	idle := func() bool { return cache.account.Load() == 0 && cache.user.Load() == 0 }
	require.Eventually(t, idle, 3*time.Second, 5*time.Millisecond)
	require.Equal(t, int64(1), cache.accountReleases.Load(), "只释放一次")

	f.fake.contentHandler = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadRequest) }
	status, _, _ := f.do("alice", http.MethodGet, "/v1/files/"+id+"/content", "", nil)
	require.Equal(t, http.StatusBadRequest, status)
	require.Eventually(t, idle, 3*time.Second, 5*time.Millisecond)
	require.Equal(t, int64(2), cache.accountReleases.Load())

	// 释放不能只依赖请求 context 结束时的兜底：这里的 context 永不取消。
	req := httptest.NewRequest(http.MethodGet, "/v1/files/"+id+"/content", nil)
	req.Header.Set("Authorization", "Bearer alice")
	w := httptest.NewRecorder()
	f.router.ServeHTTP(w, req)
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.True(t, idle(), "出错时也要释放")
}

// HTTP/2 不能劫持连接：截断的下载必须以重置流结束，不能让客户端以为完整。
func TestOpenAIFilesTruncatedDownloadFailsOverH2C(t *testing.T) {
	f := newOpenAIFilesFixture(t, true, filesAccount(1, "k1", officialBase))
	f.cfg.Server.H2C.Enabled = true
	id := f.mustUpload("alice", "x")
	addr := f.serveReal()
	protocols := new(http.Protocols)
	protocols.SetUnencryptedHTTP2(true)
	transport := &http.Transport{Protocols: protocols}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 10 * time.Second}
	get := func() (int, error) {
		req, _ := http.NewRequest(http.MethodGet, "http://"+addr+"/v1/files/"+id+"/content", nil)
		req.Header.Set("Authorization", "Bearer alice")
		resp, err := client.Do(req)
		if err != nil {
			return 0, err
		}
		defer func() { _ = resp.Body.Close() }()
		require.Equal(t, 2, resp.ProtoMajor)
		body, err := io.ReadAll(resp.Body)
		return len(body), err
	}
	for name, length := range map[string]string{"unknown length": "", "known length": "200000"} {
		f.fake.contentHandler = func(w http.ResponseWriter, _ *http.Request) {
			if length != "" {
				w.Header().Set("Content-Length", length)
			}
			_, _ = w.Write(make([]byte, 100_000))
			w.(http.Flusher).Flush()
			time.Sleep(100 * time.Millisecond)
			panic(http.ErrAbortHandler)
		}
		n, err := get()
		require.Error(t, err, "%s: 收到 %d 字节却没有错误", name, n)
	}
	f.fake.contentHandler = func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(make([]byte, 100_000)) }
	n, err := get()
	require.NoError(t, err, "正常下载不受影响，连接仍可用")
	require.Equal(t, 100_000, n)
}

// 账号换成另一个项目的 Key 后，上游看不到原来的文件：本地照常删除，但要留下可核对的记录。
func TestOpenAIFilesDeleteLogsMissingUpstreamCopy(t *testing.T) {
	f := newOpenAIFilesFixture(t, true, filesAccount(1, "k1", officialBase))
	kept, removed := f.mustUpload("alice", "x"), f.mustUpload("alice", "y")
	logs := captureOpenAIFilesLogs(t)
	status, _, payload := f.do("alice", http.MethodDelete, "/v1/files/"+removed, "", nil)
	require.Equal(t, http.StatusOK, status, payload)
	require.NotContains(t, logs(), "openai_files.upstream_copy_missing", "正常删除不告警")

	f.accounts.accounts[0].Credentials["api_key"] = "k9"
	status, _, payload = f.do("alice", http.MethodDelete, "/v1/files/"+kept, "", nil)
	require.Equal(t, http.StatusOK, status, payload)
	require.Contains(t, f.fake.fileIDs(), kept, "上游副本仍在")
	require.NotNil(t, f.repo.snapshot()[0].DeletedAt)
	_, entry, found := strings.Cut(logs(), "openai_files.upstream_copy_missing")
	require.True(t, found)
	require.Contains(t, entry, kept)
	require.Contains(t, entry, `"account_id":1`)
	require.NotContains(t, entry, "k9")
}

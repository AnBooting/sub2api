//go:build unit

package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const (
	videoTestToken   = "canary-token-7f3a"
	videoTestAccount = "canary-chatgpt-account"
	videoTestModel   = "gpt-6.3-astra"
)

// videoTestBackend 模拟 ChatGPT 后端：文件上传、托管视频工具与 codex/responses。
type videoTestBackend struct {
	mu        sync.Mutex
	requests  []videoTestRequest
	files     map[string][]byte // 文件标识 -> 内容
	owners    map[string]int64  // 文件标识 -> 上传账号
	calls     []gjson.Result    // tools/call 的参数
	gone      map[string]bool
	putErrors int           // 前 N 次 PUT 返回连接错误
	delay     time.Duration // 每次 tools/call 的耗时
	uploadURL string
	schema    string                         // 托管工具的 inputSchema.properties
	view      func(args gjson.Result) string // tools/call 的 result；nil 时使用默认分页
	respond   func(body []byte) *http.Response
}

type videoTestRequest struct {
	method, url, proxy string
	account            int64
	header             http.Header
	body               []byte
	redirectsDisabled  bool
}

func newVideoTestBackend() *videoTestBackend {
	return &videoTestBackend{files: map[string][]byte{}, owners: map[string]int64{}, gone: map[string]bool{}}
}

func videoTestResponse(status int, contentType, body string, headers ...string) *http.Response {
	h := http.Header{"Content-Type": []string{contentType}}
	for i := 0; i+1 < len(headers); i += 2 {
		h.Set(headers[i], headers[i+1])
	}
	return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(strings.NewReader(body))}
}

func (b *videoTestBackend) DoWithTLS(req *http.Request, proxy string, id int64, n int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return b.Do(req, proxy, id, n)
}

func (b *videoTestBackend) Do(req *http.Request, proxy string, accountID int64, _ int) (*http.Response, error) {
	var body []byte
	if req.Body != nil {
		var err error
		if body, err = io.ReadAll(req.Body); err != nil {
			return nil, err
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	target := req.URL.String()
	b.requests = append(b.requests, videoTestRequest{
		method: req.Method, url: target, proxy: proxy, account: accountID, header: req.Header.Clone(), body: body,
		redirectsDisabled: HTTPUpstreamRedirectsDisabled(req.Context()),
	})
	switch {
	case req.Method == http.MethodPut:
		if b.putErrors > 0 {
			b.putErrors--
			return nil, errors.New("tls: handshake failure for " + target)
		}
		b.files[strings.TrimPrefix(req.URL.Path, "/up/")] = body
		return videoTestResponse(201, "text/plain", ""), nil
	case target == "https://chatgpt.com/backend-api/files":
		id := fmt.Sprintf("file_%08d", len(b.owners)+1)
		b.owners[id] = accountID
		uploadURL := b.uploadURL
		if uploadURL == "" {
			uploadURL = "https://acct.blob.core.windows.net/up/" + id + "?sig=canary-signature"
		}
		return videoTestResponse(200, "application/json", fmt.Sprintf(
			`{"file_id":%q,"upload_url":%q,"upload_headers":{"x-ms-version":"2024","Authorization":"evil"}}`, id, uploadURL)), nil
	case strings.HasSuffix(target, "/uploaded"):
		return videoTestResponse(200, "application/json", `{"status":"success","download_url":"https://x/canary-download"}`), nil
	case target == "https://chatgpt.com/backend-api/ps/mcp":
		return b.mcp(gjson.ParseBytes(body), accountID)
	case strings.Contains(req.URL.Path, "/responses"):
		if b.respond == nil {
			return videoTestStream(videoTestMessage("ok")), nil
		}
		return b.respond(body), nil
	}
	return nil, fmt.Errorf("unexpected request %s %s", req.Method, target)
}

func (b *videoTestBackend) mcp(message gjson.Result, accountID int64) (*http.Response, error) {
	if !message.Get("id").Exists() {
		return videoTestResponse(202, "application/json", ""), nil
	}
	result := ""
	switch message.Get("method").String() {
	case "initialize":
		result = `{"protocolVersion":"2025-06-18"}`
	case "tools/list":
		schema := `{}`
		if b.schema != "" {
			schema = `{"type":"object","properties":` + b.schema + `}`
		}
		result = `{"tools":[{"name":"video_understanding.video_view","inputSchema":` + schema + `,"_meta":{"_codex_apps":{"resource_uri":"/published/uri"}}}]}`
	case "tools/call":
		if b.delay > 0 {
			time.Sleep(b.delay)
		}
		args := message.Get("params.arguments")
		b.calls = append(b.calls, args)
		id := strings.TrimPrefix(args.Get("source_ref").String(), "sediment://")
		switch {
		case b.gone[id] || b.files[id] == nil || b.owners[id] != accountID:
			result = `{"isError":true,"content":[{"type":"text","text":"Use the selected upload's sediment:// pointer or the exact source_ref returned by get_metadata."}]}`
		case b.view != nil:
			result = b.view(args)
		default:
			result = videoTestPages(id, args)
		}
	}
	reply := fmt.Sprintf("event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":%s}\n\n", message.Get("id").Raw, result)
	return videoTestResponse(200, "text/event-stream", reply, "Mcp-Session-Id", "sess-canary"), nil
}

// videoTestPages 与真实后端的实测一致：声音只在最后一页，之前各页 audio_status 为 pending；只请求声音时
// 一页返回。
func videoTestPages(id string, args gjson.Result) string {
	if args.Get("modalities").Raw == `["audio"]` {
		return `{"content":[{"type":"text","text":"{\"has_audio\":true,\"audio_status\":\"present\",\"next_cursor\":null}"},{"type":"audio","mimeType":"audio/wav","data":"QVVESU8="}]}`
	}
	if args.Get("cursor").String() == "page-2" {
		return `{"content":[{"type":"text","text":"{\"has_audio\":true,\"audio_status\":\"present\",\"next_cursor\":null}"},{"type":"audio","mimeType":"audio/wav","data":"QVVESU8="}]}`
	}
	return `{"content":[{"type":"text","text":"{\"source\":\"sediment://` + id + `\",\"has_audio\":true,\"audio_status\":\"pending\",\"next_cursor\":\"page-2\"}"},` +
		`{"type":"text","text":"t=0 of ` + id + `"},{"type":"image","mimeType":"image/jpeg","data":"RlJBTUUw"},` +
		`{"type":"text","text":"t=1"},{"type":"image","mimeType":"image/jpeg","data":"RlJBTUUx"}]}`
}

func (b *videoTestBackend) find(match func(videoTestRequest) bool) []videoTestRequest {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []videoTestRequest
	for _, r := range b.requests {
		if match(r) {
			out = append(out, r)
		}
	}
	return out
}

func (b *videoTestBackend) uploads() int {
	return len(b.find(func(r videoTestRequest) bool { return r.method == http.MethodPut }))
}

func (b *videoTestBackend) lastInference(t *testing.T) gjson.Result {
	t.Helper()
	sent := b.find(func(r videoTestRequest) bool { return strings.Contains(r.url, "/responses") })
	require.NotEmpty(t, sent)
	return gjson.ParseBytes(sent[len(sent)-1].body)
}

func videoTestStream(items ...string) *http.Response {
	var sse strings.Builder
	event := func(payload string) {
		sse.WriteString("event: " + gjson.Get(payload, "type").String() + "\ndata: " + payload + "\n\n")
	}
	event(`{"type":"response.created","response":{"id":"resp_1"}}`)
	for i, item := range items {
		event(fmt.Sprintf(`{"type":"response.output_item.added","output_index":%d,"item":%s}`, i, item))
		if gjson.Get(item, "type").String() == "function_call" {
			event(fmt.Sprintf(`{"type":"response.function_call_arguments.delta","output_index":%d,"item_id":%q,"delta":"{"}`, i, gjson.Get(item, "id").String()))
			event(fmt.Sprintf(`{"type":"response.function_call_arguments.done","output_index":%d,"item_id":%q,"arguments":"{}"}`, i, gjson.Get(item, "id").String()))
		}
		event(fmt.Sprintf(`{"type":"response.output_item.done","output_index":%d,"item":%s}`, i, item))
	}
	event(`{"type":"response.completed","response":{"id":"resp_1","output":[` + strings.Join(items, ",") +
		`],"usage":{"input_tokens":1234,"input_tokens_details":{"cached_tokens":1000},"output_tokens":7,"total_tokens":1241}}}`)
	// 真实的 ChatGPT 后端返回 SSE 时不带 Content-Type。
	return videoTestResponse(200, "", sse.String())
}

func videoTestMessage(text string) string {
	return fmt.Sprintf(`{"type":"message","id":"msg_1","role":"assistant","status":"completed","content":[{"type":"output_text","text":%q}]}`, text)
}

func videoTestCall(callID, arguments string) string {
	return fmt.Sprintf(`{"type":"function_call","id":"fc_%s","call_id":%q,"name":"video_view","arguments":%q,"status":"completed"}`, callID, callID, arguments)
}

// videoTestFileCache 是带 CodexVideoFileCache 能力的缓存桩。
type videoTestFileCache struct {
	GatewayCache
	mu    sync.Mutex
	files map[string]string
	ttl   time.Duration

	permits   map[string]string // 直传许可，键为令牌摘要
	permitTTL time.Duration
	permitErr error
	fileErr   error
}

func (f *videoTestFileCache) key(user, account int64, sha string) string {
	return fmt.Sprintf("%d:%d:%s", user, account, sha)
}
func (f *videoTestFileCache) GetCodexVideoFile(_ context.Context, user, account int64, sha string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.files[f.key(user, account, sha)], nil
}
func (f *videoTestFileCache) SetCodexVideoFile(_ context.Context, user, account int64, sha, id string, ttl time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fileErr != nil {
		return f.fileErr
	}
	f.files[f.key(user, account, sha)], f.ttl = id, ttl
	return nil
}
func (f *videoTestFileCache) DeleteCodexVideoFile(_ context.Context, user, account int64, sha string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.files, f.key(user, account, sha))
	return nil
}

// videoTestConfig 使用 viper 的生产默认值，只打开本功能。
func videoTestConfig(t *testing.T) *config.Config {
	t.Helper()
	viper.Reset()
	t.Cleanup(viper.Reset)
	t.Setenv("DATA_DIR", t.TempDir())
	cfg, err := config.LoadForBootstrap()
	require.NoError(t, err)
	require.False(t, cfg.Gateway.CodexVideoViewEnabled, "默认关闭")
	require.Equal(t, int64(10<<20), cfg.Gateway.CodexVideoViewMaxBytes)
	require.Equal(t, 10, cfg.Gateway.StreamKeepaliveInterval)
	cfg.Gateway.CodexVideoViewEnabled = true
	return cfg
}

type videoTestEnv struct {
	t       *testing.T
	backend *videoTestBackend
	cache   *videoTestFileCache
	svc     *OpenAIGatewayService
	cfg     *config.Config
}

func newVideoTestEnv(t *testing.T) *videoTestEnv {
	gin.SetMode(gin.TestMode)
	delay := codexVideoRetryDelay
	codexVideoRetryDelay = time.Millisecond
	t.Cleanup(func() { codexVideoRetryDelay = delay })
	e := &videoTestEnv{t: t, backend: newVideoTestBackend(), cfg: videoTestConfig(t),
		cache: &videoTestFileCache{GatewayCache: &stubGatewayCache{}, files: map[string]string{}}}
	e.restart()
	return e
}

// restart 模拟网关重启或换到另一个实例：进程内缓存清空，Redis 保留。
func (e *videoTestEnv) restart() {
	e.svc = &OpenAIGatewayService{cfg: e.cfg, httpUpstream: e.backend, cache: e.cache, responseHeaderFilter: compileResponseHeaderFilter(e.cfg)}
}

func videoTestOAuthAccount(id int64) *Account {
	return &Account{
		ID: id, Name: "acc", Platform: PlatformOpenAI, Type: AccountTypeOAuth, Concurrency: 1,
		Credentials: map[string]any{"access_token": videoTestToken, "chatgpt_account_id": videoTestAccount},
		Status:      StatusActive, Schedulable: true, RateMultiplier: f64p(1),
	}
}

type videoTestSend struct {
	user    int64
	account *Account
	path    string
	header  map[string]string
	ws      bool
}

// send 走生产入口顺序：先还原历史，再转发。
func (e *videoTestEnv) send(body []byte, opts videoTestSend) (*httptest.ResponseRecorder, *OpenAIForwardResult, error) {
	e.t.Helper()
	if opts.account == nil {
		opts.account = videoTestOAuthAccount(1)
	}
	if opts.user == 0 {
		opts.user = 10
	}
	if opts.path == "" {
		opts.path = "/v1/responses"
	}
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, opts.path, nil)
	c.Request.Header.Set("User-Agent", "codex_cli_rs/0.180.0 (Linux 6.1; x86_64) xterm")
	c.Request.Header.Set("originator", "codex_cli_rs")
	for k, v := range opts.header {
		c.Request.Header.Set(k, v)
	}
	c.Set("api_key", &APIKey{ID: 100 + opts.user, UserID: opts.user})
	transport := OpenAIClientTransportHTTP
	if opts.ws {
		transport = OpenAIClientTransportWS
	}
	SetOpenAIClientTransport(c, transport)
	result, err := e.svc.Forward(context.Background(), c, opts.account, RestoreCodexVideoHistory(c, body))
	return rec, result, err
}

func videoTestBody(items ...string) []byte {
	head := []string{
		`{"type":"additional_tools","id":"at_01a2ac3bc0407b82b4de2a4fe9c7ce32","role":"developer","tools":[{"type":"namespace","name":"functions","description":"","tools":[{"type":"custom","name":"exec","description":"Run JavaScript. - ` + "`audio(audioUrlOrItem: string)`" + `"},{"type":"function","name":"wait","parameters":{"type":"object","properties":{}}}]}]}`,
		`{"type":"message","role":"developer","content":[{"type":"input_text","text":"You are Codex."}]}`,
		`{"type":"message","role":"user","content":[{"type":"input_text","text":"Review clip.mp4"}]}`,
	}
	return []byte(`{"model":"` + videoTestModel + `","stream":true,"store":false,"instructions":"base","prompt_cache_key":"k","input":[` +
		strings.Join(append(head, items...), ",") + `]}`)
}

// videoTestMP4 返回带 moov/mvhd 的最小 MP4，时长 8 秒；seed 使内容各不相同。
func videoTestMP4(seed string) []byte {
	mvhd := make([]byte, 100)
	mvhd[14], mvhd[15] = 3, 232 // timescale 1000
	mvhd[18], mvhd[19] = 0x1f, 0x40
	box := func(kind string, body []byte) []byte {
		n := len(body) + 8
		return append([]byte{byte(n >> 24), byte(n >> 16), byte(n >> 8), byte(n), kind[0], kind[1], kind[2], kind[3]}, body...)
	}
	data := box("ftyp", []byte("isom0000"))
	data = append(data, box("moov", box("mvhd", mvhd))...)
	return append(data, box("mdat", []byte(strings.Repeat(seed, 40)))...)
}

func videoTestAudioPart(video []byte) string {
	raw := append(codexVideoWAVHeader(int64(len(video))), video...)
	raw = append(raw, make([]byte, (4-len(video)%4)%4)...)
	return `{"type":"input_audio","audio_url":"data:audio/wav;base64,` + base64.StdEncoding.EncodeToString(raw) + `"}`
}

func videoTestOutput(callID string, video []byte) string {
	return fmt.Sprintf(`{"type":"custom_tool_call_output","call_id":%q,"output":[{"type":"input_text","text":"Script completed"},{"type":"input_text","text":"{\"video_view_bytes\":%d}"},%s]}`,
		callID, len(video), videoTestAudioPart(video))
}

// execCalls 取出客户端收到的 exec 调用（与 Codex 一样只看 output_item.done）。
func execCalls(rec *httptest.ResponseRecorder) []string {
	var out []string
	for _, line := range strings.Split(rec.Body.String(), "\n") {
		data, ok := strings.CutPrefix(line, "data: ")
		if ok && gjson.Get(data, "type").String() == "response.output_item.done" && gjson.Get(data, "item.type").String() == "custom_tool_call" {
			out = append(out, gjson.Get(data, "item").Raw)
		}
	}
	return out
}

func videoTestExecCall(t *testing.T, callID, arguments string) string {
	t.Helper()
	script, err := codexVideoScript{maxBytes: 10 << 20}.build(callID, arguments)
	require.NoError(t, err)
	raw, err := json.Marshal(map[string]any{"type": "custom_tool_call", "id": "ctc_" + callID, "call_id": callID, "name": "exec", "status": "completed", "input": script})
	require.NoError(t, err)
	return string(raw)
}

func inputItems(body gjson.Result, kind string) []gjson.Result {
	var out []gjson.Result
	for _, item := range body.Get("input").Array() {
		if item.Get("type").String() == kind {
			out = append(out, item)
		}
	}
	return out
}

func requireNoVideoLeak(t *testing.T, sent string, video []byte) {
	t.Helper()
	require.NotContains(t, sent, codexVideoMarker, "脚本不得发往上游")
	require.NotContains(t, sent, "video_view_bytes")
	require.NotContains(t, sent, codexVideoWAVSignature, "WAV 封装不得发往上游")
	require.NotContains(t, sent, base64.StdEncoding.EncodeToString(video)[:60], "视频内容不得发往上游")
}

func TestCodexVideoFullFlow(t *testing.T) {
	for _, passthrough := range []bool{false, true} {
		t.Run(fmt.Sprintf("passthrough=%v", passthrough), func(t *testing.T) {
			logs, restoreLogs := captureStructuredLog(t)
			defer restoreLogs()
			e := newVideoTestEnv(t)
			account := videoTestOAuthAccount(1)
			proxyID := int64(5)
			account.ProxyID, account.Proxy = &proxyID, &Proxy{ID: 5, Protocol: "http", Host: "proxy.test", Port: 8080}
			if passthrough {
				account.Extra = map[string]any{"openai_passthrough": true}
			}
			opts := videoTestSend{account: account}
			arguments := `{"path": "my clip's 视频.mp4", "fps": 2}`
			e.backend.respond = func([]byte) *http.Response {
				return videoTestStream(videoTestMessage("I will upload it."), videoTestCall("call_1", arguments),
					`{"type":"custom_tool_call","id":"ctc_9","call_id":"call_9","name":"exec","input":"text(1)","status":"completed"}`)
			}

			// 第一轮：上游看到工具与说明，客户端只看到 exec。
			rec, result, err := e.send(videoTestBody(), opts)
			require.NoError(t, err)
			require.Equal(t, 1234, result.Usage.InputTokens, "usage 原样记录")
			require.Equal(t, 1000, result.Usage.CacheReadInputTokens)
			sent := e.backend.lastInference(t)
			require.Equal(t, "video_view", sent.Get(`input.0.tools.0.tools.2.name`).String())
			require.Contains(t, sent.Get("input.2.content.0.text").String(), "tell the user that the file will be uploaded")
			require.Equal(t, "user", sent.Get("input.3.role").String())
			require.NotContains(t, rec.Body.String(), `"name":"video_view"`)
			require.NotContains(t, rec.Body.String(), "function_call_arguments")
			calls := execCalls(rec)
			require.Len(t, calls, 2)
			require.Equal(t, "call_1", gjson.Get(calls[0], "call_id").String())
			require.Equal(t, "ctc_call_1", gjson.Get(calls[0], "id").String())
			require.Equal(t, "text(1)", gjson.Get(calls[1], "input").String(), "普通 exec 调用不受影响")

			// 第二轮：exec 调用与输出被换回 video_view 及其结果。
			video := videoTestMP4("a")
			history := []string{calls[0], calls[1], videoTestOutput("call_1", video), `{"type":"custom_tool_call_output","call_id":"call_9","output":"1"}`}
			_, _, err = e.send(videoTestBody(history...), opts)
			require.NoError(t, err)
			sent = e.backend.lastInference(t)
			requireNoVideoLeak(t, sent.Raw, video)
			call := inputItems(sent, "function_call")
			require.Len(t, call, 1)
			require.Equal(t, arguments, call[0].Get("arguments").String(), "参数逐字还原")
			require.Equal(t, "functions", call[0].Get("namespace").String())
			output := inputItems(sent, "function_call_output")[0].Get("output")
			var kinds []string
			for _, part := range output.Array() {
				kinds = append(kinds, part.Get("type").String())
			}
			require.Equal(t, []string{"input_text", "input_text", "input_image", "input_text", "input_image", "input_text", "input_audio", "input_text"}, kinds)
			require.Equal(t, "data:audio/wav;base64,QVVESU8=", output.Get("6.audio_url").String(), "第二页的声音不丢")
			require.NotContains(t, sent.Raw, "file_0000", "文件标识不进入对话")
			require.Len(t, inputItems(sent, "custom_tool_call_output"), 1)

			require.Len(t, e.backend.calls, 2)
			require.JSONEq(t, `{"source_ref":"sediment://file_00000001","start":0,"end":8,"fps":2,"resolution":360,"modalities":["frames","audio"]}`, e.backend.calls[0].Raw)
			require.Equal(t, video, e.backend.files["file_00000001"], "上传内容与原文件一致")
			for _, r := range e.backend.requests {
				require.Equal(t, "http://proxy.test:8080", r.proxy)
				if strings.Contains(r.url, "/codex/responses") {
					continue
				}
				require.True(t, r.redirectsDisabled)
				if r.method == http.MethodPut {
					require.Empty(t, r.header.Get("Authorization"), "凭据不得发往对象存储")
					require.Empty(t, r.header.Get("ChatGPT-Account-ID"))
					require.Empty(t, r.header.Get("originator"))
					require.Equal(t, "2024", r.header.Get("x-ms-version"))
				} else {
					require.Equal(t, "Bearer "+videoTestToken, r.header.Get("Authorization"))
					require.Equal(t, videoTestAccount, r.header.Get("ChatGPT-Account-ID"))
					require.Equal(t, resolveCodexOutboundIdentity("").userAgent, r.header.Get("User-Agent"))
				}
			}
			require.Equal(t, 24*time.Hour, e.cache.ttl)

			// 第三轮重放：逐字节一致，且不再访问工具。
			_, _, err = e.send(videoTestBody(append(history, videoTestMessage("done"))...), opts)
			require.NoError(t, err)
			require.Equal(t, output.Raw, inputItems(e.backend.lastInference(t), "function_call_output")[0].Get("output").Raw)
			require.Len(t, e.backend.calls, 2)

			// 重启：进程内缓存为空，凭 Redis 中的文件标识重新调用工具，不重复上传。
			e.restart()
			_, _, err = e.send(videoTestBody(history...), opts)
			require.NoError(t, err)
			require.Equal(t, output.Raw, inputItems(e.backend.lastInference(t), "function_call_output")[0].Get("output").Raw)
			require.Len(t, e.backend.calls, 4)
			require.Equal(t, 1, e.backend.uploads())

			// 文件在后端已不存在：重新上传一次。
			e.restart()
			e.backend.gone["file_00000001"] = true
			_, _, err = e.send(videoTestBody(history...), opts)
			require.NoError(t, err)
			require.Equal(t, 2, e.backend.uploads())
			require.Contains(t, e.backend.lastInference(t).Raw, "QVVESU8=")

			for _, secret := range []string{videoTestToken, videoTestAccount, "canary-signature", "canary-download", "file_0000", "sess-canary",
				"QVVESU8=", "RlJBTUUw", "视频.mp4", base64.StdEncoding.EncodeToString(video)[:40]} {
				require.False(t, logs.contains(secret), "日志中出现 %q", secret)
			}
			require.True(t, logs.contains("openai.codex_video_view"))
		})
	}
}

func (s *inMemoryLogSink) contains(text string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, event := range s.events {
		if event != nil && strings.Contains(event.Message+fmt.Sprint(event.Fields), text) {
			return true
		}
	}
	return false
}

func TestCodexVideoIsolationAndAccountSwitch(t *testing.T) {
	e := newVideoTestEnv(t)
	video := videoTestMP4("secret")
	history := videoTestBody(videoTestExecCall(t, "call_1", `{"path":"a.mp4"}`), videoTestOutput("call_1", video))
	_, _, err := e.send(history, videoTestSend{user: 10})
	require.NoError(t, err)
	require.Equal(t, 1, e.backend.uploads())

	// 另一个用户提交相同内容：不使用前一个用户的结果或文件。
	_, _, err = e.send(history, videoTestSend{user: 11})
	require.NoError(t, err)
	require.Equal(t, 2, e.backend.uploads())
	require.Equal(t, "sediment://file_00000002", e.backend.calls[2].Get("source_ref").String())

	// 换号：上传到新账号，并使用新账号的标识。
	_, _, err = e.send(history, videoTestSend{user: 10, account: videoTestOAuthAccount(2)})
	require.NoError(t, err)
	require.Equal(t, 3, e.backend.uploads())
	require.Equal(t, int64(2), e.backend.owners["file_00000003"])
	require.Contains(t, e.backend.lastInference(t).Raw, "QVVESU8=")

	// 伪造头注释指向别人的调用或文件：键取自认证用户与实际内容，只会得到自己的结果。
	other := videoTestMP4("other")
	_, _, err = e.send(videoTestBody(videoTestExecCall(t, "call_1", `{"path":"a.mp4","source_ref":"sediment://file_00000001","user_id":10}`), videoTestOutput("call_1", other)), videoTestSend{user: 12})
	require.NoError(t, err)
	require.Equal(t, 4, e.backend.uploads())
	require.Equal(t, "sediment://file_00000004", e.backend.calls[len(e.backend.calls)-1].Get("source_ref").String())
}

// 同一次请求内从一个账号换到另一个账号：历史中的视频仍然可用。
func TestCodexVideoFailoverWithinOneRequest(t *testing.T) {
	e := newVideoTestEnv(t)
	e.cfg.Gateway.StreamKeepaliveInterval = 1
	e.cfg.Gateway.OpenAIFirstOutputTimeoutSeconds = 2 // 短于视频步骤：首包超时不得把它算进去
	e.backend.delay = 1200 * time.Millisecond
	video := videoTestMP4("f")
	body := videoTestBody(videoTestExecCall(t, "call_1", `{"path":"a.mp4"}`), videoTestOutput("call_1", video))
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Request.Header.Set("User-Agent", "codex_cli_rs/0.180.0 (Linux 6.1; x86_64)")
	c.Set("api_key", &APIKey{ID: 1, UserID: 10})
	SetOpenAIClientTransport(c, OpenAIClientTransportHTTP)
	budgetCtx, budget := EnsureRequestAttemptBudget(context.Background(), 16, time.Minute, time.Time{})
	deadline := budget.Deadline()
	body = RestoreCodexVideoHistory(c, body)

	before := OpenAICompactKeepaliveAdjustedWrittenSize(c)
	e.backend.respond = func([]byte) *http.Response {
		return videoTestResponse(429, "application/json", `{"error":{"type":"usage_limit_reached","message":"limit"}}`)
	}
	_, err := e.svc.Forward(budgetCtx, c, videoTestOAuthAccount(1), body)
	var failover *UpstreamFailoverError
	require.ErrorAs(t, err, &failover)
	require.Contains(t, rec.Body.String(), ": keepalive\n\n", "视频步骤期间保持连接")
	require.Equal(t, before, OpenAICompactKeepaliveAdjustedWrittenSize(c), "心跳不算语义输出，仍可换号")
	require.Equal(t, 1, budget.Used(), "上传与工具调用不占推理发送次数")
	require.Greater(t, budget.Deadline().Sub(deadline), 2*time.Second, "视频步骤的耗时不计入推理预算")

	e.backend.respond = nil
	_, err = e.svc.Forward(budgetCtx, c, videoTestOAuthAccount(2), body)
	require.NoError(t, err)
	require.Equal(t, 2, e.backend.uploads())
	require.Contains(t, e.backend.lastInference(t).Raw, "QVVESU8=")
	require.Contains(t, rec.Body.String(), "response.completed")
	require.Equal(t, 2, budget.Used())
}

// 心跳已把响应提交为 200 后，上游的确定性错误必须以 response.failed 返回，而不是混入 JSON。
func TestCodexVideoErrorAfterKeepalive(t *testing.T) {
	for _, passthrough := range []bool{false, true} {
		e := newVideoTestEnv(t)
		e.cfg.Gateway.StreamKeepaliveInterval = 1
		e.backend.delay = 1200 * time.Millisecond
		e.backend.respond = func([]byte) *http.Response {
			return videoTestResponse(400, "application/json", `{"error":{"type":"invalid_request_error","code":"bad_thing","message":"nope"}}`)
		}
		account := videoTestOAuthAccount(1)
		if passthrough {
			account.Extra = map[string]any{"openai_passthrough": true}
		}
		// 没有心跳时客户端收到的错误文案，作为对照。
		plain, _, err := e.send(videoTestBody(), videoTestSend{account: account})
		require.Error(t, err)
		require.Equal(t, 400, plain.Code)
		message := gjson.Get(plain.Body.String(), "error.message").String()
		require.NotEmpty(t, message)
		rec, _, err := e.send(videoTestBody(videoTestExecCall(t, "call_1", `{"path":"a.mp4"}`), videoTestOutput("call_1", videoTestMP4("k"))), videoTestSend{account: account})
		require.Error(t, err)
		require.Equal(t, 200, rec.Code)
		rest := strings.ReplaceAll(rec.Body.String(), ": keepalive\n\n", "")
		require.True(t, strings.HasPrefix(rest, "event: response.failed\ndata: "), rest)
		require.Equal(t, 1, strings.Count(rest, "event:"))
		require.Equal(t, message, gjson.Get(strings.TrimPrefix(rest, "event: response.failed\ndata: "), "response.error.message").String())
	}
}

func TestCodexVideoUploadRetryAndFailure(t *testing.T) {
	e := newVideoTestEnv(t)
	body := videoTestBody(videoTestExecCall(t, "call_1", `{"path":"a.mp4"}`), videoTestOutput("call_1", videoTestMP4("r")))
	e.backend.putErrors = 2
	_, _, err := e.send(body, videoTestSend{})
	require.NoError(t, err)
	require.Equal(t, 3, e.backend.uploads(), "连接失败最多重试两次")
	require.Contains(t, e.backend.lastInference(t).Raw, "QVVESU8=")

	e = newVideoTestEnv(t)
	e.backend.putErrors = 100
	_, _, err = e.send(body, videoTestSend{})
	require.NoError(t, err)
	require.Equal(t, 3, e.backend.uploads())
	output := inputItems(e.backend.lastInference(t), "function_call_output")[0].Get("output").String()
	require.Equal(t, "video_view failed: upload: connection failed"+codexVideoOptions, output)
	e.backend.putErrors = 0
	_, _, err = e.send(body, videoTestSend{})
	require.NoError(t, err)
	require.Equal(t, output, inputItems(e.backend.lastInference(t), "function_call_output")[0].Get("output").String(), "同一调用重放时输出不变")

	for _, target := range []string{"http://a.blob.core.windows.net/x", "https://blob.core.windows.net.evil.io/x", "https://evil.io/x?.oaiusercontent.com",
		"https://u@a.blob.core.windows.net/x", "https://a.blob.core.windows.net:8443/x", "https://chatgpt.com/x", "https://.oaiusercontent.com/"} {
		e = newVideoTestEnv(t)
		e.backend.uploadURL = target
		_, _, err = e.send(body, videoTestSend{})
		require.NoError(t, err)
		require.Zero(t, e.backend.uploads(), target)
		require.Contains(t, e.backend.lastInference(t).Raw, "the upload host is not allowed")
	}
}

// 画面分页因上限或错误提前结束时，声音单独取回；任何缺失都写进结果。
func TestCodexVideoAudioSurvivesPaging(t *testing.T) {
	body := videoTestBody(videoTestExecCall(t, "call_1", `{"path":"a.mp4"}`), videoTestOutput("call_1", videoTestMP4("p")))
	frame := func(cursor string) string {
		return `{"content":[{"type":"image","mimeType":"image/png","data":"QUJD"},{"type":"text","text":"{\"has_audio\":true,\"audio_status\":\"pending\",\"next_cursor\":\"` + cursor + `\"}"}]}`
	}
	fail := `{"isError":true,"content":[{"type":"text","text":"boom"}]}`
	audioOnly := func(args gjson.Result) bool { return args.Get("modalities").Raw == `["audio"]` }
	for name, tc := range map[string]struct {
		view  func(args gjson.Result, page int) string
		calls int
		want  []string
		audio bool
	}{
		"page cap": {func(args gjson.Result, page int) string {
			if audioOnly(args) {
				return videoTestPages("", args)
			}
			return frame(fmt.Sprint("p", page))
		}, 9, []string{"the current limit of 8 allows", "This result is incomplete"}, true},
		"cursor fails": {func(args gjson.Result, page int) string {
			switch {
			case audioOnly(args):
				return videoTestPages("", args)
			case args.Get("cursor").Exists():
				return fail
			}
			return frame("n")
		}, 3, []string{"a later result page failed: boom", "QUJD"}, true},
		"audio fails too": {func(args gjson.Result, page int) string {
			if audioOnly(args) || args.Get("cursor").Exists() {
				return fail
			}
			return frame("n")
		}, 3, []string{"the audio could not be retrieved (boom)", "QUJD"}, false},
		"cursor fails, no audio metadata": {func(args gjson.Result, page int) string {
			switch {
			case audioOnly(args):
				return videoTestPages("", args)
			case args.Get("cursor").Exists():
				return fail
			}
			return `{"content":[{"type":"image","mimeType":"image/png","data":"QUJD"},{"type":"text","text":"{\"next_cursor\":\"n\"}"}]}`
		}, 3, []string{"a later result page failed: boom"}, true},
		"no soundtrack": {func(gjson.Result, int) string {
			return `{"content":[{"type":"image","mimeType":"image/png","data":"QUJD"},{"type":"text","text":"{\"has_audio\":false,\"audio_status\":\"not_requested\",\"next_cursor\":null}"}]}`
		}, 1, []string{"This video has no soundtrack."}, false},
	} {
		t.Run(name, func(t *testing.T) {
			e, page := newVideoTestEnv(t), 0
			e.backend.view = func(args gjson.Result) string { page++; return tc.view(args, page) }
			_, _, err := e.send(body, videoTestSend{})
			require.NoError(t, err)
			require.Len(t, e.backend.calls, tc.calls)
			sent := e.backend.lastInference(t).Raw
			for _, want := range tc.want {
				require.Contains(t, sent, want)
			}
			require.Equal(t, tc.audio, strings.Contains(sent, "QVVESU8="))
			if tc.audio {
				last := e.backend.calls[tc.calls-1]
				require.JSONEq(t, `{"source_ref":"sediment://file_00000001","start":0,"end":8,"modalities":["audio"]}`, last.Raw, "同一范围，不带游标")
			}
		})
	}
	// 只要画面时不额外请求声音。
	e := newVideoTestEnv(t)
	e.cfg.Gateway.CodexVideoViewLimits = map[string]int64{"max_result_pages": 1}
	e.backend.view = func(gjson.Result) string { return frame("n") }
	_, _, err := e.send(videoTestBody(videoTestExecCall(t, "call_1", `{"path":"a","modalities":["frames"]}`), videoTestOutput("call_1", videoTestMP4("p"))), videoTestSend{})
	require.NoError(t, err)
	require.Len(t, e.backend.calls, 1)
}

// 不完整的结果只供原调用重放；同样参数的新调用会重新读取，不会拿到缺少声音的缓存。
func TestCodexVideoIncompleteResultIsNotReused(t *testing.T) {
	e := newVideoTestEnv(t)
	arguments := `{"path":"a.mp4","modalities":["audio"]}`
	video, broken := videoTestMP4("i"), true
	e.backend.view = func(args gjson.Result) string {
		if broken {
			return `{"content":[{"type":"text","text":"{\"has_audio\":true,\"audio_status\":\"pending\",\"next_cursor\":null}"}]}`
		}
		return videoTestPages("", args)
	}
	first := []string{videoTestExecCall(t, "call_1", arguments), videoTestOutput("call_1", video)}
	_, _, err := e.send(videoTestBody(first...), videoTestSend{})
	require.NoError(t, err)
	before := inputItems(e.backend.lastInference(t), "function_call_output")[0].Raw
	require.Contains(t, before, "the audio could not be retrieved")
	calls := len(e.backend.calls)

	broken = false
	_, _, err = e.send(videoTestBody(append(first, videoTestExecCall(t, "call_2", arguments), videoTestMarker("call_2", videoTestDigest(video)))...), videoTestSend{})
	require.NoError(t, err)
	outputs := inputItems(e.backend.lastInference(t), "function_call_output")
	require.Equal(t, before, outputs[0].Raw, "原调用重放时逐字节不变")
	require.Contains(t, outputs[1].Raw, "QVVESU8=")
	require.Len(t, e.backend.calls, calls+1)
}

// 无法得知时长且没有给出 end 时只读取开头一段，必须告诉模型。
func TestCodexVideoUnknownDurationIsStated(t *testing.T) {
	e := newVideoTestEnv(t)
	video := []byte("\x1a\x45\xdf\xa3" + strings.Repeat("no moov here", 20))
	output := func(arguments string) string {
		_, _, err := e.send(videoTestBody(videoTestExecCall(t, "call_1", arguments), videoTestOutput("call_1", video)), videoTestSend{})
		require.NoError(t, err)
		return inputItems(e.backend.lastInference(t), "function_call_output")[0].Get("output").Raw
	}
	require.NotContains(t, output(`{"path":"a.webm","end":10}`), "length of the video")
	require.Contains(t, output(`{"path":"a.webm"}`), "The length of the video is unknown, so only 0 to 10 seconds were read")
}

// 总时间用尽时，尚未尝试的旧结果标明未加载且不缓存，下一次请求继续补齐。
func TestCodexVideoOutOfTimeResultsAreLoadedLater(t *testing.T) {
	previous := codexVideoStepTimeout
	codexVideoStepTimeout = 150 * time.Millisecond
	defer func() { codexVideoStepTimeout = previous }()
	e := newVideoTestEnv(t)
	e.backend.delay = 100 * time.Millisecond // 两页共 200 毫秒
	body := videoTestBody(videoTestExecCall(t, "call_1", `{"path":"a","end":1}`), videoTestExecCall(t, "call_2", `{"path":"a","end":2}`),
		videoTestOutput("call_1", videoTestMP4("t")), videoTestOutput("call_2", videoTestMP4("t")))
	_, _, err := e.send(body, videoTestSend{})
	require.NoError(t, err)
	outputs := inputItems(e.backend.lastInference(t), "function_call_output")
	require.Contains(t, outputs[0].Raw, "NOT LOADED")
	require.Contains(t, outputs[1].Raw, "QVVESU8=")
	_, _, err = e.send(body, videoTestSend{})
	require.NoError(t, err)
	require.Contains(t, inputItems(e.backend.lastInference(t), "function_call_output")[0].Raw, "QVVESU8=")
}

// 未知文件的实测错误文本触发一次重新上传；再次失败则交给模型。
func TestCodexVideoUnknownFileIsUploadedOnce(t *testing.T) {
	e := newVideoTestEnv(t)
	video := videoTestMP4("u")
	e.cache.files[e.cache.key(10, 1, videoTestDigest(video))] = `{"id":"file_stale0000","size":9,"duration":8}`
	body := videoTestBody(videoTestExecCall(t, "call_1", `{"path":"a.mp4"}`), videoTestOutput("call_1", video))
	_, _, err := e.send(body, videoTestSend{})
	require.NoError(t, err)
	require.Equal(t, 1, e.backend.uploads())
	require.Contains(t, e.backend.lastInference(t).Raw, "QVVESU8=")

	e = newVideoTestEnv(t)
	e.cache.files[e.cache.key(10, 1, videoTestDigest(video))] = `{"id":"file_stale0000","size":9,"duration":8}`
	e.backend.gone["file_00000001"] = true
	_, _, err = e.send(body, videoTestSend{})
	require.NoError(t, err)
	require.Equal(t, 1, e.backend.uploads())
	require.Len(t, e.backend.calls, 2)
	require.Contains(t, e.backend.lastInference(t).Raw, "video_view failed: the video tool does not recognize the uploaded file")
}

// 同一文件的并发首次读取只上传一次；发起上传的客户端断开也不影响其他请求。
func TestCodexVideoConcurrentUploadsCollapse(t *testing.T) {
	for _, cancelFirst := range []bool{false, true} {
		e := newVideoTestEnv(t)
		started, proceed := make(chan struct{}), make(chan struct{})
		var once sync.Once
		e.svc.httpUpstream = &videoGateBackend{videoTestBackend: e.backend, onPut: func() { once.Do(func() { close(started) }); <-proceed }}
		video := videoTestMP4("c")
		file, _ := parseCodexVideoFile(gjson.Get(videoTestAudioPart(video), "audio_url").String())
		source := &codexVideoSource{digest: videoTestDigest(video), file: file, size: file.size, duration: 8}
		account, settings := videoTestOAuthAccount(1), e.cfg.Gateway.CodexVideoViewDefaults()
		upload := func(ctx context.Context) (*codexVideoMapping, *codexVideoStep, error) {
			r := newCodexVideoRestorer(e.svc, newVideoTestContext(), account, settings, 10, videoTestModel, true, true)
			r.remote, _ = e.svc.newCodexVideoRemote(ctx, account, videoTestModel, settings)
			step := &codexVideoStep{}
			mapping, err := r.upload(ctx, source, "", step)
			return mapping, step, err
		}
		type outcome struct {
			mapping *codexVideoMapping
			step    *codexVideoStep
			err     error
		}
		results := make(chan outcome, 4)
		ctx, cancel := context.WithCancel(context.Background())
		go func() { m, s, err := upload(ctx); results <- outcome{m, s, err} }()
		<-started
		for range 3 {
			go func() { m, s, err := upload(context.Background()); results <- outcome{m, s, err} }()
		}
		if cancelFirst {
			cancel()
			require.ErrorIs(t, (<-results).err, context.Canceled)
		}
		time.Sleep(20 * time.Millisecond)
		close(proceed)
		uploaded := 0
		for range 3 {
			got := <-results
			require.NoError(t, got.err)
			require.Equal(t, "file_00000001", got.mapping.FileID)
			if got.step.uploaded {
				uploaded++
			}
		}
		if !cancelFirst {
			if got := <-results; got.step.uploaded {
				uploaded++
			}
			require.Equal(t, 1, uploaded)
		}
		cancel()
		require.Equal(t, 1, e.backend.uploads())
		require.Equal(t, int64(1), e.svc.codexVideoState().load().Uploads)
	}
}

type videoGateBackend struct {
	*videoTestBackend
	onPut func()
}

func (b *videoGateBackend) Do(req *http.Request, proxy string, id int64, n int) (*http.Response, error) {
	if req.Method == http.MethodPut {
		b.onPut()
	}
	if err := req.Context().Err(); err != nil { // 与真实传输一致：请求取消后不再成功
		return nil, err
	}
	return b.videoTestBackend.Do(req, proxy, id, n)
}

func TestCodexVideoParallelCalls(t *testing.T) {
	e := newVideoTestEnv(t)
	e.svc.cache = nil // 没有 Redis 时也只上传一次
	a, b := videoTestMP4("a"), videoTestMP4("b")
	_, _, err := e.send(videoTestBody(
		videoTestExecCall(t, "call_1", `{"path":"a.mp4","end":4}`), videoTestExecCall(t, "call_2", `{"path":"b.mp4"}`), videoTestExecCall(t, "call_3", `{"path":"a.mp4","start":4}`),
		videoTestOutput("call_2", b), videoTestOutput("call_1", a), videoTestOutput("call_3", a)), videoTestSend{})
	require.NoError(t, err)
	require.Equal(t, 2, e.backend.uploads())
	sent := e.backend.lastInference(t)
	requireNoVideoLeak(t, sent.Raw, a)
	requireNoVideoLeak(t, sent.Raw, b)
	outputs := inputItems(sent, "function_call_output")
	require.Len(t, outputs, 3)
	require.Equal(t, gjson.Get(sent.Raw, `input.#(arguments=="{\"path\":\"b.mp4\"}").call_id`).String(), outputs[0].Get("call_id").String(), "输出仍与各自的调用配对")
	for _, output := range outputs {
		require.Contains(t, output.Raw, "QVVESU8=")
	}

	// 一次响应中的多个调用都被改写。
	e.backend.respond = func([]byte) *http.Response {
		return videoTestStream(videoTestCall("call_4", `{"path":"a.mp4"}`), videoTestCall("call_5", `{"path":"b.mp4"}`))
	}
	rec, _, err := e.send(videoTestBody(), videoTestSend{})
	require.NoError(t, err)
	require.Len(t, execCalls(rec), 2)
	require.NotContains(t, rec.Body.String(), `"function_call"`)
}

func TestCodexVideoClientReportedErrorsAndLimits(t *testing.T) {
	e := newVideoTestEnv(t)
	call := videoTestExecCall(t, "call_1", `{"path":"a.mp4"}`)
	outputText := func(body []byte) string {
		_, _, err := e.send(body, videoTestSend{})
		require.NoError(t, err)
		return inputItems(e.backend.lastInference(t), "function_call_output")[0].Get("output").String()
	}
	scriptError := func(message string) string {
		text, _ := json.Marshal(map[string]string{"video_view_error": message})
		return fmt.Sprintf(`{"type":"custom_tool_call_output","call_id":"call_1","output":[{"type":"input_text","text":"Script completed"},{"type":"input_text","text":%q}]}`, text)
	}
	require.Equal(t, "video_view failed: a.mp4: No such file or directory", outputText(videoTestBody(call, scriptError("a.mp4: No such file or directory"))))
	require.Equal(t, "video_view failed: the file could not be read. aborted"+codexVideoOptions, outputText(videoTestBody(call, `{"type":"custom_tool_call_output","call_id":"call_1","output":"aborted"}`)))

	short := strings.Replace(videoTestOutput("call_1", videoTestMP4("x")), `"}]}`, `QUJD"}]}`, 1)
	require.Equal(t, "video_view failed: damaged transfer", outputText(videoTestBody(call, short)))
	require.Equal(t, "video_view failed: empty range; the video lasts 8 seconds",
		outputText(videoTestBody(videoTestExecCall(t, "call_1", `{"path":"a.mp4","start":9}`), videoTestOutput("call_1", videoTestMP4("x")))))
	require.Zero(t, e.backend.uploads(), "以上情况都不上传")
}

func TestCodexVideoForgedOrMalformedHeader(t *testing.T) {
	video := videoTestMP4("m")
	header := func(h string) string {
		raw, _ := json.Marshal(map[string]any{"type": "custom_tool_call", "call_id": "call_1", "name": "exec", "input": "// @exec: {}\n" + codexVideoHeaderPrefix + h + "\ntext('payload-canary')"})
		return string(raw)
	}
	for name, h := range map[string]string{
		"not json": `oops`, "other call": `{"call_id":"call_2","arguments":"{}"}`, "extra field": `{"call_id":"call_1","arguments":"{}","user_id":1}`,
		"trailing": `{"call_id":"call_1","arguments":"{}"} {}`, "wrong type": `{"call_id":"call_1","arguments":{}}`, "no arguments": `{"call_id":"call_1"}`,
		"huge": `{"call_id":"call_1","arguments":"` + strings.Repeat("x", codexVideoMaxArgumentsBytes+1) + `"}`,
	} {
		t.Run(name, func(t *testing.T) {
			e := newVideoTestEnv(t)
			_, _, err := e.send(videoTestBody(header(h), videoTestOutput("call_1", video)), videoTestSend{})
			require.NoError(t, err)
			sent := e.backend.lastInference(t)
			requireNoVideoLeak(t, sent.Raw, video)
			require.NotContains(t, sent.Raw, "payload-canary")
			require.Equal(t, codexVideoUnavailableOutput, inputItems(sent, "custom_tool_call_output")[0].Get("output").String())
			require.Zero(t, e.backend.uploads())
		})
	}

	// 只在正文里提到标记的普通脚本不是我们的调用，原样转发。
	e := newVideoTestEnv(t)
	plain := `{"type":"custom_tool_call","call_id":"call_1","name":"exec","input":"text('grep')\ntext('// sub2api-video-view:v1 {}')"}`
	_, _, err := e.send(videoTestBody(plain, `{"type":"custom_tool_call_output","call_id":"call_1","output":"found // sub2api-video-view:v1 {}"}`), videoTestSend{})
	require.NoError(t, err)
	require.Equal(t, gjson.Get(plain, "input").String(), inputItems(e.backend.lastInference(t), "custom_tool_call")[0].Get("input").String())
}

func TestCodexVideoGateOffIsByteIdentical(t *testing.T) {
	e := newVideoTestEnv(t)
	e.backend.respond = func([]byte) *http.Response { return videoTestStream(videoTestCall("call_1", `{"path":"a.mp4"}`)) }
	run := func(enabled bool) (string, string) {
		e.cfg.Gateway.CodexVideoViewEnabled = enabled
		rec, _, err := e.send(videoTestBody(), videoTestSend{})
		require.NoError(t, err)
		return e.backend.lastInference(t).Raw, rec.Body.String()
	}
	off, received := run(false)
	require.NotContains(t, off, "video_view")
	require.Contains(t, received, `"name":"video_view"`, "关闭时响应不被改写")
	require.Contains(t, received, "function_call_arguments.delta")

	// 开启时的唯一差别是多出的工具与说明：去掉两者后逐字节相同。
	on, _ := run(true)
	stripped, err := sjson.Delete(on, "input.0.tools.0.tools.2")
	require.NoError(t, err)
	stripped, err = sjson.Delete(stripped, "input.2")
	require.NoError(t, err)
	require.Equal(t, off, stripped)

	body := videoTestBody()
	restored := RestoreCodexVideoHistory(nil, body)
	require.Same(t, &body[0], &restored[0], "没有标记时返回同一份 body")
}

// WebSocket 不提供 video_view，但从 HTTP 会话带来的历史在读取时即被还原。
func TestCodexVideoWebSocketFramesAreRestored(t *testing.T) {
	video := videoTestMP4("ws")
	frame := []byte(`{"type":"response.create",` + strings.TrimPrefix(string(videoTestBody(videoTestExecCall(t, "call_1", `{"path":"a.mp4"}`), videoTestOutput("call_1", video))), "{"))
	got := make(chan []byte, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := coderws.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.CloseNow() }()
		conn.SetReadLimit(1 << 20)
		_, payload, _ := ReadOpenAIWSClientMessage(context.Background(), conn, time.Second, coderws.StatusPolicyViolation, "timeout")
		got <- payload
	}))
	defer server.Close()
	conn, _, err := coderws.Dial(context.Background(), "ws"+strings.TrimPrefix(server.URL, "http"), nil)
	require.NoError(t, err)
	defer func() { _ = conn.CloseNow() }()
	require.NoError(t, conn.Write(context.Background(), coderws.MessageText, frame))
	payload := <-got
	requireNoVideoLeak(t, string(payload), video)
	require.Contains(t, string(payload), codexVideoUnavailableOutput)
}

func TestCodexVideoNotOfferedToOtherRequests(t *testing.T) {
	base := videoTestBody()
	edit := func(path string, value any) []byte {
		out, err := sjson.SetBytes(base, path, value)
		require.NoError(t, err)
		return out
	}
	apiKey := &Account{ID: 3, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Concurrency: 1, Status: StatusActive,
		Credentials: map[string]any{"api_key": "sk-x", "base_url": "https://relay.example/v1"}, Extra: map[string]any{"openai_responses_supported": true}}
	noAudio := videoTestOAuthAccount(1)
	noAudio.Extra = map[string]any{UpstreamModelMetadataExtraKey: map[string]any{"models": map[string]any{videoTestModel: map[string]any{"id": videoTestModel, "input_modalities": []string{"text", "image"}}}}}
	flatten := videoTestOAuthAccount(1)
	flatten.Extra = map[string]any{"openai_responses_flatten_namespaces": true}
	for name, tc := range map[string]struct {
		body []byte
		opts videoTestSend
	}{
		"compact":          {base, videoTestSend{path: "/v1/responses/compact"}},
		"compaction v2":    {videoTestBody(`{"type":"compaction_trigger"}`), videoTestSend{}},
		"json_schema":      {edit("text.format", map[string]any{"type": "json_schema", "name": "title", "schema": map[string]any{"type": "object"}}), videoTestSend{}},
		"not streaming":    {edit("stream", false), videoTestSend{}},
		"no audio model":   {edit("model", "gpt-6-sol"), videoTestSend{}},
		"catalogue":        {base, videoTestSend{account: noAudio}},
		"flattened":        {base, videoTestSend{account: flatten}},
		"api key":          {base, videoTestSend{account: apiKey}},
		"other client":     {base, videoTestSend{header: map[string]string{"User-Agent": "curl/8", "originator": "x"}}},
		"websocket client": {base, videoTestSend{ws: true}},
		"no exec":          {edit("input.0.tools.0.tools.0.name", "other"), videoTestSend{}},
		"exec sans audio":  {edit("input.0.tools.0.tools.0.description", "Run JavaScript"), videoTestSend{}},
		"already declared": {edit("input.0.tools.0.tools.1.name", "video_view"), videoTestSend{}},
	} {
		t.Run(name, func(t *testing.T) {
			e := newVideoTestEnv(t)
			_, _, _ = e.send(tc.body, tc.opts)
			sent := e.backend.find(func(r videoTestRequest) bool { return strings.Contains(r.url, "/responses") })
			if name == "websocket client" && len(sent) == 0 {
				return // 该请求会走 WebSocket 上游，HTTP 桩收不到；下方历史用例覆盖不泄漏
			}
			require.NotEmpty(t, sent)
			require.NotContains(t, string(sent[0].body), "Get native frames and audio")
			require.NotContains(t, string(sent[0].body), "The video_view function gives")
		})
	}
}

// 历史带有我们的标记，但功能关闭或账号不适用：不得泄漏，且给出明确说明。
func TestCodexVideoHistoryNeverLeaks(t *testing.T) {
	video := videoTestMP4("leak")
	body := videoTestBody(videoTestExecCall(t, "call_1", `{"path":"a.mp4"}`), videoTestOutput("call_1", video))
	apiKey := &Account{ID: 3, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Concurrency: 1, Status: StatusActive,
		Credentials: map[string]any{"api_key": "sk-x", "base_url": "https://relay.example/v1"}, Extra: map[string]any{"openai_responses_supported": true}}
	for name, tc := range map[string]struct {
		off  bool
		opts videoTestSend
	}{
		"feature off": {off: true},
		"api key":     {opts: videoTestSend{account: apiKey}},
	} {
		t.Run(name, func(t *testing.T) {
			e := newVideoTestEnv(t)
			e.cfg.Gateway.CodexVideoViewEnabled = !tc.off
			_, _, err := e.send(body, tc.opts)
			require.NoError(t, err)
			sent := e.backend.lastInference(t)
			requireNoVideoLeak(t, sent.Raw, video)
			require.Equal(t, codexVideoUnavailableOutput, inputItems(sent, "function_call_output")[0].Get("output").String())
			require.Zero(t, e.backend.uploads())
		})
	}

	t.Run("compact restores", func(t *testing.T) {
		e := newVideoTestEnv(t)
		_, _, _ = e.send(body, videoTestSend{path: "/v1/responses/compact"})
		sent := e.backend.lastInference(t)
		requireNoVideoLeak(t, sent.Raw, video)
		require.Contains(t, sent.Raw, "QVVESU8=")
	})
	t.Run("model without audio", func(t *testing.T) {
		e := newVideoTestEnv(t)
		other, _ := sjson.SetBytes(body, "model", "gpt-6-sol")
		_, _, err := e.send(other, videoTestSend{})
		require.NoError(t, err)
		sent := e.backend.lastInference(t)
		requireNoVideoLeak(t, sent.Raw, video)
		require.NotContains(t, sent.Raw, "input_audio")
		require.Contains(t, sent.Raw, "RlJBTUUw")
		require.Contains(t, sent.Raw, "The soundtrack was omitted")
	})
	t.Run("output without its call", func(t *testing.T) {
		orphan := []byte(`{"type":"response.create","previous_response_id":"resp_1","input":[` + videoTestOutput("call_1", video) + `]}`)
		restored, history := restoreCodexVideoHistory(orphan)
		require.Empty(t, history.calls)
		require.NotContains(t, string(restored), codexVideoWAVSignature)
		require.Contains(t, string(restored), codexVideoUnavailableOutput)
		require.Contains(t, string(restored), "Script completed", "其余内容保留")
	})
	t.Run("genuine audio is untouched", func(t *testing.T) {
		audio := []byte(`{"input":[{"type":"custom_tool_call_output","call_id":"c","output":[{"type":"input_audio","audio_url":"data:audio/wav;base64,UklGRiQAAABXQVZFZm10IBAAAAABAAEA"}]}]}`)
		restored, _ := restoreCodexVideoHistory(audio)
		require.Equal(t, string(audio), string(restored))
	})
}

func TestCodexVideoResultCacheIsBounded(t *testing.T) {
	var state codexVideoState
	settings := (&config.GatewayConfig{}).CodexVideoViewDefaults()
	state.applyLimits(settings)
	for i := range 40 {
		state.results.Store(fmt.Sprint(i), codexVideoCached{output: make([]byte, 5<<20), expiresAt: time.Now().Add(time.Hour)})
	}
	require.LessOrEqual(t, int64(state.results.bytes), settings.ResultCacheMaxBytes)
	require.Greater(t, state.load().CacheEntries, int64(20))

	// 调低上限立即淘汰，且保留最近使用的条目。
	settings.ResultCacheMaxBytes, settings.ResultCacheMaxEntries = 12<<20, 2
	state.applyLimits(settings)
	require.Equal(t, int64(2), state.load().CacheEntries)
	_, ok := state.results.Load("39")
	require.True(t, ok)
	state.results.Store("old", codexVideoCached{output: []byte("x"), expiresAt: time.Now().Add(-time.Second)})
	_, ok = state.results.Load("old")
	require.False(t, ok)
	state.results.Close()
}

func TestCodexVideoFileReader(t *testing.T) {
	for size := 1; size < 40; size++ {
		video := []byte(strings.Repeat("abcdefg", 6))[:size]
		file, ok := parseCodexVideoFile(gjson.Get(videoTestAudioPart(video), "audio_url").String())
		require.True(t, ok, size)
		got, err := io.ReadAll(file.Reader())
		require.NoError(t, err)
		require.Equal(t, video, got)
		for off := range size {
			buf := make([]byte, 5)
			n, _ := file.Reader().ReadAt(buf, int64(off))
			require.Equal(t, video[off:min(off+5, size)], buf[:n])
		}
	}
	require.InDelta(t, 8, codexVideoDuration(io.NewSectionReader(bytes.NewReader(videoTestMP4("d")), 0, int64(len(videoTestMP4("d"))))), 0.001)
	require.Zero(t, codexVideoDuration(io.NewSectionReader(strings.NewReader("\xff\xff\xff\xffmoovxxxx"), 0, 12)))
}

// ---- 真实执行生成的脚本 ----

const videoTestRunner = `
const {spawnSync}=require('child_process'),fs=require('fs');
const [,,file,shell]=process.argv,out=[],cmds=[];class Exit extends Error{};
const tools={exec_command:async({cmd})=>{cmds.push(cmd);const r=spawnSync(shell,['-c',cmd],{maxBuffer:1<<28,encoding:'utf8'});return {output:(r.stdout||'')+(r.stderr||''),exit_code:r.status}}};
const F=Object.getPrototypeOf(async()=>{}).constructor;
new F('tools','text','audio','exit',fs.readFileSync(file,'utf8'))(tools,t=>out.push({type:'input_text',text:t}),a=>out.push({type:'input_audio',audio_url:a}),()=>{throw new Exit()})
.catch(e=>{if(!(e instanceof Exit))throw e}).then(()=>process.stdout.write(JSON.stringify({out,cmds})));`

func runCodexVideoScript(t *testing.T, dir, shell, script string, env ...string) gjson.Result {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	tmp := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(tmp, "run.cjs"), []byte(videoTestRunner), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(tmp, "script.js"), []byte(script), 0o600))
	cmd := exec.Command(node, filepath.Join(tmp, "run.cjs"), filepath.Join(tmp, "script.js"), shell)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	return gjson.ParseBytes(out)
}

func TestCodexVideoScriptRunsUnderBash(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is not installed")
	}
	dir := t.TempDir()
	// macOS 的 wc 输出带前导空格、base64 不接受 -w；用包装命令模拟。
	bsd := filepath.Join(t.TempDir(), "bin")
	require.NoError(t, os.MkdirAll(bsd, 0o755))
	for name, body := range map[string]string{
		"wc":     "#!/bin/sh\nprintf '%8s\\n' \"$(/usr/bin/env -i PATH=/usr/bin:/bin wc \"$@\")\"\n",
		"base64": "#!/bin/sh\n[ $# = 0 ] || { echo 'invalid argument' >&2; exit 64; }\nexec env PATH=/usr/bin:/bin base64\n",
		"stat":   "#!/bin/sh\nexit 1\n",
	} {
		require.NoError(t, os.WriteFile(filepath.Join(bsd, name), []byte(body), 0o755))
	}
	pwned := filepath.Join(dir, "pwned")
	names := []string{"clip.mp4", "with space.mp4", "it's \"quoted\".mp4", "视频 素材.mp4", "-n", "$(touch pwned).mp4", "`touch pwned`;touch pwned.mp4",
		"a\nb.mp4", "back\\slash\\.mp4", "__MAX__${q}.mp4", "u\u2028v.mp4", "!!.mp4"}
	big := bytes.Repeat([]byte("0123456789"), 170_001) // 跨三个分段，且需要填充
	for i, name := range names {
		content := append(videoTestMP4(name), make([]byte, i%4)...)
		if i == 0 {
			content = big
		}
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), content, 0o600))
		for _, path := range []string{name, filepath.Join(dir, name)} {
			for _, env := range []string{"X=1", "PATH=" + bsd + ":" + os.Getenv("PATH")} {
				arguments, _ := json.Marshal(map[string]string{"path": path})
				script, err := codexVideoScript{maxBytes: 10 << 20}.build("call_1", string(arguments))
				require.NoError(t, err)
				got := runCodexVideoScript(t, dir, bash, script, env)
				file, ok := parseCodexVideoFile(got.Get("out.1.audio_url").String())
				require.True(t, ok, "%q: %.300s", path, got.Raw)
				data, err := io.ReadAll(file.Reader())
				require.NoError(t, err)
				require.Equal(t, sha256.Sum256(content), sha256.Sum256(data), "%q", path)
				header, marked, valid := parseCodexVideoScriptHeader(script, "call_1")
				require.True(t, marked && valid)
				require.Equal(t, string(arguments), header.Arguments)
			}
		}
	}
	require.NoFileExists(t, pwned)
	require.NoFileExists(t, pwned+".mp4")

	require.NoError(t, os.WriteFile(filepath.Join(dir, "empty.mp4"), nil, 0o600))
	require.NoError(t, os.Mkdir(filepath.Join(dir, "folder"), 0o700))
	for path, want := range map[string]string{
		"missing one.mp4": "No such file or directory", "folder": "not a regular file", "empty.mp4": "the file is empty",
		"clip.mp4": "file too large: 1700010 bytes; the current limit is 1048576 bytes (1 MiB)",
	} {
		arguments, _ := json.Marshal(map[string]string{"path": path})
		script, err := codexVideoScript{maxBytes: 1 << 20}.build("call_1", string(arguments))
		require.NoError(t, err)
		got := runCodexVideoScript(t, dir, bash, script)
		require.Contains(t, gjson.Get(got.Get("out.0.text").String(), "video_view_error").String(), want)
		require.Len(t, got.Get("out").Array(), 1)
		require.Len(t, got.Get("cmds").Array(), 1, "失败后不再执行其他命令")
	}

	// Windows 与无效参数：不执行任何命令。
	for arguments, windows := range map[string]bool{`{"path":"a.mp4"}`: true, `{"path":""}`: false, `not json`: false, ``: false, `{"path":"a\u0000b"}`: false} {
		script, err := codexVideoScript{maxBytes: 1 << 20, windows: windows}.build("call_1", arguments)
		require.NoError(t, err)
		got := runCodexVideoScript(t, dir, bash, script)
		require.Empty(t, got.Get("cmds").Array())
		message := gjson.Get(got.Get("out.0.text").String(), "video_view_error").String()
		require.Equal(t, windows, message == codexVideoWindowsMessage, message)
		_, _, valid := parseCodexVideoScriptHeader(script, "call_1")
		require.True(t, valid)
	}
}

func TestCodexVideoFileMappingHoldsOnlyMetadata(t *testing.T) {
	e := newVideoTestEnv(t)
	video := videoTestMP4("redis")
	_, _, err := e.send(videoTestBody(videoTestExecCall(t, "call_1", `{"path":"a.mp4"}`), videoTestOutput("call_1", video)), videoTestSend{user: 77})
	require.NoError(t, err)
	digest := sha256.Sum256(video)
	require.Equal(t, map[string]string{"77:1:" + hex.EncodeToString(digest[:]): `{"id":"file_00000001","size":` + fmt.Sprint(len(video)) + `,"duration":8}`}, e.cache.files)
}

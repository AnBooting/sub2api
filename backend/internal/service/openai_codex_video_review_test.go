//go:build unit

package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// 客户端断开后仍在进行的上传继续占用并发名额，并继续计入请求体内存预算。
func TestCodexVideoAbandonedUploadKeepsSlotAndMemory(t *testing.T) {
	e := newVideoTestEnv(t)
	limit := int(e.cfg.Gateway.CodexVideoViewDefaults().MaxConcurrentPerUser)
	var inflight atomic.Int32
	gate := make(chan struct{})
	e.svc.httpUpstream = &videoGateBackend{videoTestBackend: e.backend, onPut: func() { inflight.Add(1); <-gate }}
	const budgetBytes = 1 << 20
	budget := httputil.NewBodyMemoryBudget(budgetBytes)
	held := func() int64 { // 探测剩余预算
		ctx, release := httputil.WithRequestBodyMemoryBudget(context.Background(), budget)
		defer release()
		low, high := int64(0), int64(budgetBytes)
		for low < high {
			mid := (low + high + 1) / 2
			if httputil.ReserveRequestBodyMemory(ctx, mid) == nil {
				httputil.ReleaseRequestBodyMemory(ctx, mid)
				low = mid
			} else {
				high = mid - 1
			}
		}
		return budgetBytes - low
	}
	bodySize := 0
	for i := range limit + 3 {
		id := fmt.Sprintf("call_%d", i)
		c := newVideoTestContext()
		c.Set("api_key", &APIKey{ID: 1, UserID: 10})
		SetOpenAIClientTransport(c, OpenAIClientTransportHTTP)
		body := videoTestBody(videoTestExecCall(t, id, `{"path":"a.mp4"}`), videoTestOutput(id, videoTestMP4(id)))
		bodySize = len(body)
		ctx, cancel := context.WithCancel(context.Background())
		ctx, release := httputil.WithRequestBodyMemoryBudget(ctx, budget)
		require.NoError(t, httputil.ReserveRequestBodyMemory(ctx, int64(len(body))))
		restored := RestoreCodexVideoHistory(c, body)
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, _ = e.svc.prepareCodexVideoView(ctx, c, videoTestOAuthAccount(1), restored)
			release()
		}()
		want := min(i+1, limit)
		require.Eventually(t, func() bool { return int(inflight.Load()) >= want }, 5*time.Second, time.Millisecond)
		time.Sleep(10 * time.Millisecond)
		cancel()
		<-done
	}
	require.Equal(t, limit, int(inflight.Load()), "断开的请求不得让上传数超过上限")
	require.Equal(t, int64(limit), e.svc.codexVideoState().load().InProgress)
	require.GreaterOrEqual(t, held(), int64(limit*bodySize), "上传仍引用整个请求体")
	close(gate)
	require.Eventually(t, func() bool { return e.svc.codexVideoState().load().InProgress == 0 && held() == 0 }, 5*time.Second, 5*time.Millisecond)
}

// 只改写本网关提供的工具。真实模型调用时不带 namespace；用户自己的同名工具原样通过。
func TestCodexVideoOnlyOwnCallsAreRewritten(t *testing.T) {
	call := func(name, namespace string) string {
		item := map[string]any{"type": "function_call", "id": "fc_9", "call_id": "call_9", "name": name, "arguments": `{"path":"private.mp4"}`, "status": "completed"}
		if namespace != "" {
			item["namespace"] = namespace
		}
		raw, _ := json.Marshal(item)
		return string(raw)
	}
	for _, tc := range []struct {
		name, namespace string
		own             bool
	}{
		{"video_view", "", true}, {"video_view", "functions", true}, {"functions.video_view", "", true},
		{"video_view", "mcp__media", false}, {"mcp__media.video_view", "", false}, {"mcp__media.video_view", "functions", false}, {"functions.video_view", "mcp__media", false},
	} {
		t.Run(tc.name+"/"+tc.namespace, func(t *testing.T) {
			e := newVideoTestEnv(t)
			e.backend.respond = func([]byte) *http.Response { return videoTestStream(call(tc.name, tc.namespace)) }
			rec, _, err := e.send(videoTestBody(), videoTestSend{})
			require.NoError(t, err)
			if tc.own {
				require.Len(t, execCalls(rec), 1)
				require.NotContains(t, rec.Body.String(), `"function_call"`)
				return
			}
			require.Empty(t, execCalls(rec))
			require.Contains(t, rec.Body.String(), `private.mp4`)
			require.Contains(t, rec.Body.String(), "response.function_call_arguments.delta", "参数增量也不得丢弃")
		})
	}

	// 通过 tool_search 载入的同名工具：不再提供我们的工具，不带 namespace 的调用也属于用户。
	e := newVideoTestEnv(t)
	e.backend.respond = func([]byte) *http.Response { return videoTestStream(call("video_view", "")) }
	rec, _, err := e.send(videoTestBody(`{"type":"tool_search_call","call_id":"ts_1","execution":"client","status":"completed","arguments":{"query":"video"}}`,
		`{"type":"tool_search_output","call_id":"ts_1","status":"completed","execution":"client","tools":[{"type":"namespace","name":"mcp__media","description":"","tools":[{"type":"function","name":"video_view","parameters":{"type":"object"}}]}]}`), videoTestSend{})
	require.NoError(t, err)
	require.Empty(t, execCalls(rec))
	require.NotContains(t, e.backend.lastInference(t).Raw, "hosted video tool")
}

// bash 会把 /dev/tcp/主机/端口 的重定向变成网络连接，因此不是普通文件时不得执行任何重定向。
func TestCodexVideoScriptOpensOnlyRegularFiles(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is not installed")
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = listener.Close() }()
	var connections atomic.Int32
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			connections.Add(1)
			_, _ = conn.Write([]byte("banner"))
			_ = conn.Close()
		}
	}()
	tcp := fmt.Sprintf("/dev/tcp/127.0.0.1/%d", listener.Addr().(*net.TCPAddr).Port)
	for _, path := range []string{tcp, "/dev/zero", "missing.mp4"} {
		for _, script := range []codexVideoScript{{maxBytes: 1 << 20}, {maxBytes: 1 << 20, known: []string{strings.Repeat("0", 64)}, digestOnly: true}} {
			arguments, _ := json.Marshal(map[string]string{"path": path})
			source, err := script.build("call_1", string(arguments))
			require.NoError(t, err)
			got := runCodexVideoScript(t, t.TempDir(), bash, source)
			require.Len(t, got.Get("cmds").Array(), 1, path)
			require.NotEmpty(t, gjson.Get(got.Get("out.0.text").String(), "video_view_error").String(), got.Raw)
		}
	}
	time.Sleep(20 * time.Millisecond)
	require.Zero(t, connections.Load())
}

// 临时错误不是文件失效：不重新上传（上传后无法删除）。
func TestCodexVideoTemporaryErrorsDoNotUploadAgain(t *testing.T) {
	video := videoTestMP4("same")
	for _, message := range []string{"The media service is temporarily unavailable, try again.", "source file could not be decoded", "file processing deadline expired", "session not found for this source"} {
		e := newVideoTestEnv(t)
		e.backend.view = func(gjson.Result) string {
			return `{"isError":true,"content":[{"type":"text","text":"` + message + `"}]}`
		}
		for i := range 4 {
			id := fmt.Sprintf("call_%d", i)
			_, _, err := e.send(videoTestBody(videoTestExecCall(t, id, `{"path":"a.mp4"}`), videoTestOutput(id, video)), videoTestSend{})
			require.NoError(t, err)
		}
		require.Equal(t, 1, e.backend.uploads(), message)
	}
	for message, gone := range map[string]bool{
		"Use the selected upload's sediment:// pointer or the exact source_ref returned by get_metadata.": true,
		"File not found": true, "file video was not found": true, "The uploaded file no longer exists.": true, "the file has been deleted": true, "file has expired": true,
	} {
		require.Equal(t, gone, codexVideoFileGonePattern.MatchString(message), message)
	}
}

type videoStatusBackend struct {
	*videoTestBackend
	reply func(call gjson.Result) *http.Response
}

func (b *videoStatusBackend) Do(req *http.Request, proxy string, id int64, n int) (*http.Response, error) {
	resp, err := b.videoTestBackend.Do(req, proxy, id, n)
	if err == nil && strings.HasSuffix(req.URL.Path, "/ps/mcp") {
		b.mu.Lock()
		message := gjson.ParseBytes(b.requests[len(b.requests)-1].body)
		b.mu.Unlock()
		if message.Get("method").String() == "tools/call" {
			return b.reply(message), nil
		}
	}
	return resp, err
}

// MCP 会话过期返回 404，与文件无关；JSON-RPC 错误中的文件标识不得进入对话或日志。
func TestCodexVideoToolErrorsKeepFileAndHideIDs(t *testing.T) {
	logs, restoreLogs := captureStructuredLog(t)
	defer restoreLogs()
	for name, reply := range map[string]func(gjson.Result) *http.Response{
		"http 404": func(gjson.Result) *http.Response { return videoTestResponse(404, "application/json", `{}`) },
		"rpc error": func(call gjson.Result) *http.Response {
			id := strings.TrimPrefix(call.Get("params.arguments.source_ref").String(), "sediment://")
			return videoTestResponse(200, "application/json", fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"error":{"code":-1,"message":"cannot decode %s, see also file-Abc123DEF456"}}`, call.Get("id").Raw, id))
		},
	} {
		e := newVideoTestEnv(t)
		e.svc.httpUpstream = &videoStatusBackend{e.backend, reply}
		_, _, err := e.send(videoTestBody(videoTestExecCall(t, "call_1", `{"path":"a.mp4"}`), videoTestOutput("call_1", videoTestMP4(name))), videoTestSend{})
		require.NoError(t, err)
		_, _, err = e.send(videoTestBody(videoTestExecCall(t, "call_2", `{"path":"a.mp4"}`), videoTestOutput("call_2", videoTestMP4(name))), videoTestSend{})
		require.NoError(t, err)
		require.Equal(t, 1, e.backend.uploads(), name)
		output := inputItems(e.backend.lastInference(t), "function_call_output")[0].Get("output").String()
		require.Contains(t, output, "video_view failed")
		require.NotContains(t, output, "file_0")
		require.NotContains(t, output, "Abc123")
	}
	require.True(t, logs.ContainsMessage("openai.codex_video_view_failed"))
	for _, id := range []string{"file_00000001", "Abc123"} {
		require.False(t, logs.ContainsFieldValue("reason", id), id)
	}
}

// 伪造的历史不能借此上传任意文件或超出硬上限的内容。
func TestCodexVideoForgedContentIsNotUploaded(t *testing.T) {
	big := append(videoTestMP4("big"), make([]byte, 46<<20)...)
	for name, tc := range map[string]struct {
		data []byte
		want string
	}{
		"key":      {[]byte("-----BEGIN OPENSSH PRIVATE KEY-----\nabc"), "not a recognized video"},
		"wav":      {[]byte("RIFF\x00\x00\x00\x00WAVEfmt "), "not a recognized video"},
		"short":    {[]byte("ab"), "not a recognized video"},
		"too long": {big, "46 MiB"},
	} {
		e := newVideoTestEnv(t)
		_, _, err := e.send(videoTestBody(videoTestExecCall(t, "call_1", `{"path":"a"}`), videoTestOutput("call_1", tc.data)), videoTestSend{})
		require.NoError(t, err)
		require.Zero(t, len(e.backend.owners), name)
		sent := e.backend.lastInference(t)
		require.Contains(t, inputItems(sent, "function_call_output")[0].Get("output").String(), tc.want, name)
		require.NotContains(t, sent.Raw, codexVideoWAVSignature)
	}
	ts := make([]byte, 400)
	ts[0], ts[188], ts[376] = 0x47, 0x47, 0x47
	for name, data := range map[string][]byte{
		"mp4": videoTestMP4("x"), "mov": []byte("\x00\x00\x00\x08wide\x00\x00\x00\x00mdat"), "webm": []byte("\x1a\x45\xdf\xa3\x01\x00\x00\x00\x00\x00\x00\x00"),
		"avi": []byte("RIFF\x10\x00\x00\x00AVI LIST"), "ts": ts, "mpeg": []byte("\x00\x00\x01\xba\x44\x00\x04\x00\x04\x00\x00\x00"), "flv": []byte("FLV\x01\x05\x00\x00\x00\x09\x00\x00\x00"),
	} {
		e := newVideoTestEnv(t)
		_, _, err := e.send(videoTestBody(videoTestExecCall(t, "call_1", `{"path":"a"}`), videoTestOutput("call_1", data)), videoTestSend{})
		require.NoError(t, err)
		require.Equal(t, 1, e.backend.uploads(), name)
	}
}

// 每个结果取得时即计入内存预算；一次请求载入的结果总量有上限，最近的调用优先。
func TestCodexVideoResultMemory(t *testing.T) {
	e := newVideoTestEnv(t)
	frame := strings.Repeat("QUJD", 5<<20) // 每个结果 20 MiB
	e.backend.view = func(gjson.Result) string {
		return `{"content":[{"type":"image","mimeType":"image/png","data":"` + frame + `"},{"type":"text","text":"{\"has_audio\":false,\"next_cursor\":null}"}]}`
	}
	items := []string{}
	for i := range 5 {
		items = append(items, videoTestExecCall(t, fmt.Sprint("call_", i), fmt.Sprintf(`{"path":"a","end":%d}`, i+1)))
	}
	for i := range 5 {
		items = append(items, videoTestOutput(fmt.Sprint("call_", i), videoTestMP4("m")))
	}
	body := videoTestBody(items...)
	_, _, err := e.send(body, videoTestSend{})
	require.NoError(t, err)
	outputs := inputItems(e.backend.lastInference(t), "function_call_output")
	require.True(t, outputs[4].Get("output").IsArray(), "最近的调用优先")
	require.Contains(t, outputs[0].Get("output").String(), "NOT LOADED")
	require.Contains(t, outputs[0].Get("output").String(), "64 MiB")
	require.Less(t, len(e.backend.lastInference(t).Raw), 70<<20)
	views := len(e.backend.calls)
	require.Less(t, views, 5, "达到总量后不再读取")
	_, _, err = e.send(body, videoTestSend{}) // 都来自缓存时同样受限
	require.NoError(t, err)
	require.Less(t, len(e.backend.lastInference(t).Raw), 70<<20)

	e.restart()
	e.backend.calls = nil
	c := newVideoTestContext()
	c.Set("api_key", &APIKey{ID: 1, UserID: 10})
	SetOpenAIClientTransport(c, OpenAIClientTransportHTTP)
	restored := RestoreCodexVideoHistory(c, body)
	ctx, release := httputil.WithRequestBodyMemoryBudget(context.Background(), httputil.NewBodyMemoryBudget(30<<20))
	defer release()
	_, err = e.svc.prepareCodexVideoView(ctx, c, videoTestOAuthAccount(1), restored)
	require.ErrorIs(t, err, httputil.ErrRequestBodyMemoryBudget)
	require.Len(t, e.backend.calls, 1, "预算不足时立即停止")
}

// 刚启用的审核立即适用于已缓存的结果。
func TestCodexVideoNewlyEnabledModerationIgnoresCache(t *testing.T) {
	e := newVideoTestEnv(t)
	body := videoTestBody(videoTestExecCall(t, "call_1", `{"path":"a.mp4"}`), videoTestOutput("call_1", videoTestMP4("late")))
	const badFrame = "RlJBTUUx"
	off, _ := newVideoModeration(t, ContentModerationModePreBlock, badFrame, func(cfg *ContentModerationConfig) { cfg.Enabled = false })
	require.NoError(t, e.sendModerated(body, off, 1))
	require.Contains(t, e.backend.lastInference(t).Raw, badFrame)
	on, calls := newVideoModeration(t, ContentModerationModePreBlock, badFrame, nil)
	require.NoError(t, e.sendModerated(body, on, 1))
	require.NotContains(t, e.backend.lastInference(t).Raw, badFrame)
	require.Positive(t, calls.Load())
	require.Equal(t, 1, e.backend.uploads())
}

// 等待名额时占用着账号并发，因此只等很短时间，随后明确告知繁忙；繁忙不缓存。
func TestCodexVideoBusyWaitIsShort(t *testing.T) {
	previous := codexVideoSlotWait
	require.LessOrEqual(t, previous, 20*time.Second)
	codexVideoSlotWait = 30 * time.Millisecond
	defer func() { codexVideoSlotWait = previous }()
	e := newVideoTestEnv(t)
	settings := e.cfg.Gateway.CodexVideoViewDefaults()
	var releases []func()
	for range settings.MaxConcurrentPerUser {
		release, _ := e.svc.codexVideoState().limiter.acquire(context.Background(), 10, settings)
		releases = append(releases, release)
	}
	body := videoTestBody(videoTestExecCall(t, "call_1", `{"path":"a.mp4"}`), videoTestOutput("call_1", videoTestMP4("busy")))
	_, _, err := e.send(body, videoTestSend{})
	require.NoError(t, err)
	require.Contains(t, e.backend.lastInference(t).Raw, "the gateway is busy")
	for _, release := range releases {
		release()
	}
	_, _, err = e.send(body, videoTestSend{})
	require.NoError(t, err)
	require.Contains(t, e.backend.lastInference(t).Raw, "QVVESU8=")
}

// 明确声明为其他类型的响应不改写。
func TestCodexVideoDeclaredNonStreamIsNotRewritten(t *testing.T) {
	for contentType, rewritten := range map[string]bool{"": true, "text/event-stream; charset=utf-8": true, "application/json": false} {
		e, c := newVideoTestEnv(t), newVideoTestContext()
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		c.Set(codexVideoOfferedKey, &codexVideoOffer{maxBytes: 1})
		resp := videoTestStream()
		resp.Header = http.Header{}
		if contentType != "" {
			resp.Header.Set("Content-Type", contentType)
		}
		before := resp.Body
		e.svc.wrapCodexVideoResponse(c, resp)
		require.Equal(t, rewritten, before != resp.Body, contentType)
		_ = resp.Body.Close()
	}
}

// 工具扫描只看一层 namespace：嵌套深度由客户端决定，逐层递归的耗时会随深度平方增长。
func TestCodexVideoToolScanIgnoresDeepNesting(t *testing.T) {
	request := func(tools string) gjson.Result {
		return gjson.Parse(`{"input":[{"type":"tool_search_output","call_id":"ts_1","tools":` + tools + `}]}`)
	}
	taken := func(tools string) bool {
		found, _ := findCodexExecTool(request(tools))
		return found.taken
	}
	const own = `{"type":"function","name":"video_view"}`
	require.True(t, taken(`[`+own+`]`))
	require.True(t, taken(`[{"type":"namespace","name":"mcp__media","tools":[`+own+`]}]`))

	const depth = 40000
	started := time.Now()
	require.False(t, taken(strings.Repeat(`[{"tools":`, depth)+`[]`+strings.Repeat(`}]`, depth)))
	require.Less(t, time.Since(started), time.Second)
}

func TestCodexVideoExecScanLimitsUnnamedNamespaceDepth(t *testing.T) {
	deepNamespace := `[ {"type":"namespace","tools":[{"type":"namespace","tools":[{"type":"custom","name":"exec","description":"audio()"}]}]} ]`
	for name, raw := range map[string]string{
		"additional_tools": `{"input":[{"type":"additional_tools","tools":` + deepNamespace + `}]}`,
		"top-level tools":  `{"tools":` + deepNamespace + `}`,
	} {
		t.Run(name, func(t *testing.T) {
			found, ok := findCodexExecTool(gjson.Parse(raw))
			require.False(t, ok, "exec below the permitted namespace level must not be found")
			require.False(t, found.audio)
		})
	}

	// A legal one-level namespace still exposes exec and preserves its namespace.
	root := gjson.Parse(`{"input":[{"type":"additional_tools","tools":[{"type":"namespace","name":"functions","tools":[{"type":"custom","name":"exec","description":"audio()"},{"type":"custom","name":"video_view"}]}]}]}`)
	found, ok := findCodexExecTool(root)
	require.True(t, ok)
	require.Equal(t, "functions", found.namespace)
	require.True(t, found.audio)
	require.True(t, found.taken, "same-level video_view declarations must still suppress injection")
}

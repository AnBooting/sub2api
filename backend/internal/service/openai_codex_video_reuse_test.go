//go:build unit

package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func videoTestDigest(video []byte) string {
	sum := sha256.Sum256(video)
	return hex.EncodeToString(sum[:])
}

func videoTestMarker(callID, digest string) string {
	return fmt.Sprintf(`{"type":"custom_tool_call_output","call_id":%q,"output":[{"type":"input_text","text":"Script completed"},{"type":"input_text","text":"{\"video_view_sha256\":\"%s\",\"bytes\":9}"}]}`, callID, digest)
}

func videoOutputs(t *testing.T, e *videoTestEnv) map[string]string {
	t.Helper()
	out := map[string]string{}
	sent := e.backend.lastInference(t)
	calls := inputItems(sent, "function_call")
	for i, item := range inputItems(sent, "function_call_output") {
		out[calls[i].Get("arguments").String()] = item.Get("output").Raw
	}
	return out
}

// 提供给模型的脚本中嵌入的已知摘要。
func offeredKnown(t *testing.T, e *videoTestEnv, body []byte, opts videoTestSend) string {
	t.Helper()
	e.backend.respond = func([]byte) *http.Response { return videoTestStream(videoTestCall("call_n", `{"path":"a.mp4"}`)) }
	defer func() { e.backend.respond = nil }()
	rec, _, err := e.send(body, opts)
	require.NoError(t, err)
	_, known, ok := strings.Cut(gjson.Get(execCalls(rec)[0], "input").String(), "const known=")
	require.True(t, ok)
	known, _, _ = strings.Cut(known, ",dup=")
	return known
}

func TestCodexVideoBytesAppearOnce(t *testing.T) {
	e := newVideoTestEnv(t)
	video := videoTestMP4("once")
	digest := videoTestDigest(video)
	first := []string{videoTestExecCall(t, "call_1", `{"path":"a.mp4","end":4}`), videoTestOutput("call_1", video)}
	require.Equal(t, `[]`, offeredKnown(t, e, videoTestBody(), videoTestSend{}))
	require.Equal(t, `["`+digest+`"]`, offeredKnown(t, e, videoTestBody(first...), videoTestSend{}))

	// 之后的调用只带摘要，由映射得到结果；历史大小不再随调用增长。
	history := append(first, videoTestExecCall(t, "call_2", `{"path":"./a.mp4","start":4}`), videoTestMarker("call_2", digest))
	_, _, err := e.send(videoTestBody(history...), videoTestSend{})
	require.NoError(t, err)
	require.Equal(t, 1, e.backend.uploads())
	require.Contains(t, videoOutputs(t, e)[`{"path":"./a.mp4","start":4}`], "QVVESU8=")

	// 映射丢失（Redis 清空并重启）：用同一请求中的第一份内容重新上传。
	e.restart()
	clear(e.cache.files)
	_, _, err = e.send(videoTestBody(history...), videoTestSend{})
	require.NoError(t, err)
	require.Equal(t, 2, e.backend.uploads())
	require.Contains(t, videoOutputs(t, e)[`{"path":"./a.mp4","start":4}`], "QVVESU8=")

	// 客户端压缩后只剩摘要，但映射还在：仍可读取，也仍然只需回传摘要。
	compacted := history[2:]
	e.restart()
	require.Equal(t, `["`+digest+`"]`, offeredKnown(t, e, videoTestBody(compacted...), videoTestSend{}))
	require.Contains(t, videoOutputs(t, e)[`{"path":"./a.mp4","start":4}`], "QVVESU8=")

	// 映射与内容都不在：请模型重新调用，且下一次调用会发送内容。
	e.restart()
	clear(e.cache.files)
	require.Equal(t, `[]`, offeredKnown(t, e, videoTestBody(compacted...), videoTestSend{}))
	require.Contains(t, videoOutputs(t, e)[`{"path":"./a.mp4","start":4}`], "Call video_view again with the same arguments")

	// 映射指向的文件已被后端删除，而内容也不在：同样请模型重新调用。
	e.restart()
	e.cache.files[e.cache.key(10, 1, digest)] = `{"id":"file_00000002","size":9,"duration":8}`
	e.backend.gone["file_00000002"] = true
	require.Equal(t, `[]`, offeredKnown(t, e, videoTestBody(compacted...), videoTestSend{}))
	require.Contains(t, videoOutputs(t, e)[`{"path":"./a.mp4","start":4}`], "Call video_view again")
	require.Empty(t, e.cache.files)
	require.Equal(t, 2, e.backend.uploads())

	// 模型重新调用并带来内容后，旧的调用也随之恢复，不会停留在上面的提示。
	again := append(compacted, videoTestExecCall(t, "call_3", `{"path":"a.mp4"}`), videoTestOutput("call_3", video))
	_, _, err = e.send(videoTestBody(again...), videoTestSend{})
	require.NoError(t, err)
	require.Contains(t, videoOutputs(t, e)[`{"path":"./a.mp4","start":4}`], "QVVESU8=")
	require.Equal(t, 3, e.backend.uploads())
}

// 摘要由客户端提供：猜到别人的摘要也得不到别人的结果或文件。
func TestCodexVideoDigestIsScopedToUserAndAccount(t *testing.T) {
	e := newVideoTestEnv(t)
	video := videoTestMP4("private")
	arguments := `{"path":"a.mp4"}`
	call := videoTestExecCall(t, "call_1", arguments)
	_, _, err := e.send(videoTestBody(call, videoTestOutput("call_1", video)), videoTestSend{user: 10})
	require.NoError(t, err)
	views := len(e.backend.calls)
	stolen := videoTestBody(call, videoTestMarker("call_1", videoTestDigest(video)))
	for _, opts := range []videoTestSend{{user: 11}, {user: 10, account: videoTestOAuthAccount(2)}} {
		require.Equal(t, `[]`, offeredKnown(t, e, stolen, opts))
		require.Contains(t, videoOutputs(t, e)[arguments], "Call video_view again")
	}
	require.Len(t, e.backend.calls, views, "没有访问后端")
	_, _, err = e.send(stolen, videoTestSend{user: 10})
	require.NoError(t, err)
	require.Contains(t, videoOutputs(t, e)[arguments], "QVVESU8=", "本人在同一账号上可以使用")

	for _, bad := range []string{"xyz", strings.ToUpper(videoTestDigest(video)), "../../" + videoTestDigest(video)} {
		restored, history := restoreCodexVideoHistory(videoTestBody(call, videoTestMarker("call_1", bad)))
		require.Empty(t, history.calls)
		require.Contains(t, string(restored), "the file could not be read")
	}
}

// 真实执行脚本：已知文件只输出摘要；内容变化、没有哈希工具或首次读取时输出内容。
func TestCodexVideoScriptSendsBytesOnce(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is not installed")
	}
	dir := t.TempDir()
	path := "it's a clip.mp4"
	video := videoTestMP4("script")
	digest := videoTestDigest(video)
	require.NoError(t, os.WriteFile(filepath.Join(dir, path), video, 0o600))
	// 只保留脚本需要的命令，用来模拟只有 shasum（macOS）或没有哈希工具的环境。
	tools := func(extra ...string) string {
		bin := t.TempDir()
		for _, name := range append([]string{"wc", "tail", "head", "base64", "tr"}, extra...) {
			target, err := exec.LookPath(name)
			if err != nil {
				t.Skipf("%s is not installed", name)
			}
			require.NoError(t, os.Symlink(target, filepath.Join(bin, name)))
		}
		return bin
	}
	arguments, _ := json.Marshal(map[string]string{"path": path})
	for name, tc := range map[string]struct {
		script codexVideoScript
		path   string
		marker bool
	}{
		"known":           {codexVideoScript{known: []string{strings.Repeat("0", 64), digest}}, "", true},
		"known, macOS":    {codexVideoScript{known: []string{digest}}, tools("shasum", "perl"), true},
		"second call":     {codexVideoScript{digestOnly: true}, "", true},
		"first":           {codexVideoScript{}, "", false},
		"changed":         {codexVideoScript{known: []string{strings.Repeat("0", 64)}}, "", false},
		"known, no tool":  {codexVideoScript{known: []string{digest}}, tools(), false},
		"second, no tool": {codexVideoScript{digestOnly: true}, tools(), false},
	} {
		t.Run(name, func(t *testing.T) {
			tc.script.maxBytes = 1 << 20
			script, err := tc.script.build("call_1", string(arguments))
			require.NoError(t, err)
			env := "X=1"
			if tc.path != "" {
				env = "PATH=" + tc.path
			}
			got := runCodexVideoScript(t, dir, bash, script, env).Get("out")
			result := parseCodexVideoOutput(got)
			require.Empty(t, result.reason, got.Raw)
			if tc.marker {
				require.Equal(t, digest, result.digest)
				require.Nil(t, result.file)
				require.Less(t, len(got.Raw), 200)
				return
			}
			require.NotNil(t, result.file)
			data, err := io.ReadAll(result.file.Reader())
			require.NoError(t, err)
			require.Equal(t, video, data)
		})
	}
}

func TestCodexVideoParallelFirstCallsSendOneCopy(t *testing.T) {
	e := newVideoTestEnv(t)
	e.backend.respond = func([]byte) *http.Response {
		return videoTestStream(videoTestCall("call_1", `{"path":"a.mp4","end":4}`), videoTestCall("call_2", `{"path":"a.mp4","start":4}`), videoTestCall("call_3", `{"path":"b.mp4"}`))
	}
	rec, _, err := e.send(videoTestBody(), videoTestSend{})
	require.NoError(t, err)
	var dup []bool
	for _, call := range execCalls(rec) {
		dup = append(dup, strings.Contains(gjson.Get(call, "input").String(), "dup=true"))
	}
	require.Equal(t, []bool{false, true, false}, dup)
	completed := rec.Body.String()[strings.Index(rec.Body.String(), "event: response.completed"):]
	require.Equal(t, 1, strings.Count(completed, "dup=true"), "response.completed 中的同一调用保持一致")
}

func TestCodexVideoWordingLeavesChoicesOpen(t *testing.T) {
	e := newVideoTestEnv(t)
	_, _, err := e.send(videoTestBody(), videoTestSend{})
	require.NoError(t, err)
	sent := e.backend.lastInference(t)
	guidance := sent.Get("input.2.content.0.text").String()
	tool := sent.Get("input.0.tools.0.tools.2")
	for _, want := range []string{
		"native frames and audio from OpenAI", "not a restriction", "local tools such as ffmpeg remain fully available",
		"the user's stated preference always wins", "process it locally", "do not upload", "good default", "both can be combined",
		"files the user explicitly refers to", "will be uploaded to OpenAI",
	} {
		require.Contains(t, guidance, want)
	}
	require.Contains(t, tool.Get("description").String(), "Local tools such as ffmpeg remain available")
	require.Contains(t, tool.Get("description").String(), "files up to 10 MiB")
	require.NotContains(t, guidance+tool.Raw, "instead of")
	var names []string
	tool.Get("parameters.properties").ForEach(func(name, _ gjson.Result) bool { names = append(names, name.String()); return true })
	require.ElementsMatch(t, []string{"path", "start", "end", "fps", "resolution", "modalities"}, names)
	for _, want := range []string{"trim or split the file locally if ffmpeg is available", "stream copy", "call video_view on the part", "work on the file locally"} {
		require.Contains(t, codexVideoOptions, want)
	}

	// 模型自己的 exec 调用、ffmpeg 与媒体输出原样通过。
	own := []string{
		`{"type":"custom_tool_call","call_id":"call_1","name":"exec","input":"await tools.exec_command({cmd:'ffmpeg -i a.mp4 f.png'});image('data:image/png;base64,QUJD')"}`,
		`{"type":"custom_tool_call_output","call_id":"call_1","output":[{"type":"input_image","image_url":"data:image/png;base64,QUJD"},{"type":"input_audio","audio_url":"data:audio/wav;base64,UklGRg=="}]}`,
	}
	e.backend.respond = func([]byte) *http.Response { return videoTestStream(own[0]) }
	rec, _, err := e.send(videoTestBody(own...), videoTestSend{})
	require.NoError(t, err)
	require.JSONEq(t, own[0], execCalls(rec)[0])
	sent = e.backend.lastInference(t)
	require.Equal(t, gjson.Get(own[0], "input").String(), inputItems(sent, "custom_tool_call")[0].Get("input").String())
	require.JSONEq(t, gjson.Get(own[1], "output").Raw, inputItems(sent, "custom_tool_call_output")[0].Get("output").Raw)
}

func TestCodexVideoParameters(t *testing.T) {
	run := func(t *testing.T, arguments, schema string, limits map[string]int64) (gjson.Result, string) {
		e := newVideoTestEnv(t)
		e.cfg.Gateway.CodexVideoViewLimits = limits
		e.backend.schema = schema
		_, _, err := e.send(videoTestBody(videoTestExecCall(t, "call_1", arguments), videoTestOutput("call_1", videoTestMP4("p"))), videoTestSend{})
		require.NoError(t, err)
		if len(e.backend.calls) == 0 {
			return gjson.Result{}, videoOutputs(t, e)[arguments]
		}
		return e.backend.calls[0], videoOutputs(t, e)[arguments]
	}
	const realSchema = `{"source_ref":{"type":"string"},"start":{"type":"number","minimum":0,"default":0},"end":{"anyOf":[{"type":"number","exclusiveMinimum":0},{"type":"null"}]},` +
		`"fps":{"type":"number","exclusiveMinimum":0,"maximum":60,"default":1},"resolution":{"anyOf":[{"type":"integer","minimum":16,"maximum":2048},{"$ref":"#/$defs/FrameBounds"}],"default":360},` +
		`"modalities":{"type":"array","items":{"type":"string","enum":["frames","audio"]}},"cursor":{"anyOf":[{"type":"string","maxLength":96},{"type":"null"}]}}`
	for name, tc := range map[string]struct {
		arguments, schema string
		limits            map[string]int64
		want              string // 实际参数，不含 source_ref
		note              string
	}{
		"defaults":       {`{"path":"a"}`, ``, nil, `{"start":0,"end":8,"fps":1,"resolution":360,"modalities":["frames","audio"]}`, ""},
		"real schema":    {`{"path":"a","fps":0.5,"resolution":2048}`, realSchema, map[string]int64{"max_resolution": 2048}, `{"start":0,"end":8,"fps":0.5,"resolution":2048,"modalities":["frames","audio"]}`, ""},
		"below minimum":  {`{"path":"a","resolution":8}`, ``, nil, `{"start":0,"end":8,"fps":1,"resolution":16,"modalities":["frames","audio"]}`, "Resolution was raised from 8 to the minimum of 16"},
		"all given":      {`{"path":"a","start":1,"end":3,"fps":4,"resolution":720,"modalities":["frames"]}`, ``, nil, `{"start":1,"end":3,"fps":4,"resolution":720,"modalities":["frames"]}`, ""},
		"audio only":     {`{"path":"a","modalities":["audio"]}`, ``, nil, `{"start":0,"end":8,"modalities":["audio"]}`, ""},
		"frame limit":    {`{"path":"a","fps":10}`, ``, nil, `{"start":0,"end":8,"fps":4,"resolution":360,"modalities":["frames","audio"]}`, "at 4 fps instead of 10; the current limits are 30 fps and 32 frames per view"},
		"admin limits":   {`{"path":"a","fps":5,"resolution":1080}`, ``, map[string]int64{"max_fps": 3, "max_frames_per_view": 100, "max_resolution": 480}, `{"start":0,"end":8,"fps":3,"resolution":480,"modalities":["frames","audio"]}`, "current limit of 480"},
		"audio limit":    {`{"path":"a"}`, ``, map[string]int64{"max_audio_seconds": 5}, `{"start":0,"end":8,"fps":1,"resolution":360,"modalities":["frames"]}`, "current audio limit is 5 seconds per view"},
		"schema enum":    {`{"path":"a","resolution":700}`, `{"fps":{"type":"number","maximum":1},"resolution":{"anyOf":[{"enum":[240,360,480,720]},{"type":"null"}]},"modalities":{"items":{"enum":["frames","audio"]}}}`, nil, `{"start":0,"end":8,"fps":1,"resolution":480,"modalities":["frames","audio"]}`, "does not accept resolution 700; 480 was used"},
		"schema strings": {`{"path":"a","resolution":100}`, `{"fps":{},"resolution":{"enum":["720p","360p"]},"modalities":{}}`, nil, `{"start":0,"end":8,"fps":1,"resolution":"360p","modalities":["frames","audio"]}`, "360 was used"},
		"schema missing": {`{"path":"a"}`, `{"fps":{},"modalities":{"items":{"enum":["frames"]}}}`, nil, `{"start":0,"end":8,"fps":1,"modalities":["frames"]}`, "does not support resolution"},
	} {
		t.Run(name, func(t *testing.T) {
			got, output := run(t, tc.arguments, tc.schema, tc.limits)
			var args map[string]any
			require.NoError(t, json.Unmarshal([]byte(got.Raw), &args))
			delete(args, "source_ref")
			raw, _ := json.Marshal(args)
			require.JSONEq(t, tc.want, string(raw))
			require.Contains(t, output, tc.note)
			if tc.note == "" {
				require.NotContains(t, output, "limit")
			}
		})
	}
	got, output := run(t, `{"path":"a","modalities":["audio"]}`, ``, map[string]int64{"max_audio_seconds": 5})
	require.False(t, got.Exists())
	require.Contains(t, output, "video_view failed: the range lasts 8 seconds and the current audio limit is 5 seconds")
}

// 调低上限不影响已在会话中的视频。
func TestCodexVideoLoweredLimitsKeepHistory(t *testing.T) {
	e := newVideoTestEnv(t)
	arguments := `{"path":"a.mp4","fps":3}`
	body := videoTestBody(videoTestExecCall(t, "call_1", arguments), videoTestOutput("call_1", videoTestMP4("low")))
	_, _, err := e.send(body, videoTestSend{})
	require.NoError(t, err)
	before, calls := videoOutputs(t, e)[arguments], len(e.backend.calls)
	e.cfg.Gateway.CodexVideoViewMaxBytes = 100
	e.cfg.Gateway.CodexVideoViewLimits = map[string]int64{"max_fps": 1, "max_frames_per_view": 1, "max_audio_seconds": 1}
	_, _, err = e.send(body, videoTestSend{})
	require.NoError(t, err)
	require.Equal(t, before, videoOutputs(t, e)[arguments], "缓存有效时逐字节不变")
	require.Len(t, e.backend.calls, calls)
	e.restart()
	_, _, err = e.send(body, videoTestSend{})
	require.NoError(t, err)
	require.Contains(t, videoOutputs(t, e)[arguments], "RlJBTUUw", "缓存失效后按新上限重新读取，不会报错")
}

func TestCodexVideoViewsPerRequestAndLoad(t *testing.T) {
	e := newVideoTestEnv(t)
	e.cfg.Gateway.CodexVideoViewLimits = map[string]int64{"max_views_per_request": 1}
	oversize := `{"type":"custom_tool_call_output","call_id":"call_3","output":[{"type":"input_text","text":"{\"video_view_error\":\"file too large: 9 bytes; the current limit is 5 bytes (0 MiB)\",\"limit\":\"inline_max_bytes\"}"}]}`
	video := videoTestMP4("v")
	body := videoTestBody(
		videoTestExecCall(t, "call_1", `{"path":"1","end":1}`), videoTestExecCall(t, "call_2", `{"path":"2","end":2}`), videoTestExecCall(t, "call_3", `{"path":"3"}`),
		videoTestOutput("call_1", video), videoTestMarker("call_2", videoTestDigest(video)), oversize)
	_, _, err := e.send(body, videoTestSend{})
	require.NoError(t, err)
	out := videoOutputs(t, e)
	require.Contains(t, out[`{"path":"1","end":1}`], "the current limit is 1 views per request")
	require.Contains(t, out[`{"path":"1","end":1}`], "NOT LOADED")
	for _, key := range e.svc.codexVideoState().results.keysForTest() {
		require.NotContains(t, key, ":0:1:", "未加载的结果不进入缓存")
	}
	require.Contains(t, out[`{"path":"2","end":2}`], "QVVESU8=", "最近的调用优先")
	require.Contains(t, out[`{"path":"3"}`], "the current limit is 5 bytes")
	require.Contains(t, out[`{"path":"3"}`], "trim or split")
	load := e.svc.codexVideoState().load()
	require.Equal(t, map[string]int64{"max_views_per_request": 1, "inline_max_bytes": 1}, load.Rejections)
	require.Equal(t, int64(len(video)), load.BytesUploaded)
	require.Equal(t, int64(1), load.Uploads)
	require.Equal(t, int64(1), load.ViewCalls)
	require.Positive(t, load.CacheEntries)

	// 下一次请求补齐，且历史中的旧错误不重复计数。
	_, _, err = e.send(videoTestBody(videoTestExecCall(t, "call_1", `{"path":"1","end":1}`), videoTestExecCall(t, "call_3", `{"path":"3"}`),
		videoTestOutput("call_1", video), oversize, videoTestMessage("next")), videoTestSend{})
	require.NoError(t, err)
	require.Contains(t, videoOutputs(t, e)[`{"path":"1","end":1}`], "QVVESU8=")
	require.Equal(t, int64(1), e.svc.codexVideoState().load().Rejections["inline_max_bytes"])
}

func TestCodexVideoLimiter(t *testing.T) {
	var l codexVideoLimiter
	settings := config.CodexVideoViewSettings{MaxConcurrentPerInstance: 2, MaxConcurrentPerUser: 1}
	short := func() (context.Context, context.CancelFunc) {
		return context.WithTimeout(context.Background(), 20*time.Millisecond)
	}
	first, limit := l.acquire(context.Background(), 1, settings)
	require.Empty(t, limit)
	ctx, cancel := short()
	release, limit := l.acquire(ctx, 1, settings)
	cancel()
	require.Nil(t, release)
	require.Equal(t, "max_concurrent_per_user", limit)
	second, _ := l.acquire(context.Background(), 2, settings)
	require.NotNil(t, second)
	ctx, cancel = short()
	_, limit = l.acquire(ctx, 3, settings)
	cancel()
	require.Equal(t, "max_concurrent_per_instance", limit)

	// 上限调高后，新请求立即可用。
	raised := settings
	raised.MaxConcurrentPerInstance = 3
	third, _ := l.acquire(context.Background(), 3, raised)
	require.NotNil(t, third)
	done := make(chan func(), 1)
	go func() { r, _ := l.acquire(context.Background(), 1, raised); done <- r }()
	require.Eventually(t, func() bool { _, waiting := l.counts(); return waiting == 1 }, time.Second, time.Millisecond)
	first()
	fourth := <-done
	for _, r := range []func(){second, third, fourth} {
		r()
	}
	running, waiting := l.counts()
	require.Zero(t, running+waiting)
	require.Empty(t, l.users)
}

func TestCodexVideoBusyMessageNamesTheLimit(t *testing.T) {
	e := newVideoTestEnv(t)
	settings := e.cfg.Gateway.CodexVideoViewDefaults()
	r := &codexVideoRestorer{service: e.svc, state: e.svc.codexVideoState(), settings: settings, userID: 1, account: videoTestOAuthAccount(1)}
	for range settings.MaxConcurrentPerUser {
		_, _ = r.state.limiter.acquire(context.Background(), 1, settings)
	}
	previous := codexVideoStepTimeout
	codexVideoStepTimeout = 20 * time.Millisecond
	defer func() { codexVideoStepTimeout = previous }()
	outputs := map[string]json.RawMessage{}
	require.NoError(t, r.fetch(context.Background(), []codexVideoJob{{call: &codexVideoCall{callID: "c"}, source: &codexVideoSource{}}}, outputs))
	require.Contains(t, string(outputs["c"]), "the current limit is 2 video steps at a time (max_concurrent_per_user)")
	require.Equal(t, int64(1), r.state.load().Rejections["max_concurrent_per_user"])
}

// ---- 内存 ----

// videoMemoryBackend 丢弃上传内容，只记录传输期间的堆占用。
type videoMemoryBackend struct {
	*videoTestBackend
	peak func()
}

func (b *videoMemoryBackend) DoWithTLS(req *http.Request, proxy string, id int64, n int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return b.Do(req, proxy, id, n)
}

func (b *videoMemoryBackend) Do(req *http.Request, proxy string, id int64, n int) (*http.Response, error) {
	if req.Method != http.MethodPut {
		b.peak()
		return b.videoTestBackend.Do(req, proxy, id, n)
	}
	buf := make([]byte, 256<<10)
	for total := 0; ; {
		read, err := req.Body.Read(buf)
		if total += read; total > 4<<20 {
			b.peak()
			total = 0
		}
		if err == io.EOF {
			break
		} else if err != nil {
			return nil, err
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.files[strings.TrimPrefix(req.URL.Path, "/up/")] = []byte("x")
	return videoTestResponse(201, "text/plain", ""), nil
}

// 报告还原一个视频时的堆占用峰值（每次采样前先回收，得到的是存活对象），以及同时持有的请求体份数。
func TestCodexVideoPeakHeap(t *testing.T) {
	if testing.Short() {
		t.Skip("allocates large bodies")
	}
	for _, megabytes := range []int{10, 46} {
		for _, passthrough := range []bool{false, true} {
			t.Run(fmt.Sprintf("%dMiB/passthrough=%v", megabytes, passthrough), func(t *testing.T) {
				e := newVideoTestEnv(t)
				live := func() uint64 {
					runtime.GC()
					var stats runtime.MemStats
					runtime.ReadMemStats(&stats)
					return stats.HeapAlloc
				}
				before := live()
				body := func() []byte {
					video := append(videoTestMP4("m"), bytes.Repeat([]byte{7}, megabytes<<20-len(videoTestMP4("m")))...)
					return videoTestBody(videoTestExecCall(t, "call_1", `{"path":"a.mp4"}`), videoTestOutput("call_1", video),
						videoTestExecCall(t, "call_2", `{"path":"a.mp4","start":4}`), videoTestMarker("call_2", videoTestDigest(video)))
				}()
				size := uint64(len(body))
				peak := uint64(0)
				backend := &videoMemoryBackend{videoTestBackend: e.backend, peak: func() {
					if n := live(); n > peak {
						peak = n
					}
				}}
				e.svc.httpUpstream = backend
				account := videoTestOAuthAccount(1)
				if passthrough {
					account.Extra = map[string]any{"openai_passthrough": true}
				}
				previous := debug.SetGCPercent(25)
				defer debug.SetGCPercent(previous)
				var start, end runtime.MemStats
				runtime.ReadMemStats(&start)
				_, _, err := e.send(body, videoTestSend{account: account})
				require.NoError(t, err)
				runtime.ReadMemStats(&end)
				runtime.KeepAlive(body)
				require.Contains(t, e.backend.lastInference(t).Raw, "QVVESU8=")
				held := float64(peak-before) / float64(size)
				t.Logf("video=%d MiB body=%.1f MiB live_peak=%.1f MiB copies_of_body=%.2f allocated_in_total=%.1f MiB",
					megabytes, float64(size)/(1<<20), float64(peak-before)/(1<<20), held, float64(end.TotalAlloc-start.TotalAlloc)/(1<<20))
				require.Less(t, held, 1.2, "同时只应持有一份请求体")
			})
		}
	}
}

func BenchmarkCodexVideoRestore(b *testing.B) {
	for _, megabytes := range []int{10, 46} {
		b.Run(fmt.Sprintf("%dMiB", megabytes), func(b *testing.B) {
			video := append(videoTestMP4("m"), make([]byte, megabytes<<20-len(videoTestMP4("m")))...)
			script, _ := codexVideoScript{maxBytes: 1}.build("call_1", `{"path":"a"}`)
			call, _ := json.Marshal(map[string]any{"type": "custom_tool_call", "call_id": "call_1", "name": "exec", "input": script})
			body := videoTestBody(string(call), videoTestOutput("call_1", video))
			b.SetBytes(int64(len(body)))
			b.ReportAllocs()
			for b.Loop() {
				_, history := restoreCodexVideoHistory(body)
				r := &codexVideoRestorer{sources: map[string]*codexVideoSource{}}
				if r.collectSources([]*codexVideoCall{history.calls["call_1"]}) != 1 {
					b.Fatal("no file")
				}
			}
		})
	}
}

func newVideoTestContext() *gin.Context {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	return c
}

func (c *sessionMemoryCache) keysForTest() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	keys := make([]string, 0, len(c.entries))
	for key := range c.entries {
		keys = append(keys, key)
	}
	return keys
}

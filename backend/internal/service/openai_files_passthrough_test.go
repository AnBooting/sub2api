//go:build unit

package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// openAIVideoReadRequest 覆盖托管 video_read 的全部线型：工具声明、消息内引用、
// 历史回放里的 metadata/read 调用及其输出（图片帧 + 音频）、模态与时间范围。
const openAIVideoReadRequest = `{"model":"gpt-5.6","stream":true,"store":false,
"tools":[{"type":"video_read","execution":"server"}],
"include":["reasoning.encrypted_content"],
"input":[
 {"type":"message","role":"user","content":[
  {"type":"input_text","text":"what happens?"},
  {"type":"input_video_reference","execution":"server","file_id":"file-video"},
  {"type":"input_audio","file_id":"file-audio","format":"mp3"},
  {"type":"input_image","file_id":"file-image","detail":"high"},
  {"type":"input_file","file_id":"file-doc"}]},
 {"type":"video_metadata_call","id":"vmc_1","call_id":"call_m","execution":"server","file_id":"file-video"},
 {"type":"video_metadata_call_output","id":"vmco_1","call_id":"call_m","execution":"server","output":{"duration_seconds":12.50,"dimensions":{"width":1920,"height":1080}}},
 {"type":"video_read_call","id":"vrc_1","call_id":"call_r","execution":"server","status":"completed","file_id":"file-video","start_seconds":0.50,"end_seconds":4.25,"modalities":["image","audio"],"compression":0.3,"frames":{"max_frames":8}},
 {"type":"video_read_call_output","id":"vrco_1","call_id":"call_r","execution":"server","status":"completed","output":{"frames":[{"timestamp_seconds":0.5,"image_url":"data:image/png;base64,iVBORw0KGgo="}],"audio":{"audio_url":"data:audio/wav;base64,UklGRg=="}}},
 {"type":"function_call","call_id":"call_f","name":"f","arguments":"{}"},
 {"type":"function_call_output","call_id":"call_f","output":[{"type":"input_file","file_id":"file-doc"}]}
]}`

// openAIVideoReadMediaOutput 按实测量级构造 video_read_call_output：约 8 秒音频加几十张 PNG 帧。
func openAIVideoReadMediaOutput() string {
	frames := make([]string, 36)
	for i := range frames {
		frames[i] = fmt.Sprintf(`{"timestamp_seconds":%d.50,"image_url":"data:image/png;base64,%s"}`, i, strings.Repeat("iVBORw0K", 10_000))
	}
	return `{"type":"video_read_call_output","id":"vrco_1","call_id":"call_r","execution":"server","status":"completed","output":{"frames":[` +
		strings.Join(frames, ",") + `],"audio":{"audio_url":"data:audio/wav;base64,` + strings.Repeat("UklGRg", 85_334) + `"}}}`
}

func TestOpenAIVideoReadPassesThroughUnchanged(t *testing.T) {
	// 真实流里视频项只出现 output_item.added / output_item.done，没有专属事件。
	const call = `{"type":"video_read_call","id":"vrc_1","call_id":"call_r","execution":"server","status":"completed","file_id":"file-video","start_seconds":0.50,"end_seconds":4.25,"modalities":["image","audio"]}`
	output := openAIVideoReadMediaOutput()
	event := func(name, data string) string { return "event: " + name + "\ndata: " + data + "\n\n" }
	stream := event("response.output_item.added", `{"type":"response.output_item.added","output_index":0,"sequence_number":1,"item":`+call+`}`) +
		event("response.output_item.done", `{"type":"response.output_item.done","output_index":0,"sequence_number":2,"item":`+call+`}`) +
		event("response.output_item.added", `{"type":"response.output_item.added","output_index":1,"sequence_number":3,"item":`+output+`}`) +
		event("response.output_item.done", `{"type":"response.output_item.done","output_index":1,"sequence_number":4,"item":`+output+`}`) +
		event("response.completed", `{"type":"response.completed","sequence_number":5,"response":{"id":"resp_1","object":"response","created_at":1700000000,"model":"gpt-5.6","status":"completed","output":[`+call+`,`+output+`],"usage":{"input_tokens":3,"output_tokens":2,"total_tokens":5}}}`)
	// 历史回放同样携带整段媒体。
	request := strings.Replace(openAIVideoReadRequest, ` {"type":"function_call","call_id":"call_f"`, " "+output+",\n"+` {"type":"function_call","call_id":"call_f"`, 1)
	require.Greater(t, len(request), 3<<20)

	// 从 viper 默认值出发：SSE 行长等上限必须是生产实际生效的值。
	viper.Reset()
	t.Cleanup(viper.Reset)
	t.Setenv("JWT_SECRET", strings.Repeat("x", 32))
	cfg, err := config.Load()
	require.NoError(t, err)

	for name, passthrough := range map[string]bool{"normal": false, "passthrough": true} {
		t.Run(name, func(t *testing.T) {
			upstream := &httpUpstreamRecorder{resp: &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(stream)),
			}}
			account := &Account{
				ID: 7, Name: "native", Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true,
				Credentials: map[string]any{"api_key": "sk-test"},
				Extra:       map[string]any{"openai_passthrough": passthrough},
			}
			require.Equal(t, passthrough, account.IsOpenAIPassthroughEnabled())
			svc := &OpenAIGatewayService{cfg: cfg, httpUpstream: upstream}
			body := []byte(request)
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(request))

			result, err := svc.Forward(context.Background(), c, account, body)
			require.NoError(t, err)
			require.True(t, result.Stream)
			// 用量只取上游 usage，内联媒体不得被当成文本估算。
			require.Equal(t, []int{3, 2}, []int{result.Usage.InputTokens, result.Usage.OutputTokens})

			require.Equal(t, "https://api.openai.com/v1/responses", upstream.lastReq.URL.String())
			// 比较用 True：失败时不把几 MB 的媒体打进测试日志。
			for _, path := range []string{"input", "tools", "stream", "store", "include"} {
				var want, got any
				require.NoError(t, json.Unmarshal([]byte(gjson.Get(request, path).Raw), &want))
				require.NoError(t, json.Unmarshal([]byte(gjson.GetBytes(upstream.lastBody, path).Raw), &got))
				require.True(t, reflect.DeepEqual(want, got), "请求字段 %s 被改写", path)
			}
			received := recorder.Body.String()
			for i, line := range strings.Split(stream, "\n") {
				if payload, ok := strings.CutPrefix(line, "data: "); ok {
					require.True(t, strings.Contains(received, payload), "第 %d 行的流式事件没有原样到达客户端", i)
				}
			}
		})
	}
}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) { clear(p); return len(p), nil }

// 没有 Content-Length 的上传只能边转发边计数：恰好 512 MB 放行，多一个字节就拒绝，
// 且不写出结束边界，上游得不到完整请求。
func TestOpenAIFileUploadRelayEnforcesSizeWhileStreaming(t *testing.T) {
	for name, size := range map[string]int64{"at limit": OpenAIFileMaxBytes, "over limit": OpenAIFileMaxBytes + 1} {
		t.Run(name, func(t *testing.T) {
			const head = "--b\r\nContent-Disposition: form-data; name=\"purpose\"\r\n\r\nuser_data\r\n" +
				"--b\r\nContent-Disposition: form-data; name=\"file\"; filename=\"a\"\r\n\r\n"
			src := io.MultiReader(strings.NewReader(head), io.LimitReader(zeroReader{}, size), strings.NewReader("\r\n--b--\r\n"))
			tail := &tailWriter{}
			dst := multipart.NewWriter(tail)
			relay := &openAIFileUploadRelay{src: multipart.NewReader(src, "b"), dst: dst,
				maxBytes: OpenAIFileMaxBytes, reserve: func(int64) error { return nil }, relayed: &atomic.Int64{}}
			err := relay.run()
			closed := strings.HasSuffix(string(tail.last), "--"+dst.Boundary()+"--\r\n")
			if size <= OpenAIFileMaxBytes {
				require.NoError(t, err)
				require.Equal(t, size, relay.bytes)
				require.True(t, closed)
				return
			}
			var fileErr *OpenAIFileError
			require.ErrorAs(t, err, &fileErr)
			require.Equal(t, http.StatusRequestEntityTooLarge, fileErr.Status)
			require.False(t, closed)
		})
	}
}

// tailWriter 只保留末尾，避免测试自己缓存整个文件。
type tailWriter struct{ last []byte }

func (w *tailWriter) Write(p []byte) (int, error) {
	w.last = append(w.last, p[max(0, len(p)-256):]...)
	w.last = w.last[max(0, len(w.last)-256):]
	return len(p), nil
}

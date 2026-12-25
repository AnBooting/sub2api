//go:build unit

package handler

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// openAIFailureBillingBaseline 是在 b785c0975（确定性输入错误码加入之前）上用同一组输入
// 实跑得到的入账结果。每行为 入口/前导/事件形态/错误码，其后依次对应
// openAIFailureBillingMessages 的每条文案；每格四个字符依次是
// 无 usage 按 token、无 usage 按次、有 usage 按 token、有 usage 按次：
// “-”没有用量行，“0”有用量行但费用为零，“$”有用量行且计费。
// 未列出的组合在基线上全部没有用量行。
const openAIFailureBillingBaseline = `
chat/created/failed/content_policy_violation 0$$$ 0$$$ 0$$$ 0$$$ 0$$$
chat/created/failed/image_content_policy_violation 0$$$ 0$$$ 0$$$ 0$$$ 0$$$
chat/created/failed/invalid_base64_image 0$$$ 0$$$ 0$$$ 0$$$ 0$$$
chat/created/failed/invalid_prompt 0$$$ 0$$$ 0$$$ 0$$$ 0$$$
chat/created/failed/server_error 0$$$ 0$$$ 0$$$ 0$$$ 0$$$
chat/created/failed_typed/content_policy_violation 0$$$ 0$$$ 0$$$ 0$$$ 0$$$
chat/created/failed_typed/image_content_policy_violation 0$$$ 0$$$ 0$$$ 0$$$ 0$$$
chat/created/failed_typed/invalid_base64_image 0$$$ 0$$$ 0$$$ 0$$$ 0$$$
chat/created/failed_typed/invalid_prompt 0$$$ 0$$$ 0$$$ 0$$$ 0$$$
chat/created/failed_typed/server_error 0$$$ 0$$$ 0$$$ 0$$$ 0$$$
chat/created/flat/content_policy_violation 0$$$ 0$$$ 0$$$ 0$$$ 0$$$
chat/created/flat/image_content_policy_violation 0$$$ 0$$$ 0$$$ 0$$$ 0$$$
chat/created/flat/invalid_base64_image 0$$$ 0$$$ 0$$$ 0$$$ 0$$$
chat/created/flat/invalid_prompt 0$$$ 0$$$ 0$$$ 0$$$ 0$$$
chat/created/flat/server_error 0$$$ 0$$$ 0$$$ 0$$$ 0$$$
chat/created/nested/content_policy_violation 0$$$ 0$$$ 0$$$ 0$$$ 0$$$
chat/created/nested/image_content_policy_violation 0$$$ 0$$$ 0$$$ 0$$$ 0$$$
chat/created/nested/invalid_base64_image 0$$$ 0$$$ 0$$$ 0$$$ 0$$$
chat/created/nested/invalid_prompt 0$$$ 0$$$ 0$$$ 0$$$ 0$$$
chat/created/nested/server_error 0$$$ 0$$$ 0$$$ 0$$$ 0$$$
chat/none/failed/content_policy_violation 0$$$ 0$$$ 0$$$ 0$$$ 0$$$
chat/none/failed/image_content_policy_violation 0$$$ 0$$$ 0$$$ 0$$$ 0$$$
chat/none/failed/invalid_base64_image ---- ---- 0$$$ ---- 0$$$
chat/none/failed/invalid_prompt ---- ---- 0$$$ ---- 0$$$
chat/none/failed/server_error ---- ---- 0$$$ ---- 0$$$
chat/none/failed_typed/content_policy_violation 0$$$ 0$$$ 0$$$ 0$$$ 0$$$
chat/none/failed_typed/image_content_policy_violation 0$$$ 0$$$ 0$$$ 0$$$ 0$$$
chat/none/failed_typed/invalid_base64_image 0$$$ 0$$$ 0$$$ 0$$$ 0$$$
chat/none/failed_typed/invalid_prompt 0$$$ 0$$$ 0$$$ 0$$$ 0$$$
chat/none/failed_typed/server_error 0$$$ 0$$$ 0$$$ 0$$$ 0$$$
chat/none/flat/content_policy_violation ---- 0$$$ 0$$$ 0$$$ 0$$$
chat/none/flat/image_content_policy_violation ---- 0$$$ 0$$$ 0$$$ 0$$$
chat/none/flat/invalid_base64_image ---- 0$$$ 0$$$ 0$$$ 0$$$
chat/none/flat/invalid_prompt ---- 0$$$ 0$$$ 0$$$ 0$$$
chat/none/flat/server_error ---- 0$$$ 0$$$ 0$$$ 0$$$
chat/none/nested/content_policy_violation ---- 0$$$ 0$$$ 0$$$ 0$$$
chat/none/nested/image_content_policy_violation ---- 0$$$ 0$$$ 0$$$ 0$$$
chat/none/nested/invalid_base64_image ---- 0$$$ 0$$$ 0$$$ 0$$$
chat/none/nested/invalid_prompt ---- 0$$$ 0$$$ 0$$$ 0$$$
chat/none/nested/server_error ---- 0$$$ 0$$$ 0$$$ 0$$$
messages/created/failed/content_policy_violation 0$$$ 0$$$ 0$$$ 0$$$ 0$$$
messages/created/failed/image_content_policy_violation 0$$$ 0$$$ 0$$$ 0$$$ 0$$$
messages/created/failed/invalid_base64_image ---- ---- 0$$$ ---- 0$$$
messages/created/failed/invalid_prompt ---- ---- 0$$$ ---- 0$$$
messages/created/failed/server_error ---- ---- 0$$$ ---- 0$$$
messages/created/failed_typed/content_policy_violation 0$$$ 0$$$ 0$$$ 0$$$ 0$$$
messages/created/failed_typed/image_content_policy_violation 0$$$ 0$$$ 0$$$ 0$$$ 0$$$
messages/created/failed_typed/invalid_base64_image 0$$$ 0$$$ 0$$$ 0$$$ 0$$$
messages/created/failed_typed/invalid_prompt 0$$$ 0$$$ 0$$$ 0$$$ 0$$$
messages/created/failed_typed/server_error 0$$$ 0$$$ 0$$$ 0$$$ 0$$$
messages/created/flat/content_policy_violation ---- 0$$$ 0$$$ 0$$$ 0$$$
messages/created/flat/image_content_policy_violation ---- 0$$$ 0$$$ 0$$$ 0$$$
messages/created/flat/invalid_base64_image ---- 0$$$ 0$$$ 0$$$ 0$$$
messages/created/flat/invalid_prompt ---- 0$$$ 0$$$ 0$$$ 0$$$
messages/created/flat/server_error ---- 0$$$ 0$$$ 0$$$ 0$$$
messages/created/nested/content_policy_violation ---- 0$$$ 0$$$ 0$$$ 0$$$
messages/created/nested/image_content_policy_violation ---- 0$$$ 0$$$ 0$$$ 0$$$
messages/created/nested/invalid_base64_image ---- 0$$$ 0$$$ 0$$$ 0$$$
messages/created/nested/invalid_prompt ---- 0$$$ 0$$$ 0$$$ 0$$$
messages/created/nested/server_error ---- 0$$$ 0$$$ 0$$$ 0$$$
messages/none/failed/content_policy_violation 0$$$ 0$$$ 0$$$ 0$$$ 0$$$
messages/none/failed/image_content_policy_violation 0$$$ 0$$$ 0$$$ 0$$$ 0$$$
messages/none/failed/invalid_base64_image ---- ---- 0$$$ ---- 0$$$
messages/none/failed/invalid_prompt ---- ---- 0$$$ ---- 0$$$
messages/none/failed/server_error ---- ---- 0$$$ ---- 0$$$
messages/none/failed_typed/content_policy_violation 0$$$ 0$$$ 0$$$ 0$$$ 0$$$
messages/none/failed_typed/image_content_policy_violation 0$$$ 0$$$ 0$$$ 0$$$ 0$$$
messages/none/failed_typed/invalid_base64_image 0$$$ 0$$$ 0$$$ 0$$$ 0$$$
messages/none/failed_typed/invalid_prompt 0$$$ 0$$$ 0$$$ 0$$$ 0$$$
messages/none/failed_typed/server_error 0$$$ 0$$$ 0$$$ 0$$$ 0$$$
messages/none/flat/content_policy_violation ---- 0$$$ 0$$$ 0$$$ 0$$$
messages/none/flat/image_content_policy_violation ---- 0$$$ 0$$$ 0$$$ 0$$$
messages/none/flat/invalid_base64_image ---- 0$$$ 0$$$ 0$$$ 0$$$
messages/none/flat/invalid_prompt ---- 0$$$ 0$$$ 0$$$ 0$$$
messages/none/flat/server_error ---- 0$$$ 0$$$ 0$$$ 0$$$
messages/none/nested/content_policy_violation ---- 0$$$ 0$$$ 0$$$ 0$$$
messages/none/nested/image_content_policy_violation ---- 0$$$ 0$$$ 0$$$ 0$$$
messages/none/nested/invalid_base64_image ---- 0$$$ 0$$$ 0$$$ 0$$$
messages/none/nested/invalid_prompt ---- 0$$$ 0$$$ 0$$$ 0$$$
messages/none/nested/server_error ---- 0$$$ 0$$$ 0$$$ 0$$$
responses/created/failed/content_policy_violation --$$ --$$ --$$ --$$ --$$
responses/created/failed/image_content_policy_violation --$$ --$$ --$$ --$$ --$$
responses/created/failed/invalid_base64_image ---- ---- --$$ ---- --$$
responses/created/failed/invalid_prompt ---- ---- --$$ ---- --$$
responses/created/failed/server_error ---- ---- --$$ ---- --$$
responses/created/failed_typed/content_policy_violation --$$ --$$ --$$ --$$ --$$
responses/created/failed_typed/image_content_policy_violation --$$ --$$ --$$ --$$ --$$
responses/created/failed_typed/invalid_base64_image --$$ --$$ --$$ --$$ --$$
responses/created/failed_typed/invalid_prompt --$$ --$$ --$$ --$$ --$$
responses/created/failed_typed/server_error --$$ --$$ --$$ --$$ --$$
responses/created/flat/content_policy_violation ---- --$$ --$$ --$$ --$$
responses/created/flat/image_content_policy_violation ---- --$$ --$$ --$$ --$$
responses/created/flat/invalid_base64_image ---- --$$ --$$ --$$ --$$
responses/created/flat/invalid_prompt ---- --$$ --$$ --$$ --$$
responses/created/flat/server_error ---- --$$ --$$ --$$ --$$
responses/created/nested/content_policy_violation ---- --$$ --$$ --$$ --$$
responses/created/nested/image_content_policy_violation ---- --$$ --$$ --$$ --$$
responses/created/nested/invalid_base64_image ---- --$$ --$$ --$$ --$$
responses/created/nested/invalid_prompt ---- --$$ --$$ --$$ --$$
responses/created/nested/server_error ---- --$$ --$$ --$$ --$$
responses/none/failed/content_policy_violation --$$ --$$ --$$ --$$ --$$
responses/none/failed/image_content_policy_violation --$$ --$$ --$$ --$$ --$$
responses/none/failed/invalid_base64_image ---- ---- --$$ ---- --$$
responses/none/failed/invalid_prompt ---- ---- --$$ ---- --$$
responses/none/failed/server_error ---- ---- --$$ ---- --$$
responses/none/failed_typed/content_policy_violation --$$ --$$ --$$ --$$ --$$
responses/none/failed_typed/image_content_policy_violation --$$ --$$ --$$ --$$ --$$
responses/none/failed_typed/invalid_base64_image --$$ --$$ --$$ --$$ --$$
responses/none/failed_typed/invalid_prompt --$$ --$$ --$$ --$$ --$$
responses/none/failed_typed/server_error --$$ --$$ --$$ --$$ --$$
responses/none/flat/content_policy_violation ---- --$$ --$$ --$$ --$$
responses/none/flat/image_content_policy_violation ---- --$$ --$$ --$$ --$$
responses/none/flat/invalid_base64_image ---- --$$ --$$ --$$ --$$
responses/none/flat/invalid_prompt ---- --$$ --$$ --$$ --$$
responses/none/flat/server_error ---- --$$ --$$ --$$ --$$
responses/none/nested/content_policy_violation ---- --$$ --$$ --$$ --$$
responses/none/nested/image_content_policy_violation ---- --$$ --$$ --$$ --$$
responses/none/nested/invalid_base64_image ---- --$$ --$$ --$$ --$$
responses/none/nested/invalid_prompt ---- --$$ --$$ --$$ --$$
responses/none/nested/server_error ---- --$$ --$$ --$$ --$$
`

var openAIFailureBillingMessages = []string{
	"please review your input and try again",
	"bad input",
	"this input is not allowed",
	"Rate limit reached, please slow down",
	"Your input exceeds the context window of this model",
}

func openAIFailureBillingTable(t *testing.T) map[string]string {
	t.Helper()
	table := map[string]string{}
	created := "event: response.created\n" +
		`data: {"type":"response.created","response":{"id":"r","status":"in_progress","output":[]}}` + "\n\n"
	shapes := []struct{ name, format string }{
		{"failed", "event: response.failed\n" + `data: {"type":"response.failed","response":{"id":"r","status":"failed","error":{"code":%q,"message":%q}%s}}` + "\n\n"},
		{"failed_typed", "event: response.failed\n" + `data: {"type":"response.failed","response":{"id":"r","status":"failed","error":{"type":"invalid_request_error","code":%q,"message":%q}%s}}` + "\n\n"},
		{"nested", "event: error\n" + `data: {"type":"error","error":{"code":%q,"message":%q}%s}` + "\n\n"},
		{"flat", "event: error\n" + `data: {"type":"error","code":%q,"message":%q,"param":null%s}` + "\n\n"},
	}
	for _, endpoint := range []struct {
		name, path          string
		stream, passthrough bool
	}{
		{"responses", "responses", true, true},
		{"responses_forward", "responses", true, false},
		{"responses_json", "responses", false, true},
		{"chat", "chat", true, true},
		{"chat_json", "chat", false, true},
		{"messages", "messages", true, true},
		{"messages_json", "messages", false, true},
	} {
		for _, prelude := range []struct{ name, stream string }{{"none", ""}, {"created", created}} {
			for _, shape := range shapes {
				for _, code := range []string{"invalid_prompt", "invalid_base64_image", "image_content_policy_violation", "content_policy_violation", "server_error"} {
					key := strings.Join([]string{endpoint.name, prelude.name, shape.name, code}, "/")
					var cells []string
					for _, message := range openAIFailureBillingMessages {
						cell := ""
						for _, usage := range []string{"", `,"usage":{"input_tokens":10,"output_tokens":0}`} {
							for _, perRequest := range []bool{false, true} {
								stream := prelude.stream + fmt.Sprintf(shape.format, code, message, usage)
								run := runOpenAIInputRejection(t, endpoint.path, endpoint.stream, endpoint.passthrough, perRequest, stream, nil)
								require.LessOrEqual(t, len(run.rows), 1, key)
								switch {
								case len(run.rows) == 0:
									cell += "-"
								case run.rows[0].TotalCost == 0:
									cell += "0"
								default:
									cell += "$"
								}
							}
						}
						cells = append(cells, cell)
					}
					table[key] = strings.Join(cells, " ")
				}
			}
		}
	}
	return table
}

// 失败请求是否入账以基线为准：不再换号重放只改变尝试次数，不改变计费。
func TestOpenAIFailureBillingMatchesBaseline(t *testing.T) {
	want := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(openAIFailureBillingBaseline), "\n") {
		key, cells, ok := strings.Cut(line, " ")
		require.True(t, ok, line)
		want[key] = cells
	}
	unbilled := strings.TrimSpace(strings.Repeat("---- ", len(openAIFailureBillingMessages)))
	got := openAIFailureBillingTable(t)
	for key, cells := range got {
		expected, ok := want[key]
		if !ok {
			expected = unbilled
		}
		require.Equal(t, expected, cells, key)
		delete(want, key)
	}
	require.Empty(t, want, "基线表含有未覆盖的组合")
}

// 单条事件之外的两种次序，期望值同样取自基线实跑。
func TestOpenAIFailureBillingMatchesBaselineForSequences(t *testing.T) {
	failed := func(message string) string {
		return "event: response.failed\n" + `data: {"type":"response.failed","response":{"id":"r","status":"failed","error":{"code":"invalid_prompt","message":"` + message + `"},"usage":{"input_tokens":10,"output_tokens":0}}}` + "\n\n"
	}
	t.Run("error that failed over then response.failed that did not", func(t *testing.T) {
		stream := "event: error\n" + `data: {"type":"error","code":"invalid_prompt","message":"please try again","param":null}` + "\n\n" + failed("not allowed")
		require.Empty(t, runOpenAIInputRejection(t, "responses", true, true, false, stream, nil).rows)
	})
	t.Run("chat keepalive before the rejection", func(t *testing.T) {
		reader, writer := io.Pipe()
		go func() {
			time.Sleep(1300 * time.Millisecond) // 心跳间隔为 1 秒
			_, _ = io.WriteString(writer, failed("bad input"))
			_ = writer.Close()
		}()
		run := runOpenAIInputRejectionWith(t, "chat", true, true, false, []*http.Response{{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       reader,
		}})
		require.True(t, strings.HasPrefix(run.body, ":\n\n"), "必须先写出心跳: %q", run.body)
		require.Len(t, run.calls, 1)
		require.Len(t, run.rows, 1)
	})
}

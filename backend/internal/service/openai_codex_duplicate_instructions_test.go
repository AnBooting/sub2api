//go:build unit

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func codexInputMessage(role string, texts ...string) map[string]any {
	parts := make([]any, 0, len(texts))
	for _, text := range texts {
		parts = append(parts, map[string]any{"type": "input_text", "text": text})
	}
	return map[string]any{"type": "message", "role": role, "content": parts}
}

func codexRequestBody(t *testing.T, model string, extra map[string]any, input ...any) string {
	t.Helper()
	req := map[string]any{"model": model, "stream": true, "input": input}
	for key, value := range extra {
		req[key] = value
	}
	body, err := json.Marshal(req)
	require.NoError(t, err)
	return string(body)
}

// countPromptCopies 统计上游请求体所有字符串值里 prompt 出现的次数。
func countPromptCopies(t *testing.T, body []byte, prompt string) int {
	t.Helper()
	var decoded any
	require.NoError(t, json.Unmarshal(body, &decoded))
	var walk func(any) int
	walk = func(value any) int {
		total := 0
		switch v := value.(type) {
		case string:
			total = strings.Count(v, prompt)
		case []any:
			for _, item := range v {
				total += walk(item)
			}
		case map[string]any:
			for _, item := range v {
				total += walk(item)
			}
		}
		return total
	}
	return walk(decoded)
}

func requireSingleCodexPrompt(t *testing.T, body []byte, prompt string) {
	t.Helper()
	require.Equal(t, 1, countPromptCopies(t, body, prompt))
	instructions := gjson.GetBytes(body, "instructions")
	require.True(t, instructions.Exists())
	require.Equal(t, `""`, instructions.Raw)
}

func TestOpenAIOAuthResponses_InputPromptNotDuplicated(t *testing.T) {
	for _, tt := range []struct {
		name, model string
		passthrough bool
	}{
		{"transform gpt-5.6", "gpt-5.6", false},
		{"transform gpt-6.1-sol", "gpt-6.1-sol", false},
		{"transform gpt-6-luna", "gpt-6-luna", false},
		{"transform codex", "gpt-5.3-codex", false},
		{"passthrough codex", "gpt-5.3-codex", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			prompt := defaultCodexSynthInstructions(tt.model)
			upstream := instructionsEchoUpstream(`""`)
			_, rec, err := instructionsEchoForward(t, instructionsEchoOAuthAccount(tt.passthrough), upstream,
				codexRequestBody(t, tt.model, nil,
					codexInputMessage("developer", "<permissions>", "\n"+prompt+"\n\nextra rules"),
					codexInputMessage("user", "Hi")))
			require.NoError(t, err)
			requireSingleCodexPrompt(t, upstream.lastBody, prompt)
			require.Equal(t, "developer", gjson.GetBytes(upstream.lastBody, "input.0.role").String())
			// 客户端没有发送 instructions，回显仍还原为 null。
			require.Equal(t, gjson.Null, sseResponseInstructions(t, rec.Body.String(), "response.completed").Type)
		})
	}
}

func TestOpenAIOAuthCompact_InputPromptNotDuplicated(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, passthrough := range []bool{false, true} {
		const model = "gpt-5.3-codex"
		prompt := defaultCodexSynthInstructions(model)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses/compact", bytes.NewReader(nil))
		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"id":"r","object":"response","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":1,"output_tokens":1}}`)),
		}}
		svc := &OpenAIGatewayService{cfg: &config.Config{}, httpUpstream: upstream}
		_, err := svc.Forward(context.Background(), c, instructionsEchoOAuthAccount(passthrough), []byte(
			codexRequestBody(t, model, map[string]any{"stream": false}, codexInputMessage("developer", prompt), codexInputMessage("user", "Hi"))))
		require.NoError(t, err)
		requireSingleCodexPrompt(t, upstream.lastBody, prompt)
	}
}

func TestOpenAIOAuthChatResponsesShape_InputPromptNotDuplicated(t *testing.T) {
	prompt := defaultCodexSynthInstructions("gpt-5.4")
	body := codexRequestBody(t, "gpt-5.4", nil, codexInputMessage("developer", prompt), codexInputMessage("user", "Hi"))
	requireSingleCodexPrompt(t, forwardOAuthChatCompletionsForUpstreamBody(t, []byte(body)), prompt)
}

func TestOpenAIOAuthWSv2_InputPromptNotDuplicated(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const model = "gpt-6.1-sol"
	prompt := defaultCodexSynthInstructions(model)
	captureConn := &openAIWSCaptureConn{events: [][]byte{
		[]byte(`{"type":"response.completed","response":{"id":"r","model":"gpt-6.1-sol","usage":{"input_tokens":1,"output_tokens":1}}}`),
	}}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/openai/v1/responses", nil)
	cfg := &config.Config{}
	cfg.Gateway.OpenAIWS.Enabled = true
	cfg.Gateway.OpenAIWS.OAuthEnabled = true
	cfg.Gateway.OpenAIWS.ResponsesWebsocketsV2 = true
	cfg.Gateway.OpenAIWS.MaxConnsPerAccount = 1
	cfg.Gateway.OpenAIWS.MaxIdlePerAccount = 1
	svc := &OpenAIGatewayService{
		cfg:              cfg,
		httpUpstream:     &httpUpstreamRecorder{},
		cache:            &stubGatewayCache{},
		openaiWSResolver: NewOpenAIWSProtocolResolver(cfg),
		toolCorrector:    NewCodexToolCorrector(),
		openaiWSPool:     newOpenAIWSConnPool(cfg),
	}
	svc.openaiWSPool.setClientDialerForTest(&openAIWSCaptureDialer{conn: captureConn})
	account := instructionsEchoOAuthAccount(false)
	account.Extra = map[string]any{"responses_websockets_v2_enabled": true}
	_, err := svc.Forward(context.Background(), c, account, []byte(
		codexRequestBody(t, model, map[string]any{"stream": false}, codexInputMessage("developer", prompt), codexInputMessage("user", "Hi"))))
	require.NoError(t, err)
	requireSingleCodexPrompt(t, []byte(requestToJSONString(captureConn.lastWrite)), prompt)
}

func TestOpenAIOAuthResponses_DefaultPromptStillAddedWithoutExactInputCopy(t *testing.T) {
	const model = "gpt-5.3-codex"
	prompt := defaultCodexSynthInstructions(model)
	half := len(prompt) / 2
	for name, item := range map[string]any{
		"user role":      codexInputMessage("user", prompt),
		"assistant role": codexInputMessage("assistant", prompt),
		"truncated":      codexInputMessage("developer", prompt[:len(prompt)-1]),
		"edited":         codexInputMessage("developer", strings.Replace(prompt, "Codex", "Codey", 1)),
		"split parts":    codexInputMessage("developer", prompt[:half], prompt[half:]),
		"not text":       map[string]any{"type": "message", "role": "developer", "content": []any{map[string]any{"type": "input_file", "text": prompt}}},
		"other field":    map[string]any{"type": "message", "role": "developer", "content": "short", "note": prompt},
	} {
		for _, passthrough := range []bool{false, true} {
			t.Run(name, func(t *testing.T) {
				upstream := instructionsEchoUpstream(`""`)
				_, _, err := instructionsEchoForward(t, instructionsEchoOAuthAccount(passthrough), upstream,
					codexRequestBody(t, model, nil, item, codexInputMessage("user", "Hi")))
				require.NoError(t, err)
				require.Equal(t, prompt, gjson.GetBytes(upstream.lastBody, "instructions").String())
			})
		}
	}
}

func TestOpenAIOAuthResponses_ClientInstructionsKeptWithInputPrompt(t *testing.T) {
	const model = "gpt-5.3-codex"
	for _, passthrough := range []bool{false, true} {
		upstream := instructionsEchoUpstream(`""`)
		_, _, err := instructionsEchoForward(t, instructionsEchoOAuthAccount(passthrough), upstream,
			codexRequestBody(t, model, map[string]any{"instructions": "client rule"},
				codexInputMessage("developer", defaultCodexSynthInstructions(model)), codexInputMessage("user", "Hi")))
		require.NoError(t, err)
		require.Equal(t, "client rule", gjson.GetBytes(upstream.lastBody, "instructions").String())
	}
}

// system 消息会被搬进 instructions，搬运后也只能剩一份。
func TestOpenAIOAuthResponses_SystemPromptPromotedOnce(t *testing.T) {
	const model = "gpt-6.1-sol"
	prompt := defaultCodexSynthInstructions(model)
	upstream := instructionsEchoUpstream(`""`)
	_, _, err := instructionsEchoForward(t, instructionsEchoOAuthAccount(false), upstream,
		codexRequestBody(t, model, nil, map[string]any{"role": "system", "content": prompt}, codexInputMessage("user", "Hi")))
	require.NoError(t, err)
	require.Equal(t, prompt, gjson.GetBytes(upstream.lastBody, "instructions").String())
	require.Equal(t, 1, countPromptCopies(t, upstream.lastBody, prompt))
}

// 三种发法都必须在每条路径上生效，切换时只改 codexInstructionsWhenInputCarriesDefault。
func TestOpenAIOAuthResponses_InputPromptInstructionsForms(t *testing.T) {
	const model = "gpt-5.3-codex"
	prompt := defaultCodexSynthInstructions(model)
	original := codexInstructionsWhenInputCarriesDefault
	t.Cleanup(func() { codexInstructionsWhenInputCarriesDefault = original })
	for _, form := range []any{nil, "", "."} {
		codexInstructionsWhenInputCarriesDefault = form
		bodies := map[string][]byte{}
		for name, passthrough := range map[string]bool{"transform": false, "passthrough": true} {
			upstream := instructionsEchoUpstream(`""`)
			_, _, err := instructionsEchoForward(t, instructionsEchoOAuthAccount(passthrough), upstream,
				codexRequestBody(t, model, nil, codexInputMessage("developer", prompt), codexInputMessage("user", "Hi")))
			require.NoError(t, err)
			bodies[name] = upstream.lastBody
		}
		upstream := instructionsEchoUpstream(`""`)
		_, _, err := instructionsEchoForward(t, instructionsEchoOAuthAccount(false), upstream,
			codexRequestBody(t, model, map[string]any{"instructions": nil}, codexInputMessage("developer", prompt)))
		require.NoError(t, err)
		bodies["null instructions"] = upstream.lastBody
		bodies["chat"] = forwardOAuthChatCompletionsForUpstreamBody(t, []byte(
			codexRequestBody(t, "gpt-5.4", nil, codexInputMessage("developer", defaultCodexSynthInstructions("gpt-5.4")))))
		for name, body := range bodies {
			require.Equal(t, form, gjson.GetBytes(body, "instructions").Value(), "%s %v", name, form)
			require.Equal(t, form != nil, gjson.GetBytes(body, "instructions").Exists(), "%s %v", name, form)
		}
	}
}

func BenchmarkCodexRawInputCarriesPrompt(b *testing.B) {
	prompt := defaultCodexSynthInstructions("gpt-6.1-sol")
	message := func(role, text string) string {
		encoded, _ := json.Marshal(codexInputMessage(role, text))
		return string(encoded)
	}
	history := strings.Repeat(message("user", strings.Repeat(`line "quoted"`+"\n", 2000))+",", 300)
	for name, input := range map[string]string{
		"hit_first":   "[" + message("developer", prompt) + "," + strings.TrimSuffix(history, ",") + "]",
		"miss":        "[" + message("developer", "short") + "," + strings.TrimSuffix(history, ",") + "]",
		"small_input": "[" + message("user", "hi") + "]",
	} {
		parsed := gjson.Parse(input)
		b.Run(name, func(b *testing.B) {
			b.SetBytes(int64(len(input)))
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				codexRawInputCarriesPrompt(parsed, prompt)
			}
		})
	}
	body := []byte(`{"model":"m","input":[` + strings.TrimSuffix(history, ",") + `]}`)
	b.Run("reference_request_view", func(b *testing.B) {
		b.SetBytes(int64(len(body)))
		for i := 0; i < b.N; i++ {
			newOpenAIRequestView(body)
		}
	})
}

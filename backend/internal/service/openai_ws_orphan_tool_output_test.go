//go:build unit

package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const (
	orphanTestImage  = "data:image/png;base64,iVBORw0KGgo="
	orphanTestAudio  = "data:audio/wav;base64,UklGRiQAAABXQVZF"
	orphanTestOutput = `{"type":"custom_tool_call_output","call_id":"call_1","output":[{"type":"input_text","text":"done"},{"type":"input_image","image_url":"` + orphanTestImage + `"},{"type":"input_audio","audio_url":"` + orphanTestAudio + `"}]}`
	orphanTestStray  = `{"type":"custom_tool_call_output","call_id":"call_unknown","output":"stray"}`
	orphanTestUser   = `{"type":"message","role":"user","content":[{"type":"input_text","text":"next"}]}`
	orphanTestCall   = `[{"type":"custom_tool_call","id":"ctc_1","call_id":"call_1","name":"exec","input":"pwd"}]`
)

func orphanTestFrame(windowID string, items ...string) string {
	return `{"type":"response.create","model":"gpt-5.1","store":false,"client_metadata":{"x-codex-window-id":"` + windowID + `"},"input":[` + strings.Join(items, ",") + `]}`
}

func orphanTestCompleted(responseID, output string) string {
	return `{"type":"response.completed","response":{"id":"` + responseID + `","model":"gpt-5.1","output":` + output + `,"usage":{"input_tokens":1,"output_tokens":1}}}`
}

// runOAuthOrphanToolOutputSession plays the frames through an OAuth account and
// returns the request bodies that reached upstream.
func runOAuthOrphanToolOutputSession(t *testing.T, bridge bool, frames ...string) []string {
	t.Helper()
	gin.SetMode(gin.TestMode)

	cfg := &config.Config{}
	cfg.Security.URLAllowlist.Enabled = false
	cfg.Security.URLAllowlist.AllowInsecureHTTP = true
	cfg.Gateway.OpenAIWS.Enabled = true
	cfg.Gateway.OpenAIWS.OAuthEnabled = true
	cfg.Gateway.OpenAIWS.APIKeyEnabled = true
	cfg.Gateway.OpenAIWS.ResponsesWebsocketsV2 = true
	cfg.Gateway.OpenAIWS.HTTPBridgeEnabled = true
	cfg.Gateway.OpenAIWS.IngressPreviousResponseRecoveryEnabled = true
	cfg.Gateway.OpenAIWS.StoreDisabledConnMode = "strict"
	cfg.Gateway.OpenAIWS.StoreDisabledForceNewConn = true
	cfg.Gateway.OpenAIWS.StickySessionTTLSeconds = 3600
	cfg.Gateway.OpenAIWS.StickyResponseIDTTLSeconds = 3600
	cfg.Gateway.OpenAIWS.MaxConnsPerAccount = 1
	cfg.Gateway.OpenAIWS.MaxIdlePerAccount = 1
	cfg.Gateway.OpenAIWS.QueueLimitPerConn = 8
	cfg.Gateway.OpenAIWS.DialTimeoutSeconds = 3
	cfg.Gateway.OpenAIWS.ReadTimeoutSeconds = 3
	cfg.Gateway.OpenAIWS.WriteTimeoutSeconds = 3
	if bridge {
		cfg.Gateway.OpenAIWS.HTTPBridgeThresholdBytes = 1
	}

	upstream := &httpUpstreamRecorder{}
	conn := &openAIWSCaptureConn{}
	for i := range frames {
		output := "[]"
		if i == 0 {
			output = orphanTestCall
		}
		event := orphanTestCompleted("resp_"+string(rune('1'+i)), output)
		conn.events = append(conn.events, []byte(event))
		upstream.responses = append(upstream.responses, &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader("data: " + event + "\n\n")),
		})
	}
	pool := newOpenAIWSConnPool(cfg)
	pool.setClientDialerForTest(&openAIWSCaptureDialer{conn: conn})
	svc := &OpenAIGatewayService{
		cfg: cfg, httpUpstream: upstream, cache: &stubGatewayCache{}, openaiWSPool: pool,
		openaiWSResolver: NewOpenAIWSProtocolResolver(cfg), toolCorrector: NewCodexToolCorrector(),
	}
	account := &Account{
		ID: 9101, Name: "oauth-orphan-output", Platform: PlatformOpenAI, Type: AccountTypeOAuth,
		Credentials: map[string]any{"access_token": "test-token"},
		Extra:       map[string]any{"responses_websockets_v2_enabled": true},
		Concurrency: 1, Status: StatusActive, Schedulable: true,
	}

	errCh := make(chan error, 1)
	wsServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serverConn, err := coderws.Accept(w, r, nil)
		if err != nil {
			errCh <- err
			return
		}
		defer func() { _ = serverConn.CloseNow() }()
		_, first, err := serverConn.Read(r.Context())
		if err != nil {
			errCh <- err
			return
		}
		ginCtx, _ := gin.CreateTestContext(httptest.NewRecorder())
		ginCtx.Request = r.Clone(r.Context())
		errCh <- svc.ProxyResponsesWebSocketFromClient(r.Context(), ginCtx, serverConn, account, "test-token", first, nil)
	}))
	defer wsServer.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client, _, err := coderws.Dial(ctx, "ws"+strings.TrimPrefix(wsServer.URL, "http"), nil)
	require.NoError(t, err)
	defer func() { _ = client.CloseNow() }()
	for _, frame := range frames {
		require.NoError(t, client.Write(ctx, coderws.MessageText, []byte(frame)))
		_, event, readErr := client.Read(ctx)
		require.NoError(t, readErr)
		require.Equal(t, "response.completed", gjson.GetBytes(event, "type").String())
	}
	require.NoError(t, client.Close(coderws.StatusNormalClosure, "done"))
	select {
	case proxyErr := <-errCh:
		require.NoError(t, proxyErr)
	case <-ctx.Done():
		t.Fatal("timed out waiting for websocket proxy to finish")
	}

	var bodies []string
	if bridge {
		for _, body := range upstream.bodies {
			bodies = append(bodies, string(body))
		}
	} else {
		for _, write := range conn.writes {
			bodies = append(bodies, requestToJSONString(write))
		}
	}
	require.Len(t, bodies, len(frames))
	return bodies
}

func TestOpenAIGatewayService_ProxyResponsesWebSocketFromClient_OAuthToolOutputArrayBackfillsPreviousResponseID(t *testing.T) {
	bodies := runOAuthOrphanToolOutputSession(t, false,
		orphanTestFrame("w1", orphanTestUser), orphanTestFrame("w1", orphanTestOutput))
	require.Equal(t, "resp_1", gjson.Get(bodies[1], "previous_response_id").String())
	require.Len(t, gjson.Get(bodies[1], "input").Array(), 1)
	require.Equal(t, orphanTestImage, gjson.Get(bodies[1], "input.0.output.1.image_url").String())
	require.Equal(t, orphanTestAudio, gjson.Get(bodies[1], "input.0.output.2.audio_url").String())
}

func TestOpenAIWSHTTPBridgeOAuthToolOutputArrayReplaysMatchingCall(t *testing.T) {
	bodies := runOAuthOrphanToolOutputSession(t, true,
		orphanTestFrame("w1", orphanTestUser), orphanTestFrame("w1", orphanTestOutput))
	require.Equal(t, `["message","custom_tool_call","custom_tool_call_output"]`, gjson.Get(bodies[1], "input.#.type").Raw)
	require.Equal(t, "call_1", gjson.Get(bodies[1], "input.1.call_id").String())
	require.Equal(t, orphanTestImage, gjson.Get(bodies[1], "input.2.output.1.image_url").String())
	require.Equal(t, orphanTestAudio, gjson.Get(bodies[1], "input.2.output.2.audio_url").String())
}

// A new Codex context window discards the previous response and replay chain,
// so a tool output without its call has nothing left to anchor to.
func TestOpenAIGatewayService_ProxyResponsesWebSocketFromClient_OAuthDropsUnanchoredToolOutput(t *testing.T) {
	for name, bridge := range map[string]bool{"native": false, "http_bridge": true} {
		t.Run(name, func(t *testing.T) {
			bodies := runOAuthOrphanToolOutputSession(t, bridge,
				orphanTestFrame("w1", orphanTestUser), orphanTestFrame("w2", orphanTestOutput, orphanTestUser))
			require.False(t, gjson.Get(bodies[1], "previous_response_id").Exists())
			require.Equal(t, `["message"]`, gjson.Get(bodies[1], "input.#.type").Raw)
		})
	}
}

func TestOpenAIWSHTTPBridgeOAuthDropsToolOutputMissingFromReplayHistory(t *testing.T) {
	bodies := runOAuthOrphanToolOutputSession(t, true,
		orphanTestFrame("w1", orphanTestUser),
		orphanTestFrame("w1", orphanTestStray, orphanTestOutput),
		orphanTestFrame("w1", orphanTestOutput))
	for _, body := range bodies[1:] {
		require.NotContains(t, body, "call_unknown")
		require.Contains(t, body, orphanTestImage)
	}
}

func TestDropOpenAIWSUnanchoredToolOutputsMatchesOrphanSanitizer(t *testing.T) {
	oauth := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	for name, items := range map[string]string{
		"orphan":            orphanTestStray + "," + orphanTestUser,
		"all orphans":       orphanTestStray,
		"paired":            `{"type":"custom_tool_call","call_id":"call_1","name":"exec","input":"x"},` + orphanTestOutput,
		"call id from item": `{"type":"custom_tool_call","id":"call_1","name":"exec","input":"x"},` + orphanTestOutput,
		"item reference":    `{"type":"item_reference","id":"call_1"},` + orphanTestOutput,
		"missing call id":   `{"type":"function_call_output","output":"x"},` + orphanTestUser,
		"standalone named":  `{"type":"function_call_output","name":"create_thread","output":"x"}`,
	} {
		t.Run(name, func(t *testing.T) {
			payload := []byte(`{"model":"gpt-5.1","input":[` + items + `]}`)
			var want map[string]any
			require.NoError(t, json.Unmarshal(payload, &want))
			sanitizeOpenAIResponsesOrphanToolOutputs(want, want["input"].([]any), false)
			wantJSON, err := json.Marshal(want)
			require.NoError(t, err)

			got, _, err := dropOpenAIWSUnanchoredToolOutputs(oauth, payload, nil)
			require.NoError(t, err)
			require.JSONEq(t, string(wantJSON), string(got))
		})
	}

	payload := []byte(`{"input":[` + orphanTestStray + `]}`)
	got, dropped, err := dropOpenAIWSUnanchoredToolOutputs(&Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey}, payload, nil)
	require.NoError(t, err)
	require.Zero(t, dropped, "API-key accounts keep the existing behavior")
	require.Equal(t, payload, got)
}

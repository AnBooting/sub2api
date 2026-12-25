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

type toolOutputSession struct {
	bridge  bool
	apiKey  bool
	hooks   *OpenAIWSIngressHooks
	outputs []string // upstream output per turn; a full event object is sent verbatim
	frames  []string
}

// runOAuthOrphanToolOutputSession plays the frames through an OAuth account
// whose first response issues call_1, and returns the bodies upstream received.
func runOAuthOrphanToolOutputSession(t *testing.T, bridge bool, frames ...string) []string {
	t.Helper()
	bodies, err := toolOutputSession{bridge: bridge, outputs: []string{orphanTestCall}, frames: frames}.run(t)
	require.NoError(t, err)
	require.Len(t, bodies, len(frames))
	return bodies
}

// run returns the request bodies that reached upstream and the error that
// ended the session, if any.
func (session toolOutputSession) run(t *testing.T) ([]string, error) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	bridge, frames := session.bridge, session.frames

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
		if i < len(session.outputs) {
			output = session.outputs[i]
		}
		event := output
		if strings.HasPrefix(output, "[") {
			event = orphanTestCompleted("resp_"+string(rune('1'+i)), output)
		}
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
	if session.apiKey {
		account.Type = AccountTypeAPIKey
		account.Credentials = map[string]any{"api_key": "test-token"}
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
		errCh <- svc.ProxyResponsesWebSocketFromClient(r.Context(), ginCtx, serverConn, account, "test-token", first, session.hooks)
	}))
	defer wsServer.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client, _, err := coderws.Dial(ctx, "ws"+strings.TrimPrefix(wsServer.URL, "http"), nil)
	require.NoError(t, err)
	defer func() { _ = client.CloseNow() }()
	for _, frame := range frames {
		require.NoError(t, client.Write(ctx, coderws.MessageText, []byte(frame)))
		if _, _, readErr := client.Read(ctx); readErr != nil {
			break // The proxy ended the session; its error is returned below.
		}
	}
	_ = client.Close(coderws.StatusNormalClosure, "done")
	var proxyErr error
	select {
	case proxyErr = <-errCh:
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
	return bodies, proxyErr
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

const (
	parallelTestCalls = `[{"type":"custom_tool_call","id":"ctc_1","call_id":"call_1","name":"exec","input":"a"},{"type":"custom_tool_call","id":"ctc_2","call_id":"call_2","name":"exec","input":"b"}]`
	parallelTestOut1  = `{"type":"custom_tool_call_output","call_id":"call_1","output":"one"}`
	parallelTestOut2  = `{"type":"custom_tool_call_output","call_id":"call_2","output":"two"}`
	parallelTestCall1 = `{"type":"custom_tool_call","id":"ctc_1","call_id":"call_1","name":"exec","input":"a"}`
	parallelTestCall3 = `{"type":"custom_tool_call","id":"ctc_3","call_id":"call_3","name":"exec","input":"c"}`
	parallelTestOut3  = `{"type":"custom_tool_call_output","call_id":"call_3","output":"three"}`
	noCallIDOutput    = `{"type":"function_call_output","output":"no id"}`
	prevNotFoundEvent = `{"type":"error","error":{"type":"invalid_request_error","code":"previous_response_not_found","message":"Previous response not found"}}`
)

// upstreamInput renders one upstream body as "previous_response_id|type:call_id ...".
func upstreamInput(body string) string {
	var items []string
	for _, item := range gjson.Get(body, "input").Array() {
		name := map[string]string{"custom_tool_call": "call", "custom_tool_call_output": "out"}[item.Get("type").String()]
		if name == "" {
			name = item.Get("type").String()
		}
		if callID := item.Get("call_id").String(); callID != "" {
			name += ":" + strings.TrimPrefix(callID, "call_")
		}
		items = append(items, name)
	}
	return gjson.Get(body, "previous_response_id").String() + "|" + strings.Join(items, " ")
}

func requireTryAgainLater(t *testing.T, err error) {
	t.Helper()
	var closeErr *OpenAIWSClientCloseError
	require.ErrorAs(t, err, &closeErr)
	require.Equal(t, coderws.StatusTryAgainLater, closeErr.StatusCode())
}

func TestOpenAIWSNativeOAuthToolOutputsAreAnchoredOrRefused(t *testing.T) {
	frame := func(items ...string) string { return orphanTestFrame("w1", items...) }
	first := frame(orphanTestUser)
	withSearch := strings.Replace(first, `"store":false`, `"store":false,"tools":[{"type":"web_search"}]`, 1)
	reasoning := `[{"type":"reasoning","id":"rs_1","summary":[]},` + strings.TrimPrefix(parallelTestCalls, "[")
	for name, tc := range map[string]struct {
		outputs []string
		frames  []string
		want    []string // expected upstream input after the first turn
		refused bool
	}{
		"resend after lost anchor replays the call": {
			outputs: []string{orphanTestCall, prevNotFoundEvent},
			frames:  []string{first, frame(parallelTestOut1), frame(parallelTestOut1)},
			want:    []string{"resp_1|out:1", "|message call:1 out:1"},
		},
		"resend after lost anchor replays reasoning and leaves out the unanswered call": {
			outputs: []string{reasoning, prevNotFoundEvent},
			frames:  []string{first, frame(parallelTestOut1, parallelTestOut2), frame(parallelTestOut1, orphanTestUser)},
			want:    []string{"resp_1|out:1 out:2", "|message reasoning call:1 out:1 message"},
		},
		// With web search declared, native turns remember tool calls only.
		"resend after lost anchor with incomplete history": {
			outputs: []string{reasoning, prevNotFoundEvent},
			frames:  []string{withSearch, frame(parallelTestOut1, parallelTestOut2), frame(parallelTestOut1, orphanTestUser)},
			want:    []string{"resp_1|out:1 out:2"},
			refused: true,
		},
		"full resend after lost anchor drops a stray": {
			outputs: []string{orphanTestCall, prevNotFoundEvent},
			frames:  []string{first, frame(parallelTestOut1), frame(orphanTestUser, parallelTestCall1, parallelTestOut1, orphanTestStray)},
			want:    []string{"resp_1|out:1", "|message call:1 out:1"},
		},
		"output without call_id": {
			outputs: []string{orphanTestCall},
			frames:  []string{first, frame(parallelTestOut1, noCallIDOutput)},
			want:    []string{"resp_1|out:1"},
		},
		"client pair next to pending outputs": {
			outputs: []string{parallelTestCalls},
			frames:  []string{first, frame(parallelTestCall3, parallelTestOut3, parallelTestOut1, parallelTestOut2)},
			want:    []string{"resp_1|call:3 out:3 out:1 out:2"},
		},
		"self-contained input with a stray": {
			outputs: []string{orphanTestCall},
			frames:  []string{first, frame(orphanTestUser, parallelTestCall1, parallelTestOut1, orphanTestStray)},
			want:    []string{"|message call:1 out:1"},
		},
		"nothing but an output without call_id": {
			outputs: []string{orphanTestCall},
			frames:  []string{first, frame(noCallIDOutput)},
			refused: true,
		},
		"new window with nothing but an old output": {
			outputs: []string{orphanTestCall},
			frames:  []string{first, orphanTestFrame("w2", parallelTestOut1)},
			refused: true,
		},
		"new window carrying the old anchor": {
			outputs: []string{orphanTestCall},
			frames: []string{first, strings.Replace(orphanTestFrame("w2", parallelTestOut1),
				`"store":false`, `"store":false,"previous_response_id":"resp_1"`, 1)},
			refused: true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			bodies, err := toolOutputSession{outputs: tc.outputs, frames: tc.frames}.run(t)
			var got []string
			for _, body := range bodies[1:] {
				got = append(got, upstreamInput(body))
			}
			require.Equal(t, tc.want, got)
			if tc.refused {
				requireTryAgainLater(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

// The first turn's stale parent was never seen here, so an output that belongs
// to it cannot be told apart from a stray and must not vanish.
func TestOpenAIWSNativeOAuthRefusesOutputOfUnseenParent(t *testing.T) {
	calls := &openAIWSIssuedToolCalls{}
	calls.startTurn("resp_elsewhere", "")
	oauth := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	resolution, err := calls.resolveToolOutputs(oauth, []byte(`{"input":[`+parallelTestOut1+`,`+orphanTestUser+`]}`), nil)
	require.NoError(t, err)
	require.True(t, resolution.needsAnchor)
	require.False(t, resolution.inHistory)
	require.Zero(t, resolution.dropped)

	calls.startTurn("", "")
	resolution, err = calls.resolveToolOutputs(oauth, []byte(`{"input":[`+parallelTestOut1+`,`+orphanTestUser+`]}`), nil)
	require.NoError(t, err)
	require.False(t, resolution.needsAnchor)
	require.Equal(t, 1, resolution.dropped)
}

func TestOpenAIWSHTTPBridgeToolOutputsAnsweredOverTwoTurns(t *testing.T) {
	frames := []string{
		orphanTestFrame("w1", orphanTestUser),
		orphanTestFrame("w1", parallelTestOut1),
		orphanTestFrame("w1", parallelTestOut2),
	}
	bodies, err := toolOutputSession{bridge: true, outputs: []string{parallelTestCalls}, frames: frames}.run(t)
	require.NoError(t, err)
	require.Len(t, bodies, 3)
	require.Equal(t, "|message call:1 out:1", upstreamInput(bodies[1]), "an unanswered call must not reach upstream")
	require.Equal(t, "|message call:1 call:2 out:1 out:2", upstreamInput(bodies[2]))

	bodies, err = toolOutputSession{bridge: true, apiKey: true, outputs: []string{parallelTestCalls}, frames: frames}.run(t)
	require.NoError(t, err)
	require.Len(t, bodies, 3)
	require.Equal(t, "|message call:1 out:1 out:2", upstreamInput(bodies[2]), "API-key accounts keep the existing behavior")
}

func TestOpenAIWSHTTPBridgeLostHistory(t *testing.T) {
	for name, tc := range map[string]struct {
		items []string
		want  string
	}{
		"self-contained input drops a stray": {
			items: []string{orphanTestUser, parallelTestCall1, parallelTestOut1, orphanTestStray, orphanTestUser},
			want:  "|message call:1 out:1 message",
		},
		"incremental output":                {items: []string{parallelTestOut1}},
		"incremental output with a message": {items: []string{parallelTestOut1, orphanTestUser}},
		"incremental output next to a pair": {items: []string{parallelTestCall3, parallelTestOut3, parallelTestOut1}},
		"nothing but a stray":               {items: []string{orphanTestStray}},
	} {
		t.Run(name, func(t *testing.T) {
			history := &ResponsesWSBridgeHistory{}
			require.True(t, history.TryReserve(ResponsesWSBridgeHistoryLimit-100))
			defer history.Release(ResponsesWSBridgeHistoryLimit - 100)
			bodies, err := toolOutputSession{
				bridge: true, hooks: &OpenAIWSIngressHooks{BridgeHistory: history}, outputs: []string{orphanTestCall},
				frames: []string{orphanTestFrame("w1", orphanTestUser), orphanTestFrame("w1", tc.items...)},
			}.run(t)
			if tc.want == "" {
				require.Len(t, bodies, 1)
				requireTryAgainLater(t, err)
				return
			}
			require.NoError(t, err)
			require.Len(t, bodies, 2)
			require.Equal(t, tc.want, upstreamInput(bodies[1]))
		})
	}
}

// A self-contained turn resets the bridge history. Outputs of calls issued
// before it are real, so they are refused instead of dropped.
func TestOpenAIWSHTTPBridgeRefusesOutputWhoseCallLeftHistory(t *testing.T) {
	bodies, err := toolOutputSession{bridge: true, outputs: []string{orphanTestCall}, frames: []string{
		orphanTestFrame("w1", orphanTestUser),
		orphanTestFrame("w1", orphanTestUser),
		orphanTestFrame("w1", parallelTestOut1, orphanTestUser),
	}}.run(t)
	require.Len(t, bodies, 2)
	requireTryAgainLater(t, err)
}

func TestResolveOpenAIWSToolOutputsMatchesOrphanSanitizer(t *testing.T) {
	oauth := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	for name, items := range map[string]string{
		"orphan":            orphanTestStray + "," + orphanTestUser,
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

			got, err := (&openAIWSIssuedToolCalls{}).resolveToolOutputs(oauth, payload, nil)
			require.NoError(t, err)
			require.JSONEq(t, string(wantJSON), string(got.payload))
		})
	}

	payload := []byte(`{"input":[` + orphanTestStray + `]}`)
	_, err := (&openAIWSIssuedToolCalls{}).resolveToolOutputs(oauth, payload, nil)
	requireTryAgainLater(t, err)
	got, err := (&openAIWSIssuedToolCalls{}).resolveToolOutputs(&Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey}, payload, nil)
	require.NoError(t, err)
	require.Zero(t, got.dropped, "API-key accounts keep the existing behavior")
	require.Equal(t, payload, got.payload)
}

//go:build unit

package service

import (
	"context"
	"strings"
	"testing"
	"time"

	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// Every dial goes to the staged connection, so these sessions stay offline.
func TestOpenAIWSPassthroughOAuthToolOutputsAreAnchoredOrRefused(t *testing.T) {
	gin.SetMode(gin.TestMode)
	frame := func(items ...string) string { return orphanTestFrame("w1", items...) }
	withPrev := func(frame string) string {
		return strings.Replace(frame, `"store":false`, `"store":false,"previous_response_id":"resp_1"`, 1)
	}
	for name, tc := range map[string]struct {
		apiKey bool
		second string // upstream answer to the second turn
		frames []string
		want   []string // expected upstream input after the first turn
	}{
		"tool output only":          {frames: []string{frame(parallelTestOut1)}, want: []string{"resp_1|out:1"}},
		"client anchor is kept":     {frames: []string{withPrev(frame(parallelTestOut1, orphanTestStray))}, want: []string{"resp_1|out:1 out:unknown"}},
		"output without call_id":    {frames: []string{frame(parallelTestOut1, noCallIDOutput)}, want: []string{"resp_1|out:1"}},
		"client pair next to it":    {frames: []string{frame(parallelTestCall3, parallelTestOut3, parallelTestOut1)}, want: []string{"resp_1|call:3 out:3 out:1"}},
		"self-contained with stray": {frames: []string{frame(orphanTestUser, parallelTestCall1, parallelTestOut1, orphanTestStray)}, want: []string{"|message call:1 out:1"}},
		"nothing but a stray":       {frames: []string{frame(orphanTestStray)}, want: []string{"refused"}},
		"new window":                {frames: []string{orphanTestFrame("w2", parallelTestOut1, orphanTestUser)}, want: []string{"|message"}},
		"resend after failure": {
			second: `{"type":"response.failed","response":{"id":"resp_2","model":"gpt-5.1","error":{"code":"previous_response_not_found","message":"Previous response not found"}}}`,
			frames: []string{frame(parallelTestOut1), frame(parallelTestOut1, orphanTestUser)},
			want:   []string{"resp_1|out:1", "refused"},
		},
		"answered over two turns": {
			second: orphanTestCompleted("resp_2", "[]"),
			frames: []string{frame(parallelTestOut1), frame(parallelTestOut2)},
			want:   []string{"resp_1|out:1", "resp_2|out:2"},
		},
		"api key is untouched": {apiKey: true, frames: []string{frame(parallelTestOut1)}, want: []string{"|out:1"}},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := passthroughLifecycleConfig()
			cfg.Gateway.OpenAIWS.OAuthEnabled = true
			cfg.Gateway.OpenAIWS.IngressInterTurnIdleTimeoutSeconds = 30
			upstream := newStagedPassthroughConn()
			svc := newPassthroughLifecycleService(cfg, upstream)
			pool := newOpenAIWSConnPool(cfg)
			pool.setClientDialerForTest(&openAIWSQueueDialer{})
			svc.openaiWSPool = pool
			account := passthroughLifecycleAccount()
			if !tc.apiKey {
				account.Type = AccountTypeOAuth
				account.Credentials = map[string]any{"access_token": "test-token"}
				account.Extra = map[string]any{"openai_oauth_responses_websockets_v2_mode": OpenAIWSIngressModePassthrough}
			}
			server, serverErr := startWSIngressTestServer(t, svc, account)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			client, _, err := coderws.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), nil)
			require.NoError(t, err)
			defer func() { _ = client.CloseNow() }()

			play := func(frame, answer string) string {
				require.NoError(t, client.Write(ctx, coderws.MessageText, []byte(frame)))
				select {
				case body := <-upstream.writes:
					upstream.Send(answer)
					_, _, readErr := client.Read(ctx)
					require.NoError(t, readErr)
					return upstreamInput(string(body))
				case proxyErr := <-serverErr:
					requireTryAgainLater(t, proxyErr)
					_, _, readErr := client.Read(ctx)
					require.Equal(t, coderws.StatusTryAgainLater, coderws.CloseStatus(readErr))
					return "refused"
				case <-ctx.Done():
					t.Fatal("timed out waiting for the passthrough relay")
					return ""
				}
			}
			play(frame(orphanTestUser), orphanTestCompleted("resp_1", parallelTestCalls))
			var got []string
			for i, clientFrame := range tc.frames {
				answer := orphanTestCompleted("resp_last", "[]")
				if i == 0 && tc.second != "" {
					answer = tc.second
				}
				got = append(got, play(clientFrame, answer))
			}
			require.Equal(t, tc.want, got)
		})
	}
}

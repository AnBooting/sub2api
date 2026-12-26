//go:build unit

package handler

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// codexVideoFrameUpstream 让托管工具返回一帧画面，其余沿用 codexVideoUpstream。
type codexVideoFrameUpstream struct{ *codexVideoUpstream }

func (u codexVideoFrameUpstream) Do(req *http.Request, proxy string, id int64, n int) (*http.Response, error) {
	resp, err := u.codexVideoUpstream.Do(req, proxy, id, n)
	if err != nil || !strings.HasSuffix(req.URL.Path, "/ps/mcp") {
		return resp, err
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body = io.NopCloser(strings.NewReader(strings.Replace(string(raw), `{"type":"audio","mimeType":"audio/wav","data":"QVVE"}`, `{"type":"image","mimeType":"image/png","data":"QkFERlJBTUU="}`, 1)))
	return resp, nil
}

func newCodexVideoModeration(t *testing.T) (*service.ContentModerationService, *atomic.Int32) {
	t.Helper()
	calls := &atomic.Int32{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = io.WriteString(w, `{"results":[{"category_scores":{"sexual":1}}]}`)
	}))
	t.Cleanup(server.Close)
	raw, err := json.Marshal(map[string]any{"enabled": true, "mode": service.ContentModerationModePreBlock, "base_url": server.URL, "api_keys": []string{"sk-mod"}, "all_groups": true, "sample_rate": 100})
	require.NoError(t, err)
	moderation := service.NewContentModerationService(&contentModerationHandlerSettingRepo{values: map[string]string{
		service.SettingKeyRiskControlEnabled: "true", service.SettingKeyContentModerationConfig: string(raw),
	}}, &contentModerationHandlerTestRepo{}, nil, nil, nil, nil, nil, nil)
	t.Cleanup(moderation.Stop)
	return moderation, calls
}

func newCodexVideoPool(t *testing.T, upstream service.HTTPUpstream) *compositePoolMessagesHarness {
	t.Helper()
	account := func(id int64, platform string, kind string, credentials map[string]any) *service.Account {
		return &service.Account{ID: id, Name: platform, Platform: platform, Type: kind, Status: service.StatusActive, Schedulable: true, Concurrency: 2, Priority: int(id), GroupIDs: []int64{41011}, Credentials: credentials}
	}
	harness := newCompositePoolMessagesHarness(t, []*service.Account{
		account(1, service.PlatformOpenAI, service.AccountTypeOAuth, map[string]any{"access_token": "canary-token-7f3a", "chatgpt_account_id": "canary-account-91bc", "model_mapping": map[string]any{"gpt-6.3-astra": "gpt-6.3-astra"}}),
		account(2, service.PlatformAnthropic, service.AccountTypeAPIKey, map[string]any{"api_key": "k", "model_mapping": map[string]any{"other": "claude-sonnet-4-5"}}),
	})
	cfg := harness.handler.cfg
	cfg.Gateway.MaxBodySize = 256 << 20
	cfg.Gateway.CodexVideoViewEnabled = true
	cfg.Gateway.CodexVideoViewMaxBytes = config.CodexVideoViewDefaultMaxBytes
	harness.handler.openAIGatewayService = service.NewOpenAIGatewayService(nil, harness.usageRepo, nil, nil, nil, nil, nil, cfg, nil, nil, service.NewBillingService(cfg, nil), nil, nil,
		upstream, service.NewDeferredService(nil, nil, 0), nil, nil, nil, nil, nil, nil, nil)
	harness.handler.openAIHandler = &OpenAIGatewayHandler{gatewayService: harness.handler.openAIGatewayService}
	return harness
}

// 两个 Responses 入口都必须把审核身份交给视频步骤；去掉任一处接线，画面就会未经审核发往上游。
func TestCodexVideoFramesAreModeratedInBothHandlers(t *testing.T) {
	video := videoCanary()
	for name, serve := range map[string]func(*service.ContentModerationService, service.HTTPUpstream) *httptest.ResponseRecorder{
		"openai": func(moderation *service.ContentModerationService, upstream service.HTTPUpstream) *httptest.ResponseRecorder {
			router := newCodexVideoRouterWith(t, upstream, nil, func(h *OpenAIGatewayHandler) { h.contentModerationService = moderation })
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(codexVideoHistoryBody(video)))
			req.Header.Set("User-Agent", "codex_cli_rs/0.180.0 (Linux 6.1; x86_64)")
			router.ServeHTTP(rec, req)
			return rec
		},
		"shared": func(moderation *service.ContentModerationService, upstream service.HTTPUpstream) *httptest.ResponseRecorder {
			harness := newCodexVideoPool(t, upstream)
			harness.handler.contentModerationService = moderation
			c, rec := harness.newRequest(t, "/v1/responses", codexVideoHistoryBody(video), service.PlatformAnthropic, service.PlatformOpenAI)
			c.Request.Header.Set("User-Agent", "codex_cli_rs/0.180.0 (Linux 6.1; x86_64)")
			harness.handler.Responses(c)
			return rec
		},
	} {
		t.Run(name, func(t *testing.T) {
			moderation, calls := newCodexVideoModeration(t)
			upstream := &codexVideoUpstream{failing: map[int64]bool{}, inference: map[int64][]string{}, uploads: map[int64]int{}}
			rec := serve(moderation, codexVideoFrameUpstream{upstream})
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			require.Len(t, upstream.inference[1], 1, rec.Body.String())
			require.Contains(t, upstream.inference[1][0], "withheld by the content policy")
			require.NotContains(t, upstream.inference[1][0], "QkFERlJBTUU=")
			require.Equal(t, int32(1), calls.Load())
		})
	}
}

// 心跳已把响应提交为事件流之后，共享处理器的错误也必须是 response.failed，而不是 JSON。
func TestSharedResponsesErrorAfterKeepaliveIsTerminalEvent(t *testing.T) {
	for name, fail := range map[string]func(*GatewayHandler, *gin.Context){
		"exhausted, stream not started": func(h *GatewayHandler, c *gin.Context) {
			h.handleResponsesFailoverExhausted(c, &service.UpstreamFailoverError{StatusCode: 502}, false)
		},
		"exhausted, stream started": func(h *GatewayHandler, c *gin.Context) {
			h.handleResponsesFailoverExhausted(c, &service.UpstreamFailoverError{StatusCode: 502}, true)
		},
		"budget": func(h *GatewayHandler, c *gin.Context) {
			h.handleResponsesFailoverExhausted(c, service.NewRequestAttemptBudgetFailoverError(), false)
		},
		"other error": func(h *GatewayHandler, c *gin.Context) {
			h.responsesErrorResponse(c, http.StatusServiceUnavailable, "server_error", "no account")
		},
	} {
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			service.MarkOpenAICompactClientStream(c)
			stop := service.StartOpenAICompactSSEKeepalive(c, 5*time.Millisecond)
			time.Sleep(30 * time.Millisecond)
			require.True(t, service.StopOpenAICompactSSEKeepaliveCommitted(c))
			stop()
			fail(&GatewayHandler{}, c)
			var events []string
			for _, line := range strings.Split(rec.Body.String(), "\n") {
				if line != "" && !strings.HasPrefix(line, ":") {
					events = append(events, line)
				}
			}
			require.Len(t, events, 2, rec.Body.String())
			require.Equal(t, "event: response.failed", events[0])
			require.NotEmpty(t, gjson.Get(strings.TrimPrefix(events[1], "data: "), "response.error.message").String())
		})
	}
	// 没有心跳时仍是普通 JSON 错误。
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	(&GatewayHandler{}).handleResponsesFailoverExhausted(c, &service.UpstreamFailoverError{StatusCode: 502}, false)
	require.Equal(t, 502, rec.Code)
	require.True(t, gjson.Valid(rec.Body.String()))
}

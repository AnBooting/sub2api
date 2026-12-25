//go:build unit

package handler

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/Wei-Shaw/sub2api/internal/securityaudit"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// codexVideoUpstream 是处理器层测试用的最小 ChatGPT 后端；failing 中的账号在推理请求上返回 502。
type codexVideoUpstream struct {
	mu        sync.Mutex
	failing   map[int64]bool
	inference map[int64][]string
	uploads   map[int64]int
}

func (u *codexVideoUpstream) DoWithTLS(req *http.Request, proxy string, id int64, n int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return u.Do(req, proxy, id, n)
}

func (u *codexVideoUpstream) Do(req *http.Request, _ string, accountID int64, _ int) (*http.Response, error) {
	raw, _ := io.ReadAll(req.Body)
	body := gjson.ParseBytes(raw)
	u.mu.Lock()
	defer u.mu.Unlock()
	reply := func(status int, contentType, payload string) (*http.Response, error) {
		return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": []string{contentType}}, Body: io.NopCloser(strings.NewReader(payload))}, nil
	}
	switch path := req.URL.Path; {
	case req.Method == http.MethodPut:
		u.uploads[accountID]++
		return reply(201, "text/plain", "")
	case strings.HasSuffix(path, "/files"):
		return reply(200, "application/json", fmt.Sprintf(`{"file_id":"file_%d","upload_url":"https://a.blob.core.windows.net/x"}`, accountID))
	case strings.HasSuffix(path, "/uploaded"):
		return reply(200, "application/json", `{"status":"success"}`)
	case strings.HasSuffix(path, "/ps/mcp"):
		result := map[string]string{
			"initialize": `{"protocolVersion":"2025-06-18"}`,
			"tools/list": `{"tools":[{"name":"video_understanding.video_view"}]}`,
			"tools/call": fmt.Sprintf(`{"content":[{"type":"text","text":"seen by account %d"},{"type":"audio","mimeType":"audio/wav","data":"QVVE"}]}`, accountID),
		}[body.Get("method").String()]
		if result == "" {
			return reply(202, "application/json", "")
		}
		return reply(200, "application/json", `{"jsonrpc":"2.0","id":`+body.Get("id").Raw+`,"result":`+result+`}`)
	}
	u.inference[accountID] = append(u.inference[accountID], string(raw))
	if u.failing[accountID] {
		return reply(502, "application/json", `{"error":{"message":"temporary failure"}}`)
	}
	return reply(200, "", "data: {\"type\":\"response.output_text.delta\",\"delta\":\"hi\"}\n\n"+
		"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_1\",\"output\":[],\"usage\":{\"input_tokens\":5,\"output_tokens\":1}}}\n\n")
}

type bodyCapturingEngine struct {
	mu     sync.Mutex
	bodies []string
}

func (e *bodyCapturingEngine) EffectiveMode() securityaudit.Mode { return securityaudit.ModeAsync }
func (e *bodyCapturingEngine) Enqueue(_ context.Context, r securityaudit.Request) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.bodies = append(e.bodies, string(r.Body))
	return nil
}
func (e *bodyCapturingEngine) Evaluate(context.Context, securityaudit.Request) (*securityaudit.PromptDecision, error) {
	return nil, nil
}

func newCodexVideoRouter(t *testing.T, upstream service.HTTPUpstream, engine *bodyCapturingEngine) *gin.Engine {
	t.Helper()
	return newCodexVideoRouterWith(t, upstream, engine, func(*OpenAIGatewayHandler) {})
}

func newCodexVideoRouterWith(t *testing.T, upstream service.HTTPUpstream, engine *bodyCapturingEngine, edit func(*OpenAIGatewayHandler)) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	price, group := 1e-6, &service.Group{ID: 71, Platform: service.PlatformOpenAI, Status: service.StatusActive, RateMultiplier: 1}
	group.ModelPricing = []service.ChannelModelPricing{{Models: []string{"gpt-6.3-astra"}, InputPrice: &price, OutputPrice: &price, CacheReadPrice: &price, CacheWritePrice: &price}}
	accounts := make([]*service.Account, 0, 2)
	for id := int64(1); id <= 2; id++ {
		accounts = append(accounts, &service.Account{
			ID: id, Name: fmt.Sprint("a", id), Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Concurrency: 1, Priority: int(id),
			Status: service.StatusActive, Schedulable: true, AccountGroups: []service.AccountGroup{{AccountID: id, GroupID: group.ID}},
			Credentials: map[string]any{"access_token": "canary-token-7f3a", "chatgpt_account_id": "canary-account-91bc"},
		})
	}
	cfg := &config.Config{RunMode: config.RunModeStandard}
	cfg.Default.RateMultiplier = 1
	cfg.Gateway.MaxAccountSwitches = 3
	cfg.Gateway.MaxBodySize = 256 << 20
	cfg.Gateway.StreamKeepaliveInterval = 10
	cfg.Gateway.CodexVideoViewEnabled = true
	cfg.Gateway.CodexVideoViewMaxBytes = config.CodexVideoViewDefaultMaxBytes
	repo := &openAIWSFailoverHandlerAccountRepoStub{accounts: []service.Account{*accounts[0], *accounts[1]}}
	scheduler := service.NewSchedulerSnapshotService(&fakeSchedulerCache{accounts: accounts}, nil, nil, nil, cfg)
	billingCache := service.NewBillingCacheService(&lockedHTTPFunds{balance: 100}, nil, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(billingCache.Stop)
	logs := &lockedHTTPLogs{}
	channels := service.NewChannelService(&openAIWSUsageHandlerChannelRepoStub{groupPlatforms: map[int64]string{group.ID: service.PlatformOpenAI}}, nil, nil, nil, nil)
	billing := service.NewBillingService(cfg, nil)
	gateway := service.NewOpenAIGatewayService(repo, logs, newLockedHTTPLedger(logs), nil, nil, &lockedHTTPRate{rate: 1}, nil, cfg, scheduler,
		service.NewConcurrencyService(&fakeConcurrencyCache{}), billing, nil, billingCache, upstream, &service.DeferredService{}, nil, nil,
		service.NewModelPricingResolver(channels, billing), channels, nil, nil, nil)
	h := NewOpenAIGatewayHandler(gateway, service.NewConcurrencyService(&fakeConcurrencyCache{}), billingCache,
		service.NewAPIKeyService(nil, nil, nil, nil, nil, nil, cfg), nil, nil, nil, nil, cfg)
	if engine != nil {
		h.securityAuditCoordinator = securityaudit.NewCoordinator(nil, engine)
	}
	edit(h)
	apiKey := &service.APIKey{ID: 902, UserID: 903, GroupID: &group.ID, Group: group, User: &service.User{ID: 903, Status: service.StatusActive, Balance: 100}}
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), ctxkey.Group, group))
		c.Set(string(middleware.ContextKeyAPIKey), apiKey)
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: apiKey.UserID, Concurrency: 1})
		c.Next()
	})
	router.POST("/v1/responses", h.Responses)
	router.POST("/v1/responses/input_tokens", h.ResponsesInputTokens)
	return router
}

// videoCanary 带有 MP4 文件头，内容可在泄漏检查中辨认。
func videoCanary() string {
	return "\x00\x00\x00\x10ftypisom0000" + strings.Repeat("video-canary-", 30)
}

// codexVideoHistoryBody 是 Codex 回传的历史：exec 调用带本网关的头注释，输出带 WAV 封装的视频。
func codexVideoHistoryBody(video string) string {
	padded := video + strings.Repeat("\x00", (4-len(video)%4)%4)
	le := binary.LittleEndian
	wav := []byte("RIFF")
	wav = le.AppendUint32(wav, uint32(len(padded)+52))
	wav = append(wav, "WAVEfmt \x10\x00\x00\x00\x01\x00\x02\x00\x80\xbb\x00\x00\x00\xee\x02\x00\x04\x00\x10\x00JUNK\x08\x00\x00\x00"...)
	wav = le.AppendUint64(wav, uint64(len(video)))
	wav = append(wav, "data"...)
	wav = le.AppendUint32(wav, uint32(len(padded)))
	wav = append(wav, padded...)
	return `{"model":"gpt-6.3-astra","stream":true,"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"look"}]},` +
		`{"type":"custom_tool_call","call_id":"call_1","name":"exec","input":"// @exec: {}\n// sub2api-video-view:v1 {\"call_id\":\"call_1\",\"arguments\":\"{\\\"path\\\":\\\"a.mp4\\\"}\"}\nscript-canary"},` +
		`{"type":"custom_tool_call_output","call_id":"call_1","output":[{"type":"input_audio","audio_url":"data:audio/wav;base64,` + base64.StdEncoding.EncodeToString(wav) + `"}]}]}`
}

// 走完整处理器：审核只看到还原后的调用，换号后视频上传到新账号。
func TestCodexVideoThroughResponsesHandler(t *testing.T) {
	video := videoCanary()
	encoded := base64.StdEncoding.EncodeToString([]byte(video))[4:44]
	upstream := &codexVideoUpstream{failing: map[int64]bool{1: true}, inference: map[int64][]string{}, uploads: map[int64]int{}}
	engine := &bodyCapturingEngine{}
	router := newCodexVideoRouter(t, upstream, engine)
	server := httptest.NewServer(router)
	defer server.Close()

	post := func(path string) (int, string) {
		req, err := http.NewRequest(http.MethodPost, server.URL+path, strings.NewReader(codexVideoHistoryBody(video)))
		require.NoError(t, err)
		req.Header.Set("User-Agent", "codex_cli_rs/0.180.0 (Linux 6.1; x86_64)")
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(raw)
	}
	status, received := post("/v1/responses")
	require.Equal(t, 200, status, received)
	require.Contains(t, received, "response.completed")

	require.Equal(t, map[int64]int{1: 1, 2: 1}, upstream.uploads)
	require.Contains(t, upstream.inference[1][0], "seen by account 1")
	require.Contains(t, upstream.inference[2][0], "seen by account 2")
	require.NotContains(t, upstream.inference[2][0], "seen by account 1")

	_, _ = post("/v1/responses/input_tokens")
	require.Len(t, engine.bodies, 2)
	seen := engine.bodies
	for _, bodies := range upstream.inference {
		seen = append(seen, bodies...)
	}
	require.GreaterOrEqual(t, len(seen), 4)
	for _, body := range seen {
		require.Contains(t, body, "video_view")
		require.NotContains(t, body, "script-canary")
		require.NotContains(t, body, "sub2api-video-view")
		require.NotContains(t, body, encoded)
	}
}

// 每个接收 Responses 请求体的入口都必须先还原历史，再做其他任何处理。
func TestCodexVideoHistoryRestoredBeforeAnyUse(t *testing.T) {
	for file, function := range map[string]string{
		"openai_gateway_handler.go": "Responses", "gateway_handler_responses.go": "Responses", "openai_gateway_count_tokens.go": "ResponsesInputTokens",
	} {
		source := stripGoComments(goFunctionSource(t, file, function))
		restored := strings.Index(source, "body = service.RestoreCodexVideoHistory(c, body)")
		require.Positive(t, restored, file)
		for _, use := range []string{"checkSecurityAudit(", "gjson.ValidBytes(body)", "sessionHashBody := body", "tokenInflightEstimate(", "Forward(", "applyGatewayProbePolicy("} {
			if at := strings.Index(source, use); at >= 0 {
				require.Less(t, restored, at, "%s: %s", file, use)
			}
		}
	}
}

//go:build unit

package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type openAIFileOwnershipStub struct {
	service.OpenAIFileRepository
	files []*service.OpenAIFile
}

func (s openAIFileOwnershipStub) GetByUpstreamIDs(_ context.Context, ids []string) ([]*service.OpenAIFile, error) {
	var out []*service.OpenAIFile
	for _, file := range s.files {
		if slices.Contains(ids, file.UpstreamFileID) {
			out = append(out, file)
		}
	}
	return out, nil
}

// 标准模式、两个分组各一个账号：固定的请求既不跨组换号，也不去组外账号。
func TestOpenAIResponsesFilePinNeverLeavesGroup(t *testing.T) {
	const body = `{"model":"client-model","input":[{"type":"message","role":"user","content":[{"type":"input_file","file_id":"file-a"}]}]}`
	run := func(t *testing.T, fileAccountID int64, failFirst bool) (*lockedHTTPFixture, int, string) {
		f, _ := newOpenAIResponsesChainFixture(t, func(u *openAIChainHTTP) { u.cache = &grokMediaSlotBindings{} })
		for _, account := range f.accounts {
			// 选号后的数据库复核读取的是账号副本，但与快照共享同一个凭据 map。
			account.Credentials["base_url"] = "https://api.openai.com/v1"
		}
		f.upstream.failFirst = failFirst
		f.cfg.Gateway.OpenAIFilesEnabled = true
		f.handler.gatewayService.SetOpenAIFileRepository(openAIFileOwnershipStub{files: []*service.OpenAIFile{
			{ID: 1, UserID: f.key.UserID, AccountID: fileAccountID, UpstreamFileID: "file-a"}}})
		rec, _ := f.requestBody(t, body, nil)
		return f, rec.Code, rec.Body.String()
	}
	t.Run("served by owner", func(t *testing.T) {
		f, status, payload := run(t, 81, false)
		require.Equal(t, http.StatusOK, status, payload)
		require.Len(t, f.upstream.calls, 1)
		require.Equal(t, int64(81), f.upstream.calls[0].accountID)
	})
	t.Run("owner fails", func(t *testing.T) {
		f, status, payload := run(t, 81, true)
		require.NotEqual(t, http.StatusOK, status, payload)
		require.Len(t, f.upstream.calls, 1, "不得换到另一个分组")
	})
	t.Run("owner outside the key's group", func(t *testing.T) {
		f, status, payload := run(t, 82, false)
		require.Equal(t, http.StatusServiceUnavailable, status, payload)
		require.Equal(t, "file_account_unavailable", gjson.Get(payload, "error.code").String())
		require.Empty(t, f.upstream.calls)
	})
}

// 同时有 OpenAI 与 Anthropic 分组的 Key：引用文件的请求只能到承载账号，或明确报错。
func TestOpenAIResponsesFilePinCrossFamilyKey(t *testing.T) {
	const input = `"input":[{"type":"message","role":"user","content":[{"type":"input_file","file_id":"file-a"}]}]`
	run := func(t *testing.T, platforms [2]string, fileAccountID int64, mode, fields string) (*crossResponsesHTTP, int, string) {
		f, second, _ := newChatChainFixture(t)
		groups := []*service.Group{f.group, second}
		for i, account := range f.accounts {
			groups[i].Platform, account.Platform = platforms[i], platforms[i]
			groups[i].ModelPricing[0].Models = []string{"client-model", "gpt-5.4", "claude-sonnet-4"}
			model, baseURL := "gpt-5.4", "https://api.openai.com/v1"
			if platforms[i] == service.PlatformAnthropic {
				model, baseURL = "claude-sonnet-4", "https://fixture.invalid"
			}
			account.Credentials["model_mapping"] = map[string]any{"client-model": model}
			account.Credentials["base_url"] = baseURL
			account.Extra["openai_responses_supported"] = true
			delete(account.Extra, "upstream_api_protocol")
		}
		groupRepo := &groupMapRepo{fakeGroupRepo: &fakeGroupRepo{}, groups: map[int64]*service.Group{71: groups[0], 72: groups[1]}}
		repo := &crossResponsesAccountRepo{&openAIWSFailoverHandlerAccountRepoStub{accounts: []service.Account{*f.accounts[0], *f.accounts[1]}}}
		snapshot := service.NewSchedulerSnapshotService(&groupScopedSchedulerCache{fakeSchedulerCache: &fakeSchedulerCache{accounts: f.accounts}}, nil, nil, nil, f.cfg)
		channels := service.NewChannelService(&openAIWSUsageHandlerChannelRepoStub{groupPlatforms: map[int64]string{71: platforms[0], 72: platforms[1]}}, nil, nil, nil, nil)
		billing := service.NewBillingService(f.cfg, nil)
		slots := service.NewConcurrencyService(openAIChainSlots(t, f))
		up := &crossResponsesHTTP{mode: mode}
		f.cfg.Gateway.OpenAIFilesEnabled = true
		f.handler.gatewayService = service.NewOpenAIGatewayService(repo, f.logs, f.ledger, nil, nil, f.rates, &grokMediaSlotBindings{}, f.cfg, snapshot, slots, billing, nil, f.handler.billingCacheService, up, &service.DeferredService{}, nil, nil, service.NewModelPricingResolver(channels, billing), channels, nil, nil, nil)
		f.handler.gatewayService.SetOpenAIFileRepository(openAIFileOwnershipStub{files: []*service.OpenAIFile{
			{ID: 1, UserID: f.key.UserID, AccountID: fileAccountID, UpstreamFileID: "file-a"}}})
		f.handler.sharedGatewayService = service.NewGatewayService(repo, groupRepo, f.logs, f.ledger, nil, nil, f.rates, nil, f.cfg, snapshot, slots, billing, nil, f.handler.billingCacheService, nil, up, service.NewDeferredService(nil, nil, 0), nil, nil, nil, nil, nil, nil, channels, service.NewModelPricingResolver(channels, billing), nil, nil, nil)
		rec, _ := f.requestBody(t, `{"model":"client-model",`+fields+`}`, nil)
		return up, rec.Code, rec.Body.String()
	}
	openAIFirst := [2]string{service.PlatformOpenAI, service.PlatformAnthropic}
	anthropicFirst := [2]string{service.PlatformAnthropic, service.PlatformOpenAI}
	const healthy, failing = "compact-denied", "" // crossResponsesHTTP：前者两个账号都正常，后者 81 返回 503

	t.Run("served by owner", func(t *testing.T) {
		// tool_choice:null 是上游接受的写法，跨协议可译性评估却会拒绝；固定账号原样转发，不做该评估。
		for _, extra := range []string{"", `,"tool_choice":null`} {
			up, status, payload := run(t, openAIFirst, 81, healthy, input+extra)
			require.Equal(t, http.StatusOK, status, payload)
			require.Equal(t, []string{"81:/v1/responses:gpt-5.4"}, up.calls)
		}
	})
	t.Run("owner fails", func(t *testing.T) {
		up, status, payload := run(t, openAIFirst, 81, failing, input)
		require.NotEqual(t, http.StatusOK, status, payload)
		require.Equal(t, []string{"81:/v1/responses:gpt-5.4"}, up.calls, "不得换到 Anthropic 分组")
		require.NotEqual(t, "file_account_unavailable", gjson.Get(payload, "error.code").String(), "报告上游的失败，而不是重选后的结果")
	})
	t.Run("first group is anthropic", func(t *testing.T) {
		// 路由会把这种 Key 交给通用网关并返回 400；这里直接调用，确认本 handler 自身也不外发。
		up, status, payload := run(t, anthropicFirst, 82, healthy, input)
		require.Equal(t, http.StatusServiceUnavailable, status, payload)
		require.Equal(t, "file_account_unavailable", gjson.Get(payload, "error.code").String())
		require.Empty(t, up.calls)
	})
}

// 合成分组账号池：承载账号被平台配额拒绝时原样告知，不改选其他平台。
func TestOpenAIResponsesFilePinCompositePoolPolicyDenial(t *testing.T) {
	f, _ := newOpenAIResponsesChainFixture(t, func(u *openAIChainHTTP) { u.cache = &grokMediaSlotBindings{} })
	f.group.Platform = service.PlatformComposite
	f.key.Groups = f.key.Groups[:1]
	f.accounts[0].Credentials["base_url"] = "https://api.openai.com/v1"
	f.cfg.Gateway.OpenAIFilesEnabled = true
	f.handler.gatewayService.SetOpenAIFileRepository(openAIFileOwnershipStub{files: []*service.OpenAIFile{
		{ID: 1, UserID: f.key.UserID, AccountID: 81, UpstreamFileID: "file-a"}}})
	limit, now := 1.0, time.Now()
	billing := service.NewBillingCacheService(&r7QuotaBillingCache{poolAttemptFakeQuotaCache{entry: &service.UserPlatformQuotaCacheEntry{
		SchemaVersion: service.UserPlatformQuotaCacheSchemaV1, DailyLimitUSD: &limit, DailyUsageUSD: 2, DailyWindowStart: &now}}},
		nil, nil, nil, nil, nil, f.cfg, &poolAttemptFakeQuotaRepo{})
	t.Cleanup(billing.Stop)
	f.handler.billingCacheService = billing

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	ctx := context.WithValue(context.Background(), ctxkey.Group, f.group)
	ctx = service.WithCompositeCandidatePlatforms(ctx, []string{service.PlatformOpenAI, service.PlatformDeepseek})
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(
		`{"model":"client-model","input":[{"type":"message","role":"user","content":[{"type":"input_file","file_id":"file-a"}]}]}`)).WithContext(ctx)
	c.Set(string(middleware2.ContextKeyAPIKey), f.key)
	c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: f.key.UserID, Concurrency: 1})
	f.handler.Responses(c)
	require.Equal(t, http.StatusTooManyRequests, rec.Code, rec.Body.String())
	require.NotEmpty(t, rec.Header().Get("Retry-After"))
	require.Empty(t, f.upstream.calls)
}

// requireOpenAIFileErrorEvent 读取关闭前的 error 事件：关闭原因会被截断，事件携带完整错误。
func requireOpenAIFileErrorEvent(t *testing.T, conn *coderws.Conn, message string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, event, err := conn.Read(ctx)
	require.NoError(t, err)
	require.Equal(t, "error", gjson.GetBytes(event, "type").String())
	require.Contains(t, gjson.GetBytes(event, "error.message").String(), message)
}

func TestOpenAIResponsesWebSocketRejectsKnownFiles(t *testing.T) {
	const (
		plain = `{"type":"response.create","model":"gpt-5.4","stream":false}`
		own   = `{"type":"response.create","model":"gpt-5.4","stream":false,"input":[{"type":"message","role":"user","content":[{"type":"input_file","file_id":"file-own"}]}]}`
		other = `{"type":"response.create","model":"gpt-5.4","stream":false,"input":[{"type":"message","role":"user","content":[{"type":"input_file","file_id":"file-other"}]}]}`
	)
	// runOpenAIResponsesWebSocketUsageLogCase 以用户 1701 建连。
	files := openAIFileOwnershipStub{files: []*service.OpenAIFile{
		{ID: 1, UserID: 1701, AccountID: 1, UpstreamFileID: "file-own"},
		{ID: 2, UserID: 9, AccountID: 1, UpstreamFileID: "file-other"},
	}}
	for _, mode := range []string{service.OpenAIWSIngressModePassthrough, service.OpenAIWSIngressModeDedicated} {
		for name, tc := range map[string]struct{ payload, reason string }{
			"own":   {own, "not supported over WebSocket"},
			"other": {other, "No such File object"},
		} {
			t.Run(mode+"/first_frame/"+name, func(t *testing.T) {
				runOpenAIResponsesWebSocketUsageLogCase(t, openAIResponsesWSUsageLogCase{
					openAIFiles: files, firstPayload: tc.payload, group: wsAllowlistGroup(false), ingressMode: mode,
					firstFrameCloseExpected: true, closeReason: tc.reason,
				})
			})
			t.Run(mode+"/subsequent_turn/"+name, func(t *testing.T) {
				runOpenAIResponsesWebSocketUsageLogCase(t, openAIResponsesWSUsageLogCase{
					openAIFiles: files, firstPayload: plain, secondPayload: tc.payload, group: wsAllowlistGroup(false), ingressMode: mode,
					secondTurnCloseExpected: true, closeReason: tc.reason,
				})
			})
		}
	}

	// response.steer 与嵌套信封不经过 response.create 顶层 input，passthrough 会原样转发。
	const message = `[{"type":"message","role":"user","content":[{"type":"input_file","file_id":"file-other"}]}]`
	for name, payload := range map[string]string{
		"steer":            `{"type":"response.steer","input":` + message + `}`,
		"nested_envelope":  `{"type":"response.create","model":"gpt-5.4","response":{"input":` + message + `}}`,
		"prompt_variables": `{"type":"response.create","model":"gpt-5.4","prompt":{"id":"pmpt_1","variables":{"metadata":{"type":"input_file","file_id":"file-other"}}}}`,
	} {
		t.Run("passthrough/"+name, func(t *testing.T) {
			runOpenAIResponsesWebSocketUsageLogCase(t, openAIResponsesWSUsageLogCase{
				openAIFiles: files, firstPayload: plain, secondPayload: payload, group: wsAllowlistGroup(false),
				ingressMode:             service.OpenAIWSIngressModePassthrough,
				secondTurnCloseExpected: true, closeReason: "No such File object",
			})
		})
	}
}

func TestNormalizeInboundEndpointFiles(t *testing.T) {
	for _, path := range []string{"/v1/files", "/v1/files/file-abc", "/files/file-abc/content"} {
		require.Equal(t, EndpointFiles, NormalizeInboundEndpoint(path))
	}
	require.NotEqual(t, EndpointFiles, NormalizeInboundEndpoint("/filesystem"))
}

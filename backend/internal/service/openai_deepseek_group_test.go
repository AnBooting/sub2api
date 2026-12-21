//go:build unit

package service

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai_compat"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestRegularDeepSeekGroupRoutesOpenAIAPIKey(t *testing.T) {
	const model = "deepseek-v4-flash"
	group := &Group{ID: 41, Platform: PlatformDeepseek, Status: StatusActive, Hydrated: true}
	other := &Group{ID: 42, Platform: PlatformDeepseek, Status: StatusActive, Hydrated: true}
	makeAccount := func(id, groupID int64, typ string, outbound string) Account {
		return Account{
			ID: id, GroupIDs: []int64{groupID}, Status: StatusActive, Schedulable: true,
			Platform: PlatformOpenAI, Type: typ, Priority: int(id), Concurrency: 1,
			Credentials: map[string]any{"base_url": "https://deepseek.example/v1", "api_key": "test-key", "model_mapping": map[string]any{model: outbound}},
			Extra:       map[string]any{openai_compat.ExtraKeyResponsesMode: "force_chat_completions"},
		}
	}
	official := makeAccount(5, group.ID, AccountTypeAPIKey, "deepseek-flash")
	official.Credentials["base_url"] = "https://api.openai.com"
	selected := makeAccount(6, group.ID, AccountTypeAPIKey, "deepseek-flash")
	repo := schedulerGroupAwareOpenAIAccountRepo{schedulerTestOpenAIAccountRepo{accounts: []Account{
		makeAccount(1, other.ID, AccountTypeAPIKey, "deepseek-flash"),
		makeAccount(2, group.ID, AccountTypeOAuth, "deepseek-flash"),
		makeAccount(3, group.ID, AccountTypeAPIKey, "gpt-5.4"),
		makeAccount(4, group.ID, AccountTypeAPIKey, ""),
		official,
		selected,
	}}}
	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}},
		Body: io.NopCloser(strings.NewReader(`{"id":"chatcmpl_1","object":"chat.completion","model":"deepseek-flash","choices":[{"index":0,"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":7,"completion_tokens":2,"total_tokens":9}}`)),
	}}
	cfg := rawChatCompletionsTestConfig()
	cfg.RunMode = config.RunModeStandard
	svc := &OpenAIGatewayService{cfg: cfg, accountRepo: repo, httpUpstream: upstream}
	ctx := context.WithValue(context.Background(), ctxkey.Group, group)
	selectAccount := func(ctx context.Context, groupID *int64, model string) (*AccountSelectionResult, error) {
		selection, _, err := svc.SelectAccountWithSchedulerForCapability(ctx, groupID, "", "", model, nil,
			OpenAIUpstreamTransportHTTPSSE, OpenAIEndpointCapabilityChatCompletions, false, false, false, PlatformDeepseek)
		return selection, err
	}
	selection, err := selectAccount(ctx, &group.ID, model)
	require.NoError(t, err)
	require.Equal(t, selected.ID, selection.Account.ID)

	body := []byte(`{"model":"deepseek-v4-flash","messages":[{"role":"user","content":"hello"}]}`)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body)).WithContext(ctx)
	result, err := svc.ForwardAsChatCompletions(ctx, c, selection.Account, body, "", "")
	require.NoError(t, err)
	require.Equal(t, "/v1/chat/completions", upstream.lastReq.URL.Path)
	require.Equal(t, "deepseek.example", upstream.lastReq.URL.Host)
	require.Equal(t, "Bearer test-key", upstream.lastReq.Header.Get("Authorization"))
	require.Equal(t, "deepseek-flash", gjson.GetBytes(upstream.lastBody, "model").String())
	require.Equal(t, 7, result.Usage.InputTokens)

	for _, tc := range []struct {
		name    string
		ctx     context.Context
		groupID *int64
		model   string
	}{
		{"group mismatch", ctx, &other.ID, model},
		{"no authenticated group", context.Background(), &group.ID, model},
		{"forced route", context.WithValue(ctx, ctxkey.ForcePlatform, PlatformDeepseek), &group.ID, model},
		{"no requested model mapping", ctx, &group.ID, "deepseek-v4-pro"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := selectAccount(tc.ctx, tc.groupID, tc.model)
			require.ErrorIs(t, err, ErrNoAvailableAccounts)
		})
	}

	for _, tc := range []struct {
		name           string
		nativePriority int
		disableChat    bool
		wantID         int64
	}{
		{"native has higher priority", 5, false, 7},
		{"bound key has higher priority", 7, false, selected.ID},
		{"bound key disables chat", 7, true, 7},
	} {
		t.Run(tc.name, func(t *testing.T) {
			native := makeAccount(7, group.ID, AccountTypeAPIKey, "deepseek-flash")
			native.Platform = PlatformDeepseek
			native.Priority = tc.nativePriority
			bound := makeAccount(selected.ID, group.ID, AccountTypeAPIKey, "deepseek-flash")
			if tc.disableChat {
				bound.Credentials["openai_capabilities"] = map[string]any{"chat_completions": false}
			}
			svc.accountRepo = schedulerGroupAwareOpenAIAccountRepo{schedulerTestOpenAIAccountRepo{accounts: []Account{native, bound}}}
			t.Cleanup(func() { svc.accountRepo = repo })

			selection, err := selectAccount(ctx, &group.ID, model)
			require.NoError(t, err)
			require.Equal(t, tc.wantID, selection.Account.ID)
		})
	}

	t.Run("catalog and diagnosis include declared models", func(t *testing.T) {
		gateway := &GatewayService{cfg: cfg, accountRepo: repo}
		require.Equal(t, []string{model}, gateway.GetAvailableModels(ctx, &group.ID, PlatformDeepseek))
		diagnosis := svc.DiagnoseModelAvailabilityForPlatform(ctx, &group.ID, model, PlatformDeepseek)
		require.True(t, diagnosis.HasModelSupport)
	})

	t.Run("advanced sticky selection rechecks membership in the database", func(t *testing.T) {
		resetOpenAIAdvancedSchedulerSettingCacheForTest()
		t.Cleanup(resetOpenAIAdvancedSchedulerSettingCacheForTest)
		removed := selected
		removed.GroupIDs = []int64{other.ID}
		native := makeAccount(7, group.ID, AccountTypeAPIKey, "deepseek-flash")
		native.Platform = PlatformDeepseek
		advancedRepo := schedulerGroupAwareOpenAIAccountRepo{schedulerTestOpenAIAccountRepo{accounts: []Account{removed, native}}}
		svc.accountRepo = advancedRepo
		svc.rateLimitService = newOpenAIAdvancedSchedulerRateLimitService("true")
		svc.cache = &schedulerTestGatewayCache{}
		svc.concurrencyService = NewConcurrencyService(schedulerTestConcurrencyCache{})
		svc.schedulerSnapshot = &SchedulerSnapshotService{cache: &openAISnapshotCacheStub{
			snapshotAccounts: []*Account{&selected, &native},
			accountsByID:     map[int64]*Account{selected.ID: &selected, native.ID: &native},
		}}
		require.NoError(t, svc.setStickySessionAccountID(ctx, &group.ID, "sticky", selected.ID, time.Hour))

		selection, _, err := svc.SelectAccountWithSchedulerForCapability(ctx, &group.ID, "", "sticky", model, nil,
			OpenAIUpstreamTransportHTTPSSE, OpenAIEndpointCapabilityChatCompletions, false, false, false, PlatformDeepseek)
		require.NoError(t, err)
		require.Equal(t, native.ID, selection.Account.ID)
	})
}

func TestRegularDeepSeekChatSettlesBoundOpenAIAPIKeyAtSelectedGroupPrice(t *testing.T) {
	const model = "deepseek-flash"
	peak := time.Date(2026, 10, 12, 10, 0, 0, 0, deepSeekLocation)
	// 1,000 input and 250 output tokens cost 0.005 at the manual base rates.
	// The group's independent 0.8 multiplier makes the balance debit 0.004.
	for _, tc := range []struct {
		name       string
		at         time.Time
		groupID    int64
		channelIDs []int64
		wantDebit  float64
	}{
		{"selected at peak", peak, 17, nil, 0.008},
		{"other group at peak", peak, 42, nil, 0.004},
		{"selected at noon", peak.Add(2 * time.Hour), 17, nil, 0.004},
		{"group and channel match once", peak, 17, []int64{9}, 0.008},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := &openAIRecordUsageLogRepoStub{inserted: true}
			bills := &openAIRecordUsageBillingRepoStub{}
			svc := newOpenAIRecordUsageServiceWithBillingRepoForTest(logs, bills, nil, nil, nil)
			svc.cfg = rawChatCompletionsTestConfig()
			svc.cfg.RunMode = config.RunModeStandard
			svc.billingService = newNativeBillingTest(t)
			in, out, zero := 3e-6, 8e-6, 0.0
			resolver, key := pricingSafetyResolver(t, svc.billingService, model, "channel", ChannelModelPricing{
				Models: []string{model}, Currency: "CNY", InputPrice: &in, OutputPrice: &out, CacheReadPrice: &zero, CacheWritePrice: &zero,
			})
			svc.resolver, svc.channelService = resolver, resolver.channelService
			key.ID, key.User = 81, &User{ID: 91}
			key.Group.Status, key.Group.Hydrated, key.Group.RateMultiplier = StatusActive, true, 0.8
			account := Account{
				ID: 61, GroupIDs: []int64{key.Group.ID}, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
				Status: StatusActive, Schedulable: true, Concurrency: 1,
				Credentials: map[string]any{"base_url": "https://deepseek.example/v1", "api_key": "test-key", "model_mapping": map[string]any{model: model}},
				Extra:       map[string]any{openai_compat.ExtraKeyResponsesMode: "force_chat_completions"},
			}
			svc.accountRepo = schedulerGroupAwareOpenAIAccountRepo{schedulerTestOpenAIAccountRepo{accounts: []Account{account}}}
			upstream := &httpUpstreamRecorder{resp: &http.Response{
				StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}, "X-Request-Id": {"chat-deepseek"}},
				Body: io.NopCloser(strings.NewReader(`{"id":"chatcmpl_1","object":"chat.completion","model":"deepseek-flash","choices":[{"index":0,"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1000,"completion_tokens":250,"total_tokens":1250}}`)),
			}}
			svc.httpUpstream = upstream
			ctx := context.WithValue(context.Background(), ctxkey.Group, key.Group)
			pricing := svc.billingService.pricingService
			require.NoError(t, pricing.UpdateControls(ctx, PricingControls{NativeCNYEnabled: true, DeepSeekPeak: &DeepSeekPeakPolicy{
				Mode: "selected", GroupIDs: []int64{tc.groupID}, ChannelIDs: tc.channelIDs,
			}}))
			mapping, _ := svc.ResolveChannelMappingAndRestrict(ctx, key.GroupID, model)
			require.NoError(t, svc.ValidateNativePricingRequest(ctx, key, InflightEstimateRequest{Kind: InflightEstimateToken, Model: model, PricingAt: tc.at}))
			// Direct DeepSeek Chat captures the policy without an OpenAI locked billing bundle.
			ctx, _ = svc.WithOpenAIRequestPricingContext(ctx, key.GroupID)
			selection, _, err := svc.SelectAccountWithSchedulerForCapability(ctx, key.GroupID, "", "", mapping.MappedModel, nil,
				OpenAIUpstreamTransportAny, OpenAIEndpointCapabilityChatCompletions, false, false, true, key.Group.Platform)
			require.NoError(t, err)
			require.Equal(t, account.ID, selection.Account.ID)
			body := []byte(`{"model":"deepseek-flash","messages":[{"role":"user","content":"hello"}]}`)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body)).WithContext(ctx)
			result, err := svc.ForwardAsChatCompletions(ctx, c, selection.Account, body, "", "")
			require.NoError(t, err)
			require.Equal(t, "https://deepseek.example/v1/chat/completions", upstream.lastReq.URL.String())

			// A settings change before asynchronous settlement must not reprice this request.
			require.NoError(t, pricing.UpdateControls(ctx, PricingControls{NativeCNYEnabled: true, DeepSeekPeak: &DeepSeekPeakPolicy{Mode: "off"}}))
			usageCtx := WithRequestPricingSnapshot(context.Background(), RequestPricingSnapshotFromContext(ctx))
			require.NoError(t, svc.RecordUsage(usageCtx, &OpenAIRecordUsageInput{
				Result: result, APIKey: key, User: key.User, Account: selection.Account, PricingAt: tc.at,
				QuotaPlatform: QuotaPlatform(ctx, key), ChannelUsageFields: mapping.ToUsageFields(model, result.UpstreamModel),
			}))
			require.Equal(t, 1, bills.calls)
			require.Equal(t, account.ID, bills.lastCmd.AccountID)
			require.InDelta(t, tc.wantDebit, bills.lastCmd.BalanceCost, 1e-12)
			require.Equal(t, 1, logs.calls)
			require.Equal(t, key.GroupID, logs.lastLog.GroupID)
			require.InDelta(t, tc.wantDebit, logs.lastLog.ActualCost, 1e-12)
		})
	}
}

func TestRegularDeepSeekGroupFreezesBoundOpenAIAPIKeyForBilling(t *testing.T) {
	const requested, upstream = "deepseek-v4-flash", "deepseek-flash"
	groupID := int64(41)
	one, zero := 1e-6, 0.0
	group := &Group{
		ID: groupID, Platform: PlatformDeepseek, Status: StatusActive, Hydrated: true, RateMultiplier: 1,
		ModelPricing: []ChannelModelPricing{{
			Models: []string{upstream}, InputPrice: &one, OutputPrice: &one, CacheReadPrice: &zero, CacheWritePrice: &zero,
		}},
	}
	relay := func(groupID int64, accountID int64, typ, model string) Account {
		return Account{
			ID: accountID, GroupIDs: []int64{groupID}, Platform: PlatformOpenAI, Type: typ, Status: StatusActive, Schedulable: true,
			Credentials: map[string]any{"base_url": "https://deepseek.example/v1", "model_mapping": map[string]any{requested: model}},
		}
	}
	cfg := &config.Config{RunMode: config.RunModeStandard}
	cache := &inflightSnapshotCacheStub{byBucket: map[string][]Account{}}
	cache.set(groupID, PlatformOpenAI, []Account{
		relay(groupID, 1, AccountTypeAPIKey, upstream),
		relay(groupID, 2, AccountTypeOAuth, upstream),
		relay(99, 3, AccountTypeAPIKey, upstream),
		relay(groupID, 4, AccountTypeAPIKey, "gpt-5.4"),
	})
	svc := &OpenAIGatewayService{cfg: cfg, billingService: newNativeBillingTest(t),
		schedulerSnapshot: NewSchedulerSnapshotService(cache, nil, nil, nil, cfg),
	}
	ctx := context.WithValue(context.Background(), ctxkey.Group, group)
	key := &APIKey{GroupID: &groupID, Group: group}
	prepared, _, err := svc.PrepareRequestBilling(ctx, key, InflightEstimateRequest{Model: requested, Kind: InflightEstimateToken})
	require.NoError(t, err)
	bound, err := WithGatewayRequestBillingAccount(prepared, groupID, 1)
	require.NoError(t, err)
	model, frozen, err := frozenGatewayRequestAccountModel(bound, 1)
	require.NoError(t, err)
	require.True(t, frozen)
	require.Equal(t, upstream, model)
	for _, accountID := range []int64{2, 3, 4} {
		_, err := WithGatewayRequestBillingAccount(prepared, groupID, accountID)
		require.ErrorIs(t, err, ErrModelPricingUnavailable, "account %d is outside the DeepSeek routing policy", accountID)
	}
	for _, req := range []InflightEstimateRequest{
		{Model: requested, Kind: InflightEstimateImage},
		{Model: requested, Kind: InflightEstimateToken, RequireCompact: true},
		{Model: requested, Kind: InflightEstimateToken, RequireWSIngressModel: true},
	} {
		prepared, _, err := svc.PrepareRequestBilling(ctx, key, req)
		require.NoError(t, err)
		_, err = WithGatewayRequestBillingAccount(prepared, groupID, 1)
		require.ErrorIs(t, err, ErrModelPricingUnavailable)
	}
}

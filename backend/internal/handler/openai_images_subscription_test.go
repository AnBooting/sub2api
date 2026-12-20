//go:build unit

package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type imageSubscriptionKeyRepo struct{ *wsGroupPricingAPIKeyRepoStub }

func (imageSubscriptionKeyRepo) UpdateLastUsed(context.Context, int64, time.Time) error { return nil }

func TestOpenAIImagesSubscriptionWithZeroBalance(t *testing.T) {
	const model = "gpt-image-pricing-fixture"
	limit := 10.0
	for _, tc := range []struct {
		name   string
		used   float64
		status int
	}{
		{"available", 0, http.StatusOK},
		{"exhausted", limit, http.StatusTooManyRequests},
		{"over limit", limit + 1, http.StatusTooManyRequests},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newLockedHTTPFixture(t, false)
			f.key.Key, f.key.Status = "sk-image-subscription", service.StatusActive
			f.key.User.Balance, f.ledger.balance = 0, 0
			f.key.User.Concurrency = 1
			f.group.Hydrated = true
			f.group.SubscriptionType = service.SubscriptionTypeSubscription
			f.group.DailyLimitUSD = &limit
			f.group.AllowImageGeneration = true
			f.group.ImageCountBilling = true
			price := 0.5
			f.group.ImagePrice1K, f.group.ImagePrice2K = &price, &price
			f.group.ModelPricing[0].Models = []string{model}
			f.group.ModelAllowlist = service.GroupModelAllowlist{Enabled: true, Models: []string{model}}
			for _, account := range f.accounts {
				account.Credentials["model_mapping"] = map[string]any{model: "gpt-image-1"}
			}

			now := time.Now()
			sub := &service.UserSubscription{
				ID: 101, UserID: f.key.UserID, GroupID: f.group.ID, Status: service.SubscriptionStatusActive,
				StartsAt: now.Add(-time.Hour), ExpiresAt: now.Add(time.Hour),
				DailyWindowStart: &now, WeeklyWindowStart: &now, MonthlyWindowStart: &now, DailyUsageUSD: tc.used,
			}
			subs := &responsesChainSubRepo{subs: map[int64]*service.UserSubscription{f.group.ID: sub}}
			users := &responsesChainUserRepo{user: f.key.User}
			keys := imageSubscriptionKeyRepo{&wsGroupPricingAPIKeyRepoStub{apiKey: *f.key, group: *f.group}}
			f.handler.apiKeyService = service.NewAPIKeyService(keys, users, nil, subs, nil, nil, f.cfg)
			f.handler.subscriptionService = service.NewSubscriptionService(nil, subs, nil, nil, nil)
			t.Cleanup(f.handler.subscriptionService.Stop)
			cache := service.NewBillingCacheService(nil, users, subs, nil, nil, nil, f.cfg, nil)
			t.Cleanup(cache.Stop)
			f.handler.billingCacheService = cache
			up := &imagePricingUpstream{group: f.group}
			repo := openAIImagesFailoverAccountRepo{accounts: []service.Account{*f.accounts[0], *f.accounts[1]}}
			billing := service.NewBillingService(f.cfg, nil)
			scheduler := service.NewSchedulerSnapshotService(&fakeSchedulerCache{accounts: f.accounts}, nil, nil, nil, f.cfg)
			f.handler.gatewayService = service.NewOpenAIGatewayService(repo, f.logs, f.ledger, nil, nil, f.rates, nil, f.cfg,
				scheduler, service.NewConcurrencyService(&fakeConcurrencyCache{}), billing, nil, cache, up,
				&service.DeferredService{}, nil, nil, service.NewModelPricingResolver(f.channels, billing), f.channels, nil, nil, nil)

			router := gin.New()
			auth := middleware.NewAPIKeyAuthMiddleware(f.handler.apiKeyService, f.handler.subscriptionService, f.cfg)
			router.POST("/v1/images/generations", gin.HandlerFunc(auth), middleware.GroupModelAllowlist(), f.handler.Images)
			body := `{"model":"` + model + `","prompt":"cat","n":2,"size":"1024x1024"}`
			req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(body))
			req.Header.Set("Authorization", "Bearer "+f.key.Key)
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)

			require.Equal(t, tc.status, rec.Code, rec.Body.String())
			if tc.status == http.StatusTooManyRequests {
				if tc.used == limit {
					require.Equal(t, "rate_limit_exceeded", gjson.GetBytes(rec.Body.Bytes(), "error.type").String())
				} else {
					require.Equal(t, "USAGE_LIMIT_EXCEEDED", gjson.GetBytes(rec.Body.Bytes(), "code").String())
				}
				require.Empty(t, up.models)
				require.Empty(t, f.ledger.commands)
				return
			}
			require.Equal(t, []string{"gpt-image-1"}, up.models)
			require.Len(t, f.ledger.commands, 1)
			require.Zero(t, f.ledger.commands[0].BalanceCost)
			require.Positive(t, f.ledger.commands[0].SubscriptionCost)
			require.Equal(t, &sub.ID, f.ledger.commands[0].SubscriptionID)
		})
	}
}

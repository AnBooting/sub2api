//go:build unit

package handler

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	middleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type imagePricingUpstream struct {
	service.HTTPUpstream
	models []string
	group  *service.Group
}

func (u *imagePricingUpstream) Do(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	body, err := io.ReadAll(req.Body)
	if err != nil {
		return nil, err
	}
	u.models = append(u.models, gjson.GetBytes(body, "model").String())
	// 请求在途时改价，实收仍须使用冻结值。
	u.group.ImageRateMultiplier = 99
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}, "X-Request-Id": {"image-test"}},
		Body: io.NopCloser(strings.NewReader(`{"created":1710000000,"data":[{"b64_json":"YQ=="},{"b64_json":"Yg=="}]}`))}, nil
}

func TestOpenAIImagesCountPricingPreflight(t *testing.T) {
	for _, tc := range []struct {
		name, size string
		manual     bool
		missing    bool
		allow      bool
	}{
		{name: "missing tier", size: "3840x2160"},
		{name: "auto needs every tier", size: "auto"},
		{name: "empty size needs every tier"},
		{name: "missing model card", size: "1024x1024", missing: true},
		{name: "explicit tier", size: "1024x1024", allow: true},
		{name: "manual image price precedes group tier", size: "3840x2160", manual: true, allow: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newLockedHTTPFixture(t, false)
			const model = "gpt-image-pricing-fixture"
			f.group.AllowImageGeneration = true
			f.group.ImageCountBilling = true
			f.group.ImageRateIndependent = true
			f.group.ImageRateMultiplier = 2
			price := 0.5
			f.group.ImagePrice1K, f.group.ImagePrice2K = &price, &price
			f.group.ModelPricing[0].Models = []string{model}
			if tc.manual {
				f.group.ModelPricing = []service.ChannelModelPricing{{Models: []string{model}, Platform: service.PlatformOpenAI, BillingMode: service.BillingModeImage, PerRequestPrice: &price}}
			}
			if tc.missing {
				f.group.ModelPricing = nil
			}
			for _, account := range f.accounts {
				account.Credentials["model_mapping"] = map[string]any{model: "gpt-image-1"}
			}
			up := &imagePricingUpstream{group: f.group}
			repo := openAIImagesFailoverAccountRepo{accounts: []service.Account{*f.accounts[0], *f.accounts[1]}}
			billing := service.NewBillingService(f.cfg, nil)
			scheduler := service.NewSchedulerSnapshotService(&fakeSchedulerCache{accounts: f.accounts}, nil, nil, nil, f.cfg)
			f.handler.gatewayService = service.NewOpenAIGatewayService(repo, f.logs, f.ledger, nil, nil, f.rates, nil, f.cfg,
				scheduler, service.NewConcurrencyService(&fakeConcurrencyCache{}), billing, nil, f.handler.billingCacheService, up,
				&service.DeferredService{}, nil, nil, service.NewModelPricingResolver(f.channels, billing), f.channels, nil, nil, nil)
			body := `{"model":"` + model + `","prompt":"cat","n":2,"size":"` + tc.size + `"}`
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(body)).WithContext(context.WithValue(context.Background(), ctxkey.Group, f.group))
			c.Request.Header.Set("Content-Type", "application/json")
			c.Set(string(middleware.ContextKeyAPIKey), f.key)
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: f.key.UserID, Concurrency: 10})
			f.handler.Images(c)
			if tc.allow {
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
				require.Equal(t, []string{"gpt-image-1"}, up.models)
				require.Len(t, f.ledger.commands, 1)
				require.InDelta(t, 2.0, f.ledger.commands[0].BalanceCost, 1e-12)
				require.Len(t, f.logs.rows, 1)
				require.Equal(t, 2, f.logs.rows[0].ImageCount)
				return
			}
			require.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
			require.Equal(t, "pricing_unavailable", gjson.GetBytes(rec.Body.Bytes(), "error.type").String())
			require.Empty(t, up.models)
			require.Empty(t, f.ledger.commands)
		})
	}
}

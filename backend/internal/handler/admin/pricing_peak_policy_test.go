//go:build unit

package admin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestDeepSeekPeakControlsHTTPValidationAndPersistence(t *testing.T) {
	net := &noPricingNetwork{}
	pricing := service.NewPricingService(&config.Config{}, net)
	t.Cleanup(pricing.Stop)
	h := NewChannelHandler(nil, nil, pricing, nil)
	router := gin.New()
	router.GET("/pricing/settings", h.GetPricingControls)
	router.PUT("/pricing/settings", h.UpdatePricingControls)
	put := func(policy string) *httptest.ResponseRecorder {
		if policy != "" {
			policy = `,"deepseek_peak":` + policy
		}
		body := `{"remote_enabled":false,"native_cny_enabled":false` + policy + `}`
		req := httptest.NewRequest(http.MethodPut, "/pricing/settings", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	check := func(rec *httptest.ResponseRecorder, want string) {
		t.Helper()
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var payload struct {
			Data map[string]json.RawMessage `json:"data"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &payload))
		require.JSONEq(t, want, string(payload.Data["deepseek_peak"]))
		require.Contains(t, payload.Data, "deepseek_current_period")
		require.Equal(t, want == `{"mode":"off"}`, string(payload.Data["deepseek_current_period"]) == "null")
	}

	get := httptest.NewRecorder()
	router.ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/pricing/settings", nil))
	check(get, `{"mode":"official"}`)
	for _, policy := range []string{`{"mode":"all"}`, `{"mode":"official"}`, `{"mode":"off"}`, `{"mode":"selected","channel_ids":[9]}`} {
		check(put(policy), policy)
		check(put(""), policy)
	}
	for _, policy := range []string{
		`null`, `{}`, `{"mode":"unknown"}`, `{"mode":"off","channel_ids":[9]}`,
		`{"mode":"selected"}`, `{"mode":"selected","channel_ids":[]}`,
		`{"mode":"selected","channel_ids":[0]}`, `{"mode":"selected","channel_ids":[-1]}`,
		`{"mode":"selected","channel_ids":[9,9]}`, `{"mode":"selected","channel_ids":[1.5]}`,
	} {
		require.Equal(t, http.StatusBadRequest, put(policy).Code, policy)
	}
	check(put(""), `{"mode":"selected","channel_ids":[9]}`)
	for _, policy := range []string{
		`{"mode":"selected","group_ids":[17]}`, `{"mode":"selected","channel_ids":[17],"group_ids":[17]}`,
	} {
		check(put(policy), policy)
		check(put(""), policy)
	}
	for _, policy := range []string{
		`{"mode":"all","group_ids":[17]}`, `{"mode":"selected","group_ids":[]}`,
		`{"mode":"selected","channel_ids":[9],"group_ids":[0]}`, `{"mode":"selected","group_ids":[17,17]}`,
	} {
		require.Equal(t, http.StatusBadRequest, put(policy).Code, policy)
	}
	require.Zero(t, net.attemptCount())
}

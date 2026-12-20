package admin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestDashboardExactRangeValidation(t *testing.T) {
	resetDashboardReadCachesForTest()
	t.Cleanup(resetDashboardReadCachesForTest)
	h := NewDashboardHandler(service.NewDashboardService(&partialDashboardRepo{}, nil, nil, nil), nil)
	router := gin.New()
	router.GET("/snapshot", h.GetSnapshotV2)
	router.GET("/trend", h.GetUsageTrend)
	for _, query := range []string{
		"start_time=2026-12-13T12:56:54Z&end_time=2026-12-20T12:56:54.001Z",
		"start_time=2026-12-19T12:56:54Z",
		"end_time=2026-12-20T12:56:54Z",
		"start_time=&end_time=",
		"start_time=2026-12-19&end_time=2026-12-20T12:56:54Z",
		"start_time=2026-12-19T12:56:54Z&end_time=garbage",
		"start_time=2026-12-19T12:56:54Z&end_time=2026-12-19T12:56:54Z",
		"start_time=2026-12-20T12:56:54Z&end_time=2026-12-19T12:56:54Z",
		"start_time=2026-12-19T12:56:54Z&end_time=2026-12-20T12:56:54Z&start_date=2026-12-19",
		"start_time=2026-12-19T12:56:54Z&end_time=2026-12-20T12:56:54Z&end_date=2026-12-20",
		"start_time=2026-12-19T12:56:54Z&end_time=2026-12-20T12:56:54Z&timezone=bad/zone",
	} {
		for _, path := range []string{"/snapshot", "/trend"} {
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path+"?"+query, nil))
			require.Equal(t, http.StatusBadRequest, rec.Code, "%s?%s", path, query)
		}
	}
}

func TestDashboardExactRangeAndCalendarDayAcrossDST(t *testing.T) {
	resetDashboardReadCachesForTest()
	t.Cleanup(resetDashboardReadCachesForTest)
	repo := &partialDashboardRepo{availabilityErr: service.ErrUsageStatsIncomplete}
	h := NewDashboardHandler(service.NewDashboardService(repo, nil, nil, nil), nil)
	router := gin.New()
	router.GET("/snapshot", h.GetSnapshotV2)
	for _, tc := range []struct {
		query, start, end, startDate, endDate string
	}{
		{"start_time=2026-03-07T12:00:00.334-05:00&end_time=2026-03-08T13:00:00.334-04:00", "2026-03-07T17:00:00.334Z", "2026-03-08T17:00:00.334Z", "2026-03-07", "2026-03-08"},
		{"start_time=2026-03-01T17:00:00.335Z&end_time=2026-03-08T17:00:00.335Z", "2026-03-01T17:00:00.335Z", "2026-03-08T17:00:00.335Z", "2026-03-01", "2026-03-08"},
		{"start_date=2026-03-08&end_date=2026-03-08", "2026-03-08T05:00:00Z", "2026-03-09T04:00:00Z", "2026-03-08", "2026-03-08"},
		{"start_date=2026-11-01&end_date=2026-11-01", "2026-11-01T04:00:00Z", "2026-11-02T05:00:00Z", "2026-11-01", "2026-11-01"},
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/snapshot?timezone=America/New_York&"+tc.query, nil))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var body struct {
			Data map[string]any `json:"data"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		require.Equal(t, tc.start, body.Data["start_time"])
		require.Equal(t, tc.end, body.Data["end_time"])
		require.Equal(t, tc.startDate, body.Data["start_date"])
		require.Equal(t, tc.endDate, body.Data["end_date"])
		require.ElementsMatch(t, []string{"trend", "models"}, body.Data["unavailable_sections"])
		stats, ok := body.Data["stats"].(map[string]any)
		require.True(t, ok, "stats must be a JSON object")
		require.Equal(t, 5.0, stats["today_actual_cost"])
	}
}

func TestDashboardExactRangeChecksIndependentCharts(t *testing.T) {
	resetDashboardReadCachesForTest()
	t.Cleanup(resetDashboardReadCachesForTest)

	repo := &partialDashboardRepo{availabilityErr: service.ErrUsageStatsIncomplete}
	h := NewDashboardHandler(service.NewDashboardService(repo, nil, nil, nil), nil)
	for path, handler := range map[string]gin.HandlerFunc{
		"/trend": h.GetUsageTrend, "/models": h.GetModelStats, "/groups": h.GetGroupStats,
		"/users-ranking": h.GetUserSpendingRanking, "/user-breakdown": h.GetUserBreakdown,
		"/users-trend": h.GetUserUsageTrend, "/api-keys-trend": h.GetAPIKeyUsageTrend,
	} {
		t.Run(path, func(t *testing.T) {
			router := gin.New()
			router.GET(path, handler)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path+"?start_time=2026-12-19T12:56:54.334Z&end_time=2026-12-20T12:56:54.334Z", nil))
			require.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
			require.Contains(t, rec.Body.String(), service.UsageStatsIncompleteReason)
		})
	}
}

func TestDashboardExactRangeBypassesCalendarCaches(t *testing.T) {
	resetDashboardReadCachesForTest()
	t.Cleanup(resetDashboardReadCachesForTest)
	repo := &partialDashboardRepo{}
	h := NewDashboardHandler(service.NewDashboardService(repo, nil, nil, nil), nil)
	router := gin.New()
	router.GET("/snapshot", h.GetSnapshotV2)
	router.GET("/trend", h.GetUsageTrend)
	for _, path := range []string{"/snapshot", "/trend"} {
		for _, ms := range []string{"334", "335"} {
			rec := httptest.NewRecorder()
			start, end := "2026-12-13T00:00:00."+ms+"Z", "2026-12-20T00:00:00."+ms+"Z"
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path+"?timezone=UTC&start_time="+start+"&end_time="+end, nil))
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			require.Contains(t, rec.Body.String(), start)
			require.Contains(t, rec.Body.String(), end)
		}
	}
	require.Empty(t, dashboardSnapshotV2Cache.items)
	require.Empty(t, dashboardTrendCache.items)
}

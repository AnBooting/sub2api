package admin

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

var (
	dashboardTrendCache        = newSnapshotCache(30 * time.Second)
	dashboardModelStatsCache   = newSnapshotCache(30 * time.Second)
	dashboardGroupStatsCache   = newSnapshotCache(30 * time.Second)
	dashboardUsersTrendCache   = newSnapshotCache(30 * time.Second)
	dashboardAPIKeysTrendCache = newSnapshotCache(30 * time.Second)
)

type dashboardTrendCacheKey struct {
	Timezone              string `json:"timezone"`
	StartTime             string `json:"start_time"`
	EndTime               string `json:"end_time"`
	Granularity           string `json:"granularity"`
	UserID                int64  `json:"user_id"`
	APIKeyID              int64  `json:"api_key_id"`
	AccountID             int64  `json:"account_id"`
	GroupID               int64  `json:"group_id"`
	Model                 string `json:"model"`
	RequestType           *int16 `json:"request_type"`
	Stream                *bool  `json:"stream"`
	NativeCompactionV2    *bool  `json:"native_compaction_v2"`
	BillingType           *int8  `json:"billing_type"`
	UpstreamModelMismatch *bool  `json:"upstream_model_mismatch"`
}

type dashboardModelGroupCacheKey struct {
	StartTime             string `json:"start_time"`
	EndTime               string `json:"end_time"`
	UserID                int64  `json:"user_id"`
	APIKeyID              int64  `json:"api_key_id"`
	AccountID             int64  `json:"account_id"`
	GroupID               int64  `json:"group_id"`
	ModelSource           string `json:"model_source,omitempty"`
	RequestType           *int16 `json:"request_type"`
	Stream                *bool  `json:"stream"`
	NativeCompactionV2    *bool  `json:"native_compaction_v2"`
	BillingType           *int8  `json:"billing_type"`
	UpstreamModelMismatch *bool  `json:"upstream_model_mismatch"`
}

type dashboardEntityTrendCacheKey struct {
	Timezone    string `json:"timezone"`
	StartTime   string `json:"start_time"`
	EndTime     string `json:"end_time"`
	Granularity string `json:"granularity"`
	Limit       int    `json:"limit"`
	Metric      string `json:"metric,omitempty"`
}

func cacheStatusValue(hit bool) string {
	if hit {
		return "hit"
	}
	return "miss"
}

func mustMarshalDashboardCacheKey(value any) string {
	raw, err := json.Marshal(value)
	if err != nil {
		return ""
	}
	return string(raw)
}

func snapshotPayloadAs[T any](payload any) (T, error) {
	typed, ok := payload.(T)
	if !ok {
		var zero T
		return zero, fmt.Errorf("unexpected cache payload type %T", payload)
	}
	return typed, nil
}

// Check the requested interval and read the chart in the same snapshot.
func readDashboardChart[T any](ctx context.Context, svc *service.DashboardService, start, end time.Time, read func(*service.DashboardService) (T, error)) (result T, err error) {
	err = svc.WithUsageStatsSnapshot(ctx, func(snapshot *service.DashboardService) error {
		if err := snapshot.CheckUsageStatsAvailable(ctx, start, end); err != nil {
			return err
		}
		var readErr error
		result, readErr = read(snapshot)
		return readErr
	})
	return result, err
}

func getDashboardChartCached[T any](ctx context.Context, svc *service.DashboardService, cache *snapshotCache, key any, start, end time.Time, read func(*service.DashboardService) (T, error)) (T, bool, error) {
	if _, exact := usagestats.ExactDashboardZone(ctx); exact {
		result, err := readDashboardChart(ctx, svc, start, end, read)
		return result, false, err
	}
	entry, hit, err := cache.GetOrLoad(mustMarshalDashboardCacheKey(key), func() (any, error) {
		return readDashboardChart(ctx, svc, start, end, read)
	})
	if err != nil {
		var zero T
		return zero, hit, err
	}
	result, err := snapshotPayloadAs[T](entry.Payload)
	return result, hit, err
}

func (h *DashboardHandler) getUsageTrendCached(
	ctx context.Context,
	startTime, endTime time.Time,
	granularity string,
	userID, apiKeyID, accountID, groupID int64,
	model string,
	requestType *int16,
	stream *bool,
	nativeCompactionV2 *bool,
	billingType *int8,
	upstreamModelMismatch *bool,
) ([]usagestats.TrendDataPoint, bool, error) {
	key := dashboardTrendCacheKey{
		Timezone:              startTime.Location().String(),
		StartTime:             startTime.UTC().Format(time.RFC3339Nano),
		EndTime:               endTime.UTC().Format(time.RFC3339Nano),
		Granularity:           granularity,
		UserID:                userID,
		APIKeyID:              apiKeyID,
		AccountID:             accountID,
		GroupID:               groupID,
		Model:                 model,
		RequestType:           requestType,
		Stream:                stream,
		NativeCompactionV2:    nativeCompactionV2,
		BillingType:           billingType,
		UpstreamModelMismatch: upstreamModelMismatch,
	}
	return getDashboardChartCached(ctx, h.dashboardService, dashboardTrendCache, key, startTime, endTime, func(s *service.DashboardService) ([]usagestats.TrendDataPoint, error) {
		return s.GetUsageTrendWithUsageFilters(ctx, startTime, endTime, granularity, usagestats.UsageLogFilters{
			UserID: userID, APIKeyID: apiKeyID, AccountID: accountID, GroupID: groupID,
			Model: model, RequestType: requestType, Stream: stream, NativeCompactionV2: nativeCompactionV2, BillingType: billingType,
			UpstreamModelMismatch: upstreamModelMismatch,
		})
	})
}

func (h *DashboardHandler) getModelStatsCached(
	ctx context.Context,
	startTime, endTime time.Time,
	userID, apiKeyID, accountID, groupID int64,
	modelSource string,
	requestType *int16,
	stream *bool,
	nativeCompactionV2 *bool,
	billingType *int8,
	upstreamModelMismatch *bool,
) ([]usagestats.ModelStat, bool, error) {
	key := dashboardModelGroupCacheKey{
		StartTime:             startTime.UTC().Format(time.RFC3339Nano),
		EndTime:               endTime.UTC().Format(time.RFC3339Nano),
		UserID:                userID,
		APIKeyID:              apiKeyID,
		AccountID:             accountID,
		GroupID:               groupID,
		ModelSource:           usagestats.NormalizeModelSource(modelSource),
		RequestType:           requestType,
		Stream:                stream,
		NativeCompactionV2:    nativeCompactionV2,
		BillingType:           billingType,
		UpstreamModelMismatch: upstreamModelMismatch,
	}
	return getDashboardChartCached(ctx, h.dashboardService, dashboardModelStatsCache, key, startTime, endTime, func(s *service.DashboardService) ([]usagestats.ModelStat, error) {
		return s.GetModelStatsWithUsageFiltersBySource(ctx, startTime, endTime, usagestats.UsageLogFilters{
			UserID: userID, APIKeyID: apiKeyID, AccountID: accountID, GroupID: groupID,
			RequestType: requestType, Stream: stream, NativeCompactionV2: nativeCompactionV2, BillingType: billingType,
			UpstreamModelMismatch: upstreamModelMismatch,
		}, modelSource)
	})
}

func (h *DashboardHandler) getGroupStatsCached(
	ctx context.Context,
	startTime, endTime time.Time,
	userID, apiKeyID, accountID, groupID int64,
	requestType *int16,
	stream *bool,
	nativeCompactionV2 *bool,
	billingType *int8,
	upstreamModelMismatch *bool,
) ([]usagestats.GroupStat, bool, error) {
	key := dashboardModelGroupCacheKey{
		StartTime:             startTime.UTC().Format(time.RFC3339Nano),
		EndTime:               endTime.UTC().Format(time.RFC3339Nano),
		UserID:                userID,
		APIKeyID:              apiKeyID,
		AccountID:             accountID,
		GroupID:               groupID,
		RequestType:           requestType,
		Stream:                stream,
		NativeCompactionV2:    nativeCompactionV2,
		BillingType:           billingType,
		UpstreamModelMismatch: upstreamModelMismatch,
	}
	return getDashboardChartCached(ctx, h.dashboardService, dashboardGroupStatsCache, key, startTime, endTime, func(s *service.DashboardService) ([]usagestats.GroupStat, error) {
		return s.GetGroupStatsWithUsageFilters(ctx, startTime, endTime, usagestats.UsageLogFilters{
			UserID: userID, APIKeyID: apiKeyID, AccountID: accountID, GroupID: groupID,
			RequestType: requestType, Stream: stream, NativeCompactionV2: nativeCompactionV2, BillingType: billingType,
			UpstreamModelMismatch: upstreamModelMismatch,
		})
	})
}

func (h *DashboardHandler) getAPIKeyUsageTrendCached(ctx context.Context, startTime, endTime time.Time, granularity string, limit int) ([]usagestats.APIKeyUsageTrendPoint, bool, error) {
	key := dashboardEntityTrendCacheKey{
		Timezone:    startTime.Location().String(),
		StartTime:   startTime.UTC().Format(time.RFC3339Nano),
		EndTime:     endTime.UTC().Format(time.RFC3339Nano),
		Granularity: granularity,
		Limit:       limit,
	}
	return getDashboardChartCached(ctx, h.dashboardService, dashboardAPIKeysTrendCache, key, startTime, endTime, func(s *service.DashboardService) ([]usagestats.APIKeyUsageTrendPoint, error) {
		return s.GetAPIKeyUsageTrend(ctx, startTime, endTime, granularity, limit)
	})
}

func (h *DashboardHandler) getUserUsageTrendCached(ctx context.Context, startTime, endTime time.Time, granularity string, limit int, metric string) ([]usagestats.UserUsageTrendPoint, bool, error) {
	key := dashboardEntityTrendCacheKey{
		Timezone:    startTime.Location().String(),
		StartTime:   startTime.UTC().Format(time.RFC3339Nano),
		EndTime:     endTime.UTC().Format(time.RFC3339Nano),
		Granularity: granularity,
		Limit:       limit,
		Metric:      metric,
	}
	return getDashboardChartCached(ctx, h.dashboardService, dashboardUsersTrendCache, key, startTime, endTime, func(s *service.DashboardService) ([]usagestats.UserUsageTrendPoint, error) {
		return s.GetUserUsageTrend(ctx, startTime, endTime, granularity, limit, metric)
	})
}

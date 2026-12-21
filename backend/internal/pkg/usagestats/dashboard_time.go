package usagestats

import "context"

type exactDashboardZoneKey struct{}

// WithExactDashboardZone scopes raw, wall-clock bucketed reads to an explicit
// dashboard time window. Calendar queries retain their normal rollup policy.
func WithExactDashboardZone(ctx context.Context, zone string) context.Context {
	return context.WithValue(ctx, exactDashboardZoneKey{}, zone)
}

func ExactDashboardZone(ctx context.Context) (string, bool) {
	zone, ok := ctx.Value(exactDashboardZoneKey{}).(string)
	return zone, ok
}

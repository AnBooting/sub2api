package service

import (
	"context"
	"fmt"
	"strings"
)

type requestAccountMapping struct {
	Model                     string
	LongContextBillingEnabled bool
}

// Only the snapshot builder needs the public model and immutable channel catalog.
// Do not attach either to the forwarding context or look up live channel rules.
type requestSnapshotInput struct {
	model    string
	channels *ChannelService
}

type requestSnapshotKey struct{}

func requestSnapshotSource(ctx context.Context, fallback string) (string, *ChannelService) {
	if source, ok := ctx.Value(requestSnapshotKey{}).(requestSnapshotInput); ok {
		return source.model, source.channels
	}
	return fallback, nil
}

// Only account ids and resolved model strings cross this boundary. Account
// credentials remain in the existing scheduler snapshot, never in billing.
func requestAccountMappingsFromSnapshot(list inflightSnapshotLister, platformFor func(context.Context, *APIKey, string) (context.Context, string, bool, bool), actualModelResolver ...func(context.Context, *Account, string) string) func(context.Context, *APIKey, string) (map[int64]requestAccountMapping, error) {
	return func(ctx context.Context, key *APIKey, model string) (map[int64]requestAccountMapping, error) {
		ctx, platform, forced, ok := platformFor(ctx, key, model)
		if !ok || platform == "" {
			return nil, fmt.Errorf("%w: account mapping platform unavailable", ErrModelPricingUnavailable)
		}
		accounts, err := list(ctx, key.GroupID, platform, forced)
		if err != nil {
			return nil, fmt.Errorf("freeze account model mappings: %w", err)
		}
		results := make(map[int64]requestAccountMapping, len(accounts))
		// In a composite pool the channel row is scoped to the selected platform.
		// Resolve from the public model, not a row picked before platform selection.
		var poolModels map[string]string
		if key.GroupID != nil && key.Group != nil && key.Group.Platform == PlatformComposite && openAICompositePoolActive(ctx) {
			original, channels := requestSnapshotSource(ctx, model)
			poolModels = make(map[string]string)
			for _, target := range CompositeCandidatePlatformsFromContext(ctx) {
				poolModels[target] = original
				if channels != nil {
					platformCtx := WithResolvedTargetPlatform(ctx, target)
					poolModels[target] = channels.ResolveChannelMapping(platformCtx, *key.GroupID, original).MappedModel
				}
			}
		}
		for i := range accounts {
			mapped := model
			if poolModels != nil {
				var allowed bool
				mapped, allowed = poolModels[accounts[i].Platform]
				if !allowed {
					continue
				}
			}
			if len(actualModelResolver) > 0 {
				// ctx 携带请求级偏好（如 Antigravity thinking 档位），解析器必须能看到它，
				// 否则冻结模型会与真实出站模型不一致。
				mapped = actualModelResolver[0](ctx, &accounts[i], mapped)
			} else if resolved, matched := accounts[i].ResolveMappedModel(mapped); matched {
				mapped = resolved
			}
			mapped = strings.TrimSpace(mapped)
			if mapped == "" {
				return nil, fmt.Errorf("%w: empty account mapping", ErrModelPricingUnavailable)
			}
			results[accounts[i].ID] = requestAccountMapping{Model: mapped, LongContextBillingEnabled: accounts[i].IsOpenAILongContextBillingEnabled()}
		}
		return results, nil
	}
}

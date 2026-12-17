package service

import (
	"context"
	"fmt"
)

type pricingAccountSnapshot func(context.Context, *APIKey, string) (map[int64]requestAccountMapping, error)

// ClaudeCodeOnly 降级只改变调度组。冻结表仍挂在主组，价格和渠道归属由主组决定。
func (s *GatewayService) withClaudeFallbackSnapshot(snapshot pricingAccountSnapshot) pricingAccountSnapshot {
	return func(ctx context.Context, key *APIKey, model string) (map[int64]requestAccountMapping, error) {
		if key.Group == nil || !key.Group.ClaudeCodeOnly || key.Group.FallbackGroupID == nil || IsClaudeCodeClient(ctx) {
			return snapshot(ctx, key, model)
		}
		group, id, err := s.checkClaudeCodeRestriction(s.withGroupContext(ctx, key.Group), key.GroupID)
		if err != nil {
			return nil, fmt.Errorf("%w: resolve Claude Code fallback: %w", ErrModelPricingUnavailable, err)
		}
		if group == nil || id == nil || *id == key.Group.ID { // 强制平台沿用原组。
			return snapshot(ctx, key, model)
		}
		original, channels := requestSnapshotSource(ctx, model)
		ctx = s.withGroupContext(WithoutCompositeRouteContext(ctx), group)
		ctx, _, _, err = s.resolvePlatform(ctx, id, group, original)
		if err != nil {
			return nil, fmt.Errorf("%w: resolve fallback platform: %w", ErrModelPricingUnavailable, err)
		}
		// 池内各平台独立解析渠道。单目标按显式路由、降级组渠道、账号映射的顺序处理。
		target := original
		if !GenericCompositePoolActive(ctx) {
			if upstream, ok := ResolvedUpstreamModelFromContext(ctx); ok && upstream != "" {
				target = upstream
			}
			if channels != nil {
				if mapping := channels.ResolveChannelMapping(ctx, *id, target); mapping.Mapped {
					target = mapping.MappedModel
				}
			}
		}
		return snapshot(ctx, &APIKey{GroupID: id, Group: group, User: key.User}, target)
	}
}

package service

import (
	"fmt"
	"math"
)

// calculateLockedSharedQuoteCost is shared by actual usage, response-model
// baseline comparison and image preflight. It never consults live group prices.
func calculateLockedSharedQuoteCost(quote *LockedRequestPricing, result *ForwardResult, input CostInput) (*CostBreakdown, error) {
	if quote == nil || result == nil {
		return nil, fmt.Errorf("%w: missing locked image input", ErrModelPricingUnavailable)
	}
	if err := lockedSharedGatewayUsageMediaError(result); err != nil {
		return nil, err
	}
	if err := quote.Availability(); err != nil {
		return nil, err
	}
	switch quote.Mode() {
	case BillingModeToken:
		if result.ImageEndpoint && result.ImageCount > 0 && quote.candidate != nil && imageCountBillingEnabled(&APIKey{Group: quote.candidate.group}) {
			return calculateLockedGroupImageCost(quote, result.ImageCount, result.ImageSize)
		}
		return quote.Calculate(input)
	case BillingModeImage, BillingModePerRequest:
	default:
		return nil, fmt.Errorf("%w: unsupported shared billing mode %q", ErrModelPricingUnavailable, quote.Mode())
	}
	// A zero-image result retains the existing per-request card semantics (one
	// request), not an inferred missing image count or a free image response.
	if result.ImageCount == 0 {
		return quote.Calculate(input)
	}
	rate, err := lockedImageRate(quote)
	if err != nil {
		return nil, err
	}
	input.RequestCount = result.ImageCount
	input.SizeTier = NormalizeImageBillingTierOrDefault(result.ImageSize)
	return quote.CalculateWithRate(input, rate)
}

func lockedImageRate(quote *LockedRequestPricing) (float64, error) {
	rate := quote.BaseMultiplier()
	if group := quote.candidate.group; group != nil && group.ImageRateIndependent {
		rate = group.ImageRateMultiplier
	}
	if math.IsNaN(rate) || math.IsInf(rate, 0) || rate < 0 {
		return 0, fmt.Errorf("%w: invalid frozen image multiplier", ErrModelPricingUnavailable)
	}
	return rate, nil
}

// Forced per-image billing must have an explicit frozen group price for this size.
func calculateLockedGroupImageCost(quote *LockedRequestPricing, count int, size string) (*CostBreakdown, error) {
	if err := quote.Availability(); err != nil {
		return nil, err
	}
	if quote.candidate == nil || quote.candidate.group == nil || count <= 0 {
		return nil, fmt.Errorf("%w: missing frozen image billing facts", ErrModelPricingUnavailable)
	}
	group := quote.candidate.group
	tier := NormalizeImageBillingTierOrDefault(size)
	price := group.GetImagePrice(tier)
	if price == nil || validRequestPrice(*price) != nil {
		return nil, fmt.Errorf("%w: missing or invalid frozen image price for %s", ErrModelPricingUnavailable, tier)
	}
	rate, err := lockedImageRate(quote)
	if err != nil {
		return nil, err
	}
	return imageCostFromUnitPrice(*price, count, rate), nil
}

// ValidateSharedImagePricing validates one concrete target size against an
// existing frozen scope. Callers choose the scope from the same bundle/account
// binding used for forwarding; this method neither freezes again nor predicts
// which sizes an endpoint may produce. The group switch applies to dedicated image calls.
func (r *RequestBillingContext) ValidateSharedImagePricing(scope PriceScope, size string) error {
	quote, err := r.PricingFor(scope)
	if err != nil {
		return err
	}
	_, err = calculateLockedSharedQuoteCost(quote, &ForwardResult{ImageEndpoint: true, ImageCount: 1, ImageSize: size}, CostInput{})
	return err
}

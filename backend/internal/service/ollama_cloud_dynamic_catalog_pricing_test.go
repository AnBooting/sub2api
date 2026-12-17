//go:build unit

package service

// 生产形态复现/回归：动态定价目录已加载（目录含 gpt-5.4）时，8 个 ollama 独占模型
// 经 BillingService 两级查价的实际解析结果，逐名钉死。
//
// 动态目录即使包含默认测试模型，也不能将其价卡用于未定价型号。
// 有专属价卡的 Ollama 模型仍按自身价格结算。
//
// 期望值与 TestGetModelPricing_OllamaCloudRealModelList 一致（来源 fallbackPrices
// 的 ollama 条目）；差异仅在目录状态：这里模拟「动态目录已加载且含 gpt-5.4」的
// 生产常态（openAILadderCatalogJSON 即真实目录同步形态）。

import (
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestGetModelPricing_OllamaCloudModelsWithDynamicCatalogLoaded(t *testing.T) {
	// 生产形态：动态目录已加载且含 gpt-5.4（$2.5/$15 per MTok）。
	bs := newTestBillingServiceWithOpenAILadderCatalog(t)

	tests := []struct {
		model     string
		wantInput float64 // USD per token，等于 fallbackPrices 里的 ollama 价卡
		wantOut   float64
	}{
		{"gpt-oss:120b", 0.15e-6, 0.60e-6},
		{"gpt-oss:20b", 0.07e-6, 0.30e-6},
		{"gemma4:31b", 0.14e-6, 0.40e-6},
		{"mistral-large-3:675b", 0.50e-6, 1.50e-6},
		{"qwen3.5:397b", 0.60e-6, 3.60e-6},
		{"nemotron-3-super", 0.015e-6, 0.60e-6},
		{"nemotron-3-nano:30b", 0.06e-6, 0.24e-6},
		{"nemotron-3-ultra", 0.10e-6, 3.00e-6},
	}

	for _, tt := range tests {
		t.Run(tt.model, func(t *testing.T) {
			pricing, err := bs.getModelPricingAt(tt.model, ollamaPricingAt)
			require.NoError(t, err, "model %s must be priceable with the dynamic catalog loaded", tt.model)
			require.NotNil(t, pricing)
			require.InDelta(t, tt.wantInput, pricing.InputPricePerToken, 1e-12,
				"model %s must bill at its ollama card, not an OpenAI family catch-all", tt.model)
			require.InDelta(t, tt.wantOut, pricing.OutputPricePerToken, 1e-12,
				"model %s must bill at its ollama card, not an OpenAI family catch-all", tt.model)
		})
	}
}

// 目录精确匹配和已知型号的静态价格仍生效，缺价型号必须拒绝。
func TestGetModelPricing_OpenAIChainUnaffectedByOllamaExclusion(t *testing.T) {
	bs := newTestBillingServiceWithOpenAILadderCatalog(t)

	tests := []struct {
		model     string
		hit       string
		wantInput float64
		wantOut   float64
	}{
		// 目录精确命中：gpt-5.4 本尊走目录价卡。
		{"gpt-5.4", "catalog-exact", 2.5e-6, 1.5e-5},
		// gpt-5.5 → 业务静态 GPT-5.4 兜底价（openAIGPT54FallbackPricing，$2.5/$15）。
		{"gpt-5.5", "static-gpt54-fallback", 2.5e-6, 1.5e-5},
	}

	for _, tt := range tests {
		t.Run(tt.model, func(t *testing.T) {
			pricing, err := bs.getModelPricingAt(tt.model, ollamaPricingAt)
			require.NoError(t, err, "model %s (hit %s)", tt.model, tt.hit)
			require.NotNil(t, pricing)
			require.InDelta(t, tt.wantInput, pricing.InputPricePerToken, 1e-12,
				"model %s (hit %s) input price must stay on the OpenAI chain", tt.model, tt.hit)
			require.InDelta(t, tt.wantOut, pricing.OutputPricePerToken, 1e-12,
				"model %s (hit %s) output price must stay on the OpenAI chain", tt.model, tt.hit)
		})
	}

	t.Run("gpt-4o", func(t *testing.T) {
		require.Nil(t, bs.pricingService.GetModelPricing("gpt-4o"))
		pricing, err := bs.getModelPricingAt("gpt-4o", ollamaPricingAt)
		require.ErrorIs(t, err, ErrModelPricingUnavailable)
		require.Nil(t, pricing)

		priced := NewBillingService(&config.Config{}, newStubPricingServiceFromJSON(t, `{
			"gpt-5.4": {"input_cost_per_token": 2.5e-6, "output_cost_per_token": 15e-6},
			"gpt-4o": {"input_cost_per_token": 1e-6, "output_cost_per_token": 4e-6}
		}`))
		pricing, err = priced.getModelPricingAt("gpt-4o", ollamaPricingAt)
		require.NoError(t, err)
		require.NotNil(t, pricing)
		require.InDelta(t, 1e-6, pricing.InputPricePerToken, 1e-12)
		require.InDelta(t, 4e-6, pricing.OutputPricePerToken, 1e-12)
	})
}

// TestGetModelPricing_GptOssExclusionNarrowedToColonNamespace 回归护栏：gpt-oss 的
// OpenAI 链排除只覆盖冒号命名空间（ollama 命名形态），不得误伤连字符形态。
//
//   - ollama 侧（"gpt-oss:120b" / "gpt-oss:20b" / "gpt-oss:120b-cloud"）：仍被排除出
//     OpenAI 回退链（PricingService 返回 nil），经 BillingService fallbackPrices 命中
//     ollama 专属价卡（$0.15/$0.60 与 $0.07/$0.30 per MTok）。
//   - Antigravity 连字符型号与冒号型号独立定价，缺价时不借用 GPT 默认价。
func TestGetModelPricing_GptOssExclusionNarrowedToColonNamespace(t *testing.T) {
	bs := newTestBillingServiceWithOpenAILadderCatalog(t)

	t.Run("ollama colon names still on ollama cards", func(t *testing.T) {
		tests := []struct {
			model     string
			wantInput float64
			wantOut   float64
		}{
			{"gpt-oss:120b", 0.15e-6, 0.60e-6},
			{"gpt-oss:20b", 0.07e-6, 0.30e-6},
			{"gpt-oss:120b-cloud", 0.15e-6, 0.60e-6},
		}
		for _, tt := range tests {
			t.Run(tt.model, func(t *testing.T) {
				// 排除生效：PricingService 层对冒号形态仍返回 nil。
				require.Nil(t, bs.pricingService.GetModelPricing(tt.model),
					"colon-form gpt-oss name must stay excluded from the OpenAI fallback chain")
				pricing, err := bs.getModelPricingAt(tt.model, ollamaPricingAt)
				require.NoError(t, err)
				require.NotNil(t, pricing)
				require.InDelta(t, tt.wantInput, pricing.InputPricePerToken, 1e-12,
					"model %s must bill at its ollama card", tt.model)
				require.InDelta(t, tt.wantOut, pricing.OutputPricePerToken, 1e-12,
					"model %s must bill at its ollama card", tt.model)
			})
		}
	})

	t.Run("hyphen form requires its own price", func(t *testing.T) {
		const antigravityModel = "gpt-oss-120b-medium"
		require.Nil(t, bs.pricingService.GetModelPricing(antigravityModel))
		pricing, err := bs.getModelPricingAt(antigravityModel, ollamaPricingAt)
		require.ErrorIs(t, err, ErrModelPricingUnavailable)
		require.Nil(t, pricing)

		priced := NewBillingService(&config.Config{}, newStubPricingServiceFromJSON(t, `{
			"gpt-5.4": {"input_cost_per_token": 2.5e-6, "output_cost_per_token": 15e-6},
			"gpt-oss-120b-medium": {"input_cost_per_token": 0.23e-6, "output_cost_per_token": 0.91e-6}
		}`))
		pricing, err = priced.getModelPricingAt(antigravityModel, ollamaPricingAt)
		require.NoError(t, err)
		require.NotNil(t, pricing)
		require.InDelta(t, 0.23e-6, pricing.InputPricePerToken, 1e-12)
		require.InDelta(t, 0.91e-6, pricing.OutputPricePerToken, 1e-12)

		colon, err := priced.getModelPricingAt("gpt-oss:120b", ollamaPricingAt)
		require.NoError(t, err)
		require.NotNil(t, colon)
		require.InDelta(t, 0.15e-6, colon.InputPricePerToken, 1e-12)
		require.InDelta(t, 0.60e-6, colon.OutputPricePerToken, 1e-12)
	})
}

// 剥 tag 二级查价只接受确定性命中：gpt-oss:latest 剥成 gpt-oss 后不得被 OpenAI 末端
// catch-all 猜成 gpt-5.4 价；gpt-oss-safeguard:20b 等带 tag 变体同样不进 OpenAI 链。
// 无确定价时 fail-closed，计费门禁据此拒绝保存与转发，而不是按无关模型价静默计费。
func TestGetModelPricing_TaggedNamesNeverGuessedFromStrippedName(t *testing.T) {
	bs := newTestBillingServiceWithOpenAILadderCatalog(t)

	for _, model := range []string{"gpt-oss:latest", "gpt-oss:999b", "gpt-oss-safeguard:20b"} {
		t.Run(model, func(t *testing.T) {
			_, err := bs.getModelPricingAt(model, ollamaPricingAt)
			require.ErrorIs(t, err, ErrModelPricingUnavailable)
		})
	}

	// 剥 tag 后精确命中目录的名字仍按基础模型定价。
	pricing, err := bs.getModelPricingAt("gpt-5.4:latest", ollamaPricingAt)
	require.NoError(t, err)
	require.InDelta(t, 2.5e-6, pricing.InputPricePerToken, 1e-12)

	// 价卡精确键只覆盖对应的冒号型号，不能给连字符型号定价。
	pricing, err = bs.getModelPricingAt("gpt-oss:20b", ollamaPricingAt)
	require.NoError(t, err)
	require.InDelta(t, 0.07e-6, pricing.InputPricePerToken, 1e-12)
	pricing, err = bs.getModelPricingAt("gpt-oss-120b-medium", ollamaPricingAt)
	require.ErrorIs(t, err, ErrModelPricingUnavailable)
	require.Nil(t, pricing)
}

// TestGetModelPricing_OllamaCloudTaggedModelsIgnoreEmptyBaseNameCatalogEntries 回归：
// "qwen3.5:397b" / "gemma4:31b" 整段带 ":"，extractBaseName 剥光后基名为空串；真实
// LiteLLM 目录里 "ollama/llama2:13b"（$0）、"openrouter/openai/o3:batch" 等条目的基名
// 同样为空。模糊匹配不得让空基名互相命中，否则这两个模型按 map 遍历顺序随机落到
// $0 等错误价卡，fallbackPrices 的 ollama 价卡成为死代码。
func TestGetModelPricing_OllamaCloudTaggedModelsIgnoreEmptyBaseNameCatalogEntries(t *testing.T) {
	catalog := `{
		"ollama/llama2:13b": {"input_cost_per_token": 0.0, "output_cost_per_token": 0.0, "litellm_provider": "ollama", "mode": "chat"},
		"ollama/llama3:8b": {"input_cost_per_token": 0.0, "output_cost_per_token": 0.0, "litellm_provider": "ollama", "mode": "chat"},
		"openrouter/thinkingmachines/inkling:free": {"input_cost_per_token": 0.0, "output_cost_per_token": 0.0, "litellm_provider": "openrouter", "mode": "chat"},
		"openrouter/openai/o3:batch": {"input_cost_per_token": 1e-06, "output_cost_per_token": 4e-06, "litellm_provider": "openrouter", "mode": "chat"}
	}`
	bs := NewBillingService(&config.Config{}, newStubPricingServiceFromJSON(t, catalog))

	tests := []struct {
		model     string
		wantInput float64
		wantOut   float64
	}{
		{"qwen3.5:397b", 0.60e-6, 3.60e-6},
		{"gemma4:31b", 0.14e-6, 0.40e-6},
	}
	for _, tt := range tests {
		t.Run(tt.model, func(t *testing.T) {
			require.Nil(t, bs.pricingService.GetModelPricing(tt.model),
				"model %s must not fuzzy-match catalog entries whose base name is also empty", tt.model)
			pricing, err := bs.getModelPricingAt(tt.model, ollamaPricingAt)
			require.NoError(t, err)
			require.NotNil(t, pricing)
			require.InDelta(t, tt.wantInput, pricing.InputPricePerToken, 1e-12)
			require.InDelta(t, tt.wantOut, pricing.OutputPricePerToken, 1e-12)
		})
	}
}

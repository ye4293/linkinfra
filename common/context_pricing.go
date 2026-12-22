package common

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
)

const ContextPricingOption = "ModelContextPricing"

// 超过 After 才切档。倍率相对于基础单价，作用于整次请求。
type ContextTier struct {
	After  int     `json:"after"`
	Input  float64 `json:"input"`
	Output float64 `json:"output"`
}

type ContextPricing struct {
	Tiers    []ContextTier `json:"tiers"`
	Write12h *float64      `json:"write_12h_ratio,omitempty"`
}

var contextPrices atomic.Pointer[map[string]ContextPricing]

func ParseContextPricing(raw string) (map[string]ContextPricing, error) {
	var prices map[string]ContextPricing
	if !json.Valid([]byte(raw)) {
		return nil, fmt.Errorf("invalid pricing JSON")
	}
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&prices); err != nil {
		return nil, err
	}
	if prices == nil {
		return nil, fmt.Errorf("expected a pricing object")
	}
	for name, p := range prices {
		if name == "" || name != strings.TrimSpace(name) || (len(p.Tiers) == 0 && p.Write12h == nil) || (p.Write12h != nil && (*p.Write12h < 0 || *p.Write12h > 1000)) {
			return nil, fmt.Errorf("invalid context pricing for %q", name)
		}
		last := 0
		for _, t := range p.Tiers {
			if t.After <= last || t.After > 2147483647 || t.Input <= 0 || t.Input > 1000 || t.Output <= 0 || t.Output > 1000 {
				return nil, fmt.Errorf("%s: thresholds must increase and multipliers must be in (0,1000]", name)
			}
			last = t.After
		}
	}
	return prices, nil
}

func LoadContextPricing(raw string) error {
	prices, err := ParseContextPricing(raw)
	if err != nil {
		return err
	}
	contextPrices.Store(&prices)
	return nil
}

func GetContextPricing(name string) ContextPricing {
	if prices := contextPrices.Load(); prices != nil {
		return (*prices)[name]
	}
	return ContextPricing{}
}

func (p ContextPricing) Tier(tokens int) ContextTier {
	selected := ContextTier{Input: 1, Output: 1}
	for _, t := range p.Tiers {
		if tokens <= t.After {
			break
		}
		selected = t
	}
	return selected
}

// 标准在线推理价格，单位为美元/百万 token。管理员配置优先。
// https://developers.openai.com/api/docs/pricing
// https://ai.google.dev/gemini-api/docs/pricing
type standardRate struct {
	names               string
	input, output, read float64
	after               int
	longOutput          float64
}

const KimiK32Flash = "kimi-k3.2-flash"

var standardRates = []standardRate{
	// https://platform.kimi.ai/docs/pricing/chat
	{KimiK32Flash, .30, 1.20, .006, 0, 0},
	// https://claude.com/pricing 和阿里云 Model Studio 国际站标准价
	{"claude-haiku-5-5", .1, .5, .01, 0, 0},
	{"qwen3.7-flash", .03, .13, .006, 0, 0},
	{"qwen3.7-plus qwen3.7-plus-2026-05-26", .4, 1.6, .08, 0, 0},
	{"gpt-5 gpt-5-2025-08-07 gpt-5-chat-2025-08-07 gpt-5-chat-2025-10-03 gpt-5-low gpt-5-medium gpt-5-minimal gpt-5-thinking-all gpt-5.1-chat gpt-5.1-chat-2025-11-13 gpt-5.1-codex-2025-11-13 gpt-5.1-codex-max-2025-12-04", 1.25, 10, .125, 0, 0},
	{"gpt-5.1-codex-mini-2025-11-13", .25, 2, .025, 0, 0},
	{"gpt-5.2-chat gpt-5.2-chat-2025-12-11 gpt-5.2-chat-2026-02-10 gpt-5.3-chat gpt-5.3-chat-2026-03-03 gpt-5.3-chat-latest", 1.75, 14, .175, 0, 0},
	{"gpt-5-pro gpt-5-pro-2025-10-06", 15, 120, 15, 0, 0},
	{"gpt-5.2-pro gpt-5.2-pro-2025-12-11", 21, 168, 21, 0, 0},
	{"gpt-realtime gpt-realtime-2025-08-28", 4, 16, .4, 0, 0},
	{"gpt-realtime-mini gpt-realtime-mini-2025-10-06", .6, 2.4, .06, 0, 0},
	{"gpt-5.4 gpt-5.4-2026-03-05", 2.5, 15, .25, 272000, 22.5},
	{"gpt-5.4-pro gpt-5.4-pro-2026-03-05", 30, 180, 30, 272000, 270},
	{"gpt-5.5 gpt-5.5-2026-04-23 gpt-5.5-2026-04-24 gpt-5.5-high gpt-5.5-low gpt-5.5-medium gpt-5.5-xhigh gpt-5.6-sol", 5, 30, .5, 272000, 45},
	{"gpt-5.6-terra", 2, 12, .2, 272000, 18},
	{"gpt-5.6-luna", .2, 1.2, .02, 272000, 1.8},
	{"gpt-6-luna", .1, .5, .01, 272000, .75},
	{"gpt-6-sol", 2, 10, .2, 272000, 15},
	{"gpt-6-astra", 10, 50, 1, 272000, 75},
	{"gpt-6.1-terra", 1, 5, .05, 272000, 7.5},
	{"gpt-6.1-sol gpt-6.2-sol", 2, 10, .1, 272000, 15},
	{"gpt-6.2-astra gpt-6.3-astra", 8, 40, .4, 272000, 60},
	{"o1-mini o1-mini-2024-09-12 o1-mini-all o3-mini-2025-01-31-high o3-mini-2025-01-31-low o3-mini-2025-01-31-medium o3-mini-all o3-mini-high o3-mini-high-all o3-mini-low o3-mini-medium", 1.1, 4.4, .55, 0, 0},
	{"o1-preview o1-preview-2024-09-12 o1-preview-all", 15, 60, 7.5, 0, 0},
	{"o1-pro-all", 150, 600, 150, 0, 0},
	{"o3-all o4-mini-deep-research o4-mini-deep-research-2025-06-26", 2, 8, .5, 0, 0},
	{"o3-deep-research", 10, 40, 2.5, 0, 0},
	{"gemini-3.1-pro-preview gemini-3.1-pro-preview-customtools gemini-3.1-pro-preview-customtools-thinking gemini-3.1-pro-preview-thinking gemini-3.1-pro-preview-nothinking gemini-3-pro-preview gemini-3-pro-preview-thinking", 2, 12, .2, 200000, 18},
	{"gemini-2.5-pro gemini-2.5-pro-thinking gemini-2.5-pro-nothinking", 1.25, 10, .125, 200000, 15},
	{"gemini-4-carbon gemini-4-argon", 4, 20, .2, 0, 0},
	{"gemini-4-neon", 3, 15, .15, 0, 0},
	{"gemini-4-hydrogen", 1.5, 7.5, .075, 0, 0},
	{"gemini-3.5-flash-lite gemini-2.5-flash", .3, 2.5, .03, 0, 0},
	{"gemini-2.5-flash-image gemini-2.5-flash-image-preview", .3, 2.5, .3, 0, 0},
	{"gemini-3.1-flash-lite", .25, 1.5, .025, 0, 0},
	{"gemini-3-flash-preview", .5, 3, .05, 0, 0},
	{"gemini-2.5-flash-lite", .1, .4, .01, 0, 0},
	// Google 公布的优惠截至 2026-12-31。
	{"gemini-3.6-flash gemini-3.8-flash", .75, 3.75, .075, 0, 0},
}

func DefaultContextPricing() string {
	// 阿里云国际站计费区间采用十进制 K，倍率相对首档，非逐档累乘。
	// https://www.alibabacloud.com/help/en/model-studio/model-pricing
	plus := ContextPricing{Tiers: []ContextTier{{After: 256000, Input: 3, Output: 3}}}
	defaults := map[string]ContextPricing{
		"claude-haiku-5-5": {Tiers: []ContextTier{{After: 100000, Input: 5, Output: 5}}},
		"qwen3.7-flash": {Tiers: []ContextTier{
			{After: 32000, Input: .10 / .03, Output: .40 / .13},
			{After: 256000, Input: .20 / .03, Output: .80 / .13},
		}},
		"qwen3.7-plus": plus, "qwen3.7-plus-2026-05-26": plus,
	}
	for _, rate := range standardRates {
		if rate.after == 0 {
			continue
		}
		for _, name := range strings.Fields(rate.names) {
			defaults[name] = ContextPricing{Tiers: []ContextTier{{After: rate.after, Input: 2, Output: rate.longOutput / rate.output}}}
		}
	}
	raw, _ := json.Marshal(defaults)
	return string(raw)
}

func initStandardRates() {
	for _, rate := range standardRates {
		for _, name := range strings.Fields(rate.names) {
			ModelRatio[name] = rate.input / 2
			CompletionRatio[name] = rate.output / rate.input
			CacheRatio[name] = rate.read / rate.input
			if name == KimiK32Flash {
				CreateCacheRatio[name] = 1
			} else if name == "claude-haiku-5-5" || strings.HasPrefix(name, "qwen3.7-") || strings.HasPrefix(name, "gpt-5.6-") || strings.HasPrefix(name, "gpt-6") {
				CreateCacheRatio[name] = 1.25
			}
		}
	}
	for name, ratio := range map[string]float64{"gemini-3.1-flash-lite": 2, "gemini-3-flash-preview": 2, "gemini-2.5-flash": 1 / .3, "gemini-2.5-flash-lite": 3} {
		AudioInputRatio[name] = ratio
	}
	ImageOutputRatio["gemini-2.5-flash-image"] = 100
	ImageOutputRatio["gemini-2.5-flash-image-preview"] = 100
	ImageInputRatio["gpt-image-1"] = 2
	ImageOutputRatio["gpt-image-1"] = 8
	CacheRatio["gpt-image-1"] = .25
}

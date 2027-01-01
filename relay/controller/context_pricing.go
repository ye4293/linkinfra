package controller

import (
	"math"
	"strings"

	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/config"
	"github.com/songquanpeng/one-api/relay/model"
)

type textCharge struct {
	tier                                  common.ContextTier
	kimi                                  bool
	input, output, read, write, longWrite float64
	cached, written, long                 int
	rates                                 []logTokenRate
}

// 同一请求的不同模态可能采用不同单价。仅记录实际使用项，单价单位为美元/百万 token。
type logTokenRate struct {
	Item          string  `json:"item"`
	Tokens        int     `json:"tokens"`
	USDPerMillion float64 `json:"usd_per_million"`
}

func (p textCharge) priceLog() string {
	if len(p.rates) == 0 {
		return common.TokenPriceLog(p.input, p.output)
	}
	parts := make([]string, 0, len(p.rates))
	for _, r := range p.rates {
		parts = append(parts, r.Item+" "+common.LogUSD(r.USDPerMillion)+" / 1M tokens")
	}
	return strings.Join(parts, ", ")
}

func priceText(name string, base float64, tokens, read, write int, split *model.CacheWriteDetails) textCharge {
	pricing := common.GetContextPricing(name)
	tier := pricing.Tier(tokens)
	p := textCharge{
		tier:    tier,
		kimi:    name == common.KimiK32Flash,
		input:   base * tier.Input,
		output:  common.GetCompletionRatio(name) * tier.Output / tier.Input,
		read:    common.GetCacheRatio(name),
		write:   common.GetCreateCacheRatio(name),
		cached:  max(0, read),
		written: max(0, write),
	}
	p.longWrite = p.write * 2
	if !p.kimi && pricing.Write12h != nil {
		p.longWrite = *pricing.Write12h
	}
	if split != nil && !p.kimi {
		short, long := max(0, split.TTL30m), max(0, split.TTL12h)
		if p.written == 0 {
			p.written = short + min(math.MaxInt-short, long)
		}
		p.long = min(p.written, long)
	}
	return p
}

// Kimi Chat 和 Responses 只返回写入总数，按请求的 TTL 判定，默认 5 分钟。
// Messages 由上游直接提供 5 分钟和 1 小时的明细。
func (p *textCharge) applyKimiTTL(options map[string]any) {
	if p.kimi && options["ttl"] == "1h" {
		p.long = p.written
	}
}

func boundedQuota(value float64) int64 {
	if value <= 0 || math.IsNaN(value) {
		return 0
	}
	if value >= math.MaxInt32 {
		return math.MaxInt32
	}
	return int64(value)
}

func (p textCharge) quota(input, output int, discount float64, roundUp bool) int64 {
	// 缓存读写均包含在总输入中。分别截断，避免异常上游用量造成整数下溢。
	ordinary := max(0, max(0, max(input, 0)-p.cached)-p.written)
	units := float64(ordinary) + float64(p.cached)*p.read + float64(p.written-p.long)*p.write + float64(p.long)*p.longWrite + float64(max(0, output))*p.output
	amount := units * p.input * discount * (config.QuotaPerUnit / 500000)
	if roundUp {
		amount = math.Ceil(amount)
	}
	return boundedQuota(amount)
}

func (p textCharge) logFields(fields map[string]any) {
	if len(p.rates) > 0 {
		fields["token_rates"] = p.rates
	}
	fields["model_ratio"] = p.input
	fields["completion_ratio"] = p.output
	if p.tier.After > 0 {
		fields["context_tier"] = p.tier
	}
	if p.cached > 0 {
		fields["cached_tokens"] = p.cached
		fields["cache_ratio"] = p.read
	}
	if p.written > 0 {
		fields["cache_write_tokens"] = p.written
		fields["create_cache_ratio"] = p.write
		if p.kimi {
			fields["cache_write_tokens_1h"] = p.long
			fields["create_cache_ratio_1h"] = p.longWrite
			return
		}
		fields["cache_write_tokens_12h"] = p.long
		fields["create_cache_ratio_12h"] = p.longWrite
	}
}

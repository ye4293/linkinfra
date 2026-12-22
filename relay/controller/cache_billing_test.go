package controller

import (
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/config"
	"github.com/songquanpeng/one-api/relay/channel/anthropic"
	"github.com/songquanpeng/one-api/relay/channel/gemini"
	"github.com/songquanpeng/one-api/relay/channel/openai"
	relaymodel "github.com/songquanpeng/one-api/relay/model"
	"github.com/songquanpeng/one-api/relay/util"
)

func TestOpenAIResponseCacheReadAndWriteBilling(t *testing.T) {
	const modelName = "cache-billing-test-model"
	oldModelRatio, hadModelRatio := common.ModelRatio[modelName]
	oldCompletionRatio, hadCompletionRatio := common.CompletionRatio[modelName]
	oldCacheRatio, hadCacheRatio := common.CacheRatio[modelName]
	oldCreateRatio, hadCreateRatio := common.CreateCacheRatio[modelName]
	oldQuotaPerUnit := config.QuotaPerUnit
	t.Cleanup(func() {
		restoreRatio(common.ModelRatio, modelName, oldModelRatio, hadModelRatio)
		restoreRatio(common.CompletionRatio, modelName, oldCompletionRatio, hadCompletionRatio)
		restoreRatio(common.CacheRatio, modelName, oldCacheRatio, hadCacheRatio)
		restoreRatio(common.CreateCacheRatio, modelName, oldCreateRatio, hadCreateRatio)
		config.QuotaPerUnit = oldQuotaPerUnit
	})

	common.ModelRatio[modelName] = 1
	common.CompletionRatio[modelName] = 1
	common.CacheRatio[modelName] = 0.1
	common.CreateCacheRatio[modelName] = 1.25
	config.QuotaPerUnit = 500000

	usage := &openai.ResponseUsage{
		InputTokens:  1000,
		OutputTokens: 100,
		InputTokensDetails: &openai.InputTokensDetails{
			CachedTokens:     400,
			CacheWriteTokens: 300,
		},
	}

	quota, cost := CalculateOpenaiResponseQuotaByRatio(usage, modelName, 1)
	// 300 ordinary + 400*0.1 read + 300*1.25 write + 100 output = 815.
	if quota != 815 {
		t.Fatalf("quota = %d, want 815", quota)
	}
	if cost.CacheTokens != 400 || cost.CacheWriteTokens != 300 {
		t.Fatalf("unexpected cache token split: %+v", cost)
	}
}

func TestClaudeCacheReadFiveMinuteAndOneHourBilling(t *testing.T) {
	const modelName = "claude-cache-billing-test-model"
	oldModelRatio, hadModelRatio := common.ModelRatio[modelName]
	oldCompletionRatio, hadCompletionRatio := common.CompletionRatio[modelName]
	oldCacheRatio, hadCacheRatio := common.CacheRatio[modelName]
	oldCreateRatio, hadCreateRatio := common.CreateCacheRatio[modelName]
	oldQuotaPerUnit := config.QuotaPerUnit
	t.Cleanup(func() {
		restoreRatio(common.ModelRatio, modelName, oldModelRatio, hadModelRatio)
		restoreRatio(common.CompletionRatio, modelName, oldCompletionRatio, hadCompletionRatio)
		restoreRatio(common.CacheRatio, modelName, oldCacheRatio, hadCacheRatio)
		restoreRatio(common.CreateCacheRatio, modelName, oldCreateRatio, hadCreateRatio)
		config.QuotaPerUnit = oldQuotaPerUnit
	})

	common.ModelRatio[modelName] = 1
	common.CompletionRatio[modelName] = 1
	common.CacheRatio[modelName] = 0.1
	common.CreateCacheRatio[modelName] = 1.25
	config.QuotaPerUnit = 500000

	usage := &anthropic.Usage{
		InputTokens:          100,
		OutputTokens:         100,
		CacheReadInputTokens: 100,
		CacheCreation: &anthropic.CacheCreation{
			Ephemeral5mInputTokens: 100,
			Ephemeral1hInputTokens: 100,
		},
	}

	quota, _ := CalculateClaudeQuotaByRatio(usage, modelName, 1)
	// 100 input + 100 output + 100*0.1 read + 100*1.25 5m + 100*2 1h = 535.
	if quota != 535 {
		t.Fatalf("quota = %d, want 535", quota)
	}
}

func restoreRatio(values map[string]float64, key string, value float64, existed bool) {
	if existed {
		values[key] = value
	} else {
		delete(values, key)
	}
}

func TestOpenAIContextCachePricing(t *testing.T) {
	const name = "tier-test"
	if err := common.LoadContextPricing(`{"tier-test":{"tiers":[{"after":272000,"input":2,"output":1.5},{"after":500000,"input":3,"output":2}]}}`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		common.LoadContextPricing("{}")
		delete(common.ModelRatio, name)
		delete(common.CompletionRatio, name)
		delete(common.CacheRatio, name)
		delete(common.CreateCacheRatio, name)
	})
	common.ModelRatio[name] = 5
	common.CompletionRatio[name] = 5
	common.CacheRatio[name] = 0.1
	common.CreateCacheRatio[name] = 1.25
	var u openai.ResponseUsage
	if err := json.Unmarshal([]byte(`{"input_tokens":12000,"output_tokens":100,"input_tokens_details":{"cached_tokens":4000,"cache_write_tokens":7000,"cache_creation_input_tokens":7000,"cache_write_tokens_details":{"ttl_30m_tokens":3000,"ttl_12h_tokens":4000}}}`), &u); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		tokens int
		want   int64
	}{
		{12000, 78250}, {272000, 1378250}, {272001, 2755260}, {500001, 7552265},
	} {
		u.InputTokens = tc.tokens
		got, cost := CalculateOpenaiResponseQuotaByRatio(&u, name, 1)
		if got != tc.want || cost.CacheWrite12hTokens != 4000 || cost.CacheWriteTokens != 7000 {
			t.Errorf("%d: got %d, want %d, cost %+v", tc.tokens, got, tc.want, cost)
		}
	}
	if err := common.LoadContextPricing(`{"tier-test":{"tiers":[{"after":272000,"input":2,"output":1.5}],"write_12h_ratio":0}}`); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"null", `{"tier-test":{"tiers":[{"after":0,"input":2,"output":1}]}}`, `{"tier-test":{"write_12h_ratio":-1}}`, `{"tier-test":{"tiers":[{"after":10,"input":2,"output":1},{"after":10,"input":2,"output":1}]}}`} {
		if common.LoadContextPricing(bad) == nil {
			t.Fatal("accepted", bad)
		}
	}
	u.InputTokens = 12000
	if got, _ := CalculateOpenaiResponseQuotaByRatio(&u, name, .5); got != 14125 {
		t.Fatalf("zero 12h rate and discount: %d", got)
	}
	var chat relaymodel.Usage
	if err := json.Unmarshal([]byte(`{"prompt_tokens":12000,"prompt_tokens_details":{"cached_tokens":4000,"cache_write_tokens_details":{"ttl_30m_tokens":3000,"ttl_12h_tokens":4000}}}`), &chat); err != nil {
		t.Fatal(err)
	}
	d := chat.PromptTokensDetails
	charge := priceText(name, 5, chat.PromptTokens, d.CachedTokens, d.CacheWriteTokens, d.CacheWriteTokensDetails)
	if got := charge.quota(chat.PromptTokens, 100, .5, true); got != 14125 {
		t.Fatalf("chat split: %d", got)
	}
	if got := charge.quota(math.MaxInt, math.MaxInt, 1, true); got != math.MaxInt32 {
		t.Fatalf("overflow: %d", got)
	}
}

func TestProviderContextThresholds(t *testing.T) {
	if err := common.LoadContextPricing(common.DefaultContextPricing()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = common.LoadContextPricing("{}") })
	u := &relaymodel.GeminiUsageMetadata{PromptTokenCount: 200000, CachedContentTokenCount: 100000, CandidatesTokenCount: 80, ThoughtsTokenCount: 20}
	for _, tc := range []struct {
		name           string
		standard, long int64
	}{
		{"gemini-3.1-pro-preview", 110600, 220902},
		{"gemini-2.5-pro", 69250, 138251},
		{"gemini-3-flash-preview", 27650, 27650},
		{"gemini-4-carbon", 211000, 211002},
	} {
		u.PromptTokenCount = 200000
		if got, _ := CalculateGeminiQuotaByRatio(u, tc.name, 1); got != tc.standard {
			t.Errorf("%s standard=%d want %d", tc.name, got, tc.standard)
		}
		u.PromptTokenCount++
		if got, _ := CalculateGeminiQuotaByRatio(u, tc.name, 1); got != tc.long {
			t.Errorf("%s long=%d want %d", tc.name, got, tc.long)
		}
	}
	audio := &relaymodel.GeminiUsageMetadata{PromptTokenCount: 2000, CachedContentTokenCount: 1000, PromptTokensDetails: []relaymodel.GeminiTokenDetails{{Modality: "AUDIO", TokenCount: 1000}}, CacheTokensDetails: []relaymodel.GeminiTokenDetails{{Modality: "AUDIO", TokenCount: 1000}}}
	if got, _ := CalculateGeminiQuotaByRatio(audio, "gemini-3-flash-preview", 1); got != 300 {
		t.Errorf("cached audio: got %d", got)
	}
	for _, tc := range []struct {
		n    int
		want int64
	}{{272000, 1078000}, {272001, 2146008}} {
		usage := &openai.ResponseUsage{InputTokens: tc.n, OutputTokens: 1000, InputTokensDetails: &openai.InputTokensDetails{CachedTokens: 10000, CacheWriteTokens: 3000, CacheWriteTokensDetails: &relaymodel.CacheWriteDetails{TTL30m: 2000, TTL12h: 1000}}}
		// 普通 259000 × 8 + 读取 10000 × 0.4 + 写入 2000 × 10 + 1000 × 20，再加输出 1000 × 40。
		got, _ := CalculateOpenaiResponseQuotaByRatio(usage, "gpt-6.3-astra", 1)
		if got != tc.want {
			t.Errorf("gpt-6.3-astra %d: got %d want %d", tc.n, got, tc.want)
		}
	}
}

type geminiBillingRecorder struct{ *httptest.ResponseRecorder }

func (geminiBillingRecorder) CloseNotify() <-chan bool { return nil }

func TestGeminiStreamRetainsUpstreamBilling(t *testing.T) {
	rec := geminiBillingRecorder{httptest.NewRecorder()}
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
	const event = `data: {"candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":200001,"cachedContentTokenCount":100000,"thoughtsTokenCount":20,"candidatesTokenCount":80,"totalTokenCount":200101}}`
	resp := &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(event + "\n\n"))}
	usage, err := (&gemini.Adaptor{}).DoResponse(c, resp, &util.RelayMeta{IsStream: true, ActualModelName: "gemini-3.1-pro-preview", PromptTokens: 2})
	if err != nil || usage == nil || usage.Gemini == nil || usage.PromptTokens != 200001 || usage.CompletionTokens != 100 || usage.PromptTokensDetails.CachedTokens != 100000 || !strings.Contains(rec.Body.String(), `"cached_tokens":100000`) {
		t.Fatalf("usage=%+v err=%v body=%s", usage, err, rec.Body.String())
	}
}

func TestHaikuContextCacheBoundary(t *testing.T) {
	if err := common.LoadContextPricing(common.DefaultContextPricing()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = common.LoadContextPricing("{}") })
	const name = "claude-haiku-5-5"
	u := &anthropic.Usage{InputTokens: 97000, OutputTokens: 1000, CacheReadInputTokens: 1000, CacheCreationInputTokens: 2000, CacheCreation: &anthropic.CacheCreation{Ephemeral1hInputTokens: 1000}}
	q, c := CalculateClaudeQuotaByRatio(u, name, 1)
	// 97000 + 5000 + 100 + 1250 + 2000 = 105350, at 0.05 quota per token.
	if q != 5267 || c.charge.tier.After != 0 || c.TotalTokens != 101000 || c.CacheCreation5mTokens != 1000 {
		t.Fatalf("at threshold: %d %+v", q, c)
	}
	u.CacheReadInputTokens++
	u.CacheCreation.Ephemeral5mInputTokens = 1000
	q, c = CalculateClaudeQuotaByRatio(u, name, .8)
	if q != 21070 || c.charge.tier.After != 100000 || c.TotalTokens != 101001 {
		t.Fatalf("above threshold: %d %+v", q, c)
	}
	u.CacheCreation = nil
	u.CacheCreationInputTokens = 0
	u.ClaudeCacheCreation1hTokens = 1000
	u.ClaudeCacheCreation5mTokens = 1000
	if actual, _ := CalculateClaudeQuotaByRatio(u, name, .8); actual != q {
		t.Fatalf("flat cache fields: %d", actual)
	}
}

func TestQwenInternationalContextRates(t *testing.T) {
	if err := common.LoadContextPricing(common.DefaultContextPricing()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = common.LoadContextPricing("{}") })
	for _, tt := range []struct {
		name    string
		tokens  int
		in, out float64
	}{
		{"qwen3.7-flash", 32000, .03, .13}, {"qwen3.7-flash", 32001, .1, .4}, {"qwen3.7-flash", 256000, .1, .4}, {"qwen3.7-flash", 256001, .2, .8},
		{"qwen3.7-plus", 256000, .4, 1.6}, {"qwen3.7-plus", 256001, 1.2, 4.8}, {"qwen3.7-plus-2026-05-26", 256001, 1.2, 4.8},
	} {
		p := priceText(tt.name, common.GetModelRatio(tt.name), tt.tokens, 100, 0, nil)
		if math.Abs(2*p.input-tt.in) > 1e-9 || math.Abs(2*p.input*p.output-tt.out) > 1e-9 || math.Abs(2*p.input*p.read-tt.in*.2) > 1e-9 {
			t.Errorf("%+v: %+v", tt, p)
		}
	}
}

func TestKimiK32FlashCachePrices(t *testing.T) {
	const name = common.KimiK32Flash
	base := common.GetModelRatio(name)
	if base != .15 || common.GetCompletionRatio(name) != 4 || common.GetCacheRatio(name) != .02 || common.GetCreateCacheRatio(name) != 1 {
		t.Fatal("Kimi K3.2 Flash 官方单价不匹配")
	}
	for _, tc := range []struct {
		ttl  string
		want int64
	}{{"", 903}, {"5m", 903}, {"1h", 1053}} {
		// 普通输入、读取、写入、输出各 1000，分别扣 150、3、150 或 300、600。
		options := map[string]any{"ttl": tc.ttl}
		p := priceText(name, base, 3000, 1000, 1000, nil)
		p.applyKimiTTL(options)
		if q := p.quota(3000, 1000, 1, true); q != tc.want {
			t.Errorf("Chat %q: %d", tc.ttl, q)
		}
		u := &openai.ResponseUsage{InputTokens: 3000, OutputTokens: 1000, InputTokensDetails: &openai.InputTokensDetails{CachedTokens: 1000, CacheWriteTokens: 1000}}
		q, c := calculateResponseQuotaWithCache(u, name, 1, options)
		fields := map[string]any{}
		c.charge.logFields(fields)
		if q != tc.want || fields["create_cache_ratio_1h"] != 2.0 || fields["cache_write_tokens_12h"] != nil {
			t.Errorf("Responses %q: %d %+v", tc.ttl, q, fields)
		}
	}
	u := &anthropic.Usage{InputTokens: 1000, OutputTokens: 1000, CacheReadInputTokens: 1000, CacheCreationInputTokens: 1000, CacheCreation: &anthropic.CacheCreation{Ephemeral5mInputTokens: 500, Ephemeral1hInputTokens: 500}}
	if q, _ := CalculateClaudeQuotaByRatio(u, name, 1); q != 978 {
		t.Errorf("Messages: %d", q)
	}
}

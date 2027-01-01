package controller

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/relay/channel/anthropic"
	"github.com/songquanpeng/one-api/relay/channel/gemini"
	"github.com/songquanpeng/one-api/relay/util"
	"github.com/stretchr/testify/require"
)

func TestClaudeFirstTokenSkipsStreamMetadata(t *testing.T) {
	const prelude = "data: {\"type\":\"message_start\",\"message\":{\"id\":\"example\"}}\n\n" +
		"data: {\"type\":\"content_block_start\",\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n"
	for _, tc := range []struct {
		name, delta string
	}{
		{"metadata", ""},
		{"text", `{"type":"text_delta","text":"ok"}`},
		{"thinking", `{"type":"thinking_delta","thinking":"ok"}`},
		{"tool", `{"type":"input_json_delta","partial_json":"{"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", "/v1/messages", nil)
			logRequest{}.dispatch(c, time.Now().Add(-time.Second))
			body := prelude
			if tc.delta != "" {
				body += `data: {"type":"content_block_delta","delta":` + tc.delta + "}\n\n"
			}
			resp := &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}
			_, err := doNativeClaudeStreamResponse(c, resp, &util.RelayMeta{IsStream: true, DisablePing: true})
			require.Nil(t, err)
			ms := c.MustGet("log_request").(logRequest).FirstTokenMS
			if tc.delta == "" {
				require.Zero(t, ms)
			} else {
				require.GreaterOrEqual(t, ms, 1000.0)
			}
		})
	}
}

func TestGeminiLogPricesFollowChargedModalities(t *testing.T) {
	u := &gemini.UsageMetadata{
		PromptTokenCount: 2000, CachedContentTokenCount: 1000,
		PromptTokensDetails: []gemini.TokenDetails{{Modality: "AUDIO", TokenCount: 1000}},
		CacheTokensDetails:  []gemini.TokenDetails{{Modality: "AUDIO", TokenCount: 1000}},
	}
	quota, cost := CalculateGeminiQuotaByRatio(u, "gemini-3-flash-preview", .5)
	require.EqualValues(t, 150, quota)
	require.Equal(t, "Text input $0.5 / 1M tokens, Cached audio $0.1 / 1M tokens", cost.charge.priceLog())
	fields := map[string]any{}
	cost.charge.logFields(fields)
	require.Equal(t, []logTokenRate{{"Text input", 1000, .5}, {"Cached audio", 1000, .1}}, fields["token_rates"])
}

func TestLogModelPrices(t *testing.T) {
	require.Equal(t, "Input $5 / 1M tokens, output $30 / 1M tokens", common.TokenPriceLog(2.5, 6))
	require.Equal(t, "Input $0.03 / 1M tokens, output $0.13 / 1M tokens", common.TokenPriceLog(.015, 13.0/3))
	require.Equal(t, "Input $0 / 1M tokens, output $0 / 1M tokens", common.TokenPriceLog(0, 6))
	require.Equal(t, "$0.000025 / request", common.FixedPriceLog(.000025))
	require.Equal(t, "Text input $5 / 1M tokens, audio output $12 / 1M tokens", speechPriceLog(2.5, 6))
	require.Equal(t, "Text input $5 / 1M tokens, audio input $10 / 1M tokens, text output $30 / 1M tokens", transcriptionPriceLog(2.5, 2, 6))
}

func TestRequestDetailsUseAttemptTimesAndAllowlistedFields(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/messages?key=private&beta=true", nil)
	body := []byte(`{"max_tokens":128000,"output_config":{"effort":"max"},"tools":[{"name":"private","cache_control":{"type":"ephemeral"}}],"system":[{"text":"private","cache_control":{"type":"ephemeral"}}],"messages":[{"role":"user","content":[{"text":"private","cache_control":{"type":"ephemeral"}}]}]}`)
	c.Set(common.KeyRequestBody, body)
	var req anthropic.Request
	require.NoError(t, json.Unmarshal(body, &req))
	start := time.Now().Add(-11 * time.Millisecond)
	claudeLogRequest(&req, body).dispatch(c, start)
	recordFirstToken(c, 3.767)
	require.True(t, c.GetBool("metrics_upstream_started"))
	r := c.MustGet("log_request").(logRequest)
	require.Equal(t, "/v1/messages?beta=true", r.Path)
	require.Equal(t, start.UnixMilli(), r.StartedAtMS)
	require.GreaterOrEqual(t, r.GatewayMS, 11.0)
	require.Equal(t, 3767.0, r.FirstTokenMS)
	require.Equal(t, 3, r.CacheBreakpoints)
	require.Equal(t, 128000, r.MaxOutput)
	require.Equal(t, "max", r.Effort)
	require.Equal(t, len(body), r.Size)
	other := appendBillingDetails(c, "", map[string]any{"billing_type": "token"})
	require.NotContains(t, other, "private")
	require.Contains(t, other, `"first_token_ms":3767`)
	logRequest{Effort: "private"}.dispatch(c, time.Now())
	other = appendBillingDetails(c, "", map[string]any{"billing_type": "token"})
	require.NotContains(t, other, "first_token_ms")
	require.NotContains(t, other, "private")
}

package controller

import (
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/relay/channel/anthropic"
	"github.com/tidwall/gjson"
)

// 每次转发重新采样。与日志 duration 一样只计本次尝试，重试单独保留在 retryHistory。
type logRequest struct {
	start            time.Time
	Path             string  `json:"path"`
	StartedAtMS      int64   `json:"started_at_ms"`
	GatewayMS        float64 `json:"gateway_ms"`
	FirstTokenMS     float64 `json:"first_token_ms,omitempty"`
	Size             int     `json:"size_bytes,omitempty"`
	MaxOutput        int     `json:"max_output,omitempty"`
	Effort           string  `json:"effort,omitempty"`
	CacheBreakpoints int     `json:"cache_breakpoints,omitempty"`
}

func (r logRequest) dispatch(c *gin.Context, start time.Time) {
	// 查询参数可能带有 key。仅允许已知的布尔开关。
	r.Path = c.Request.URL.EscapedPath()
	if c.Query("beta") == "true" {
		r.Path += "?beta=true"
	}
	body, _ := c.Get(common.KeyRequestBody)
	if b, ok := body.([]byte); ok {
		r.Size = len(b)
	}
	switch strings.ToLower(r.Effort) {
	case "none", "minimal", "low", "medium", "high", "xhigh", "max":
	default:
		r.Effort = ""
	}
	r.MaxOutput = max(0, r.MaxOutput)
	r.start = start
	r.StartedAtMS = start.UnixMilli()
	r.GatewayMS = float64(time.Since(start).Microseconds()) / 1000
	c.Set("log_request", r)
	c.Set("metrics_upstream_started", true)
}

// 首个 SSE 事件可能只有元数据。由各协议在读到非空输出时调用，只记录本次尝试的首个增量。
func firstOutputMarker(c *gin.Context) func() {
	v, _ := c.Get("log_request")
	r, _ := v.(logRequest)
	return func() {
		if r.FirstTokenMS == 0 && !r.start.IsZero() {
			r.FirstTokenMS = float64(time.Since(r.start).Microseconds()) / 1000
			c.Set("log_request", r)
		}
	}
}

// Chat 由适配器记录首字耗时。
func recordFirstToken(c *gin.Context, elapsed float64) {
	r, _ := c.Get("log_request")
	if details, valid := r.(logRequest); valid && elapsed > 0 {
		details.FirstTokenMS = elapsed * 1000
		c.Set("log_request", details)
	}
}

func claudeLogRequest(req *anthropic.Request, body []byte) logRequest {
	r := logRequest{MaxOutput: req.MaxTokens}
	if req.OutputConfig != nil {
		r.Effort = req.OutputConfig.Effort
	}
	// 复用已经解析的 system 和 messages，仅记录显式缓存断点数。
	count := func(content any) {
		blocks, _ := content.([]any)
		for _, b := range blocks {
			block, _ := b.(map[string]any)
			if block["cache_control"] != nil {
				r.CacheBreakpoints++
			}
		}
	}
	count(req.System)
	for _, message := range req.Messages {
		count(message.Content)
	}
	// Tool 结构体不包含 cache_control。
	if len(req.Tools) > 0 {
		gjson.GetBytes(body, "tools").ForEach(func(_, tool gjson.Result) bool {
			if tool.Get("cache_control").IsObject() {
				r.CacheBreakpoints++
			}
			return true
		})
	}
	return r
}

func geminiLogRequest(body []byte) logRequest {
	cfg := gjson.GetBytes(body, "generationConfig")
	return logRequest{MaxOutput: int(cfg.Get("maxOutputTokens").Int()), Effort: cfg.Get("thinkingConfig.thinkingLevel").String()}
}

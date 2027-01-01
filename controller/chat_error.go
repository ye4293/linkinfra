package controller

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/middleware"
	dbmodel "github.com/songquanpeng/one-api/model"
	"github.com/songquanpeng/one-api/relay/model"
	"github.com/songquanpeng/one-api/relay/util"
)

// 每次换渠前用本次的凭据脱敏。原始错误只用于判断重试和自动禁用。
func safeChatError(c *gin.Context, original *model.ErrorWithStatusCode) *model.ErrorWithStatusCode {
	cfg, _ := c.Get("Config")
	config, _ := cfg.(dbmodel.ChannelConfig)
	keys := []string{c.GetString("actual_key")}
	headers := c.GetStringMapString("headers_override")
	clean := func(text string) string {
		return redactChannelErrorText(text, keys, headers, config)
	}
	safe := *original
	safe.Message = common.MaskSensitiveInfo(clean(original.Message))
	safe.Type = clean(original.Type)
	safe.Param = clean(original.Param)
	// 上游偶尔会把整个调试对象放进 code 或 status，只返回简单值。
	scalar := func(value any) any {
		switch v := value.(type) {
		case string:
			return clean(v)
		case nil, int, int32, int64, float64, json.Number:
			return v
		default:
			return nil
		}
	}
	safe.Code, safe.Status = scalar(original.Code), scalar(original.Status)
	return &safe
}

// 失败历史只决定下一次怎么重试。所有自动禁用完成后独立核实存活状态，核实失败保留实际错误。
func finalChatError(c *gin.Context, last *model.ErrorWithStatusCode, attempts []util.RetryAttempt) *model.ErrorWithStatusCode {
	ctx := c.Request.Context()
	if _, pinned := c.Get("specific_channel_id"); pinned || c.Writer.Written() || ctx.Err() != nil {
		return last
	}
	group, name := c.GetString("group"), c.GetString("original_model")
	// 数据库拥塞时不要为了核实错误继续长时间占用请求。
	checkCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	err := dbmodel.CheckChannelAvailability(checkCtx, group, name)
	if err == nil {
		return last
	}
	if !dbmodel.IsNoAvailableChannel(err) {
		dbmodel.LogChannelQueryFailure(ctx, "availability", err)
		attempts[len(attempts)-1].StopReason = "channel_lookup_failed"
		return last
	}
	attempts[len(attempts)-1].StopReason = "no_available_channel"
	return &model.ErrorWithStatusCode{
		StatusCode: http.StatusServiceUnavailable,
		Error: model.Error{
			Message: middleware.NoAvailableChannelMessage(group, name, dbmodel.TokenProviderRoutingFrom(ctx), err),
			Type:    "api_error", Code: "no_available_channel",
		},
	}
}

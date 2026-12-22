package middleware

import (
	"context"
	"github.com/gin-gonic/gin"
	"github.com/songquanpeng/one-api/common/helper"
	"github.com/songquanpeng/one-api/common/logger"
)

func RequestId() func(c *gin.Context) {
	return func(c *gin.Context) {
		// 优先使用 X-Request-ID，其次 Request-ID（均 case-insensitive），没传用系统生成的
		id := c.GetHeader(logger.RequestIdKey)
		if id == "" {
			id = c.GetHeader("Request-ID")
		}
		// 客户端给的 id 会写进日志和审计记录：超长或带奇怪字符（换行等）的不用，换成自己生成的。
		if id == "" || !validClientRequestId(id) {
			id = helper.GenRequestID()
		}
		c.Set(logger.RequestIdKey, id)
		ctx := context.WithValue(c.Request.Context(), logger.RequestIdKey, id)
		c.Request = c.Request.WithContext(ctx)
		// 设置到请求头，确保下游通过 GetHeader 也能获取
		c.Request.Header.Set(logger.RequestIdKey, id)
		c.Header(logger.RequestIdKey, id)
		c.Next()
	}
}

// validClientRequestId 客户端提供的请求 id 最长 64 个字符，只能有字母、数字和 . _ : -。
func validClientRequestId(id string) bool {
	if len(id) > 64 {
		return false
	}
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '_', r == ':', r == '-':
		default:
			return false
		}
	}
	return true
}

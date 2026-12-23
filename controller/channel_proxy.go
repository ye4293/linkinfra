package controller

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/songquanpeng/one-api/common/outbound"
	"github.com/songquanpeng/one-api/model"
)

const invalidProxyMessage = "Invalid channel proxy or destination not permitted. Use http, https, socks5 or socks5h."

func rejectChannelProxy(c *gin.Context) {
	c.JSON(http.StatusBadRequest, gin.H{
		"success": false,
		"code":    "invalid_channel_proxy",
		"message": invalidProxyMessage,
	})
}

func validateChannelProxy(c *gin.Context, raw string) bool {
	if outbound.ValidateProxy(c.Request.Context(), raw) != nil {
		rejectChannelProxy(c)
		return false
	}
	return true
}

// 单独校验 proxy，其他历史配置类型不匹配时仍能修改代理。
func validateProxyConfig(c *gin.Context, config string) bool {
	if strings.TrimSpace(config) == "" {
		return true
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(config), &fields) != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid channel config."})
		return false
	}
	var proxy string
	for key, raw := range fields {
		if !strings.EqualFold(key, "proxy") {
			continue
		}
		if key != "proxy" || string(raw) == "null" || json.Unmarshal(raw, &proxy) != nil {
			rejectChannelProxy(c)
			return false
		}
	}
	return validateChannelProxy(c, proxy)
}

// 只有编辑渠道时才需要完整代理地址。列表、搜索和更新响应不携带代理凭据。
func omitChannelProxies(channels []*model.Channel) {
	for _, channel := range channels {
		if channel.Config == "" {
			continue
		}
		var fields map[string]json.RawMessage
		if json.Unmarshal([]byte(channel.Config), &fields) != nil {
			channel.Config = ""
			continue
		}
		count := len(fields)
		for key := range fields {
			if strings.EqualFold(key, "proxy") {
				delete(fields, key)
			}
		}
		if len(fields) != count {
			data, _ := json.Marshal(fields)
			channel.Config = string(data)
		}
	}
}

package controller

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/middleware"
	"github.com/songquanpeng/one-api/model"
)

func listPersonalChannels(c *gin.Context, keyword string, status, channelType *int, page, size int) {
	page = max(1, page)
	if size < 1 {
		size = 10
	}
	channels, total, counts, err := model.ListChannelSummaries(keyword, status, channelType, page, size)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "Unable to load channels."})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "", "data": gin.H{
		"list": channels, "total": total, "currentPage": page, "pageSize": size, "type_counts": counts,
	}})
}

// 同一更新请求涉及的每个字段都必须获得授权，拒绝大小写变体及将来新增的未分类字段。
func allowPersonalChannelUpdate(c *gin.Context, fields map[string]any, input *model.Channel) bool {
	if len(fields) < 2 || input.Id <= 0 {
		c.AbortWithStatusJSON(400, gin.H{"success": false, "message": "Specify a channel and changes."})
		return false
	}
	for field := range fields {
		var scope string
		switch field {
		case "id":
			continue
		case "status", "status_only":
			scope = middleware.ChannelOperate
			if input.Status != common.ChannelStatusEnabled && input.Status != common.ChannelStatusManuallyDisabled {
				c.AbortWithStatusJSON(400, gin.H{"success": false, "message": "Invalid channel status."})
				return false
			}
		case "name", "group", "models", "model_mapping", "priority", "weight", "auto_disabled", "auto_enabled", "test_model", "discount":
			scope = middleware.ChannelWrite
		case "key", "config", "key_selection_mode", "batch_import_mode":
			scope = middleware.ChannelConfigure
		default:
			middleware.RequirePrimaryCredential(c)
			return false
		}
		if !middleware.HasPersonalScope(c, scope) {
			middleware.DenyPersonalScope(c, scope)
			return false
		}
		if fields[field] == nil || (field == "key" && strings.TrimSpace(input.Key) == "") {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid channel field."})
			return false
		}
	}
	return true
}

// 配置中还包含其他上游凭据及决定转发目的地的字段。只合并分类字段，保留未提交的配置。
func mergePersonalChannelConfig(c *gin.Context, existing string, input *model.Channel) bool {
	var patch map[string]string
	if json.Unmarshal([]byte(input.Config), &patch) != nil || len(patch) == 0 {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"success": false, "message": "Specify channel classification fields."})
		return false
	}
	config := map[string]json.RawMessage{}
	if existing != "" && (json.Unmarshal([]byte(existing), &config) != nil || config == nil) {
		middleware.RequirePrimaryCredential(c)
		return false
	}
	for key, value := range patch {
		switch key {
		case "provider_group", "provider", "source", "billing_tag":
			config[key], _ = json.Marshal(value)
		default:
			middleware.RequirePrimaryCredential(c)
			return false
		}
	}
	merged, err := json.Marshal(config)
	if err != nil {
		middleware.RequirePrimaryCredential(c)
		return false
	}
	input.Config = string(merged)
	return true
}

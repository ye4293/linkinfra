package controller

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/songquanpeng/one-api/model"
)

func parseUserAuditFilter(c *gin.Context) model.UserAuditFilter {
	f := model.UserAuditFilter{
		Username:     c.Query("username"),
		Action:       c.Query("action"),
		ResourceType: c.Query("resource_type"),
		ResourceId:   c.Query("resource_id"),
		ClientIp:     c.Query("client_ip"),
	}
	f.UserId, _ = strconv.Atoi(c.Query("user_id"))
	f.StartTime, _ = strconv.ParseInt(c.Query("start_timestamp"), 10, 64)
	f.EndTime, _ = strconv.ParseInt(c.Query("end_timestamp"), 10, 64)
	if v := c.Query("success"); v == "true" || v == "false" {
		success := v == "true"
		f.Success = &success
	}
	return f
}

func respondUserAuditLogs(c *gin.Context, filter model.UserAuditFilter, viewerRole int) {
	page, _ := strconv.Atoi(c.Query("p"))
	pageSize, _ := strconv.Atoi(c.Query("page_size"))
	logs, total, err := model.GetUserAuditLogs(filter, viewerRole, page, pageSize)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"success": false, "message": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    gin.H{"items": logs, "total": total},
	})
}

// GetUserAuditLogs 管理员查询审计记录。管理员看不到 root 的操作，root 看全部。
func GetUserAuditLogs(c *gin.Context) {
	respondUserAuditLogs(c, parseUserAuditFilter(c), c.GetInt("role"))
}

// GetSelfUserAuditLogs 用户查询自己的审计记录（登录、改密码、令牌等）。
func GetSelfUserAuditLogs(c *gin.Context) {
	filter := parseUserAuditFilter(c)
	filter.UserId = c.GetInt("id")
	filter.Username = ""
	respondUserAuditLogs(c, filter, c.GetInt("role"))
}

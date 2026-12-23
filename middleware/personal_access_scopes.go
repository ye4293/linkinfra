package middleware

import (
	"net/http"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/auditlog"
	"github.com/songquanpeng/one-api/common/logger"
	"github.com/songquanpeng/one-api/model"
)

// 只有显式登记的路由能接收 PAT。GET 也可能触发上游请求或清除数据。
type scopeRule struct {
	name   string
	role   int
	routes []string
}

const (
	ChannelOperate   = "channels:operate"
	ChannelWrite     = "channels:write"
	ChannelConfigure = "channels:configure"
)

var personalScopeRules = []scopeRule{
	{"profile:read", common.RoleCommonUser, []string{
		"GET /api/user/self", "GET /api/user/models", "GET /api/models", "GET /api/token/sources",
	}},
	{"personal:read", common.RoleCommonUser, []string{
		"GET /api/user/aff", "GET /api/user/aff/stats", "GET /api/user/aff/records", "GET /api/user/invitees", "GET /api/user/topup/self",
		"GET /api/audit/events/self", "GET /api/log/self", "GET /api/log/self/stat", "GET /api/log/self/stat/performance", "GET /api/log/self/search",
		"GET /api/dashboard/self", "GET /api/dashboard/graph/self", "GET /api/dashboard/stats/self", "GET /api/dashboard/usage-metrics/self",
		"GET /api/order/self", "GET /api/video/self", "GET /api/image/self", "GET /api/pay/get_channel", "GET /api/charge/get_config", "GET /api/charge/get_order",
	}},
	{"profile:write", common.RoleCommonUser, []string{"PUT /api/user/self"}},
	{"channels:read", common.RoleAdminUser, []string{
		"GET /api/channel/", "GET /api/channel/search", "GET /api/channel/:id", "GET /api/channel/types", "GET /api/channel/models",
		"GET /api/channel/models_by_id", "GET /api/channel/providers", "GET /api/channel/billing_tags", "GET /api/channel/model/details",
	}},
	// 同一 PUT 可提交多种操作，controller 还要按每个提交字段逐项核验。
	{ChannelOperate, common.RoleAdminUser, []string{"POST /api/channel/test/:id", "POST /api/channel/disabled", "DELETE /api/channel/disabled", "PUT /api/channel/"}},
	{ChannelWrite, common.RoleAdminUser, []string{"PUT /api/channel/"}},
	{ChannelConfigure, common.RoleAdminUser, []string{"POST /api/channel/", "PUT /api/channel/", "POST /api/channel/copy/:id"}},
	{"channels:delete", common.RoleAdminUser, []string{"DELETE /api/channel/:id", "POST /api/channel/batchdelete"}},
	{"logs:read", common.RoleAdminUser, []string{"GET /api/log/", "GET /api/log/search"}},
	{"stats:read", common.RoleAdminUser, []string{"GET /api/log/stat", "GET /api/log/stat/performance", "GET /api/dashboard/", "GET /api/dashboard/graph", "GET /api/dashboard/stats", "GET /api/dashboard/usage-metrics"}},
	{"logs:delete", common.RoleAdminUser, []string{"DELETE /api/log/"}},
	{"users:read", common.RoleAdminUser, []string{"GET /api/user/", "GET /api/user/search", "GET /api/user/:id"}},
	{"users:write", common.RoleAdminUser, []string{"POST /api/user/", "PUT /api/user/"}},
	{"users:delete", common.RoleAdminUser, []string{"DELETE /api/user/:id"}},
	{"pricing:read", common.RoleAdminUser, []string{"GET /api/pricing/models", "GET /api/pricing/unset"}},
	{"pricing:write", common.RoleAdminUser, []string{"PUT /api/pricing/model", "PUT /api/pricing/models/batch", "PUT /api/pricing/context"}},
	{"redemptions:read", common.RoleAdminUser, []string{"GET /api/redemption/", "GET /api/redemption/:id"}},
	{"redemptions:write", common.RoleAdminUser, []string{"POST /api/redemption/", "PUT /api/redemption/"}},
	{"redemptions:delete", common.RoleAdminUser, []string{"DELETE /api/redemption/:id", "POST /api/redemption/batchdelete"}},
	{"settings:read", common.RoleRootUser, []string{"GET /api/option/"}},
	{"settings:write", common.RoleRootUser, []string{"PUT /api/option/"}},
}

var personalReadOnly = []string{"profile:read", "personal:read"}

func PersonalTokenScopes(role int) []string {
	var names []string
	for _, rule := range personalScopeRules {
		if role >= rule.role {
			names = append(names, rule.name)
		}
	}
	return names
}

func ValidPersonalScopes(role int, scopes []string) bool {
	allowed := PersonalTokenScopes(role)
	if len(scopes) == 0 || len(scopes) > len(allowed) {
		return false
	}
	for i, scope := range scopes {
		if !slices.Contains(allowed, scope) || slices.Contains(scopes[:i], scope) {
			return false
		}
	}
	return true
}

func PersonalTokenTemplates(role int) map[string][]string {
	templates := map[string][]string{"personal": personalReadOnly}
	if role >= common.RoleAdminUser {
		templates["monitor"] = []string{"profile:read", "channels:read", "logs:read", "stats:read"}
		templates["operations"] = []string{"profile:read", "channels:read", ChannelOperate}
		templates["management"] = []string{"profile:read", "channels:read", ChannelOperate, ChannelWrite, ChannelConfigure, "channels:delete"}
	}
	return templates
}

const personalTokenKey = "personal_access_token_record"

func personalToken(c *gin.Context) *model.PersonalAccessToken {
	v, _ := c.Get(personalTokenKey)
	t, _ := v.(*model.PersonalAccessToken)
	return t
}

func HasPersonalScope(c *gin.Context, scope string) bool {
	t := personalToken(c)
	return t != nil && slices.Contains(t.Scopes, scope)
}

func DenyPersonalScope(c *gin.Context, required string) {
	auditlog.AddDetail(c, "required_scope", required)
	c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"success": false, "code": "scope_denied", "required_scope": required, "message": "Access token lacks the required permission: " + required})
}

func authorizePersonalToken(c *gin.Context, role int) bool {
	token := personalToken(c)
	if token == nil {
		RequirePrimaryCredential(c)
		return false
	}
	grants := token.Scopes
	// 升级前的记录不会自动得到管理权限。
	if grants == nil {
		grants = personalReadOnly
	}
	route := c.Request.Method + " " + c.FullPath()
	var required []string
	for _, rule := range personalScopeRules {
		if !slices.Contains(rule.routes, route) {
			continue
		}
		required = append(required, rule.name)
		if role >= rule.role && slices.Contains(grants, rule.name) {
			if err := token.MarkUsed(c.ClientIP()); err != nil {
				logger.Error(c.Request.Context(), "failed to record access token usage")
			}
			return true
		}
	}
	if len(required) == 0 {
		RequirePrimaryCredential(c)
	} else {
		DenyPersonalScope(c, strings.Join(required, " | "))
	}
	return false
}

func hasPersonalTokenHeader(c *gin.Context) bool {
	return personalTokenHeader(c) != ""
}

func personalTokenHeader(c *gin.Context) string {
	token := strings.TrimSpace(c.GetHeader("Authorization"))
	if scheme, rest, ok := strings.Cut(token, " "); ok && strings.EqualFold(scheme, "Bearer") {
		token = strings.TrimSpace(rest)
	}
	if strings.HasPrefix(token, model.PersonalAccessTokenPrefix) {
		return token
	}
	return ""
}

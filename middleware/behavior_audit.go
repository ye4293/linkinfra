package middleware

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/songquanpeng/one-api/common/auditlog"
	"github.com/songquanpeng/one-api/common/logger"
	"github.com/songquanpeng/one-api/model"
)

// BehaviorAudit 记录 /api 下所有写操作（POST / PUT / PATCH / DELETE）和有副作用的 GET，
// 写入 user_audit_logs（见 model.UserAuditLog）。挂在 /api 路由组上，新增的管理接口自动留痕。
//
// 参照 one-api 的用户行为审计，但不照搬它记录请求体再按黑名单脱敏的做法：黑名单总会漏
// （one-api 为渠道 key、MFA 验证码各补过一次），而本项目的请求里还有 Stripe secret、
// OAuth client secret、渠道 key、个人访问令牌。这里只记录提交了哪些字段，以及白名单字段的值。
func BehaviorAudit() gin.HandlerFunc {
	return func(c *gin.Context) {
		method, route := c.Request.Method, c.FullPath()
		if !shouldAudit(method, route) && !hasPersonalTokenHeader(c) {
			c.Next()
			return
		}
		ev := auditlog.Begin(c)
		fields, values := peekRequestFields(c, method+" "+route)
		writer := &auditResponseWriter{ResponseWriter: c.Writer, body: &bytes.Buffer{}}
		c.Writer = writer

		c.Next()

		if ev.Skip {
			return
		}
		record := &model.UserAuditLog{
			Method:     method,
			Path:       route,
			StatusCode: writer.Status(),
			ClientIp:   c.ClientIP(),
			UserAgent:  c.Request.UserAgent(),
			RequestId:  c.GetString(logger.RequestIdKey),
			AuthMethod: c.GetString(ctxKeyAuthMethod),
		}
		// 操作者：鉴权中间件设置的登录态优先，其次是 handler 确认的身份（登录、找回密码）。
		record.UserId, record.Username, record.ActorRole = c.GetInt("id"), c.GetString("username"), c.GetInt("role")
		if ev.ActorId != 0 && (record.UserId == 0 || UsingPersonalAccessToken(c)) {
			record.UserId, record.Username, record.ActorRole = ev.ActorId, ev.ActorName, ev.ActorRole
		}
		if record.Username == "" {
			// 登录失败等匿名请求：记下尝试的用户名（不是密码）。
			if name, ok := values["username"].(string); ok {
				record.Username = name
			}
		}

		record.Action = ev.Action
		if record.Action == "" {
			record.Action = defaultAuditAction(method, route)
		}
		record.ResourceType, record.ResourceId = ev.ResourceType, ev.ResourceId
		if record.ResourceType == "" {
			record.ResourceType = auditResource(route)
		}
		if record.ResourceId == "" {
			record.ResourceId = c.Param("id")
		}
		if record.ResourceId == "" {
			if id, ok := values["id"]; ok {
				record.ResourceId = auditString(id)
			}
		}

		success, message := responseOutcome(writer)
		if ev.Success != nil {
			success = *ev.Success
		}
		record.Success = success
		if !success {
			record.ErrorMsg = ev.ErrorMsg
			if record.ErrorMsg == "" {
				record.ErrorMsg = message
			}
		}

		detail := map[string]any{}
		if len(fields) > 0 {
			detail["fields"] = fields
		}
		if len(values) > 0 {
			detail["values"] = values
		}
		for k, v := range ev.Detail {
			detail[k] = v
		}
		if len(detail) > 0 {
			if encoded, err := json.Marshal(detail); err == nil {
				record.Detail = string(encoded)
			}
		}
		model.RecordUserAudit(record)
	}
}

// auditedGETs 有副作用的 GET 接口（发信、改凭据、触发上游请求、改数据）。
var auditedGETs = map[string]bool{
	"/api/verification":               true,
	"/api/oauth/email/bind":           true,
	"/api/user/logout":                true,
	"/api/user/token":                 true,
	"/api/channel/test":               true,
	"/api/channel/update_balance":     true,
	"/api/channel/update_balance/:id": true,
	"/api/channel/clear_quota/:id":    true,
	"/api/channel/fetch_models/:id":   true,
}

func shouldAudit(method, route string) bool {
	if route == "" {
		return false // 没有匹配到路由（404）
	}
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	case http.MethodGet:
		return auditedGETs[route]
	}
	return false
}

// auditActions 常用路由的操作标识；其余按“资源.动作”推断（见 defaultAuditAction）。
var auditActions = map[string]string{
	"POST /api/user/login":                        "auth.login",
	"GET /api/user/logout":                        "auth.logout",
	"POST /api/user/register":                     "auth.register",
	"POST /api/github/login":                      "auth.oauth_login",
	"POST /api/google/login":                      "auth.oauth_login",
	"GET /api/verification":                       "auth.send_verification",
	"POST /api/reset_password":                    "auth.request_password_reset",
	"POST /api/user/reset":                        "auth.reset_password",
	"POST /api/user/mfa/setup":                    "auth.mfa_setup",
	"POST /api/user/mfa/verify":                   "auth.mfa_verify",
	"POST /api/user/mfa/disable":                  "auth.mfa_disable",
	"POST /api/user/login/mfa":                    "auth.login_mfa",
	"POST /api/user/mfa/recovery-codes":           "auth.mfa_recovery_codes",
	"POST /api/user/mfa/logout-all":               "auth.logout_all",
	"GET /api/oauth/email/bind":                   "user.bind_email",
	"PUT /api/user/self":                          "user.update_self",
	"DELETE /api/user/self":                       "user.delete_self",
	"GET /api/user/token":                         "access_token.regenerate",
	"PUT /api/user/personal-access-tokens/:id":    "personal_token.update",
	"POST /api/user/personal-access-tokens":       "personal_token.create",
	"DELETE /api/user/personal-access-tokens/:id": "personal_token.revoke",
	"POST /api/user/":                             "user.create",
	"PUT /api/user/":                              "user.update",
	"POST /api/user/manage":                       "user.manage",
	"POST /api/user/batchdelete":                  "user.delete_batch",
	"DELETE /api/user/:id":                        "user.delete",
	"POST /api/user/topup/complete":               "topup.complete",
	"POST /api/user/topup":                        "topup.redeem",
	"POST /api/sub-user/":                         "sub_user.create",
	"PUT /api/sub-user/":                          "sub_user.update",
	"POST /api/sub-user/manage":                   "sub_user.manage",
	"POST /api/sub-user/quota":                    "sub_user.transfer_quota",
	"PUT /api/option/":                            "option.update",
	"POST /api/channel/":                          "channel.create",
	"PUT /api/channel/":                           "channel.update",
	"DELETE /api/channel/:id":                     "channel.delete",
	"POST /api/channel/test/:id":                  "channel.test",
	"POST /api/channel/copy/:id":                  "channel.copy",
	"POST /api/channel/disabled":                  "channel.disable_batch",
	"DELETE /api/channel/disabled":                "channel.enable_batch",
	"POST /api/channel/batchdelete":               "channel.delete_batch",
	"POST /api/redemption/batchdelete":            "redemption.delete_batch",
	"GET /api/channel/test":                       "channel.test_all",
	"GET /api/channel/update_balance":             "channel.update_balance_all",
	"GET /api/channel/update_balance/:id":         "channel.update_balance",
	"GET /api/channel/clear_quota/:id":            "channel.clear_quota",
	"GET /api/channel/fetch_models/:id":           "channel.fetch_models",
	"POST /api/channel/fetch_models/:id":          "channel.fetch_models",
	"POST /api/token/":                            "token.create",
	"PUT /api/token/":                             "token.update",
	"DELETE /api/token/:id":                       "token.delete",
	"POST /api/stripe/webhook":                    "payment.stripe_webhook",
	"POST /api/charge/stripe_callback":            "payment.stripe_charge_callback",
}

func defaultAuditAction(method, route string) string {
	if action, ok := auditActions[method+" "+route]; ok {
		return action
	}
	resource := auditResource(route)
	switch method {
	case http.MethodGet:
		if !auditedGETs[route] {
			return resource + ".read"
		}
		return resource + ".action"
	case http.MethodPost:
		return resource + ".create"
	case http.MethodPut, http.MethodPatch:
		return resource + ".update"
	case http.MethodDelete:
		return resource + ".delete"
	}
	return resource + ".action"
}

// auditResource 取 /api 后的第一段作为资源类型，例如 /api/channel/:id → channel。
func auditResource(route string) string {
	parts := strings.Split(strings.Trim(route, "/"), "/")
	if len(parts) >= 2 && parts[0] == "api" {
		return strings.ReplaceAll(parts[1], "-", "_")
	}
	return "unknown"
}

// 只有这些字段会记录值；其余字段只记名字。
var auditValueFields = map[string]bool{
	"id": true, "ids": true, "name": true, "username": true, "display_name": true, "email": true,
	"status": true, "role": true, "action": true, "type": true, "group": true, "priority": true,
	"weight": true, "models": true, "quota": true, "quota_delta": true,
	"remain_quota": true, "unlimited_quota": true, "expired_time": true, "count": true, "status_only": true,
}

// 个别路由上额外记录值的字段。系统设置的 key 是设置项的名字（值在 value 里，不记录）。
var auditRouteValueFields = map[string]map[string]bool{
	"PUT /api/option/": {"key": true},
}

// 名字像凭据的字段任何时候都不记录值（白名单之外的第二道保险）。
var auditSensitiveField = regexp.MustCompile(`(?i)(pass|secret|token|code|challenge|proof|credential|cookie|session|signature|sig$|^key$|_key$|apikey|private)`)

const (
	auditBodyLimit     = 64 << 10
	auditMaxValueRunes = 200
	auditMaxListItems  = 20
)

// peekRequestFields 读出 JSON 请求体的顶层字段名和白名单字段的值，再把请求体原样还给 handler。
// 查询参数按同样的规则处理。非 JSON 的请求体（表单等）不读。
func peekRequestFields(c *gin.Context, routeKey string) (fields []string, values map[string]any) {
	values = map[string]any{}
	routeExtra := auditRouteValueFields[routeKey]
	allowed := func(name string) bool {
		if routeExtra[name] {
			return true
		}
		return auditValueFields[name] && !auditSensitiveField.MatchString(name)
	}
	for name, vals := range c.Request.URL.Query() {
		if allowed(name) && len(vals) > 0 {
			values[name] = truncateAuditValue(vals[0])
		}
	}

	// 前端的 fetch 常常不带 Content-Type（浏览器按 text/plain 发），所以写请求一律试着按 JSON 解析；
	// 只跳过文件上传。解析不了的（表单里的密码等）什么都不记。
	if c.Request.Body == nil || c.Request.Method == http.MethodGet ||
		strings.HasPrefix(strings.ToLower(c.GetHeader("Content-Type")), "multipart/") {
		return nil, values
	}
	head, err := io.ReadAll(io.LimitReader(c.Request.Body, auditBodyLimit+1))
	c.Request.Body = io.NopCloser(io.MultiReader(bytes.NewReader(head), c.Request.Body))
	if err != nil || len(head) > auditBodyLimit {
		return nil, values
	}
	var body map[string]any
	if json.Unmarshal(head, &body) != nil {
		return nil, values
	}
	for name, value := range body {
		fields = append(fields, name)
		if allowed(name) {
			values[name] = truncateAuditValue(value)
		}
	}
	sort.Strings(fields)
	return fields, values
}

func truncateAuditValue(v any) any {
	switch value := v.(type) {
	case string:
		if r := []rune(value); len(r) > auditMaxValueRunes {
			return string(r[:auditMaxValueRunes]) + "..."
		}
		return value
	case []any:
		if len(value) > auditMaxListItems {
			value = value[:auditMaxListItems]
		}
		out := make([]any, len(value))
		for i, item := range value {
			out[i] = truncateAuditValue(item)
		}
		return out
	case map[string]any:
		return "(object)"
	}
	return v
}

func auditString(v any) string {
	switch value := v.(type) {
	case string:
		return value
	case float64:
		return strconv.FormatFloat(value, 'f', -1, 64)
	}
	return ""
}

// auditResponseWriter 留下响应的前 64KB，用来判断业务上是否成功。
type auditResponseWriter struct {
	gin.ResponseWriter
	body *bytes.Buffer
}

func (w *auditResponseWriter) Write(b []byte) (int, error) {
	if remain := auditBodyLimit - w.body.Len(); remain > 0 {
		if len(b) <= remain {
			w.body.Write(b)
		} else {
			w.body.Write(b[:remain])
		}
	}
	return w.ResponseWriter.Write(b)
}

func (w *auditResponseWriter) WriteString(s string) (int, error) {
	return w.Write([]byte(s))
}

// responseOutcome 判断操作是否成功：本项目的接口失败时大多返回 200 + {"success": false}，
// 只看状态码会把失败记成成功（one-api 入侵后才发现这一点，攻击频次被掩盖）。
func responseOutcome(w *auditResponseWriter) (success bool, message string) {
	status := w.Status()
	var resp struct {
		Success *bool  `json:"success"`
		Message string `json:"message"`
	}
	if trimmed := bytes.TrimSpace(w.body.Bytes()); len(trimmed) > 0 && trimmed[0] == '{' && json.Unmarshal(trimmed, &resp) == nil && resp.Success != nil {
		return *resp.Success && status < 400, resp.Message
	}
	return status < 400, ""
}

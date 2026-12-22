// Package auditlog 保存一个请求内的审计事件，供 handler 补充语义（action、资源、操作者、结果）。
// 事件由 middleware.BehaviorAudit 在请求结束后写库（见 model.UserAuditLog）。
package auditlog

import "github.com/gin-gonic/gin"

const contextKey = "behavior_audit_event"

// Event 是一个请求的审计事件。字段为空时由中间件按路由推断。
type Event struct {
	Action       string
	ResourceType string
	ResourceId   string
	Detail       map[string]any
	Success      *bool
	ErrorMsg     string
	// 操作者。鉴权中间件设置的 id / username / role 优先；登录这类还没有登录态的请求由 handler 设置。
	ActorId   int
	ActorName string
	ActorRole int
	Skip      bool
}

// Begin 给这个请求建一个审计事件（中间件调用）。
func Begin(c *gin.Context) *Event {
	ev := &Event{Detail: map[string]any{}}
	c.Set(contextKey, ev)
	return ev
}

// Get 返回这个请求的审计事件；请求不需要审计时返回 nil。
func Get(c *gin.Context) *Event {
	v, ok := c.Get(contextKey)
	if !ok {
		return nil
	}
	ev, _ := v.(*Event)
	return ev
}

// SetAction 设置操作标识，例如 auth.login、user.update_quota。
func SetAction(c *gin.Context, action string) {
	if ev := Get(c); ev != nil {
		ev.Action = action
	}
}

// SetResource 设置被操作的对象。
func SetResource(c *gin.Context, resourceType string, resourceId string) {
	if ev := Get(c); ev != nil {
		ev.ResourceType, ev.ResourceId = resourceType, resourceId
	}
}

// AddDetail 记一条补充信息。只能放不含凭据的值（id、名称、状态、数额、变更了哪些字段等）。
func AddDetail(c *gin.Context, key string, value any) {
	if ev := Get(c); ev != nil {
		ev.Detail[key] = value
	}
}

// SetSuccess 明确这次操作的结果（不设置时按响应里的 success 字段和状态码判断）。
func SetSuccess(c *gin.Context, success bool) {
	if ev := Get(c); ev != nil {
		ev.Success = &success
	}
}

// SetActor 设置操作者：登录、找回密码这类请求在鉴权中间件之外确认了身份时调用。
func SetActor(c *gin.Context, id int, name string, role int) {
	if ev := Get(c); ev != nil {
		ev.ActorId, ev.ActorName, ev.ActorRole = id, name, role
	}
}

// Skip 这个请求不记审计。
func Skip(c *gin.Context) {
	if ev := Get(c); ev != nil {
		ev.Skip = true
	}
}

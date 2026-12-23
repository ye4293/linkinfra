package middleware

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/auditlog"
	"github.com/songquanpeng/one-api/common/logger"
	"github.com/songquanpeng/one-api/model"
	"gorm.io/gorm"
)

// consoleCredential 说明控制台请求是怎么带上登录信息的。
type consoleCredential int

const (
	consoleCredentialNone consoleCredential = iota
	consoleCredentialSession
	consoleCredentialAccessToken
	consoleCredentialPersonalAccessToken
)

const personalAccessTokenContextKey = "personal_access_token_auth"
const personalAccessTokenPasswordTagContextKey = "personal_access_token_password_tag"

func UsingPersonalAccessToken(c *gin.Context) bool {
	return c.GetBool(personalAccessTokenContextKey)
}

// RequirePrimaryCredential 保护签发密钥和管理登录凭证的入口。
func RequirePrimaryCredential(c *gin.Context) {
	if UsingPersonalAccessToken(c) {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
			"success": false,
			"code":    "primary_credential_required",
			"message": "This operation requires signing in to the console.",
		})
	}
}

func PersonalAccessTokenPasswordTag(c *gin.Context) string {
	return c.GetString(personalAccessTokenPasswordTagContextKey)
}

// resolveConsoleUser 找出控制台请求对应的用户，状态和角色都是库里当前的值。
//
// cookie 会话里也存着状态和角色，但那是登录时的值：账号之后可能在任何一个实例上被禁用、
// 删除或降级，这个进程的内存里不会有任何记录。所以会话里只用 id，其余每次读库。
//
// 请求带了登录信息但对应不到用户（access token 不存在，或者会话里的用户已经不在库里）时，
// user 为 nil 且 err 为 nil。
func resolveConsoleUser(c *gin.Context) (user *model.User, credential consoleCredential, err error) {
	session := sessions.Default(c)
	if session.Get("username") != nil && !hasPersonalTokenHeader(c) {
		id, _ := session.Get("id").(int)
		if id == 0 {
			return nil, consoleCredentialSession, nil
		}
		user, err = model.GetUserById(id, true)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, consoleCredentialSession, nil
		}
		if err != nil {
			return nil, consoleCredentialSession, err
		}
		issued, _ := session.Get("login_time").(int64)
		sid, _ := session.Get("sid").(string)
		tag, _ := session.Get(model.SessionKeyTokenTag).(string)
		now := time.Now().Unix()
		if sid == "" || tag != user.CredentialTag() || issued > now || now-issued >= 12*60*60 {
			return nil, consoleCredentialSession, nil
		}
		return user, consoleCredentialSession, nil
	}
	accessToken := c.Request.Header.Get("Authorization")
	if accessToken == "" {
		return nil, consoleCredentialNone, nil
	}
	if token := personalTokenHeader(c); token != "" {
		c.Header("Cache-Control", "private, no-store")
		c.Set(ctxKeyAuthMethod, consoleCredentialPersonalAccessToken.auditName())
		user, grant, err := model.ValidatePersonalAccessToken(token)
		if grant != nil {
			auditlog.SetActor(c, user.Id, user.Username, user.Role)
			auditlog.AddDetail(c, "personal_token_id", grant.Id)
			c.Set(personalTokenKey, grant)
			if grant.Expired() {
				return nil, consoleCredentialPersonalAccessToken, nil
			}
		}
		return user, consoleCredentialPersonalAccessToken, err
	}
	user = model.ValidateAccessToken(accessToken)
	if user == nil || user.Username == "" {
		return nil, consoleCredentialAccessToken, nil
	}
	return user, consoleCredentialAccessToken, nil
}

// clearConsoleSession 清掉 cookie 会话。必须在写响应之前调用，之后再设 cookie 不会发给客户端。
func clearConsoleSession(c *gin.Context) {
	session := sessions.Default(c)
	session.Clear()
	_ = session.Save()
}

func authHelper(c *gin.Context, minRole int) {
	user, credential, err := resolveConsoleUser(c)
	if err != nil {
		// 读库失败不等于没有登录：不清会话，让客户端重试。
		logger.Error(c.Request.Context(), "failed to load the user of this session: "+err.Error())
		c.JSON(http.StatusInternalServerError, gin.H{
			"success": false,
			"message": "Failed to verify the login status, please try again later",
		})
		c.Abort()
		return
	}
	if user == nil {
		message := "Not authorized for this operation, not logged in and no access token provided"
		if token := personalToken(c); token != nil && token.Expired() {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"success": false, "code": "token_expired", "message": "The access token has expired."})
			return
		}
		switch credential {
		case consoleCredentialAccessToken, consoleCredentialPersonalAccessToken:
			message = "Not authorized to perform this operation, access token is invalid"
		case consoleCredentialSession:
			message = "Not authorized for this operation, the login session is no longer valid"
			clearConsoleSession(c)
		}
		c.JSON(http.StatusUnauthorized, gin.H{
			"success": false,
			"message": message,
		})
		c.Abort()
		return
	}
	// 只放行可用的账号：被禁用的、已删除的（它们的 access token 还留在行上）都不能通过；
	// 子用户的主用户不可用时，子用户同样不能通过。
	usable, err := model.IsAccountUsable(user)
	if err != nil {
		logger.Error(c.Request.Context(), "failed to check the owner of this account: "+err.Error())
		c.JSON(http.StatusInternalServerError, gin.H{
			"success": false,
			"message": "Failed to verify the login status, please try again later",
		})
		c.Abort()
		return
	}
	if !usable {
		if credential == consoleCredentialSession {
			clearConsoleSession(c)
		}
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "User has been banned",
		})
		c.Abort()
		return
	}
	if user.Role < minRole {
		c.JSON(http.StatusUnauthorized, gin.H{
			"success": false,
			"message": "You do not have permission to perform this operation. Insufficient permissions.",
		})
		c.Abort()
		return
	}
	c.Set("username", user.Username)
	c.Set("role", user.Role)
	c.Set("id", user.Id)
	c.Set(ctxKeyAuthMethod, credential.auditName())
	c.Set(personalAccessTokenContextKey, credential == consoleCredentialPersonalAccessToken)
	c.Set(personalAccessTokenPasswordTagContextKey, user.PersonalAccessTokenPasswordTag())
	// 所属主用户的 id，主用户自己是 0（见 MainAccountOnly）。
	c.Set(ctxKeyParentId, user.ParentId)
	if !authorizeSensitiveRequest(c, user, credential) {
		return
	}
	// 部分个人接口（如充值记录）也由管理员复用。个人授权不能继承全站查询范围。
	if credential == consoleCredentialPersonalAccessToken && minRole == common.RoleCommonUser {
		c.Set("role", common.RoleCommonUser)
	}
	c.Next()
}

// ctxKeyAuthMethod 记录这次请求用的是哪种登录凭据（写进审计日志）。
const ctxKeyAuthMethod = "auth_method"

func (credential consoleCredential) auditName() string {
	switch credential {
	case consoleCredentialSession:
		return "session"
	case consoleCredentialAccessToken:
		return "access_token"
	case consoleCredentialPersonalAccessToken:
		return "personal_access_token"
	}
	return ""
}

// ctxKeyParentId 是 gin 上下文里存当前用户所属主用户 id 的 key。
const ctxKeyParentId = "parent_id"

// MainAccountOnly 只放行主用户，必须排在 UserAuth / AdminAuth / RootAuth 之后。
//
// 子用户的余额只来自主用户的划拨，所以充值、兑换码、邀请这些入口对子用户关闭；
// 子用户不能再管理子用户，也不能注销自己（要由主用户删除，余额才能回到主用户）。
func MainAccountOnly() func(c *gin.Context) {
	return func(c *gin.Context) {
		value, authenticated := c.Get(ctxKeyParentId)
		parentId, ok := value.(int)
		if !authenticated || !ok {
			// 没有经过登录鉴权就到了这里，是路由配置的错误：拒绝，而不是当成主用户放行。
			c.JSON(http.StatusUnauthorized, gin.H{
				"success": false,
				"message": "Not authorized for this operation, not logged in and no access token provided",
			})
			c.Abort()
			return
		}
		if parentId != 0 {
			c.JSON(http.StatusForbidden, gin.H{
				"success": false,
				"message": "This operation is not available to team member accounts.",
			})
			c.Abort()
			return
		}
		c.Next()
	}
}

func UserAuth() func(c *gin.Context) {
	return func(c *gin.Context) {
		authHelper(c, common.RoleCommonUser)
	}
}

func AdminAuth() func(c *gin.Context) {
	return func(c *gin.Context) {
		authHelper(c, common.RoleAdminUser)
	}
}

func RootAuth() func(c *gin.Context) {
	return func(c *gin.Context) {
		authHelper(c, common.RoleRootUser)
	}
}

// TryUserAuth 可选认证中间件：有认证信息就解析并设置 role/id，没有则跳过（不 abort）
// 用于公开端点需要根据角色返回不同数据的场景
//
// 与 authHelper 用同一套规则认人：状态和角色取库里当前的值，不可用的账号（自己不是启用状态，
// 或者是子用户而主用户不可用）按没有登录处理。
func TryUserAuth() func(c *gin.Context) {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		user, credential, err := resolveConsoleUser(c)
		usable := false
		if err == nil && user != nil {
			usable, err = model.IsAccountUsable(user)
		}
		switch {
		case err != nil:
			logger.Error(ctx, "TryUserAuth: failed to load the user: "+err.Error())
		case user == nil:
			if credential == consoleCredentialAccessToken || credential == consoleCredentialPersonalAccessToken {
				logger.Info(ctx, "TryUserAuth: token provided but validation failed")
			}
		case !usable:
			logger.Info(ctx, "TryUserAuth: account is not usable, treating the request as anonymous")
		default:
			if credential == consoleCredentialPersonalAccessToken && personalToken(c).Scopes != nil && !HasPersonalScope(c, "profile:read") {
				c.Next()
				return
			}
			if credential == consoleCredentialSession {
				logger.Info(ctx, "TryUserAuth: resolved from session, username="+user.Username)
			} else {
				logger.Info(ctx, "TryUserAuth: resolved from token, username="+user.Username)
			}
			role := user.Role
			if role >= common.RoleAdminUser {
				if credential == consoleCredentialPersonalAccessToken {
					role = common.RoleCommonUser
				} else {
					c.Header("Cache-Control", "private, no-store")
				}
			}
			c.Set("username", user.Username)
			c.Set("role", role)
			c.Set("id", user.Id)
			c.Set(ctxKeyParentId, user.ParentId)
		}
		c.Next()
	}
}

func TokenAuth() func(c *gin.Context) {
	return func(c *gin.Context) {
		// Claude API 从 x-api-key header 中获取 key
		// 支持 /v1/messages 路径
		if strings.HasPrefix(c.Request.URL.Path, "/v1/messages") {
			xApiKey := c.Request.Header.Get("x-api-key")
			if xApiKey != "" {
				c.Request.Header.Set("Authorization", "Bearer "+xApiKey)
			}
		}

		// Gemini API 从 query 参数或 x-goog-api-key header 中获取 key
		// 支持 v1beta、v1alpha、v1 等版本路径
		if strings.HasPrefix(c.Request.URL.Path, "/v1beta/models") ||
			strings.HasPrefix(c.Request.URL.Path, "/v1beta/openai/models") ||
			strings.HasPrefix(c.Request.URL.Path, "/v1alpha/models") ||
			strings.HasPrefix(c.Request.URL.Path, "/v1/models/") {
			skKey := c.Query("key")
			if skKey != "" {
				c.Request.Header.Set("Authorization", "Bearer "+skKey)
			}
			// 从 x-goog-api-key header 中获取 key
			xGoogKey := c.Request.Header.Get("x-goog-api-key")
			if xGoogKey != "" {
				c.Request.Header.Set("Authorization", "Bearer "+xGoogKey)
			}
		}

		// Flux API 从 x-key header 中获取 key
		// 支持 /flux/ 路径
		if strings.HasPrefix(c.Request.URL.Path, "/flux/") {
			xKey := c.Request.Header.Get("x-key")
			if xKey != "" {
				c.Request.Header.Set("Authorization", "Bearer "+xKey)
			}
		}
		key := c.Request.Header.Get("Authorization")
		parts := make([]string, 0)
		key = strings.TrimPrefix(key, "Bearer ")
		key = strings.TrimPrefix(key, "sk-")
		parts = strings.Split(key, "-")
		key = parts[0]
		token, err := model.ValidateUserToken(key)
		if err != nil {
			abortWithMessage(c, http.StatusUnauthorized, err.Error())
			return
		}
		userEnabled, err := model.CacheIsUserEnabled(token.UserId)
		if err != nil {
			abortWithMessage(c, http.StatusInternalServerError, err.Error())
			return
		}
		if !userEnabled {
			abortWithMessage(c, http.StatusForbidden, "User has been banned")
			return
		}
		c.Set("id", token.UserId)
		c.Set("token_id", token.Id)
		c.Set("token_name", token.Name)
		// 令牌的来源路由先放在 gin 上下文里，是否适用于本次请求由分发中间件决定。
		if !token.ProviderRouting.IsEmpty() {
			c.Set(tokenProviderRoutingKey, token.ProviderRouting)
			// 已有资源上的新操作也必须遵守显式选择，即使接口不经过 Distribute。
			if c.Request.Method == http.MethodPost && token.ProviderRouting.HasPublicSelectors() {
				c.Request = c.Request.WithContext(model.WithTokenProviderRouting(c.Request.Context(), token.ProviderRouting))
			}
		}
		if len(parts) > 1 {
			if model.IsAdmin(token.UserId) {
				c.Set("specific_channel_id", parts[1])
			} else {
				abortWithMessage(c, http.StatusForbidden, "Ordinary users do not support designated channels")
				return
			}
		}
		c.Next()
	}
}

func CryptCallbackAuth() func(c *gin.Context) {
	return func(c *gin.Context) {
		signature := c.Request.Header.Get("x-ca-signature")
		url := "https://" + c.Request.Host + c.Request.URL.String()
		err := model.VerifyCryptCallbackSignature(url, signature)
		if err != nil {
			logger.Error(c.Request.Context(), "crypt callback signature verification failed: "+err.Error())
			abortWithMessage(c, http.StatusUnauthorized, err.Error())
			return
		}
		c.Next()
	}
}

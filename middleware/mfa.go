package middleware

import (
	"net/http"
	"strings"

	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
	"github.com/songquanpeng/one-api/model"
)

const grantHeader = "X-MFA-Grant"

// 只在真正执行凭据变更或删除账号时确认。密码字段由 UpdateSelf 解码后单独判断。
func needsMFA(method, path string) bool {
	switch method + " " + path {
	case "PUT /api/user/personal-access-tokens/:id", "POST /api/user/personal-access-tokens", "GET /api/user/token", "GET /api/oauth/email/bind",
		"DELETE /api/user/self", "POST /api/user/mfa/disable", "POST /api/user/mfa/recovery-codes":
		return true
	}
	return false
}

func consoleMFASubject(ctx *gin.Context, user *model.User, credential consoleCredential) string {
	if credential == consoleCredentialSession {
		sid, _ := sessions.Default(ctx).Get("sid").(string)
		return user.MFASubject("cookie:" + sid)
	}
	if credential == consoleCredentialAccessToken {
		return user.MFASubject("bearer:" + ctx.GetHeader("X-MFA-Session"))
	}
	return ""
}

func authorizeSensitiveRequest(ctx *gin.Context, user *model.User, credential consoleCredential) bool {
	path := ctx.FullPath()
	security := strings.HasPrefix(path, "/api/user/mfa/")
	if credential == consoleCredentialPersonalAccessToken {
		return authorizePersonalToken(ctx, user.Role)
	}
	sensitive := needsMFA(ctx.Request.Method, path)
	if !sensitive && !security && !(path == "/api/user/self" && ctx.Request.Method == http.MethodPut) {
		return true
	}
	ctx.Header("Cache-Control", "private, no-store")
	ctx.Set("mfa_subject", consoleMFASubject(ctx, user, credential))
	ctx.Set("mfa_user", user)
	return !sensitive || RequireMFAIfEnabled(ctx)
}

// RequireMFAIfEnabled 只允许已确认未绑定的账号跳过二次验证。读库异常时拒绝操作。
func RequireMFAIfEnabled(ctx *gin.Context) bool {
	user, _ := ctx.Get("mfa_user")
	account, ok := user.(*model.User)
	if !ok {
		ctx.AbortWithStatus(http.StatusForbidden)
		return false
	}
	state, err := model.SecurityState(account.Id)
	if err != nil {
		ctx.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "Unable to verify account security."})
		return false
	}
	ctx.Set("mfa_enabled", state.Enabled())
	if !state.Enabled() {
		return true
	}
	if model.ProofExpiry("step-up", state.GrantSubject(ctx.GetString("mfa_subject")), ctx.GetHeader(grantHeader)) == 0 {
		ctx.AbortWithStatusJSON(http.StatusForbidden, gin.H{
			"success": false, "code": "mfa_required", "message": "Verify your authenticator to confirm this operation.",
		})
		return false
	}
	return true
}

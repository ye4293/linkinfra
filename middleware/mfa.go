package middleware

import (
	"net/http"
	"strings"

	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/model"
)

const grantHeader = "X-MFA-Grant"

func needsMFA(method, path string, roleRequired int) bool {
	if roleRequired >= common.RoleAdminUser {
		return true
	}
	switch path {
	case "/api/user/mfa/status", "/api/user/mfa/setup", "/api/user/mfa/verify":
		return false
	case "/api/user/token", "/api/oauth/email/bind", "/api/pay/get_qrcode":
		return true
	}
	return method != http.MethodGet || strings.HasPrefix(path, "/api/user/personal-access-tokens") ||
		strings.HasPrefix(path, "/api/sub-user/") || (strings.HasPrefix(path, "/api/token/") && path != "/api/token/sources")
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

func authorizeSensitiveRequest(ctx *gin.Context, user *model.User, roleRequired int, credential consoleCredential) bool {
	path := ctx.FullPath()
	sensitive := needsMFA(ctx.Request.Method, path, roleRequired)
	if !sensitive && !strings.HasPrefix(path, "/api/user/mfa/") {
		return true
	}
	ctx.Header("Cache-Control", "private, no-store")
	if credential == consoleCredentialPersonalAccessToken {
		RequirePrimaryCredential(ctx)
		return false
	}
	subject := consoleMFASubject(ctx, user, credential)
	if strings.HasPrefix(path, "/api/user/mfa/") {
		ctx.Set("mfa_subject", subject)
		ctx.Set("mfa_user", user)
	}
	if sensitive && !model.HasCurrentMFAGrant(user.Id, subject, ctx.GetHeader(grantHeader)) {
		ctx.AbortWithStatusJSON(http.StatusForbidden, gin.H{
			"success": false, "code": "mfa_required", "message": "Set up or verify your authenticator before this operation.",
		})
		return false
	}
	return true
}

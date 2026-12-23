package controller

import (
	"bytes"
	"encoding/base64"
	"errors"
	"image/png"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/pquerna/otp/totp"
	"github.com/songquanpeng/one-api/model"
)

func mfaFailure(ctx *gin.Context, err error) {
	switch {
	case errors.Is(err, model.ErrTooManyAttempts):
		ctx.JSON(http.StatusTooManyRequests, gin.H{"success": false, "message": "Too many attempts. Wait five minutes before trying again."})
	case errors.Is(err, model.ErrSecurityCheck):
		ctx.JSON(http.StatusForbidden, gin.H{"success": false, "message": "Verification failed. Check your credentials or use a new code."})
	default:
		ctx.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "Verification is temporarily unavailable."})
	}
}

func MFAStatus(ctx *gin.Context) {
	user := ctx.MustGet("mfa_user").(*model.User)
	state, err := model.SecurityState(user.Id)
	if err != nil {
		mfaFailure(ctx, err)
		return
	}
	subject := state.GrantSubject(ctx.GetString("mfa_subject"))
	expires := model.ProofExpiry("step-up", subject, ctx.GetHeader("X-MFA-Grant"))
	ctx.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{
		"recovery_count":      state.RecoveryCount(),
		"recovery_expires_at": state.RecoveryExpiry(user, ctx.GetHeader("X-MFA-Recovery")),
		"role":                user.Role, "enabled": state.Enabled(), "has_password": user.Password != "", "expires_at": expires,
	}})
}

func SetupMFA(ctx *gin.Context) {
	user := ctx.MustGet("mfa_user").(*model.User)
	var request model.MFAIdentity
	if ctx.ShouldBindJSON(&request) != nil {
		mfaFailure(ctx, model.ErrSecurityCheck)
		return
	}
	request.RecoveryProof = ctx.GetHeader("X-MFA-Recovery")
	key, err := totp.Generate(totp.GenerateOpts{Issuer: "LinkInfra", AccountName: user.Username})
	if err != nil {
		mfaFailure(ctx, err)
		return
	}
	sealed, ticket, err := model.StartEnrollment(user, ctx.GetString("mfa_subject"), ctx.GetHeader("X-MFA-Grant"), request, key.Secret())
	if err != nil {
		mfaFailure(ctx, err)
		return
	}
	image, err := key.Image(256, 256)
	if err != nil {
		mfaFailure(ctx, err)
		return
	}
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, image); err != nil {
		mfaFailure(ctx, err)
		return
	}
	ctx.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{
		"secret": key.Secret(), "qr": "data:image/png;base64," + base64.StdEncoding.EncodeToString(buffer.Bytes()),
		"sealed": sealed, "ticket": ticket,
	}})
}

func VerifyMFA(ctx *gin.Context) {
	user := ctx.MustGet("mfa_user").(*model.User)
	var request struct {
		Code   string `json:"code"`
		Ticket string `json:"ticket"`
		Sealed string `json:"sealed"`
	}
	if ctx.ShouldBindJSON(&request) != nil || len(request.Sealed) > 512 {
		mfaFailure(ctx, model.ErrSecurityCheck)
		return
	}
	subject := ctx.GetString("mfa_subject")
	result, err := model.VerifyMFA(user, subject, request.Code, request.Sealed, request.Ticket)
	if err != nil {
		mfaFailure(ctx, err)
		return
	}
	if result.Reauthenticate {
		clearLoginCookie(ctx)
	}
	ctx.JSON(http.StatusOK, gin.H{"success": true, "data": result})
}

func RotateMFARecoveryCodes(ctx *gin.Context) {
	var request model.MFAIdentity
	if ctx.ShouldBindJSON(&request) != nil {
		mfaFailure(ctx, model.ErrSecurityCheck)
		return
	}
	user := ctx.MustGet("mfa_user").(*model.User)
	codes, err := model.RotateRecoveryCodes(user, ctx.GetString("mfa_subject"), ctx.GetHeader("X-MFA-Grant"), request)
	if err != nil {
		mfaFailure(ctx, err)
		return
	}
	ctx.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"recovery_codes": codes}})
}

func LogoutEverywhere(ctx *gin.Context) {
	if _, err := model.RegenerateUserAccessToken(ctx.GetInt("id")); err != nil {
		ctx.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "Unable to revoke login sessions."})
		return
	}
	clearLoginCookie(ctx)
	ctx.JSON(http.StatusOK, gin.H{"success": true})
}

func CompleteMFALogin(ctx *gin.Context) {
	ctx.Header("Cache-Control", "no-store")
	var request struct {
		Challenge string `json:"challenge"`
		Code      string `json:"code"`
	}
	if ctx.ShouldBindJSON(&request) != nil {
		mfaFailure(ctx, model.ErrSecurityCheck)
		return
	}
	login, err := model.CompleteMFALogin(request.Challenge, request.Code)
	if err != nil {
		mfaFailure(ctx, err)
		return
	}
	finishLogin(login.User, ctx, login.RecoveryProof)
}

func DisableMFA(ctx *gin.Context) {
	var identity model.MFAIdentity
	if ctx.ShouldBindJSON(&identity) != nil {
		mfaFailure(ctx, model.ErrSecurityCheck)
		return
	}
	user := ctx.MustGet("mfa_user").(*model.User)
	if err := model.DisableMFA(user, ctx.GetString("mfa_subject"), ctx.GetHeader("X-MFA-Grant"), identity); err != nil {
		mfaFailure(ctx, err)
		return
	}
	clearLoginCookie(ctx)
	ctx.JSON(http.StatusOK, gin.H{"success": true})
}

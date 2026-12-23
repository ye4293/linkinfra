package controller

import (
	"fmt"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/logger"
	"github.com/songquanpeng/one-api/common/message"
	"github.com/songquanpeng/one-api/model"
)

// 邮件只发送短期验证码。重置时必须同时验证邮件码和已绑定的动态码。
var sendPasswordResetMail = message.SendEmail
var resetMailSlots = make(chan struct{}, 8)

func SendPasswordResetEmail(ctx *gin.Context) {
	ctx.Header("Cache-Control", "no-store")
	var request struct {
		Email string `json:"email"`
	}
	if ctx.ShouldBindJSON(&request) != nil || common.Validate.Var(request.Email, "required,email,max=50") != nil {
		ctx.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Enter a valid email address."})
		return
	}
	send := sendPasswordResetMail
	select {
	case resetMailSlots <- struct{}{}:
		common.SafeGoroutine(func() {
			defer func() { <-resetMailSlots }()
			token, err := model.IssuePasswordReset(request.Email)
			if err != nil {
				return
			}
			body := fmt.Sprintf("<p>Use this code to reset your LinkInfra password within 10 minutes:</p><p><strong>%s</strong></p><p>If you did not request this, ignore this email. Your password has not changed.</p>", token)
			if err := send("LinkInfra password reset", request.Email, body); err != nil {
				logger.SysError("password reset email delivery failed")
			}
		})
	default:
		ctx.JSON(http.StatusTooManyRequests, gin.H{"success": false, "message": "Please try again later."})
		return
	}
	ctx.JSON(http.StatusOK, gin.H{"success": true, "message": "If eligible, you will receive a password reset code."})
}

func ResetPassword(ctx *gin.Context) {
	ctx.Header("Cache-Control", "no-store")
	var request struct {
		Email    string `json:"email"`
		Token    string `json:"token"`
		Password string `json:"password"`
		Code     string `json:"code"`
	}
	var actor *model.User
	err := ctx.ShouldBindJSON(&request)
	if err == nil {
		actor, err = model.CompletePasswordReset(request.Email, request.Token, request.Password, request.Code)
	}
	if err != nil || actor == nil {
		ctx.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid or expired reset code, authenticator code or password."})
		return
	}
	ctx.Set("id", actor.Id)
	ctx.Set("username", actor.Username)
	ctx.Set("role", actor.Role)
	ctx.JSON(http.StatusOK, gin.H{"success": true, "message": "Password updated. Sign in again."})
}

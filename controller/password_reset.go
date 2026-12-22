package controller

import (
	"bytes"
	"context"
	"fmt"
	"html/template"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/auditlog"
	"github.com/songquanpeng/one-api/common/config"
	"github.com/songquanpeng/one-api/common/logger"
	"github.com/songquanpeng/one-api/common/message"
	"github.com/songquanpeng/one-api/model"
)

// 找回密码。
//
// 1. GET /api/reset_password?email= 给这个邮箱发一封带链接的邮件（见 model.PasswordResetLinkForEmail），
//    不修改任何数据。
// 2. 用户点开链接：GET /api/user/reset/confirm 显示设置新密码的表单（邮件安全网关会预取链接，GET 不能有副作用）；
//    POST 同一地址才修改密码，同时换掉 access token。

// sendPasswordResetMail 发信。测试里替换掉，不真的发邮件。
var sendPasswordResetMail = message.SendEmail

// SendPasswordResetEmail 不论邮箱有没有注册、能不能找回，都返回同样的成功响应；邮件在后台发送，
// 响应时间也不随之变化。否则这个接口可以用来探测某个邮箱是否注册过。
func SendPasswordResetEmail(c *gin.Context) {
	email := c.Query("email")
	if err := common.Validate.Var(email, "required,email"); err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "Invalid parameter",
		})
		return
	}
	if config.ServerAddress == "" {
		logger.SysError("password reset email not sent: ServerAddress is not configured")
	} else {
		go deliverPasswordResetEmail(context.WithoutCancel(c.Request.Context()), email)
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
}

var passwordResetMailTemplate = template.Must(template.New("mail").Parse(`<html><body style="font-family: Arial, sans-serif; color: #333;">
<h2>Hello,</h2>
<p>We received a request to reset the password of your {{.System}} account.</p>
<p><a href="{{.Link}}">Click here to set a new password</a>. The link expires in {{.Minutes}} minutes and can be used once.</p>
<p>If you did not request this, you can ignore this email; your password will not change.</p>
</body></html>`))

func deliverPasswordResetEmail(ctx context.Context, email string) {
	defer func() {
		if r := recover(); r != nil {
			logger.SysError(fmt.Sprintf("password reset email panic: %v", r))
		}
	}()
	link, err := model.PasswordResetLinkForEmail(email, config.ServerAddress, time.Now())
	if err != nil {
		logger.Error(ctx, "failed to prepare password reset link: "+err.Error())
		return
	}
	if link == "" {
		return
	}
	var content bytes.Buffer
	if err := passwordResetMailTemplate.Execute(&content, map[string]interface{}{
		"System":  config.SystemName,
		"Link":    template.URL(link),
		"Minutes": int(model.PasswordResetTokenTTL / time.Minute),
	}); err != nil {
		logger.Error(ctx, "failed to render password reset email: "+err.Error())
		return
	}
	if err := sendPasswordResetMail(fmt.Sprintf("%s password reset", config.SystemName), email, content.String()); err != nil {
		logger.Error(ctx, "failed to send password reset email: "+err.Error())
	}
}

var passwordResetPageTemplate = template.Must(template.New("page").Parse(`<!doctype html>
<html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.System}} password reset</title>
<style>body{font-family:Arial,sans-serif;max-width:420px;margin:60px auto;padding:0 16px;color:#333}
input{display:block;width:100%;box-sizing:border-box;margin:6px 0 14px;padding:8px}
button{padding:8px 16px}.error{color:#b00020}</style></head>
<body><h2>{{.System}} password reset</h2>
{{if .Message}}<p class="{{if .IsError}}error{{end}}">{{.Message}}</p>{{end}}
{{if .ShowForm}}<form method="post">
<label>New password (8-20 characters)<input type="password" name="password" minlength="8" maxlength="20" required autocomplete="new-password"></label>
<label>Confirm new password<input type="password" name="password2" minlength="8" maxlength="20" required autocomplete="new-password"></label>
<button type="submit">Set new password</button></form>{{end}}
{{if .LoginURL}}<p><a href="{{.LoginURL}}">Back to sign in</a></p>{{end}}
</body></html>`))

func renderPasswordResetPage(c *gin.Context, status int, showForm bool, isError bool, msg string) {
	loginURL := ""
	if !showForm && !isError && config.FrontendServerAddress != "" {
		loginURL = config.FrontendServerAddress
	}
	c.Header("Cache-Control", "no-store")
	c.Header("Referrer-Policy", "no-referrer") // 链接里有令牌，不能经 Referer 带给第三方
	c.Header("X-Frame-Options", "DENY")
	var page bytes.Buffer
	_ = passwordResetPageTemplate.Execute(&page, map[string]interface{}{
		"System": config.SystemName, "ShowForm": showForm, "IsError": isError, "Message": msg, "LoginURL": loginURL,
	})
	c.Data(status, "text/html; charset=utf-8", page.Bytes())
}

// ResetPasswordConfirmPage 显示设置新密码的表单，不修改任何数据。
func ResetPasswordConfirmPage(c *gin.Context) {
	err := model.CheckPasswordResetLink(c.Query("uid"), c.Query("exp"), c.Query("sig"), time.Now())
	if err != nil {
		renderPasswordResetPage(c, http.StatusBadRequest, false, true, model.ErrPasswordResetLinkInvalid.Error())
		return
	}
	renderPasswordResetPage(c, http.StatusOK, true, false, "")
}

// ResetPasswordConfirm 校验链接并设置新密码。
func ResetPasswordConfirm(c *gin.Context) {
	password := c.PostForm("password")
	auditlog.SetResource(c, "user", c.Query("uid"))
	if password != c.PostForm("password2") {
		renderPasswordResetPage(c, http.StatusBadRequest, true, true, "The two passwords do not match.")
		return
	}
	if err := common.Validate.Var(password, "min=8,max=20"); err != nil {
		renderPasswordResetPage(c, http.StatusBadRequest, true, true, "The password must be 8 to 20 characters long.")
		return
	}
	userId, err := model.ResetPasswordWithLink(c.Query("uid"), c.Query("exp"), c.Query("sig"), password, time.Now())
	if err != nil {
		if err != model.ErrPasswordResetLinkInvalid {
			logger.Error(c.Request.Context(), "password reset failed: "+err.Error())
		}
		renderPasswordResetPage(c, http.StatusBadRequest, false, true, model.ErrPasswordResetLinkInvalid.Error())
		return
	}
	if user, err := model.GetUserById(userId, false); err == nil {
		auditlog.SetActor(c, user.Id, user.Username, user.Role)
	}
	auditlog.SetSuccess(c, true)
	renderPasswordResetPage(c, http.StatusOK, false, false, "Your password has been updated. Sign in with the new password.")
}

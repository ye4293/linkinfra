package controller

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/songquanpeng/one-api/common/auditlog"
	"github.com/songquanpeng/one-api/common/logger"
	"github.com/songquanpeng/one-api/middleware"
	"github.com/songquanpeng/one-api/model"
	"gorm.io/gorm"
)

func ListPersonalAccessTokens(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	tokens, err := model.ListPersonalAccessTokens(c.GetInt("id"), middleware.PersonalAccessTokenPasswordTag(c))
	if err != nil {
		personalAccessTokenError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": tokens, "available_scopes": middleware.PersonalTokenScopes(c.GetInt("role")), "templates": middleware.PersonalTokenTemplates(c.GetInt("role"))})
}

type personalTokenRequest struct {
	Name          string          `json:"name"`
	Password      string          `json:"password"`
	Template      string          `json:"template"`
	Scopes        json.RawMessage `json:"scopes"`
	ExpiresInDays *int            `json:"expires_in_days"`
}

func CreatePersonalAccessToken(c *gin.Context) { savePersonalAccessToken(c, 0) }

func UpdatePersonalAccessToken(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid token ID."})
		return
	}
	savePersonalAccessToken(c, id)
}

func savePersonalAccessToken(c *gin.Context, id int) {
	c.Header("Cache-Control", "private, no-store")
	var request personalTokenRequest
	reject := func(message string) { c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": message}) }
	decoder := json.NewDecoder(c.Request.Body)
	decoder.DisallowUnknownFields()
	if decoder.Decode(&request) != nil || decoder.Decode(new(any)) != io.EOF {
		reject("Invalid request body.")
		return
	}
	name := strings.TrimSpace(request.Name)
	if name == "" || utf8.RuneCountInString(name) > 80 {
		reject("Enter a name with 1 to 80 characters.")
		return
	}
	role := c.GetInt("role")
	templates := middleware.PersonalTokenTemplates(role)
	var scopes []string
	days := 30
	switch {
	case request.Scopes != nil:
		if request.Template != "" || json.Unmarshal(request.Scopes, &scopes) != nil {
			reject("Invalid permissions.")
			return
		}
	case request.Template != "":
		scopes = templates[request.Template]
	case id == 0 && request.ExpiresInDays == nil:
		// 兼容旧版表单，只提交名称和身份验证。
		scopes = templates["personal"]
		days = 0
	}
	if !middleware.ValidPersonalScopes(role, scopes) {
		c.JSON(http.StatusForbidden, gin.H{"success": false, "code": "invalid_scopes", "message": "Select only permissions available to your account."})
		return
	}
	if request.ExpiresInDays != nil {
		if id != 0 {
			reject("Expiration cannot be changed.")
			return
		}
		days = *request.ExpiresInDays
	}
	if days != 0 && days != 30 && days != 90 && days != 180 {
		reject("Invalid expiration.")
		return
	}
	if !c.GetBool("mfa_enabled") {
		identity := model.MFAIdentity{Password: request.Password, LoginProof: c.GetHeader("X-Login-Proof")}
		if err := model.ConfirmUnenrolledIdentity(c.MustGet("mfa_user").(*model.User), identity); err != nil {
			mfaFailure(c, err)
			return
		}
	}
	userID, tag := c.GetInt("id"), middleware.PersonalAccessTokenPasswordTag(c)
	auditlog.AddDetail(c, "scopes", scopes)
	if id != 0 {
		token, err := model.UpdatePersonalAccessToken(userID, id, tag, name, scopes)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "Token not found or expired."})
			return
		}
		if err != nil {
			personalAccessTokenError(c, err)
			return
		}
		auditlog.SetResource(c, "personal_access_token", strconv.Itoa(id))
		c.JSON(http.StatusOK, gin.H{"success": true, "data": token})
		return
	}
	var expiresAt int64
	if days > 0 {
		expiresAt = time.Now().Add(time.Duration(days) * 24 * time.Hour).Unix()
	}
	token, secret, err := model.CreatePersonalAccessToken(userID, tag, name, scopes, expiresAt)
	if err != nil {
		personalAccessTokenError(c, err)
		return
	}
	auditlog.SetResource(c, "personal_access_token", strconv.Itoa(token.Id))
	auditlog.AddDetail(c, "expires_at", expiresAt)
	c.JSON(http.StatusOK, gin.H{"success": true, "data": struct {
		*model.PersonalAccessToken
		Token string `json:"token"`
	}{token, secret}})
}

func RevokePersonalAccessToken(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid token ID."})
		return
	}
	auditlog.SetResource(c, "personal_access_token", strconv.Itoa(id))
	if err := model.RevokePersonalAccessToken(c.GetInt("id"), id); err != nil {
		personalAccessTokenError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

func personalAccessTokenError(c *gin.Context, err error) {
	logger.Error(c.Request.Context(), "personal access token operation failed: "+err.Error())
	c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "Unable to manage personal access tokens. Please try again."})
}

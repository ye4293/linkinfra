package controller

import (
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/songquanpeng/one-api/common/logger"
	"github.com/songquanpeng/one-api/middleware"
	"github.com/songquanpeng/one-api/model"
)

func ListPersonalAccessTokens(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	tokens, err := model.ListPersonalAccessTokens(c.GetInt("id"), middleware.PersonalAccessTokenPasswordTag(c))
	if err != nil {
		personalAccessTokenError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": tokens})
}

func CreatePersonalAccessToken(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	var request struct {
		Name     string `json:"name"`
		Password string `json:"password"`
	}
	if err := c.ShouldBindJSON(&request); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid request body."})
		return
	}
	name := strings.TrimSpace(request.Name)
	if name == "" || utf8.RuneCountInString(name) > 80 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Enter a name with 1 to 80 characters."})
		return
	}
	if !c.GetBool("mfa_enabled") {
		identity := model.MFAIdentity{Password: request.Password, LoginProof: c.GetHeader("X-Login-Proof")}
		user := c.MustGet("mfa_user").(*model.User)
		if err := model.ConfirmUnenrolledIdentity(user, identity); err != nil {
			mfaFailure(c, err)
			return
		}
	}
	token, secret, err := model.CreatePersonalAccessToken(c.GetInt("id"), middleware.PersonalAccessTokenPasswordTag(c), name)
	if err != nil {
		personalAccessTokenError(c, err)
		return
	}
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

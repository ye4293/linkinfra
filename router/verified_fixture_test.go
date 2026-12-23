package router

import (
	"strings"
	"testing"

	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
	"github.com/songquanpeng/one-api/common/config"
	"github.com/songquanpeng/one-api/model"
	"github.com/stretchr/testify/require"
)

func setSecurityKeys(t *testing.T) {
	sessionKey, encryptionKey := config.SessionSecret, config.MFAEncryptionKey
	config.SessionSecret = strings.Repeat("test-key", 6)
	config.MFAEncryptionKey = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
	t.Cleanup(func() { config.SessionSecret, config.MFAEncryptionKey = sessionKey, encryptionKey })
}

func verifiedTestIdentity(t *testing.T) gin.HandlerFunc {
	setSecurityKeys(t)
	require.NoError(t, model.DB.AutoMigrate(&model.AccountSecurity{}))
	return func(ctx *gin.Context) {
		if !strings.HasPrefix(ctx.Request.URL.Path, "/api/") && ctx.FullPath() != "/test/whoami" {
			return
		}
		var user *model.User
		session := sessions.Default(ctx)
		binding := "bearer:"
		if id, ok := session.Get("id").(int); ok {
			sid, _ := session.Get("sid").(string)
			binding = "cookie:" + sid
			user, _ = model.GetUserById(id, true)
		} else if auth := ctx.GetHeader("Authorization"); auth != "" {
			user = model.ValidateAccessToken(auth)
		}
		if user != nil {
			state := model.AccountSecurity{UserID: user.Id, EncryptedSeed: "test-only"}
			if err := model.DB.FirstOrCreate(&state, "user_id = ?", user.Id).Error; err != nil {
				ctx.AbortWithStatus(500)
				return
			}
			grant, err := model.SignSecurityProof("step-up", state.GrantSubject(user.MFASubject(binding)))
			if err != nil {
				ctx.AbortWithStatus(500)
				return
			}
			ctx.Request.Header.Set("X-MFA-Grant", grant)
		}
	}
}

package controller

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/pquerna/otp/totp"
	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/config"
	"github.com/songquanpeng/one-api/model"
	"github.com/stretchr/testify/require"
)

type resetMail struct{ to, content string }

func TestPasswordResetMailAndAuthenticator(t *testing.T) {
	db := setupTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.AccountSecurity{}))
	oldSend, session, key := sendPasswordResetMail, config.SessionSecret, config.MFAEncryptionKey
	config.SessionSecret = strings.Repeat("test-key", 6)
	config.MFAEncryptionKey = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
	t.Cleanup(func() {
		sendPasswordResetMail, config.SessionSecret, config.MFAEncryptionKey = oldSend, session, key
	})
	hash, err := common.Password2Hash("old-password-1")
	require.NoError(t, err)
	user := model.User{Id: 5, Username: "owner", Email: "owner@example.com", Password: hash, Status: common.UserStatusEnabled, AccessToken: "old-access-token", AffCode: "aff5"}
	require.NoError(t, db.Create(&user).Error)
	inbox := make(chan resetMail, 4)
	sendPasswordResetMail = func(subject, to, content string) error {
		inbox <- resetMail{to, content}
		return nil
	}
	r := gin.New()
	r.POST("/api/reset_password", SendPasswordResetEmail)
	r.POST("/api/user/reset", ResetPassword)
	post := func(path string, fields map[string]string) *httptest.ResponseRecorder {
		t.Helper()
		body, err := json.Marshal(fields)
		require.NoError(t, err)
		resp := httptest.NewRecorder()
		r.ServeHTTP(resp, httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body)))
		require.Eventually(t, func() bool { return len(resetMailSlots) == 0 }, 3*time.Second, time.Millisecond)
		return resp
	}
	request := func(email string) string {
		t.Helper()
		resp := post("/api/reset_password", map[string]string{"email": email})
		require.Equal(t, http.StatusOK, resp.Code)
		return resp.Body.String()
	}
	// 未注册或尚未绑定的账号得到相同提示，不会收到可用于重置的凭据。
	ack := request("unregistered@example.com")
	require.Equal(t, ack, request(user.Email))
	require.Empty(t, inbox)

	device, err := totp.Generate(totp.GenerateOpts{Issuer: "LinkInfra", AccountName: user.Username})
	require.NoError(t, err)
	otp := func(offset time.Duration) string {
		code, err := totp.GenerateCode(device.Secret(), time.Now().Add(offset))
		require.NoError(t, err)
		return code
	}
	subject := user.MFASubject("test")
	sealed, ticket, err := model.StartEnrollment(&user, subject, "", model.MFAIdentity{Password: "old-password-1"}, device.Secret())
	require.NoError(t, err)
	_, err = model.VerifyMFA(&user, subject, otp(0), sealed, ticket)
	require.NoError(t, err)
	require.Equal(t, ack, request(user.Email))
	require.Len(t, inbox, 1)
	mail := <-inbox
	require.Equal(t, user.Email, mail.to)
	token := regexp.MustCompile("[a-f0-9]{32}").FindString(mail.content)
	require.NotEmpty(t, token)
	require.NotContains(t, ack, token)
	require.NotContains(t, mail.content, "reset/confirm")
	require.Equal(t, ack, request(user.Email))
	require.Empty(t, inbox)

	body := map[string]string{"email": user.Email, "token": token, "password": "replacement-1"}
	require.Equal(t, http.StatusBadRequest, post("/api/user/reset", body).Code)
	body["code"] = otp(30 * time.Second)
	body["token"] = strings.Repeat("0", 32)
	require.Equal(t, http.StatusBadRequest, post("/api/user/reset", body).Code)
	body["token"] = token
	require.NoError(t, db.Model(&user).Update("status", common.UserStatusDisabled).Error)
	require.Equal(t, http.StatusBadRequest, post("/api/user/reset", body).Code)
	require.NoError(t, db.Model(&user).Update("status", common.UserStatusEnabled).Error)
	var row model.User
	require.NoError(t, db.First(&row, user.Id).Error)
	require.Equal(t, hash, row.Password)
	resp := post("/api/user/reset", body)
	require.Equal(t, http.StatusOK, resp.Code)
	require.NotContains(t, resp.Body.String(), body["password"])
	require.Equal(t, http.StatusBadRequest, post("/api/user/reset", body).Code)
	require.NoError(t, db.First(&row, user.Id).Error)
	require.True(t, common.ValidatePasswordAndHash(body["password"], row.Password))
	require.NotEqual(t, user.AccessToken, row.AccessToken)
}

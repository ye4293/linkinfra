package controller

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/config"
	"github.com/songquanpeng/one-api/model"
)

type resetMail struct{ to, content string }

// setupPasswordResetTest 建一个邮箱为 owner@example.com 的用户，替换发信函数，返回收件箱和 router。
func setupPasswordResetTest(t *testing.T) (chan resetMail, *gin.Engine, model.User) {
	t.Helper()
	db := setupTestDB(t)
	hash, err := common.Password2Hash("old-password-1")
	if err != nil {
		t.Fatal(err)
	}
	user := model.User{Id: 5, Username: "owner", Email: "owner@example.com", Password: hash, Status: common.UserStatusEnabled, AccessToken: "old-access-token", AffCode: "aff5"}
	if err := db.Create(&user).Error; err != nil {
		t.Fatalf("create user: %v", err)
	}

	inbox := make(chan resetMail, 4)
	oldSend, oldAddr := sendPasswordResetMail, config.ServerAddress
	sendPasswordResetMail = func(subject, to, content string) error {
		inbox <- resetMail{to: to, content: content}
		return nil
	}
	config.ServerAddress = "https://api.example.com"
	t.Cleanup(func() { sendPasswordResetMail, config.ServerAddress = oldSend, oldAddr })

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/api/reset_password", SendPasswordResetEmail)
	r.GET("/api/user/reset/confirm", ResetPasswordConfirmPage)
	r.POST("/api/user/reset/confirm", ResetPasswordConfirm)
	return inbox, r, user
}

func serve(r *gin.Engine, req *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

var resetLinkPattern = regexp.MustCompile(`href="(https://api\.example\.com/api/user/reset/confirm\?[^"]+)"`)

// requestResetLink 请求找回密码并从邮件里取出链接的路径部分。
func requestResetLink(t *testing.T, inbox chan resetMail, r *gin.Engine, email string) string {
	t.Helper()
	w := serve(r, httptest.NewRequest(http.MethodGet, "/api/reset_password?email="+url.QueryEscape(email), nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"success":true`) {
		t.Fatalf("request reset: %d %s", w.Code, w.Body.String())
	}
	select {
	case mail := <-inbox:
		m := resetLinkPattern.FindStringSubmatch(strings.ReplaceAll(mail.content, "&amp;", "&"))
		if m == nil {
			t.Fatalf("no link in mail: %s", mail.content)
		}
		return strings.TrimPrefix(m[1], "https://api.example.com")
	case <-time.After(2 * time.Second):
		t.Fatal("no reset mail sent")
	}
	return ""
}

func postNewPassword(r *gin.Engine, link, password, password2 string) *httptest.ResponseRecorder {
	form := url.Values{"password": {password}, "password2": {password2}}
	req := httptest.NewRequest(http.MethodPost, link, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return serve(r, req)
}

func loadResetUser(t *testing.T) model.User {
	t.Helper()
	var u model.User
	if err := model.DB.First(&u, 5).Error; err != nil {
		t.Fatal(err)
	}
	return u
}

// 请求找回密码本身不改密码；只有点开链接、提交新密码之后才改，同时换掉 access token。
func TestPasswordResetRequiresLinkFromMailbox(t *testing.T) {
	inbox, r, before := setupPasswordResetTest(t)

	link := requestResetLink(t, inbox, r, "owner@example.com")
	if after := loadResetUser(t); after.Password != before.Password || after.AccessToken != before.AccessToken {
		t.Fatal("requesting a reset must not change the password or access token")
	}

	// 打开链接（邮件网关预取也是这一步）只显示表单。
	if w := serve(r, httptest.NewRequest(http.MethodGet, link, nil)); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "<form") {
		t.Fatalf("confirm page: %d %s", w.Code, w.Body.String())
	}
	if after := loadResetUser(t); after.Password != before.Password {
		t.Fatal("opening the link must not change the password")
	}

	if w := postNewPassword(r, link, "brand-new-pass", "different-pass"); w.Code != http.StatusBadRequest {
		t.Fatalf("mismatched passwords: %d", w.Code)
	}
	if w := postNewPassword(r, link, "brand-new-pass", "brand-new-pass"); w.Code != http.StatusOK {
		t.Fatalf("set password: %d %s", w.Code, w.Body.String())
	}
	after := loadResetUser(t)
	if !common.ValidatePasswordAndHash("brand-new-pass", after.Password) {
		t.Fatal("password was not updated")
	}
	if after.AccessToken == before.AccessToken || after.AccessToken == "" {
		t.Fatal("access token must be rotated after a password reset")
	}

	// 同一条链接不能再用。
	if w := postNewPassword(r, link, "third-password", "third-password"); w.Code != http.StatusBadRequest {
		t.Fatalf("reused link: %d", w.Code)
	}
	if !common.ValidatePasswordAndHash("brand-new-pass", loadResetUser(t).Password) {
		t.Fatal("reused link changed the password")
	}
}

// 注册过和没注册过的邮箱，响应完全相同。
func TestPasswordResetResponseDoesNotRevealRegistration(t *testing.T) {
	inbox, r, _ := setupPasswordResetTest(t)

	known := serve(r, httptest.NewRequest(http.MethodGet, "/api/reset_password?email=owner@example.com", nil))
	unknown := serve(r, httptest.NewRequest(http.MethodGet, "/api/reset_password?email=nobody@example.com", nil))
	if known.Code != unknown.Code || known.Body.String() != unknown.Body.String() {
		t.Fatalf("responses differ: %q vs %q", known.Body.String(), unknown.Body.String())
	}
	<-inbox // 注册过的邮箱收到一封
	select {
	case mail := <-inbox:
		t.Fatalf("unregistered email received a mail: %+v", mail)
	case <-time.After(200 * time.Millisecond):
	}
}

// 改过的、过期的链接一律无效。
func TestPasswordResetRejectsTamperedOrExpiredLink(t *testing.T) {
	inbox, r, before := setupPasswordResetTest(t)
	link := requestResetLink(t, inbox, r, "owner@example.com")
	u, _ := url.Parse(link)

	tampered := []func(url.Values){
		func(q url.Values) { q.Set("uid", "6") },
		func(q url.Values) { q.Set("sig", strings.Repeat("0", 64)) },
		func(q url.Values) { q.Set("exp", "9999999999") },
		func(q url.Values) { q.Del("sig") },
	}
	for i, mutate := range tampered {
		q := u.Query()
		mutate(q)
		if w := postNewPassword(r, u.Path+"?"+q.Encode(), "brand-new-pass", "brand-new-pass"); w.Code != http.StatusBadRequest {
			t.Fatalf("tampered link %d accepted: %d", i, w.Code)
		}
	}
	if err := model.CheckPasswordResetLink(u.Query().Get("uid"), u.Query().Get("exp"), u.Query().Get("sig"), time.Now().Add(model.PasswordResetTokenTTL+time.Second)); err == nil {
		t.Fatal("expired link accepted")
	}
	if loadResetUser(t).Password != before.Password {
		t.Fatal("password changed by an invalid link")
	}
}

// 账号被禁用后，之前发出的链接不能再用。
func TestPasswordResetLinkStopsWorkingForDisabledAccount(t *testing.T) {
	inbox, r, _ := setupPasswordResetTest(t)
	link := requestResetLink(t, inbox, r, "owner@example.com")
	if err := model.DB.Model(&model.User{}).Where("id = ?", 5).Update("status", common.UserStatusDisabled).Error; err != nil {
		t.Fatal(err)
	}
	if w := postNewPassword(r, link, "brand-new-pass", "brand-new-pass"); w.Code != http.StatusBadRequest {
		t.Fatalf("disabled account: %d", w.Code)
	}
}

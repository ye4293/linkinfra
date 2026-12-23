package router

import (
	"testing"

	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/model"
	"github.com/stretchr/testify/require"
)

// 改密码必须带上正确的当前密码；改完之后换掉 access token，之前的 token 和其他会话都失效。
//
// 原来只要有 access token（或一个已登录的会话）就能直接把密码改掉：token 泄露一次，
// 对方就能把账号据为己有，受害者改回密码也踢不掉它。
func TestSelfPasswordChangeRequiresCurrentPasswordAndRotatesToken(t *testing.T) {
	env := newConsoleEnv(t)
	user := env.addUser("pw-user", common.RoleCommonUser)
	client := env.as(user)

	missing := client.call("PUT", "/api/user/self", map[string]string{"password": "new-password-1"})
	require.False(t, missing.Success, missing.Raw)
	wrong := client.call("PUT", "/api/user/self", map[string]string{"password": "new-password-1", "original_password": "not-my-password"})
	require.False(t, wrong.Success, wrong.Raw)
	require.Equal(t, model.ErrCurrentPasswordIncorrect.Error(), wrong.Message)
	require.True(t, common.ValidatePasswordAndHash(consolePassword, env.reload(user.Id).Password), "密码不能被改掉")

	// 另一个之前登录的会话（例如被盗的 cookie）。
	otherSession := env.browser()
	require.True(t, otherSession.login(user.Username).Success)

	ok := client.call("PUT", "/api/user/self", map[string]string{"password": "new-password-1", "original_password": consolePassword})
	require.True(t, ok.Success, ok.Raw)
	require.NotContains(t, ok.Raw, "access_token")
	row := env.reload(user.Id)
	require.True(t, common.ValidatePasswordAndHash("new-password-1", row.Password))
	require.NotEqual(t, user.AccessToken, row.AccessToken)
	require.NotContains(t, ok.Raw, row.AccessToken)

	require.False(t, env.as(user).get("/api/user/self").Success, "旧 token 失效")
	require.True(t, env.withToken("Bearer "+row.AccessToken).get("/api/user/self").Success)
	require.False(t, otherSession.get("/api/user/self").Success, "其他会话失效")
}

// 用 cookie 会话改密码：当前会话也应失效。
func TestSelfPasswordChangeRevokesCurrentSession(t *testing.T) {
	env := newConsoleEnv(t)
	user := env.addUser("pw-session", common.RoleCommonUser)
	browser := env.browser()
	require.True(t, browser.login(user.Username).Success)

	ok := browser.call("PUT", "/api/user/self", map[string]string{"password": "new-password-2", "original_password": consolePassword})
	require.True(t, ok.Success, ok.Raw)
	require.Equal(t, 401, browser.get("/api/user/self").Status)
}

// GitHub / Google 登录建的账号没有密码，不能在个人设置里直接设置。
func TestSelfPasswordChangeRefusesAccountWithoutPassword(t *testing.T) {
	env := newConsoleEnv(t)
	user := env.addUser("pw-oauth", common.RoleCommonUser, func(u *model.User) { u.Password = "" })

	result := env.as(user).call("PUT", "/api/user/self", map[string]string{"password": "new-password-3", "original_password": ""})
	require.False(t, result.Success, result.Raw)
	require.Equal(t, model.ErrNoPasswordSet.Error(), result.Message)
	require.Empty(t, env.reload(user.Id).Password)
}

// 只改显示名不需要当前密码，也不换 token。
func TestSelfProfileUpdateWithoutPasswordKeepsToken(t *testing.T) {
	env := newConsoleEnv(t)
	user := env.addUser("pw-name", common.RoleCommonUser)

	result := env.as(user).call("PUT", "/api/user/self", map[string]string{"display_name": "Renamed"})
	require.True(t, result.Success, result.Raw)
	row := env.reload(user.Id)
	require.Equal(t, "Renamed", row.DisplayName)
	require.Equal(t, user.AccessToken, row.AccessToken)
}

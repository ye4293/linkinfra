package router

import (
	"fmt"
	"strings"
	"testing"

	"github.com/songquanpeng/one-api/common"
	"github.com/stretchr/testify/require"
)

// 管理员查用户的接口不能带出任何人的 access token。
//
// access token 永久有效，拿到 root 的 token 就能直接通过 RootAuth。原先只在调用方用个人访问令牌时
// 才清掉这个字段，管理员用 access token 或登录会话查用户列表，就能读到 root 的 token。
func TestAdminUserQueriesDoNotExposeAccessTokens(t *testing.T) {
	env := newConsoleEnv(t)
	root := env.addUser("leak-root", common.RoleRootUser)
	admin := env.addUser("leak-admin", common.RoleAdminUser)
	member := env.addUser("leak-member", common.RoleCommonUser)

	adminBrowser := env.browser()
	require.True(t, adminBrowser.login(admin.Username).Success)
	rootBrowser := env.browser()
	require.True(t, rootBrowser.login(root.Username).Success)

	callers := map[string]*consoleClient{
		"admin access token": env.as(admin),
		"admin session":      adminBrowser,
		"root access token":  env.as(root),
		"root session":       rootBrowser,
	}
	paths := []string{
		"/api/user/?p=0",
		"/api/user/search?keyword=leak",
		fmt.Sprintf("/api/user/%d", member.Id),
	}
	secrets := []string{root.AccessToken, admin.AccessToken, member.AccessToken}

	for name, client := range callers {
		for _, path := range paths {
			result := client.get(path)
			require.True(t, result.Success, "%s %s: %s", name, path, result.Raw)
			for _, secret := range secrets {
				require.False(t, strings.Contains(result.Raw, secret), "%s %s leaked %q: %s", name, path, secret, result.Raw)
			}
		}
	}

	// 用户自己的资料和登录响应照常带 token（前端登录后靠它调接口）。
	login := env.browser().login(member.Username)
	require.True(t, login.Success)
	require.Contains(t, login.Raw, member.AccessToken)
}

// 管理员不能通过更新接口把别人的 access token 设成自己知道的值（之后就能一直冒充对方）。
func TestAdminCannotSetAccessTokenThroughUpdate(t *testing.T) {
	env := newConsoleEnv(t)
	admin := env.addUser("set-admin", common.RoleAdminUser)
	member := env.addUser("set-member", common.RoleCommonUser)

	form := env.getUserAsAdmin(admin, member.Id)
	form["access_token"] = "chosen-by-admin"
	form["display_name"] = "renamed"
	result := env.putUser(admin, form)
	require.True(t, result.Success, result.Raw)

	row := env.reload(member.Id)
	require.Equal(t, "renamed", row.DisplayName)
	require.Equal(t, member.AccessToken, row.AccessToken, "access token 不能被管理员改写")
	require.False(t, env.withToken("chosen-by-admin").get("/api/user/self").Success)
}

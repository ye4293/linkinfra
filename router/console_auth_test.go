package router

import (
	"net/http"
	"testing"

	"github.com/songquanpeng/one-api/common"
	"github.com/stretchr/testify/require"
)

// 控制台接口的鉴权按库里当前的状态和角色判断。
//
// 这些用例里“另一个实例上的操作”都用直接改库来模拟：线上是多个实例，
// 禁用、删除、降级可以发生在任何一个实例上，其他实例的内存里不会留下任何记录。

// 已删除的账号，access token 还留在这一行上，但不能再用它调控制台接口。
func TestConsoleAuthRejectsDeletedAccountToken(t *testing.T) {
	env := newConsoleEnv(t)
	user := env.addUser("gone", common.RoleCommonUser)
	client := env.as(user)
	require.True(t, client.get("/api/user/self").Success)

	env.setUserColumns(user.Id, map[string]interface{}{"status": common.UserStatusDeleted, "username": "deleted_gone"})

	result := client.get("/api/user/self")
	require.False(t, result.Success, result.Raw)
	require.Empty(t, result.Data, "已删除的账号不应该读到任何资料")

	// 禁用状态同样被拒（原有行为）。
	env.setUserColumns(user.Id, map[string]interface{}{"status": common.UserStatusDisabled})
	require.False(t, client.get("/api/user/self").Success)

	// 状态恢复后可以继续用。
	env.setUserColumns(user.Id, map[string]interface{}{"status": common.UserStatusEnabled})
	require.True(t, client.get("/api/user/self").Success)
}

// 状态不是“启用”的账号一律不能通过，包括库里出现的未知状态值。
func TestConsoleAuthAllowsOnlyEnabledStatus(t *testing.T) {
	env := newConsoleEnv(t)
	user := env.addUser("status", common.RoleCommonUser)
	client := env.as(user)
	for _, status := range []int{common.UserStatusDisabled, common.UserStatusDeleted, 0, 9} {
		env.setUserColumns(user.Id, map[string]interface{}{"status": status})
		require.False(t, client.get("/api/user/self").Success, "status=%d", status)
	}
}

// 在这个实例上禁用、在另一个实例上重新启用的用户，回到这个实例时可以正常使用。
func TestConsoleAuthFollowsReEnableFromAnotherInstance(t *testing.T) {
	env := newConsoleEnv(t)
	admin := env.addUser("boss", common.RoleAdminUser)
	user := env.addUser("toggle", common.RoleCommonUser)

	disabled := env.as(admin).call("POST", "/api/user/manage", map[string]string{"username": user.Username, "action": "disable"})
	require.True(t, disabled.Success, disabled.Raw)
	require.False(t, env.as(user).get("/api/user/self").Success)

	// 重新启用发生在另一个实例上。
	env.setUserColumns(user.Id, map[string]interface{}{"status": common.UserStatusEnabled})
	result := env.as(user).get("/api/user/self")
	require.True(t, result.Success, result.Raw)
}

// cookie 会话里存的是登录时的状态和角色；鉴权不能照用这份快照。
func TestConsoleAuthSessionUsesCurrentStatusAndRole(t *testing.T) {
	env := newConsoleEnv(t)
	admin := env.addUser("sess-admin", common.RoleAdminUser)
	user := env.addUser("sess-user", common.RoleCommonUser)

	adminBrowser := env.browser()
	require.True(t, adminBrowser.login(admin.Username).Success)
	require.True(t, adminBrowser.get("/api/user/search?keyword=sess").Success)

	userBrowser := env.browser()
	require.True(t, userBrowser.login(user.Username).Success)
	require.True(t, userBrowser.get("/api/user/self").Success)

	// 降级：旧会话不能再调管理员接口，普通接口照常。
	env.setUserColumns(admin.Id, map[string]interface{}{"role": common.RoleCommonUser})
	denied := adminBrowser.get("/api/user/search?keyword=sess")
	require.False(t, denied.Success, denied.Raw)
	require.Equal(t, http.StatusUnauthorized, denied.Status)
	require.True(t, adminBrowser.get("/api/user/self").Success)

	// 禁用：旧会话立即失效。
	env.setUserColumns(user.Id, map[string]interface{}{"status": common.UserStatusDisabled})
	require.False(t, userBrowser.get("/api/user/self").Success)
	// 会话的 cookie 随这次响应被清掉：账号恢复之后，旧会话也不能接着用，要重新登录。
	env.setUserColumns(user.Id, map[string]interface{}{"status": common.UserStatusEnabled})
	stale := userBrowser.get("/api/user/self")
	require.Equal(t, http.StatusUnauthorized, stale.Status, stale.Raw)
	require.True(t, userBrowser.login(user.Username).Success)
	require.True(t, userBrowser.get("/api/user/self").Success)

	// 删除：同上。
	env.setUserColumns(admin.Id, map[string]interface{}{"status": common.UserStatusDeleted})
	require.False(t, adminBrowser.get("/api/user/self").Success)
}

// 会话对应的用户已经不在库里（批量删除是物理删除）时，按未登录处理。
func TestConsoleAuthSessionOfMissingUser(t *testing.T) {
	env := newConsoleEnv(t)
	user := env.addUser("vanished", common.RoleCommonUser)
	browser := env.browser()
	require.True(t, browser.login(user.Username).Success)

	require.NoError(t, env.db.Exec("DELETE FROM users WHERE id = ?", user.Id).Error)
	result := browser.get("/api/user/self")
	require.False(t, result.Success, result.Raw)
	require.Equal(t, http.StatusUnauthorized, result.Status)
}

// 没有登录、access token 不存在：与原来一样返回 401。
func TestConsoleAuthRejectsMissingOrUnknownToken(t *testing.T) {
	env := newConsoleEnv(t)
	env.addUser("someone", common.RoleCommonUser)

	anonymous := env.withToken("").get("/api/user/self")
	require.Equal(t, http.StatusUnauthorized, anonymous.Status)
	require.False(t, anonymous.Success)

	unknown := env.withToken("Bearer no-such-token").get("/api/user/self")
	require.Equal(t, http.StatusUnauthorized, unknown.Status)
	require.False(t, unknown.Success)
}

// 角色不够的请求仍然是 401，管理员和超级管理员接口的门槛不变。
func TestConsoleAuthRoleThresholds(t *testing.T) {
	env := newConsoleEnv(t)
	user := env.addUser("r-user", common.RoleCommonUser)
	admin := env.addUser("r-admin", common.RoleAdminUser)
	root := env.addUser("r-root", common.RoleRootUser)

	require.Equal(t, http.StatusUnauthorized, env.as(user).get("/api/user/search?keyword=r-").Status)
	require.True(t, env.as(admin).get("/api/user/search?keyword=r-").Success)
	require.Equal(t, http.StatusUnauthorized, env.as(admin).get("/api/option/").Status)
	require.True(t, env.as(root).get("/api/option/").Success)
}

// 可选认证（公开接口按角色返回不同内容）用同一套规则认人：
// 不是启用状态的账号按没有登录处理，角色取库里当前的值。
func TestTryUserAuthUsesCurrentStatusAndRole(t *testing.T) {
	env := newConsoleEnv(t)
	admin := env.addUser("try-admin", common.RoleAdminUser)

	type identity struct {
		Id       int    `json:"id"`
		Role     int    `json:"role"`
		Username string `json:"username"`
	}
	whoami := func(client *consoleClient) identity {
		t.Helper()
		result := client.get("/test/whoami")
		require.Equal(t, http.StatusOK, result.Status, result.Raw)
		var who identity
		result.decode(t, &who)
		return who
	}

	browser := env.browser()
	require.True(t, browser.login(admin.Username).Success)
	clients := map[string]*consoleClient{"access token": env.as(admin), "会话": browser}
	for name, client := range clients {
		require.Equal(t, identity{Id: admin.Id, Role: common.RoleAdminUser, Username: admin.Username}, whoami(client), name)
	}
	require.Equal(t, identity{}, whoami(env.withToken("")))
	require.Equal(t, identity{}, whoami(env.withToken("Bearer no-such-token")))

	// 降级之后两种方式认出来的都是普通用户。
	env.setUserColumns(admin.Id, map[string]interface{}{"role": common.RoleCommonUser})
	for name, client := range clients {
		require.Equal(t, common.RoleCommonUser, whoami(client).Role, name)
	}

	// 被禁用、已删除：按没有登录处理，请求本身不被拦截。
	for _, status := range []int{common.UserStatusDisabled, common.UserStatusDeleted} {
		env.setUserColumns(admin.Id, map[string]interface{}{"role": common.RoleAdminUser, "status": status})
		for name, client := range clients {
			require.Equal(t, identity{}, whoami(client), "%s status=%d", name, status)
		}
	}
}

package router

import (
	"net/url"
	"strings"
	"testing"

	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/model"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// 这几个接口各自只改用户的一个字段（access token、邀请码、邮箱）。
// 它们读出用户之后、写回之前，余额如果被别的请求改了（扣费、充值、划拨），
// 写回不能把余额和用量改回读到的旧值。
func TestSelfServiceEndpointsDoNotWriteBackStaleBalance(t *testing.T) {
	const (
		initialQuota = int64(1000)
		spent        = int64(300)
	)
	cases := []struct {
		name string
		// prepare 返回要调用的路径；user 已经在库里。
		prepare func(t *testing.T, env *consoleEnv, user model.User) string
		// check 核对接口本身要改的那个字段。
		check func(t *testing.T, before, after model.User)
	}{
		{
			name:    "重新生成 access token",
			prepare: func(*testing.T, *consoleEnv, model.User) string { return "/api/user/token" },
			check: func(t *testing.T, before, after model.User) {
				require.NotEqual(t, before.AccessToken, after.AccessToken)
				require.Len(t, after.AccessToken, 32)
			},
		},
		{
			name: "取邀请码（还没有邀请码）",
			prepare: func(t *testing.T, env *consoleEnv, user model.User) string {
				env.setUserColumns(user.Id, map[string]interface{}{"aff_code": nil})
				return "/api/user/aff"
			},
			check: func(t *testing.T, _, after model.User) { require.NotEmpty(t, after.AffCode) },
		},
		{
			name: "读自己的资料（兜底生成邀请码）",
			prepare: func(t *testing.T, env *consoleEnv, user model.User) string {
				env.setUserColumns(user.Id, map[string]interface{}{"aff_code": nil})
				return "/api/user/self"
			},
			check: func(t *testing.T, _, after model.User) { require.NotEmpty(t, after.AffCode) },
		},
		{
			name: "绑定邮箱",
			prepare: func(t *testing.T, _ *consoleEnv, user model.User) string {
				email := user.Username + "@example.com"
				common.RegisterVerificationCodeWithKey(email, "246810", common.EmailVerificationPurpose)
				t.Cleanup(func() { common.DeleteKey(email, common.EmailVerificationPurpose) })
				return "/api/oauth/email/bind?email=" + url.QueryEscape(email) + "&code=246810"
			},
			check: func(t *testing.T, before, after model.User) {
				require.Equal(t, before.Username+"@example.com", after.Email)
			},
		},
	}

	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newConsoleEnv(t)
			user := env.addUser("row"+string(rune('a'+i)), common.RoleCommonUser, func(u *model.User) {
				u.Quota = initialQuota
				u.UsedQuota = 50
				u.RequestCount = 5
			})
			path := tc.prepare(t, env, user)
			before := env.reload(user.Id)

			fired := false
			env.beforeNextUserUpdate(func(conn *gorm.DB) {
				fired = true
				// 另一个请求的扣费：余额减少，已用额度和请求数增加。
				require.NoError(t, conn.Exec(
					"UPDATE users SET quota = quota - ?, used_quota = used_quota + ?, request_count = request_count + 1 WHERE id = ?",
					spent, spent, user.Id).Error)
			})
			result := env.as(user).get(path)
			require.True(t, result.Success, result.Raw)
			require.True(t, fired, "接口没有写 users 表，用例没有覆盖到写回")

			after := env.reload(user.Id)
			tc.check(t, before, after)
			require.Equal(t, initialQuota-spent, after.Quota, "余额被写回成了旧值")
			require.Equal(t, int64(50)+spent, after.UsedQuota, "已用额度被写回成了旧值")
			require.Equal(t, 6, after.RequestCount, "请求数被写回成了旧值")
			// 其余字段保持原样。
			require.Equal(t, before.Username, after.Username)
			require.Equal(t, before.Password, after.Password)
			require.Equal(t, before.Role, after.Role)
			require.Equal(t, before.Status, after.Status)
			require.Equal(t, before.Group, after.Group)
		})
	}
}

// 两个请求同时为一个还没有邀请码的用户生成邀请码时，后到的不覆盖先写入的，
// 两边返回的是同一个码。
func TestAffCodeIsNotOverwrittenByConcurrentRequest(t *testing.T) {
	env := newConsoleEnv(t)
	user := env.addUser("affrace", common.RoleCommonUser)
	env.setUserColumns(user.Id, map[string]interface{}{"aff_code": nil})

	env.beforeNextUserUpdate(func(conn *gorm.DB) {
		// 另一个请求先一步写入了邀请码。
		require.NoError(t, conn.Exec("UPDATE users SET aff_code = ? WHERE id = ?", "first1", user.Id).Error)
	})
	result := env.as(user).get("/api/user/aff")
	require.True(t, result.Success, result.Raw)
	var code string
	result.decode(t, &code)
	require.Equal(t, "first1", code)
	require.Equal(t, "first1", env.reload(user.Id).AffCode)
}

// 重新生成的 access token 立即可用，旧的立即失效。
func TestRegeneratedAccessTokenReplacesOldOne(t *testing.T) {
	env := newConsoleEnv(t)
	user := env.addUser("rotate", common.RoleCommonUser)

	result := env.as(user).get("/api/user/token")
	require.True(t, result.Success, result.Raw)
	var token string
	result.decode(t, &token)
	require.Equal(t, env.reload(user.Id).AccessToken, token)

	require.False(t, env.as(user).get("/api/user/self").Success, "旧的 access token 应当失效")
	require.True(t, env.withToken("Bearer "+token).get("/api/user/self").Success)
}

// 管理员启用、禁用、升降级、删除用户时只改状态或角色（删除还会改用户名），
// 不把读到的整行写回去：这期间用户的余额变化不能丢。
func TestManageUserDoesNotWriteBackStaleBalance(t *testing.T) {
	const (
		initialQuota = int64(1000)
		spent        = int64(300)
	)
	cases := []struct {
		action string
		// 目标用户的初始状态和角色
		status, role int
		check        func(t *testing.T, after model.User)
	}{
		{"disable", common.UserStatusEnabled, common.RoleCommonUser, func(t *testing.T, after model.User) {
			require.Equal(t, common.UserStatusDisabled, after.Status)
			require.Equal(t, common.RoleCommonUser, after.Role)
		}},
		{"enable", common.UserStatusDisabled, common.RoleCommonUser, func(t *testing.T, after model.User) {
			require.Equal(t, common.UserStatusEnabled, after.Status)
		}},
		{"promote", common.UserStatusEnabled, common.RoleCommonUser, func(t *testing.T, after model.User) {
			require.Equal(t, common.RoleAdminUser, after.Role)
			require.Equal(t, common.UserStatusEnabled, after.Status)
		}},
		{"demote", common.UserStatusEnabled, common.RoleAdminUser, func(t *testing.T, after model.User) {
			require.Equal(t, common.RoleCommonUser, after.Role)
			require.Equal(t, common.UserStatusEnabled, after.Status)
		}},
		{"delete", common.UserStatusEnabled, common.RoleCommonUser, func(t *testing.T, after model.User) {
			require.Equal(t, common.UserStatusDeleted, after.Status)
			require.True(t, strings.HasPrefix(after.Username, "deleted_"), after.Username)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.action, func(t *testing.T) {
			env := newConsoleEnv(t)
			root := env.addUser("root", common.RoleRootUser)
			target := env.addUser("target", tc.role, func(u *model.User) {
				u.Status = tc.status
				u.Quota = initialQuota
				u.UsedQuota = 50
				u.RequestCount = 5
				u.Email = "target@example.com"
			})
			before := env.reload(target.Id)

			fired := false
			env.beforeNextUserUpdate(func(conn *gorm.DB) {
				fired = true
				require.NoError(t, conn.Exec(
					"UPDATE users SET quota = quota - ?, used_quota = used_quota + ?, request_count = request_count + 1 WHERE id = ?",
					spent, spent, target.Id).Error)
			})
			result := env.as(root).call("POST", "/api/user/manage", map[string]string{"username": target.Username, "action": tc.action})
			require.True(t, result.Success, result.Raw)
			require.True(t, fired, "接口没有写 users 表")

			after := env.reload(target.Id)
			tc.check(t, after)
			require.Equal(t, initialQuota-spent, after.Quota, "余额被写回成了旧值")
			require.Equal(t, int64(50)+spent, after.UsedQuota)
			require.Equal(t, 6, after.RequestCount)
			require.Equal(t, before.Password, after.Password)
			require.Equal(t, before.AccessToken, after.AccessToken)
			require.Equal(t, before.Email, after.Email)
			require.Equal(t, before.Group, after.Group)
			// 响应里是改动之后的状态和角色。
			var data struct {
				Role   int `json:"role"`
				Status int `json:"status"`
			}
			result.decode(t, &data)
			require.Equal(t, after.Role, data.Role)
			require.Equal(t, after.Status, data.Status)
		})
	}
}

// 管理员接口原有的限制不变：不认识的操作什么也不改，不能动超级管理员，管理员不能提升别人。
func TestManageUserKeepsExistingRules(t *testing.T) {
	env := newConsoleEnv(t)
	root := env.addUser("root", common.RoleRootUser)
	admin := env.addUser("admin", common.RoleAdminUser)
	user := env.addUser("plain", common.RoleCommonUser, func(u *model.User) { u.Quota = 77 })
	manage := func(as model.User, username, action string) apiResult {
		return env.as(as).call("POST", "/api/user/manage", map[string]string{"username": username, "action": action})
	}

	before := env.reload(user.Id)
	unknown := manage(root, user.Username, "no-such-action")
	require.True(t, unknown.Success, unknown.Raw)
	require.Equal(t, before, env.reload(user.Id))

	require.False(t, manage(root, root.Username, "disable").Success)
	require.False(t, manage(root, root.Username, "delete").Success)
	require.False(t, manage(root, root.Username, "demote").Success)
	require.False(t, manage(admin, root.Username, "disable").Success)
	require.False(t, manage(admin, user.Username, "promote").Success)
	require.False(t, manage(root, user.Username, "demote").Success, "已经是普通用户")
	require.False(t, manage(root, admin.Username, "promote").Success, "已经是管理员")
	require.False(t, manage(root, "nobody", "disable").Success)
	require.Equal(t, common.UserStatusEnabled, env.reload(root.Id).Status)
	require.Equal(t, before, env.reload(user.Id))

	// 管理员可以禁用和启用普通用户。
	require.True(t, manage(admin, user.Username, "disable").Success)
	require.Equal(t, common.UserStatusDisabled, env.reload(user.Id).Status)
	require.True(t, manage(admin, user.Username, "enable").Success)
	require.Equal(t, common.UserStatusEnabled, env.reload(user.Id).Status)
}

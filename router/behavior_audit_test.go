package router

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/model"
	"github.com/stretchr/testify/require"
)

func auditRows(t *testing.T, env *consoleEnv, action string) []model.UserAuditLog {
	t.Helper()
	var rows []model.UserAuditLog
	require.NoError(t, env.db.Where("action = ?", action).Order("id").Find(&rows).Error)
	return rows
}

// 管理员改用户：记录是谁、对谁、改了哪些字段；密码和 access token 的值不出现在记录里。
func TestAuditRecordsAdminUpdateWithoutSecrets(t *testing.T) {
	env := newConsoleEnv(t, &model.UserAuditLog{})
	admin := env.addUser("audit-admin", common.RoleAdminUser)
	member := env.addUser("audit-member", common.RoleCommonUser)

	form := env.getUserAsAdmin(admin, member.Id)
	form["display_name"] = "Renamed by admin"
	form["password"] = "Secret-Pass-123"
	require.True(t, env.putUser(admin, form).Success)

	rows := auditRows(t, env, "user.update")
	require.Len(t, rows, 1)
	row := rows[0]
	require.Equal(t, admin.Id, row.UserId)
	require.Equal(t, "audit-admin", row.Username)
	require.Equal(t, common.RoleAdminUser, row.ActorRole)
	require.Equal(t, "access_token", row.AuthMethod)
	require.Equal(t, "user", row.ResourceType)
	require.Equal(t, fmt.Sprint(member.Id), row.ResourceId)
	require.True(t, row.Success)

	var detail struct {
		Fields []string       `json:"fields"`
		Values map[string]any `json:"values"`
	}
	require.NoError(t, json.Unmarshal([]byte(row.Detail), &detail))
	require.Contains(t, detail.Fields, "password")
	require.Contains(t, detail.Fields, "display_name")
	require.Equal(t, "Renamed by admin", detail.Values["display_name"])
	encoded, _ := json.Marshal(row)
	require.NotContains(t, string(encoded), "Secret-Pass-123")
	require.NotContains(t, string(encoded), admin.AccessToken)
}

// 登录失败也要留痕，并且按响应里的 success 判断（接口返回的是 200）；成功时操作者是登录的用户。
func TestAuditRecordsLoginOutcome(t *testing.T) {
	env := newConsoleEnv(t, &model.UserAuditLog{})
	user := env.addUser("audit-login", common.RoleCommonUser)

	failed := env.browser().call("POST", "/api/user/login", map[string]string{"username": user.Username, "password": "wrong-password"})
	require.False(t, failed.Success)
	require.True(t, env.browser().login(user.Username).Success)

	rows := auditRows(t, env, "auth.login")
	require.Len(t, rows, 2)
	require.False(t, rows[0].Success, "200 + success:false 是失败")
	require.Equal(t, 0, rows[0].UserId)
	require.Equal(t, user.Username, rows[0].Username, "记下尝试的用户名")
	require.NotEmpty(t, rows[0].ErrorMsg)
	require.NotContains(t, rows[0].Detail, "wrong-password")

	require.True(t, rows[1].Success)
	require.Equal(t, user.Id, rows[1].UserId)
}

// 渠道 key、系统设置的值都不能进审计记录；设置项的名字要记下。
func TestAuditNeverStoresChannelKeysOrOptionValues(t *testing.T) {
	env := newConsoleEnv(t, &model.UserAuditLog{}, &model.Channel{}, &model.Ability{}, &model.Option{})
	root := env.addUser("audit-root", common.RoleRootUser)
	client := env.as(root)

	client.call("POST", "/api/channel/", map[string]interface{}{
		"name": "audited", "type": 1, "key": "sk-live-channel-secret", "models": "gpt-4o", "group": "default",
	})
	client.call("PUT", "/api/option/", map[string]string{"key": "StripeEndpointSecret", "value": "whsec_super_secret"})

	var rows []model.UserAuditLog
	require.NoError(t, env.db.Find(&rows).Error)
	encoded, _ := json.Marshal(rows)
	require.NotContains(t, string(encoded), "sk-live-channel-secret")
	require.NotContains(t, string(encoded), "whsec_super_secret")

	option := auditRows(t, env, "option.update")
	require.Len(t, option, 1)
	require.Contains(t, option[0].Detail, `"key":"StripeEndpointSecret"`)
	require.Len(t, auditRows(t, env, "channel.create"), 1)
}

// 客户端带超长的请求头（X-Request-ID、User-Agent）不能让审计写入失败。
func TestAuditTruncatesClientSuppliedFields(t *testing.T) {
	env := newConsoleEnv(t, &model.UserAuditLog{})
	user := env.addUser("audit-long", common.RoleCommonUser)

	req, err := http.NewRequest("PUT", env.server.URL+"/api/user/self", strings.NewReader(`{"display_name":"x"}`))
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+user.AccessToken)
	req.Header.Set("X-Request-ID", strings.Repeat("r", 500))
	req.Header.Set("User-Agent", strings.Repeat("u", 2000))
	resp, err := env.server.Client().Do(req)
	require.NoError(t, err)
	resp.Body.Close()

	rows := auditRows(t, env, "user.update_self")
	require.Len(t, rows, 1)
	require.LessOrEqual(t, len(rows[0].RequestId), 64)
	require.LessOrEqual(t, len(rows[0].UserAgent), 255)
}

// 管理员看不到 root 的操作；root 能看到全部；普通用户只能看自己的。
func TestAuditVisibility(t *testing.T) {
	env := newConsoleEnv(t, &model.UserAuditLog{})
	root := env.addUser("vis-root", common.RoleRootUser)
	admin := env.addUser("vis-admin", common.RoleAdminUser)
	member := env.addUser("vis-member", common.RoleCommonUser)

	require.True(t, env.as(root).call("PUT", "/api/user/self", map[string]string{"display_name": "root"}).Success)
	require.True(t, env.as(admin).call("PUT", "/api/user/self", map[string]string{"display_name": "admin"}).Success)
	require.True(t, env.as(member).call("PUT", "/api/user/self", map[string]string{"display_name": "member"}).Success)

	type page struct {
		Items []model.UserAuditLog `json:"items"`
		Total int64                `json:"total"`
	}
	list := func(client *consoleClient, path string) page {
		result := client.get(path)
		require.True(t, result.Success, result.Raw)
		var p page
		result.decode(t, &p)
		return p
	}
	actors := func(p page) map[int]bool {
		ids := map[int]bool{}
		for _, item := range p.Items {
			ids[item.UserId] = true
		}
		return ids
	}

	adminView := actors(list(env.as(admin), "/api/audit/events?action=user.update_self"))
	require.False(t, adminView[root.Id], "管理员看不到 root 的操作")
	require.True(t, adminView[admin.Id] && adminView[member.Id])

	rootView := actors(list(env.as(root), "/api/audit/events?action=user.update_self"))
	require.True(t, rootView[root.Id] && rootView[admin.Id] && rootView[member.Id])

	selfView := actors(list(env.as(member), "/api/audit/events/self?user_id="+fmt.Sprint(root.Id)))
	require.Equal(t, map[int]bool{member.Id: true}, selfView, "只能看自己的，user_id 参数无效")

	require.False(t, env.as(member).get("/api/audit/events").Success, "普通用户不能查全部")
}

// 鉴权没通过的写请求同样留痕（尝试本身就是需要看到的）。
func TestAuditRecordsRejectedRequests(t *testing.T) {
	env := newConsoleEnv(t, &model.UserAuditLog{})
	env.addUser("rej-admin", common.RoleAdminUser)

	result := env.withToken("Bearer not-a-real-token").call("POST", "/api/user/manage", map[string]string{"username": "rej-admin", "action": "disable"})
	require.False(t, result.Success)
	rows := auditRows(t, env, "user.manage")
	require.Len(t, rows, 1)
	require.False(t, rows[0].Success)
	require.Equal(t, 0, rows[0].UserId)
}

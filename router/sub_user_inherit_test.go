package router

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/model"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// asMember 让 addUser 建出来的用户成为 parent 的子用户。
func asMember(parent model.User) func(*model.User) {
	return func(user *model.User) { user.ParentId = parent.Id }
}

// dropSubUserColumns 把库退回到主节点加列之前的样子（发布期间新版本实例先启动时看到的库）。
// 要在这个库上发生任何读写之前调用。
func dropSubUserColumns(t *testing.T, db *gorm.DB) {
	t.Helper()
	require.NoError(t, db.Migrator().DropColumn(&model.User{}, "parent_id"))
	require.NoError(t, db.Migrator().DropColumn(&model.User{}, "sub_user_seats"))
	require.NoError(t, db.Migrator().DropColumn(&model.GroupConfig{}, "sub_user_seats"))
	require.False(t, db.Migrator().HasColumn(&model.User{}, "parent_id"))
	require.False(t, db.Migrator().HasColumn(&model.GroupConfig{}, "sub_user_seats"))
}

// 主用户不可用时，子用户的控制台、登录和 API key 都不能用；主用户恢复后随之恢复。
func TestSubUserAccessFollowsParentStatus(t *testing.T) {
	env := newConsoleEnv(t)
	parent := env.addUser("owner", common.RoleCommonUser, func(u *model.User) { u.Group = "Scale" })
	member := env.addUser("member", common.RoleCommonUser, asMember(parent))
	stranger := env.addUser("solo", common.RoleCommonUser)
	memberKey := env.addToken(member, "memberkey0001")
	strangerKey := env.addToken(stranger, "strangerkey01")

	type relayResult struct {
		Id    int    `json:"id"`
		Group string `json:"group"`
	}
	relay := func(key string) (int, relayResult) {
		t.Helper()
		result := env.withToken(key).get("/test/relay")
		var data relayResult
		if result.Success {
			result.decode(t, &data)
		}
		return result.Status, data
	}

	browser := env.browser()
	require.True(t, browser.login(member.Username).Success)
	assertUsable := func(usable bool, note string) {
		t.Helper()
		require.Equal(t, usable, env.as(member).get("/api/user/self").Success, "控制台（access token）：%s", note)
		require.Equal(t, usable, env.browser().login(member.Username).Success, "登录：%s", note)
		status, data := relay(memberKey)
		if usable {
			require.Equal(t, http.StatusOK, status, "API key：%s", note)
			require.Equal(t, relayResult{Id: member.Id, Group: "Scale"}, data, "子用户按主用户的分组计价")
		} else {
			require.Equal(t, http.StatusForbidden, status, "API key：%s", note)
		}
		whoami := env.as(member).get("/test/whoami")
		var who struct {
			Id int `json:"id"`
		}
		whoami.decode(t, &who)
		require.Equal(t, usable, who.Id == member.Id, "可选认证：%s", note)
	}

	assertUsable(true, "初始状态")
	require.True(t, browser.get("/api/user/self").Success)

	for _, status := range []int{common.UserStatusDisabled, common.UserStatusDeleted} {
		env.setUserColumns(parent.Id, map[string]interface{}{"status": status})
		assertUsable(false, fmt.Sprintf("主用户 status=%d", status))
		require.False(t, browser.get("/api/user/self").Success, "已有的会话也不能用")
		// 别的用户不受影响。
		require.True(t, env.as(stranger).get("/api/user/self").Success)
		code, _ := relay(strangerKey)
		require.Equal(t, http.StatusOK, code)

		env.setUserColumns(parent.Id, map[string]interface{}{"status": common.UserStatusEnabled})
		assertUsable(true, "主用户恢复")
	}
	require.Equal(t, common.UserStatusEnabled, env.reload(member.Id).Status, "子用户自己的状态没有被改动")

	// 主用户的行不存在（只可能来自直接改库）。
	require.NoError(t, env.db.Exec("DELETE FROM users WHERE id = ?", parent.Id).Error)
	assertUsable(false, "主用户的行不存在")
}

// 子用户的请求按主用户的分组选渠：走真实的令牌鉴权和分发中间件。
// 这里故意让子用户自己行上的分组与主用户不同，确认用到的是主用户的。
func TestSubUserRequestsUseParentGroupChannels(t *testing.T) {
	env := newRoutingEnv(t)
	// 选渠用的环境只建了转发要用的表。子用户的归属只在表结构全部就绪之后才读（就绪之前库里不可能有
	// 子用户，见 model.SubUserSchemaReady），所以把另外两处也建上，并让就绪的探测立即重新进行。
	require.NoError(t, env.db.AutoMigrate(&model.GroupConfig{}, &model.SubUserTransfer{}))
	oldInterval := model.SubUserSchemaProbeInterval
	model.SubUserSchemaProbeInterval = 0
	t.Cleanup(func() { model.SubUserSchemaProbeInterval = oldInterval })
	require.True(t, model.SubUserSchemaReady())
	// env.user 在 routingGroup，这个分组下有渠道 1、3、5（各来源优先级最高的）；
	// "other-group" 下只有渠道 6。
	member := model.User{
		Username: "route-member", Role: common.RoleCommonUser, Status: common.UserStatusEnabled,
		AccessToken: "routing-member-access", Group: "other-group", ParentId: env.user.Id,
	}
	require.NoError(t, env.db.Omit("aff_code").Create(&member).Error)
	stranger := model.User{
		Username: "route-solo", Role: common.RoleCommonUser, Status: common.UserStatusEnabled,
		AccessToken: "routing-solo-access", AffCode: "route-solo", Group: "other-group",
	}
	require.NoError(t, env.db.Create(&stranger).Error)
	addKey := func(user model.User, key string) string {
		t.Helper()
		require.NoError(t, env.db.Create(&model.Token{UserId: user.Id, Key: key, Name: key, Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true}).Error)
		return "Bearer sk-" + key
	}

	memberKey := addKey(member, "routememberkey01")
	require.Equal(t, []int{1, 3, 5}, env.selections(memberKey, "/v1/chat/completions", chatBody), "子用户用的是主用户分组下的渠道")
	// 对照：同样在 other-group 的独立用户，用的是自己分组下的渠道。
	require.Equal(t, []int{6}, env.selections(addKey(stranger, "routesolokey0001"), "/v1/chat/completions", chatBody))

	// 主用户被禁用：子用户的请求被拒。
	require.NoError(t, env.db.Model(&model.User{}).Where("id = ?", env.user.Id).Update("status", common.UserStatusDisabled).Error)
	status, body := env.call("POST", "/v1/chat/completions", memberKey, chatBody)
	require.Equal(t, http.StatusForbidden, status, body)
}

// 读用户的接口不返回密码的哈希：自己的资料、管理员读单个用户、列表和搜索。
func TestUserReadsNeverReturnPasswordHash(t *testing.T) {
	env := newConsoleEnv(t)
	admin := env.addUser("pw-admin", common.RoleAdminUser)
	user := env.addUser("pw-user", common.RoleCommonUser)
	hash := env.reload(user.Id).Password
	require.NotEmpty(t, hash)

	for name, result := range map[string]apiResult{
		"自己的资料":    env.as(user).get("/api/user/self"),
		"管理员读单个用户": env.as(admin).get(fmt.Sprintf("/api/user/%d", user.Id)),
		"管理员的列表":   env.as(admin).get("/api/user/?page=1&pagesize=10"),
		"管理员的搜索":   env.as(admin).get("/api/user/search?keyword=pw-"),
	} {
		require.True(t, result.Success, "%s: %s", name, result.Raw)
		require.Contains(t, result.Raw, "pw-user", name)
		require.NotContains(t, result.Raw, hash, name)
		require.NotContains(t, result.Raw, "$2a$", name)
	}
}

type groupConfigRow struct {
	ID           int     `json:"id"`
	GroupKey     string  `json:"group_key"`
	DisplayName  string  `json:"display_name"`
	Discount     float64 `json:"discount"`
	SubUserSeats int     `json:"sub_user_seats"`
}

func listGroupConfigs(t *testing.T, client *consoleClient) map[string]groupConfigRow {
	t.Helper()
	result := client.get("/api/group-config/")
	require.True(t, result.Success, result.Raw)
	var rows []groupConfigRow
	result.decode(t, &rows)
	byKey := map[string]groupConfigRow{}
	for _, row := range rows {
		byKey[row.GroupKey] = row
	}
	return byKey
}

// 等级配置接口里的子用户席位：没有提交时不动，提交了并且有变化才校验和写入。
func TestGroupConfigAPISubUserSeats(t *testing.T) {
	env := newConsoleEnv(t)
	admin := env.as(env.addUser("gc-admin", common.RoleAdminUser))

	created := admin.call("POST", "/api/group-config/", `{"group_key":"Scale","display_name":"Scale","discount":1,"sub_user_seats":6}`)
	require.True(t, created.Success, created.Raw)
	created = admin.call("POST", "/api/group-config/", `{"group_key":"Start","display_name":"Start","discount":1}`)
	require.True(t, created.Success, created.Raw)
	configs := listGroupConfigs(t, admin)
	require.Equal(t, 6, configs["Scale"].SubUserSeats)
	require.Zero(t, configs["Start"].SubUserSeats)
	scale := configs["Scale"]

	put := func(body string) apiResult {
		t.Helper()
		return admin.call("PUT", "/api/group-config/", body)
	}
	seats := func() int {
		t.Helper()
		return listGroupConfigs(t, admin)["Scale"].SubUserSeats
	}

	// 还没有更新的前端：请求里没有席位。
	saved := put(fmt.Sprintf(`{"id":%d,"group_key":"Scale","display_name":"Scale A","discount":0.9}`, scale.ID))
	require.True(t, saved.Success, saved.Raw)
	require.Equal(t, 6, seats())
	require.Equal(t, "Scale A", listGroupConfigs(t, admin)["Scale"].DisplayName)

	// null 等于没有提交。
	saved = put(fmt.Sprintf(`{"id":%d,"group_key":"Scale","display_name":"Scale A","discount":0.9,"sub_user_seats":null}`, scale.ID))
	require.True(t, saved.Success, saved.Raw)
	require.Equal(t, 6, seats())

	// 修改、清成 0。
	for _, want := range []int{10, 0, model.SubUserSeatsMax} {
		saved = put(fmt.Sprintf(`{"id":%d,"group_key":"Scale","display_name":"Scale A","discount":0.9,"sub_user_seats":%d}`, scale.ID, want))
		require.True(t, saved.Success, saved.Raw)
		require.Equal(t, want, seats())
	}

	// 不合法的值：拒绝，并且同一次请求里的其他字段也不保存。
	for _, bad := range []string{"-1", "501", "2.5", `"7"`, "true"} {
		rejected := put(fmt.Sprintf(`{"id":%d,"group_key":"Scale","display_name":"Scale Bad","discount":0.5,"sub_user_seats":%s}`, scale.ID, bad))
		require.False(t, rejected.Success, "sub_user_seats=%s 应当被拒绝：%s", bad, rejected.Raw)
		current := listGroupConfigs(t, admin)["Scale"]
		require.Equal(t, model.SubUserSeatsMax, current.SubUserSeats)
		require.Equal(t, "Scale A", current.DisplayName)
		require.Equal(t, 0.9, current.Discount)
	}
	rejected := admin.call("POST", "/api/group-config/", `{"group_key":"Huge","display_name":"Huge","discount":1,"sub_user_seats":501}`)
	require.False(t, rejected.Success)
	require.NotContains(t, listGroupConfigs(t, admin), "Huge")

	// 库里的值超出了范围（只可能来自直接改库）：表单把读到的值原样带回来时，不拦着改别的字段。
	require.NoError(t, env.db.Model(&model.GroupConfig{}).Where("id = ?", scale.ID).Update("sub_user_seats", 9000).Error)
	saved = put(fmt.Sprintf(`{"id":%d,"group_key":"Scale","display_name":"Scale B","discount":0.8,"sub_user_seats":9000}`, scale.ID))
	require.True(t, saved.Success, saved.Raw)
	current := listGroupConfigs(t, admin)["Scale"]
	require.Equal(t, 9000, current.SubUserSeats)
	require.Equal(t, "Scale B", current.DisplayName)

	// 普通用户不能调用。
	user := env.as(env.addUser("gc-user", common.RoleCommonUser))
	require.Equal(t, http.StatusUnauthorized, user.get("/api/group-config/").Status)
}

// 发布期间新版本的实例先于主节点启动：库里还没有子用户用的列，现有的接口照常工作。
func TestConsoleAPIsBeforeSubUserColumnsExist(t *testing.T) {
	env := newConsoleEnv(t)
	dropSubUserColumns(t, env.db)
	// 这两个用户是在加列之前就有的；建的时候不带新列。
	for _, row := range []map[string]interface{}{
		{"id": 1, "username": "old-admin", "password": "x", "display_name": "old-admin", "role": common.RoleAdminUser, "status": common.UserStatusEnabled, "access_token": "access-old-admin", "aff_code": "aff1", "group": "Start", "quota": 500},
		{"id": 2, "username": "old-user", "password": "x", "display_name": "old-user", "role": common.RoleCommonUser, "status": common.UserStatusEnabled, "access_token": "access-old-user", "aff_code": "aff2", "group": "Start", "quota": 800},
	} {
		require.NoError(t, env.db.Table("users").Create(row).Error)
	}
	require.NoError(t, env.db.Table("group_configs").Create(map[string]interface{}{"id": 1, "group_key": "Start", "display_name": "Start", "discount": 1}).Error)
	admin := env.withToken("Bearer access-old-admin")
	user := env.withToken("Bearer access-old-user")

	// 读自己的资料、管理员的用户列表和搜索、读单个用户。
	self := user.get("/api/user/self")
	require.True(t, self.Success, self.Raw)
	require.NotContains(t, self.Raw, `"password":"x"`)
	for _, path := range []string{"/api/user/?page=1&pagesize=10", "/api/user/search?keyword=old", "/api/user/2"} {
		result := admin.get(path)
		require.True(t, result.Success, "%s: %s", path, result.Raw)
		require.NotContains(t, result.Raw, `"password":"x"`, path)
	}

	// 注册和登录。
	email := "fresh@example.com"
	common.RegisterVerificationCodeWithKey(email, "135790", common.EmailVerificationPurpose)
	t.Cleanup(func() { common.DeleteKey(email, common.EmailVerificationPurpose) })
	registered := env.withToken("").call("POST", "/api/user/register", map[string]string{
		"username": "fresh", "password": "fresh-pass-1", "email": email, "verification_code": "135790",
	})
	require.True(t, registered.Success, registered.Raw)
	loggedIn := env.browser().call("POST", "/api/user/login", map[string]string{"username": "fresh", "password": "fresh-pass-1"})
	require.True(t, loggedIn.Success, loggedIn.Raw)
	// 读到的席位是“按等级”（-1），不是 0。
	require.Contains(t, loggedIn.Raw, `"sub_user_seats":-1`)
	require.Contains(t, self.Raw, `"sub_user_seats":-1`)

	// 管理员在用户编辑页原样保存（表单把读到的整个对象带回来）、禁用和启用。
	var loaded map[string]interface{}
	admin.get("/api/user/2").decode(t, &loaded)
	loaded["display_name"] = "renamed"
	saved := admin.call("PUT", "/api/user/", loaded)
	require.True(t, saved.Success, saved.Raw)
	var stored struct {
		DisplayName string
		Quota       int64
	}
	require.NoError(t, env.db.Table("users").Select("display_name, quota").Where("id = ?", 2).Scan(&stored).Error)
	require.Equal(t, "renamed", stored.DisplayName)
	require.EqualValues(t, 800, stored.Quota)
	for _, action := range []string{"disable", "enable"} {
		managed := admin.call("POST", "/api/user/manage", map[string]string{"username": "old-user", "action": action})
		require.True(t, managed.Success, "%s: %s", action, managed.Raw)
	}

	// API key 的鉴权和计价用的分组。
	require.NoError(t, env.db.Create(&model.Token{UserId: 2, Key: "legacykey0001", Name: "legacy", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true}).Error)
	relayed := env.withToken("Bearer sk-legacykey0001").get("/test/relay")
	require.Equal(t, http.StatusOK, relayed.Status, relayed.Raw)
	require.Contains(t, relayed.Raw, `"group":"Start"`)

	// 等级配置：读、原样保存（读到的席位是 0）、新建都照常；真的要改席位时报错，不假装成功。
	configs := listGroupConfigs(t, admin)
	require.Zero(t, configs["Start"].SubUserSeats)
	saved = admin.call("PUT", "/api/group-config/", `{"id":1,"group_key":"Start","display_name":"Start A","discount":0.9,"sub_user_seats":0}`)
	require.True(t, saved.Success, saved.Raw)
	saved = admin.call("PUT", "/api/group-config/", `{"id":1,"group_key":"Start","display_name":"Start B","discount":0.9}`)
	require.True(t, saved.Success, saved.Raw)
	created := admin.call("POST", "/api/group-config/", `{"group_key":"Build","display_name":"Build","discount":1}`)
	require.True(t, created.Success, created.Raw)
	failed := admin.call("PUT", "/api/group-config/", `{"id":1,"group_key":"Start","display_name":"Start C","discount":0.9,"sub_user_seats":4}`)
	require.False(t, failed.Success, failed.Raw)
	require.Equal(t, "Start B", listGroupConfigs(t, admin)["Start"].DisplayName)

	// 给账号设置席位同样报错而不是假装成功，同一次保存里的其他字段也不生效。
	failed = admin.call("PUT", "/api/user/", `{"id":2,"display_name":"seated","sub_user_seats":5}`)
	require.False(t, failed.Success, failed.Raw)
	require.NoError(t, env.db.Table("users").Select("display_name, quota").Where("id = ?", 2).Scan(&stored).Error)
	require.Equal(t, "renamed", stored.DisplayName)

	// 删除用户（状态层面的删除和批量删除）照常工作。
	for _, row := range []map[string]interface{}{
		{"id": 10, "username": "doomed-a", "password": "x", "role": common.RoleCommonUser, "status": common.UserStatusEnabled, "access_token": "access-doomed-a", "aff_code": "aff10", "group": "Start"},
		{"id": 11, "username": "doomed-b", "password": "x", "role": common.RoleCommonUser, "status": common.UserStatusEnabled, "access_token": "access-doomed-b", "aff_code": "aff11", "group": "Start"},
		{"id": 12, "username": "doomed-c", "password": "x", "role": common.RoleCommonUser, "status": common.UserStatusEnabled, "access_token": "access-doomed-c", "aff_code": "aff12", "group": "Start"},
	} {
		require.NoError(t, env.db.Table("users").Create(row).Error)
	}
	removed := admin.call("POST", "/api/user/manage", map[string]string{"username": "doomed-a", "action": "delete"})
	require.True(t, removed.Success, removed.Raw)
	removed = env.withToken("Bearer access-doomed-b").call("DELETE", "/api/user/self", nil)
	require.True(t, removed.Success, removed.Raw)
	var statuses []int
	require.NoError(t, env.db.Table("users").Where("id IN ?", []int{10, 11}).Order("id").Pluck("status", &statuses).Error)
	require.Equal(t, []int{common.UserStatusDeleted, common.UserStatusDeleted}, statuses)
	removed = admin.call("POST", "/api/user/batchdelete", map[string][]int{"ids": {12}})
	require.True(t, removed.Success, removed.Raw)
	var left int64
	require.NoError(t, env.db.Table("users").Where("id = ?", 12).Count(&left).Error)
	require.Zero(t, left)
}

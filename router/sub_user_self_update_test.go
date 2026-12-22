package router

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/model"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// 成员自己改资料（PUT /api/user/self），以及发布前的代码审查里发现的另外两处写入顺序的问题。

// 成员改自己的用户名时，新的用户名要符合创建成员时的规则：不能带 @、不能带空白。
// 登录时用户名和邮箱填在同一个输入框里，先按用户名查；成员把用户名改成别人的邮箱，那个人就不能用邮箱登录了。
func TestMemberRenamingItselfFollowsMemberUsernameRules(t *testing.T) {
	env := newConsoleEnv(t)
	owner := env.addOwner("owner", 3)
	victim := env.addUser("victim", common.RoleCommonUser, func(u *model.User) { u.Email = "li@qq.com" })
	member := env.reload(env.newMember(owner, "bob").Id)
	update := func(user model.User, body map[string]interface{}) apiResult {
		t.Helper()
		return env.as(user).call("PUT", "/api/user/self", body)
	}
	loginId := func(name string) int {
		t.Helper()
		result := env.browser().login(name)
		if !result.Success {
			return 0
		}
		var data struct {
			Id int `json:"id"`
		}
		result.decode(t, &data)
		return data.Id
	}
	require.Equal(t, victim.Id, loginId("li@qq.com"), "测试的前提：可以用邮箱登录")

	// 不合规的用户名：拒绝，什么都不改（同一次请求里的显示名也不保存）。
	const rule = "Username cannot contain '@' or whitespace."
	for _, name := range []string{"li@qq.com", "a@b", "@", "bo b", "bob\tb", "b\nob"} {
		before := env.userRows()
		rejected := update(member, map[string]interface{}{"username": name, "display_name": "Changed"})
		require.False(t, rejected.Success, "%q: %s", name, rejected.Raw)
		require.Equal(t, rule, rejected.Message, "%q", name)
		require.Equal(t, before, env.userRows(), "%q", name)
	}
	require.Equal(t, victim.Id, loginId("li@qq.com"), "邮箱的主人仍然可以用邮箱登录")
	require.Equal(t, member.Id, loginId("bob"))

	// 合规的用户名可以改，首尾的空白去掉。
	saved := update(member, map[string]interface{}{"username": " bobby ", "display_name": "Bobby"})
	require.True(t, saved.Success, saved.Raw)
	row := env.reload(member.Id)
	require.Equal(t, "bobby", row.Username)
	require.Equal(t, "Bobby", row.DisplayName)
	require.Equal(t, owner.Id, row.ParentId)
	require.Equal(t, member.Id, loginId("bobby"))
	// 不改用户名（没有带，或者带回来的就是现在的）时照常保存别的字段，不检查用户名。
	for i, body := range []map[string]interface{}{
		{"display_name": "No name"},
		{"username": "bobby", "display_name": "Same name"},
	} {
		saved = update(env.reload(member.Id), body)
		require.True(t, saved.Success, "%d: %s", i, saved.Raw)
		require.Equal(t, body["display_name"], env.reload(member.Id).DisplayName)
		require.Equal(t, "bobby", env.reload(member.Id).Username)
	}
	// 用户名已经被别人用了：照旧保存不了。
	taken := update(env.reload(member.Id), map[string]interface{}{"username": "victim"})
	require.False(t, taken.Success, taken.Raw)
	require.Equal(t, "bobby", env.reload(member.Id).Username)

	// 主用户（不是成员）走原来的路径。
	saved = update(owner, map[string]interface{}{"username": "boss", "display_name": "Boss"})
	require.True(t, saved.Success, saved.Raw)
	require.Equal(t, "boss", env.reload(owner.Id).Username)
	require.Equal(t, "Boss", env.reload(owner.Id).DisplayName)
	// 成员的用户名规则只管成员：主用户改名照旧只受长度限制（这里用带空格的名字确认这次的改动没有动它）。
	// 主用户同样可以把用户名改成带 @ 的，那是原有的行为，这次没有改，记在计划文档“没有改的”里。
	saved = update(env.reload(owner.Id), map[string]interface{}{"username": "the boss"})
	require.True(t, saved.Success, saved.Raw)
	require.Equal(t, "the boss", env.reload(owner.Id).Username)
}

// 成员保存自己资料的那一刻，主用户正好把它删除了（删除落在鉴权之后、写库之前）：一个字段都不能写上去。
// 写上去的话，已删除的行上会重新出现用户名，主用户就不能再用这个名字建成员了。
func TestMemberSelfUpdateDoesNotLandOnRemovedRow(t *testing.T) {
	env := newConsoleEnv(t)
	owner := env.addOwner("owner", 3)
	member := env.reload(env.newMember(owner, "bob").Id)
	remove := func(*gorm.DB) {
		result := env.as(owner).call("POST", "/api/sub-user/manage", map[string]interface{}{"id": member.Id, "action": "delete"})
		require.True(t, result.Success, result.Raw)
	}

	env.beforeNextUserUpdate(remove)
	late := env.as(member).call("PUT", "/api/user/self", map[string]interface{}{
		"username": "bobby", "display_name": "Too late", "password": "another-pass-9", "original_password": consolePassword,
	})
	require.False(t, late.Success, late.Raw)
	require.Equal(t, "This team member has been removed and can no longer be changed.", late.Message)
	row := env.reload(member.Id)
	require.Equal(t, common.UserStatusDeleted, row.Status)
	require.True(t, strings.HasPrefix(row.Username, "deleted_"), "用户名没有被写上去：%s", row.Username)
	require.NotEqual(t, "Too late", row.DisplayName)
	require.False(t, common.ValidatePasswordAndHash("another-pass-9", row.Password), "密码没有被写上去")
	// 两个名字主用户都可以再用。
	for _, name := range []string{"bob", "bobby"} {
		again := env.as(owner).call("POST", "/api/sub-user/", map[string]string{"username": name, "password": consolePassword})
		require.True(t, again.Success, "%s: %s", name, again.Raw)
	}

	// 主用户自己保存资料不受影响（它不是成员，不带这个条件）。
	saved := env.as(owner).call("PUT", "/api/user/self", map[string]interface{}{"display_name": "Owner"})
	require.True(t, saved.Success, saved.Raw)
	require.Equal(t, "Owner", env.reload(owner.Id).DisplayName)
}

// 管理员保存用户时，席位和其他字段一起提交：其他字段保存失败，席位也不改。
// 原来是先写席位：后面的保存失败时（例如用户名重复）接口报的是失败，席位却已经改掉了。
func TestAdminSeatsAreSavedOnlyWithTheRestOfTheSave(t *testing.T) {
	env := newConsoleEnv(t)
	admin := env.addUser("admin", common.RoleAdminUser)
	owner := env.addUser("owner", common.RoleCommonUser, func(u *model.User) { u.Quota = 1000 })
	env.addUser("taken", common.RoleCommonUser)
	put := func(body string) apiResult {
		t.Helper()
		return env.as(admin).call("PUT", "/api/user/", fmt.Sprintf(body, owner.Id))
	}
	before := env.reload(owner.Id)
	require.Equal(t, model.SubUserSeatsFollowTier, before.SubUserSeats)

	// 用户名和别人重复：整个保存失败，席位和余额都没有动。
	rejected := put(`{"id":%d,"username":"taken","sub_user_seats":5,"quota_delta":300}`)
	require.False(t, rejected.Success, rejected.Raw)
	require.Equal(t, before, env.reload(owner.Id))
	require.Empty(t, env.manageLogs(owner.Id))

	// 其他字段保存成功之后，席位这一列写不进去：报失败，并且说清楚哪些保存了、哪些没有。
	// 余额的差额排在席位之后，不执行。
	require.NoError(t, env.db.Callback().Update().Before("gorm:update").Register("test:fail_seats", func(tx *gorm.DB) {
		if dest, ok := tx.Statement.Dest.(map[string]interface{}); ok {
			if _, writesSeats := dest["sub_user_seats"]; writesSeats {
				_ = tx.AddError(errors.New("connection lost"))
			}
		}
	}))
	const seatsFailed = "The other changes were saved, but the team seats could not be updated. Please reload and try again."
	const seatsAndBalanceFailed = "The other changes were saved, but the team seats could not be updated and the balance was not adjusted. Please reload and try again."
	failed := put(`{"id":%d,"display_name":"Renamed","sub_user_seats":5,"quota_delta":300}`)
	require.False(t, failed.Success, failed.Raw)
	require.Equal(t, seatsAndBalanceFailed, failed.Message)
	row := env.reload(owner.Id)
	require.Equal(t, "Renamed", row.DisplayName)
	require.Equal(t, model.SubUserSeatsFollowTier, row.SubUserSeats)
	require.EqualValues(t, 1000, row.Quota)
	require.Empty(t, env.manageLogs(owner.Id))
	failed = put(`{"id":%d,"display_name":"Renamed again","sub_user_seats":5}`)
	require.False(t, failed.Success, failed.Raw)
	require.Equal(t, seatsFailed, failed.Message)
	require.Equal(t, "Renamed again", env.reload(owner.Id).DisplayName)
	require.Equal(t, model.SubUserSeatsFollowTier, env.reload(owner.Id).SubUserSeats)

	// 恢复之后，同一个请求全部生效。
	require.NoError(t, env.db.Callback().Update().Remove("test:fail_seats"))
	saved := put(`{"id":%d,"display_name":"Renamed","sub_user_seats":5,"quota_delta":300}`)
	require.True(t, saved.Success, saved.Raw)
	row = env.reload(owner.Id)
	require.Equal(t, 5, row.SubUserSeats)
	require.EqualValues(t, 1300, row.Quota)
	require.Len(t, env.manageLogs(owner.Id), 1)
}

package router

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/model"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// 有了子用户之后，现有接口（登录、读自己的资料、管理员改用户、删除用户）的行为。

// selfView 是 GET /api/user/self 和登录响应里这里关心的字段。
type selfView struct {
	Id               int    `json:"id"`
	Username         string `json:"username"`
	Password         string `json:"password"`
	Group            string `json:"group"`
	AffCode          string `json:"aff_code"`
	ParentId         int    `json:"parent_id"`
	SubUserSeats     int    `json:"sub_user_seats"`
	SubUserSeatLimit int    `json:"sub_user_seat_limit"`
	SubUserSeatsUsed int    `json:"sub_user_seats_used"`
}

// 登录响应里带着所属主用户的 id，前端据此区分子用户。
func TestLoginResponseIncludesParentId(t *testing.T) {
	env := newConsoleEnv(t)
	owner := env.addOwner("owner", 3)
	member := env.newMember(owner, "member")

	for name, want := range map[string]selfView{
		"owner":  {Id: owner.Id, Username: "owner", ParentId: 0, SubUserSeats: 3},
		"member": {Id: member.Id, Username: "member", ParentId: owner.Id, SubUserSeats: model.SubUserSeatsFollowTier},
	} {
		result := env.browser().login(name)
		require.True(t, result.Success, result.Raw)
		var got selfView
		result.decode(t, &got)
		require.Equal(t, want, got, name)
		require.NotContains(t, result.Raw, "$2a$", "登录响应里没有密码的哈希")
	}
}

// 读自己的资料：主用户看到当前生效的席位数；子用户看到的是主用户的分组，没有席位，也没有邀请码。
func TestSelfProfileForMainAndSubUsers(t *testing.T) {
	env := newConsoleEnv(t)
	require.NoError(t, env.db.Create(&[]model.GroupConfig{
		{GroupKey: "Start", DisplayName: "Start", Discount: 1, SubUserSeats: 2},
		{GroupKey: "Scale", DisplayName: "Scale", Discount: 1, SortOrder: 1, SubUserSeats: 6},
	}).Error)
	owner := env.addUser("owner", common.RoleCommonUser, func(u *model.User) { u.Group = "Scale" })
	self := func(user model.User) selfView {
		t.Helper()
		result := env.as(user).get("/api/user/self")
		require.True(t, result.Success, result.Raw)
		var view selfView
		result.decode(t, &view)
		require.Empty(t, view.Password)
		return view
	}

	// 按等级：Scale 有 6 个席位。
	view := self(owner)
	require.Equal(t, selfView{Id: owner.Id, Username: "owner", Group: "Scale", AffCode: "aff-owner", SubUserSeats: model.SubUserSeatsFollowTier, SubUserSeatLimit: 6}, view)
	member := env.reload(env.newMember(owner, "member").Id)
	// 让子用户自己行上的分组与主用户不同，确认返回的是主用户的。
	env.setUserColumns(member.Id, map[string]interface{}{"group": "Start"})

	view = self(member)
	require.Equal(t, selfView{Id: member.Id, Username: "member", Group: "Scale", ParentId: owner.Id, SubUserSeats: model.SubUserSeatsFollowTier, SubUserSeatLimit: 0}, view)
	// 主用户这边多了一个已用的席位；子用户自己看到的是 0（上面的比较里）。
	require.Equal(t, 1, self(owner).SubUserSeatsUsed)
	// 主用户的分组变了，子用户看到的跟着变。
	env.setUserColumns(owner.Id, map[string]interface{}{"group": "Start"})
	require.Equal(t, "Start", self(member).Group)
	require.Equal(t, 2, self(owner).SubUserSeatLimit)

	// 管理员单独设置的席位优先；设成 0 就是没有席位。
	env.setUserColumns(owner.Id, map[string]interface{}{"sub_user_seats": 4})
	view = self(owner)
	require.Equal(t, 4, view.SubUserSeats)
	require.Equal(t, 4, view.SubUserSeatLimit)
	env.setUserColumns(owner.Id, map[string]interface{}{"sub_user_seats": 0})
	view = self(owner)
	require.Zero(t, view.SubUserSeats)
	require.Zero(t, view.SubUserSeatLimit)
	// 席位调成 0 之后已有的成员还在：前端靠这个数继续显示成员管理的入口。
	require.Equal(t, 1, view.SubUserSeatsUsed)
	// 禁用的成员仍然占着席位，删除之后才空出来。
	env.setUserColumns(member.Id, map[string]interface{}{"status": common.UserStatusDisabled})
	require.Equal(t, 1, self(owner).SubUserSeatsUsed)
	env.setUserColumns(member.Id, map[string]interface{}{"status": common.UserStatusEnabled})
	// 子用户的席位列即使被直接改成了正数，生效的席位仍然是 0。
	env.setUserColumns(member.Id, map[string]interface{}{"sub_user_seats": 9})
	require.Zero(t, self(member).SubUserSeatLimit)
}

// getUserAsAdmin 读出管理员看到的用户对象（后台表单拿它填表，保存时整个带回来）。
func (env *consoleEnv) getUserAsAdmin(admin model.User, id int) map[string]interface{} {
	env.t.Helper()
	result := env.as(admin).get(fmt.Sprintf("/api/user/%d", id))
	require.True(env.t, result.Success, result.Raw)
	var user map[string]interface{}
	result.decode(env.t, &user)
	return user
}

func (env *consoleEnv) putUser(admin model.User, user map[string]interface{}) apiResult {
	env.t.Helper()
	return env.as(admin).call("PUT", "/api/user/", user)
}

// 所属主用户（parent_id）不能通过管理员的更新接口修改；表单原样保存不改动任何数据。
func TestAdminUpdateUserNeverChangesParent(t *testing.T) {
	env := newConsoleEnv(t)
	root := env.addUser("root", common.RoleRootUser)
	owner := env.addOwner("owner", 5, func(u *model.User) { u.Quota = 900 })
	other := env.addOwner("other", 5)
	member := env.newMember(owner, "member")
	plain := env.addUser("plain", common.RoleCommonUser)

	// 表单原样保存：读到什么带回什么。
	for _, id := range []int{owner.Id, member.Id, plain.Id} {
		before := env.reload(id)
		saved := env.putUser(root, env.getUserAsAdmin(root, id))
		require.True(t, saved.Success, saved.Raw)
		require.Equal(t, before, env.reload(id), "user %d", id)
	}

	// 把一个普通账号改成别人的子用户、把子用户改成主用户或者换一个主用户：都不生效。
	cases := []struct {
		name     string
		id       int
		parentId interface{}
		want     int
	}{
		{"普通账号挂到别人名下", plain.Id, owner.Id, 0},
		{"主用户挂到别人名下", other.Id, owner.Id, 0},
		{"子用户变成主用户", member.Id, 0, owner.Id},
		{"子用户换一个主用户", member.Id, other.Id, owner.Id},
		{"子用户挂到自己名下", member.Id, member.Id, owner.Id},
	}
	for _, tc := range cases {
		user := env.getUserAsAdmin(root, tc.id)
		user["parent_id"] = tc.parentId
		user["display_name"] = "touched"
		saved := env.putUser(root, user)
		require.True(t, saved.Success, "%s: %s", tc.name, saved.Raw)
		after := env.reload(tc.id)
		require.Equal(t, tc.want, after.ParentId, tc.name)
		require.Equal(t, "touched", after.DisplayName, "%s：同一次保存里的其他字段照常保存", tc.name)
	}
	// 大小写不同的字段名也一样（解析请求体时字段名不区分大小写）。
	saved := env.as(root).call("PUT", "/api/user/", fmt.Sprintf(`{"id":%d,"Parent_Id":%d,"PARENT_ID":%d}`, plain.Id, owner.Id, owner.Id))
	require.True(t, saved.Success, saved.Raw)
	require.Zero(t, env.reload(plain.Id).ParentId)
	// 没有因此多出子用户。
	require.Equal(t, []string{"member"}, usernamesOf(env.listMembers(owner, "").List))
}

// 管理员给账号单独设置席位：有改动才校验和写入，0 和 -1 都能写进去。
func TestAdminUpdateUserSeats(t *testing.T) {
	env := newConsoleEnv(t)
	root := env.addUser("root", common.RoleRootUser)
	admin := env.addUser("admin", common.RoleAdminUser)
	owner := env.addUser("owner", common.RoleCommonUser)
	member := env.newMember(env.addOwner("boss", 3), "member")
	put := func(body string, args ...interface{}) apiResult {
		t.Helper()
		return env.as(admin).call("PUT", "/api/user/", fmt.Sprintf(body, args...))
	}
	seats := func(id int) int { return env.reload(id).SubUserSeats }
	require.Equal(t, model.SubUserSeatsFollowTier, seats(owner.Id))

	// 设置、清成 0、改回按等级、设到上限。
	for _, want := range []int{5, 0, model.SubUserSeatsFollowTier, model.SubUserSeatsMax} {
		saved := put(`{"id":%d,"sub_user_seats":%d}`, owner.Id, want)
		require.True(t, saved.Success, "%d: %s", want, saved.Raw)
		require.Equal(t, want, seats(owner.Id))
	}
	// 和其他字段一起保存。
	saved := put(`{"id":%d,"display_name":"Renamed","sub_user_seats":7}`, owner.Id)
	require.True(t, saved.Success, saved.Raw)
	require.Equal(t, 7, seats(owner.Id))
	require.Equal(t, "Renamed", env.reload(owner.Id).DisplayName)

	// 没有提交、是 null、与已保存的相同：不动。
	for _, body := range []string{`{"id":%d,"display_name":"Again"}`, `{"id":%d,"sub_user_seats":null}`, `{"id":%d,"sub_user_seats":7}`} {
		saved := put(body, owner.Id)
		require.True(t, saved.Success, "%s: %s", body, saved.Raw)
		require.Equal(t, 7, seats(owner.Id), body)
	}
	// 表单原样保存（读到的是 7，带回来的也是 7）。
	saved = env.putUser(root, env.getUserAsAdmin(root, owner.Id))
	require.True(t, saved.Success, saved.Raw)
	require.Equal(t, 7, seats(owner.Id))

	// 不合法的值：拒绝，同一次请求里的其他字段也不保存。
	// 不是整数的值在解析请求体时就被拒绝了（和其他字段类型不对时一样）。
	before := env.reload(owner.Id)
	for bad, message := range map[string]string{
		"-2":      "sub_user_seats must be between -1 and 500.",
		"501":     "sub_user_seats must be between -1 and 500.",
		"2.5":     "Invalid parameter",
		`"9"`:     "Invalid parameter",
		"true":    "Invalid parameter",
		"[3]":     "Invalid parameter",
		`{"a":1}`: "Invalid parameter",
	} {
		rejected := put(`{"id":%d,"display_name":"Bad","sub_user_seats":%s}`, owner.Id, bad)
		require.False(t, rejected.Success, "%s: %s", bad, rejected.Raw)
		require.Equal(t, message, rejected.Message, bad)
		require.Equal(t, before, env.reload(owner.Id), bad)
	}

	// 子用户不能有席位。
	memberBefore := env.reload(member.Id)
	rejected := put(`{"id":%d,"display_name":"Bad","sub_user_seats":3}`, member.Id)
	require.False(t, rejected.Success, rejected.Raw)
	require.Equal(t, "Team member accounts cannot have seats.", rejected.Message)
	require.Equal(t, memberBefore, env.reload(member.Id))

	// 设置了席位之后主用户就可以创建子用户，席位数就是设置的值。
	require.Equal(t, 7, env.listMembers(owner, "").Summary.SeatLimit)
	env.newMember(owner, "first")
}

// 子用户的等级分组、渠道折扣跟随主用户，不能单独改；不能当管理员。其余字段照常可以改。
func TestAdminUpdateSubUserRestrictions(t *testing.T) {
	env := newConsoleEnv(t)
	root := env.addUser("root", common.RoleRootUser)
	owner := env.addOwner("owner", 5, func(u *model.User) { u.Group = "Scale" })
	member := env.newMember(owner, "member")
	gone := env.newMember(owner, "gone")
	env.setUserColumns(gone.Id, map[string]interface{}{"status": common.UserStatusDeleted, "username": "deleted_gone"})
	stranger := env.addUser("stranger", common.RoleCommonUser)
	put := func(body string, args ...interface{}) apiResult {
		t.Helper()
		return env.as(root).call("PUT", "/api/user/", fmt.Sprintf(body, args...))
	}

	before := env.reload(member.Id)
	const inherits = "The tier and channel discounts of a team member follow the owner account and cannot be changed here."
	for name, tc := range map[string][2]string{
		"提升为管理员":   {`{"id":%d,"display_name":"X","role":10}`, "Team member accounts cannot be administrators."},
		"提升为超级管理员": {`{"id":%d,"display_name":"X","role":100}`, "Team member accounts cannot be administrators."},
		"改分组":      {`{"id":%d,"display_name":"X","group":"Enterprise"}`, inherits},
		"改渠道折扣":    {`{"id":%d,"display_name":"X","billing_tag_discounts":{"vertex":0.5}}`, inherits},
	} {
		rejected := put(tc[0], member.Id)
		require.False(t, rejected.Success, "%s: %s", name, rejected.Raw)
		require.Equal(t, tc[1], rejected.Message, name)
		require.Equal(t, before, env.reload(member.Id), name)
	}

	// 带回来的分组、折扣和角色与已保存的相同时不算修改；余额、显示名可以改。
	saved := put(`{"id":%d,"display_name":"Member One","group":"Scale","billing_tag_discounts":{},"role":1,"quota":250}`, member.Id)
	require.True(t, saved.Success, saved.Raw)
	after := env.reload(member.Id)
	require.Equal(t, "Member One", after.DisplayName)
	require.EqualValues(t, 250, after.Quota)
	require.Equal(t, owner.Id, after.ParentId)
	// 状态用启用和禁用的接口改（不从保存接口改，见 TestStaleAdminFormCannotUndoOwnerActions）。
	managed := env.as(root).call("POST", "/api/user/manage", map[string]string{"username": "member", "action": "disable"})
	require.True(t, managed.Success, managed.Raw)
	require.False(t, env.browser().login("member").Success, "被管理员禁用的子用户不能登录")

	// 管理员改了主用户的分组：子用户行上的分组跟着改（包括已删除的），别的用户不动。
	saved = put(`{"id":%d,"group":"Enterprise"}`, owner.Id)
	require.True(t, saved.Success, saved.Raw)
	require.Equal(t, "Enterprise", env.reload(owner.Id).Group)
	require.Equal(t, "Enterprise", env.reload(member.Id).Group)
	require.Equal(t, "Enterprise", env.reload(gone.Id).Group)
	require.Equal(t, "Start", env.reload(stranger.Id).Group)
	// 主用户自己的折扣和角色照常可以改。
	saved = put(`{"id":%d,"billing_tag_discounts":{"vertex":0.5},"role":10}`, owner.Id)
	require.True(t, saved.Success, saved.Raw)
	require.Equal(t, common.RoleAdminUser, env.reload(owner.Id).Role)
	require.JSONEq(t, `{"tag:vertex":0.5}`, env.reload(owner.Id).BillingTagDiscountConfig)
}

// 还有成员的主用户不能删除；管理员删除子用户后，它的余额立即回到主用户；子用户不能被提升为管理员。
func TestDeleteAndPromoteWithSubUsers(t *testing.T) {
	env := newConsoleEnv(t, &model.SubUserTransfer{})
	root := env.addUser("root", common.RoleRootUser)
	owner := env.addOwner("owner", 5, func(u *model.User) { u.Quota = 1000 })
	first := env.newMember(owner, "first")
	second := env.newMember(owner, "second")
	env.setUserColumns(first.Id, map[string]interface{}{"quota": 300})
	env.setUserColumns(second.Id, map[string]interface{}{"quota": 120, "status": common.UserStatusDisabled})
	manage := func(username, action string) apiResult {
		t.Helper()
		return env.as(root).call("POST", "/api/user/manage", map[string]string{"username": username, "action": action})
	}
	const hasMembers = "This account still has team members. Remove the members first."

	// 子用户不能被提升为管理员。
	promoted := manage("first", "promote")
	require.False(t, promoted.Success, promoted.Raw)
	require.Equal(t, "Team member accounts cannot be administrators.", promoted.Message)
	require.Equal(t, common.RoleCommonUser, env.reload(first.Id).Role)

	// 还有成员（被禁用的也算）的主用户：三条删除的路都走不通。
	before := env.userRows()
	for name, result := range map[string]apiResult{
		"管理员的删除按钮":   manage("owner", "delete"),
		"管理员按 id 删除": env.as(root).call("DELETE", fmt.Sprintf("/api/user/%d", owner.Id), nil),
		"自己注销":       env.as(owner).call("DELETE", "/api/user/self", nil),
	} {
		require.False(t, result.Success, "%s: %s", name, result.Raw)
		require.Equal(t, hasMembers, result.Message, name)
		require.Equal(t, before, env.userRows(), name)
	}
	require.True(t, env.as(owner).get("/api/user/self").Success, "主用户照常可用")

	// 管理员删除子用户：余额立即回到主用户，记一条流水。
	deleted := manage("first", "delete")
	require.True(t, deleted.Success, deleted.Raw)
	row := env.reload(first.Id)
	require.Equal(t, common.UserStatusDeleted, row.Status)
	require.True(t, strings.HasPrefix(row.Username, "deleted_"), row.Username)
	require.Zero(t, row.Quota)
	require.Equal(t, owner.Id, row.ParentId)
	require.EqualValues(t, 1300, env.reload(owner.Id).Quota)
	deleted = env.as(root).call("DELETE", fmt.Sprintf("/api/user/%d", second.Id), nil)
	require.True(t, deleted.Success, deleted.Raw)
	require.Zero(t, env.reload(second.Id).Quota)
	require.EqualValues(t, 1420, env.reload(owner.Id).Quota)
	transfers := env.listTransfers(owner, "")
	require.Equal(t, []int64{120, 300}, transferQuotas(transfers.List))
	for _, transfer := range transfers.List {
		require.Equal(t, model.SubUserTransferReclaimDeleted, transfer.Type)
		require.Zero(t, transfer.OperatorId)
	}
	require.Equal(t, "first", transfers.List[1].Username, "流水里是删除之前的用户名")
	require.Equal(t, memberSummary{SeatLimit: 5}, env.listMembers(owner, "").Summary, "席位空出来了")

	// 成员都删除之后，主用户可以注销。
	gone := env.as(owner).call("DELETE", "/api/user/self", nil)
	require.True(t, gone.Success, gone.Raw)
	require.Equal(t, common.UserStatusDeleted, env.reload(owner.Id).Status)
}

// 批量删除是把行从库里删掉：子用户，以及名下有子用户（包括已删除的）的主用户，不能批量删除。
func TestBatchDeleteRejectsTeamAccounts(t *testing.T) {
	env := newConsoleEnv(t, &model.SubUserTransfer{})
	root := env.addUser("root", common.RoleRootUser)
	owner := env.addOwner("owner", 5)
	member := env.newMember(owner, "member")
	formerOwner := env.addOwner("former", 5)
	former := env.newMember(formerOwner, "old")
	env.setUserColumns(former.Id, map[string]interface{}{"status": common.UserStatusDeleted, "username": "deleted_old"})
	plainA := env.addUser("plain-a", common.RoleCommonUser)
	plainB := env.addUser("plain-b", common.RoleCommonUser)
	batch := func(ids ...int) apiResult {
		t.Helper()
		return env.as(root).call("POST", "/api/user/batchdelete", map[string][]int{"ids": ids})
	}
	const message = "Team member accounts, and accounts that have team members, cannot be deleted in batch. Delete them one by one."

	before := env.userRows()
	for name, ids := range map[string][]int{
		"里面有子用户":      {plainA.Id, member.Id},
		"里面有带着成员的主用户": {plainA.Id, owner.Id},
		"只有子用户":       {member.Id},
		"已删除的子用户":     {former.Id},
		"成员都已删除的主用户":  {formerOwner.Id},
	} {
		result := batch(ids...)
		require.False(t, result.Success, "%s: %s", name, result.Raw)
		require.Equal(t, message, result.Message, name)
		require.Equal(t, before, env.userRows(), name)
	}

	// 和团队无关的账号照常可以批量删除。
	result := batch(plainA.Id, plainB.Id)
	require.True(t, result.Success, result.Raw)
	var remaining int64
	require.NoError(t, env.db.Model(&model.User{}).Where("id IN ?", []int{plainA.Id, plainB.Id}).Count(&remaining).Error)
	require.Zero(t, remaining)
	require.True(t, env.as(env.reload(member.Id)).get("/api/user/self").Success, "子用户不受影响")
	require.Equal(t, http.StatusOK, env.as(owner).get("/api/sub-user/").Status)
}

// 管理员的用户表单把读到的整个对象带回来保存，其中有状态和 access token；后端按非零字段写库。
// 表单打开之后，主用户对这个成员做了禁用、重置密码或者删除，管理员再保存：这三件事都不能被
// 带回来的旧值撤销（禁用被改回启用、作废的 access token 被写回去、删除的成员复活）。
func TestStaleAdminFormCannotUndoOwnerActions(t *testing.T) {
	env := newConsoleEnv(t, &model.SubUserTransfer{})
	root := env.addUser("root", common.RoleRootUser)
	owner := env.addOwner("owner", 6, func(u *model.User) { u.Quota = 1000 })
	const changed = "This team member was changed after this page was loaded. Reload the page and try again."
	const removed = "This team member has been removed and can no longer be changed."
	// staleSave 打开表单、让 change 发生、再改显示名保存，返回保存的结果。
	staleSave := func(memberId int, change func()) apiResult {
		t.Helper()
		form := env.getUserAsAdmin(root, memberId)
		change()
		form["display_name"] = "Saved by admin"
		return env.putUser(root, form)
	}
	manage := func(memberId int, action string) {
		t.Helper()
		result := env.as(owner).call("POST", "/api/sub-user/manage", map[string]interface{}{"id": memberId, "action": action})
		require.True(t, result.Success, result.Raw)
	}

	// 1. 主用户禁用了成员。
	disabled := env.newMember(owner, "m-disabled")
	saved := staleSave(disabled.Id, func() { manage(disabled.Id, "disable") })
	require.False(t, saved.Success, saved.Raw)
	require.Equal(t, changed, saved.Message)
	row := env.reload(disabled.Id)
	require.Equal(t, common.UserStatusDisabled, row.Status, "禁用没有被撤销")
	require.NotEqual(t, "Saved by admin", row.DisplayName, "被拒绝的保存什么都不写")
	require.False(t, env.browser().login("m-disabled").Success)

	// 2. 主用户重置了成员的密码：旧的 access token 作废。
	reset := env.newMember(owner, "m-reset")
	oldToken := env.reload(reset.Id).AccessToken
	require.NotEmpty(t, oldToken)
	saved = staleSave(reset.Id, func() {
		result := env.as(owner).call("PUT", "/api/sub-user/", map[string]interface{}{"id": reset.Id, "password": "another-pass-9"})
		require.True(t, result.Success, result.Raw)
	})
	require.False(t, saved.Success, saved.Raw)
	require.Equal(t, changed, saved.Message)
	newToken := env.reload(reset.Id).AccessToken
	require.NotEqual(t, oldToken, newToken)
	require.False(t, env.withToken(oldToken).get("/api/user/self").Success, "作废的 access token 没有被写回去")
	require.True(t, env.withToken(newToken).get("/api/user/self").Success)

	// 3. 主用户删除了成员。
	gone := env.newMember(owner, "m-gone")
	goneToken := env.reload(gone.Id).AccessToken
	saved = staleSave(gone.Id, func() { manage(gone.Id, "delete") })
	require.False(t, saved.Success, saved.Raw)
	require.Equal(t, removed, saved.Message)
	deleted := env.reload(gone.Id)
	require.Equal(t, common.UserStatusDeleted, deleted.Status, "删除的成员没有复活")
	require.True(t, strings.HasPrefix(deleted.Username, "deleted_"), deleted.Username)
	require.NotEqual(t, goneToken, deleted.AccessToken)
	require.False(t, env.withToken(goneToken).get("/api/user/self").Success)
	// 已经删除的成员不能再编辑，也不能用启用、禁用把它放回来。
	saved = env.putUser(root, map[string]interface{}{"id": gone.Id, "display_name": "Edited after removal", "status": common.UserStatusEnabled})
	require.False(t, saved.Success, saved.Raw)
	require.Equal(t, removed, saved.Message)
	// 重新读出它的表单原样保存同样不行（它的用户名已经改成 deleted_ 开头的一长串，先被用户名的长度校验拦住，
	// 已删除的主用户也是这样）。
	goneForm := env.getUserAsAdmin(root, gone.Id)
	goneForm["display_name"] = "Edited after removal"
	saved = env.putUser(root, goneForm)
	require.False(t, saved.Success, saved.Raw)
	for _, action := range []string{"enable", "disable", "promote", "demote", "delete"} {
		result := env.as(root).call("POST", "/api/user/manage", map[string]string{"username": deleted.Username, "action": action})
		require.False(t, result.Success, "%s: %s", action, result.Raw)
		require.Equal(t, removed, result.Message, action)
	}
	require.Equal(t, deleted, env.reload(gone.Id))
	require.Len(t, env.listMembers(owner, "").List, 2, "列表里仍然只有两个成员")

	// 4. 成员的状态不通过这个接口改（改状态用启用和禁用），access token 也不能从这里写。
	plain := env.newMember(owner, "m-plain")
	before := env.reload(plain.Id)
	for name, body := range map[string]map[string]interface{}{
		"改状态":            {"id": plain.Id, "status": common.UserStatusDisabled},
		"写 access token": {"id": plain.Id, "access_token": "chosen-by-someone"},
	} {
		result := env.putUser(root, body)
		require.False(t, result.Success, "%s: %s", name, result.Raw)
		require.Equal(t, changed, result.Message, name)
		require.Equal(t, before, env.reload(plain.Id), name)
	}
	// 管理员仍然可以禁用和启用成员。
	result := env.as(root).call("POST", "/api/user/manage", map[string]string{"username": "m-plain", "action": "disable"})
	require.True(t, result.Success, result.Raw)
	require.Equal(t, common.UserStatusDisabled, env.reload(plain.Id).Status)
	result = env.as(root).call("POST", "/api/user/manage", map[string]string{"username": "m-plain", "action": "enable"})
	require.True(t, result.Success, result.Raw)

	// 5. 没有人动过它的时候，表单原样带回的状态和 access token 不算修改，照常保存。
	saved = staleSave(plain.Id, func() {})
	require.True(t, saved.Success, saved.Raw)
	after := env.reload(plain.Id)
	require.Equal(t, "Saved by admin", after.DisplayName)
	require.Equal(t, before.AccessToken, after.AccessToken)
	require.Equal(t, common.UserStatusEnabled, after.Status)

	// 请求里除了 id 什么都没有：没有要写的字段，一行也不会改到。这不是“已经被删除”，照常返回成功。
	untouched := env.reload(plain.Id)
	saved = env.putUser(root, map[string]interface{}{"id": plain.Id})
	require.True(t, saved.Success, saved.Raw)
	require.Equal(t, untouched, env.reload(plain.Id))

	// 主用户的操作正好落在“比较带回来的值”和“写库”之间：带回来的值比较时还和库里的一样，
	// 所以保存照常进行，但这两项不参与写入，主用户刚做的事不会被盖掉。
	form := env.getUserAsAdmin(root, plain.Id)
	form["display_name"] = "Saved meanwhile"
	env.beforeNextUserUpdate(func(conn *gorm.DB) {
		require.NoError(t, conn.Model(&model.User{}).Where("id = ?", plain.Id).Updates(map[string]interface{}{
			"status": common.UserStatusDisabled, "access_token": "rotated-in-between",
		}).Error)
	})
	saved = env.putUser(root, form)
	require.True(t, saved.Success, saved.Raw)
	after = env.reload(plain.Id)
	require.Equal(t, "Saved meanwhile", after.DisplayName)
	require.Equal(t, common.UserStatusDisabled, after.Status, "主用户刚做的禁用没有被盖掉")
	require.Equal(t, "rotated-in-between", after.AccessToken, "刚换的 access token 没有被盖掉")

	// 主用户的删除正好落在管理员保存的“读出这一行”和“写库”之间。读到的时候它还没有被删除，所以前面的
	// 判断都通过；写的时候它已经是删除的了，这时一个字段都不能写上去。表单里带着用户名和余额：
	// 写上去的话，已删除的行上会重新出现用户名（主用户不能再用这个名字建成员），余额还会在下一次清算时
	// 再归主用户一次，凭空多出一笔。
	racing := env.newMember(owner, "m-racing")
	allocated := env.as(owner).call("POST", "/api/sub-user/quota", map[string]interface{}{"id": racing.Id, "action": "allocate", "quota": 300})
	require.True(t, allocated.Success, allocated.Raw)
	totalBefore := env.reload(owner.Id).Quota + 300
	form = env.getUserAsAdmin(root, racing.Id)
	require.EqualValues(t, 300, form["quota"], "表单里带着读到的余额")
	form["display_name"] = "Saved too late"
	env.beforeNextUserUpdate(func(*gorm.DB) { manage(racing.Id, "delete") })
	saved = env.putUser(root, form)
	require.False(t, saved.Success, saved.Raw)
	require.Equal(t, removed, saved.Message)
	racingRow := env.reload(racing.Id)
	require.Equal(t, common.UserStatusDeleted, racingRow.Status)
	require.True(t, strings.HasPrefix(racingRow.Username, "deleted_"), "用户名没有被写回去：%s", racingRow.Username)
	require.Zero(t, racingRow.Quota, "余额没有被写回去")
	require.NotEqual(t, "Saved too late", racingRow.DisplayName)
	require.NoError(t, model.SettleSubUserDebts(owner.Id))
	require.Equal(t, totalBefore, env.reload(owner.Id).Quota, "删除时收回的 300 只归了主用户一次")
	// 这个用户名可以再用。
	again := env.as(owner).call("POST", "/api/sub-user/", map[string]string{"username": "m-racing", "password": consolePassword})
	require.True(t, again.Success, again.Raw)

	// 同样的时序发生在管理员的启用和禁用上：已删除的成员不会被改回来。
	for _, action := range []string{"disable", "enable"} {
		target := env.newMember(owner, "m-"+action)
		env.beforeNextUserUpdate(func(*gorm.DB) { manage(target.Id, "delete") })
		result = env.as(root).call("POST", "/api/user/manage", map[string]string{"username": "m-" + action, "action": action})
		require.False(t, result.Success, "%s: %s", action, result.Raw)
		require.Equal(t, removed, result.Message, action)
		targetRow := env.reload(target.Id)
		require.Equal(t, common.UserStatusDeleted, targetRow.Status, action)
		require.True(t, strings.HasPrefix(targetRow.Username, "deleted_"), action)
	}
	require.Len(t, env.listMembers(owner, "").List, 4, "列表里只有没有删除的成员")

	// 6. 主用户（不是成员）的保存行为不变：状态仍然可以从这里改。
	solo := env.addUser("solo", common.RoleCommonUser)
	result = env.as(root).call("PUT", "/api/user/", map[string]interface{}{"id": solo.Id, "status": common.UserStatusDisabled})
	require.True(t, result.Success, result.Raw)
	require.Equal(t, common.UserStatusDisabled, env.reload(solo.Id).Status)
	// 已经删除的主用户，管理员仍然可以用启用把状态改回来（原有的行为，这次的限制只针对成员）。
	result = env.as(root).call("POST", "/api/user/manage", map[string]string{"username": "solo", "action": "delete"})
	require.True(t, result.Success, result.Raw)
	deletedSolo := env.reload(solo.Id)
	require.Equal(t, common.UserStatusDeleted, deletedSolo.Status)
	result = env.as(root).call("POST", "/api/user/manage", map[string]string{"username": deletedSolo.Username, "action": "enable"})
	require.True(t, result.Success, result.Raw)
	require.Equal(t, common.UserStatusEnabled, env.reload(solo.Id).Status)
}

// 发布期间的一个时序：后台的表单在主节点加列之前打开（由先启动的新版本实例提供数据），
// 在加列之后才保存。保存时带回来的是加列之前读到的内容，不能因此把席位改掉。
func TestStaleAdminFormsSavedAfterMigration(t *testing.T) {
	env := newConsoleEnv(t)
	// 探测到“还没有就绪”之后，这个实例在间隔之内不会再查。
	oldInterval := model.SubUserSchemaProbeInterval
	model.SubUserSchemaProbeInterval = time.Hour
	t.Cleanup(func() { model.SubUserSchemaProbeInterval = oldInterval })
	dropSubUserColumns(t, env.db)
	for _, row := range []map[string]interface{}{
		{"id": 1, "username": "root", "password": "x", "display_name": "root", "role": common.RoleRootUser, "status": common.UserStatusEnabled, "access_token": "access-root", "aff_code": "aff-root", "group": "Start"},
		{"id": 2, "username": "customer", "password": "x", "display_name": "customer", "role": common.RoleCommonUser, "status": common.UserStatusEnabled, "access_token": "access-customer", "aff_code": "aff-customer", "group": "Start"},
	} {
		require.NoError(t, env.db.Table("users").Create(row).Error)
	}
	require.NoError(t, env.db.Table("group_configs").Create(map[string]interface{}{"id": 1, "group_key": "Start", "display_name": "Start", "discount": 1}).Error)
	root := env.withToken("Bearer access-root")

	// 加列之前打开两个表单。
	userForm := root.get("/api/user/2")
	require.True(t, userForm.Success, userForm.Raw)
	// 席位读出来是 -1（按等级），不是 0（0 的意思是“这个账号没有席位”）。
	require.Contains(t, userForm.Raw, `"sub_user_seats":-1`)
	var staleUser map[string]interface{}
	userForm.decode(t, &staleUser)
	tierForm := root.get("/api/group-config/")
	require.True(t, tierForm.Success, tierForm.Raw)
	// 等级的席位这时还不存在：响应里没有这个字段，而不是一个 0。
	require.NotContains(t, tierForm.Raw, "sub_user_seats")
	var staleTiers []map[string]interface{}
	tierForm.decode(t, &staleTiers)
	require.Len(t, staleTiers, 1)

	// 主节点完成迁移：加列，写入各等级的默认席位。
	require.NoError(t, env.db.AutoMigrate(&model.User{}, &model.GroupConfig{}))
	require.NoError(t, model.SeedSubUserSeatDefaults(env.db))
	var tier model.GroupConfig
	require.NoError(t, env.db.First(&tier, 1).Error)
	require.Equal(t, 2, tier.SubUserSeats)
	// 这个实例还不知道表结构已经就绪时保存，和知道之后保存，结果都应当一样。
	require.False(t, model.SubUserSchemaReady(), "间隔之内不重新探测")
	rounds := []struct{ label, when string }{
		{"A", "刚加完列，这个实例还不知道"},
		{"B", "这个实例确认表结构就绪之后"},
	}
	for _, round := range rounds {
		staleUser["display_name"] = "Customer " + round.label
		saved := root.call("PUT", "/api/user/", staleUser)
		require.True(t, saved.Success, "%s: %s", round.when, saved.Raw)
		staleTiers[0]["display_name"] = "Start " + round.label
		saved = root.call("PUT", "/api/group-config/", staleTiers[0])
		require.True(t, saved.Success, "%s: %s", round.when, saved.Raw)

		customer := env.reload(2)
		require.Equal(t, "Customer "+round.label, customer.DisplayName, round.when)
		require.Equal(t, model.SubUserSeatsFollowTier, customer.SubUserSeats, "%s：账号的席位仍然是按等级", round.when)
		require.Zero(t, customer.ParentId, round.when)
		require.NoError(t, env.db.First(&tier, 1).Error)
		require.Equal(t, "Start "+round.label, tier.DisplayName, round.when)
		require.Equal(t, 2, tier.SubUserSeats, "%s：等级的默认席位没有被清掉", round.when)

		// 过了探测间隔，这个实例重新探测到表结构。
		model.SubUserSchemaProbeInterval = 0
		require.True(t, model.SubUserSchemaReady())
	}
	// 就绪之后读到的是真实的值。
	require.Contains(t, root.get("/api/group-config/").Raw, `"sub_user_seats":2`)
	require.Contains(t, root.get("/api/user/2").Raw, `"sub_user_seats":-1`)
}

// 等级配置的读取接口先问表结构是否就绪、再读。发布期间的一个时序：读的时候各等级的默认席位还没有写入
// （这一列刚加上，读到的是 0），读完主节点正好完成迁移。响应里不能带着这个 0：后台的表单会把它带回来保存，
// 主节点刚写入的默认席位就被清成 0。
func TestGroupConfigReadDuringMigrationOmitsSeats(t *testing.T) {
	// 余额流水表是主节点最后才建的：它不在，表结构就还没有就绪。
	env := newConsoleEnv(t, notMigrated{&model.SubUserTransfer{}})
	oldInterval := model.SubUserSchemaProbeInterval
	model.SubUserSchemaProbeInterval = 0 // 每次都重新探测
	t.Cleanup(func() { model.SubUserSchemaProbeInterval = oldInterval })
	root := env.addUser("root", common.RoleRootUser)
	require.NoError(t, env.db.Create(&model.GroupConfig{GroupKey: "Start", DisplayName: "Start", Discount: 1}).Error)
	require.False(t, model.SubUserSchemaReady())

	// 主节点在“读出等级配置”之后完成迁移：写入默认席位，建流水表。
	// 只认接口的那一次读取（按 sort_order 排序的），探测表结构时对这张表的查询不算。
	migrated := false
	require.NoError(t, env.db.Callback().Query().After("gorm:query").Register("test:finish_migration", func(tx *gorm.DB) {
		if migrated || tx.Statement.Table != "group_configs" || !strings.Contains(tx.Statement.SQL.String(), "sort_order") {
			return
		}
		migrated = true
		conn := tx.Session(&gorm.Session{NewDB: true})
		require.NoError(t, model.SeedSubUserSeatDefaults(conn))
		require.NoError(t, conn.AutoMigrate(&model.SubUserTransfer{}))
	}))
	stale := env.as(root).get("/api/group-config/")
	require.True(t, stale.Success, stale.Raw)
	require.True(t, migrated, "测试的前提：迁移在这次读取期间完成")
	require.True(t, model.SubUserSchemaReady())
	require.NotContains(t, stale.Raw, "sub_user_seats", "读的时候还没有就绪：响应里没有席位，而不是一个 0")

	// 把这次读到的内容原样保存：默认席位还在。
	var tiers []map[string]interface{}
	stale.decode(t, &tiers)
	require.Len(t, tiers, 1)
	tiers[0]["display_name"] = "Start (saved)"
	saved := env.as(root).call("PUT", "/api/group-config/", tiers[0])
	require.True(t, saved.Success, saved.Raw)
	var tier model.GroupConfig
	require.NoError(t, env.db.First(&tier, "group_key = ?", "Start").Error)
	require.Equal(t, "Start (saved)", tier.DisplayName)
	require.Equal(t, 2, tier.SubUserSeats)
	// 之后再读，读到的是真实的值。
	require.Contains(t, env.as(root).get("/api/group-config/").Raw, `"sub_user_seats":2`)
}

// 新版本的实例先于主节点启动，它对表结构的探测又出了错：表结构按“已经就绪”处理，但这是猜的，
// 等级配置的席位这一列实际上还不存在。等级配置读的是整行，列不存在也不报错，读到的席位是 0。
// 响应里不能带着这个 0（理由同上一个测试）：读取接口只认确认过的就绪。
func TestGroupConfigReadOmitsSeatsWhileReadinessIsGuessed(t *testing.T) {
	env := newConsoleEnv(t)
	root := env.addUser("root", common.RoleRootUser)
	require.NoError(t, env.db.Create(&model.GroupConfig{GroupKey: "Start", DisplayName: "Start", Discount: 1}).Error)
	dropSubUserColumns(t, env.db)
	// 探测的第一条查询（点名 users 的两列新列）一直出错：这个实例得不到明确的答案。
	probes := 0
	require.NoError(t, env.db.Callback().Query().Before("gorm:query").Register("test:failing_probe", func(tx *gorm.DB) {
		if selects := tx.Statement.Selects; len(selects) == 2 && selects[0] == "parent_id" {
			probes++
			_ = tx.AddError(errors.New("unexpected EOF"))
		}
	}))
	require.True(t, model.SubUserSchemaReady(), "探测出错、从来没有得到过答案：按已经就绪处理")
	require.False(t, model.SubUserSchemaConfirmed())
	require.Positive(t, probes)

	listed := env.as(root).get("/api/group-config/")
	require.True(t, listed.Success, listed.Raw)
	require.Contains(t, listed.Raw, `"group_key":"Start"`)
	require.NotContains(t, listed.Raw, "sub_user_seats")

	// 探测恢复、主节点迁移完成之后，读到的是真实的值。
	require.NoError(t, env.db.Callback().Query().Remove("test:failing_probe"))
	require.NoError(t, env.db.AutoMigrate(&model.User{}, &model.GroupConfig{}))
	require.NoError(t, model.SeedSubUserSeatDefaults(env.db))
	require.Eventually(t, model.SubUserSchemaConfirmed, 10*time.Second, 50*time.Millisecond)
	require.Contains(t, env.as(root).get("/api/group-config/").Raw, `"sub_user_seats":2`)
}

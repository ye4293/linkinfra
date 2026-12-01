package model

import (
	"strings"
	"testing"

	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/redistest"
	"github.com/stretchr/testify/require"
)

// 有了子用户之后，删除用户、改分组、设置席位这几个模型层函数的行为。
// 接口层的测试在 router/sub_user_existing_api_test.go。

// withLoginIdentity 给测试账号填上能用来登录的东西：密码、邮箱、第三方登录的账号 id。
func withLoginIdentity(user *User) {
	user.Password = "hash-of-" + user.Username
	user.Email = user.Username + "@example.com"
	user.GitHubId = "gh-" + user.Username
	user.GoogleId = "google-" + user.Username
}

// requireLoginIdentityCleared 确认一个被删除的子用户的行上没有留下能用来登录的东西，
// 而记账用的字段（归属）还在。oldAccessToken 是删除之前的 access token。
func requireLoginIdentityCleared(t *testing.T, row User, oldAccessToken string) {
	t.Helper()
	require.Equal(t, common.UserStatusDeleted, row.Status)
	require.True(t, strings.HasPrefix(row.Username, "deleted_"), row.Username)
	require.Empty(t, row.Password, "密码")
	require.Empty(t, row.Email, "邮箱")
	require.Empty(t, row.GitHubId, "GitHub 账号")
	require.Empty(t, row.GoogleId, "谷歌账号")
	// access token 换成了一个新的随机值：这一列有唯一索引，不能都清成空的。
	require.Len(t, row.AccessToken, 32)
	require.NotEqual(t, oldAccessToken, row.AccessToken)
	require.NotZero(t, row.ParentId, "归属还在")
}

// 删除子用户：剩下的余额在同一个事务里归到主用户，流水里记的是删除之前的用户名。
func TestDeleteSubUserReturnsBalanceToOwner(t *testing.T) {
	db := newTransferTestDB(t)
	fake := redistest.Use(t)
	owner := addTestUser(t, db, 1, "owner", withQuota(1000))
	rich := addTestUser(t, db, 2, "rich", childOf(owner.Id), withQuota(300), withLoginIdentity)
	debtor := addTestUser(t, db, 3, "debtor", childOf(owner.Id), withQuota(-80))
	empty := addTestUser(t, db, 4, "empty", childOf(owner.Id), withLoginIdentity)
	bystander := addTestUser(t, db, 5, "bystander", childOf(owner.Id), withQuota(40), withLoginIdentity)
	fake.Set("user_quota:1", "1000")
	fake.Set("user_quota:2", "300")
	total := familyTotal(t, db, owner.Id)
	bystanderBefore := reloadTestUser(t, db, bystander.Id)

	// 余额为正：收回主用户。
	require.NoError(t, DeleteUserById(rich.Id))
	row := reloadTestUser(t, db, rich.Id)
	require.Equal(t, common.UserStatusDeleted, row.Status)
	require.Contains(t, row.Username, "deleted_")
	require.Zero(t, row.Quota)
	require.Equal(t, owner.Id, row.ParentId, "归属不变，主用户仍然能查它的日志")
	// 子用户不管是谁删的，登录信息都清掉（管理员从这里删，主用户从 DeleteSubUser 删）。
	requireLoginIdentityCleared(t, row, rich.AccessToken)
	require.EqualValues(t, 1300, quotaOf(t, db, owner.Id))
	// 余额缓存立即是新的值。
	cached, _ := fake.Get("user_quota:1")
	require.Equal(t, "1300", cached)
	cached, _ = fake.Get("user_quota:2")
	require.Equal(t, "0", cached)

	// 余额为负：记为主用户的欠款。
	require.NoError(t, DeleteUserById(debtor.Id))
	require.Zero(t, quotaOf(t, db, debtor.Id))
	require.EqualValues(t, 1220, quotaOf(t, db, owner.Id))

	// 余额为 0：不写流水。没有余额可动，登录信息照样清掉。
	require.NoError(t, DeleteUserById(empty.Id))
	requireLoginIdentityCleared(t, reloadTestUser(t, db, empty.Id), empty.AccessToken)

	transfers := transfersOf(t, db, owner.Id)
	require.Equal(t, [][4]int64{
		{2, SubUserTransferReclaimDeleted, 300, 0},
		{3, SubUserTransferSettleDebt, 80, 0},
	}, transferSummary(transfers))
	require.Equal(t, "rich", transfers[0].Username, "流水里是删除之前的用户名")
	require.Equal(t, "debtor", transfers[1].Username)
	require.Equal(t, total, familyTotal(t, db, owner.Id), "删除不改变一家的余额总和")
	// 没有被删除的子用户不受影响。
	require.Equal(t, bystanderBefore, reloadTestUser(t, db, bystander.Id))

	// 删除之后才到账的扣费（进行中的请求结算）：由清算记到主用户头上。
	require.NoError(t, db.Model(&User{}).Where("id = ?", rich.Id).Update("quota", -25).Error)
	require.NoError(t, SettleSubUserDebts(owner.Id))
	require.Zero(t, quotaOf(t, db, rich.Id))
	require.EqualValues(t, 1195, quotaOf(t, db, owner.Id))

	// 再删一次已经删除的子用户不报错，也不重复退钱。
	require.NoError(t, DeleteUserById(rich.Id))
	require.EqualValues(t, 1195, quotaOf(t, db, owner.Id))
}

// 删除时余额刚好被别的请求改了：归零的 UPDATE 改不到行，这次不动余额，留给之后的清算。
func TestDeleteSubUserWhileBalanceChanges(t *testing.T) {
	db := newTransferTestDB(t)
	owner := addTestUser(t, db, 1, "owner", withQuota(1000))
	member := addTestUser(t, db, 2, "member", childOf(owner.Id), withQuota(300), withLoginIdentity)
	// 读到 300 之后又有一笔 50 的扣费落库。
	beforeNextUserUpdate(t, db, "UPDATE users SET quota = quota - 50 WHERE id = ?", member.Id)

	require.NoError(t, DeleteUserById(member.Id))
	requireLoginIdentityCleared(t, reloadTestUser(t, db, member.Id), member.AccessToken)
	require.EqualValues(t, 250, quotaOf(t, db, member.Id))
	require.EqualValues(t, 1000, quotaOf(t, db, owner.Id))
	// 之后的清算把剩下的 250 归到主用户，一分不多一分不少。
	require.NoError(t, SettleSubUserDebts(owner.Id))
	require.Zero(t, quotaOf(t, db, member.Id))
	require.EqualValues(t, 1250, quotaOf(t, db, owner.Id))
}

// 还有成员的主用户不能删除；成员都删除之后可以。
func TestDeleteOwnerRequiresNoSubUsersLeft(t *testing.T) {
	db := newTransferTestDB(t)
	owner := addTestUser(t, db, 1, "owner", withQuota(1000))
	active := addTestUser(t, db, 2, "active", childOf(owner.Id))
	paused := addTestUser(t, db, 3, "paused", childOf(owner.Id), func(u *User) { u.Status = common.UserStatusDisabled })
	addTestUser(t, db, 4, "gone", childOf(owner.Id), func(u *User) { u.Status = common.UserStatusDeleted })
	solo := addTestUser(t, db, 10, "solo", withLoginIdentity)
	before := allUserRows(t, db)

	require.ErrorIs(t, DeleteUserById(owner.Id), ErrUserHasSubUsers)
	require.ErrorIs(t, (&User{Id: owner.Id}).Delete(), ErrUserHasSubUsers)
	require.Equal(t, before, allUserRows(t, db))

	// 只剩被禁用的成员：仍然不能删。
	require.NoError(t, DeleteUserById(active.Id))
	require.ErrorIs(t, DeleteUserById(owner.Id), ErrUserHasSubUsers)
	// 成员都删除了：可以删。
	require.NoError(t, DeleteUserById(paused.Id))
	require.NoError(t, DeleteUserById(owner.Id))
	require.Equal(t, common.UserStatusDeleted, reloadTestUser(t, db, owner.Id).Status)

	// 没有子用户的账号照常删除；不存在的账号不报错（与原来一样，UPDATE 改不到行）。
	// 主用户的删除与原来一样只改用户名和状态，邮箱、密码这些不动。
	require.NoError(t, DeleteUserById(solo.Id))
	deleted := reloadTestUser(t, db, solo.Id)
	require.Equal(t, common.UserStatusDeleted, deleted.Status)
	require.Contains(t, deleted.Username, "deleted_")
	deleted.Username, deleted.Status = solo.Username, solo.Status
	require.Equal(t, *solo, deleted)
	require.NoError(t, DeleteUserById(999))
	require.Error(t, DeleteUserById(0))
}

// 主用户的行不存在的子用户（只可能来自直接改库）：可以删除，余额没有地方可退，留在原处。
func TestDeleteOrphanSubUser(t *testing.T) {
	db := newTransferTestDB(t)
	orphan := addTestUser(t, db, 2, "orphan", childOf(999), withQuota(70), withLoginIdentity)
	require.NoError(t, DeleteUserById(orphan.Id))
	row := reloadTestUser(t, db, orphan.Id)
	require.Equal(t, common.UserStatusDeleted, row.Status)
	require.EqualValues(t, 70, row.Quota)
	requireLoginIdentityCleared(t, row, orphan.AccessToken)
	var count int64
	require.NoError(t, db.Model(&SubUserTransfer{}).Count(&count).Error)
	require.Zero(t, count)
}

// 批量删除：子用户，以及名下有子用户（包括已删除的）的主用户，不能批量删除。
func TestDeleteUsersByIdsRejectsTeamAccounts(t *testing.T) {
	db := newTransferTestDB(t)
	owner := addTestUser(t, db, 1, "owner")
	member := addTestUser(t, db, 2, "member", childOf(owner.Id))
	former := addTestUser(t, db, 10, "former")
	addTestUser(t, db, 11, "old", childOf(former.Id), func(u *User) { u.Status = common.UserStatusDeleted })
	plainA := addTestUser(t, db, 20, "plain-a")
	plainB := addTestUser(t, db, 21, "plain-b")
	before := allUserRows(t, db)

	for name, ids := range map[string][]int{
		"子用户": {member.Id}, "子用户和普通账号": {plainA.Id, member.Id},
		"带着成员的主用户": {owner.Id}, "成员都已删除的主用户": {former.Id, plainA.Id},
	} {
		require.ErrorIs(t, DeleteUsersByIds(ids), ErrTeamAccountsBatchDelete, name)
		require.Equal(t, before, allUserRows(t, db), name)
	}
	require.NoError(t, DeleteUsersByIds([]int{plainA.Id, plainB.Id}))
	require.EqualValues(t, int64(len(before)-2), countUsers(t, db))
	// 原有的行为不变：有不存在的 id 时报错（存在的那些已经删掉）。
	require.Error(t, DeleteUsersByIds([]int{999}))
}

// 新列还不存在时（发布期间）：删除和批量删除照常工作，席位写不了。
func TestDeleteUsersBeforeSubUserColumnsExist(t *testing.T) {
	db := newTransferTestDB(t)
	dropSubUserColumns(t, db)
	for _, row := range []map[string]interface{}{
		{"id": 1, "username": "a", "password": "x", "access_token": "at-a", "aff_code": "aff-a", "status": common.UserStatusEnabled},
		{"id": 2, "username": "b", "password": "x", "access_token": "at-b", "aff_code": "aff-b", "status": common.UserStatusEnabled},
		{"id": 3, "username": "c", "password": "x", "access_token": "at-c", "aff_code": "aff-c", "status": common.UserStatusEnabled},
	} {
		require.NoError(t, db.Table("users").Create(row).Error)
	}
	require.NoError(t, DeleteUserById(1))
	var status int
	require.NoError(t, db.Table("users").Select("status").Where("id = ?", 1).Scan(&status).Error)
	require.Equal(t, common.UserStatusDeleted, status)
	require.NoError(t, DeleteUsersByIds([]int{2, 3}))
	var count int64
	require.NoError(t, db.Table("users").Count(&count).Error)
	require.EqualValues(t, 1, count)
	require.ErrorIs(t, SetUserSubUserSeats(1, 5), ErrSubUserNotReady)
}

// 管理员给账号单独设置席位。
func TestSetUserSubUserSeats(t *testing.T) {
	db := newSubUserTestDB(t)
	owner := addTestUser(t, db, 1, "owner")
	member := addTestUser(t, db, 2, "member", childOf(owner.Id))
	other := addTestUser(t, db, 3, "other")

	for _, seats := range []int{5, 0, SubUserSeatsFollowTier, SubUserSeatsMax} {
		require.NoError(t, SetUserSubUserSeats(owner.Id, seats))
		require.Equal(t, seats, reloadTestUser(t, db, owner.Id).SubUserSeats)
	}
	before := allUserRows(t, db)
	var known *SubUserError
	for _, seats := range []int{-2, -100, SubUserSeatsMax + 1} {
		require.ErrorAs(t, SetUserSubUserSeats(owner.Id, seats), &known, "seats=%d", seats)
	}
	require.ErrorIs(t, SetUserSubUserSeats(member.Id, 3), ErrSubUserHasNoSeats)
	require.Error(t, SetUserSubUserSeats(999, 3))
	require.Equal(t, before, allUserRows(t, db))
	// 只动了这一个账号的这一列。
	require.Equal(t, SubUserSeatsFollowTier, reloadTestUser(t, db, other.Id).SubUserSeats)
}

// 管理员改了主用户的分组：它和名下子用户的分组缓存立即失效，子用户行上的分组跟着改。
func TestOnUserGroupChanged(t *testing.T) {
	db := newSubUserTestDB(t)
	fake := redistest.Use(t)
	owner := addTestUser(t, db, 1, "owner")
	member := addTestUser(t, db, 2, "member", childOf(owner.Id))
	stranger := addTestUser(t, db, 3, "solo")
	for _, id := range []int{owner.Id, member.Id, stranger.Id} {
		group, err := CacheGetUserGroup(id)
		require.NoError(t, err)
		require.Equal(t, "Start", group)
	}

	require.NoError(t, db.Model(&User{}).Where("id = ?", owner.Id).Update("group", "Scale").Error)
	OnUserGroupChanged(owner.Id, "Scale")
	for _, id := range []int{owner.Id, member.Id} {
		group, err := CacheGetUserGroup(id)
		require.NoError(t, err)
		require.Equal(t, "Scale", group, "user %d", id)
	}
	require.Equal(t, "Scale", reloadTestUser(t, db, member.Id).Group)
	require.Equal(t, "Start", reloadTestUser(t, db, stranger.Id).Group)
	_, ok := fake.Get("user_group:v2:3")
	require.True(t, ok, "别的用户的缓存不受影响")
}

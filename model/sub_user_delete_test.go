package model

import (
	"testing"

	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/redistest"
	"github.com/stretchr/testify/require"
)

// 主用户删除自己名下的子用户（DeleteSubUser）。
// 管理员从通用接口删除子用户的测试在 sub_user_existing_test.go，接口层的测试在 router/sub_user_test.go。

// 删除：余额归到主用户并写流水，行留着但登录信息清掉，席位空出，缓存立即更新，两边各有一条日志。
func TestDeleteSubUser(t *testing.T) {
	db := newTransferTestDB(t)
	fake := redistest.Use(t)
	owner := addTestUser(t, db, 1, "owner", withQuota(1000))
	rich := addTestUser(t, db, 11, "rich", childOf(owner.Id), withQuota(300), withLoginIdentity, func(u *User) {
		u.UsedQuota, u.RequestCount = 70, 4
	})
	debtor := addTestUser(t, db, 12, "debtor", childOf(owner.Id), withQuota(-80))
	empty := addTestUser(t, db, 13, "empty", childOf(owner.Id))
	bystander := addTestUser(t, db, 14, "bystander", childOf(owner.Id), withQuota(40), withLoginIdentity)
	fake.Set("user_quota:1", "1000")
	fake.Set("user_quota:11", "300")
	fake.Set("user_enabled:v2:11", "1")
	fake.Set("user_enabled:v2:14", "1")
	total := familyTotal(t, db, owner.Id)
	bystanderBefore := reloadTestUser(t, db, bystander.Id)

	// 余额为正：收回主用户。
	result, err := DeleteSubUser(owner.Id, rich.Id)
	require.NoError(t, err)
	require.Equal(t, SubUserDeleteResult{
		// 返回的是删除之前的样子。
		Member: &SubUserView{
			Id: rich.Id, Username: "rich", DisplayName: "rich", Email: "rich@example.com",
			Status: common.UserStatusEnabled, Quota: 300, UsedQuota: 70, RequestCount: 4,
		},
		OwnerQuota: 1300,
		Returned:   300,
	}, *result)
	row := reloadTestUser(t, db, rich.Id)
	requireLoginIdentityCleared(t, row, rich.AccessToken)
	// 行留着，记账用的字段不动：归属、累计消费、请求数。
	require.Equal(t, owner.Id, row.ParentId)
	require.EqualValues(t, 70, row.UsedQuota)
	require.Equal(t, 4, row.RequestCount)
	require.Zero(t, row.Quota)
	require.EqualValues(t, 1300, quotaOf(t, db, owner.Id))
	// 缓存：两边的余额立即是新的值，“是否可用”的缓存清掉。别的成员的缓存不动。
	cached, _ := fake.Get("user_quota:1")
	require.Equal(t, "1300", cached)
	cached, _ = fake.Get("user_quota:11")
	require.Equal(t, "0", cached)
	_, found := fake.Get("user_enabled:v2:11")
	require.False(t, found)
	_, found = fake.Get("user_enabled:v2:14")
	require.True(t, found)
	// 令牌鉴权问到的也是“不可用”，并且是重新查库得到的。
	enabled, err := CacheIsUserEnabled(rich.Id)
	require.NoError(t, err)
	require.False(t, enabled)

	// 余额为负：记为主用户的欠款。
	result, err = DeleteSubUser(owner.Id, debtor.Id)
	require.NoError(t, err)
	require.EqualValues(t, -80, result.Returned)
	require.EqualValues(t, 1220, result.OwnerQuota)
	require.EqualValues(t, -80, result.Member.Quota)
	require.Zero(t, quotaOf(t, db, debtor.Id))
	require.EqualValues(t, 1220, quotaOf(t, db, owner.Id))

	// 余额为 0：不动余额，不写流水。
	result, err = DeleteSubUser(owner.Id, empty.Id)
	require.NoError(t, err)
	require.Zero(t, result.Returned)
	require.EqualValues(t, 1220, result.OwnerQuota)

	transfers := transfersOf(t, db, owner.Id)
	require.Equal(t, [][4]int64{
		{11, SubUserTransferReclaimDeleted, 300, 0},
		{12, SubUserTransferSettleDebt, 80, 0},
	}, transferSummary(transfers))
	require.Equal(t, "rich", transfers[0].Username, "流水里是删除之前的用户名")
	require.Equal(t, "debtor", transfers[1].Username)
	require.Equal(t, total, familyTotal(t, db, owner.Id), "删除不改变一家的余额总和")

	// 席位空出来了；没有被删除的成员原样不动。
	used, err := CountSubUsers(owner.Id)
	require.NoError(t, err)
	require.Equal(t, 1, used)
	require.Equal(t, bystanderBefore, reloadTestUser(t, db, bystander.Id))

	// 日志：主用户这边每次删除一条，写明了余额的去向；被删除的成员那边各一条。
	var logs []Log
	require.NoError(t, db.Order("id").Find(&logs).Error)
	type entry struct {
		UserId  int
		Type    int
		Content string
	}
	var got []entry
	for _, log := range logs {
		got = append(got, entry{log.UserId, log.Type, log.Content})
	}
	removed := "Account removed by the team owner"
	require.Equal(t, []entry{
		{owner.Id, LogTypeManage, "Removed member rich (id 11), " + common.LogQuota(300) + " returned to balance"},
		{rich.Id, LogTypeSystem, removed},
		{owner.Id, LogTypeManage, "Removed member debtor (id 12), " + common.LogQuota(80) + " charged for its overdraft"},
		{debtor.Id, LogTypeSystem, removed},
		{owner.Id, LogTypeManage, "Removed member empty (id 13)"},
		{empty.Id, LogTypeSystem, removed},
	}, got)
}

// 只能删自己名下、还没有删除的子用户。别的一律是“找不到”，什么都不改。
func TestDeleteSubUserOwnership(t *testing.T) {
	db := newTransferTestDB(t)
	owner := addTestUser(t, db, 1, "owner", withQuota(1000))
	other := addTestUser(t, db, 2, "other", withQuota(500))
	paused := addTestUser(t, db, 3, "paused", withQuota(500), func(u *User) { u.Status = common.UserStatusDisabled })
	mine := addTestUser(t, db, 11, "mine", childOf(owner.Id), withQuota(40), withLoginIdentity)
	gone := addTestUser(t, db, 12, "gone", childOf(owner.Id), withQuota(15), func(u *User) { u.Status = common.UserStatusDeleted })
	theirs := addTestUser(t, db, 21, "theirs", childOf(other.Id), withQuota(60), withLoginIdentity)
	ofPaused := addTestUser(t, db, 31, "ofpaused", childOf(paused.Id), withQuota(5))
	before := allUserRows(t, db)

	// 已经删除的、别人名下的、主用户（包括自己）、不存在的 id。
	for _, id := range []int{gone.Id, theirs.Id, other.Id, owner.Id, 999, 0, -1} {
		result, err := DeleteSubUser(owner.Id, id)
		require.ErrorIs(t, err, ErrSubUserNotFound, "id %d", id)
		require.Nil(t, result)
	}
	// 别的主用户删不了我的成员。
	_, err := DeleteSubUser(other.Id, mine.Id)
	require.ErrorIs(t, err, ErrSubUserNotFound)
	// 操作的人必须是一个启用状态的主用户：成员、被禁用的主用户、不存在的账号都不行。
	for _, parentId := range []int{mine.Id, paused.Id, 999, 0, -1} {
		for _, id := range []int{mine.Id, ofPaused.Id} {
			_, err := DeleteSubUser(parentId, id)
			require.ErrorIs(t, err, ErrSubUserOwnerUnavailable, "parent %d, id %d", parentId, id)
		}
	}
	require.Equal(t, before, allUserRows(t, db))
	var transfers int64
	require.NoError(t, db.Model(&SubUserTransfer{}).Count(&transfers).Error)
	require.Zero(t, transfers)
	var logs int64
	require.NoError(t, db.Model(&Log{}).Count(&logs).Error)
	require.Zero(t, logs)

	// 自己名下的可以删；删过之后再删就是“找不到”，不会重复退钱。
	result, err := DeleteSubUser(owner.Id, mine.Id)
	require.NoError(t, err)
	require.EqualValues(t, 40, result.Returned)
	_, err = DeleteSubUser(owner.Id, mine.Id)
	require.ErrorIs(t, err, ErrSubUserNotFound)
	require.EqualValues(t, 1040, quotaOf(t, db, owner.Id))
	// 别人的成员始终没有被动过。
	require.Equal(t, before[len(before)-2], reloadTestUser(t, db, theirs.Id))
}

// 删除时余额刚好被别的请求改了：归零的 UPDATE 改不到行，这次不动余额，删除照常进行，
// 留在行上的余额由之后的清算归到主用户。
func TestDeleteSubUserWhileItsBalanceChanges(t *testing.T) {
	db := newTransferTestDB(t)
	owner := addTestUser(t, db, 1, "owner", withQuota(1000))
	member := addTestUser(t, db, 2, "member", childOf(owner.Id), withQuota(300), withLoginIdentity)
	// 读到 300 之后又有一笔 50 的扣费落库。
	beforeNextUserUpdate(t, db, "UPDATE users SET quota = quota - 50 WHERE id = ?", member.Id)

	result, err := DeleteSubUser(owner.Id, member.Id)
	require.NoError(t, err)
	require.Zero(t, result.Returned, "这次没有动余额")
	require.EqualValues(t, 1000, result.OwnerQuota)
	row := reloadTestUser(t, db, member.Id)
	requireLoginIdentityCleared(t, row, member.AccessToken)
	require.EqualValues(t, 250, row.Quota)
	require.EqualValues(t, 1000, quotaOf(t, db, owner.Id))
	require.Empty(t, transfersOf(t, db, owner.Id))
	// 之后的清算把剩下的 250 归到主用户，一分不多一分不少。
	require.NoError(t, SettleSubUserDebts(owner.Id))
	require.Zero(t, quotaOf(t, db, member.Id))
	require.EqualValues(t, 1250, quotaOf(t, db, owner.Id))
}

// 删除之后席位空出来，原来的用户名可以再用；被删成员的邮箱不再占着。
func TestDeleteSubUserFreesSeatAndIdentity(t *testing.T) {
	db := newTransferTestDB(t)
	owner := addTestUser(t, db, 1, "owner", withQuota(1000))
	grantSeats(t, db, owner.Id, 1)
	first, err := CreateSubUser(owner.Id, "alice", testMemberPassword, "", 100)
	require.NoError(t, err)
	require.NoError(t, db.Model(&User{}).Where("id = ?", first.Id).Update("email", "alice@example.com").Error)
	_, err = CreateSubUser(owner.Id, "bob", testMemberPassword, "", 0)
	require.ErrorIs(t, err, ErrSubUserSeatsFull)

	_, err = DeleteSubUser(owner.Id, first.Id)
	require.NoError(t, err)
	require.False(t, IsEmailAlreadyTaken("alice@example.com"), "邮箱可以重新注册")
	// 同一个用户名再建一个：是一个新的账号，余额从 0 开始，旧账号的行还在。
	second, err := CreateSubUser(owner.Id, "alice", testMemberPassword, "", 0)
	require.NoError(t, err)
	require.NotEqual(t, first.Id, second.Id)
	require.Zero(t, second.Quota)
	require.EqualValues(t, 1000, quotaOf(t, db, owner.Id), "划出去的 100 随删除回来了")
	require.Equal(t, common.UserStatusDeleted, reloadTestUser(t, db, first.Id).Status)
	// 旧密码登录到的是新账号，不是被删除的那个。
	login := User{Username: "alice", Password: testMemberPassword}
	require.NoError(t, login.ValidateAndFill())
	require.Equal(t, second.Id, login.Id)
}

// 表结构还没有准备好时（发布期间）：还不可用，不去碰还不存在的列。
func TestDeleteSubUserBeforeSchemaReady(t *testing.T) {
	db := newTransferTestDB(t)
	owner := addTestUser(t, db, 1, "owner", withQuota(1000))
	plain := addTestUser(t, db, 2, "plain", withQuota(50))
	dropSubUserColumns(t, db)
	before := allUserRows(t, db)

	_, err := DeleteSubUser(owner.Id, plain.Id)
	require.ErrorIs(t, err, ErrSubUserNotReady)
	require.Equal(t, before, allUserRows(t, db))
}

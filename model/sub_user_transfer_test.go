package model

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"sync"
	"testing"
	"time"

	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/redistest"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// 子用户余额的测试：划拨、回收、清算和流水。

func newTransferTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	return setupTestDB(t, &User{}, &GroupConfig{}, &Log{}, &Option{}, &SubUserTransfer{})
}

func withQuota(quota int64) func(*User) {
	return func(user *User) { user.Quota = quota }
}

func quotaOf(t *testing.T, db *gorm.DB, id int) int64 {
	t.Helper()
	return reloadTestUser(t, db, id).Quota
}

func allUserRows(t *testing.T, db *gorm.DB) []User {
	t.Helper()
	var rows []User
	require.NoError(t, db.Order("id").Find(&rows).Error)
	return rows
}

// familyTotal 是主用户和名下全部子用户（包括已删除的）的余额之和。
// 划拨、回收和清算都不应该改变它。
func familyTotal(t *testing.T, db *gorm.DB, parentId int) int64 {
	t.Helper()
	var total int64
	require.NoError(t, db.Model(&User{}).Where("id = ? OR parent_id = ?", parentId, parentId).
		Select("COALESCE(SUM(quota), 0)").Scan(&total).Error)
	return total
}

func transfersOf(t *testing.T, db *gorm.DB, parentId int) []SubUserTransfer {
	t.Helper()
	var transfers []SubUserTransfer
	require.NoError(t, db.Where("parent_id = ?", parentId).Order("id").Find(&transfers).Error)
	return transfers
}

// transferSummary 把流水压成便于比较的形式：子用户 id、类型、额度、操作人。
func transferSummary(transfers []SubUserTransfer) [][4]int64 {
	summary := make([][4]int64, 0, len(transfers))
	for _, transfer := range transfers {
		summary = append(summary, [4]int64{int64(transfer.SubUserId), int64(transfer.Type), transfer.Quota, int64(transfer.OperatorId)})
	}
	return summary
}

// beforeNextUserUpdate 让 sql 在下一条写 users 表的 UPDATE 之前执行一次，用的是同一个连接（在事务里时是同一个事务）。
// 用来模拟另一个请求在“读出余额”和“写回余额”之间改了同一行：测试库是 SQLite，没有行锁，这个窗口是开着的。
func beforeNextUserUpdate(t *testing.T, db *gorm.DB, sql string, args ...interface{}) {
	t.Helper()
	armed := true
	name := fmt.Sprintf("test:interleave:%p", &armed)
	require.NoError(t, db.Callback().Update().Before("gorm:update").Register(name, func(tx *gorm.DB) {
		if !armed || tx.Statement == nil || tx.Statement.Table != "users" {
			return
		}
		armed = false
		if err := tx.Session(&gorm.Session{NewDB: true}).Exec(sql, args...).Error; err != nil {
			t.Errorf("interleaved statement failed: %v", err)
		}
	}))
}

func TestAllocateSubUserQuota(t *testing.T) {
	db := newTransferTestDB(t)
	owner := addTestUser(t, db, 1, "owner", withQuota(1000))
	member := addTestUser(t, db, 2, "member", childOf(owner.Id))
	paused := addTestUser(t, db, 3, "paused", childOf(owner.Id), func(u *User) { u.Status = common.UserStatusDisabled })

	result, err := AllocateSubUserQuota(owner.Id, member.Id, 300)
	require.NoError(t, err)
	require.EqualValues(t, 300, result.Quota)
	require.EqualValues(t, 700, result.OwnerQuota)
	require.Equal(t, member.Id, result.Member.Id)
	require.EqualValues(t, 300, result.Member.Quota)
	require.EqualValues(t, 700, quotaOf(t, db, owner.Id))
	require.EqualValues(t, 300, quotaOf(t, db, member.Id))

	transfers := transfersOf(t, db, owner.Id)
	require.Len(t, transfers, 1)
	require.Equal(t, "member", transfers[0].Username)
	require.Positive(t, transfers[0].CreatedAt)
	require.Equal(t, [][4]int64{{2, SubUserTransferAllocate, 300, 1}}, transferSummary(transfers))

	// 两边各有一条日志。
	var logs []Log
	require.NoError(t, db.Order("id").Find(&logs).Error)
	require.Len(t, logs, 2)
	require.Equal(t, owner.Id, logs[0].UserId)
	require.Equal(t, LogTypeManage, logs[0].Type)
	require.Contains(t, logs[0].Content, "member")
	require.Equal(t, member.Id, logs[1].UserId)

	// 被禁用的子用户也可以划拨；恰好把余额划完也可以。
	_, err = AllocateSubUserQuota(owner.Id, paused.Id, 100)
	require.NoError(t, err)
	result, err = AllocateSubUserQuota(owner.Id, member.Id, 600)
	require.NoError(t, err)
	require.Zero(t, result.OwnerQuota)
	require.EqualValues(t, 900, result.Member.Quota)
	require.EqualValues(t, 1000, familyTotal(t, db, owner.Id))
	// 划拨不动已用额度这些统计。
	stored := reloadTestUser(t, db, member.Id)
	require.Zero(t, stored.UsedQuota)
	require.Zero(t, stored.TopupQuota)
	require.Zero(t, stored.GiftQuota)
}

// 被拒绝的划拨和回收不改任何余额，也不写流水。
func TestSubUserTransferRejections(t *testing.T) {
	db := newTransferTestDB(t)
	owner := addTestUser(t, db, 1, "owner", withQuota(1000))
	member := addTestUser(t, db, 2, "member", childOf(owner.Id), withQuota(200))
	removed := addTestUser(t, db, 3, "removed", childOf(owner.Id), func(u *User) { u.Status = common.UserStatusDeleted })
	other := addTestUser(t, db, 10, "other", withQuota(1000))
	theirs := addTestUser(t, db, 11, "theirs", childOf(other.Id), withQuota(200))
	disabledOwner := addTestUser(t, db, 20, "banned", withQuota(1000), func(u *User) { u.Status = common.UserStatusDisabled })
	orphan := addTestUser(t, db, 21, "orphan", childOf(disabledOwner.Id), withQuota(200))
	before := allUserRows(t, db)

	type attempt struct {
		name string
		run  func() error
		want error
	}
	allocate := func(parentId, id int, quota int64) func() error {
		return func() error { _, err := AllocateSubUserQuota(parentId, id, quota); return err }
	}
	reclaim := func(parentId, id int, quota int64, all bool) func() error {
		return func() error { _, err := ReclaimSubUserQuota(parentId, id, quota, all); return err }
	}
	attempts := []attempt{
		{"划拨 0", allocate(owner.Id, member.Id, 0), ErrSubUserInvalidAmount},
		{"划拨负数", allocate(owner.Id, member.Id, -50), ErrSubUserInvalidAmount},
		{"划拨超过余额", allocate(owner.Id, member.Id, 1001), ErrSubUserInsufficientBalance},
		{"划拨给别人的子用户", allocate(owner.Id, theirs.Id, 100), ErrSubUserNotFound},
		{"划拨给另一个主用户", allocate(owner.Id, other.Id, 100), ErrSubUserNotFound},
		{"划拨给自己", allocate(owner.Id, owner.Id, 100), ErrSubUserNotFound},
		{"划拨给已删除的子用户", allocate(owner.Id, removed.Id, 100), ErrSubUserNotFound},
		{"划拨给不存在的用户", allocate(owner.Id, 999, 100), ErrSubUserNotFound},
		{"子用户发起划拨", allocate(member.Id, theirs.Id, 100), ErrSubUserOwnerUnavailable},
		{"被禁用的主用户发起划拨", allocate(disabledOwner.Id, orphan.Id, 100), ErrSubUserOwnerUnavailable},
		{"不存在的主用户发起划拨", allocate(999, member.Id, 100), ErrSubUserOwnerUnavailable},
		{"回收 0", reclaim(owner.Id, member.Id, 0, false), ErrSubUserInvalidAmount},
		{"回收负数", reclaim(owner.Id, member.Id, -50, false), ErrSubUserInvalidAmount},
		{"回收超过子用户的余额", reclaim(owner.Id, member.Id, 201, false), ErrSubUserMemberBalanceTooLow},
		{"从别人的子用户回收", reclaim(owner.Id, theirs.Id, 100, false), ErrSubUserNotFound},
		{"从别人的子用户全部收回", reclaim(owner.Id, theirs.Id, 0, true), ErrSubUserNotFound},
		{"从另一个主用户回收", reclaim(owner.Id, other.Id, 100, false), ErrSubUserNotFound},
		{"从已删除的子用户回收", reclaim(owner.Id, removed.Id, 100, false), ErrSubUserNotFound},
		{"子用户发起回收", reclaim(member.Id, theirs.Id, 100, false), ErrSubUserOwnerUnavailable},
		{"被禁用的主用户发起回收", reclaim(disabledOwner.Id, orphan.Id, 100, false), ErrSubUserOwnerUnavailable},
	}
	for _, tc := range attempts {
		require.ErrorIs(t, tc.run(), tc.want, tc.name)
		require.Equal(t, before, allUserRows(t, db), tc.name)
	}
	var count int64
	require.NoError(t, db.Model(&SubUserTransfer{}).Count(&count).Error)
	require.Zero(t, count)
	require.NoError(t, db.Model(&Log{}).Count(&count).Error)
	require.Zero(t, count)
}

func TestReclaimSubUserQuota(t *testing.T) {
	db := newTransferTestDB(t)
	owner := addTestUser(t, db, 1, "owner", withQuota(100))
	member := addTestUser(t, db, 2, "member", childOf(owner.Id), withQuota(500))

	result, err := ReclaimSubUserQuota(owner.Id, member.Id, 200, false)
	require.NoError(t, err)
	require.EqualValues(t, 200, result.Quota)
	require.EqualValues(t, 300, result.OwnerQuota)
	require.EqualValues(t, 300, result.Member.Quota)

	// 全部收回：忽略传进来的金额。
	result, err = ReclaimSubUserQuota(owner.Id, member.Id, -7, true)
	require.NoError(t, err)
	require.EqualValues(t, 300, result.Quota)
	require.EqualValues(t, 600, result.OwnerQuota)
	require.Zero(t, result.Member.Quota)
	require.EqualValues(t, 600, quotaOf(t, db, owner.Id))
	require.Zero(t, quotaOf(t, db, member.Id))
	require.Equal(t, [][4]int64{{2, SubUserTransferReclaim, 200, 1}, {2, SubUserTransferReclaim, 300, 1}}, transferSummary(transfersOf(t, db, owner.Id)))

	// 已经没有余额了。
	_, err = ReclaimSubUserQuota(owner.Id, member.Id, 0, true)
	require.ErrorIs(t, err, ErrSubUserNothingToReclaim)
	_, err = ReclaimSubUserQuota(owner.Id, member.Id, 1, false)
	require.ErrorIs(t, err, ErrSubUserMemberBalanceTooLow)
	require.Len(t, transfersOf(t, db, owner.Id), 2)
	require.EqualValues(t, 600, familyTotal(t, db, owner.Id))

	// 两边各有一条日志（两次回收共四条）。
	var count int64
	require.NoError(t, db.Model(&Log{}).Count(&count).Error)
	require.EqualValues(t, 4, count)
}

// 余额在读出之后、写回之前被别的请求改了：带条件的 UPDATE 改不到行，整个操作不生效。
func TestSubUserTransfersDetectConcurrentBalanceChanges(t *testing.T) {
	t.Run("划拨时主用户的余额被扣掉", func(t *testing.T) {
		db := newTransferTestDB(t)
		owner := addTestUser(t, db, 1, "owner", withQuota(300))
		member := addTestUser(t, db, 2, "member", childOf(owner.Id))
		beforeNextUserUpdate(t, db, "UPDATE users SET quota = quota - 100 WHERE id = ?", owner.Id)
		_, err := AllocateSubUserQuota(owner.Id, member.Id, 250)
		require.ErrorIs(t, err, ErrSubUserInsufficientBalance)
		require.Zero(t, quotaOf(t, db, member.Id))
		require.Empty(t, transfersOf(t, db, owner.Id))
	})
	t.Run("回收时子用户的余额被扣掉", func(t *testing.T) {
		db := newTransferTestDB(t)
		owner := addTestUser(t, db, 1, "owner", withQuota(0))
		member := addTestUser(t, db, 2, "member", childOf(owner.Id), withQuota(300))
		beforeNextUserUpdate(t, db, "UPDATE users SET quota = quota - 100 WHERE id = ?", member.Id)
		_, err := ReclaimSubUserQuota(owner.Id, member.Id, 250, false)
		require.ErrorIs(t, err, ErrSubUserMemberBalanceTooLow)
		require.Zero(t, quotaOf(t, db, owner.Id))
		require.Empty(t, transfersOf(t, db, owner.Id))
	})
	t.Run("全部收回时子用户的余额被扣掉", func(t *testing.T) {
		db := newTransferTestDB(t)
		owner := addTestUser(t, db, 1, "owner", withQuota(0))
		member := addTestUser(t, db, 2, "member", childOf(owner.Id), withQuota(300))
		beforeNextUserUpdate(t, db, "UPDATE users SET quota = quota - 1 WHERE id = ?", member.Id)
		_, err := ReclaimSubUserQuota(owner.Id, member.Id, 0, true)
		require.ErrorIs(t, err, ErrSubUserBalanceChanged)
		require.Zero(t, quotaOf(t, db, owner.Id))
		require.Empty(t, transfersOf(t, db, owner.Id))
	})
	t.Run("清算时子用户的余额又变了", func(t *testing.T) {
		db := newTransferTestDB(t)
		owner := addTestUser(t, db, 1, "owner", withQuota(500))
		member := addTestUser(t, db, 2, "member", childOf(owner.Id), withQuota(-100))
		// 读到 -100 之后又有一笔 30 的扣费落库：这一轮不动它，主用户也不扣。
		beforeNextUserUpdate(t, db, "UPDATE users SET quota = quota - 30 WHERE id = ?", member.Id)
		require.NoError(t, SettleSubUserDebts(owner.Id))
		require.EqualValues(t, 500, quotaOf(t, db, owner.Id))
		require.EqualValues(t, -130, quotaOf(t, db, member.Id))
		require.Empty(t, transfersOf(t, db, owner.Id))
		// 下一轮清算按新的余额来。
		require.NoError(t, SettleSubUserDebts(owner.Id))
		require.EqualValues(t, 370, quotaOf(t, db, owner.Id))
		require.Zero(t, quotaOf(t, db, member.Id))
	})
}

// 搬钱的两个内部函数：收钱的一方不存在时返回错误，由事务回滚，出钱一方已经扣掉的余额恢复。
func TestMoveQuotaHelpersFailClosed(t *testing.T) {
	db := newTransferTestDB(t)
	owner := addTestUser(t, db, 1, "owner", withQuota(500))
	stranger := addTestUser(t, db, 2, "stranger", withQuota(500))
	// 主用户的行已经不在了的子用户。
	orphan := addTestUser(t, db, 3, "orphan", childOf(999), withQuota(500))
	before := allUserRows(t, db)

	err := db.Transaction(func(tx *gorm.DB) error { return moveQuotaToSubUser(tx, owner.Id, stranger.Id, 100) })
	require.ErrorIs(t, err, ErrSubUserNotFound)
	require.Equal(t, before, allUserRows(t, db), "不是自己的子用户：主用户扣掉的余额随事务回滚")

	err = db.Transaction(func(tx *gorm.DB) error {
		return moveQuotaFromSubUser(tx, 999, orphan.Id, 100, ErrSubUserMemberBalanceTooLow)
	})
	require.Error(t, err)
	require.Equal(t, before, allUserRows(t, db), "主用户不存在：子用户扣掉的余额随事务回滚")

	// 不是自己的子用户：一分钱也收不回来。
	err = db.Transaction(func(tx *gorm.DB) error {
		return moveQuotaFromSubUser(tx, owner.Id, stranger.Id, 100, ErrSubUserMemberBalanceTooLow)
	})
	require.ErrorIs(t, err, ErrSubUserMemberBalanceTooLow)
	require.Equal(t, before, allUserRows(t, db))
}

// beforeLockedUserRead 让 sql 在第 nth 次（从 1 数起）带行锁读 users 表之前执行一次，用的是同一个连接。
// 清算先锁主用户行、再逐个锁子用户行；这个钩子用来模拟“列出需要清算的子用户”和“锁住它”之间，
// 它的余额被别的请求改了。
func beforeLockedUserRead(t *testing.T, db *gorm.DB, nth int, sql string, args ...interface{}) {
	t.Helper()
	seen := 0
	name := fmt.Sprintf("test:locked-read:%p", &seen)
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register(name, func(tx *gorm.DB) {
		if tx.Statement == nil || tx.Statement.Table != "users" {
			return
		}
		if _, locking := tx.Statement.Clauses["FOR"]; !locking {
			return
		}
		seen++
		if seen != nth {
			return
		}
		if err := tx.Session(&gorm.Session{NewDB: true}).Exec(sql, args...).Error; err != nil {
			t.Errorf("interleaved statement failed: %v", err)
		}
	}))
}

// 列出来的时候还欠着款，锁到手的时候已经不欠了（例如一笔异步任务的退款刚刚到账）：
// 没有删除的子用户，余额为正时不归清算管，不能把它的余额收走。
func TestSettleSkipsSubUsersThatRecovered(t *testing.T) {
	db := newTransferTestDB(t)
	owner := addTestUser(t, db, 1, "owner", withQuota(500))
	member := addTestUser(t, db, 2, "member", childOf(owner.Id), withQuota(-100))
	// 第 1 次带锁的读是主用户，第 2 次是这个子用户。
	beforeLockedUserRead(t, db, 2, "UPDATE users SET quota = 20 WHERE id = ?", member.Id)

	require.NoError(t, SettleSubUserDebts(owner.Id))
	require.EqualValues(t, 500, quotaOf(t, db, owner.Id))
	require.EqualValues(t, 20, quotaOf(t, db, member.Id))
	require.Empty(t, transfersOf(t, db, owner.Id))
}

// 清算：子用户的负余额记到主用户头上，已删除子用户剩下的余额归主用户。
func TestSettleSubUserDebts(t *testing.T) {
	db := newTransferTestDB(t)
	owner := addTestUser(t, db, 1, "owner", withQuota(1000))
	deleted := func(u *User) { u.Status = common.UserStatusDeleted }
	addTestUser(t, db, 2, "in-debt", childOf(owner.Id), withQuota(-120))
	addTestUser(t, db, 3, "gone-rich", childOf(owner.Id), withQuota(80), deleted)
	addTestUser(t, db, 4, "gone-debt", childOf(owner.Id), withQuota(-30), deleted)
	addTestUser(t, db, 5, "healthy", childOf(owner.Id), withQuota(50))
	addTestUser(t, db, 6, "gone-zero", childOf(owner.Id), deleted)
	addTestUser(t, db, 7, "paused-debt", childOf(owner.Id), withQuota(-5), func(u *User) { u.Status = common.UserStatusDisabled })
	// 别的主用户和它的子用户，以及余额为负的普通主用户：都不归这里管。
	other := addTestUser(t, db, 10, "other", withQuota(1000))
	addTestUser(t, db, 11, "their-debt", childOf(other.Id), withQuota(-70))
	addTestUser(t, db, 12, "solo-debt", withQuota(-40))
	total := familyTotal(t, db, owner.Id)

	require.NoError(t, SettleSubUserDebts(owner.Id))
	quotas := map[int]int64{}
	for _, row := range allUserRows(t, db) {
		quotas[row.Id] = row.Quota
	}
	require.Equal(t, map[int]int64{
		1: 1000 - 120 + 80 - 30 - 5,
		2: 0, 3: 0, 4: 0, 5: 50, 6: 0, 7: 0,
		10: 1000, 11: -70, 12: -40,
	}, quotas)
	require.Equal(t, total, familyTotal(t, db, owner.Id), "清算不改变一家的余额总和")
	// 流水：系统执行的，操作人是 0。
	require.Equal(t, [][4]int64{
		{2, SubUserTransferSettleDebt, 120, 0},
		{3, SubUserTransferReclaimDeleted, 80, 0},
		{4, SubUserTransferSettleDebt, 30, 0},
		{7, SubUserTransferSettleDebt, 5, 0},
	}, transferSummary(transfersOf(t, db, owner.Id)))
	require.Empty(t, transfersOf(t, db, other.Id))
	// 状态不动。
	require.Equal(t, common.UserStatusDeleted, reloadTestUser(t, db, 3).Status)
	require.Equal(t, common.UserStatusDisabled, reloadTestUser(t, db, 7).Status)

	// 重复执行不再有变化。
	before := allUserRows(t, db)
	require.NoError(t, SettleSubUserDebts(owner.Id))
	require.Equal(t, before, allUserRows(t, db))
	require.Len(t, transfersOf(t, db, owner.Id), 4)

	// 不是主用户、不存在的用户、不合法的 id：什么也不做。
	for _, id := range []int{5, 12, 999, 0, -1} {
		require.NoError(t, SettleSubUserDebts(id))
	}
	require.Equal(t, before, allUserRows(t, db))
}

// 主用户的余额不够补欠款时被扣成负数；主用户被禁用、被删除时照样清算；主用户的行不存在时不动。
func TestSettleSubUserDebtsOwnerStates(t *testing.T) {
	db := newTransferTestDB(t)
	poor := addTestUser(t, db, 1, "poor", withQuota(10))
	addTestUser(t, db, 2, "poor-debt", childOf(poor.Id), withQuota(-120))
	banned := addTestUser(t, db, 10, "banned", withQuota(500), func(u *User) { u.Status = common.UserStatusDisabled })
	addTestUser(t, db, 11, "banned-debt", childOf(banned.Id), withQuota(-100))
	removed := addTestUser(t, db, 20, "removed", withQuota(500), func(u *User) { u.Status = common.UserStatusDeleted })
	addTestUser(t, db, 21, "removed-debt", childOf(removed.Id), withQuota(-100))
	addTestUser(t, db, 31, "orphan-debt", childOf(999), withQuota(-100))
	// 余额为负的普通主用户不是子用户，不归清算管。
	addTestUser(t, db, 40, "solo-debt", withQuota(-40))

	// 主用户的行不存在：直接调用也不报错，什么都不动。
	require.NoError(t, SettleSubUserDebts(999))
	require.EqualValues(t, -100, quotaOf(t, db, 31))

	settledOwners, err := SettleAllSubUserDebts()
	require.NoError(t, err)
	require.Equal(t, 4, settledOwners, "四个主用户名下有需要清算的子用户（其中一个主用户的行不存在）")
	require.EqualValues(t, -110, quotaOf(t, db, poor.Id))
	require.Zero(t, quotaOf(t, db, 2))
	require.EqualValues(t, 400, quotaOf(t, db, banned.Id))
	require.Zero(t, quotaOf(t, db, 11))
	require.EqualValues(t, 400, quotaOf(t, db, removed.Id))
	require.Zero(t, quotaOf(t, db, 21))
	require.EqualValues(t, -100, quotaOf(t, db, 31), "主用户的行不存在：没有地方可记，不动")

	// 再跑一遍：只剩下那个没有主用户的。
	settledOwners, err = SettleAllSubUserDebts()
	require.NoError(t, err)
	require.Equal(t, 1, settledOwners)
	// 余额为负的主用户不能再划拨。
	_, err = AllocateSubUserQuota(poor.Id, 2, 1)
	require.ErrorIs(t, err, ErrSubUserInsufficientBalance)
}

// 划拨和回收之前先清算：子用户的欠款先记到主用户头上。
func TestSettlementRunsBeforeTransfers(t *testing.T) {
	db := newTransferTestDB(t)
	owner := addTestUser(t, db, 1, "owner", withQuota(1000))
	member := addTestUser(t, db, 2, "member", childOf(owner.Id), withQuota(-100))
	other := addTestUser(t, db, 3, "other", childOf(owner.Id), withQuota(40))

	// 给另一个子用户划拨：欠款的那个一并清算。
	result, err := AllocateSubUserQuota(owner.Id, other.Id, 50)
	require.NoError(t, err)
	require.EqualValues(t, 850, result.OwnerQuota)
	require.Zero(t, quotaOf(t, db, member.Id))
	require.Equal(t, [][4]int64{{2, SubUserTransferSettleDebt, 100, 0}, {3, SubUserTransferAllocate, 50, 1}}, transferSummary(transfersOf(t, db, owner.Id)))

	// 欠款的子用户“全部收回”：清算之后余额是 0，没有可收的；这次失败的操作里做的清算随事务回滚。
	require.NoError(t, db.Model(&User{}).Where("id = ?", member.Id).Update("quota", -60).Error)
	_, err = ReclaimSubUserQuota(owner.Id, member.Id, 0, true)
	require.ErrorIs(t, err, ErrSubUserNothingToReclaim)
	require.EqualValues(t, -60, quotaOf(t, db, member.Id))
	require.EqualValues(t, 850, quotaOf(t, db, owner.Id))

	// 从另一个子用户回收：欠款先清算，再回收。
	result, err = ReclaimSubUserQuota(owner.Id, other.Id, 90, false)
	require.NoError(t, err)
	require.EqualValues(t, 850-60+90, result.OwnerQuota)
	require.Zero(t, quotaOf(t, db, member.Id))
	// 一家的总和：最初 1000 - 100 + 40 = 940，上面直接把余额改成 -60 相当于又消费了 60。
	require.EqualValues(t, 880, familyTotal(t, db, owner.Id))

	// 主用户的余额只够补欠款、不够再划拨时，划拨失败。
	require.NoError(t, db.Model(&User{}).Where("id = ?", owner.Id).Update("quota", 100).Error)
	require.NoError(t, db.Model(&User{}).Where("id = ?", member.Id).Update("quota", -80).Error)
	_, err = AllocateSubUserQuota(owner.Id, other.Id, 30)
	require.ErrorIs(t, err, ErrSubUserInsufficientBalance)
}

// 开着 Redis 时：划拨、回收和清算之后，转发用的余额缓存立即是新的值。
func TestSubUserTransfersRefreshQuotaCache(t *testing.T) {
	db := newTransferTestDB(t)
	fake := redistest.Use(t)
	owner := addTestUser(t, db, 1, "owner", withQuota(1000))
	member := addTestUser(t, db, 2, "member", childOf(owner.Id))
	debtor := addTestUser(t, db, 3, "debtor", childOf(owner.Id), withQuota(-200))
	fake.Set("user_quota:1", "1000")
	fake.Set("user_quota:2", "0")
	fake.Set("user_quota:3", "-200")
	cached := func(id int) string {
		t.Helper()
		value, ok := fake.Get(fmt.Sprintf("user_quota:%d", id))
		require.True(t, ok)
		return value
	}

	_, err := AllocateSubUserQuota(owner.Id, member.Id, 300)
	require.NoError(t, err)
	require.Equal(t, "500", cached(owner.Id), "先清算了 200 的欠款，再划出 300")
	require.Equal(t, "300", cached(member.Id))
	require.Equal(t, "0", cached(debtor.Id), "被清算的子用户的缓存也要刷新")

	_, err = ReclaimSubUserQuota(owner.Id, member.Id, 0, true)
	require.NoError(t, err)
	require.Equal(t, "800", cached(owner.Id))
	require.Equal(t, "0", cached(member.Id))

	require.NoError(t, db.Model(&User{}).Where("id = ?", debtor.Id).Update("quota", -50).Error)
	require.NoError(t, SettleSubUserDebts(owner.Id))
	require.Equal(t, "750", cached(owner.Id))
	require.Equal(t, "0", cached(debtor.Id))

	// 创建时同时划拨：主用户和新建子用户的缓存都是划拨之后的值；创建之前清算的子用户也刷新。
	grantSeats(t, db, owner.Id, 5)
	require.NoError(t, db.Model(&User{}).Where("id = ?", debtor.Id).Update("quota", -10).Error)
	created, err := CreateSubUser(owner.Id, "funded", testMemberPassword, "", 100)
	require.NoError(t, err)
	require.Equal(t, "640", cached(owner.Id))
	require.Equal(t, "100", cached(created.Id))
	require.Equal(t, "0", cached(debtor.Id))
}

// 随机的操作序列：一家的余额总和只因为消费而减少；流水和余额对得上。
func TestFamilyBalanceIsConserved(t *testing.T) {
	for seed := int64(1); seed <= 12; seed++ {
		t.Run(fmt.Sprintf("seed=%d", seed), func(t *testing.T) {
			db := newTransferTestDB(t)
			random := rand.New(rand.NewSource(seed))
			const initial = int64(10000)
			owner := addTestUser(t, db, 1, "owner", withQuota(initial))
			memberIds := []int{2, 3, 4, 5}
			for _, id := range memberIds {
				addTestUser(t, db, id, fmt.Sprintf("m%d", id), childOf(owner.Id))
			}
			// 另一家，不应该受到任何影响。
			addTestUser(t, db, 20, "bystander", withQuota(777))
			addTestUser(t, db, 21, "their-member", childOf(20), withQuota(-33))

			spent := map[int]int64{}
			var totalSpent int64
			spend := func(id int, amount int64) {
				require.NoError(t, db.Model(&User{}).Where("id = ?", id).Update("quota", gorm.Expr("quota - ?", amount)).Error)
				spent[id] += amount
				totalSpent += amount
			}
			for step := 0; step < 80; step++ {
				id := memberIds[random.Intn(len(memberIds))]
				amount := int64(random.Intn(900) + 1)
				var err error
				switch random.Intn(8) {
				case 0, 1:
					_, err = AllocateSubUserQuota(owner.Id, id, amount)
				case 2:
					_, err = ReclaimSubUserQuota(owner.Id, id, amount, false)
				case 3:
					_, err = ReclaimSubUserQuota(owner.Id, id, 0, true)
				case 4, 5:
					// 子用户的请求结算：按实际用量扣，可以扣成负数。
					spend(id, amount)
				case 6:
					spend(owner.Id, amount/4)
				case 7:
					if random.Intn(3) == 0 {
						// 管理员从通用接口删除了这个子用户（主用户发起的删除还没有实现）。
						require.NoError(t, db.Model(&User{}).Where("id = ?", id).Update("status", common.UserStatusDeleted).Error)
					} else {
						err = SettleSubUserDebts(owner.Id)
					}
				}
				if err != nil {
					var known *SubUserError
					require.ErrorAs(t, err, &known, "step %d", step)
				}
				require.Equal(t, initial-totalSpent, familyTotal(t, db, owner.Id), "step %d", step)
			}

			require.NoError(t, SettleSubUserDebts(owner.Id))
			require.Equal(t, initial-totalSpent, familyTotal(t, db, owner.Id))
			// 清算之后：没有欠款的子用户，已删除的子用户余额为 0。
			received := map[int]int64{}
			for _, transfer := range transfersOf(t, db, owner.Id) {
				require.Positive(t, transfer.Quota)
				switch transfer.Type {
				case SubUserTransferAllocate, SubUserTransferSettleDebt:
					received[transfer.SubUserId] += transfer.Quota
				case SubUserTransferReclaim, SubUserTransferReclaimDeleted:
					received[transfer.SubUserId] -= transfer.Quota
				default:
					t.Fatalf("unexpected transfer type %d", transfer.Type)
				}
			}
			var ownerNet int64
			for _, id := range memberIds {
				row := reloadTestUser(t, db, id)
				require.GreaterOrEqual(t, row.Quota, int64(0), "member %d", id)
				if row.Status == common.UserStatusDeleted {
					require.Zero(t, row.Quota, "member %d", id)
				}
				// 每个子用户：收到的减去花掉的，就是现在的余额。
				require.Equal(t, received[id]-spent[id], row.Quota, "member %d", id)
				ownerNet += received[id]
			}
			require.Equal(t, initial-ownerNet-spent[owner.Id], quotaOf(t, db, owner.Id))
			require.EqualValues(t, 777, quotaOf(t, db, 20))
			require.EqualValues(t, -33, quotaOf(t, db, 21))
		})
	}
}

// 并发的划拨、回收和清算：总和不变，不会互相卡死。
//
// 测试库是单连接的 SQLite，事务是一个接一个执行的。PostgreSQL 和 MySQL 上靠的是固定的加锁顺序
// （先主用户行、再子用户行），加锁的 SQL 见 TestSubUserTransferLockSQL。
func TestConcurrentSubUserTransfers(t *testing.T) {
	db := newTransferTestDB(t)
	const initial = int64(100000)
	owner := addTestUser(t, db, 1, "owner", withQuota(initial))
	memberIds := []int{2, 3, 4}
	for _, id := range memberIds {
		addTestUser(t, db, id, fmt.Sprintf("m%d", id), childOf(owner.Id), withQuota(1000))
	}
	total := familyTotal(t, db, owner.Id)

	var wg sync.WaitGroup
	for worker := 0; worker < 6; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			random := rand.New(rand.NewSource(int64(worker)))
			for i := 0; i < 25; i++ {
				id := memberIds[random.Intn(len(memberIds))]
				switch worker % 3 {
				case 0:
					_, _ = AllocateSubUserQuota(owner.Id, id, int64(random.Intn(500)+1))
				case 1:
					_, _ = ReclaimSubUserQuota(owner.Id, id, int64(random.Intn(500)+1), random.Intn(4) == 0)
				case 2:
					_ = SettleSubUserDebts(owner.Id)
				}
			}
		}(worker)
	}
	wg.Wait()
	require.Equal(t, total, familyTotal(t, db, owner.Id))
	for _, id := range append(memberIds, owner.Id) {
		require.GreaterOrEqual(t, quotaOf(t, db, id), int64(0))
	}
}

// 划拨、回收和清算靠行锁保证余额在读出和写回之间不变。SQLite 没有行锁，
// 这里确认在 PostgreSQL 和 MySQL 上锁子用户行的 SQL 带着 FOR UPDATE 和归属条件。只生成 SQL，不执行。
func TestSubUserTransferLockSQL(t *testing.T) {
	dialectors := map[string]gorm.Dialector{
		"postgres": postgres.New(postgres.Config{DSN: "host=127.0.0.1 port=1 user=u dbname=d sslmode=disable", PreferSimpleProtocol: true}),
		"mysql":    mysql.New(mysql.Config{DSN: "u:p@tcp(127.0.0.1:1)/d", SkipInitializeWithVersion: true}),
	}
	for name, dialector := range dialectors {
		t.Run(name, func(t *testing.T) {
			db, err := gorm.Open(dialector, &gorm.Config{
				DryRun: true, DisableAutomaticPing: true,
				Logger: gormlogger.Default.LogMode(gormlogger.Silent),
			})
			require.NoError(t, err)
			var statements []string
			require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:capture", func(tx *gorm.DB) {
				statements = append(statements, tx.Statement.SQL.String())
			}))
			_, _ = lockOwnedSubUser(db, 7, 9)
			require.Len(t, statements, 1)
			require.Contains(t, statements[0], "FOR UPDATE")
			require.Contains(t, statements[0], "parent_id")
		})
	}
}

// 定时清算：到点就清算，ctx 结束后退出。
func TestRunSubUserSettlement(t *testing.T) {
	db := newTransferTestDB(t)
	owner := addTestUser(t, db, 1, "owner", withQuota(500))
	addTestUser(t, db, 2, "debtor", childOf(owner.Id), withQuota(-120))

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		runSubUserSettlement(ctx, 5*time.Millisecond)
	}()
	require.Eventually(t, func() bool {
		var debtor User
		return db.Select("quota").First(&debtor, "id = ?", 2).Error == nil && debtor.Quota == 0
	}, 5*time.Second, 5*time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("settlement loop did not stop after the context was cancelled")
	}
	require.EqualValues(t, 380, quotaOf(t, db, owner.Id))
	require.Equal(t, 10*time.Minute, subUserSettlementInterval)
}

// 流水表还不存在（发布期间）：划拨报错，余额不动。
func TestSubUserTransfersNeedLedgerTable(t *testing.T) {
	db := newTransferTestDB(t)
	owner := addTestUser(t, db, 1, "owner", withQuota(1000))
	member := addTestUser(t, db, 2, "member", childOf(owner.Id), withQuota(100))
	debtor := addTestUser(t, db, 3, "debtor", childOf(owner.Id), withQuota(-10))
	// 这个实例已经确认过表结构就绪，之后流水表不见了（例如被误删）：写流水失败，整个操作回滚。
	require.True(t, subUserSchemaReady())
	require.NoError(t, db.Migrator().DropTable(&SubUserTransfer{}))
	before := allUserRows(t, db)

	var known *SubUserError
	_, err := AllocateSubUserQuota(owner.Id, member.Id, 100)
	require.Error(t, err)
	require.False(t, errors.As(err, &known), "这是内部错误，不是可以直接给用户看的那一类")
	_, err = ReclaimSubUserQuota(owner.Id, member.Id, 50, false)
	require.Error(t, err)
	require.Error(t, SettleSubUserDebts(owner.Id))
	require.Equal(t, before, allUserRows(t, db))
	require.EqualValues(t, -10, quotaOf(t, db, debtor.Id))
}

// 流水表还没有建出来（发布期间）：表结构不算就绪，余额操作返回“还不可用”，清算什么也不做。
func TestSubUserTransfersBeforeLedgerTableExists(t *testing.T) {
	db := setupTestDB(t, &User{}, &GroupConfig{}, &Log{}, &Option{})
	owner := addTestUser(t, db, 1, "owner", withQuota(1000))
	member := addTestUser(t, db, 2, "member", childOf(owner.Id), withQuota(-10))
	before := allUserRows(t, db)

	require.False(t, subUserSchemaReady())
	_, err := AllocateSubUserQuota(owner.Id, member.Id, 100)
	require.ErrorIs(t, err, ErrSubUserNotReady)
	_, err = ReclaimSubUserQuota(owner.Id, member.Id, 50, true)
	require.ErrorIs(t, err, ErrSubUserNotReady)
	_, _, err = ListSubUserTransfers(owner.Id, 0, 0, 0, 0, 1, 10)
	require.ErrorIs(t, err, ErrSubUserNotReady)
	_, err = CreateSubUser(owner.Id, "late", testMemberPassword, "", 0)
	require.ErrorIs(t, err, ErrSubUserNotReady)
	require.NoError(t, SettleSubUserDebts(owner.Id))
	settled, err := SettleAllSubUserDebts()
	require.NoError(t, err)
	require.Zero(t, settled)
	require.Equal(t, before, allUserRows(t, db))
}

func TestListSubUserTransfers(t *testing.T) {
	db := newTransferTestDB(t)
	owner := addTestUser(t, db, 1, "owner")
	other := addTestUser(t, db, 10, "other")
	rows := []SubUserTransfer{
		{ParentId: owner.Id, SubUserId: 2, Username: "a", Type: SubUserTransferAllocate, Quota: 100, OperatorId: 1, CreatedAt: 1000},
		{ParentId: owner.Id, SubUserId: 3, Username: "b", Type: SubUserTransferAllocate, Quota: 200, OperatorId: 1, CreatedAt: 2000},
		{ParentId: owner.Id, SubUserId: 2, Username: "a", Type: SubUserTransferReclaim, Quota: 40, OperatorId: 1, CreatedAt: 3000},
		{ParentId: owner.Id, SubUserId: 2, Username: "a", Type: SubUserTransferSettleDebt, Quota: 7, CreatedAt: 4000},
		{ParentId: other.Id, SubUserId: 11, Username: "theirs", Type: SubUserTransferAllocate, Quota: 999, OperatorId: 10, CreatedAt: 2500},
	}
	require.NoError(t, db.Create(&rows).Error)
	quotas := func(transfers []SubUserTransfer) []int64 {
		values := make([]int64, 0, len(transfers))
		for _, transfer := range transfers {
			values = append(values, transfer.Quota)
		}
		return values
	}
	list := func(subUserId, transferType int, start, end int64, page, pageSize int) ([]int64, int64) {
		t.Helper()
		transfers, total, err := ListSubUserTransfers(owner.Id, subUserId, transferType, start, end, page, pageSize)
		require.NoError(t, err)
		return quotas(transfers), total
	}

	// 新的在前，只有自己的。
	values, total := list(0, 0, 0, 0, 1, 10)
	require.Equal(t, []int64{7, 40, 200, 100}, values)
	require.EqualValues(t, 4, total)
	// 按子用户、按类型、按时间筛选。
	values, total = list(2, 0, 0, 0, 1, 10)
	require.Equal(t, []int64{7, 40, 100}, values)
	require.EqualValues(t, 3, total)
	values, _ = list(0, SubUserTransferAllocate, 0, 0, 1, 10)
	require.Equal(t, []int64{200, 100}, values)
	values, _ = list(0, 0, 2000, 3000, 1, 10)
	require.Equal(t, []int64{40, 200}, values)
	values, _ = list(0, 0, 3001, 0, 1, 10)
	require.Equal(t, []int64{7}, values)
	values, _ = list(0, 0, 0, 1999, 1, 10)
	require.Equal(t, []int64{100}, values)
	// 别人的子用户：查不到。
	values, total = list(11, 0, 0, 0, 1, 10)
	require.Empty(t, values)
	require.Zero(t, total)
	// 分页。
	values, total = list(0, 0, 0, 0, 2, 3)
	require.Equal(t, []int64{100}, values)
	require.EqualValues(t, 4, total)
	values, _ = list(0, 0, 0, 0, 1, 3)
	require.Equal(t, []int64{7, 40, 200}, values)

	// 主用户 id 不合法时什么也查不到。
	transfers, total, err := ListSubUserTransfers(0, 0, 0, 0, 0, 1, 10)
	require.NoError(t, err)
	require.Empty(t, transfers)
	require.NotNil(t, transfers)
	require.Zero(t, total)
}

// 创建时可以同时划拨一笔：和创建在同一个事务里，余额不够时不会留下一个没有余额的子用户。
func TestCreateSubUserWithInitialQuota(t *testing.T) {
	db := newTransferTestDB(t)
	owner := addTestUser(t, db, 1, "owner", withQuota(1000))
	grantSeats(t, db, owner.Id, 5)
	addTestUser(t, db, 2, "debtor", childOf(owner.Id), withQuota(-100))

	member, err := CreateSubUser(owner.Id, "funded", testMemberPassword, "", 400)
	require.NoError(t, err)
	require.EqualValues(t, 400, member.Quota)
	require.EqualValues(t, 400, quotaOf(t, db, member.Id))
	// 创建之前先清算了 100 的欠款。
	require.EqualValues(t, 500, quotaOf(t, db, owner.Id))
	require.Zero(t, quotaOf(t, db, 2))
	require.Equal(t, [][4]int64{{2, SubUserTransferSettleDebt, 100, 0}, {int64(member.Id), SubUserTransferAllocate, 400, 1}}, transferSummary(transfersOf(t, db, owner.Id)))
	created := reloadTestUser(t, db, member.Id)
	require.Zero(t, created.GiftQuota)
	require.Zero(t, created.TopupQuota)

	// 余额不够：整个创建不生效。
	users := countUsers(t, db)
	_, err = CreateSubUser(owner.Id, "toorich", testMemberPassword, "", 501)
	require.ErrorIs(t, err, ErrSubUserInsufficientBalance)
	require.Equal(t, users, countUsers(t, db))
	require.EqualValues(t, 500, quotaOf(t, db, owner.Id))
	require.Len(t, transfersOf(t, db, owner.Id), 2)

	// 金额不能是负数；0 表示不划拨。
	_, err = CreateSubUser(owner.Id, "negative", testMemberPassword, "", -1)
	require.ErrorIs(t, err, ErrSubUserInvalidAmount)
	require.Equal(t, users, countUsers(t, db))
	plain, err := CreateSubUser(owner.Id, "plain", testMemberPassword, "", 0)
	require.NoError(t, err)
	require.Zero(t, plain.Quota)
	require.EqualValues(t, 500, quotaOf(t, db, owner.Id))
	require.Len(t, transfersOf(t, db, owner.Id), 2)
	require.EqualValues(t, 900, familyTotal(t, db, owner.Id))
}

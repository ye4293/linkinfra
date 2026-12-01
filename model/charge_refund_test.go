package model

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/redistest"
	"github.com/stretchr/testify/require"
	"github.com/stripe/stripe-go/v78"
	"gorm.io/gorm"
)

// 套餐订单（/api/charge/create_order）退款时扣回额度的测试。
//
// 注意：这是两条 Stripe 充值链路里的一条。另一条（Checkout，/api/user/stripe/pay）的 webhook
// 不处理退款事件，退款后不会自动扣回额度，不在这里的范围内。

func newRefundTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	return setupTestDB(t, &User{}, &GroupConfig{}, &SubUserTransfer{}, &Log{}, &Option{}, &ChargeOrder{}, &AffCommissionRecord{})
}

// unit 是 1 个金额单位（1 美元）对应的额度。
func unit(t *testing.T, amount float64) int64 {
	t.Helper()
	quota := AmountToQuota(amount)
	require.Positive(t, quota)
	return quota
}

// seedPaidOrder 建一个已经支付成功的套餐订单。
func seedPaidOrder(t *testing.T, db *gorm.DB, userId int, orderId string, amount float64) {
	t.Helper()
	require.NoError(t, db.Create(&ChargeOrder{UserId: userId, AppOrderId: orderId, Status: StatusMap["success"], Amount: amount}).Error)
}

// refundOrder 模拟 Stripe 发来的 charge.refunded 事件。
func refundOrder(orderId string, userId int) error {
	return stripeChargeRefund(&stripe.Charge{
		Status:   "succeeded",
		Metadata: map[string]string{"appOrderId": orderId, "userId": strconv.Itoa(userId)},
	})
}

func orderStatus(t *testing.T, db *gorm.DB, orderId string) int {
	t.Helper()
	var order ChargeOrder
	require.NoError(t, db.Where("app_order_id = ?", orderId).First(&order).Error)
	return order.Status
}

// beforeNthUserUpdate 让 sql 在第 nth 条（从 1 数起）写 users 表的 UPDATE 之前执行一次，用的是同一个连接。
func beforeNthUserUpdate(t *testing.T, db *gorm.DB, nth int, sql string, args ...interface{}) {
	t.Helper()
	seen := 0
	name := fmt.Sprintf("test:nth-update:%p", &seen)
	require.NoError(t, db.Callback().Update().Before("gorm:update").Register(name, func(tx *gorm.DB) {
		if tx.Statement == nil || tx.Statement.Table != "users" {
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

// 没有子用户的账号：退款的行为和原来一样。
func TestChargeRefundWithoutSubUsers(t *testing.T) {
	db := newRefundTestDB(t)
	rich := addTestUser(t, db, 1, "rich", func(u *User) { u.Quota, u.TopupQuota = unit(t, 30), unit(t, 50) })
	poor := addTestUser(t, db, 2, "poor", func(u *User) { u.Quota, u.TopupQuota = unit(t, 3), unit(t, 4) })
	debtor := addTestUser(t, db, 3, "debtor", func(u *User) { u.Quota, u.TopupQuota = -unit(t, 2), unit(t, 20) })
	bystander := addTestUser(t, db, 4, "bystander", func(u *User) { u.Quota = unit(t, 9) })
	seedPaidOrder(t, db, rich.Id, "order-rich", 10)
	seedPaidOrder(t, db, poor.Id, "order-poor", 10)
	seedPaidOrder(t, db, debtor.Id, "order-debtor", 10)
	seedPaidOrder(t, db, rich.Id, "order-other", 5)

	// 余额够：余额和累计充值各减掉这笔订单的额度。
	require.NoError(t, refundOrder("order-rich", rich.Id))
	row := reloadTestUser(t, db, rich.Id)
	require.Equal(t, unit(t, 20), row.Quota)
	require.Equal(t, unit(t, 40), row.TopupQuota)
	require.Equal(t, StatusMap["refund"], orderStatus(t, db, "order-rich"))

	// 余额不够：扣到 0 为止，不产生负余额；累计充值也只减到 0。
	require.NoError(t, refundOrder("order-poor", poor.Id))
	row = reloadTestUser(t, db, poor.Id)
	require.Zero(t, row.Quota)
	require.Zero(t, row.TopupQuota)

	// 余额本来就是负的：不再往下扣。
	require.NoError(t, refundOrder("order-debtor", debtor.Id))
	row = reloadTestUser(t, db, debtor.Id)
	require.Equal(t, -unit(t, 2), row.Quota)
	require.Equal(t, unit(t, 10), row.TopupQuota)

	// 同一个事件再来一次（Stripe 会重发）：什么也不做。
	before := allUserRows(t, db)
	require.NoError(t, refundOrder("order-rich", rich.Id))
	require.Equal(t, before, allUserRows(t, db))

	// 不是成功的支付、订单号对不上、用户对不上：什么也不做，订单状态不变。
	require.NoError(t, stripeChargeRefund(&stripe.Charge{Status: "pending", Metadata: map[string]string{"appOrderId": "order-other", "userId": "1"}}))
	require.NoError(t, refundOrder("no-such-order", rich.Id))
	require.NoError(t, refundOrder("order-other", poor.Id))
	require.Equal(t, before, allUserRows(t, db))
	require.Equal(t, StatusMap["success"], orderStatus(t, db, "order-other"))
	require.Equal(t, unit(t, 9), quotaOf(t, db, bystander.Id))

	var transfers int64
	require.NoError(t, db.Model(&SubUserTransfer{}).Count(&transfers).Error)
	require.Zero(t, transfers)
}

// 主用户把充值划给子用户之后退款：主用户自己的余额不够扣时，继续从名下子用户的余额里扣。
// 否则“充值、全部划给子用户、退款”就能把钱退回去而额度照样留着用。
func TestChargeRefundClawsBackFromSubUsers(t *testing.T) {
	db := newRefundTestDB(t)
	fake := redistest.Use(t)
	owner := addTestUser(t, db, 1, "owner", func(u *User) { u.Quota, u.TopupQuota = unit(t, 1), unit(t, 10) })
	addTestUser(t, db, 2, "m-four", childOf(owner.Id), withQuota(unit(t, 4)))
	addTestUser(t, db, 3, "m-empty", childOf(owner.Id))
	addTestUser(t, db, 4, "m-gone", childOf(owner.Id), withQuota(unit(t, 2)), func(u *User) { u.Status = common.UserStatusDeleted })
	addTestUser(t, db, 5, "m-five", childOf(owner.Id), withQuota(unit(t, 5)))
	addTestUser(t, db, 6, "m-debt", childOf(owner.Id), withQuota(-unit(t, 1)))
	other := addTestUser(t, db, 10, "other", withQuota(unit(t, 100)))
	addTestUser(t, db, 11, "theirs", childOf(other.Id), withQuota(unit(t, 100)))
	seedPaidOrder(t, db, owner.Id, "order-1", 10)
	for _, id := range []int{1, 2, 5} {
		fake.Set(fmt.Sprintf("user_quota:%d", id), "stale")
	}
	total := familyTotal(t, db, owner.Id)

	require.NoError(t, refundOrder("order-1", owner.Id))
	quotas := map[int]int64{}
	for _, row := range allUserRows(t, db) {
		quotas[row.Id] = row.Quota
	}
	// 主用户的 1 先扣掉，剩下的 9 按 id 顺序从子用户正的余额里扣：4、2（已删除的也算）、再从 5 里扣 3。
	require.Equal(t, map[int]int64{
		1: 0, 2: 0, 3: 0, 4: 0, 5: unit(t, 2), 6: -unit(t, 1),
		10: unit(t, 100), 11: unit(t, 100),
	}, quotas)
	require.Zero(t, reloadTestUser(t, db, owner.Id).TopupQuota)
	require.Equal(t, total-unit(t, 10), familyTotal(t, db, owner.Id), "一共扣回的正好是这笔订单的额度")
	require.Equal(t, StatusMap["refund"], orderStatus(t, db, "order-1"))

	transfers := transfersOf(t, db, owner.Id)
	require.Equal(t, [][4]int64{
		{2, SubUserTransferRefundClawback, unit(t, 4), 0},
		{4, SubUserTransferRefundClawback, unit(t, 2), 0},
		{5, SubUserTransferRefundClawback, unit(t, 3), 0},
	}, transferSummary(transfers))
	for _, transfer := range transfers {
		require.Contains(t, transfer.Remark, "order-1")
	}
	require.Equal(t, "m-four", transfers[0].Username)
	require.Empty(t, transfersOf(t, db, other.Id))

	// 被扣的子用户和主用户各有一条日志说明原因。
	var logs []Log
	require.NoError(t, db.Order("id").Find(&logs).Error)
	logged := map[int]int{}
	for _, log := range logs {
		require.Contains(t, log.Content, "order-1")
		logged[log.UserId]++
	}
	require.Equal(t, map[int]int{1: 1, 2: 1, 4: 1, 5: 1}, logged)
	// 余额缓存刷新了。
	for id, want := range map[int]int64{1: 0, 2: 0, 5: unit(t, 2)} {
		cached, ok := fake.Get(fmt.Sprintf("user_quota:%d", id))
		require.True(t, ok)
		require.Equal(t, strconv.FormatInt(want, 10), cached, "user %d", id)
	}

	// 事件重发：不重复扣。
	before := allUserRows(t, db)
	require.NoError(t, refundOrder("order-1", owner.Id))
	require.Equal(t, before, allUserRows(t, db))
	require.Len(t, transfersOf(t, db, owner.Id), 3)
}

// 主用户自己的余额够：子用户不动。全家的余额加起来也不够：扣到没有为止，谁也不会被扣成负数。
func TestChargeRefundClawbackLimits(t *testing.T) {
	db := newRefundTestDB(t)
	rich := addTestUser(t, db, 1, "rich", func(u *User) { u.Quota, u.TopupQuota = unit(t, 12), unit(t, 20) })
	addTestUser(t, db, 2, "r-member", childOf(rich.Id), withQuota(unit(t, 8)))
	poor := addTestUser(t, db, 10, "poor", func(u *User) { u.Quota, u.TopupQuota = unit(t, 1), unit(t, 10) })
	addTestUser(t, db, 11, "p-member", childOf(poor.Id), withQuota(unit(t, 2)))
	debtor := addTestUser(t, db, 20, "debtor", func(u *User) { u.Quota, u.TopupQuota = -unit(t, 3), unit(t, 10) })
	addTestUser(t, db, 21, "d-member", childOf(debtor.Id), withQuota(unit(t, 15)))
	seedPaidOrder(t, db, rich.Id, "order-rich", 10)
	seedPaidOrder(t, db, poor.Id, "order-poor", 10)
	seedPaidOrder(t, db, debtor.Id, "order-debtor", 10)

	require.NoError(t, refundOrder("order-rich", rich.Id))
	require.Equal(t, unit(t, 2), quotaOf(t, db, rich.Id))
	require.Equal(t, unit(t, 8), quotaOf(t, db, 2), "主用户的余额够扣时不动子用户")
	require.Empty(t, transfersOf(t, db, rich.Id))

	require.NoError(t, refundOrder("order-poor", poor.Id))
	require.Zero(t, quotaOf(t, db, poor.Id))
	require.Zero(t, quotaOf(t, db, 11))
	require.Equal(t, [][4]int64{{11, SubUserTransferRefundClawback, unit(t, 2), 0}}, transferSummary(transfersOf(t, db, poor.Id)))

	// 主用户欠着款：它的余额不再往下扣，整笔从子用户扣。
	require.NoError(t, refundOrder("order-debtor", debtor.Id))
	require.Equal(t, -unit(t, 3), quotaOf(t, db, debtor.Id))
	require.Equal(t, unit(t, 5), quotaOf(t, db, 21))
}

// 扣子用户时它的余额刚好被别的请求扣掉了一部分：这次不动它（不会扣成负数，也不会多扣）。
func TestChargeRefundClawbackWhileBalanceChanges(t *testing.T) {
	db := newRefundTestDB(t)
	owner := addTestUser(t, db, 1, "owner", func(u *User) { u.TopupQuota = unit(t, 10) })
	member := addTestUser(t, db, 2, "member", childOf(owner.Id), withQuota(unit(t, 5)))
	later := addTestUser(t, db, 3, "later", childOf(owner.Id), withQuota(unit(t, 1)))
	seedPaidOrder(t, db, owner.Id, "order-1", 3)
	// 第 1 条 UPDATE 是扣主用户，第 2 条是扣这个子用户：在它之前，子用户的余额掉到了 1。
	beforeNthUserUpdate(t, db, 2, "UPDATE users SET quota = ? WHERE id = ?", unit(t, 1), member.Id)

	require.NoError(t, refundOrder("order-1", owner.Id))
	require.Equal(t, unit(t, 1), quotaOf(t, db, member.Id))
	// 接着从下一个子用户扣它有的部分。
	require.Zero(t, quotaOf(t, db, later.Id))
	require.Equal(t, [][4]int64{{3, SubUserTransferRefundClawback, unit(t, 1), 0}}, transferSummary(transfersOf(t, db, owner.Id)))
}

// 被邀请人退款时冲正邀请人的返现：邀请人把返现划给了子用户的，同样从子用户的余额里扣回。
func TestChargeRefundReversesCommissionFromSubUsers(t *testing.T) {
	db := newRefundTestDB(t)
	require.NoError(t, db.Create(&[]GroupConfig{
		{GroupKey: "Start", DisplayName: "Start", Discount: 1},
		{GroupKey: "Scale", DisplayName: "Scale", Discount: 1, SortOrder: 1, CommissionRate: 0.1},
	}).Error)
	inviter := addTestUser(t, db, 1, "inviter", func(u *User) { u.Group, u.AffCode = "Scale", "inv1" })
	invitee := addTestUser(t, db, 2, "invitee", func(u *User) { u.InviterId, u.AffCode = inviter.Id, "inv2" })
	member := addTestUser(t, db, 3, "member", childOf(inviter.Id))
	// 被邀请人充值 100，邀请人拿到 10% 的返现。
	charged := unit(t, 100)
	require.NoError(t, db.Model(&User{}).Where("id = ?", invitee.Id).Updates(map[string]interface{}{"quota": charged, "topup_quota": charged}).Error)
	seedPaidOrder(t, db, invitee.Id, "order-inv", 100)
	var commission int64
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, granted, err := GrantCommission(tx, invitee.Id, 100, charged, SourceTypeStripeCharge, "order-inv")
		commission = granted
		return err
	}))
	require.Equal(t, unit(t, 10), commission)
	require.Equal(t, commission, quotaOf(t, db, inviter.Id))
	// 邀请人把返现的大部分划给了子用户，自己只留 1。
	require.NoError(t, db.Model(&User{}).Where("id = ?", inviter.Id).Update("quota", unit(t, 1)).Error)
	require.NoError(t, db.Model(&User{}).Where("id = ?", member.Id).Update("quota", unit(t, 30)).Error)

	require.NoError(t, refundOrder("order-inv", invitee.Id))
	require.Zero(t, quotaOf(t, db, invitee.Id))
	// 返现 10：邀请人自己扣 1，子用户扣 9。
	row := reloadTestUser(t, db, inviter.Id)
	require.Zero(t, row.Quota)
	require.Zero(t, row.GiftQuota, "累计获赠减掉实际扣回的全部返现")
	require.Equal(t, unit(t, 21), quotaOf(t, db, member.Id))
	record, err := GetAffCommissionRecordBySourceNo("order-inv")
	require.NoError(t, err)
	require.Equal(t, AffCommissionStatusReversed, record.Status)
	require.Equal(t, commission, record.ReversedQuota)
	transfers := transfersOf(t, db, inviter.Id)
	require.Equal(t, [][4]int64{{3, SubUserTransferRefundClawback, unit(t, 9), 0}}, transferSummary(transfers))
	require.Contains(t, transfers[0].Remark, "order-inv")

	// 邀请人有一条返现冲正的日志（事务提交之后写的），被扣的子用户也有一条。
	var logs []Log
	require.NoError(t, db.Order("id").Find(&logs).Error)
	var reversalLogs, memberLogs int
	for _, log := range logs {
		switch {
		case log.UserId == inviter.Id && log.Type == LogTypeAffCommission && strings.Contains(log.Content, "reversed"):
			reversalLogs++
			require.Contains(t, log.Content, "order-inv")
		case log.UserId == member.Id:
			memberLogs++
		}
	}
	require.Equal(t, 1, reversalLogs)
	require.Equal(t, 1, memberLogs)
}

// 没有带着我们的订单号和用户 id 的扣款不是这条链路的（Checkout 充值的扣款被退款时，同一个事件也会发到
// 这个端点）：不处理，也不去查库。拿空的用户 id 去查的话，PostgreSQL 上会因为类型对不上而报错
// （TestPGChargeRefundWithoutOurMetadata），回调回 400，Stripe 就一直重试这个与这条链路无关的事件。
func TestChargeRefundIgnoresChargesWithoutOurMetadata(t *testing.T) {
	db := newRefundTestDB(t)
	buyer := addTestUser(t, db, 1, "buyer", withQuota(unit(t, 30)))
	seedPaidOrder(t, db, buyer.Id, "order-1", 10)
	require.True(t, subUserSchemaReady())
	before := allUserRows(t, db)

	statements := 0
	count := func(tx *gorm.DB) { statements++ }
	callbacks := db.Callback()
	require.NoError(t, callbacks.Query().Before("gorm:query").Register("test:count", count))
	require.NoError(t, callbacks.Update().Before("gorm:update").Register("test:count", count))
	require.NoError(t, callbacks.Create().Before("gorm:create").Register("test:count", count))
	require.NoError(t, callbacks.Row().Before("gorm:row").Register("test:count", count))
	require.NoError(t, callbacks.Raw().Before("gorm:raw").Register("test:count", count))
	for name, metadata := range map[string]map[string]string{
		"没有 metadata":    nil,
		"只有订单号":          {"appOrderId": "order-1"},
		"只有用户 id":        {"userId": "1"},
		"用户 id 是空串":      {"appOrderId": "order-1", "userId": ""},
		"用户 id 不是数字":     {"appOrderId": "order-1", "userId": "abc"},
		"订单号是空串":         {"appOrderId": "", "userId": "1"},
		"别的系统的 metadata": {"order": "order-1", "user": "1"},
	} {
		require.NoError(t, stripeChargeRefund(&stripe.Charge{Status: "succeeded", Metadata: metadata}), name)
		require.Zero(t, statements, "%s：不去查库", name)
	}
	require.Equal(t, before, allUserRows(t, db))
	require.Equal(t, StatusMap["success"], orderStatus(t, db, "order-1"))
	statements = 0

	// 带着我们的订单号和用户 id 的照常处理。
	require.NoError(t, refundOrder("order-1", buyer.Id))
	require.Positive(t, statements)
	require.Equal(t, StatusMap["refund"], orderStatus(t, db, "order-1"))
	require.Equal(t, unit(t, 20), quotaOf(t, db, buyer.Id))
}

// 买家的行已经不在了（管理员的批量删除是从库里删行）：订单照常标成已退款，邀请人因为这笔充值拿到的返现照常冲正。
// 原来读不到买家就报错：整个处理回滚，回调回 400，Stripe 重试多少次都处理不了，返现也一直留在邀请人那里。
func TestChargeRefundAfterBuyerRowIsGone(t *testing.T) {
	db := newRefundTestDB(t)
	fake := redistest.Use(t)
	require.NoError(t, db.Create(&[]GroupConfig{
		{GroupKey: "Start", DisplayName: "Start", Discount: 1},
		{GroupKey: "Scale", DisplayName: "Scale", Discount: 1, SortOrder: 1, CommissionRate: 0.1},
	}).Error)
	inviter := addTestUser(t, db, 1, "inviter", func(u *User) { u.Group, u.AffCode = "Scale", "inv1" })
	buyer := addTestUser(t, db, 2, "buyer", func(u *User) { u.InviterId, u.AffCode = inviter.Id, "inv2" })
	bystander := addTestUser(t, db, 3, "bystander", withQuota(unit(t, 9)))
	seedPaidOrder(t, db, buyer.Id, "order-gone", 100)
	seedPaidOrder(t, db, buyer.Id, "order-plain", 20)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, _, err := GrantCommission(tx, buyer.Id, 100, unit(t, 100), SourceTypeStripeCharge, "order-gone")
		return err
	}))
	require.Equal(t, unit(t, 10), quotaOf(t, db, inviter.Id))
	// 买家被批量删除。
	require.NoError(t, DeleteUsersByIds([]int{buyer.Id}))
	var left int64
	require.NoError(t, db.Model(&User{}).Where("id = ?", buyer.Id).Count(&left).Error)
	require.Zero(t, left)

	require.NoError(t, refundOrder("order-gone", buyer.Id))
	require.Equal(t, StatusMap["refund"], orderStatus(t, db, "order-gone"))
	row := reloadTestUser(t, db, inviter.Id)
	require.Zero(t, row.Quota, "返现冲正了")
	require.Zero(t, row.GiftQuota)
	record, err := GetAffCommissionRecordBySourceNo("order-gone")
	require.NoError(t, err)
	require.Equal(t, AffCommissionStatusReversed, record.Status)
	require.Equal(t, unit(t, 10), record.ReversedQuota)
	require.Equal(t, unit(t, 9), quotaOf(t, db, bystander.Id))
	// 不给已经不存在的账号写余额缓存，也没有凭空多出这一行。
	_, cached := fake.Get(fmt.Sprintf("user_quota:%d", buyer.Id))
	require.False(t, cached)
	require.NoError(t, db.Model(&User{}).Where("id = ?", buyer.Id).Count(&left).Error)
	require.Zero(t, left)

	// 没有返现的订单同样处理；重发的事件什么也不做。
	require.NoError(t, refundOrder("order-plain", buyer.Id))
	require.Equal(t, StatusMap["refund"], orderStatus(t, db, "order-plain"))
	before := allUserRows(t, db)
	require.NoError(t, refundOrder("order-gone", buyer.Id))
	require.NoError(t, refundOrder("order-plain", buyer.Id))
	require.Equal(t, before, allUserRows(t, db))

	// 读买家时出的是别的错（不是“没有这一行”）：照旧报错、整个处理回滚，等重试。
	seedPaidOrder(t, db, bystander.Id, "order-error", 5)
	require.True(t, subUserSchemaReady())
	armed := true
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:fail_buyer_read", func(tx *gorm.DB) {
		if armed && tx.Statement.Table == "users" {
			armed = false
			_ = tx.AddError(errors.New("connection lost"))
		}
	}))
	require.Error(t, refundOrder("order-error", bystander.Id))
	require.Equal(t, StatusMap["success"], orderStatus(t, db, "order-error"), "订单的状态随事务回滚")
	require.False(t, armed, "测试的前提：读买家的那一条查询失败了")
	require.Equal(t, unit(t, 9), quotaOf(t, db, bystander.Id))
	// 之后重试就能处理。
	require.NoError(t, refundOrder("order-error", bystander.Id))
	require.Equal(t, StatusMap["refund"], orderStatus(t, db, "order-error"))
	require.Equal(t, unit(t, 4), quotaOf(t, db, bystander.Id))
}

// 直接调用冲正返现（不带子用户扣回）的行为不变：只扣邀请人自己的余额。
func TestReverseCommissionAloneLeavesSubUsersAlone(t *testing.T) {
	db := newRefundTestDB(t)
	require.NoError(t, db.Create(&GroupConfig{GroupKey: "Scale", DisplayName: "Scale", Discount: 1, CommissionRate: 0.1}).Error)
	inviter := addTestUser(t, db, 1, "inviter", func(u *User) { u.Group, u.AffCode = "Scale", "inv1" })
	invitee := addTestUser(t, db, 2, "invitee", func(u *User) { u.InviterId, u.AffCode = inviter.Id, "inv2" })
	member := addTestUser(t, db, 3, "member", childOf(inviter.Id), withQuota(unit(t, 30)))
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, _, err := GrantCommission(tx, invitee.Id, 100, unit(t, 100), SourceTypeStripeCharge, "order-x")
		return err
	}))
	require.NoError(t, db.Model(&User{}).Where("id = ?", inviter.Id).Update("quota", unit(t, 1)).Error)

	var reversed int64
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var err error
		_, reversed, err = ReverseCommission(tx, "order-x")
		return err
	}))
	require.Equal(t, unit(t, 1), reversed)
	require.Zero(t, quotaOf(t, db, inviter.Id))
	require.Equal(t, unit(t, 30), quotaOf(t, db, member.Id))
	require.Empty(t, transfersOf(t, db, inviter.Id))
}

// 子用户的表结构还没有就绪（发布期间）：退款照常工作。
func TestChargeRefundBeforeSubUserSchemaExists(t *testing.T) {
	db := newRefundTestDB(t)
	dropSubUserColumns(t, db)
	require.NoError(t, db.Table("users").Create(map[string]interface{}{
		"id": 1, "username": "early", "password": "x", "access_token": "at-early", "aff_code": "aff-early",
		"status": common.UserStatusEnabled, "quota": unit(t, 30), "topup_quota": unit(t, 30),
	}).Error)
	seedPaidOrder(t, db, 1, "order-early", 10)

	require.NoError(t, refundOrder("order-early", 1))
	var row struct {
		Quota      int64
		TopupQuota int64
	}
	require.NoError(t, db.Table("users").Select("quota, topup_quota").Where("id = ?", 1).Scan(&row).Error)
	require.Equal(t, unit(t, 20), row.Quota)
	require.Equal(t, unit(t, 20), row.TopupQuota)
	require.Equal(t, StatusMap["refund"], orderStatus(t, db, "order-early"))

	// 余额不够扣的情况：这时不去找子用户（还没有 parent_id 这一列，去查会让整个退款失败）。
	seedPaidOrder(t, db, 1, "order-big", 50)
	require.NoError(t, refundOrder("order-big", 1))
	require.NoError(t, db.Table("users").Select("quota, topup_quota").Where("id = ?", 1).Scan(&row).Error)
	require.Zero(t, row.Quota)
	require.Zero(t, row.TopupQuota)
	require.Equal(t, StatusMap["refund"], orderStatus(t, db, "order-big"))
}

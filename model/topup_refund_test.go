package model

import (
	"testing"

	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/config"
	"github.com/songquanpeng/one-api/common/redistest"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Checkout 充值（/api/user/stripe/pay）被退款之后扣回额度的测试。
// 方案见 docs/plans/2026-12-01-admin-quota-delta-and-checkout-refund.md 的 2.2。
// webhook 那一层的测试在 controller/topup_stripe_refund_test.go。
//
// 充值都走真实的建单和入账函数（CreateStripeTopUp、CompleteStripeTopUpFromCheckout、
// CompleteTopUpOrderManual），入账的额度是从余额的变化里量出来的：退款按订单上的字段重新算
// 入账的额度，入账的算法如果改了而退款没有跟着改，这些测试会失败。

const checkoutTrade = "ref_checkout_1"

func newTopUpRefundTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	return newTopUpRefundTestDBWith(t, &TopUpRefund{})
}

// newTopUpRefundTestDBWith 建退款测试用的库。progressTable 不给时不建记录退款进度的表：
// 发布期间新版本的实例先于主节点启动时，看到的库就是这样。
func newTopUpRefundTestDBWith(t *testing.T, progressTable ...interface{}) *gorm.DB {
	t.Helper()
	models := append([]interface{}{&User{}, &GroupConfig{}, &SubUserTransfer{}, &Log{}, &Option{}, &TopUp{}, &AffCommissionRecord{}}, progressTable...)
	db := setupTestDB(t, models...)
	orig := config.QuotaPerUnit
	config.QuotaPerUnit = 500000
	t.Cleanup(func() { config.QuotaPerUnit = orig })
	// Scale 的升级门槛很高：充值不会让测试里的账号换等级。邀请人放在 Scale，返现 8%。
	require.NoError(t, db.Create(&[]GroupConfig{
		{GroupKey: "Start", DisplayName: "Start", Discount: 1},
		{GroupKey: "Scale", DisplayName: "Scale", Discount: 1, SortOrder: 1, CommissionRate: 0.08, UpgradeThreshold: 1 << 50},
	}).Error)
	return db
}

// payByCheckout 走真实的建单和 Stripe 回调入账：amount 美元的订单，netCents 是 Stripe 扣掉手续费
// 之后的净额。返回入账的额度（从余额的变化里量出来的）。
func payByCheckout(t *testing.T, db *gorm.DB, userId int, tradeNo string, amount int64, netCents int64) int64 {
	t.Helper()
	before := quotaOf(t, db, userId)
	require.NoError(t, CreateStripeTopUp(userId, amount, tradeNo))
	require.NoError(t, CompleteStripeTopUpFromCheckout(tradeNo, netCents, "usd", "https://pay.example/receipt"))
	granted := quotaOf(t, db, userId) - before
	require.Positive(t, granted)
	return granted
}

func topUpOf(t *testing.T, db *gorm.DB, tradeNo string) TopUp {
	t.Helper()
	var topUp TopUp
	require.NoError(t, db.Where("trade_no = ?", tradeNo).First(&topUp).Error)
	return topUp
}

// refundProgress 返回一笔订单的退款进度；还没有时返回 nil。时间两列清零，方便整行比较。
func refundProgress(t *testing.T, db *gorm.DB, tradeNo string) *TopUpRefund {
	t.Helper()
	var rows []TopUpRefund
	require.NoError(t, db.Where("trade_no = ?", tradeNo).Find(&rows).Error)
	if len(rows) == 0 {
		return nil
	}
	require.Len(t, rows, 1)
	require.Positive(t, rows[0].CreatedTime)
	require.GreaterOrEqual(t, rows[0].UpdatedTime, rows[0].CreatedTime)
	rows[0].Id, rows[0].CreatedTime, rows[0].UpdatedTime = 0, 0, 0
	return &rows[0]
}

// refundLogs 返回一个用户的日志里与退款有关的内容，按写入顺序。
func refundLogs(t *testing.T, db *gorm.DB, userId int) []string {
	t.Helper()
	var logs []Log
	require.NoError(t, db.Where("user_id = ?", userId).Order("id").Find(&logs).Error)
	var contents []string
	for _, log := range logs {
		if log.Type == LogTypeTopup && len(log.Content) > 7 && log.Content[:7] == "Top-up " && log.Content[7:17] != "successful" {
			contents = append(contents, log.Content)
		}
		if log.Type == LogTypeAffCommission && len(log.Content) > 28 && log.Content[:28] == "referral commission reversed" {
			contents = append(contents, log.Content)
		}
		if log.Type == LogTypeSystem {
			contents = append(contents, log.Content)
		}
	}
	return contents
}

// refundSnapshot 是与退款有关的全部数据，用来确认一次调用什么都没有改。
type refundSnapshot struct {
	Users       []User
	TopUps      []TopUp
	Refunds     []TopUpRefund
	Commissions []AffCommissionRecord
	Transfers   []SubUserTransfer
	Logs        int64
}

func snapshotRefundState(t *testing.T, db *gorm.DB) refundSnapshot {
	t.Helper()
	var snapshot refundSnapshot
	require.NoError(t, db.Order("id").Find(&snapshot.Users).Error)
	require.NoError(t, db.Order("id").Find(&snapshot.TopUps).Error)
	if db.Migrator().HasTable(&TopUpRefund{}) {
		require.NoError(t, db.Order("id").Find(&snapshot.Refunds).Error)
	}
	require.NoError(t, db.Order("id").Find(&snapshot.Commissions).Error)
	require.NoError(t, db.Order("id").Find(&snapshot.Transfers).Error)
	require.NoError(t, db.Model(&Log{}).Count(&snapshot.Logs).Error)
	return snapshot
}

// 全额退款：入账的额度全部扣回，累计充值跟着减，订单变成已退款；事件重发不会再扣。
func TestRefundTopUpOrderFull(t *testing.T) {
	db := newTopUpRefundTestDB(t)
	fake := redistest.Use(t)
	payer := addTestUser(t, db, 1, "payer", withQuota(1000))
	bystander := addTestUser(t, db, 2, "bystander", withQuota(777))
	granted := payByCheckout(t, db, payer.Id, checkoutTrade, 10, 970)
	// 10 美元的订单，Stripe 扣掉手续费后净额 9.70 美元，入账的是净额。
	require.EqualValues(t, 4850000, granted)
	paid := reloadTestUser(t, db, payer.Id)
	require.EqualValues(t, 1000+granted, paid.Quota)
	require.EqualValues(t, granted, paid.TopupQuota)
	orderBefore := topUpOf(t, db, checkoutTrade)
	require.Equal(t, "success", orderBefore.Status)

	// 扣款 10.00 美元，退了 10.00 美元。
	result, err := RefundTopUpOrder(checkoutTrade, 1000, 1000)
	require.NoError(t, err)
	require.Equal(t, TopUpRefundResult{
		TradeNo: checkoutTrade, UserId: payer.Id, Applied: true, Full: true,
		QuotaDue: granted, QuotaRevoked: granted,
	}, *result)

	after := reloadTestUser(t, db, payer.Id)
	require.EqualValues(t, 1000, after.Quota, "充值之前的余额还在")
	require.Zero(t, after.TopupQuota)
	// 别的字段没有被动过。
	after.Quota, after.TopupQuota = paid.Quota, paid.TopupQuota
	require.Equal(t, paid, after)
	// 订单：只有状态变了。
	orderAfter := topUpOf(t, db, checkoutTrade)
	require.Equal(t, TopUpStatusRefunded, orderAfter.Status)
	orderAfter.Status = orderBefore.Status
	require.Equal(t, orderBefore, orderAfter)
	require.Equal(t, &TopUpRefund{
		TradeNo: checkoutTrade, UserId: payer.Id, ChargeAmount: 1000, AmountRefunded: 1000,
		QuotaGranted: granted, QuotaDue: granted, QuotaRevoked: granted,
	}, refundProgress(t, db, checkoutTrade))
	// 余额缓存立即是新的值；用户有一条日志。
	cached, _ := fake.Get("user_quota:1")
	require.Equal(t, "1000", cached)
	require.Equal(t, []string{
		"Top-up " + checkoutTrade + " was refunded, " + common.LogQuota(granted) + " deducted from the balance",
	}, refundLogs(t, db, payer.Id))
	require.EqualValues(t, 777, quotaOf(t, db, bystander.Id))

	// Stripe 重发同一个事件：什么都不改。
	before := snapshotRefundState(t, db)
	result, err = RefundTopUpOrder(checkoutTrade, 1000, 1000)
	require.NoError(t, err)
	require.Equal(t, TopUpRefundResult{TradeNo: checkoutTrade, UserId: payer.Id}, *result)
	require.Equal(t, before, snapshotRefundState(t, db))
	// 已退款的订单不会被重发的“支付完成”再入一次账。
	require.NoError(t, CompleteStripeTopUpFromCheckout(checkoutTrade, 970, "usd", ""))
	require.Equal(t, before, snapshotRefundState(t, db))

	// 累计已退的金额比扣款还多（不应该出现）：按全额处理，不会多扣。
	granted2 := payByCheckout(t, db, payer.Id, "ref_checkout_2", 20, 1940)
	result, err = RefundTopUpOrder("ref_checkout_2", 2000, 5000)
	require.NoError(t, err)
	require.True(t, result.Full)
	require.EqualValues(t, granted2, result.QuotaRevoked)
	require.EqualValues(t, 1000, quotaOf(t, db, payer.Id))
	require.EqualValues(t, 2000, refundProgress(t, db, "ref_checkout_2").AmountRefunded)
}

// 部分退款按比例扣回；几次部分退款只扣新增的部分；重发的、乱序到达的旧事件不重复扣。
func TestRefundTopUpOrderPartialAndCumulative(t *testing.T) {
	db := newTopUpRefundTestDB(t)
	payer := addTestUser(t, db, 1, "payer")
	granted := payByCheckout(t, db, payer.Id, checkoutTrade, 10, 970)
	require.EqualValues(t, 4850000, granted)
	state := func() [2]int64 {
		user := reloadTestUser(t, db, payer.Id)
		return [2]int64{user.Quota, user.TopupQuota}
	}
	refund := func(refunded int64) TopUpRefundResult {
		t.Helper()
		result, err := RefundTopUpOrder(checkoutTrade, 1000, refunded)
		require.NoError(t, err)
		return *result
	}

	// 退了 2.50 美元（四分之一）：扣回四分之一的额度，订单仍然是已完成。
	quarter := granted / 4
	require.Equal(t, TopUpRefundResult{
		TradeNo: checkoutTrade, UserId: payer.Id, Applied: true, QuotaDue: quarter, QuotaRevoked: quarter,
	}, refund(250))
	require.Equal(t, [2]int64{granted - quarter, granted - quarter}, state())
	require.Equal(t, "success", topUpOf(t, db, checkoutTrade).Status)
	require.Equal(t, &TopUpRefund{
		TradeNo: checkoutTrade, UserId: payer.Id, ChargeAmount: 1000, AmountRefunded: 250,
		QuotaGranted: granted, QuotaDue: quarter, QuotaRevoked: quarter,
	}, refundProgress(t, db, checkoutTrade))
	require.Equal(t, []string{
		"Top-up " + checkoutTrade + " was partially refunded, " + common.LogQuota(quarter) + " deducted from the balance",
	}, refundLogs(t, db, payer.Id))

	// 又退了一笔，累计 6.00 美元：只扣新增的部分。
	sixTenths := granted * 6 / 10
	result := refund(600)
	require.EqualValues(t, sixTenths-quarter, result.QuotaDue)
	require.EqualValues(t, sixTenths-quarter, result.QuotaRevoked)
	require.False(t, result.Full)
	require.Equal(t, [2]int64{granted - sixTenths, granted - sixTenths}, state())

	// 重发的事件，和乱序到达的旧事件（累计数比已经处理过的小）：什么都不改。
	before := snapshotRefundState(t, db)
	for _, refunded := range []int64{600, 250, 1} {
		require.Equal(t, TopUpRefundResult{TradeNo: checkoutTrade, UserId: payer.Id}, refund(refunded), "refunded %d", refunded)
		require.Equal(t, before, snapshotRefundState(t, db), "refunded %d", refunded)
	}

	// 最后全部退完：扣掉剩下的，订单变成已退款。
	result = refund(1000)
	require.True(t, result.Full)
	require.EqualValues(t, granted-sixTenths, result.QuotaRevoked)
	require.Equal(t, [2]int64{0, 0}, state())
	require.Equal(t, TopUpStatusRefunded, topUpOf(t, db, checkoutTrade).Status)
	require.Equal(t, &TopUpRefund{
		TradeNo: checkoutTrade, UserId: payer.Id, ChargeAmount: 1000, AmountRefunded: 1000,
		QuotaGranted: granted, QuotaDue: granted, QuotaRevoked: granted,
	}, refundProgress(t, db, checkoutTrade))
	// 全额之后再来旧的部分退款事件：仍然什么都不改。
	before = snapshotRefundState(t, db)
	require.False(t, refund(600).Applied)
	require.Equal(t, before, snapshotRefundState(t, db))
}

// 退到只差一点点：四舍五入之后应扣回的已经等于入账的全部，但还不是全额退款，订单不变成已退款。
// 之后全额的事件没有额度可扣，只把订单改成已退款。
func TestRefundTopUpOrderFullAfterEverythingRevoked(t *testing.T) {
	db := newTopUpRefundTestDB(t)
	payer := addTestUser(t, db, 1, "payer")
	granted := payByCheckout(t, db, payer.Id, checkoutTrade, 10, 970)
	const charge = 1000000000

	result, err := RefundTopUpOrder(checkoutTrade, charge, charge-1)
	require.NoError(t, err)
	require.Equal(t, TopUpRefundResult{
		TradeNo: checkoutTrade, UserId: payer.Id, Applied: true, QuotaDue: granted, QuotaRevoked: granted,
	}, *result)
	require.Zero(t, quotaOf(t, db, payer.Id))
	require.Equal(t, "success", topUpOf(t, db, checkoutTrade).Status, "还不是全额退款")

	result, err = RefundTopUpOrder(checkoutTrade, charge, charge)
	require.NoError(t, err)
	require.Equal(t, TopUpRefundResult{TradeNo: checkoutTrade, UserId: payer.Id, Applied: true, Full: true}, *result)
	require.Equal(t, TopUpStatusRefunded, topUpOf(t, db, checkoutTrade).Status)
	require.Equal(t, &TopUpRefund{
		TradeNo: checkoutTrade, UserId: payer.Id, ChargeAmount: charge, AmountRefunded: charge,
		QuotaGranted: granted, QuotaDue: granted, QuotaRevoked: granted,
	}, refundProgress(t, db, checkoutTrade))
	// 只改了状态：用户没有因此多一条日志。
	require.Len(t, refundLogs(t, db, payer.Id), 1)

	before := snapshotRefundState(t, db)
	result, err = RefundTopUpOrder(checkoutTrade, charge, charge)
	require.NoError(t, err)
	require.False(t, result.Applied)
	require.Equal(t, before, snapshotRefundState(t, db))
}

// 余额不够时扣到 0 为止，不产生负余额；没扣回的记为损失，之后的事件不会再去补扣。
func TestRefundTopUpOrderInsufficientBalance(t *testing.T) {
	db := newTopUpRefundTestDB(t)
	payer := addTestUser(t, db, 1, "payer")
	granted := payByCheckout(t, db, payer.Id, checkoutTrade, 10, 970)
	// 充进来的钱花得只剩 100 万额度。
	require.NoError(t, db.Model(&User{}).Where("id = ?", payer.Id).Update("quota", 1000000).Error)

	result, err := RefundTopUpOrder(checkoutTrade, 1000, 500)
	require.NoError(t, err)
	require.EqualValues(t, granted/2, result.QuotaDue)
	require.EqualValues(t, 1000000, result.QuotaRevoked)
	user := reloadTestUser(t, db, payer.Id)
	require.Zero(t, user.Quota)
	require.EqualValues(t, granted-granted/2, user.TopupQuota, "累计充值按应扣回的数减，不看余额够不够")
	require.Equal(t, &TopUpRefund{
		TradeNo: checkoutTrade, UserId: payer.Id, ChargeAmount: 1000, AmountRefunded: 500,
		QuotaGranted: granted, QuotaDue: granted / 2, QuotaRevoked: 1000000,
	}, refundProgress(t, db, checkoutTrade))

	// 之后余额又有了：重发的事件不会去补扣上一次没扣回的。
	require.NoError(t, db.Model(&User{}).Where("id = ?", payer.Id).Update("quota", 9000000).Error)
	result, err = RefundTopUpOrder(checkoutTrade, 1000, 500)
	require.NoError(t, err)
	require.False(t, result.Applied)
	require.EqualValues(t, 9000000, quotaOf(t, db, payer.Id))

	// 余额是负的（透支）：一分不扣，也不报错；累计充值照样减，订单照样变成已退款。
	require.NoError(t, db.Model(&User{}).Where("id = ?", payer.Id).Update("quota", -500).Error)
	result, err = RefundTopUpOrder(checkoutTrade, 1000, 1000)
	require.NoError(t, err)
	require.True(t, result.Full)
	require.EqualValues(t, granted-granted/2, result.QuotaDue)
	require.Zero(t, result.QuotaRevoked)
	user = reloadTestUser(t, db, payer.Id)
	require.EqualValues(t, -500, user.Quota)
	require.Zero(t, user.TopupQuota)
	require.Equal(t, TopUpStatusRefunded, topUpOf(t, db, checkoutTrade).Status)

	// 累计充值比应减的少（被别的退款减过）：减到 0 为止，不会变成负数。
	granted2 := payByCheckout(t, db, payer.Id, "ref_checkout_2", 10, 970)
	require.NoError(t, db.Model(&User{}).Where("id = ?", payer.Id).Updates(map[string]interface{}{"quota": granted2, "topup_quota": 100}).Error)
	_, err = RefundTopUpOrder("ref_checkout_2", 1000, 1000)
	require.NoError(t, err)
	user = reloadTestUser(t, db, payer.Id)
	require.Zero(t, user.Quota)
	require.Zero(t, user.TopupQuota)
}

// 主用户把充值划给了子用户再退款：自己的余额不够的部分从子用户的余额里扣。
func TestRefundTopUpOrderClawsBackFromSubUsers(t *testing.T) {
	db := newTopUpRefundTestDB(t)
	fake := redistest.Use(t)
	owner := addTestUser(t, db, 1, "owner")
	granted := payByCheckout(t, db, owner.Id, checkoutTrade, 10, 970)
	grantSeats(t, db, owner.Id, 3)
	// 划拨之后：主用户留 85 万，alice 300 万，bob 100 万。carol 是别人名下的。
	require.NoError(t, db.Model(&User{}).Where("id = ?", owner.Id).Update("quota", 850000).Error)
	alice := addTestUser(t, db, 11, "alice", childOf(owner.Id), withQuota(3000000))
	bob := addTestUser(t, db, 12, "bob", childOf(owner.Id), withQuota(1000000))
	other := addTestUser(t, db, 2, "other")
	carol := addTestUser(t, db, 21, "carol", childOf(other.Id), withQuota(5000000))
	require.EqualValues(t, granted, 850000+3000000+1000000)

	// 退一半：自己的 85 万先扣，剩下的从 alice 扣。
	half := granted / 2
	result, err := RefundTopUpOrder(checkoutTrade, 1000, 500)
	require.NoError(t, err)
	require.EqualValues(t, half, result.QuotaDue)
	require.EqualValues(t, half, result.QuotaRevoked)
	require.Zero(t, quotaOf(t, db, owner.Id))
	require.EqualValues(t, 3000000-(half-850000), quotaOf(t, db, alice.Id))
	require.EqualValues(t, 1000000, quotaOf(t, db, bob.Id))

	// 全部退完：alice 剩下的扣完，再扣 bob 的。
	result, err = RefundTopUpOrder(checkoutTrade, 1000, 1000)
	require.NoError(t, err)
	require.EqualValues(t, granted-half, result.QuotaRevoked)
	require.Zero(t, quotaOf(t, db, owner.Id))
	require.Zero(t, quotaOf(t, db, alice.Id))
	require.Zero(t, quotaOf(t, db, bob.Id))
	require.EqualValues(t, 5000000, quotaOf(t, db, carol.Id), "别人名下的子用户不受影响")
	require.Equal(t, &TopUpRefund{
		TradeNo: checkoutTrade, UserId: owner.Id, ChargeAmount: 1000, AmountRefunded: 1000,
		QuotaGranted: granted, QuotaDue: granted, QuotaRevoked: granted,
	}, refundProgress(t, db, checkoutTrade))

	// 每个被扣的子用户一条流水（类型 5），备注里是订单号。
	transfers := transfersOf(t, db, owner.Id)
	require.Equal(t, [][4]int64{
		{11, SubUserTransferRefundClawback, half - 850000, 0},
		{11, SubUserTransferRefundClawback, 3000000 - (half - 850000), 0},
		{12, SubUserTransferRefundClawback, 1000000, 0},
	}, transferSummary(transfers))
	for _, transfer := range transfers {
		require.Equal(t, "refund of top-up "+checkoutTrade, transfer.Remark)
	}
	// 主用户和被扣的子用户都有日志，余额缓存是新的值。
	reason := "top-up " + checkoutTrade + " of the team owner was refunded"
	require.Equal(t, []string{
		"Top-up " + checkoutTrade + " was partially refunded, " + common.LogQuota(850000) + " deducted from the balance",
		common.LogQuota(half-850000) + " was deducted from the balances of team members: " + reason,
		"Top-up " + checkoutTrade + " was refunded, " + common.LogQuota(0) + " deducted from the balance",
		common.LogQuota(granted-half) + " was deducted from the balances of team members: " + reason,
	}, refundLogs(t, db, owner.Id))
	require.Equal(t, []string{common.LogQuota(1000000) + " was deducted from this account: " + reason}, refundLogs(t, db, bob.Id))
	for key, want := range map[string]string{"user_quota:1": "0", "user_quota:11": "0", "user_quota:12": "0"} {
		cached, _ := fake.Get(key)
		require.Equal(t, want, cached, key)
	}

	// 子用户自己的充值被退款（只可能来自回滚到旧版本的那段时间）：只扣它自己的，不去动它的主用户。
	require.NoError(t, db.Model(&User{}).Where("id = ?", other.Id).Update("quota", 7000000).Error)
	carolGranted := payByCheckout(t, db, carol.Id, "ref_checkout_member", 20, 1940)
	require.NoError(t, db.Model(&User{}).Where("id = ?", carol.Id).Update("quota", 1000).Error)
	result, err = RefundTopUpOrder("ref_checkout_member", 2000, 2000)
	require.NoError(t, err)
	require.EqualValues(t, carolGranted, result.QuotaDue)
	require.EqualValues(t, 1000, result.QuotaRevoked)
	require.Zero(t, quotaOf(t, db, carol.Id))
	require.EqualValues(t, 7000000, quotaOf(t, db, other.Id))
}

// 子用户的表结构还没有准备好时（发布期间）：照常扣充值用户自己的余额，不去查还不存在的列。
func TestRefundTopUpOrderBeforeSubUserSchemaExists(t *testing.T) {
	db := newTopUpRefundTestDB(t)
	dropSubUserColumns(t, db)
	// 邀请人在 Scale（有返现），充值的用户是它邀请来的：返现冲正的那一半也要在这个状态下走一遍。
	for _, row := range []map[string]interface{}{
		{"id": 9, "username": "inviter", "access_token": "at-inviter", "aff_code": "aff-inviter", "group": "Scale"},
		{"id": 1, "username": "early", "access_token": "at-early", "aff_code": "aff-early", "group": "Start", "inviter_id": 9},
	} {
		row["password"], row["status"] = "x", common.UserStatusEnabled
		require.NoError(t, db.Table("users").Create(row).Error)
	}
	require.NoError(t, CreateStripeTopUp(1, 10, checkoutTrade))
	require.NoError(t, CompleteStripeTopUpFromCheckout(checkoutTrade, 970, "usd", ""))
	var row struct {
		Quota      int64
		TopupQuota int64
	}
	read := func(id int) {
		t.Helper()
		require.NoError(t, db.Table("users").Select("quota, topup_quota").Where("id = ?", id).Scan(&row).Error)
	}
	read(1)
	require.EqualValues(t, 4850000, row.Quota)
	read(9)
	require.EqualValues(t, 388000, row.Quota, "邀请人拿到了返现")
	// 两边都花掉一部分，让余额不够扣：这时不去找子用户（还没有 parent_id 这一列，去查会让整个退款失败）。
	require.NoError(t, db.Table("users").Where("id = ?", 1).Update("quota", 1000).Error)
	require.NoError(t, db.Table("users").Where("id = ?", 9).Update("quota", 2000).Error)

	result, err := RefundTopUpOrder(checkoutTrade, 1000, 1000)
	require.NoError(t, err)
	require.EqualValues(t, 1000, result.QuotaRevoked)
	require.EqualValues(t, 2000, result.CommissionReversed)
	read(1)
	require.Zero(t, row.Quota)
	require.Zero(t, row.TopupQuota)
	read(9)
	require.Zero(t, row.Quota)
	require.Equal(t, TopUpStatusRefunded, topUpOf(t, db, checkoutTrade).Status)
}

// 返现按同样的比例冲正；部分冲正的记录仍然是“已发放”，全额退款时才标成已冲正。
func TestRefundTopUpOrderReversesCommission(t *testing.T) {
	db := newTopUpRefundTestDB(t)
	fake := redistest.Use(t)
	inviter := addTestUser(t, db, 9, "inviter", func(u *User) { u.Group, u.AffCode = "Scale", "aff-inviter" })
	payer := addTestUser(t, db, 1, "payer", func(u *User) { u.InviterId = inviter.Id })
	granted := payByCheckout(t, db, payer.Id, checkoutTrade, 10, 970)
	// 返现是净额 9.70 美元的 8%。
	const commission = 388000
	record := func() AffCommissionRecord {
		t.Helper()
		var row AffCommissionRecord
		require.NoError(t, db.Where("source_no = ?", checkoutTrade).First(&row).Error)
		return row
	}
	inviterState := func() [2]int64 {
		user := reloadTestUser(t, db, inviter.Id)
		return [2]int64{user.Quota, user.GiftQuota}
	}
	require.EqualValues(t, commission, record().CommissionQuota)
	require.Equal(t, [2]int64{commission, commission}, inviterState())

	// 退一半：冲正一半的返现，记录仍然是已发放。
	result, err := RefundTopUpOrder(checkoutTrade, 1000, 500)
	require.NoError(t, err)
	require.Equal(t, TopUpRefundResult{
		TradeNo: checkoutTrade, UserId: payer.Id, Applied: true,
		QuotaDue: granted / 2, QuotaRevoked: granted / 2, CommissionReversed: commission / 2,
	}, *result)
	require.Equal(t, [2]int64{commission / 2, commission / 2}, inviterState())
	row := record()
	require.Equal(t, AffCommissionStatusGranted, row.Status)
	require.EqualValues(t, commission/2, row.ReversedQuota)
	require.Zero(t, row.ReversedAt)
	require.EqualValues(t, commission, row.CommissionQuota)
	progress := refundProgress(t, db, checkoutTrade)
	require.EqualValues(t, commission/2, progress.CommissionDue)
	require.EqualValues(t, commission/2, progress.CommissionReversed)
	require.Equal(t, []string{
		"referral commission reversed " + common.LogQuota(commission/2) + " due to top-up " + checkoutTrade + " refund",
	}, refundLogs(t, db, inviter.Id))
	// 邀请人的余额缓存立即是新的值。
	cached, _ := fake.Get("user_quota:9")
	require.Equal(t, "194000", cached)
	// 统计里邀请人留下的是剩下的一半。
	total, count, err := GetAffCommissionSummary(inviter.Id)
	require.NoError(t, err)
	require.EqualValues(t, commission/2, total)
	require.EqualValues(t, 1, count)
	report, err := GetAffReport(10)
	require.NoError(t, err)
	require.EqualValues(t, commission/2, report.TotalCommission)
	require.EqualValues(t, commission/2, report.TotalReversed)
	require.Zero(t, report.ReversedLoss)
	require.Len(t, report.TopInviters, 1)
	require.EqualValues(t, commission/2, report.TopInviters[0].TotalCommission)

	// 重发的事件，和乱序到达的旧事件（累计数比已经处理过的小）：不重复冲正，进度也不会被改小。
	// 进度如果跟着旧事件变小，之后重发的新事件会被当成还没有处理而再扣一次。
	before := snapshotRefundState(t, db)
	for _, refunded := range []int64{500, 250, 500} {
		result, err = RefundTopUpOrder(checkoutTrade, 1000, refunded)
		require.NoError(t, err)
		require.False(t, result.Applied, "refunded %d", refunded)
		require.Equal(t, before, snapshotRefundState(t, db), "refunded %d", refunded)
	}

	// 邀请人把剩下的返现花得只剩 10 万。全部退完：扣到 0 为止，记录标成已冲正。
	require.NoError(t, db.Model(&User{}).Where("id = ?", inviter.Id).Update("quota", 100000).Error)
	result, err = RefundTopUpOrder(checkoutTrade, 1000, 1000)
	require.NoError(t, err)
	require.True(t, result.Full)
	require.EqualValues(t, 100000, result.CommissionReversed)
	require.Equal(t, [2]int64{0, commission/2 - 100000}, inviterState())
	row = record()
	require.Equal(t, AffCommissionStatusReversed, row.Status)
	require.EqualValues(t, commission/2+100000, row.ReversedQuota)
	require.Positive(t, row.ReversedAt)
	progress = refundProgress(t, db, checkoutTrade)
	require.EqualValues(t, commission, progress.CommissionDue)
	require.EqualValues(t, commission/2+100000, progress.CommissionReversed)
	report, err = GetAffReport(10)
	require.NoError(t, err)
	require.Zero(t, report.TotalCommission)
	require.EqualValues(t, commission/2+100000, report.TotalReversed)
	require.EqualValues(t, commission/2-100000, report.ReversedLoss)
	// 已经整笔冲正的记录不会再被动（冲正时间也不会被重发的事件改掉）。
	require.NoError(t, db.Model(&AffCommissionRecord{}).Where("source_no = ?", checkoutTrade).Update("reversed_at", 12345).Error)
	before = snapshotRefundState(t, db)
	result, err = RefundTopUpOrder(checkoutTrade, 1000, 1000)
	require.NoError(t, err)
	require.False(t, result.Applied)
	require.Equal(t, before, snapshotRefundState(t, db))
}

// 邀请人把返现划给了子用户：自己的余额不够的部分从它的子用户扣。邀请人的行不存在时只记进度。
func TestRefundTopUpOrderCommissionFromSubUsersAndMissingInviter(t *testing.T) {
	db := newTopUpRefundTestDB(t)
	inviter := addTestUser(t, db, 9, "inviter", func(u *User) { u.Group, u.AffCode = "Scale", "aff-inviter" })
	payer := addTestUser(t, db, 1, "payer", func(u *User) { u.InviterId = inviter.Id })
	payByCheckout(t, db, payer.Id, checkoutTrade, 10, 970)
	const commission = 388000
	grantSeats(t, db, inviter.Id, 2)
	// 邀请人把返现全划给了成员。
	require.NoError(t, db.Model(&User{}).Where("id = ?", inviter.Id).Update("quota", 0).Error)
	member := addTestUser(t, db, 91, "member", childOf(inviter.Id), withQuota(commission))

	result, err := RefundTopUpOrder(checkoutTrade, 1000, 250)
	require.NoError(t, err)
	require.EqualValues(t, commission/4, result.CommissionReversed)
	require.EqualValues(t, commission-commission/4, quotaOf(t, db, member.Id))
	after := reloadTestUser(t, db, inviter.Id)
	require.Zero(t, after.Quota)
	require.EqualValues(t, commission-commission/4, after.GiftQuota, "累计获赠额跟着减")
	transfers := transfersOf(t, db, inviter.Id)
	require.Equal(t, [][4]int64{{91, SubUserTransferRefundClawback, commission / 4, 0}}, transferSummary(transfers))
	require.Equal(t, "commission reversal of top-up "+checkoutTrade, transfers[0].Remark)
	reason := "the referral commission of top-up " + checkoutTrade + " was reversed"
	require.Equal(t, []string{
		"referral commission reversed " + common.LogQuota(commission/4) + " due to top-up " + checkoutTrade + " refund",
		common.LogQuota(commission/4) + " was deducted from the balances of team members: " + reason,
	}, refundLogs(t, db, inviter.Id))

	// 邀请人的行不在了（批量删除是从库里删行）：没有地方可扣，进度照样往前记，全额时记录标成已冲正。
	payer2 := addTestUser(t, db, 3, "payer2", func(u *User) { u.InviterId = 8 })
	gone := addTestUser(t, db, 8, "gone", func(u *User) { u.Group, u.AffCode = "Scale", "aff-gone" })
	payByCheckout(t, db, payer2.Id, "ref_checkout_2", 10, 970)
	require.NoError(t, db.Exec("DELETE FROM users WHERE id = ?", gone.Id).Error)
	result, err = RefundTopUpOrder("ref_checkout_2", 1000, 500)
	require.NoError(t, err)
	require.True(t, result.Applied)
	require.Zero(t, result.CommissionReversed)
	progress := refundProgress(t, db, "ref_checkout_2")
	require.EqualValues(t, commission/2, progress.CommissionDue)
	require.Zero(t, progress.CommissionReversed)
	result, err = RefundTopUpOrder("ref_checkout_2", 1000, 1000)
	require.NoError(t, err)
	var record AffCommissionRecord
	require.NoError(t, db.Where("source_no = ?", "ref_checkout_2").First(&record).Error)
	require.Equal(t, AffCommissionStatusReversed, record.Status)
	require.Zero(t, record.ReversedQuota)

	// 邀请人的余额是负的（透支）：一分不扣，不会被扣得更负；累计获赠额不动。
	debtor := addTestUser(t, db, 7, "debtor", func(u *User) { u.Group, u.AffCode = "Scale", "aff-debtor" })
	payer3 := addTestUser(t, db, 4, "payer3", func(u *User) { u.InviterId = debtor.Id })
	payByCheckout(t, db, payer3.Id, "ref_checkout_3", 10, 970)
	require.NoError(t, db.Model(&User{}).Where("id = ?", debtor.Id).Update("quota", -50).Error)
	result, err = RefundTopUpOrder("ref_checkout_3", 1000, 500)
	require.NoError(t, err)
	require.Zero(t, result.CommissionReversed)
	after = reloadTestUser(t, db, debtor.Id)
	require.EqualValues(t, -50, after.Quota)
	require.EqualValues(t, commission, after.GiftQuota)
	progress = refundProgress(t, db, "ref_checkout_3")
	require.EqualValues(t, commission/2, progress.CommissionDue)
	require.Zero(t, progress.CommissionReversed)
	require.Empty(t, refundLogs(t, db, debtor.Id), "没有扣到钱就不写“已冲正”的日志")
}

// 返现记录的 reversed_quota 是 NULL：这一列有默认值 0，程序写入的记录不会是 NULL，这里防的是
// 别的途径写进去的行。统计里按 0 算（这条记录不会从合计里消失），按比例冲正时扣回的数照样记得上。
func TestRefundTopUpOrderCommissionWithNullReversedQuota(t *testing.T) {
	db := newTopUpRefundTestDB(t)
	inviter := addTestUser(t, db, 9, "inviter", func(u *User) { u.Group, u.AffCode = "Scale", "aff-inviter" })
	payer := addTestUser(t, db, 1, "payer", func(u *User) { u.InviterId = inviter.Id })
	payByCheckout(t, db, payer.Id, checkoutTrade, 10, 970)
	const commission = 388000
	require.NoError(t, db.Exec("UPDATE aff_commission_records SET reversed_quota = NULL WHERE source_no = ?", checkoutTrade).Error)
	// reversedOnRecord 直接读这一列：是 NULL 时第二个返回值是 false。
	reversedOnRecord := func() (int64, bool) {
		t.Helper()
		var rows []struct{ ReversedQuota *int64 }
		require.NoError(t, db.Raw("SELECT reversed_quota FROM aff_commission_records WHERE source_no = ?", checkoutTrade).Scan(&rows).Error)
		require.Len(t, rows, 1)
		if rows[0].ReversedQuota == nil {
			return 0, false
		}
		return *rows[0].ReversedQuota, true
	}
	_, notNull := reversedOnRecord()
	require.False(t, notNull, "测试的前提：这一列现在是 NULL")
	// stats 返回三处合计：邀请人自己看到的、报表的、报表里邀请人排行的。
	stats := func() [3]int64 {
		t.Helper()
		total, _, err := GetAffCommissionSummary(inviter.Id)
		require.NoError(t, err)
		report, err := GetAffReport(10)
		require.NoError(t, err)
		require.Len(t, report.TopInviters, 1)
		return [3]int64{total, report.TotalCommission, report.TopInviters[0].TotalCommission}
	}
	require.Equal(t, [3]int64{commission, commission, commission}, stats())

	// 退四分之一。
	result, err := RefundTopUpOrder(checkoutTrade, 1000, 250)
	require.NoError(t, err)
	require.EqualValues(t, commission/4, result.CommissionReversed)
	reversed, notNull := reversedOnRecord()
	require.True(t, notNull, "扣回的数要记到记录上")
	require.EqualValues(t, commission/4, reversed)
	left := int64(commission - commission/4)
	require.Equal(t, [3]int64{left, left, left}, stats())
}

// 额度这一边没有新增的要扣、返现那一边有（两个数各自四舍五入）：返现照样冲正，进度照样记下来，
// 重发时不会再扣一次。实际的返现远小于充值额，这种情况几乎不会出现；这里把返现记录改大来走到这个分支。
func TestRefundTopUpOrderCommissionProgressAlone(t *testing.T) {
	db := newTopUpRefundTestDB(t)
	inviter := addTestUser(t, db, 9, "inviter", func(u *User) { u.Group, u.AffCode = "Scale", "aff-inviter" })
	payer := addTestUser(t, db, 1, "payer", func(u *User) { u.InviterId = inviter.Id })
	granted := payByCheckout(t, db, payer.Id, checkoutTrade, 10, 970)
	// 返现记录改成入账额度的一万倍，邀请人的余额足够扣。
	const commission = 48500000000
	require.NoError(t, db.Model(&AffCommissionRecord{}).Where("source_no = ?", checkoutTrade).Update("commission_quota", commission).Error)
	require.NoError(t, db.Model(&User{}).Where("id = ?", inviter.Id).Updates(map[string]interface{}{"quota": commission, "gift_quota": commission}).Error)
	const charge = 1000000000

	result, err := RefundTopUpOrder(checkoutTrade, charge, charge/2)
	require.NoError(t, err)
	require.EqualValues(t, granted/2, result.QuotaRevoked)
	require.EqualValues(t, commission/2, result.CommissionReversed)

	// 多退了 50 个最小货币单位：额度按比例算出来还是原来的数，返现多出 2425。
	result, err = RefundTopUpOrder(checkoutTrade, charge, charge/2+50)
	require.NoError(t, err)
	require.Equal(t, TopUpRefundResult{TradeNo: checkoutTrade, UserId: payer.Id, Applied: true, CommissionReversed: 2425}, *result)
	require.EqualValues(t, commission/2-2425, quotaOf(t, db, inviter.Id))
	progress := refundProgress(t, db, checkoutTrade)
	require.EqualValues(t, charge/2+50, progress.AmountRefunded)
	require.EqualValues(t, granted/2, progress.QuotaDue)
	require.EqualValues(t, commission/2+2425, progress.CommissionDue)
	require.EqualValues(t, commission/2+2425, progress.CommissionReversed)

	// 重发：不会再扣。
	before := snapshotRefundState(t, db)
	result, err = RefundTopUpOrder(checkoutTrade, charge, charge/2+50)
	require.NoError(t, err)
	require.False(t, result.Applied)
	require.Equal(t, before, snapshotRefundState(t, db))
}

// 管理员补单的订单：入账的额度是按订单金额算的，没有计入累计充值，也没有返现；退款时同样不减累计充值。
func TestRefundTopUpOrderManualCompletion(t *testing.T) {
	db := newTopUpRefundTestDB(t)
	inviter := addTestUser(t, db, 9, "inviter", func(u *User) { u.Group, u.AffCode = "Scale", "aff-inviter" })
	payer := addTestUser(t, db, 1, "payer", func(u *User) { u.InviterId, u.TopupQuota = inviter.Id, 123 })
	// 订单上的 money 故意和 amount 不一样：补单是按 amount 入账的，退款也要按 amount 算，
	// 不能因为 Stripe 建单时两者恰好相等就用错了字段。
	require.NoError(t, db.Create(&TopUp{
		UserId: payer.Id, Amount: 10, Money: 12.5, TradeNo: checkoutTrade,
		PaymentMethod: StripeTopUpPaymentMethod, Status: "pending", Currency: "USD", CreateTime: 1,
	}).Error)
	require.NoError(t, CompleteTopUpOrderManual(checkoutTrade, TopUpManualCompleteMeta{OperatorUserId: 99}))
	granted := quotaOf(t, db, payer.Id)
	require.EqualValues(t, 5000000, granted, "补单按订单金额 10 美元入账，不扣手续费")
	require.EqualValues(t, 123, reloadTestUser(t, db, payer.Id).TopupQuota)
	require.Zero(t, quotaOf(t, db, inviter.Id))

	result, err := RefundTopUpOrder(checkoutTrade, 1000, 400)
	require.NoError(t, err)
	require.EqualValues(t, granted*4/10, result.QuotaRevoked)
	require.Zero(t, result.CommissionReversed)
	user := reloadTestUser(t, db, payer.Id)
	require.EqualValues(t, granted-granted*4/10, user.Quota)
	require.EqualValues(t, 123, user.TopupQuota, "补单没有计入累计充值，退款也不减")

	result, err = RefundTopUpOrder(checkoutTrade, 1000, 1000)
	require.NoError(t, err)
	require.True(t, result.Full)
	user = reloadTestUser(t, db, payer.Id)
	require.Zero(t, user.Quota)
	require.EqualValues(t, 123, user.TopupQuota)
	order := topUpOf(t, db, checkoutTrade)
	require.Equal(t, TopUpStatusRefunded, order.Status)
	require.NotEmpty(t, order.Other, "补单的记录还在")
}

// 入账的额度是按订单上的字段重新算的，而入账的算法变过：2026-08-20 之前的 Stripe 订单按订单金额入账，
// money 里是 Checkout 的实付总额（展示币种，不一定是美元）；之后按净额入账，money 是净额。
// 重算出来的数不能比当初实际加的多：多出来的会从这笔订单之外的余额里扣走。
func TestRefundTopUpOrderCompletedByOlderVersions(t *testing.T) {
	db := newTopUpRefundTestDB(t)
	const other = 20000000
	payer := addTestUser(t, db, 1, "payer", withQuota(other))
	// oldOrder 造一笔旧版本入账的订单：走现在还留着的“按订单金额入账”的路径，再把 money 和币种
	// 改成旧版本的回调会写的值（Checkout 的实付总额）。返回入账的额度（从余额的变化里量出来的）。
	oldOrder := func(tradeNo string, money float64, currency string) int64 {
		t.Helper()
		before := quotaOf(t, db, payer.Id)
		require.NoError(t, CreateStripeTopUp(payer.Id, 10, tradeNo))
		require.NoError(t, CompleteStripeTopUp(tradeNo))
		require.NoError(t, db.Model(&TopUp{}).Where("trade_no = ?", tradeNo).
			Updates(map[string]interface{}{"money": money, "currency": currency}).Error)
		require.Empty(t, topUpOf(t, db, tradeNo).ReceiptUrl, "旧订单没有收据链接")
		return quotaOf(t, db, payer.Id) - before
	}

	// 日元付的旧订单：money 是 1500（日元），入账的是 10 美元的额度。全额退款只扣回这 10 美元的额度，
	// 账上别的余额一分不动（按 money 重算的话是 1500 美元的额度，会把余额扣光）。
	granted := oldOrder("ref_old_jpy", 1500, "JPY")
	require.EqualValues(t, 5000000, granted)
	result, err := RefundTopUpOrder("ref_old_jpy", 1500, 1500)
	require.NoError(t, err)
	require.Equal(t, TopUpRefundResult{
		TradeNo: "ref_old_jpy", UserId: payer.Id, Applied: true, Full: true, QuotaDue: granted, QuotaRevoked: granted,
	}, *result)
	user := reloadTestUser(t, db, payer.Id)
	require.EqualValues(t, other, user.Quota, "这笔订单之外的余额没有动")
	require.Zero(t, user.TopupQuota)
	require.EqualValues(t, granted, refundProgress(t, db, "ref_old_jpy").QuotaGranted)

	// 用了优惠码的旧订单：实付 8 美元，入账的是 10 美元的额度。分不清它是不是净额入账的，
	// 按小的算：退一半时扣回 4 美元的一半。比当初加的少，不会多。
	granted = oldOrder("ref_old_promo", 8, "USD")
	require.EqualValues(t, 5000000, granted)
	result, err = RefundTopUpOrder("ref_old_promo", 800, 400)
	require.NoError(t, err)
	require.EqualValues(t, 2000000, result.QuotaRevoked)
	require.LessOrEqual(t, result.QuotaRevoked, granted/2)
	require.EqualValues(t, other+granted-2000000, quotaOf(t, db, payer.Id))
	require.NoError(t, db.Model(&User{}).Where("id = ?", payer.Id).Updates(map[string]interface{}{"quota": other, "topup_quota": 0}).Error)

	// 净额入账、带收据链接的订单：money 就是入账的依据，比订单金额大（加了税）也照它算，分毫不差。
	granted = payByCheckout(t, db, payer.Id, "ref_net_tax", 10, 1162)
	require.EqualValues(t, 5810000, granted)
	result, err = RefundTopUpOrder("ref_net_tax", 1200, 1200)
	require.NoError(t, err)
	require.EqualValues(t, granted, result.QuotaRevoked)
	require.EqualValues(t, other, quotaOf(t, db, payer.Id))

	// 净额入账、Stripe 没有给收据链接：净额比订单金额小（通常的情况）时照净额算，分毫不差……
	require.NoError(t, CreateStripeTopUp(payer.Id, 10, "ref_net_no_receipt"))
	require.NoError(t, CompleteStripeTopUpFromCheckout("ref_net_no_receipt", 970, "usd", ""))
	require.EqualValues(t, other+4850000, quotaOf(t, db, payer.Id))
	result, err = RefundTopUpOrder("ref_net_no_receipt", 1000, 1000)
	require.NoError(t, err)
	require.EqualValues(t, 4850000, result.QuotaRevoked)
	require.EqualValues(t, other, quotaOf(t, db, payer.Id))
	// ……净额比订单金额大时和旧订单分不清，按小的算：少扣 0.81 美元的额度，不会多扣。
	require.NoError(t, CreateStripeTopUp(payer.Id, 10, "ref_net_no_receipt_tax"))
	require.NoError(t, CompleteStripeTopUpFromCheckout("ref_net_no_receipt_tax", 1162, "usd", ""))
	result, err = RefundTopUpOrder("ref_net_no_receipt_tax", 1200, 1200)
	require.NoError(t, err)
	require.EqualValues(t, 5000000, result.QuotaRevoked)
	require.EqualValues(t, other+810000, quotaOf(t, db, payer.Id))
}

// 按订单上的字段重算入账的额度：每一种入账方式各自的算法。
func TestTopUpGrantedQuota(t *testing.T) {
	newTopUpRefundTestDB(t)
	const receipt = "https://pay.example/receipt"
	const manual = `{"source":"manual_complete","operator_user_id":99}`
	cases := []struct {
		name        string
		order       TopUp
		quota       int64
		realPayment bool
	}{
		{"补单：按订单金额", TopUp{Amount: 10, Money: 10, Other: manual}, 5000000, false},
		{"补单：money 比订单金额大也按订单金额", TopUp{Amount: 10, Money: 1500, Other: manual}, 5000000, false},
		{"补单：money 比订单金额小也按订单金额", TopUp{Amount: 10, Money: 8, Other: manual}, 5000000, false},
		{"补单：带着收据链接也按订单金额", TopUp{Amount: 10, Money: 9.7, Other: manual, ReceiptUrl: receipt}, 5000000, false},
		{"净额入账，有收据链接", TopUp{Amount: 10, Money: 9.7, ReceiptUrl: receipt}, 4850000, true},
		{"净额入账，有收据链接，净额比订单金额大", TopUp{Amount: 10, Money: 11.62, ReceiptUrl: receipt}, 5810000, true},
		{"没有收据链接，money 等于订单金额", TopUp{Amount: 10, Money: 10}, 5000000, true},
		{"没有收据链接，money 比订单金额大（旧订单，别的币种）", TopUp{Amount: 10, Money: 1500}, 5000000, true},
		{"没有收据链接，money 比订单金额小（净额，或者旧订单用了优惠码）", TopUp{Amount: 10, Money: 9.7}, 4850000, true},
		{"没有收据链接，money 是 0", TopUp{Amount: 10, Money: 0}, 0, true},
	}
	for _, tc := range cases {
		quota, realPayment := topUpGrantedQuota(&tc.order)
		require.EqualValues(t, tc.quota, quota, tc.name)
		require.Equal(t, tc.realPayment, realPayment, tc.name)
	}
}

// 各种不处理的情况：找不到订单、订单还没有入账、订单没有入过账、金额不合法、账号的行不在了。
func TestRefundTopUpOrderStates(t *testing.T) {
	db := newTopUpRefundTestDB(t)
	payer := addTestUser(t, db, 1, "payer", withQuota(1000))

	// 没有这个订单号：不是 Checkout 充值的退款。
	result, err := RefundTopUpOrder("ref_unknown", 1000, 1000)
	require.ErrorIs(t, err, ErrTopUpOrderNotFound)
	require.Nil(t, result)
	// 金额不是正数的事件没有要处理的东西，不去查订单：订单不存在也不报错。
	for _, amounts := range [][2]int64{{1000, 0}, {0, 1000}, {1000, -1}, {-1, 1000}} {
		result, err = RefundTopUpOrder("ref_unknown", amounts[0], amounts[1])
		require.NoError(t, err, "%v", amounts)
		require.Equal(t, TopUpRefundResult{TradeNo: "ref_unknown"}, *result, "%v", amounts)
	}
	// 订单号是空的：报错（不是“找不到订单”那个错误，调用方不能把它当成别的链路的退款放过去）。
	// 库里即使有一行订单号为空的充值记录，也不会被当成要退款的订单。
	require.NoError(t, db.Create(&TopUp{UserId: payer.Id, Amount: 5, Money: 5, Status: "success", PaymentMethod: "other"}).Error)
	before := snapshotRefundState(t, db)
	result, err = RefundTopUpOrder("", 1000, 1000)
	require.Error(t, err)
	require.NotErrorIs(t, err, ErrTopUpOrderNotFound)
	require.Nil(t, result)
	require.Equal(t, before, snapshotRefundState(t, db))

	// 订单还没有入账（退款的事件先于支付完成的事件到达）：报错，让调用方稍后重试。
	require.NoError(t, CreateStripeTopUp(payer.Id, 10, checkoutTrade))
	before = snapshotRefundState(t, db)
	_, err = RefundTopUpOrder(checkoutTrade, 1000, 1000)
	require.ErrorIs(t, err, ErrTopUpOrderNotCompleted)
	require.Equal(t, before, snapshotRefundState(t, db))
	// 入账之后同一个事件就能处理了。
	require.NoError(t, CompleteStripeTopUpFromCheckout(checkoutTrade, 970, "usd", ""))
	result, err = RefundTopUpOrder(checkoutTrade, 1000, 1000)
	require.NoError(t, err)
	require.True(t, result.Applied)
	require.EqualValues(t, 1000, quotaOf(t, db, payer.Id))

	// 过期的订单没有入过账：不处理，不报错，不留记录。
	require.NoError(t, CreateStripeTopUp(payer.Id, 10, "ref_expired"))
	require.NoError(t, ExpireStripeTopUp("ref_expired"))
	before = snapshotRefundState(t, db)
	result, err = RefundTopUpOrder("ref_expired", 1000, 1000)
	require.NoError(t, err)
	require.Equal(t, TopUpRefundResult{TradeNo: "ref_expired", UserId: payer.Id}, *result)
	require.Equal(t, before, snapshotRefundState(t, db))

	// 金额不是正数：不处理。
	granted := payByCheckout(t, db, payer.Id, "ref_checkout_3", 10, 970)
	before = snapshotRefundState(t, db)
	for _, amounts := range [][2]int64{{1000, 0}, {0, 500}, {-1000, 500}, {1000, -500}, {0, 0}} {
		result, err = RefundTopUpOrder("ref_checkout_3", amounts[0], amounts[1])
		require.NoError(t, err, "%v", amounts)
		require.False(t, result.Applied, "%v", amounts)
	}
	require.Equal(t, before, snapshotRefundState(t, db))

	// 账号的行已经不在了（批量删除是从库里删行）：没有地方可扣，订单照样记成已退款，不会一直重试。
	require.NoError(t, db.Exec("DELETE FROM users WHERE id = ?", payer.Id).Error)
	logsBefore := snapshotRefundState(t, db).Logs
	result, err = RefundTopUpOrder("ref_checkout_3", 1000, 1000)
	require.NoError(t, err)
	require.True(t, result.Applied)
	require.EqualValues(t, granted, result.QuotaDue)
	require.Zero(t, result.QuotaRevoked)
	require.Equal(t, logsBefore, snapshotRefundState(t, db).Logs, "账号不在了，不给它写日志")
	require.Equal(t, TopUpStatusRefunded, topUpOf(t, db, "ref_checkout_3").Status)
	require.Equal(t, &TopUpRefund{
		TradeNo: "ref_checkout_3", UserId: payer.Id, ChargeAmount: 1000, AmountRefunded: 1000,
		QuotaGranted: granted, QuotaDue: granted,
	}, refundProgress(t, db, "ref_checkout_3"))
}

// 记录进度的表还不存在时（发布期间新版本的实例先于主节点启动）：报错，什么都不改，等重试。
func TestRefundTopUpOrderBeforeProgressTableExists(t *testing.T) {
	db := newTopUpRefundTestDBWith(t)
	require.False(t, db.Migrator().HasTable(&TopUpRefund{}))
	payer := addTestUser(t, db, 1, "payer")
	payByCheckout(t, db, payer.Id, checkoutTrade, 10, 970)
	before := snapshotRefundState(t, db)

	result, err := RefundTopUpOrder(checkoutTrade, 1000, 1000)
	require.Error(t, err)
	require.Nil(t, result)
	require.Equal(t, before, snapshotRefundState(t, db))

	// 表建好之后重试就能处理。
	require.NoError(t, db.AutoMigrate(&TopUpRefund{}))
	result, err = RefundTopUpOrder(checkoutTrade, 1000, 1000)
	require.NoError(t, err)
	require.True(t, result.Full)
	require.Zero(t, quotaOf(t, db, payer.Id))
}

// 扣回的那一刻余额正好被别的请求扣掉了（测试库是 SQLite，没有行锁，这个窗口是开着的）：
// 带条件的 UPDATE 改不到行，整个处理回滚并报错，不会把余额扣成负数。
func TestRefundTopUpOrderWhileBalanceChanges(t *testing.T) {
	db := newTopUpRefundTestDB(t)
	payer := addTestUser(t, db, 1, "payer")
	granted := payByCheckout(t, db, payer.Id, checkoutTrade, 10, 970)
	before := snapshotRefundState(t, db)

	// 读到余额之后，另一笔 100 的扣费先落了库。
	beforeNextUserUpdate(t, db, "UPDATE users SET quota = quota - 100 WHERE id = ?", payer.Id)
	result, err := RefundTopUpOrder(checkoutTrade, 1000, 1000)
	require.ErrorIs(t, err, ErrTopUpRefundBalanceChanged)
	require.Nil(t, result)
	// 回滚了（模拟的那笔扣费用的是同一个事务，也一起回滚）：没有留下进度，订单状态没有变。
	require.Equal(t, before, snapshotRefundState(t, db))

	// 重试：按当时的余额处理。
	require.NoError(t, db.Model(&User{}).Where("id = ?", payer.Id).Update("quota", gorm.Expr("quota - 100")).Error)
	result, err = RefundTopUpOrder(checkoutTrade, 1000, 1000)
	require.NoError(t, err)
	require.EqualValues(t, granted, result.QuotaDue)
	require.EqualValues(t, granted-100, result.QuotaRevoked)
	require.Zero(t, quotaOf(t, db, payer.Id))

	// 余额在读出之后增加了（到账）：不影响，按读到的余额扣，多出来的留着。
	granted2 := payByCheckout(t, db, payer.Id, "ref_checkout_2", 10, 970)
	beforeNextUserUpdate(t, db, "UPDATE users SET quota = quota + 300 WHERE id = ?", payer.Id)
	result, err = RefundTopUpOrder("ref_checkout_2", 1000, 1000)
	require.NoError(t, err)
	require.EqualValues(t, granted2, result.QuotaRevoked)
	require.EqualValues(t, 300, quotaOf(t, db, payer.Id))
}

// 整笔冲正（套餐订单的退款用的那个函数）在邀请人的行不存在时：没有地方可扣，记录照样标成已冲正，
// 扣回的数是 0。这是原有的行为，原来没有测试；把“从邀请人那里扣回”抽成共用的函数时补上。
func TestReverseCommissionInviterGone(t *testing.T) {
	db := newTopUpRefundTestDB(t)
	inviter := addTestUser(t, db, 9, "inviter", func(u *User) { u.Group, u.AffCode = "Scale", "aff-inviter" })
	payer := addTestUser(t, db, 1, "payer", func(u *User) { u.InviterId = inviter.Id })
	payByCheckout(t, db, payer.Id, checkoutTrade, 10, 970)
	require.NoError(t, db.Exec("DELETE FROM users WHERE id = ?", inviter.Id).Error)

	reverse := func() (int, int64) {
		t.Helper()
		var inviterId int
		var reversed int64
		require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
			var err error
			inviterId, reversed, err = ReverseCommission(tx, checkoutTrade)
			return err
		}))
		return inviterId, reversed
	}
	inviterId, reversed := reverse()
	require.Equal(t, inviter.Id, inviterId)
	require.Zero(t, reversed)
	var record AffCommissionRecord
	require.NoError(t, db.Where("source_no = ?", checkoutTrade).First(&record).Error)
	require.Equal(t, AffCommissionStatusReversed, record.Status)
	require.Zero(t, record.ReversedQuota)
	require.Positive(t, record.ReversedAt)

	// 已经标过的记录再冲正一次：什么都不做。
	inviterId, reversed = reverse()
	require.Zero(t, inviterId)
	require.Zero(t, reversed)
}

func TestProportionOf(t *testing.T) {
	cases := []struct {
		total, part, whole, want int64
	}{
		{100, 1, 4, 25},
		{100, 1, 3, 33},
		{100, 2, 3, 67},
		{5, 1, 2, 3}, // 2.5 四舍五入
		{3, 1, 2, 2}, // 1.5 四舍五入
		{1, 1, 3, 0},
		{4850000, 250, 1000, 1212500},
		{4850000, 1000, 1000, 4850000},
		{4850000, 1001, 1000, 4850000}, // 不会超过总数
		{4850000, 999, 1000, 4845150},
		{0, 500, 1000, 0},
		{-5, 500, 1000, 0},
		{100, 0, 1000, 0},
		{100, -1, 1000, 0},
		{100, 500, 0, 0},
		{100, 500, -1000, 0},
		// 乘积超出 int64：四百万亿额度乘以九亿九千万分。
		{4000000000000000000, 999999999, 1000000000, 3999999996000000000},
		{9223372036854775807, 1, 2, 4611686018427387904},
	}
	for _, tc := range cases {
		require.Equal(t, tc.want, proportionOf(tc.total, tc.part, tc.whole), "%d * %d / %d", tc.total, tc.part, tc.whole)
	}
}

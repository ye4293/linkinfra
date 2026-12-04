package model

import (
	"errors"
	"fmt"
	"math/rand"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/config"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// 真实 PostgreSQL 上的测试：行锁、多个连接、预编译语句。
//
// 其余的测试都跑在单连接的内存 SQLite 上：事务一个接一个执行，SELECT ... FOR UPDATE 被驱动去掉，
// 表结构变了也不会让预编译的语句失效。所以“靠行锁保证”的性质，和 PostgreSQL 上才有的现象，
// 在那里测不出来。这里的测试连一个真正的 PostgreSQL，用和线上相同的方式打开（预编译语句、连接池），
// 让多个事务真的同时进行。
//
// 只在设置了 TEST_PG_DSN 时运行，没有设置时跳过。它要指向一个可以随便用的 PostgreSQL，
// 例如 scripts/sub-user-e2e/pg-server.mjs 起的那个（它就绪时打印的 E2E_PG_DSN 就能用）：
//
//	TEST_PG_DSN='postgres://postgres:…@127.0.0.1:39351/postgres?sslmode=disable' \
//	    go test ./model/ -run TestPG -count=1 -race
//
// 每个测试在自己新建的 schema 里建表，互不影响，也不碰库里已有的东西；schema 留在库里不删。

var pgSchemaUnsafe = regexp.MustCompile(`[^a-z0-9]+`)

// newPGTestDB 在 TEST_PG_DSN 指向的库里新建一个 schema，建好 models 的表，并把全局的 DB 指过去。
func newPGTestDB(t *testing.T, models ...interface{}) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("TEST_PG_DSN")
	if dsn == "" {
		t.Skip("TEST_PG_DSN is not set: this test needs a real PostgreSQL, see the comment at the top of pg_concurrency_test.go")
	}
	open := func(dsn string) *gorm.DB {
		// 和 chooseDB 里线上的打开方式相同。
		db, err := gorm.Open(postgres.New(postgres.Config{DSN: dsn, PreferSimpleProtocol: true}), &gorm.Config{
			PrepareStmt: true,
			Logger:      gormlogger.Default.LogMode(gormlogger.Silent),
		})
		require.NoError(t, err)
		return db
	}
	schema := fmt.Sprintf("t%d_%s", time.Now().UnixNano(), pgSchemaUnsafe.ReplaceAllString(strings.ToLower(t.Name()), "_"))
	if len(schema) > 60 {
		schema = schema[:60]
	}
	admin := open(dsn)
	require.NoError(t, admin.Exec(`CREATE SCHEMA "`+schema+`"`).Error)
	adminSQL, err := admin.DB()
	require.NoError(t, err)
	require.NoError(t, adminSQL.Close())

	parsed, err := url.Parse(dsn)
	require.NoError(t, err)
	query := parsed.Query()
	query.Set("search_path", schema)
	parsed.RawQuery = query.Encode()
	db := open(parsed.String())
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(32)
	sqlDB.SetMaxIdleConns(32)
	require.NoError(t, db.AutoMigrate(models...))

	origDB, origLogDB := DB, LOG_DB
	origPG, origSQLite, origMySQL := common.UsingPostgreSQL, common.UsingSQLite, common.UsingMySQL
	DB, LOG_DB = db, db
	common.UsingPostgreSQL, common.UsingSQLite, common.UsingMySQL = true, false, false
	t.Cleanup(func() {
		DB, LOG_DB = origDB, origLogDB
		common.UsingPostgreSQL, common.UsingSQLite, common.UsingMySQL = origPG, origSQLite, origMySQL
		_ = sqlDB.Close()
	})
	return db
}

// pgErrors 收集并发的操作返回的错误。
type pgErrors struct {
	mu   sync.Mutex
	errs []error
}

func (e *pgErrors) add(err error) {
	if err == nil {
		return
	}
	e.mu.Lock()
	e.errs = append(e.errs, err)
	e.mu.Unlock()
}

// requireOnlyBusinessErrors 确认收集到的错误都是业务上的拒绝（余额不够、席位已满之类）。
// 数据库报的错（死锁、锁等待超时、语句失败）不在其列：出现一个就说明并发下有问题。
func (e *pgErrors) requireOnlyBusinessErrors(t *testing.T) {
	t.Helper()
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, err := range e.errs {
		var business *SubUserError
		require.True(t, errors.As(err, &business), "unexpected error under concurrency: %v", err)
	}
}

// isClosedStatementError 报告 err 是不是“这条预编译语句已经被关掉了”。
//
// 所用版本的 GORM（v1.25.7）在一条预编译语句执行出错时，会把这条语句关掉并从缓存里删除
// （prepare_stmt.go）。同一时刻别的协程如果已经从缓存里取到了这条语句、还没来得及执行，执行时拿到的
// 就是这个错误，而不是数据库的报错。所以“某条语句会失败”的并发场景里，除了数据库的报错，
// 还会零星出现它；整个事务照常回滚，重试即可。这是 GORM 原有的行为，与被测的代码无关。
func isClosedStatementError(err error) bool {
	return err != nil && strings.Contains(err.Error(), "sql: statement is closed")
}

// runConcurrently 让 n 个协程同时开始执行 fn(i)，等它们全部结束。
func runConcurrently(n int, fn func(i int)) {
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			fn(i)
		}(i)
	}
	close(start)
	wg.Wait()
}

// 席位：并发的创建不会超出席位；不同主用户同时抢同一个用户名，只成功一个。
// 靠的是事务里对主用户行的行锁，和用户名上的唯一索引。
func TestPGCreateSubUserConcurrently(t *testing.T) {
	db := newPGTestDB(t, &User{}, &GroupConfig{}, &SubUserTransfer{}, &Log{}, &Option{})
	owner := addTestUser(t, db, 0, "owner", withQuota(1000000))
	other := addTestUser(t, db, 0, "other", withQuota(1000000))
	grantSeats(t, db, owner.Id, 3)
	grantSeats(t, db, other.Id, 5)

	// 24 个并发的创建，3 个席位：正好成功 3 个，每个还带着 1000 的初始余额。
	const attempts = 24
	results := make([]error, attempts)
	runConcurrently(attempts, func(i int) {
		_, results[i] = CreateSubUser(owner.Id, fmt.Sprintf("m%02d", i), testMemberPassword, "", 1000)
	})
	succeeded := 0
	for _, err := range results {
		if err == nil {
			succeeded++
			continue
		}
		require.ErrorIs(t, err, ErrSubUserSeatsFull)
	}
	require.Equal(t, 3, succeeded)
	var members int64
	require.NoError(t, db.Model(&User{}).Where("parent_id = ?", owner.Id).Count(&members).Error)
	require.EqualValues(t, 3, members)
	require.EqualValues(t, 1000000, familyTotal(t, db, owner.Id))
	require.EqualValues(t, 1000000-3000, quotaOf(t, db, owner.Id))

	// 两个主用户同时抢同一个用户名（它们各自锁的是自己的行，互不等待）：只成功一个，
	// 输掉的拿到的是“用户名已被占用”，不是数据库的唯一索引报错。
	results = make([]error, 16)
	runConcurrently(len(results), func(i int) {
		parent := owner.Id
		if i%2 == 1 {
			parent = other.Id
		}
		_, results[i] = CreateSubUser(parent, "same-name", testMemberPassword, "", 0)
	})
	succeeded = 0
	for _, err := range results {
		if err == nil {
			succeeded++
			continue
		}
		// 输掉的那些：大多数在插入之前就查到用户名已被占用；真的撞在唯一索引上的，那条 INSERT 报错，
		// 同一时刻别的协程的 INSERT 可能拿到“语句已关闭”（见 isClosedStatementError）。
		var business *SubUserError
		require.True(t, errors.As(err, &business) || isClosedStatementError(err), "unexpected error: %v", err)
	}
	require.Equal(t, 1, succeeded)
	var sameName int64
	require.NoError(t, db.Model(&User{}).Where("username = ?", "same-name").Count(&sameName).Error)
	require.EqualValues(t, 1, sameName)
}

// 划拨、回收、清算、删除和成员的消费同时进行：钱不多不少，没有死锁，也没有哪一步把别人的改动盖掉。
func TestPGTransfersWhileSpending(t *testing.T) {
	db := newPGTestDB(t, &User{}, &GroupConfig{}, &SubUserTransfer{}, &Log{}, &Option{})
	const initial = int64(50000000)
	owner := addTestUser(t, db, 0, "owner", withQuota(initial))
	var memberIds []int
	for i := 0; i < 4; i++ {
		member := addTestUser(t, db, 0, fmt.Sprintf("m%d", i), childOf(owner.Id), withQuota(200000))
		memberIds = append(memberIds, member.Id)
	}
	total := familyTotal(t, db, owner.Id)
	doomed := memberIds[3]

	spent := map[int]*atomic.Int64{owner.Id: {}}
	for _, id := range memberIds {
		spent[id] = &atomic.Int64{}
	}
	var errs pgErrors
	runConcurrently(16, func(worker int) {
		random := rand.New(rand.NewSource(int64(worker) + 1))
		for i := 0; i < 60; i++ {
			if worker == 0 && i == 30 {
				// 中途删掉一个成员；之后对它的操作拿到的是“找不到成员”。
				_, err := DeleteSubUser(owner.Id, doomed)
				errs.add(err)
				continue
			}
			id := memberIds[random.Intn(len(memberIds))]
			switch random.Intn(9) {
			case 0, 1:
				_, err := AllocateSubUserQuota(owner.Id, id, int64(random.Intn(20000)+1))
				errs.add(err)
			case 2:
				_, err := ReclaimSubUserQuota(owner.Id, id, int64(random.Intn(20000)+1), false)
				errs.add(err)
			case 3:
				_, err := ReclaimSubUserQuota(owner.Id, id, 0, true)
				errs.add(err)
			case 4:
				errs.add(SettleSubUserDebts(owner.Id))
			case 5, 6:
				// 成员的请求扣费：不在事务里的一条 UPDATE，可以把余额扣成负数（透支）。
				amount := int64(random.Intn(30000) + 1)
				if err := DecreaseUserQuota(id, amount); err != nil {
					errs.add(err)
				} else {
					spent[id].Add(amount)
				}
			case 7:
				amount := int64(random.Intn(5000) + 1)
				if err := DecreaseUserQuota(owner.Id, amount); err != nil {
					errs.add(err)
				} else {
					spent[owner.Id].Add(amount)
				}
			case 8:
				// 打开成员列表：它会先做一次清算。
				_, _, err := ListSubUsers(owner.Id, "", 0, 1, 10)
				errs.add(err)
			}
		}
	})
	errs.requireOnlyBusinessErrors(t)
	require.NoError(t, SettleSubUserDebts(owner.Id))

	var totalSpent int64
	for _, counter := range spent {
		totalSpent += counter.Load()
	}
	require.Positive(t, totalSpent)
	require.Equal(t, total-totalSpent, familyTotal(t, db, owner.Id), "family total must only change by what was spent")

	// 每个成员：流水上收到的减去花掉的，就是现在的余额。有一笔改动被盖掉的话这里对不上。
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
		require.Equal(t, 200000+received[id]-spent[id].Load(), row.Quota, "member %d", id)
		ownerNet += received[id]
	}
	require.Equal(t, initial-ownerNet-spent[owner.Id].Load(), quotaOf(t, db, owner.Id))
	deleted := reloadTestUser(t, db, doomed)
	require.Equal(t, common.UserStatusDeleted, deleted.Status)
	require.Zero(t, deleted.Quota)
}

// 管理员按差额改余额，同时这个账号在消费：每一次调整报告的前后余额连起来，正好是最后的余额。
func TestPGAdjustUserQuotaConcurrently(t *testing.T) {
	db := newPGTestDB(t, &User{}, &GroupConfig{}, &SubUserTransfer{}, &Log{}, &Option{})
	const initial = int64(1000000)
	user := addTestUser(t, db, 0, "account", withQuota(initial))

	var applied, spent atomic.Int64
	var errs pgErrors
	runConcurrently(100, func(i int) {
		switch {
		case i < 30:
			before, after, err := AdjustUserQuota(user.Id, 1000)
			errs.add(err)
			if err == nil {
				// 增加总是全额生效。
				if after-before != 1000 {
					errs.add(fmt.Errorf("increase applied %d", after-before))
				}
				applied.Add(after - before)
			}
		case i < 60:
			before, after, err := AdjustUserQuota(user.Id, -700)
			errs.add(err)
			if err == nil {
				// 扣减最多扣到 0。
				if after > before || before-after > 700 || (before > 0 && after < 0) {
					errs.add(fmt.Errorf("deduction went from %d to %d", before, after))
				}
				applied.Add(after - before)
			}
		case i < 65:
			// 比余额大得多的扣减：扣到 0 为止。
			before, after, err := AdjustUserQuota(user.Id, -100000000)
			errs.add(err)
			if err == nil {
				if before > 0 && after != 0 {
					errs.add(fmt.Errorf("large deduction went from %d to %d", before, after))
				}
				applied.Add(after - before)
			}
		default:
			if err := DecreaseUserQuota(user.Id, 50); err != nil {
				errs.add(err)
			} else {
				spent.Add(50)
			}
		}
	})
	// 这里不应该有任何错误：有行锁时不会出现“余额一直在变”（ErrUserQuotaBusy）。
	require.Empty(t, errs.errs)
	require.Equal(t, initial+applied.Load()-spent.Load(), quotaOf(t, db, user.Id))
}

func newPGRefundTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := newPGTestDB(t, &User{}, &GroupConfig{}, &SubUserTransfer{}, &Log{}, &Option{}, &TopUp{}, &TopUpRefund{}, &AffCommissionRecord{})
	orig := config.QuotaPerUnit
	config.QuotaPerUnit = 500000
	t.Cleanup(func() { config.QuotaPerUnit = orig })
	require.NoError(t, db.Create(&[]GroupConfig{
		{GroupKey: "Start", DisplayName: "Start", Discount: 1},
		{GroupKey: "Scale", DisplayName: "Scale", Discount: 1, SortOrder: 1, CommissionRate: 0.08, UpgradeThreshold: 1 << 50},
	}).Error)
	return db
}

// 同一笔订单的退款事件同时到达（Stripe 重发、两个实例各收到一份、几次部分退款的事件挤在一起）：
// 合计正好扣回入账的额度和返现，一分不多。靠的是订单行上的行锁和进度表。
//
// 连着对 12 笔订单各来一遍：去掉订单行的行锁之后，一笔订单上出错的机会大约是三分之一
// （要有两个事件在同一个进度上各算各的），多来几笔才稳定地测得出来。
func TestPGRefundTopUpOrderConcurrently(t *testing.T) {
	db := newPGRefundTestDB(t)
	const extra = int64(3000000)
	const commission = int64(388000)
	const orders = 12
	inviter := addTestUser(t, db, 0, "inviter", func(u *User) { u.Group, u.AffCode = "Scale", "aff-inviter" })
	payer := addTestUser(t, db, 0, "payer", withQuota(extra), func(u *User) { u.InviterId = inviter.Id })
	amounts := []int64{250, 500, 1000}

	for order := 0; order < orders; order++ {
		trade := fmt.Sprintf("ref_concurrent_%d", order)
		granted := payByCheckout(t, db, payer.Id, trade, 10, 970)
		require.EqualValues(t, commission, quotaOf(t, db, inviter.Id), "order %d", order)

		var revoked, reversed atomic.Int64
		var errs pgErrors
		runConcurrently(48, func(i int) {
			result, err := RefundTopUpOrder(trade, 1000, amounts[i%len(amounts)])
			if err != nil {
				errs.add(err)
				return
			}
			revoked.Add(result.QuotaRevoked)
			reversed.Add(result.CommissionReversed)
		})
		require.Empty(t, errs.errs, "order %d", order)
		require.Equal(t, granted, revoked.Load(), "order %d: exactly the granted quota is revoked in total", order)
		require.Equal(t, commission, reversed.Load(), "order %d: exactly the commission is reversed in total", order)

		after := reloadTestUser(t, db, payer.Id)
		require.Equal(t, extra, after.Quota, "order %d: balance outside this order is untouched", order)
		require.Zero(t, after.TopupQuota, "order %d", order)
		inviterAfter := reloadTestUser(t, db, inviter.Id)
		require.Zero(t, inviterAfter.Quota, "order %d", order)
		require.Zero(t, inviterAfter.GiftQuota, "order %d", order)
		require.Equal(t, &TopUpRefund{
			TradeNo: trade, UserId: payer.Id, ChargeAmount: 1000, AmountRefunded: 1000,
			QuotaGranted: granted, QuotaDue: granted, QuotaRevoked: granted,
			CommissionDue: commission, CommissionReversed: commission,
		}, refundProgress(t, db, trade), "order %d", order)
		require.Equal(t, TopUpStatusRefunded, topUpOf(t, db, trade).Status, "order %d", order)
		var record AffCommissionRecord
		require.NoError(t, db.Where("source_no = ?", trade).First(&record).Error)
		require.Equal(t, AffCommissionStatusReversed, record.Status, "order %d", order)
		require.Equal(t, commission, record.ReversedQuota, "order %d", order)
	}
}

// 同一个邀请人的几笔返现同时被冲正（几个被邀请人的充值同时退款），而邀请人的余额不够全部扣回：
// 合计只扣到 0 为止，不会把邀请人的余额扣成负数。这几笔退款的订单和充值用户都不同，互不等待，
// 靠的是冲正时对邀请人这一行的行锁（余额读出来之后到扣掉之前不能被别的冲正改掉）。
func TestPGCommissionReversalAcrossOrders(t *testing.T) {
	db := newPGRefundTestDB(t)
	inviter := addTestUser(t, db, 0, "inviter", func(u *User) { u.Group, u.AffCode = "Scale", "aff-inviter" })
	const orders = 8
	const commission = int64(388000)
	trades := make([]string, orders)
	for i := range trades {
		payer := addTestUser(t, db, 0, fmt.Sprintf("payer%d", i), func(u *User) { u.InviterId = inviter.Id })
		trades[i] = fmt.Sprintf("ref_across_%d", i)
		payByCheckout(t, db, payer.Id, trades[i], 10, 970)
	}
	require.Equal(t, orders*commission, quotaOf(t, db, inviter.Id))
	// 邀请人把返现花得只剩 100 万：不够扣回全部 8 笔（310.4 万）。
	const left = int64(1000000)
	require.NoError(t, db.Model(&User{}).Where("id = ?", inviter.Id).Update("quota", left).Error)

	var reversed atomic.Int64
	var errs pgErrors
	runConcurrently(orders, func(i int) {
		result, err := RefundTopUpOrder(trades[i], 1000, 1000)
		if err != nil {
			errs.add(err)
			return
		}
		reversed.Add(result.CommissionReversed)
	})
	require.Empty(t, errs.errs)
	after := reloadTestUser(t, db, inviter.Id)
	require.Zero(t, after.Quota, "the inviter's balance must stop at zero")
	require.Equal(t, left, reversed.Load(), "exactly the remaining balance is taken back in total")
	require.Equal(t, orders*commission-left, after.GiftQuota)
	var recorded int64
	require.NoError(t, db.Model(&AffCommissionRecord{}).Select("COALESCE(SUM(reversed_quota), 0)").Scan(&recorded).Error)
	require.Equal(t, left, recorded)
	var stillGranted int64
	require.NoError(t, db.Model(&AffCommissionRecord{}).Where("status = ?", AffCommissionStatusGranted).Count(&stillGranted).Error)
	require.Zero(t, stillGranted, "every record is marked reversed after a full refund")
}

// 主用户把充值划给了成员，退款的事件到达时它还在和成员之间来回划拨：
// 一家人合计正好少了入账的额度，没有谁被扣成负数，也没有死锁。
func TestPGRefundWhileTransferring(t *testing.T) {
	db := newPGRefundTestDB(t)
	owner := addTestUser(t, db, 0, "owner")
	granted := payByCheckout(t, db, owner.Id, checkoutTrade, 10, 970)
	var memberIds []int
	for i := 0; i < 3; i++ {
		member := addTestUser(t, db, 0, fmt.Sprintf("m%d", i), childOf(owner.Id))
		memberIds = append(memberIds, member.Id)
		// 把充值的大部分划给成员。
		_, err := AllocateSubUserQuota(owner.Id, member.Id, 1500000)
		require.NoError(t, err)
	}
	total := familyTotal(t, db, owner.Id)
	require.Equal(t, granted, total)

	var revoked atomic.Int64
	var refundErrs, transferErrs pgErrors
	amounts := []int64{300, 600, 1000}
	runConcurrently(40, func(i int) {
		random := rand.New(rand.NewSource(int64(i) + 1))
		if i%4 == 0 {
			result, err := RefundTopUpOrder(checkoutTrade, 1000, amounts[(i/4)%len(amounts)])
			if err != nil {
				refundErrs.add(err)
				return
			}
			revoked.Add(result.QuotaRevoked)
			return
		}
		for n := 0; n < 15; n++ {
			id := memberIds[random.Intn(len(memberIds))]
			if random.Intn(2) == 0 {
				_, err := AllocateSubUserQuota(owner.Id, id, int64(random.Intn(200000)+1))
				transferErrs.add(err)
			} else {
				_, err := ReclaimSubUserQuota(owner.Id, id, int64(random.Intn(200000)+1), random.Intn(5) == 0)
				transferErrs.add(err)
			}
		}
	})
	require.Empty(t, refundErrs.errs)
	transferErrs.requireOnlyBusinessErrors(t)
	// 划拨不改变一家人的合计，所以每一次退款事件到达时都够扣：合计正好扣回入账的额度。
	require.Equal(t, granted, revoked.Load())
	require.Zero(t, familyTotal(t, db, owner.Id))
	for _, id := range append(memberIds, owner.Id) {
		require.GreaterOrEqual(t, quotaOf(t, db, id), int64(0))
	}
	progress := refundProgress(t, db, checkoutTrade)
	require.Equal(t, granted, progress.QuotaDue)
	require.Equal(t, granted, progress.QuotaRevoked)
	require.Equal(t, TopUpStatusRefunded, topUpOf(t, db, checkoutTrade).Status)
}

// 删除成员的同时还在向它划拨、它也还在消费：删除之后它的余额是 0，钱都回到了主用户。
func TestPGDeleteSubUserWhileAllocating(t *testing.T) {
	db := newPGTestDB(t, &User{}, &GroupConfig{}, &SubUserTransfer{}, &Log{}, &Option{})
	owner := addTestUser(t, db, 0, "owner", withQuota(1000000))
	member := addTestUser(t, db, 0, "member", childOf(owner.Id), withQuota(50000))
	total := familyTotal(t, db, owner.Id)

	var spent atomic.Int64
	var errs pgErrors
	var deleteErr error
	runConcurrently(41, func(i int) {
		switch {
		case i == 20:
			_, deleteErr = DeleteSubUser(owner.Id, member.Id)
		case i%2 == 0:
			_, err := AllocateSubUserQuota(owner.Id, member.Id, 1000)
			errs.add(err)
		default:
			if err := DecreaseUserQuota(member.Id, 10); err != nil {
				errs.add(err)
			} else {
				spent.Add(10)
			}
		}
	})
	require.NoError(t, deleteErr)
	errs.requireOnlyBusinessErrors(t)
	// 删除之后才到的扣费把它扣成了负数：清算时记到主用户头上。
	require.NoError(t, SettleSubUserDebts(owner.Id))
	row := reloadTestUser(t, db, member.Id)
	require.Equal(t, common.UserStatusDeleted, row.Status)
	require.Zero(t, row.Quota)
	require.Equal(t, total-spent.Load(), quotaOf(t, db, owner.Id))
	_, err := AllocateSubUserQuota(owner.Id, member.Id, 1)
	require.ErrorIs(t, err, ErrSubUserNotFound)
}

// 每个 API 请求都要跑的那几条读用户的查询（鉴权、取等级分组、取渠道折扣），在 users 表加列之后
// 不能失败。
//
// 后端开着预编译语句。PostgreSQL 上，表加了列之后，已经预编译的 SELECT * 再执行会报
// "cached plan must not change result type"，要等这条语句被重新预编译。滚动发布时，主节点迁移
// （加列）的那一刻另一个实例还在运行，它上面每条这样的语句都会失败一两次。所以这几条查询必须点名
// 要读的列（见 relayUserColumns）。
func TestPGRelayUserQueriesSurviveAddColumn(t *testing.T) {
	db := newPGTestDB(t, &User{}, &GroupConfig{}, &SubUserTransfer{}, &Log{}, &Option{})
	oldInterval := SubUserSchemaProbeInterval
	SubUserSchemaProbeInterval = 0
	t.Cleanup(func() { SubUserSchemaProbeInterval = oldInterval })
	// 线上的连接池每隔 SQL_MAX_LIFETIME（默认 60 秒）换掉一个连接（InitDB）。这里用 2 秒：
	// 对照的查询最坏要等连接换过一轮才恢复（见 settle），用线上的值这个测试要跑一分多钟。
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetConnMaxLifetime(2 * time.Second)
	owner := addTestUser(t, db, 0, "owner", func(u *User) {
		u.Group, u.BillingTagDiscountConfig, u.AffCode = "Scale", `{"tag:relay-test":0.9}`, "aff-relay-owner"
	})
	plain := addTestUser(t, db, 0, "plain")
	// 两个等级：Scale 的门槛很高，下面重算等级时谁的等级都不会变（没有写入）。
	require.NoError(t, db.Create(&[]GroupConfig{
		{GroupKey: "Start", DisplayName: "Start", Discount: 1},
		{GroupKey: "Scale", DisplayName: "Scale", Discount: 1, SortOrder: 1, UpgradeThreshold: 1 << 50},
	}).Error)

	// relay 是鉴权和计价要读的东西；每一轮让很多协程同时调用，连接池里的每个连接上都会有预编译的语句。
	const callers = 64
	relay := func(userId int, wantGroup string, wantRatio float64) []error {
		failures := make([]error, callers)
		runConcurrently(callers, func(i int) {
			enabled, err := IsUserEnabled(userId)
			if err == nil && !enabled {
				err = errors.New("account reported as not usable")
			}
			if err == nil {
				var group string
				if group, err = GetUserGroup(userId); err == nil && group != wantGroup {
					err = fmt.Errorf("group %q", group)
				}
			}
			if err == nil {
				var ratios BillingTagDiscounts
				if ratios, err = fetchBillingTagDiscountsFromDB(userId); err == nil {
					if ratio, _ := ratios.Resolve("relay-test"); ratio != wantRatio {
						err = fmt.Errorf("channel ratio %v", ratio)
					}
				}
			}
			// 预扣费时读余额提醒的设置（余额不多的账号每个 API 请求都走）。
			if err == nil {
				_, err = userRemindSettings(userId)
			}
			// 注册时按邀请码找邀请人：出错会被当成没有邀请人，邀请关系就悄悄丢了。
			if err == nil {
				var inviterId int
				if inviterId, err = GetUserIdByAffCode("aff-relay-owner"); err == nil && inviterId != owner.Id {
					err = fmt.Errorf("inviter %d", inviterId)
				}
			}
			// 充值之后重算等级：出错只记一条日志，等级就悄悄没有升。
			if err == nil {
				var changed bool
				if changed, err = RecalcUserLevel(userId); err == nil && changed {
					err = errors.New("level changed unexpectedly")
				}
			}
			failures[i] = err
		})
		var failed []error
		for _, err := range failures {
			if err != nil {
				failed = append(failed, err)
			}
		}
		return failed
	}
	// control 是读整行的查询（管理后台读一个用户用的）：它应当在加列之后失败，用来确认
	// 这个测试确实复现了要防的那个现象。
	control := func() []error {
		failures := make([]error, callers)
		runConcurrently(callers, func(i int) {
			_, failures[i] = GetUserById(plain.Id, true)
		})
		var failed []error
		for _, err := range failures {
			if err != nil {
				failed = append(failed, err)
			}
		}
		return failed
	}
	// settle 反复并发地调用对照的查询，直到连续 3 轮都没有失败。返回这期间失败的次数，
	// 以及其中报“预编译语句失效”的次数。
	//
	// 失败不是一次就完，连接池里每个连接上都留着一份失效的语句。所用版本的 GORM（v1.25.7）在语句出错时
	// 把这条语句关掉、下次重建；pgx（v5.5.4）按 SQL 文本给服务端的语句命名并计引用，新旧两条语句在同一个
	// 连接上交叠时，失效的那一份会被新的那条接着用。请求一个接一个来的时候，失败一次就恢复了；
	// 并发的时候（这里是 64 个协程同时打同一条语句，最坏的情况），GORM 可能把别的协程刚建好的语句从缓存里
	// 删掉而不关闭，它占着的引用不再释放，那个连接上的这条语句就一直失效，直到连接到了存活时间被换掉。
	settle := func() (failures int, stale int) {
		t.Helper()
		deadline := time.Now().Add(30 * time.Second)
		for clean := 0; clean < 3; {
			failed := control()
			if len(failed) == 0 {
				clean++
				continue
			}
			clean = 0
			failures += len(failed)
			for _, err := range failed {
				// 第一个撞上的拿到的是数据库的报错；同一时刻别的协程可能拿到“语句已关闭”。
				if strings.Contains(err.Error(), "cached plan must not change result type") {
					stale++
				} else {
					require.True(t, isClosedStatementError(err), "unexpected error from the control query: %v", err)
				}
			}
			require.True(t, time.Now().Before(deadline), "the control query never recovered")
		}
		return failures, stale
	}
	// requireControlFailsThenRecovers 确认对照的查询在加列之后失败过，报的正是这个错，并且之后自己恢复。
	requireControlFailsThenRecovers := func() {
		t.Helper()
		started := time.Now()
		failures, stale := settle()
		require.Positive(t, stale, "the control query did not fail: this test no longer reproduces the stale prepared statement")
		t.Logf("control query (SELECT *): %d calls failed over %s before it worked on every pooled connection again",
			failures, time.Since(started).Round(time.Millisecond))
	}
	requireControlWorks := func() {
		t.Helper()
		failures, _ := settle()
		require.Zero(t, failures, "the control query must work before the schema changes")
	}

	// ---- 第一段：这次发布本身。库退回到主节点加列之前的样子，这个实例先运行着。
	dropSubUserColumns(t, db)
	require.False(t, subUserSchemaReady())
	for round := 0; round < 3; round++ {
		require.Empty(t, relay(owner.Id, "Scale", 0.9))
		require.Empty(t, relay(plain.Id, "Start", 1))
	}
	requireControlWorks()
	// 主节点迁移：加上这两列（和 AutoMigrate 发出的语句一样）。
	require.NoError(t, db.Exec(`ALTER TABLE "users" ADD "parent_id" int DEFAULT 0`).Error)
	require.NoError(t, db.Exec(`ALTER TABLE "users" ADD "sub_user_seats" int DEFAULT -1`).Error)
	require.NoError(t, db.Exec(`ALTER TABLE "group_configs" ADD "sub_user_seats" int DEFAULT 0`).Error)
	require.Empty(t, relay(owner.Id, "Scale", 0.9), "relay queries must not fail after the migration")
	require.Empty(t, relay(plain.Id, "Start", 1))
	requireControlFailsThenRecovers()
	require.True(t, subUserSchemaReady())

	// ---- 第二段：以后的发布再给 users 加列。这时已经有成员了，成员走的是带 parent_id 的那几条语句。
	member := addTestUser(t, db, 0, "member", childOf(owner.Id), func(u *User) {
		// 成员行上的值与主用户不同：计价用的是主用户的。
		u.Group, u.BillingTagDiscountConfig = "Start", `{"tag:relay-test":0.5}`
	})
	for round := 0; round < 3; round++ {
		require.Empty(t, relay(member.Id, "Scale", 0.9))
		require.Empty(t, relay(owner.Id, "Scale", 0.9))
	}
	// 第一段里失效的语句到这里已经都换掉了（requireControlFailsThenRecovers 等到连续几轮没有失败才返回）。
	requireControlWorks()
	require.NoError(t, db.Exec(`ALTER TABLE "users" ADD "added_by_a_later_release" int DEFAULT 0`).Error)
	require.Empty(t, relay(member.Id, "Scale", 0.9), "relay queries of a member must not fail after a later migration")
	require.Empty(t, relay(owner.Id, "Scale", 0.9))
	requireControlFailsThenRecovers()
}

// 新版本的实例先于主节点启动、第一次探测又出了错：表结构按“已经就绪”处理，而 parent_id 还不存在。
// 转发路径上读用户的查询拿到“没有这一列”之后自己纠正（见 readRelayUser）。在真实的 PostgreSQL 上确认：
// 认得出它的报错（SQLSTATE 42703），失败的那条语句不会留在预编译的缓存里妨碍重试。
func TestPGRelayReadsCorrectThemselvesWhenReadinessWasGuessed(t *testing.T) {
	db := newPGTestDB(t, &User{}, &GroupConfig{}, &SubUserTransfer{}, &Log{}, &Option{})
	useSchemaProbeIntervals(t, time.Hour, time.Hour)
	owner := addTestUser(t, db, 0, "owner", func(u *User) {
		u.Group, u.BillingTagDiscountConfig, u.AffCode = "Scale", `{"tag:relay-test":0.9}`, "aff-guess-owner"
	})
	dropSubUserColumns(t, db)
	failing := failNextQueries(t, db, errors.New("unexpected EOF"))

	check := func() error {
		enabled, err := IsUserEnabled(owner.Id)
		if err == nil && !enabled {
			err = errors.New("account reported as not usable")
		}
		if err == nil {
			var group string
			if group, err = GetUserGroup(owner.Id); err == nil && group != "Scale" {
				err = fmt.Errorf("group %q", group)
			}
		}
		if err == nil {
			if ratio, _ := ResolveBillingTagDiscount(owner.Id, "relay-test"); ratio != 0.9 {
				err = fmt.Errorf("channel ratio %v", ratio)
			}
		}
		if err == nil {
			var inviterId int
			if inviterId, err = GetUserIdByAffCode("aff-guess-owner"); err == nil && inviterId != owner.Id {
				err = fmt.Errorf("inviter %d", inviterId)
			}
		}
		return err
	}
	// 每一条查询各自从“猜的已经就绪”开始。
	reads := []func() error{
		func() error { _, err := IsUserEnabled(owner.Id); return err },
		func() error { _, err := GetUserGroup(owner.Id); return err },
		func() error {
			if ratio, _ := ResolveBillingTagDiscount(owner.Id, "relay-test"); ratio != 0.9 {
				return fmt.Errorf("channel ratio %v", ratio)
			}
			return nil
		},
		func() error { _, err := GetUserIdByAffCode("aff-guess-owner"); return err },
	}
	for index, read := range reads {
		guessSchemaReady(t, db, failing)
		require.NoError(t, read(), "read %d", index)
		require.False(t, subUserSchemaReady(), "read %d: the answer from the database was recorded", index)
		require.NoError(t, check(), "read %d", index)
	}
	// 许多请求同时撞上：都得到正确的结果。
	guessSchemaReady(t, db, failing)
	failures := make([]error, 48)
	runConcurrently(len(failures), func(i int) { failures[i] = check() })
	for i, err := range failures {
		require.NoError(t, err, "caller %d", i)
	}
	require.False(t, subUserSchemaReady())
}

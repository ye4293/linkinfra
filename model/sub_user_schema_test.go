package model

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/redistest"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// 表结构是否就绪的探测（subUserSchemaReady），以及依赖它的两处读取。

// failNextQueries 返回一个计数器：把它设成 n，接下来的 n 条查询会以 err 失败，不到数据库。
// 用来模拟探测的那一刻连接断了、超时了。
func failNextQueries(t *testing.T, db *gorm.DB, err error) *int {
	t.Helper()
	remaining := new(int)
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:fail_queries", func(tx *gorm.DB) {
		if *remaining > 0 {
			*remaining--
			_ = tx.AddError(err)
		}
	}))
	return remaining
}

// useSchemaProbeIntervals 在测试期间改两个探测间隔。
func useSchemaProbeIntervals(t *testing.T, notReady time.Duration, afterError time.Duration) {
	t.Helper()
	oldInterval, oldRetry := SubUserSchemaProbeInterval, subUserSchemaRetryAfterError
	SubUserSchemaProbeInterval, subUserSchemaRetryAfterError = notReady, afterError
	t.Cleanup(func() { SubUserSchemaProbeInterval, subUserSchemaRetryAfterError = oldInterval, oldRetry })
}

func TestIsMissingSchemaError(t *testing.T) {
	missing := []string{
		// PostgreSQL（pgx 的写法；文字会随服务端的语言设置变，认的是 SQLSTATE）
		`ERROR: column "parent_id" does not exist (SQLSTATE 42703)`,
		`ERROR: relation "sub_user_transfers" does not exist (SQLSTATE 42P01)`,
		`错误: 字段 "parent_id" 不存在 (SQLSTATE 42703)`,
		// SQLite
		"no such column: parent_id",
		"no such table: sub_user_transfers",
		// MySQL（新旧两种驱动的写法）
		"Error 1054 (42S22): Unknown column 'parent_id' in 'field list'",
		"Error 1054: Unknown column 'parent_id' in 'field list'",
		"Error 1146 (42S02): Table 'oneapi.sub_user_transfers' doesn't exist",
	}
	for _, text := range missing {
		require.True(t, isMissingSchemaError(errors.New(text)), text)
	}
	// 别的错误不能被当成“没有这一列”：它们不说明表结构的任何情况。
	other := []string{
		"unexpected EOF",
		"dial tcp 10.0.0.1:5432: connect: connection refused",
		"context deadline exceeded",
		"sql: database is closed",
		"driver: bad connection",
		`ERROR: canceling statement due to statement timeout (SQLSTATE 57014)`,
		`FATAL: remaining connection slots are reserved (SQLSTATE 53300)`,
		`ERROR: permission denied for table users (SQLSTATE 42501)`,
		"Error 1040: Too many connections",
		"Error 10540: something else",
		"Error 2006: MySQL server has gone away",
	}
	for _, text := range other {
		require.False(t, isMissingSchemaError(errors.New(text)), text)
	}
	require.False(t, isMissingSchemaError(nil))
}

// 探测的查询因为别的原因失败时，不能得出“还没有就绪”的结论。
func TestSubUserSchemaProbeFailure(t *testing.T) {
	transient := errors.New("unexpected EOF")

	// 功能上线之后的常态：表结构都在，实例重启后的第一次探测遇到连接错误。
	// 这时不能把名下有主用户的成员当成主用户处理。
	t.Run("表结构都在，第一次探测出错", func(t *testing.T) {
		db := newSubUserTestDB(t)
		// 出错之后很久才再查：这期间一直按已经就绪处理。
		useSchemaProbeIntervals(t, time.Hour, time.Hour)
		owner := addTestUser(t, db, 1, "owner", func(u *User) {
			u.Status, u.Group, u.BillingTagDiscountConfig = common.UserStatusDisabled, "Scale", `{"tag:relay-test":0.85}`
		})
		member := addTestUser(t, db, 2, "member", childOf(owner.Id))
		failing := failNextQueries(t, db, transient)

		*failing = 1
		require.True(t, subUserSchemaReady(), "探测出错时按已经就绪处理")
		require.Zero(t, *failing, "探测确实撞上了这次错误")
		// 比较的是指针本身（这个全局变量里可能留着别的测试的库）。
		require.False(t, subUserSchemaReadyFor.Load() == db, "没有得到明确的答案，不记成已经就绪")

		// 主用户被禁用的成员不可用；成员按主用户的分组和折扣计价。
		enabled, err := IsUserEnabled(member.Id)
		require.NoError(t, err)
		require.False(t, enabled)
		group, err := GetUserGroup(member.Id)
		require.NoError(t, err)
		require.Equal(t, "Scale", group)
		ratios, err := fetchBillingTagDiscountsFromDB(member.Id)
		require.NoError(t, err)
		ratio, _ := ratios.Resolve("relay-test")
		require.Equal(t, 0.85, ratio)
		require.False(t, subUserSchemaReadyFor.Load() == db, "间隔之内没有再探测")

		// 过了间隔再探测：这次得到明确的答案，记住。
		subUserSchemaRetryAfterError = 0
		require.True(t, subUserSchemaReady())
		require.True(t, subUserSchemaReadyFor.Load() == db)
	})

	// 发布期间：主节点还没有迁移，之前明确查到过“没有就绪”，这一次探测出错。维持原来的结论。
	t.Run("之前查到过没有就绪，这一次探测出错", func(t *testing.T) {
		db := newSubUserTestDB(t)
		useSchemaProbeIntervals(t, 0, 0)
		dropSubUserColumns(t, db)
		failing := failNextQueries(t, db, transient)
		require.False(t, subUserSchemaReady())

		*failing = 1
		require.False(t, subUserSchemaReady(), "探测出错时维持“还没有就绪”")
		require.Zero(t, *failing)
		// 出错之后同样要过一个间隔才再查。
		SubUserSchemaProbeInterval = time.Hour
		*failing = 1
		require.False(t, subUserSchemaReady())
		require.Equal(t, 1, *failing, "间隔之内没有再探测")
		*failing = 0

		// 主节点迁移完成，过了间隔：就绪。
		require.NoError(t, db.AutoMigrate(&User{}, &GroupConfig{}))
		require.False(t, subUserSchemaReady(), "间隔之内不重新探测")
		SubUserSchemaProbeInterval = 0
		require.True(t, subUserSchemaReady())
	})

	// 还没有就绪，而且第一次探测就出错：只能猜。猜的是已经就绪（见 subUserSchemaReady 的说明），
	// 下一次探测得到明确的答案之后改过来。
	t.Run("还没有就绪，第一次探测出错", func(t *testing.T) {
		db := newSubUserTestDB(t)
		useSchemaProbeIntervals(t, 0, 0)
		dropSubUserColumns(t, db)
		failing := failNextQueries(t, db, transient)

		*failing = 1
		require.True(t, subUserSchemaReady())
		require.False(t, subUserSchemaReady(), "下一次探测得到了明确的答案")
		require.False(t, subUserSchemaReady())
	})

	// 换了数据库连接（只在测试里发生）：之前那个库的结论不能带过来。
	t.Run("换了连接之后重新判断", func(t *testing.T) {
		first := newSubUserTestDB(t)
		useSchemaProbeIntervals(t, time.Hour, time.Hour)
		dropSubUserColumns(t, first)
		require.False(t, subUserSchemaReady())

		second := newSubUserTestDB(t)
		failing := failNextQueries(t, second, transient)
		*failing = 1
		require.True(t, subUserSchemaReady(), "新的连接上还没有得到过明确的答案：按已经就绪处理，而不是沿用上一个库的“没有就绪”")
		require.Zero(t, *failing)
	})
}

// 探测用的三条查询各点名一处新的表结构：缺哪一处都算没有就绪。
func TestSubUserSchemaProbeChecksEveryPiece(t *testing.T) {
	type piece struct {
		name string
		drop func(t *testing.T, db *gorm.DB)
	}
	pieces := []piece{
		{"users.parent_id", func(t *testing.T, db *gorm.DB) {
			require.NoError(t, db.Migrator().DropColumn(&User{}, "parent_id"))
		}},
		{"users.sub_user_seats", func(t *testing.T, db *gorm.DB) {
			require.NoError(t, db.Migrator().DropColumn(&User{}, "sub_user_seats"))
		}},
		{"group_configs.sub_user_seats", func(t *testing.T, db *gorm.DB) {
			require.NoError(t, db.Migrator().DropColumn(&GroupConfig{}, "sub_user_seats"))
		}},
	}
	for _, p := range pieces {
		t.Run(p.name, func(t *testing.T) {
			db := newSubUserTestDB(t)
			useSchemaProbeIntervals(t, 0, 0)
			p.drop(t, db)
			ready, err := probeSubUserSchema(db)
			require.NoError(t, err)
			require.False(t, ready)
			require.False(t, subUserSchemaReady())
			require.NoError(t, db.AutoMigrate(&User{}, &GroupConfig{}))
			require.True(t, subUserSchemaReady())
		})
	}
	// 流水表还没有建（它是主节点迁移的最后一步）。
	t.Run("sub_user_transfers", func(t *testing.T) {
		db := setupTestDB(t, &User{}, &GroupConfig{}, &Log{}, &Option{})
		useSchemaProbeIntervals(t, 0, 0)
		ready, err := probeSubUserSchema(db)
		require.NoError(t, err)
		require.False(t, ready)
		require.False(t, subUserSchemaReady())
		require.NoError(t, db.AutoMigrate(&SubUserTransfer{}))
		require.True(t, subUserSchemaReady())
	})
	// 连表都没有（别的包的测试库常常只建了用到的几张表）：同样是没有就绪，不是错误。
	t.Run("没有 users 表", func(t *testing.T) {
		db := setupTestDB(t, &Option{})
		useSchemaProbeIntervals(t, 0, 0)
		ready, err := probeSubUserSchema(db)
		require.NoError(t, err)
		require.False(t, ready)
	})
}

// 读用户返回给接口时，表结构是否就绪只问一次。读的过程中主节点正好迁移完、这个实例的探测间隔也正好到期时，
// 返回的席位仍然是“按等级”（-1），不是 Go 的零值 0：后台的表单会把读到的值带回来保存，0 会把账号的席位写成 0。
func TestUserReadAsksSchemaOnce(t *testing.T) {
	db := newSubUserTestDB(t)
	// 每次问都重新探测：相当于这个实例的探测间隔随时可能到期。
	useSchemaProbeIntervals(t, 0, 0)
	addTestUser(t, db, 1, "owner", func(u *User) { u.Email = "owner@example.com" })

	// 主节点的迁移发生在“下一条读 users 的查询”刚执行完的时候。
	armed := false
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:migrate_after_read", func(tx *gorm.DB) {
		if !armed || tx.Error != nil || tx.Statement.Table != "users" {
			return
		}
		armed = false
		require.NoError(t, tx.Session(&gorm.Session{NewDB: true}).AutoMigrate(&User{}, &GroupConfig{}))
	}))

	reads := []struct {
		name string
		read func() *User
	}{
		{"GetUserById（不带密码）", func() *User {
			user, err := GetUserById(1, false)
			require.NoError(t, err)
			return user
		}},
		{"GetUserById（整行）", func() *User {
			user, err := GetUserById(1, true)
			require.NoError(t, err)
			return user
		}},
		{"GetAllUsers", func() *User {
			users, err := GetAllUsers(0, 10)
			require.NoError(t, err)
			require.Len(t, users, 1)
			return users[0]
		}},
		{"GetCurrentPageUsersAndCount", func() *User {
			users, total, err := GetCurrentPageUsersAndCount(1, 10)
			require.NoError(t, err)
			require.EqualValues(t, 1, total)
			require.Len(t, users, 1)
			return users[0]
		}},
		{"SearchUsers", func() *User {
			users, err := SearchUsers("owner")
			require.NoError(t, err)
			require.Len(t, users, 1)
			return users[0]
		}},
		{"SearchUsersAndCount", func() *User {
			users, total, err := SearchUsersAndCount("owner", 1, 10, nil)
			require.NoError(t, err)
			require.EqualValues(t, 1, total)
			require.Len(t, users, 1)
			return users[0]
		}},
	}
	for _, tc := range reads {
		// 回到主节点迁移之前的样子，并忘掉上一轮得出的“已经就绪”。
		dropSubUserColumns(t, db)
		subUserSchemaReadyFor.Store(nil)
		require.False(t, subUserSchemaReady(), tc.name)

		armed = true
		user := tc.read()
		require.False(t, armed, "%s：迁移应当发生在这次读取的过程中", tc.name)
		require.True(t, subUserSchemaReady(), "%s：读完之后表结构已经就绪", tc.name)
		require.Equal(t, SubUserSeatsFollowTier, user.SubUserSeats, tc.name)
		require.Zero(t, user.ParentId, tc.name)
	}
}

// 旧版本的实例不认识子用户，按子用户自己那一行写缓存。新版本不能把这些值当成自己的：
// 新版本对子用户缓存的是按主用户算出来的值，所以用的是另一组 key。
func TestUserCachesIgnoreValuesWrittenByOlderVersions(t *testing.T) {
	db := newSubUserTestDB(t)
	fake := redistest.Use(t)
	owner := addTestUser(t, db, 1, "owner", func(u *User) {
		u.Status, u.Group, u.BillingTagDiscountConfig = common.UserStatusDisabled, "Scale", `{"tag:relay-test":0.85}`
	})
	member := addTestUser(t, db, 2, "member", childOf(owner.Id), func(u *User) { u.Group = "Start" })
	// 旧版本（不认识子用户）给这个成员写的缓存：自己是启用的，自己行上的分组，自己没有折扣。
	// 它们在滚动发布期间、或者回滚之后再升级时会留在 Redis 里。
	legacy := map[string]string{
		"user_enabled:2":           "1",
		"user_group:2":             "Start",
		"user_channel_ratios:v2:2": "",
		"user_channel_ratios:2":    "",
	}
	for key, value := range legacy {
		fake.Set(key, value)
	}

	enabled, err := CacheIsUserEnabled(member.Id)
	require.NoError(t, err)
	require.False(t, enabled, "主用户被禁用的成员不可用，即使旧版本写的缓存说它可用")
	group, err := CacheGetUserGroup(member.Id)
	require.NoError(t, err)
	require.Equal(t, "Scale", group, "成员按主用户的分组计价")
	ratio, _ := ResolveBillingTagDiscount(member.Id, "relay-test")
	require.Equal(t, 0.85, ratio, "成员按主用户的折扣计价")

	// 新版本写的是自己的 key。
	for key, want := range map[string]string{"user_enabled:v2:2": "0", "user_group:v2:2": "Scale"} {
		cached, ok := fake.Get(key)
		require.True(t, ok, key)
		require.Equal(t, want, cached, key)
	}
	cached, ok := fake.Get("billing_tag_discounts:v1:2")
	require.True(t, ok)
	require.JSONEq(t, `{"relay-test":0.85}`, cached)
	// 旧的 key 新版本不改写：旧版本的实例还在用它们，里面是它们自己那个意思的值。
	for key, value := range legacy {
		cached, ok := fake.Get(key)
		require.True(t, ok, key)
		require.Equal(t, value, cached, key)
	}

	// 清缓存时新旧一起删（主用户和它名下成员的）：这期间在新版本上做的修改，旧版本的实例也要立即重新读库。
	for _, id := range []string{"1", "2"} {
		for _, key := range []string{"user_enabled:", "user_group:", "user_channel_ratios:v2:", "user_channel_ratios:"} {
			fake.Set(key+id, "stale")
		}
	}
	_, err = CacheIsUserEnabled(owner.Id)
	require.NoError(t, err)
	_, err = CacheGetUserGroup(owner.Id)
	require.NoError(t, err)
	ResolveBillingTagDiscount(owner.Id, "relay-test")
	InvalidateUserEnabledCache(owner.Id)
	InvalidateUserGroupCache(owner.Id)
	InvalidateBillingTagDiscountCache(owner.Id)
	for _, id := range []string{"1", "2"} {
		for _, key := range []string{
			"user_enabled:v2:", "user_enabled:",
			"user_group:v2:", "user_group:",
			"billing_tag_discounts:v1:", "user_channel_ratios:v2:", "user_channel_ratios:",
		} {
			_, ok := fake.Get(key + id)
			require.False(t, ok, "%s%s 应当被清除", key, id)
		}
	}
}

// 主节点迁移的最后两步：各等级的默认席位先写好，余额流水表才建出来。
// 流水表是“表结构已经就绪”的最后一项，所以别的实例看到就绪时，读到的等级席位一定是写好的默认值。
func TestFinishSubUserSchemaSeedsSeatsBeforeTheLedgerTable(t *testing.T) {
	db := setupTestDB(t, &User{}, &GroupConfig{}, &Log{}, &Option{})
	useSchemaProbeIntervals(t, 0, 0)
	// 加列之后、写入默认值之前：四个等级的席位都是 0。
	for i, key := range []string{"Start", "Build", "Scale", "Enterprise"} {
		require.NoError(t, db.Create(&GroupConfig{GroupKey: key, DisplayName: key, Discount: 1, SortOrder: i}).Error)
	}
	require.False(t, subUserSchemaReady())

	// 建流水表的那一刻，各等级的席位是多少。
	var seatsWhenLedgerAppears map[string]int
	require.NoError(t, db.Callback().Raw().Before("gorm:raw").Register("test:watch_ledger", func(tx *gorm.DB) {
		statement := tx.Statement.SQL.String()
		if seatsWhenLedgerAppears != nil || !strings.Contains(statement, "CREATE TABLE") || !strings.Contains(statement, "sub_user_transfers") {
			return
		}
		seatsWhenLedgerAppears = groupSeats(t, tx.Session(&gorm.Session{NewDB: true}))
	}))
	require.NoError(t, finishSubUserSchema(db))
	require.Equal(t, map[string]int{"Start": 2, "Build": 3, "Scale": 6, "Enterprise": 10}, seatsWhenLedgerAppears)
	require.True(t, subUserSchemaReady())

	// 再执行一次（重启）不出错，也不改管理员改过的值。
	require.NoError(t, db.Model(&GroupConfig{}).Where("group_key = ?", "Start").Update("sub_user_seats", 0).Error)
	require.NoError(t, finishSubUserSchema(db))
	require.Equal(t, map[string]int{"Start": 0, "Build": 3, "Scale": 6, "Enterprise": 10}, groupSeats(t, db))
}

// 预扣费（余额不多的账号每个 API 请求都走）对 users 的读取都点名要读的列，不读整行。理由见 userRemindSettings。
func TestPreConsumeTokenQuotaNamesUserColumns(t *testing.T) {
	db := setupTestDB(t, &User{}, &Token{}, &GroupConfig{}, &SubUserTransfer{}, &Log{}, &Option{})
	payer := addTestUser(t, db, 1, "payer", func(u *User) { u.Quota = 100000 })
	token := Token{UserId: payer.Id, Key: "pre-consume-key", Name: "key", Status: common.TokenStatusEnabled, ExpiredTime: -1, RemainQuota: 50000}
	require.NoError(t, db.Create(&token).Error)

	var userReads []string
	capture := func(tx *gorm.DB) {
		if statement := tx.Statement.SQL.String(); strings.Contains(statement, "FROM `users`") {
			userReads = append(userReads, statement)
		}
	}
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:capture", capture))
	require.NoError(t, db.Callback().Row().After("gorm:row").Register("test:capture", capture))
	require.NoError(t, PreConsumeTokenQuota(token.Id, 1000))
	require.NoError(t, db.Callback().Query().Remove("test:capture"))
	require.NoError(t, db.Callback().Row().Remove("test:capture"))

	require.NotEmpty(t, userReads, "测试的前提：预扣费读了 users")
	for _, statement := range userReads {
		require.NotContains(t, statement, "*", "this query must name its columns")
	}
	// 行为没有变：用户的余额和令牌的额度都扣了。
	require.EqualValues(t, 99000, reloadTestUser(t, db, payer.Id).Quota)
	var stored Token
	require.NoError(t, db.First(&stored, token.Id).Error)
	require.EqualValues(t, 49000, stored.RemainQuota)
}

// guessSchemaReady 让当前的库回到“还没有得到过明确答案”，并让下一次探测出错：之后的一段时间里
// 表结构按“已经就绪”处理，但这是猜的。failing 是 failNextQueries 返回的计数器。
func guessSchemaReady(t *testing.T, db *gorm.DB, failing *int) {
	t.Helper()
	subUserSchemaMu.Lock()
	subUserSchemaProbedDB = nil
	subUserSchemaMu.Unlock()
	if subUserSchemaReadyFor.Load() == db {
		subUserSchemaReadyFor.Store(nil)
	}
	*failing = 1
	ready, confirmed := subUserSchemaState()
	require.True(t, ready, "探测出错、从来没有得到过答案：按已经就绪处理")
	require.False(t, confirmed, "但这是猜的")
	require.Zero(t, *failing, "探测确实撞上了这次错误")
}

// 新版本的实例先于主节点启动（推荐的升级顺序），而它的第一次探测就出了错：表结构按“已经就绪”处理，
// 实际上 parent_id 还不存在。每个 API 请求都要跑的三条读用户的查询这时不能以出错告终：计价那一条出错时
// 折扣按 1.0 算，按邀请码找邀请人那一条出错时被当成没有邀请人，都没有任何报错。它们拿到“没有这一列”
// 之后自己纠正：记下“还没有就绪”，不带这一列再查一次。
func TestRelayReadsCorrectThemselvesWhenReadinessWasGuessed(t *testing.T) {
	db := newSubUserTestDB(t)
	// 猜的结论在测试期间一直有效（不会因为间隔到了而重新探测）。
	useSchemaProbeIntervals(t, time.Hour, time.Hour)
	owner := addTestUser(t, db, 1, "owner", func(u *User) {
		u.Group, u.BillingTagDiscountConfig, u.AffCode = "Scale", `{"tag:relay-test":0.9}`, "aff-owner"
	})
	dropSubUserColumns(t, db)
	failing := failNextQueries(t, db, errors.New("unexpected EOF"))
	var statements []string
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:capture", func(tx *gorm.DB) {
		if sql := tx.Statement.SQL.String(); strings.Contains(sql, "FROM `users`") {
			statements = append(statements, sql)
		}
	}))

	reads := []struct {
		name string
		// columns 是这条查询点名的列（不算 parent_id）。
		columns string
		read    func(t *testing.T)
	}{
		{"鉴权", "`status`", func(t *testing.T) {
			enabled, err := IsUserEnabled(owner.Id)
			require.NoError(t, err)
			require.True(t, enabled)
		}},
		{"计价：等级分组", "`id`,`group`,`channel_ratios`", func(t *testing.T) {
			group, err := GetUserGroup(owner.Id)
			require.NoError(t, err)
			require.Equal(t, "Scale", group)
		}},
		{"计价：渠道折扣", "`id`,`group`,`channel_ratios`", func(t *testing.T) {
			ratio, _ := ResolveBillingTagDiscount(owner.Id, "relay-test")
			require.Equal(t, 0.9, ratio, "折扣没有因为读取出错而按 1.0 算")
		}},
		{"按邀请码找邀请人", "`id`", func(t *testing.T) {
			id, err := GetUserIdByAffCode("aff-owner")
			require.NoError(t, err)
			require.Equal(t, owner.Id, id)
		}},
	}
	for _, tc := range reads {
		t.Run(tc.name, func(t *testing.T) {
			guessSchemaReady(t, db, failing)
			require.False(t, SubUserSchemaConfirmed())
			statements = nil
			tc.read(t)
			// 第一条带着 parent_id（数据库回答没有这一列），第二条不带。
			require.Len(t, statements, 2)
			require.True(t, strings.HasPrefix(statements[0], "SELECT "+tc.columns+",`parent_id` FROM `users`"), statements[0])
			require.True(t, strings.HasPrefix(statements[1], "SELECT "+tc.columns+" FROM `users`"), statements[1])
			// 这次回答被记了下来：之后按没有就绪处理，不再去读这一列，也不用等下一次探测
			// （它算作一次探测的结果，间隔之内不再探测：这里让下一次探测出错，确认它没有发生）。
			*failing = 1
			ready, confirmed := subUserSchemaState()
			require.False(t, ready)
			require.False(t, confirmed)
			require.Equal(t, 1, *failing, "间隔之内没有再探测")
			*failing = 0
			statements = nil
			tc.read(t)
			require.Len(t, statements, 1)
			require.NotContains(t, statements[0], "parent_id")
		})
	}

	// 猜的时候遇到的是别的错误（不是“没有这一列”）：照常报出去，不重试，结论不变。
	t.Run("别的错误不重试", func(t *testing.T) {
		guessSchemaReady(t, db, failing)
		*failing = 1
		statements = nil
		_, err := IsUserEnabled(owner.Id)
		require.EqualError(t, err, "unexpected EOF")
		require.Zero(t, *failing, "这次读取撞上了注入的错误")
		require.Empty(t, statements, "没有再查一次")
		ready, confirmed := subUserSchemaState()
		require.True(t, ready)
		require.False(t, confirmed)
	})

	// 确认过就绪之后，“没有这一列”不会被吞掉重试：列不会凭空消失，那是别的问题，要让它报出来。
	t.Run("确认过就绪之后不重试", func(t *testing.T) {
		require.NoError(t, db.AutoMigrate(&User{}, &GroupConfig{}))
		subUserSchemaMu.Lock()
		subUserSchemaProbedDB = nil
		subUserSchemaMu.Unlock()
		ready, confirmed := subUserSchemaState()
		require.True(t, ready)
		require.True(t, confirmed)
		require.True(t, SubUserSchemaConfirmed())

		missing := failNextQueriesNamed(t, db, "test:fail_missing", errors.New("no such column: parent_id"))
		*missing = 1
		statements = nil
		_, err := IsUserEnabled(owner.Id)
		require.EqualError(t, err, "no such column: parent_id")
		require.Zero(t, *missing)
		require.Empty(t, statements, "没有再查一次")
		noteSubUserSchemaMissing(db)
		require.True(t, subUserSchemaReady(), "确认过的结论不会被改回去")
		require.True(t, SubUserSchemaConfirmed())
	})
}

// failNextQueriesNamed 同 failNextQueries，可以与它同时注册（回调的名字不同）。
func failNextQueriesNamed(t *testing.T, db *gorm.DB, name string, err error) *int {
	t.Helper()
	remaining := new(int)
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register(name, func(tx *gorm.DB) {
		if *remaining > 0 {
			*remaining--
			_ = tx.AddError(err)
		}
	}))
	return remaining
}

// 探测的间隔从它返回的时候算起。数据库没有响应时探测本身可能比间隔还久：按开始的时间记的话，
// 探测一返回间隔就已经“过了”，排在后面的每一个调用都会再探测一次、再等一次。
func TestSubUserSchemaProbeIntervalStartsWhenTheProbeReturns(t *testing.T) {
	const slow, interval = 600 * time.Millisecond, 300 * time.Millisecond
	// 每一次探测的第一条查询先等一会儿再出错；probes 是探测的次数。
	slowFailingProbes := func(t *testing.T, db *gorm.DB) *int {
		probes := new(int)
		require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:slow_probe", func(tx *gorm.DB) {
			if selects := tx.Statement.Selects; len(selects) == 2 && selects[0] == "parent_id" {
				*probes++
				time.Sleep(slow)
				_ = tx.AddError(errors.New("i/o timeout"))
			}
		}))
		return probes
	}

	t.Run("从来没有得到过答案", func(t *testing.T) {
		db := newSubUserTestDB(t)
		useSchemaProbeIntervals(t, interval, interval)
		probes := slowFailingProbes(t, db)
		require.True(t, subUserSchemaReady())
		require.Equal(t, 1, *probes)
		for i := 0; i < 3; i++ {
			require.True(t, subUserSchemaReady())
		}
		require.Equal(t, 1, *probes, "探测刚返回，间隔还没有过，不再探测")
		time.Sleep(interval + 50*time.Millisecond)
		require.True(t, subUserSchemaReady())
		require.Equal(t, 2, *probes, "过了间隔才再探测")
	})

	t.Run("之前查到过没有就绪", func(t *testing.T) {
		db := newSubUserTestDB(t)
		useSchemaProbeIntervals(t, 0, 0)
		dropSubUserColumns(t, db)
		require.False(t, subUserSchemaReady())
		SubUserSchemaProbeInterval = 0
		probes := slowFailingProbes(t, db)
		require.False(t, subUserSchemaReady())
		require.Equal(t, 1, *probes)
		SubUserSchemaProbeInterval = interval
		for i := 0; i < 3; i++ {
			require.False(t, subUserSchemaReady())
		}
		require.Equal(t, 1, *probes, "探测刚返回，间隔还没有过，不再探测")
	})
}

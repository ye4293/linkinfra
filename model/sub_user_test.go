package model

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/config"
	"github.com/songquanpeng/one-api/common/redistest"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// newSubUserTestDB 建一个子用户的表结构齐全的测试库：用户、等级配置、余额流水，另有日志和选项表。
func newSubUserTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	return setupTestDB(t, &User{}, &GroupConfig{}, &SubUserTransfer{}, &Log{}, &Option{})
}

// addTestUser 直接在库里建一个启用状态的用户。没有填邀请码时这一列留 NULL（子用户就是这样）。
func addTestUser(t *testing.T, db *gorm.DB, id int, name string, mutate ...func(*User)) *User {
	t.Helper()
	user := &User{
		Id: id, Username: name, DisplayName: name,
		Role: common.RoleCommonUser, Status: common.UserStatusEnabled,
		AccessToken: "at-" + name, Group: "Start",
	}
	for _, fn := range mutate {
		fn(user)
	}
	tx := db
	if user.AffCode == "" {
		tx = tx.Omit("aff_code")
	}
	require.NoError(t, tx.Create(user).Error)
	return user
}

func childOf(parentId int) func(*User) {
	return func(user *User) { user.ParentId = parentId }
}

func reloadTestUser(t *testing.T, db *gorm.DB, id int) User {
	t.Helper()
	var user User
	require.NoError(t, db.First(&user, "id = ?", id).Error)
	return user
}

// dropSubUserColumns 把库退回到主节点加列之前的样子（发布期间新版本实例先启动时看到的库）。
func dropSubUserColumns(t *testing.T, db *gorm.DB) {
	t.Helper()
	require.NoError(t, db.Migrator().DropColumn(&User{}, "parent_id"))
	require.NoError(t, db.Migrator().DropColumn(&User{}, "sub_user_seats"))
	require.False(t, db.Migrator().HasColumn(&User{}, "parent_id"))
	require.False(t, db.Migrator().HasColumn(&User{}, "sub_user_seats"))
	if db.Migrator().HasTable(&GroupConfig{}) {
		require.NoError(t, db.Migrator().DropColumn(&GroupConfig{}, "sub_user_seats"))
		require.False(t, db.Migrator().HasColumn(&GroupConfig{}, "sub_user_seats"))
	}
}

// 子用户按主用户的等级分组和渠道折扣计价，读取时取主用户当前的值；自己行上的值不参与。
func TestSubUserBillingFollowsParent(t *testing.T) {
	db := newSubUserTestDB(t)
	parent := addTestUser(t, db, 1, "owner", func(u *User) {
		u.Group = "Scale"
		u.BillingTagDiscountConfig = `{"tag:relay-test":0.9,"tag:vertex-claude":0.85}`
	})
	child := addTestUser(t, db, 2, "member", childOf(parent.Id), func(u *User) {
		// 子用户行上的值与主用户不同，用来确认它们没有被用到。
		u.Group = "Start"
		u.BillingTagDiscountConfig = `{"tag:relay-test":0.5}`
	})
	other := addTestUser(t, db, 3, "solo", func(u *User) { u.BillingTagDiscountConfig = `{"tag:relay-test":0.7}` })

	group := func(id int) string {
		t.Helper()
		value, err := GetUserGroup(id)
		require.NoError(t, err)
		return value
	}
	require.Equal(t, "Scale", group(parent.Id))
	require.Equal(t, "Scale", group(child.Id))
	require.Equal(t, "Start", group(other.Id))
	require.Empty(t, group(999), "用户不存在时返回空串")

	ratio, tag := ResolveBillingTagDiscount(child.Id, "vertex-claude")
	require.Equal(t, 0.85, ratio)
	require.Equal(t, "vertex-claude", tag)
	ratio, tag = ResolveBillingTagDiscount(child.Id, "relay-test")
	require.Equal(t, 0.9, ratio)
	require.Equal(t, "relay-test", tag)
	ratio, _ = ResolveBillingTagDiscount(other.Id, "relay-test")
	require.Equal(t, 0.7, ratio)

	// 主用户的分组和折扣被直接改掉（管理员编辑、等级改名的迁移脚本）：子用户不需要任何同步。
	require.NoError(t, db.Model(&User{}).Where("id = ?", parent.Id).
		Updates(map[string]interface{}{"group": "Enterprise", "channel_ratios": ""}).Error)
	require.Equal(t, "Enterprise", group(child.Id))
	ratio, tag = ResolveBillingTagDiscount(child.Id, "vertex-claude")
	require.Equal(t, 1.0, ratio, "主用户没有折扣时子用户也没有，不会退回子用户自己行上的值")
	require.Empty(t, tag)

	// 主用户的行不在了（只可能来自直接改库）：退回子用户自己的值，不报错。
	require.NoError(t, db.Exec("DELETE FROM users WHERE id = ?", parent.Id).Error)
	require.Equal(t, "Start", group(child.Id))
	ratio, _ = ResolveBillingTagDiscount(child.Id, "relay-test")
	require.Equal(t, 0.5, ratio)
}

// 主用户升级之后，子用户的分组缓存立即失效，行上的分组也跟着改；
// 主用户的折扣缓存被清除时，子用户的一并清除。
func TestSubUserBillingCachesFollowParent(t *testing.T) {
	db := newSubUserTestDB(t)
	fake := redistest.Use(t)
	require.NoError(t, db.Create(&[]GroupConfig{
		{GroupKey: "Start", DisplayName: "Start", Discount: 1, SortOrder: 0, UpgradeThreshold: 0},
		{GroupKey: "Scale", DisplayName: "Scale", Discount: 1, SortOrder: 1, UpgradeThreshold: 1000},
	}).Error)
	parent := addTestUser(t, db, 1, "owner", func(u *User) { u.BillingTagDiscountConfig = `{"tag:relay-test":0.9}` })
	child := addTestUser(t, db, 2, "member", childOf(parent.Id))
	gone := addTestUser(t, db, 3, "removed", childOf(parent.Id), func(u *User) { u.Status = common.UserStatusDeleted })
	stranger := addTestUser(t, db, 4, "solo")

	for _, id := range []int{parent.Id, child.Id, gone.Id, stranger.Id} {
		group, err := CacheGetUserGroup(id)
		require.NoError(t, err)
		require.Equal(t, "Start", group)
		_, err = CacheGetBillingTagDiscounts(id)
		require.NoError(t, err)
	}
	cached, ok := fake.Get("billing_tag_discounts:v1:2")
	require.True(t, ok)
	require.JSONEq(t, `{"relay-test":0.9}`, cached, "子用户缓存的是主用户的折扣")

	// 主用户充值达到门槛：升级。
	require.NoError(t, db.Model(&User{}).Where("id = ?", parent.Id).Update("topup_quota", 5000).Error)
	RecalcUserLevelAndRefreshCache(parent.Id)
	require.Equal(t, "Scale", reloadTestUser(t, db, parent.Id).Group)
	for _, key := range []string{"user_group:v2:1", "user_group:v2:2", "user_group:v2:3"} {
		_, ok := fake.Get(key)
		require.False(t, ok, "%s 应当被清除", key)
	}
	_, ok = fake.Get("user_group:v2:4")
	require.True(t, ok, "别的用户的缓存不受影响")
	group, err := CacheGetUserGroup(child.Id)
	require.NoError(t, err)
	require.Equal(t, "Scale", group)
	// 子用户行上的分组也改过来了（管理后台显示用），别的用户不动。
	require.Equal(t, "Scale", reloadTestUser(t, db, child.Id).Group)
	require.Equal(t, "Scale", reloadTestUser(t, db, gone.Id).Group)
	require.Equal(t, "Start", reloadTestUser(t, db, stranger.Id).Group)

	// 折扣缓存：现在的 key 和旧版本用过的两个 key，主用户和子用户的都清。
	fake.Set("user_channel_ratios:2", `{"tag:relay-test":0.9}`)
	fake.Set("user_channel_ratios:v2:2", "")
	InvalidateBillingTagDiscountCache(parent.Id)
	for _, key := range []string{"billing_tag_discounts:v1:1", "billing_tag_discounts:v1:2", "billing_tag_discounts:v1:3", "user_channel_ratios:v2:2", "user_channel_ratios:2"} {
		_, ok := fake.Get(key)
		require.False(t, ok, "%s 应当被清除", key)
	}
	_, ok = fake.Get("billing_tag_discounts:v1:4")
	require.True(t, ok)

	// 清子用户自己的缓存不会波及主用户和别的子用户。
	_, err = CacheGetUserGroup(parent.Id)
	require.NoError(t, err)
	InvalidateUserGroupCache(child.Id)
	_, ok = fake.Get("user_group:v2:1")
	require.True(t, ok)
}

// 主用户不可用（被禁用、被删除、行不存在）时，名下的子用户全部不可用；
// 主用户恢复后子用户随之恢复，子用户自己的状态不动。
func TestSubUserUsableOnlyWithParent(t *testing.T) {
	db := newSubUserTestDB(t)
	parent := addTestUser(t, db, 1, "owner")
	child := addTestUser(t, db, 2, "member", childOf(parent.Id))
	disabledChild := addTestUser(t, db, 3, "paused", childOf(parent.Id), func(u *User) { u.Status = common.UserStatusDisabled })
	hash, err := common.Password2Hash("member-pass-1")
	require.NoError(t, err)
	require.NoError(t, db.Model(&User{}).Where("id = ?", child.Id).Update("password", hash).Error)

	enabled := func(id int) bool {
		t.Helper()
		ok, err := IsUserEnabled(id)
		require.NoError(t, err)
		return ok
	}
	login := func() error {
		return (&User{Username: child.Username, Password: "member-pass-1"}).ValidateAndFill()
	}
	setParentStatus := func(status int) {
		t.Helper()
		require.NoError(t, db.Model(&User{}).Where("id = ?", parent.Id).Update("status", status).Error)
	}

	require.True(t, enabled(parent.Id))
	require.True(t, enabled(child.Id))
	require.False(t, enabled(disabledChild.Id), "被禁用的子用户不可用")
	require.False(t, enabled(999), "不存在的用户不可用")
	require.NoError(t, login())

	for _, status := range []int{common.UserStatusDisabled, common.UserStatusDeleted, 0, 9} {
		setParentStatus(status)
		require.False(t, enabled(child.Id), "主用户 status=%d", status)
		require.False(t, enabled(disabledChild.Id))
		require.Error(t, login(), "主用户 status=%d 时子用户不能登录", status)
		usable, err := IsAccountUsable(&User{Id: child.Id, Status: common.UserStatusEnabled, ParentId: parent.Id})
		require.NoError(t, err)
		require.False(t, usable)
	}

	// 恢复：子用户各自的状态没有变过。
	setParentStatus(common.UserStatusEnabled)
	require.True(t, enabled(child.Id))
	require.False(t, enabled(disabledChild.Id))
	require.NoError(t, login())
	require.Equal(t, common.UserStatusEnabled, reloadTestUser(t, db, child.Id).Status)
	require.Equal(t, common.UserStatusDisabled, reloadTestUser(t, db, disabledChild.Id).Status)

	// 主用户的行不存在。
	require.NoError(t, db.Exec("DELETE FROM users WHERE id = ?", parent.Id).Error)
	require.False(t, enabled(child.Id))
	require.Error(t, login())

	// 账号自己不是启用状态时不去看主用户；主用户不看别人。
	usable, err := IsAccountUsable(nil)
	require.NoError(t, err)
	require.False(t, usable)
	usable, err = IsAccountUsable(&User{Id: 50, Status: common.UserStatusEnabled})
	require.NoError(t, err)
	require.True(t, usable)
}

// 开着 Redis 时：主用户的状态一变，子用户的“是否可用”缓存立即失效。
func TestSubUserEnabledCacheFollowsParent(t *testing.T) {
	db := newSubUserTestDB(t)
	fake := redistest.Use(t)
	parent := addTestUser(t, db, 1, "owner")
	child := addTestUser(t, db, 2, "member", childOf(parent.Id))
	stranger := addTestUser(t, db, 3, "solo")

	enabled := func(id int) bool {
		t.Helper()
		ok, err := CacheIsUserEnabled(id)
		require.NoError(t, err)
		return ok
	}
	require.True(t, enabled(child.Id))
	require.True(t, enabled(stranger.Id))

	// 管理员的禁用按钮。
	require.NoError(t, UpdateUserStatusAndRole(parent.Id, common.UserStatusDisabled, 0))
	require.False(t, enabled(parent.Id))
	require.False(t, enabled(child.Id), "主用户被禁用后，子用户的令牌应当立即被拒")
	_, ok := fake.Get("user_enabled:v2:3")
	require.True(t, ok, "别的用户的缓存不受影响")

	require.NoError(t, UpdateUserStatusAndRole(parent.Id, common.UserStatusEnabled, 0))
	require.True(t, enabled(child.Id), "主用户恢复后，子用户应当立即可用")

	// 管理员在用户编辑页改状态。
	require.NoError(t, (&User{Id: parent.Id, Status: common.UserStatusDisabled}).Update(false))
	require.False(t, enabled(child.Id))
	require.NoError(t, (&User{Id: parent.Id, Status: common.UserStatusEnabled}).Update(false))
	require.True(t, enabled(child.Id))

	// 还有成员的主用户不能删除：被拒绝，成员照常可用。
	require.ErrorIs(t, DeleteUserById(parent.Id), ErrUserHasSubUsers)
	require.Equal(t, common.UserStatusEnabled, reloadTestUser(t, db, parent.Id).Status)
	require.True(t, enabled(child.Id))

	// 子用户自己的状态变化只清自己的缓存。
	require.True(t, enabled(stranger.Id))
	require.NoError(t, UpdateUserStatusAndRole(child.Id, common.UserStatusDisabled, 0))
	_, ok = fake.Get("user_enabled:v2:3")
	require.True(t, ok)
}

// 子用户不能当邀请人。
func TestSubUserCannotBeInviter(t *testing.T) {
	db := newSubUserTestDB(t)
	parent := addTestUser(t, db, 1, "owner", func(u *User) { u.AffCode = "own1" })
	// 子用户本来没有邀请码；这里模拟库里的数据被直接改过。
	addTestUser(t, db, 2, "member", childOf(parent.Id), func(u *User) { u.AffCode = "sub1" })

	id, err := GetUserIdByAffCode("own1")
	require.NoError(t, err)
	require.Equal(t, parent.Id, id)

	id, err = GetUserIdByAffCode("sub1")
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	require.Zero(t, id)

	_, err = GetUserIdByAffCode("nope")
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, err = GetUserIdByAffCode("")
	require.Error(t, err)
}

// 每个 API 请求都要跑的读用户的查询（鉴权、取等级分组、取渠道折扣）必须点名要读的列，不能读整行。
// 理由见 relayUserColumns：PostgreSQL 上表加了列之后，已经预编译的 SELECT * 会失败，直到重新预编译。
// SQLite 没有这个现象，所以这里检查的是发出去的 SQL；真实的 PostgreSQL 上的行为见
// TestPGRelayUserQueriesSurviveAddColumn（只在有 PostgreSQL 时运行）。
func TestRelayUserQueriesNameTheirColumns(t *testing.T) {
	selectList := regexp.MustCompile("^SELECT (.+) FROM `users` ")
	// capture 运行 fn，返回期间对 users 表发出的每条查询点名的列。
	capture := func(t *testing.T, db *gorm.DB, fn func()) [][]string {
		t.Helper()
		var statements []string
		require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:capture", func(tx *gorm.DB) {
			statements = append(statements, tx.Statement.SQL.String())
		}))
		fn()
		require.NoError(t, db.Callback().Query().Remove("test:capture"))
		var lists [][]string
		for _, statement := range statements {
			match := selectList.FindStringSubmatch(statement)
			require.NotNil(t, match, "unexpected statement: %s", statement)
			require.NotContains(t, match[1], "*", "this query must name its columns: %s", statement)
			lists = append(lists, strings.Split(strings.ReplaceAll(match[1], "`", ""), ","))
		}
		return lists
	}
	seed := func(t *testing.T, db *gorm.DB) (parentId int, childId int) {
		t.Helper()
		parent := addTestUser(t, db, 1, "owner", func(u *User) {
			u.Group, u.BillingTagDiscountConfig, u.AffCode, u.UserRemindThreshold = "Scale", `{"tag:relay-test":0.9}`, "aff-owner", 777
		})
		child := addTestUser(t, db, 2, "member", childOf(parent.Id), func(u *User) { u.Group, u.BillingTagDiscountConfig = "Start", `{"tag:relay-test":0.5}` })
		return parent.Id, child.Id
	}
	// 另外两条同样不能读整行的查询：注册时按邀请码找邀请人（出错会被当成没有邀请人，邀请关系悄悄丢掉），
	// 预扣费时读余额提醒的设置（余额不多的账号每个 API 请求都走）。
	others := func(t *testing.T, db *gorm.DB, parentId int, inviterColumns []string) {
		t.Helper()
		require.Equal(t, [][]string{inviterColumns}, capture(t, db, func() {
			id, err := GetUserIdByAffCode("aff-owner")
			require.NoError(t, err)
			require.Equal(t, parentId, id)
		}))
		require.Equal(t, [][]string{{"user_remind_threshold", "user_last_notice_time"}}, capture(t, db, func() {
			settings, err := userRemindSettings(parentId)
			require.NoError(t, err)
			require.EqualValues(t, 777, settings.UserRemindThreshold)
		}))
		_, err := userRemindSettings(9999)
		require.ErrorIs(t, err, gorm.ErrRecordNotFound, "用户不存在时报错，与原来读整行时一样")
	}
	ratioOf := func(t *testing.T, userId int) float64 {
		t.Helper()
		ratios, err := fetchBillingTagDiscountsFromDB(userId)
		require.NoError(t, err)
		ratio, _ := ratios.Resolve("relay-test")
		return ratio
	}

	t.Run("表结构就绪", func(t *testing.T) {
		db := newSubUserTestDB(t)
		_, childId := seed(t, db)
		require.True(t, subUserSchemaReady())

		// 鉴权：先读自己的状态和归属，再读主用户的状态。
		require.Equal(t, [][]string{{"status", "parent_id"}, {"status"}}, capture(t, db, func() {
			enabled, err := IsUserEnabled(childId)
			require.NoError(t, err)
			require.True(t, enabled)
		}))
		// 计价：先读自己，再读主用户，用的是主用户的值。
		billing := [][]string{{"id", "group", "channel_ratios", "parent_id"}, {"id", "group", "channel_ratios"}}
		require.Equal(t, billing, capture(t, db, func() {
			group, err := GetUserGroup(childId)
			require.NoError(t, err)
			require.Equal(t, "Scale", group)
		}))
		require.Equal(t, billing, capture(t, db, func() {
			require.Equal(t, 0.9, ratioOf(t, childId))
		}))
		others(t, db, 1, []string{"id", "parent_id"})
	})

	// 等级分组的列名 group 在三种数据库里都是保留字。线上版本（v0.1.49）读它的时候按数据库各写各的引号，
	// 现在交给 GORM 加。SQLite 和 PostgreSQL 实际执行过；这里把 PostgreSQL 和 MySQL 上生成的语句钉住
	// （只生成 SQL，不连接数据库）。
	t.Run("PostgreSQL 和 MySQL 上的写法", func(t *testing.T) {
		cases := []struct {
			name      string
			dialector gorm.Dialector
			billing   string
			enabled   string
		}{
			{
				"postgres",
				postgres.New(postgres.Config{DSN: "host=127.0.0.1 port=1 user=u dbname=d sslmode=disable", PreferSimpleProtocol: true}),
				`SELECT "id","group","channel_ratios","parent_id" FROM "users" WHERE id = $1 LIMIT `,
				`SELECT "status","parent_id" FROM "users" WHERE id = $1 LIMIT `,
			},
			{
				"mysql",
				mysql.New(mysql.Config{DSN: "u:p@tcp(127.0.0.1:1)/d", SkipInitializeWithVersion: true}),
				"SELECT `id`,`group`,`channel_ratios`,`parent_id` FROM `users` WHERE id = ? LIMIT ",
				"SELECT `status`,`parent_id` FROM `users` WHERE id = ? LIMIT ",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				db, err := gorm.Open(tc.dialector, &gorm.Config{
					DryRun: true, DisableAutomaticPing: true,
					Logger: gormlogger.Default.LogMode(gormlogger.Silent),
				})
				require.NoError(t, err)
				var statements []string
				require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:capture", func(tx *gorm.DB) {
					statements = append(statements, tx.Statement.SQL.String())
				}))
				// 把全局的连接换成它，并标成表结构已经就绪（没有连接，探测不了）。
				origDB, origReady := DB, subUserSchemaReadyFor.Load()
				DB = db
				subUserSchemaReadyFor.Store(db)
				t.Cleanup(func() {
					DB = origDB
					subUserSchemaReadyFor.Store(origReady)
				})

				// 不执行的查询读不到行：分组是空串，账号不可用，都不报错。
				group, err := GetUserGroup(7)
				require.NoError(t, err)
				require.Empty(t, group)
				enabled, err := IsUserEnabled(7)
				require.NoError(t, err)
				require.False(t, enabled)
				require.Len(t, statements, 2)
				require.True(t, strings.HasPrefix(statements[0], tc.billing), statements[0])
				require.True(t, strings.HasPrefix(statements[1], tc.enabled), statements[1])
			})
		}
	})

	t.Run("主节点加列之前", func(t *testing.T) {
		db := newSubUserTestDB(t)
		oldInterval := SubUserSchemaProbeInterval
		SubUserSchemaProbeInterval = time.Hour
		t.Cleanup(func() { SubUserSchemaProbeInterval = oldInterval })
		_, childId := seed(t, db)
		dropSubUserColumns(t, db)
		require.False(t, subUserSchemaReady())

		// 这时不读 parent_id（这一列还不存在），每个账号都按主用户处理：只有一条查询，用自己行上的值。
		require.Equal(t, [][]string{{"status"}}, capture(t, db, func() {
			enabled, err := IsUserEnabled(childId)
			require.NoError(t, err)
			require.True(t, enabled)
		}))
		require.Equal(t, [][]string{{"id", "group", "channel_ratios"}}, capture(t, db, func() {
			group, err := GetUserGroup(childId)
			require.NoError(t, err)
			require.Equal(t, "Start", group)
		}))
		require.Equal(t, [][]string{{"id", "group", "channel_ratios"}}, capture(t, db, func() {
			require.Equal(t, 0.5, ratioOf(t, childId))
		}))
		others(t, db, 1, []string{"id"})
	})
}

// 发布期间新版本的实例可能先于主节点启动：这时 users 表还没有 parent_id 和 sub_user_seats，
// 注册、读用户、计价和鉴权用到的读取都要照常工作。主节点加列之后不需要重启就能用上。
func TestUserQueriesBeforeSubUserColumnsExist(t *testing.T) {
	db := newSubUserTestDB(t)
	fake := redistest.Use(t)
	oldInterval := SubUserSchemaProbeInterval
	SubUserSchemaProbeInterval = time.Hour
	t.Cleanup(func() { SubUserSchemaProbeInterval = oldInterval })
	require.NoError(t, db.Create(&[]GroupConfig{
		{GroupKey: "Start", DisplayName: "Start", Discount: 1, SortOrder: 0, UpgradeThreshold: 0},
		{GroupKey: "Scale", DisplayName: "Scale", Discount: 1, SortOrder: 1, UpgradeThreshold: 1000},
	}).Error)
	dropSubUserColumns(t, db)
	require.False(t, subUserSchemaReady())

	// 注册。
	registered := &User{Username: "newcomer", Password: "newcomer-pass", DisplayName: "newcomer", Email: "new@example.com"}
	require.NoError(t, registered.Insert(0))
	require.NotZero(t, registered.Id)
	require.Equal(t, SubUserSeatsFollowTier, registered.SubUserSeats)
	require.NoError(t, db.Model(&User{}).Where("id = ?", registered.Id).
		Updates(map[string]interface{}{"channel_ratios": `{"tag:relay-test":0.9}`, "topup_quota": 5000}).Error)

	// 读用户：单个和列表，都不带密码。
	loaded, err := GetUserById(registered.Id, false)
	require.NoError(t, err)
	require.Equal(t, "newcomer", loaded.Username)
	require.Empty(t, loaded.Password)
	// 席位读出来是“按等级”（-1），不是 0：0 的意思是管理员把这个账号的席位设成了 0。
	require.Equal(t, SubUserSeatsFollowTier, loaded.SubUserSeats)
	full, err := GetUserById(registered.Id, true)
	require.NoError(t, err)
	require.NotEmpty(t, full.Password)
	require.Zero(t, full.ParentId)
	require.Equal(t, SubUserSeatsFollowTier, full.SubUserSeats)

	page, total, err := GetCurrentPageUsersAndCount(1, 10)
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.Len(t, page, 1)
	require.Empty(t, page[0].Password)
	require.Equal(t, SubUserSeatsFollowTier, page[0].SubUserSeats)
	all, err := GetAllUsers(0, 10)
	require.NoError(t, err)
	require.Len(t, all, 1)
	require.Equal(t, SubUserSeatsFollowTier, all[0].SubUserSeats)
	found, total, err := SearchUsersAndCount("newcomer", 1, 10, nil)
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.Len(t, found, 1)
	require.Empty(t, found[0].Password)
	require.Equal(t, SubUserSeatsFollowTier, found[0].SubUserSeats)
	matched, err := SearchUsers("newcomer")
	require.NoError(t, err)
	require.Len(t, matched, 1)
	require.Equal(t, SubUserSeatsFollowTier, matched[0].SubUserSeats)

	// 计价和鉴权用到的读取。
	group, err := CacheGetUserGroup(registered.Id)
	require.NoError(t, err)
	require.Equal(t, "Start", group)
	ratio, _ := ResolveBillingTagDiscount(registered.Id, "relay-test")
	require.Equal(t, 0.9, ratio)
	enabled, err := CacheIsUserEnabled(registered.Id)
	require.NoError(t, err)
	require.True(t, enabled)
	require.NotNil(t, ValidateAccessToken(registered.AccessToken))
	require.NoError(t, (&User{Username: "newcomer", Password: "newcomer-pass"}).ValidateAndFill())
	inviter, err := GetUserIdByAffCode(registered.AffCode)
	require.NoError(t, err)
	require.Equal(t, registered.Id, inviter)

	// 状态变化、升级：按 parent_id 找子用户的步骤被跳过，其余照常。
	require.NoError(t, UpdateUserStatusAndRole(registered.Id, common.UserStatusDisabled, 0))
	enabled, err = CacheIsUserEnabled(registered.Id)
	require.NoError(t, err)
	require.False(t, enabled)
	require.NoError(t, UpdateUserStatusAndRole(registered.Id, common.UserStatusEnabled, 0))
	RecalcUserLevelAndRefreshCache(registered.Id)
	require.Equal(t, "Scale", reloadTestUser(t, db, registered.Id).Group)
	_, ok := fake.Get("user_group:v2:1")
	require.False(t, ok)
	InvalidateBillingTagDiscountCache(registered.Id)
	seats, err := EffectiveSubUserSeats(full)
	require.NoError(t, err)
	require.Zero(t, seats, "列不存在时读到的席位是 0")

	// 主节点完成加列。
	require.NoError(t, db.AutoMigrate(&User{}, &GroupConfig{}))
	require.False(t, subUserSchemaReady(), "刚确认过列不存在，间隔之内不重复查询")
	SubUserSchemaProbeInterval = 0
	require.True(t, subUserSchemaReady())
	SubUserSchemaProbeInterval = time.Hour
	require.True(t, subUserSchemaReady(), "确认存在之后不再查询")

	migrated := reloadTestUser(t, db, registered.Id)
	require.Zero(t, migrated.ParentId)
	require.Equal(t, SubUserSeatsFollowTier, migrated.SubUserSeats, "已有的行拿到默认值 -1（按等级）")
	child := addTestUser(t, db, 50, "member", childOf(registered.Id))
	group, err = GetUserGroup(child.Id)
	require.NoError(t, err)
	require.Equal(t, "Scale", group)
	loaded, err = GetUserById(child.Id, false)
	require.NoError(t, err)
	require.Equal(t, registered.Id, loaded.ParentId)
	require.Empty(t, loaded.Password)
}

// 普通注册不会把账号建成子用户，也不会带上别人的席位设置。
func TestInsertAlwaysCreatesMainAccount(t *testing.T) {
	db := newSubUserTestDB(t)
	user := &User{Username: "regular", Password: "regular-pass", ParentId: 7, SubUserSeats: 99}
	require.NoError(t, user.Insert(0))
	stored := reloadTestUser(t, db, user.Id)
	require.Zero(t, stored.ParentId)
	require.Equal(t, SubUserSeatsFollowTier, stored.SubUserSeats)
	require.Zero(t, user.ParentId)
	require.Equal(t, SubUserSeatsFollowTier, user.SubUserSeats)
}

// 主节点的迁移是一条一条执行的，中间有只完成了一部分的时刻：
// users 的两列、等级配置的席位列、余额流水表四处都在，才算表结构就绪。
func TestSubUserSchemaReadyNeedsWholeSchema(t *testing.T) {
	// 缺一张表的情况：建库时就不建它。缺一列的情况：去掉这一列。
	type missingPiece struct {
		tables     []interface{}
		withoutCol func(db *gorm.DB) error
	}
	all := []interface{}{&User{}, &GroupConfig{}, &SubUserTransfer{}, &Log{}, &Option{}}
	missing := map[string]missingPiece{
		"users.parent_id":              {all, func(db *gorm.DB) error { return db.Migrator().DropColumn(&User{}, "parent_id") }},
		"users.sub_user_seats":         {all, func(db *gorm.DB) error { return db.Migrator().DropColumn(&User{}, "sub_user_seats") }},
		"group_configs.sub_user_seats": {all, func(db *gorm.DB) error { return db.Migrator().DropColumn(&GroupConfig{}, "sub_user_seats") }},
		"sub_user_transfers 表":         {[]interface{}{&User{}, &GroupConfig{}, &Log{}, &Option{}}, nil},
		"group_configs 表":              {[]interface{}{&User{}, &SubUserTransfer{}, &Log{}, &Option{}}, nil},
	}
	for name, piece := range missing {
		t.Run("缺 "+name, func(t *testing.T) {
			db := setupTestDB(t, piece.tables...)
			oldInterval := SubUserSchemaProbeInterval
			SubUserSchemaProbeInterval = 0
			t.Cleanup(func() { SubUserSchemaProbeInterval = oldInterval })
			addTestUser(t, db, 1, "owner", func(u *User) { u.SubUserSeats = 5 })
			if piece.withoutCol != nil {
				require.NoError(t, piece.withoutCol(db))
			}

			require.False(t, subUserSchemaReady())
			require.False(t, SubUserSchemaReady())
			require.Equal(t, []string{"password", "parent_id", "sub_user_seats"}, beginUserRead().omits())
			require.Nil(t, subUserIds(1))
			_, err := CreateSubUser(1, "early", testMemberPassword, "", 0)
			require.ErrorIs(t, err, ErrSubUserNotReady)
			// 这时读出来的席位是“按等级”，不管库里有没有这一列、里面是什么。
			loaded, err := GetUserById(1, false)
			require.NoError(t, err)
			require.Equal(t, SubUserSeatsFollowTier, loaded.SubUserSeats)
			// 生效的席位数是 0，和“创建成员还不可用”一致：即使等级配置里已经读得到席位。
			for _, user := range []*User{loaded, {Id: 1, Group: "Start", SubUserSeats: 5}, {Id: 1, Group: "Start", SubUserSeats: SubUserSeatsFollowTier}} {
				seats, err := EffectiveSubUserSeats(user)
				require.NoError(t, err)
				require.Zero(t, seats)
			}
			summary, err := GetSubUserSummary(1)
			require.NoError(t, err)
			require.Equal(t, SubUserSummary{}, *summary)
			// 已用席位数不去查还不存在的列。
			used, err := CountSubUsers(1)
			require.NoError(t, err)
			require.Zero(t, used)

			require.NoError(t, db.AutoMigrate(&User{}, &GroupConfig{}, &SubUserTransfer{}))
			require.True(t, subUserSchemaReady())
			require.Equal(t, []string{"password"}, beginUserRead().omits())
		})
	}
}

// 用真实的启动流程（主节点、SQLite 文件）确认迁移接上了：
// users 有新列和索引，四个等级带着默认席位；重启不覆盖管理员改过的值。
func TestInitDBMigratesSubUserSchema(t *testing.T) {
	oldPath, oldMaster, oldSQLite := common.SQLitePath, config.IsMasterNode, common.UsingSQLite
	oldRatio := common.GroupRatio
	t.Cleanup(func() {
		common.SQLitePath, config.IsMasterNode, common.UsingSQLite = oldPath, oldMaster, oldSQLite
		common.GroupRatio = oldRatio
	})
	common.SQLitePath = filepath.Join(t.TempDir(), "sub-user-init-test")
	common.GroupRatio = map[string]float64{"Start": 1, "Build": 1, "Scale": 1, "Enterprise": 1}
	config.IsMasterNode = true
	const noSuchEnv = "SUB_USER_TEST_DSN_THAT_IS_NOT_SET"
	defaults := map[string]int{"Start": 2, "Build": 3, "Scale": 6, "Enterprise": 10}
	assertMigrated := func(db *gorm.DB) {
		t.Helper()
		require.True(t, db.Migrator().HasColumn(&User{}, "parent_id"))
		require.True(t, db.Migrator().HasColumn(&User{}, "sub_user_seats"))
		require.True(t, db.Migrator().HasIndex(&User{}, "idx_users_parent_id"))
		require.True(t, db.Migrator().HasColumn(&GroupConfig{}, "sub_user_seats"))
		require.True(t, db.Migrator().HasTable(&SubUserTransfer{}))
	}

	// 全新的库。
	db, err := InitDB(noSuchEnv)
	require.NoError(t, err)
	t.Cleanup(func() { _ = closeDB(db) })
	assertMigrated(db)
	require.Equal(t, defaults, groupSeats(t, db))
	// 新建的用户默认按等级取席位。
	require.NoError(t, db.Create(&User{Username: "first", AccessToken: "at-first", AffCode: "aff-first"}).Error)
	var first User
	require.NoError(t, db.First(&first, "username = ?", "first").Error)
	require.Zero(t, first.ParentId)
	require.Equal(t, SubUserSeatsFollowTier, first.SubUserSeats)

	// 退回到升级之前的样子，这是线上的情况：用户和等级配置已经有了，
	// 但没有新加的几列，也没有写入过默认席位的标记。
	// 余额流水表留着：启动时建表这一步，上面全新的库已经走过了，和别的表在不在没有关系。
	require.NoError(t, db.Migrator().DropColumn(&GroupConfig{}, "sub_user_seats"))
	require.NoError(t, db.Migrator().DropColumn(&User{}, "parent_id"))
	require.NoError(t, db.Migrator().DropColumn(&User{}, "sub_user_seats"))
	require.NoError(t, db.Where(&Option{Key: migratedSubUserSeatsOptionKey}).Delete(&Option{}).Error)
	require.NoError(t, closeDB(db))

	// 主节点升级后启动：加列，已有的用户按等级取席位，已有的四个等级写入默认席位。
	db, err = InitDB(noSuchEnv)
	require.NoError(t, err)
	assertMigrated(db)
	require.Equal(t, defaults, groupSeats(t, db))
	require.NoError(t, db.First(&first, "username = ?", "first").Error)
	require.Zero(t, first.ParentId)
	require.Equal(t, SubUserSeatsFollowTier, first.SubUserSeats)

	// 管理员关掉 Start 的席位，然后重启：不会被改回默认值。
	require.NoError(t, db.Model(&GroupConfig{}).Where("group_key = ?", "Start").Update("sub_user_seats", 0).Error)
	require.NoError(t, closeDB(db))
	db, err = InitDB(noSuchEnv)
	require.NoError(t, err)
	require.Equal(t, map[string]int{"Start": 0, "Build": 3, "Scale": 6, "Enterprise": 10}, groupSeats(t, db))

	// 非主节点不做迁移：连上一个没有新列的库时不会去加列。
	require.NoError(t, db.Migrator().DropColumn(&User{}, "sub_user_seats"))
	require.NoError(t, closeDB(db))
	config.IsMasterNode = false
	db, err = InitDB(noSuchEnv)
	require.NoError(t, err)
	require.False(t, db.Migrator().HasColumn(&User{}, "sub_user_seats"))
}

// 席位数：管理员单独设置过就用设置的值，否则按等级；子用户总是 0。
func TestEffectiveSubUserSeats(t *testing.T) {
	db := newSubUserTestDB(t)
	require.NoError(t, db.Create(&[]GroupConfig{
		{GroupKey: "Start", DisplayName: "Start", Discount: 1, SubUserSeats: 2},
		{GroupKey: "Enterprise", DisplayName: "Enterprise", Discount: 1, SortOrder: 1, SubUserSeats: 10},
		{GroupKey: "Huge", DisplayName: "Huge", Discount: 1, SortOrder: 2, SubUserSeats: 9000},
	}).Error)
	// 没有席位的等级：GORM 创建时不写零值，建完再改成 0。
	require.NoError(t, db.Create(&GroupConfig{GroupKey: "None", DisplayName: "None", Discount: 1, SortOrder: 3}).Error)

	cases := []struct {
		name string
		user User
		want int
	}{
		{"按等级", User{Group: "Start", SubUserSeats: SubUserSeatsFollowTier}, 2},
		{"按等级（高档）", User{Group: "Enterprise", SubUserSeats: SubUserSeatsFollowTier}, 10},
		{"等级没有席位", User{Group: "None", SubUserSeats: SubUserSeatsFollowTier}, 0},
		{"分组不在等级配置里", User{Group: "Legacy", SubUserSeats: SubUserSeatsFollowTier}, 0},
		{"单独设置优先于等级", User{Group: "Start", SubUserSeats: 7}, 7},
		{"单独设置为 0：不能创建", User{Group: "Enterprise", SubUserSeats: 0}, 0},
		{"单独设置超过上限", User{Group: "Start", SubUserSeats: 100000}, SubUserSeatsMax},
		{"等级配置超过上限", User{Group: "Huge", SubUserSeats: SubUserSeatsFollowTier}, SubUserSeatsMax},
		{"比 -1 更小的值同样按等级", User{Group: "Start", SubUserSeats: -5}, 2},
		{"子用户没有席位", User{Group: "Enterprise", SubUserSeats: 50, ParentId: 3}, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			user := tc.user
			seats, err := EffectiveSubUserSeats(&user)
			require.NoError(t, err)
			require.Equal(t, tc.want, seats)
		})
	}
	seats, err := EffectiveSubUserSeats(nil)
	require.NoError(t, err)
	require.Zero(t, seats)
}

func groupSeats(t *testing.T, db *gorm.DB) map[string]int {
	t.Helper()
	var configs []GroupConfig
	require.NoError(t, db.Find(&configs).Error)
	seats := map[string]int{}
	for _, config := range configs {
		seats[config.GroupKey] = config.SubUserSeats
	}
	return seats
}

// 全新的库：初始化等级配置时就带上默认席位。
func TestInitGroupConfigsSeedsSubUserSeats(t *testing.T) {
	db := newSubUserTestDB(t)
	oldRatio := common.GroupRatio
	common.GroupRatio = map[string]float64{"Start": 1, "Build": 1, "Scale": 1, "Enterprise": 1, "Partner": 1}
	t.Cleanup(func() { common.GroupRatio = oldRatio })

	require.NoError(t, InitGroupConfigs(db))
	require.Equal(t, map[string]int{"Start": 2, "Build": 3, "Scale": 6, "Enterprise": 10, "Partner": 0}, groupSeats(t, db))
	// 随后的一次性写入不改变结果。
	require.NoError(t, SeedSubUserSeatDefaults(db))
	require.Equal(t, map[string]int{"Start": 2, "Build": 3, "Scale": 6, "Enterprise": 10, "Partner": 0}, groupSeats(t, db))
}

// 已有的库：加列之后席位全是 0，按键名写入默认值，只做一次。
func TestSeedSubUserSeatDefaults(t *testing.T) {
	db := newSubUserTestDB(t)
	for order, key := range []string{"Start", "Build", "Scale", "Enterprise", "Lv9"} {
		require.NoError(t, db.Create(&GroupConfig{GroupKey: key, DisplayName: key, Discount: 1, SortOrder: order}).Error)
	}
	require.Equal(t, map[string]int{"Start": 0, "Build": 0, "Scale": 0, "Enterprise": 0, "Lv9": 0}, groupSeats(t, db))

	require.NoError(t, SeedSubUserSeatDefaults(db))
	require.Equal(t, map[string]int{"Start": 2, "Build": 3, "Scale": 6, "Enterprise": 10, "Lv9": 0}, groupSeats(t, db))
	var flag Option
	require.NoError(t, db.Where(&Option{Key: "MigratedSubUserSeatsV1"}).First(&flag).Error)

	// 管理员之后把 Start 关掉、把 Build 调大：重启不会改回默认值。
	require.NoError(t, db.Model(&GroupConfig{}).Where("group_key = ?", "Start").Update("sub_user_seats", 0).Error)
	require.NoError(t, db.Model(&GroupConfig{}).Where("group_key = ?", "Build").Update("sub_user_seats", 25).Error)
	require.NoError(t, SeedSubUserSeatDefaults(db))
	require.Equal(t, map[string]int{"Start": 0, "Build": 25, "Scale": 6, "Enterprise": 10, "Lv9": 0}, groupSeats(t, db))
}

// 写入默认值之前管理员已经填过的等级不覆盖。
func TestSeedSubUserSeatDefaultsKeepsExistingValues(t *testing.T) {
	db := newSubUserTestDB(t)
	for order, key := range []string{"Start", "Build", "Scale", "Enterprise"} {
		require.NoError(t, db.Create(&GroupConfig{GroupKey: key, DisplayName: key, Discount: 1, SortOrder: order}).Error)
	}
	require.NoError(t, db.Model(&GroupConfig{}).Where("group_key = ?", "Scale").Update("sub_user_seats", 40).Error)
	require.NoError(t, db.Model(&GroupConfig{}).Where("group_key = ?", "Start").Update("sub_user_seats", 1).Error)

	require.NoError(t, SeedSubUserSeatDefaults(db))
	require.Equal(t, map[string]int{"Start": 1, "Build": 3, "Scale": 40, "Enterprise": 10}, groupSeats(t, db))
}

// 等级一个也对不上时不报错，标记照样写入（之后由管理员手动填）。
func TestSeedSubUserSeatDefaultsWithUnknownTiers(t *testing.T) {
	db := newSubUserTestDB(t)
	require.NoError(t, db.Create(&GroupConfig{GroupKey: "Lv1", DisplayName: "Lv1", Discount: 1}).Error)
	require.NoError(t, SeedSubUserSeatDefaults(db))
	require.Equal(t, map[string]int{"Lv1": 0}, groupSeats(t, db))
	var count int64
	require.NoError(t, db.Model(&Option{}).Where(&Option{Key: "MigratedSubUserSeatsV1"}).Count(&count).Error)
	require.EqualValues(t, 1, count)
}

// 保存等级配置不带席位这一列：没有提交席位时原值不动；这一列还不存在时保存照常成功。
func TestGroupConfigWritesLeaveSeatsAlone(t *testing.T) {
	db := newSubUserTestDB(t)
	config := &GroupConfig{GroupKey: "Scale", DisplayName: "Scale", Discount: 1, SubUserSeats: 99}
	require.NoError(t, CreateGroupConfig(config, nil))
	require.Equal(t, map[string]int{"Scale": 0}, groupSeats(t, db), "没有提交席位时新建的等级是 0")

	six := 6
	require.NoError(t, UpdateGroupConfig(&GroupConfig{ID: config.ID, GroupKey: "Scale", DisplayName: "Scale", Discount: 0.9}, &six))
	require.Equal(t, map[string]int{"Scale": 6}, groupSeats(t, db))

	// 旧前端保存：对象里没有席位（零值）。
	require.NoError(t, UpdateGroupConfig(&GroupConfig{ID: config.ID, GroupKey: "Scale", DisplayName: "Scale Plus", Discount: 0.8}, nil))
	stored, err := GetGroupConfigByID(config.ID)
	require.NoError(t, err)
	require.Equal(t, 6, stored.SubUserSeats)
	require.Equal(t, "Scale Plus", stored.DisplayName)
	require.Equal(t, 0.8, stored.Discount)

	// 清成 0 要能写进去。
	zero := 0
	require.NoError(t, UpdateGroupConfig(&GroupConfig{ID: config.ID, GroupKey: "Scale", DisplayName: "Scale Plus", Discount: 0.8}, &zero))
	require.Equal(t, map[string]int{"Scale": 0}, groupSeats(t, db))

	// 新建时带席位。
	three := 3
	require.NoError(t, CreateGroupConfig(&GroupConfig{GroupKey: "Build", DisplayName: "Build", Discount: 1, SortOrder: 1}, &three))
	require.Equal(t, map[string]int{"Scale": 0, "Build": 3}, groupSeats(t, db))

	// 这一列还不存在：不带席位的保存和创建照常成功，带席位的报错并且整个保存不生效。
	require.NoError(t, db.Migrator().DropColumn(&GroupConfig{}, "sub_user_seats"))
	require.NoError(t, UpdateGroupConfig(&GroupConfig{ID: config.ID, GroupKey: "Scale", DisplayName: "Scale Legacy", Discount: 0.7}, nil))
	require.NoError(t, CreateGroupConfig(&GroupConfig{GroupKey: "Enterprise", DisplayName: "Enterprise", Discount: 1, SortOrder: 2}, nil))
	require.Error(t, UpdateGroupConfig(&GroupConfig{ID: config.ID, GroupKey: "Scale", DisplayName: "Scale Broken", Discount: 0.6}, &six))
	stored, err = GetGroupConfigByID(config.ID)
	require.NoError(t, err)
	require.Equal(t, "Scale Legacy", stored.DisplayName, "席位写不进去时，同一次保存的其他字段也不应该生效")
	require.Zero(t, stored.SubUserSeats)
	configs, err := GetAllGroupConfigs()
	require.NoError(t, err)
	require.Len(t, configs, 3)
}

// ---- 创建和管理 ----

const testMemberPassword = "member-pass-1"

// grantSeats 模拟管理员给账号单独设置席位。
func grantSeats(t *testing.T, db *gorm.DB, userId int, seats int) {
	t.Helper()
	require.NoError(t, db.Model(&User{}).Where("id = ?", userId).Update("sub_user_seats", seats).Error)
}

func countUsers(t *testing.T, db *gorm.DB) int64 {
	t.Helper()
	var count int64
	require.NoError(t, db.Model(&User{}).Count(&count).Error)
	return count
}

// 创建频率上限的计数：按主用户分别计，窗口是 24 小时，没有成功的创建可以撤销。
func TestSubUserCreateLimiter(t *testing.T) {
	setupTestDB(t)
	limiter := &subUserCreateLimiter{}
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	at := func(hours float64) time.Time { return start.Add(time.Duration(hours * float64(time.Hour))) }

	for i := 0; i < 3; i++ {
		require.True(t, limiter.reserve(1, 3, at(float64(i))))
	}
	require.False(t, limiter.reserve(1, 3, at(3)), "窗口内已经有 3 次")
	require.True(t, limiter.reserve(2, 3, at(3)), "别的主用户分开计数")

	// 撤销最近的一次之后可以再记一次。
	limiter.release(1)
	require.True(t, limiter.reserve(1, 3, at(3)))
	require.False(t, limiter.reserve(1, 3, at(3)))
	limiter.release(99) // 没有记录的主用户：什么也不做

	// 最早的一次（0 点）满 24 小时后才空出一个名额。
	require.False(t, limiter.reserve(1, 3, at(24).Add(-time.Second)))
	require.True(t, limiter.reserve(1, 3, at(24)))
	require.False(t, limiter.reserve(1, 3, at(24)))

	// 过了窗口的记录会被清掉，不一直占着内存。
	require.True(t, limiter.reserve(3, 3, at(72)))
	limiter.mu.Lock()
	_, keptFirst := limiter.created[1]
	_, keptSecond := limiter.created[2]
	limiter.mu.Unlock()
	require.False(t, keptFirst)
	require.False(t, keptSecond)
	require.True(t, limiter.reserve(1, 3, at(72)))

	// 换了数据库：之前的记录不再算数。
	require.True(t, limiter.reserve(4, 1, at(72)))
	require.False(t, limiter.reserve(4, 1, at(72)))
	setupTestDB(t)
	require.True(t, limiter.reserve(4, 1, at(72)))

	// 上限：至少 10 个，席位多时是席位数的 2 倍。
	for seats, want := range map[int]int{0: 10, 2: 10, 5: 10, 6: 12, 10: 20, 500: 1000} {
		require.Equal(t, want, subUserCreateLimit(seats), "seats=%d", seats)
	}
}

// 没有创建成功的请求不占频率上限的额度，包括在事务里失败的。
func TestCreateSubUserReleasesRateLimitOnFailure(t *testing.T) {
	db := newSubUserTestDB(t)
	owner := addTestUser(t, db, 1, "owner")
	grantSeats(t, db, owner.Id, 1)
	// 让插入失败：access_token 上有唯一索引，插入前的回调把它改成已经存在的值。
	fail := true
	require.NoError(t, db.Callback().Create().Before("gorm:create").Register("test:collide", func(tx *gorm.DB) {
		if user, ok := tx.Statement.Dest.(*User); ok && fail && user.ParentId != 0 {
			user.AccessToken = owner.AccessToken
		}
	}))
	// 席位 1 个，上限是 10 次。失败 15 次。
	for i := 0; i < 15; i++ {
		_, err := CreateSubUser(owner.Id, fmt.Sprintf("f%02d", i), testMemberPassword, "", 0)
		require.Error(t, err, "第 %d 次应当失败", i)
	}
	require.EqualValues(t, 1, countUsers(t, db))

	// 之后仍然可以成功创建满 10 个（每次建完直接改库腾出席位），第 11 个才被拒绝。
	fail = false
	for i := 0; i < 10; i++ {
		member, err := CreateSubUser(owner.Id, fmt.Sprintf("m%02d", i), testMemberPassword, "", 0)
		require.NoError(t, err, "第 %d 个", i+1)
		require.NoError(t, db.Model(&User{}).Where("id = ?", member.Id).
			Updates(map[string]interface{}{"status": common.UserStatusDeleted, "username": fmt.Sprintf("deleted_m%02d", i)}).Error)
	}
	_, err := CreateSubUser(owner.Id, "m10", testMemberPassword, "", 0)
	require.ErrorIs(t, err, ErrSubUserCreateTooFrequent)
}

// 并发创建不会超出席位。
//
// 注意：测试库是单连接的 SQLite，事务本来就是一个接一个执行的；
// PostgreSQL 和 MySQL 上靠的是对主用户行的行锁，见 TestSubUserOwnerLockSQL。
func TestCreateSubUserConcurrentlyRespectsSeats(t *testing.T) {
	db := newSubUserTestDB(t)
	owner := addTestUser(t, db, 1, "owner")
	grantSeats(t, db, owner.Id, 2)

	const attempts = 8
	errs := make([]error, attempts)
	run := func(username func(i int) string) {
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := 0; i < attempts; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				<-start
				_, errs[i] = CreateSubUser(owner.Id, username(i), testMemberPassword, "", 0)
			}(i)
		}
		close(start)
		wg.Wait()
	}

	run(func(i int) string { return fmt.Sprintf("c%d", i) })
	succeeded := 0
	for _, err := range errs {
		if err == nil {
			succeeded++
			continue
		}
		require.ErrorIs(t, err, ErrSubUserSeatsFull)
	}
	require.Equal(t, 2, succeeded)
	require.EqualValues(t, 3, countUsers(t, db))

	// 同名的并发创建只成功一个。
	grantSeats(t, db, owner.Id, 10)
	run(func(int) string { return "same-name" })
	succeeded = 0
	for _, err := range errs {
		if err == nil {
			succeeded++
			continue
		}
		require.ErrorIs(t, err, ErrSubUserUsernameTaken)
	}
	require.Equal(t, 1, succeeded)
	require.EqualValues(t, 4, countUsers(t, db))
}

// 席位检查靠的是事务里对主用户行的行锁（SELECT ... FOR UPDATE）。SQLite 没有行锁，
// 上面的并发测试测不到它；这里确认在 PostgreSQL 和 MySQL 上生成的 SQL 确实带着这个子句。
// 没有连接真实的数据库：只生成 SQL，不执行。
func TestSubUserOwnerLockSQL(t *testing.T) {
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
			_, _ = lockSubUserOwner(db, 7)
			require.Len(t, statements, 1)
			require.Contains(t, statements[0], "users")
			require.Contains(t, statements[0], "FOR UPDATE")
		})
	}
}

// 只有启用状态的主用户可以创建子用户；子用户不能再有子用户。
func TestSubUserOwnerMustBeAnEnabledMainAccount(t *testing.T) {
	db := newSubUserTestDB(t)
	owner := addTestUser(t, db, 1, "owner")
	grantSeats(t, db, owner.Id, 5)
	member, err := CreateSubUser(owner.Id, "member", testMemberPassword, "", 0)
	require.NoError(t, err)
	// 子用户的席位列被直接改成了正数：仍然不能创建。
	grantSeats(t, db, member.Id, 5)
	disabled := addTestUser(t, db, 10, "disabled", func(u *User) { u.Status = common.UserStatusDisabled })
	grantSeats(t, db, disabled.Id, 5)
	deleted := addTestUser(t, db, 11, "removed", func(u *User) { u.Status = common.UserStatusDeleted })
	grantSeats(t, db, deleted.Id, 5)
	before := countUsers(t, db)

	for name, parentId := range map[string]int{
		"子用户": member.Id, "被禁用的主用户": disabled.Id, "已删除的主用户": deleted.Id,
		"不存在的用户": 999, "0": 0, "负数": -3,
	} {
		_, err := CreateSubUser(parentId, "nested", testMemberPassword, "", 0)
		require.ErrorIs(t, err, ErrSubUserOwnerUnavailable, name)
	}
	require.Equal(t, before, countUsers(t, db))
}

// parent_id = 0 匹配的是全部主用户：主用户 id 为 0 或负数时，任何查询和修改都不能落到它们身上。
func TestSubUserScopeNeverMatchesMainAccounts(t *testing.T) {
	db := newSubUserTestDB(t)
	first := addTestUser(t, db, 1, "first")
	addTestUser(t, db, 2, "second")
	name, password := "hijacked", "hijacked-pass"

	for _, parentId := range []int{0, -1} {
		var count int64
		require.NoError(t, ownedSubUsers(db, parentId).Count(&count).Error)
		require.Zero(t, count)

		_, err := GetSubUser(parentId, first.Id)
		require.ErrorIs(t, err, ErrSubUserNotFound)
		list, total, err := ListSubUsers(parentId, "", 0, 1, 10)
		require.NoError(t, err)
		require.Empty(t, list)
		require.Zero(t, total)
		_, err = UpdateSubUser(parentId, first.Id, &name, &password)
		require.ErrorIs(t, err, ErrSubUserNotFound)
		_, err = SetSubUserStatus(parentId, first.Id, common.UserStatusDisabled)
		require.ErrorIs(t, err, ErrSubUserNotFound)
		require.Nil(t, subUserIds(parentId))
	}
	stored := reloadTestUser(t, db, first.Id)
	require.Equal(t, "first", stored.DisplayName)
	require.Equal(t, common.UserStatusEnabled, stored.Status)
}

// 已用席位数：名下没有删除的子用户，禁用的也算；已删除的、别人名下的不算。
func TestCountSubUsers(t *testing.T) {
	db := newSubUserTestDB(t)
	addTestUser(t, db, 1, "owner")
	addTestUser(t, db, 2, "other")
	addTestUser(t, db, 3, "plain")
	addTestUser(t, db, 11, "enabled", childOf(1))
	addTestUser(t, db, 12, "disabled", childOf(1), func(u *User) { u.Status = common.UserStatusDisabled })
	addTestUser(t, db, 13, "deleted", childOf(1), func(u *User) { u.Status = common.UserStatusDeleted })
	addTestUser(t, db, 21, "theirs", childOf(2))

	for parentId, want := range map[int]int{1: 2, 2: 1, 3: 0, 11: 0, 0: 0, -1: 0, 999: 0} {
		got, err := CountSubUsers(parentId)
		require.NoError(t, err)
		require.Equal(t, want, got, "parent %d", parentId)
	}
}

// 开着 Redis 时：禁用和启用子用户立即对令牌鉴权生效。
func TestSetSubUserStatusTakesEffectImmediatelyWithCache(t *testing.T) {
	db := newSubUserTestDB(t)
	fake := redistest.Use(t)
	owner := addTestUser(t, db, 1, "owner")
	member := addTestUser(t, db, 2, "member", childOf(owner.Id))
	stranger := addTestUser(t, db, 3, "solo")
	enabled := func(id int) bool {
		t.Helper()
		ok, err := CacheIsUserEnabled(id)
		require.NoError(t, err)
		return ok
	}
	require.True(t, enabled(member.Id))
	require.True(t, enabled(stranger.Id))

	view, err := SetSubUserStatus(owner.Id, member.Id, common.UserStatusDisabled)
	require.NoError(t, err)
	require.Equal(t, common.UserStatusDisabled, view.Status)
	require.False(t, enabled(member.Id), "禁用之后令牌应当立即被拒")

	view, err = SetSubUserStatus(owner.Id, member.Id, common.UserStatusEnabled)
	require.NoError(t, err)
	require.Equal(t, common.UserStatusEnabled, view.Status)
	require.True(t, enabled(member.Id), "启用之后令牌应当立即可用")

	// 缓存里留着过期的“不可用”时，再启用一次可以把它清掉，即使库里的状态本来就是启用。
	fake.Set("user_enabled:v2:2", "0")
	require.False(t, enabled(member.Id))
	_, err = SetSubUserStatus(owner.Id, member.Id, common.UserStatusEnabled)
	require.NoError(t, err)
	require.True(t, enabled(member.Id))

	// 只能设成启用或禁用。
	for _, status := range []int{common.UserStatusDeleted, 0, 9} {
		_, err = SetSubUserStatus(owner.Id, member.Id, status)
		var known *SubUserError
		require.ErrorAs(t, err, &known, "status=%d", status)
	}
	require.Equal(t, common.UserStatusEnabled, reloadTestUser(t, db, member.Id).Status)

	// 不是自己的子用户：不改状态，也不动它的缓存。
	_, err = SetSubUserStatus(owner.Id, stranger.Id, common.UserStatusDisabled)
	require.ErrorIs(t, err, ErrSubUserNotFound)
	_, ok := fake.Get("user_enabled:v2:3")
	require.True(t, ok)
	require.True(t, enabled(stranger.Id))
}

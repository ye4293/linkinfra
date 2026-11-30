package model

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/config"
	"github.com/songquanpeng/one-api/common/redistest"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// newSubUserTestDB 建一个带用户、等级配置、日志和选项表的测试库。
func newSubUserTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	return setupTestDB(t, &User{}, &GroupConfig{}, &Log{}, &Option{})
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
		u.ChannelRatios = `{"48":0.9,"tag:vertex-claude":0.85}`
	})
	child := addTestUser(t, db, 2, "member", childOf(parent.Id), func(u *User) {
		// 子用户行上的值与主用户不同，用来确认它们没有被用到。
		u.Group = "Start"
		u.ChannelRatios = `{"48":0.5}`
	})
	other := addTestUser(t, db, 3, "solo", func(u *User) { u.ChannelRatios = `{"48":0.7}` })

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

	ratio, tag := ResolveUserChannelRatio(child.Id, 48, "vertex-claude")
	require.Equal(t, 0.85, ratio)
	require.Equal(t, "vertex-claude", tag)
	ratio, tag = ResolveUserChannelRatio(child.Id, 48, "")
	require.Equal(t, 0.9, ratio)
	require.Empty(t, tag)
	ratio, _ = ResolveUserChannelRatio(other.Id, 48, "")
	require.Equal(t, 0.7, ratio)

	// 主用户的分组和折扣被直接改掉（管理员编辑、等级改名的迁移脚本）：子用户不需要任何同步。
	require.NoError(t, db.Model(&User{}).Where("id = ?", parent.Id).
		Updates(map[string]interface{}{"group": "Enterprise", "channel_ratios": ""}).Error)
	require.Equal(t, "Enterprise", group(child.Id))
	ratio, tag = ResolveUserChannelRatio(child.Id, 48, "vertex-claude")
	require.Equal(t, 1.0, ratio, "主用户没有折扣时子用户也没有，不会退回子用户自己行上的值")
	require.Empty(t, tag)

	// 主用户的行不在了（只可能来自直接改库）：退回子用户自己的值，不报错。
	require.NoError(t, db.Exec("DELETE FROM users WHERE id = ?", parent.Id).Error)
	require.Equal(t, "Start", group(child.Id))
	ratio, _ = ResolveUserChannelRatio(child.Id, 48, "")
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
	parent := addTestUser(t, db, 1, "owner", func(u *User) { u.ChannelRatios = `{"48":0.9}` })
	child := addTestUser(t, db, 2, "member", childOf(parent.Id))
	gone := addTestUser(t, db, 3, "removed", childOf(parent.Id), func(u *User) { u.Status = common.UserStatusDeleted })
	stranger := addTestUser(t, db, 4, "solo")

	for _, id := range []int{parent.Id, child.Id, gone.Id, stranger.Id} {
		group, err := CacheGetUserGroup(id)
		require.NoError(t, err)
		require.Equal(t, "Start", group)
		_, err = CacheGetUserChannelRatios(id)
		require.NoError(t, err)
	}
	cached, ok := fake.Get("user_channel_ratios:v2:2")
	require.True(t, ok)
	require.JSONEq(t, `{"48":0.9}`, cached, "子用户缓存的是主用户的折扣")

	// 主用户充值达到门槛：升级。
	require.NoError(t, db.Model(&User{}).Where("id = ?", parent.Id).Update("topup_quota", 5000).Error)
	RecalcUserLevelAndRefreshCache(parent.Id)
	require.Equal(t, "Scale", reloadTestUser(t, db, parent.Id).Group)
	for _, key := range []string{"user_group:1", "user_group:2", "user_group:3"} {
		_, ok := fake.Get(key)
		require.False(t, ok, "%s 应当被清除", key)
	}
	_, ok = fake.Get("user_group:4")
	require.True(t, ok, "别的用户的缓存不受影响")
	group, err := CacheGetUserGroup(child.Id)
	require.NoError(t, err)
	require.Equal(t, "Scale", group)
	// 子用户行上的分组也改过来了（管理后台显示用），别的用户不动。
	require.Equal(t, "Scale", reloadTestUser(t, db, child.Id).Group)
	require.Equal(t, "Scale", reloadTestUser(t, db, gone.Id).Group)
	require.Equal(t, "Start", reloadTestUser(t, db, stranger.Id).Group)

	// 折扣缓存：新旧两个 key，主用户和子用户的都清。
	fake.Set("user_channel_ratios:2", `{"48":0.9}`)
	InvalidateUserChannelRatiosCache(parent.Id)
	for _, key := range []string{"user_channel_ratios:v2:1", "user_channel_ratios:v2:2", "user_channel_ratios:v2:3", "user_channel_ratios:2"} {
		_, ok := fake.Get(key)
		require.False(t, ok, "%s 应当被清除", key)
	}
	_, ok = fake.Get("user_channel_ratios:v2:4")
	require.True(t, ok)

	// 清子用户自己的缓存不会波及主用户和别的子用户。
	_, err = CacheGetUserGroup(parent.Id)
	require.NoError(t, err)
	InvalidateUserGroupCache(child.Id)
	_, ok = fake.Get("user_group:1")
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
	_, ok := fake.Get("user_enabled:3")
	require.True(t, ok, "别的用户的缓存不受影响")

	require.NoError(t, UpdateUserStatusAndRole(parent.Id, common.UserStatusEnabled, 0))
	require.True(t, enabled(child.Id), "主用户恢复后，子用户应当立即可用")

	// 管理员在用户编辑页改状态。
	require.NoError(t, (&User{Id: parent.Id, Status: common.UserStatusDisabled}).Update(false))
	require.False(t, enabled(child.Id))
	require.NoError(t, (&User{Id: parent.Id, Status: common.UserStatusEnabled}).Update(false))
	require.True(t, enabled(child.Id))

	// 删除主用户。
	require.NoError(t, DeleteUserById(parent.Id))
	require.False(t, enabled(child.Id))

	// 子用户自己的状态变化只清自己的缓存。
	require.True(t, enabled(stranger.Id))
	require.NoError(t, UpdateUserStatusAndRole(child.Id, common.UserStatusDisabled, 0))
	_, ok = fake.Get("user_enabled:3")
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

// 发布期间新版本的实例可能先于主节点启动：这时 users 表还没有 parent_id 和 sub_user_seats，
// 注册、读用户、计价和鉴权用到的读取都要照常工作。主节点加列之后不需要重启就能用上。
func TestUserQueriesBeforeSubUserColumnsExist(t *testing.T) {
	db := newSubUserTestDB(t)
	fake := redistest.Use(t)
	oldInterval := subUserSchemaProbeInterval
	subUserSchemaProbeInterval = time.Hour
	t.Cleanup(func() { subUserSchemaProbeInterval = oldInterval })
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
		Updates(map[string]interface{}{"channel_ratios": `{"48":0.9}`, "topup_quota": 5000}).Error)

	// 读用户：单个和列表，都不带密码。
	loaded, err := GetUserById(registered.Id, false)
	require.NoError(t, err)
	require.Equal(t, "newcomer", loaded.Username)
	require.Empty(t, loaded.Password)
	full, err := GetUserById(registered.Id, true)
	require.NoError(t, err)
	require.NotEmpty(t, full.Password)
	require.Zero(t, full.ParentId)

	page, total, err := GetCurrentPageUsersAndCount(1, 10)
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.Len(t, page, 1)
	require.Empty(t, page[0].Password)
	all, err := GetAllUsers(0, 10)
	require.NoError(t, err)
	require.Len(t, all, 1)
	found, total, err := SearchUsersAndCount("newcomer", 1, 10, nil)
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.Len(t, found, 1)
	require.Empty(t, found[0].Password)
	matched, err := SearchUsers("newcomer")
	require.NoError(t, err)
	require.Len(t, matched, 1)

	// 计价和鉴权用到的读取。
	group, err := CacheGetUserGroup(registered.Id)
	require.NoError(t, err)
	require.Equal(t, "Start", group)
	ratio, _ := ResolveUserChannelRatio(registered.Id, 48, "")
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
	_, ok := fake.Get("user_group:" + "1")
	require.False(t, ok)
	InvalidateUserChannelRatiosCache(registered.Id)
	seats, err := EffectiveSubUserSeats(full)
	require.NoError(t, err)
	require.Zero(t, seats, "列不存在时读到的席位是 0")

	// 主节点完成加列。
	require.NoError(t, db.AutoMigrate(&User{}, &GroupConfig{}))
	require.False(t, subUserSchemaReady(), "刚确认过列不存在，间隔之内不重复查询")
	subUserSchemaProbeInterval = 0
	require.True(t, subUserSchemaReady())
	subUserSchemaProbeInterval = time.Hour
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

// 主节点加列是两条语句，中间有一瞬间只有其中一列：两列都在才算准备好。
func TestSubUserSchemaReadyNeedsBothColumns(t *testing.T) {
	for _, missing := range []string{"parent_id", "sub_user_seats"} {
		t.Run("缺 "+missing, func(t *testing.T) {
			db := newSubUserTestDB(t)
			oldInterval := subUserSchemaProbeInterval
			subUserSchemaProbeInterval = 0
			t.Cleanup(func() { subUserSchemaProbeInterval = oldInterval })
			require.NoError(t, db.Migrator().DropColumn(&User{}, missing))

			require.False(t, subUserSchemaReady())
			require.Equal(t, []string{"password", "parent_id", "sub_user_seats"}, userReadOmits())
			require.Nil(t, subUserIds(1))

			require.NoError(t, db.AutoMigrate(&User{}))
			require.True(t, subUserSchemaReady())
			require.Equal(t, []string{"password"}, userReadOmits())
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

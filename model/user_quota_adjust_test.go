package model

import (
	"math"
	"testing"

	"github.com/songquanpeng/one-api/common/redistest"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// AdjustUserQuota：按差额调整余额。接口层的测试在 router/admin_quota_delta_test.go。

func TestAdjustUserQuota(t *testing.T) {
	db := newTransferTestDB(t)
	fake := redistest.Use(t)
	user := addTestUser(t, db, 1, "user", withQuota(1000))
	other := addTestUser(t, db, 2, "other", withQuota(500))
	fake.Set("user_quota:1", "1000")
	fake.Set("user_quota:2", "500")

	cases := []struct {
		name          string
		start, delta  int64
		before, after int64
	}{
		{"增加", 1000, 250, 1000, 1250},
		{"扣减", 1000, -300, 1000, 700},
		{"恰好扣完", 1000, -1000, 1000, 0},
		{"扣得比余额多：扣到 0 为止", 1000, -1001, 1000, 0},
		{"余额是 0：不扣", 0, -1, 0, 0},
		{"余额是负的：不再往下扣", -80, -10, -80, -80},
		{"余额是负的：可以加", -80, 100, -80, 20},
		{"余额是负的：加得比欠的少也可以", -80, 50, -80, -30},
		{"差额是 0：不动", 1000, 0, 1000, 1000},
		// int64 的最小值取负会溢出：照样是“扣到 0 为止”，不会把余额扣成一个很大的负数。
		{"扣减的数是 int64 的最小值", 1000, math.MinInt64, 1000, 0},
		{"扣减的数是 int64 的最小值，余额是负的", -80, math.MinInt64, -80, -80},
		{"扣减的数接近 int64 的最小值", 1000, -math.MaxInt64, 1000, 0},
	}
	for _, tc := range cases {
		require.NoError(t, db.Model(&User{}).Where("id = ?", user.Id).Update("quota", tc.start).Error, tc.name)
		before, after, err := AdjustUserQuota(user.Id, tc.delta)
		require.NoError(t, err, tc.name)
		require.Equal(t, [2]int64{tc.before, tc.after}, [2]int64{before, after}, tc.name)
		require.Equal(t, tc.after, quotaOf(t, db, user.Id), tc.name)
	}
	// 别的用户没有被动过；缓存只刷新了被调整的那个。
	require.EqualValues(t, 500, quotaOf(t, db, other.Id))
	cached, _ := fake.Get("user_quota:2")
	require.Equal(t, "500", cached)

	// 余额变了才刷新缓存，刷新成新的值。
	require.NoError(t, db.Model(&User{}).Where("id = ?", user.Id).Update("quota", 300).Error)
	fake.Set("user_quota:1", "stale")
	_, _, err := AdjustUserQuota(user.Id, 0)
	require.NoError(t, err)
	cached, _ = fake.Get("user_quota:1")
	require.Equal(t, "stale", cached, "没有改动时不碰缓存")
	_, _, err = AdjustUserQuota(user.Id, 50)
	require.NoError(t, err)
	cached, _ = fake.Get("user_quota:1")
	require.Equal(t, "350", cached)

	// 不存在的用户、不合法的 id：报错，不改任何数据。
	rows := allUserRows(t, db)
	for _, id := range []int{999, 0, -1} {
		_, _, err := AdjustUserQuota(id, 100)
		require.Error(t, err, "id %d", id)
	}
	require.Equal(t, rows, allUserRows(t, db))
}

// 读出余额之后、写入之前余额又变了（测试库是 SQLite，没有行锁，这个窗口是开着的）：
// 写进去的是差额，另一个请求的改动不会被盖掉；返回的前后余额之差就是这次实际改动的数额。
func TestAdjustUserQuotaKeepsConcurrentChange(t *testing.T) {
	db := newTransferTestDB(t)
	user := addTestUser(t, db, 1, "user", withQuota(1000))

	beforeNextUserUpdate(t, db, "UPDATE users SET quota = quota + 400 WHERE id = ?", user.Id)
	before, after, err := AdjustUserQuota(user.Id, -100)
	require.NoError(t, err)
	require.EqualValues(t, 1300, quotaOf(t, db, user.Id), "到账的 400 还在，只少了 100")
	require.EqualValues(t, 1300, after)
	require.EqualValues(t, -100, after-before)

	// 扣减时余额同时被别的请求扣掉了一部分：不会按读到的旧余额去扣（那样会扣成负数），
	// 带条件的 UPDATE 改不到行，按新的余额重算。
	require.NoError(t, db.Model(&User{}).Where("id = ?", user.Id).Update("quota", 100).Error)
	beforeNextUserUpdate(t, db, "UPDATE users SET quota = quota - 30 WHERE id = ?", user.Id)
	before, after, err = AdjustUserQuota(user.Id, -500)
	require.NoError(t, err)
	require.Zero(t, quotaOf(t, db, user.Id), "扣到 0 为止，没有变成负数")
	require.Equal(t, [2]int64{70, 0}, [2]int64{before, after}, "这次实际扣的是另一笔扣费之后剩下的 70")

	// 余额一直在被扣：重试几次之后放弃，报错，不会硬扣。
	require.NoError(t, db.Model(&User{}).Where("id = ?", user.Id).Update("quota", 100).Error)
	interrupted := 0
	require.NoError(t, db.Callback().Update().Before("gorm:update").Register("test:always-interleave", func(tx *gorm.DB) {
		if tx.Statement == nil || tx.Statement.Table != "users" {
			return
		}
		interrupted++
		// 每一次写入之前都先被别的请求扣掉 1。
		if err := tx.Session(&gorm.Session{NewDB: true}).Exec("UPDATE users SET quota = quota - 1 WHERE id = ?", user.Id).Error; err != nil {
			t.Errorf("interleaved statement failed: %v", err)
		}
	}))
	_, _, err = AdjustUserQuota(user.Id, -500)
	require.ErrorIs(t, err, ErrUserQuotaBusy)
	require.Equal(t, 3, interrupted, "试了三次")
	// 事务回滚了：连同这几次模拟的扣费一起（它们用的是同一个事务），余额没有被这次调整动过。
	require.EqualValues(t, 100, quotaOf(t, db, user.Id))
}

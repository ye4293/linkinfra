package router

import (
	"fmt"
	"testing"

	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/redistest"
	"github.com/songquanpeng/one-api/model"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// 管理员改余额：PUT /api/user/ 的 quota_delta（按差额调整）和原来的 quota（整个覆盖）。
// 方案见 docs/plans/2026-12-01-admin-quota-delta-and-checkout-refund.md 的 2.1。

type quotaAdjustment struct {
	Quota      int64 `json:"quota"`
	QuotaDelta int64 `json:"quota_delta"`
}

// manageLogs 返回一个用户的管理类日志的内容，按写入顺序。
func (env *consoleEnv) manageLogs(userId int) []string {
	env.t.Helper()
	var contents []string
	require.NoError(env.t, env.db.Model(&model.Log{}).
		Where("user_id = ? AND type = ?", userId, model.LogTypeManage).Order("id").Pluck("content", &contents).Error)
	return contents
}

// 按差额改余额：加、减、减到 0 为止、余额不大于 0 时不再扣；返回改动之后的余额和实际的差额。
func TestAdminAdjustsQuotaByDelta(t *testing.T) {
	env := newConsoleEnv(t, &model.Log{})
	fake := redistest.Use(t)
	root := env.addUser("root", common.RoleRootUser)
	user := env.addUser("user", common.RoleCommonUser, func(u *model.User) { u.Quota = 1000 })
	bystander := env.addUser("bystander", common.RoleCommonUser, func(u *model.User) { u.Quota = 500 })
	fake.Set(fmt.Sprintf("user_quota:%d", user.Id), "1000")
	adjust := func(body interface{}) quotaAdjustment {
		t.Helper()
		result := env.as(root).call("PUT", "/api/user/", body)
		require.True(t, result.Success, result.Raw)
		var data quotaAdjustment
		result.decode(t, &data)
		return data
	}
	delta := func(value int64) quotaAdjustment {
		t.Helper()
		return adjust(map[string]interface{}{"id": user.Id, "quota_delta": value})
	}
	quota := func() int64 { return env.reload(user.Id).Quota }

	require.Equal(t, quotaAdjustment{Quota: 1250, QuotaDelta: 250}, delta(250))
	require.EqualValues(t, 1250, quota())
	// 余额缓存立即是新的值。
	cached, _ := fake.Get(fmt.Sprintf("user_quota:%d", user.Id))
	require.Equal(t, "1250", cached)

	require.Equal(t, quotaAdjustment{Quota: 950, QuotaDelta: -300}, delta(-300))
	// 扣得比余额多：扣到 0 为止，返回的是实际扣掉的数。
	require.Equal(t, quotaAdjustment{Quota: 0, QuotaDelta: -950}, delta(-5000))
	require.Zero(t, quota())
	// 余额已经是 0：不再扣。差额是 0 也不报错。
	require.Equal(t, quotaAdjustment{Quota: 0, QuotaDelta: 0}, delta(-10))
	require.Equal(t, quotaAdjustment{Quota: 0, QuotaDelta: 0}, delta(0))
	// 余额是负的（透支）：不再往下扣，可以往上加。
	env.setUserColumns(user.Id, map[string]interface{}{"quota": -80})
	require.Equal(t, quotaAdjustment{Quota: -80, QuotaDelta: 0}, delta(-10))
	require.Equal(t, quotaAdjustment{Quota: 20, QuotaDelta: 100}, delta(100))

	// 同时提交了 quota：只按差额改，quota 不用。别的字段照常保存。
	require.Equal(t, quotaAdjustment{Quota: 25, QuotaDelta: 5},
		adjust(map[string]interface{}{"id": user.Id, "quota": 777777, "quota_delta": 5, "display_name": "Renamed"}))
	row := env.reload(user.Id)
	require.EqualValues(t, 25, row.Quota)
	require.Equal(t, "Renamed", row.DisplayName)
	// 字段名不区分大小写，和这个接口的其他字段一样。
	require.Equal(t, quotaAdjustment{Quota: 30, QuotaDelta: 5}, adjust(map[string]interface{}{"id": user.Id, "Quota_Delta": 5}))

	// 每一次真的改了余额的调整各有一条日志，写明差额和前后的余额；没有改动的不写。
	require.Equal(t, []string{
		"Admin adjusted user quota by +" + common.LogQuota(250) + " (from " + common.LogQuota(1000) + " to " + common.LogQuota(1250) + ")",
		"Admin adjusted user quota by -" + common.LogQuota(300) + " (from " + common.LogQuota(1250) + " to " + common.LogQuota(950) + ")",
		"Admin adjusted user quota by -" + common.LogQuota(950) + " (from " + common.LogQuota(950) + " to " + common.LogQuota(0) + ")",
		"Admin adjusted user quota by +" + common.LogQuota(100) + " (from " + common.LogQuota(-80) + " to " + common.LogQuota(20) + ")",
		"Admin adjusted user quota by +" + common.LogQuota(5) + " (from " + common.LogQuota(20) + " to " + common.LogQuota(25) + ")",
		"Admin adjusted user quota by +" + common.LogQuota(5) + " (from " + common.LogQuota(25) + " to " + common.LogQuota(30) + ")",
	}, env.manageLogs(user.Id))
	// 别的用户没有被动过。
	require.EqualValues(t, 500, env.reload(bystander.Id).Quota)
}

// 差额不是整数：整个请求不处理，同一个请求里的其他字段也不保存。
func TestAdminQuotaDeltaRejectsBadValues(t *testing.T) {
	env := newConsoleEnv(t, &model.Log{})
	root := env.addUser("root", common.RoleRootUser)
	user := env.addUser("user", common.RoleCommonUser, func(u *model.User) { u.Quota = 1000 })
	before := env.reload(user.Id)

	for _, body := range []string{
		fmt.Sprintf(`{"id":%d,"quota_delta":"abc","display_name":"Changed"}`, user.Id),
		fmt.Sprintf(`{"id":%d,"quota_delta":"100","display_name":"Changed"}`, user.Id),
		fmt.Sprintf(`{"id":%d,"quota_delta":1.5,"display_name":"Changed"}`, user.Id),
		fmt.Sprintf(`{"id":%d,"quota_delta":true,"display_name":"Changed"}`, user.Id),
		fmt.Sprintf(`{"id":%d,"quota_delta":{"value":1},"display_name":"Changed"}`, user.Id),
		fmt.Sprintf(`{"id":%d,"quota_delta":99999999999999999999,"display_name":"Changed"}`, user.Id),
	} {
		result := env.as(root).call("PUT", "/api/user/", body)
		require.False(t, result.Success, "%s: %s", body, result.Raw)
		require.Equal(t, "Invalid parameter", result.Message, body)
	}
	require.Equal(t, before, env.reload(user.Id))
	require.Empty(t, env.manageLogs(user.Id))

	// null 等于没有提交：走原来的整个覆盖。
	result := env.as(root).call("PUT", "/api/user/", fmt.Sprintf(`{"id":%d,"quota_delta":null,"quota":123}`, user.Id))
	require.True(t, result.Success, result.Raw)
	require.Empty(t, result.Data, "没有按差额调整时响应里没有 data")
	require.EqualValues(t, 123, env.reload(user.Id).Quota)
}

// 按差额改不会覆盖表单打开之后发生的余额变化；原来的整个覆盖会（这是现有行为，记在这里作对照）。
func TestAdminQuotaDeltaKeepsConcurrentChanges(t *testing.T) {
	env := newConsoleEnv(t, &model.Log{})
	root := env.addUser("root", common.RoleRootUser)
	user := env.addUser("user", common.RoleCommonUser, func(u *model.User) { u.Quota = 1000 })
	topUpArrives := func(conn *gorm.DB) {
		require.NoError(t, conn.Exec("UPDATE users SET quota = quota + 400 WHERE id = ?", user.Id).Error)
	}

	// 管理员打开表单时余额是 1000，想改成 900（差额 -100）。保存的那一刻又到账了 400。
	env.beforeNextUserUpdate(topUpArrives)
	result := env.as(root).call("PUT", "/api/user/", map[string]interface{}{"id": user.Id, "display_name": "Edited", "quota": 900, "quota_delta": -100})
	require.True(t, result.Success, result.Raw)
	var data quotaAdjustment
	result.decode(t, &data)
	require.EqualValues(t, 1300, env.reload(user.Id).Quota, "到账的 400 还在，只少了 100")
	require.Equal(t, quotaAdjustment{Quota: 1300, QuotaDelta: -100}, data)

	// 对照：只提交 quota（旧前端的写法）时是整个覆盖，同样的时序下到账的 400 被盖掉。
	env.beforeNextUserUpdate(topUpArrives)
	result = env.as(root).call("PUT", "/api/user/", map[string]interface{}{"id": user.Id, "quota": 1200})
	require.True(t, result.Success, result.Raw)
	require.EqualValues(t, 1200, env.reload(user.Id).Quota)

	// 表单里没有改余额时新前端两个字段都不提交：余额不动。
	env.beforeNextUserUpdate(topUpArrives)
	result = env.as(root).call("PUT", "/api/user/", map[string]interface{}{"id": user.Id, "display_name": "Again"})
	require.True(t, result.Success, result.Raw)
	require.EqualValues(t, 1600, env.reload(user.Id).Quota)
}

// 不提交 quota_delta 的调用方（旧前端、脚本）行为不变：非零的 quota 整个覆盖，0 不写。
// 只有一处不同：0 没有写进去时不再写“改成了 $0”的日志。
func TestAdminLegacyQuotaUnchanged(t *testing.T) {
	env := newConsoleEnv(t, &model.Log{})
	root := env.addUser("root", common.RoleRootUser)
	user := env.addUser("user", common.RoleCommonUser, func(u *model.User) { u.Quota = 1000 })
	put := func(body map[string]interface{}) apiResult {
		t.Helper()
		body["id"] = user.Id
		result := env.as(root).call("PUT", "/api/user/", body)
		require.True(t, result.Success, result.Raw)
		require.Empty(t, result.Data)
		return result
	}

	put(map[string]interface{}{"quota": 0})
	require.EqualValues(t, 1000, env.reload(user.Id).Quota, "0 写不进去，与原来一样")
	require.Empty(t, env.manageLogs(user.Id), "余额没有变，不写日志")

	put(map[string]interface{}{"quota": 600})
	require.EqualValues(t, 600, env.reload(user.Id).Quota)
	put(map[string]interface{}{"quota": 600})
	put(map[string]interface{}{"display_name": "Only name"})
	require.EqualValues(t, 600, env.reload(user.Id).Quota)
	put(map[string]interface{}{"quota": -50})
	require.EqualValues(t, -50, env.reload(user.Id).Quota)
	require.Equal(t, []string{
		"Admin changed user quota from " + common.LogQuota(1000) + " to " + common.LogQuota(600),
		"Admin changed user quota from " + common.LogQuota(600) + " to " + common.LogQuota(-50),
	}, env.manageLogs(user.Id))
}

// 余额调整失败时（这里是余额一直在被别的请求改动）：接口报失败，说明别的字段已经保存、
// 余额没有动，不写调整的日志。
func TestAdminQuotaDeltaReportsFailure(t *testing.T) {
	env := newConsoleEnv(t, &model.Log{})
	root := env.addUser("root", common.RoleRootUser)
	user := env.addUser("user", common.RoleCommonUser, func(u *model.User) { u.Quota = 100 })
	// 第一条 UPDATE 是保存其他字段的那一条，不去打断；之后每一次写余额之前都先被扣掉 1。
	updates := 0
	require.NoError(t, env.db.Callback().Update().Before("gorm:update").Register("test:quota-keeps-changing", func(tx *gorm.DB) {
		if tx.Statement == nil || tx.Statement.Table != "users" {
			return
		}
		if updates++; updates == 1 {
			return
		}
		if err := tx.Session(&gorm.Session{NewDB: true}).Exec("UPDATE users SET quota = quota - 1 WHERE id = ?", user.Id).Error; err != nil {
			t.Errorf("interleaved statement failed: %v", err)
		}
	}))

	result := env.as(root).call("PUT", "/api/user/", map[string]interface{}{"id": user.Id, "display_name": "Saved", "quota_delta": -500})
	require.False(t, result.Success, result.Raw)
	require.Equal(t, "The other changes were saved, but the balance could not be adjusted. Please reload and try again.", result.Message)
	require.NotContains(t, result.Raw, "kept changing", "内部的原因不带给前端")
	row := env.reload(user.Id)
	require.Equal(t, "Saved", row.DisplayName)
	require.EqualValues(t, 100, row.Quota, "余额没有被这次调整动过")
	require.Empty(t, env.manageLogs(user.Id))
}

// 子用户的余额管理员照常可以按差额调：只动它自己，不动主用户，也不算主用户和它之间的流水。
func TestAdminAdjustsSubUserQuotaByDelta(t *testing.T) {
	env := newConsoleEnv(t, &model.Log{})
	root := env.addUser("root", common.RoleRootUser)
	owner := env.addOwner("owner", 3, func(u *model.User) { u.Quota = 1000 })
	member := env.newMember(owner, "member")

	result := env.as(root).call("PUT", "/api/user/", map[string]interface{}{"id": member.Id, "quota_delta": 70})
	require.True(t, result.Success, result.Raw)
	require.EqualValues(t, 70, env.reload(member.Id).Quota)
	require.EqualValues(t, 1000, env.reload(owner.Id).Quota)
	var transfers int64
	require.NoError(t, env.db.Model(&model.SubUserTransfer{}).Count(&transfers).Error)
	require.Zero(t, transfers)

	// 不存在的用户：和原来一样报错，不会凭空调整。
	missing := env.as(root).call("PUT", "/api/user/", map[string]interface{}{"id": 99999, "quota_delta": 70})
	require.False(t, missing.Success)
	// 普通用户不能调这个接口。
	denied := env.as(owner).call("PUT", "/api/user/", map[string]interface{}{"id": member.Id, "quota_delta": 70})
	require.False(t, denied.Success)
	require.EqualValues(t, 70, env.reload(member.Id).Quota)
}

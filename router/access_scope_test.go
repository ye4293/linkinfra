package router

import (
	"fmt"
	"testing"

	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/config"
	"github.com/songquanpeng/one-api/model"
	"github.com/stretchr/testify/require"
)

// 发布前的代码审查里发现的三处读取范围的问题。它们在有子用户之前就存在，
// 有了子用户之后更容易遇到（成员账号多了，用户名删除之后可以再用）。

// 套餐订单列表（GET /api/charge/get_order）：普通账号只能看到自己的订单。
// 原来筛选条件根本没有进查询，任何登录的账号都能列出全站所有用户的订单。
func TestChargeOrderListIsScopedToTheCaller(t *testing.T) {
	env := newConsoleEnv(t, &model.ChargeOrder{})
	admin := env.addUser("admin", common.RoleAdminUser)
	alice := env.addUser("alice", common.RoleCommonUser)
	bob := env.addUser("bob", common.RoleCommonUser)
	owner := env.addOwner("owner", 2)
	member := env.reload(env.newMember(owner, "member").Id)
	orders := []model.ChargeOrder{
		{UserId: alice.Id, AppOrderId: "a-1", OrderNo: "ch_a1", Status: model.StatusMap["success"], Amount: 10},
		{UserId: alice.Id, AppOrderId: "a-2", OrderNo: "ch_a2", Status: model.StatusMap["create"], Amount: 20},
		{UserId: bob.Id, AppOrderId: "b-1", OrderNo: "ch_b1", Status: model.StatusMap["success"], Amount: 30},
		{UserId: bob.Id, AppOrderId: "b-2", OrderNo: "ch_b2", Status: model.StatusMap["success"], Amount: 40},
		{UserId: owner.Id, AppOrderId: "o-1", OrderNo: "ch_o1", Status: model.StatusMap["success"], Amount: 50},
	}
	require.NoError(t, env.db.Create(&orders).Error)

	type page struct {
		List []struct {
			UserId     int    `json:"user_id"`
			AppOrderId string `json:"app_order_id"`
		} `json:"list"`
		Total       int64 `json:"total"`
		CurrentPage int   `json:"currentPage"`
		PageSize    int   `json:"pageSize"`
	}
	list := func(user model.User, query string) ([]string, int64) {
		t.Helper()
		result := env.as(user).get("/api/charge/get_order" + query)
		require.True(t, result.Success, result.Raw)
		var data page
		result.decode(t, &data)
		ids := []string{}
		for _, order := range data.List {
			ids = append(ids, order.AppOrderId)
		}
		return ids, data.Total
	}

	// 每种写法都只返回自己的；每页的条数给负数、给很大的数也一样。
	for _, query := range []string{"?page=1&pagesize=10", "?page=1&pagesize=-1", "?pagesize=100000", "", "?page=0&pagesize=10", "?page=-3"} {
		ids, total := list(alice, query)
		require.Equal(t, []string{"a-2", "a-1"}, ids, query)
		require.EqualValues(t, 2, total, query)
		ids, total = list(bob, query)
		require.Equal(t, []string{"b-2", "b-1"}, ids, query)
		require.EqualValues(t, 2, total, query)
		// 成员账号没有自己的订单，也看不到主账号和别人的。
		ids, total = list(member, query)
		require.Empty(t, ids, query)
		require.Zero(t, total, query)
	}
	// 按订单号、按状态筛选，仍然只在自己的订单里找。
	ids, total := list(alice, "?page=1&pagesize=10&app_order_id=b-1")
	require.Empty(t, ids)
	require.Zero(t, total)
	ids, _ = list(alice, "?page=1&pagesize=10&app_order_id=a-1")
	require.Equal(t, []string{"a-1"}, ids)
	ids, total = list(alice, fmt.Sprintf("?page=1&pagesize=10&status=%d", model.StatusMap["success"]))
	require.Equal(t, []string{"a-1"}, ids)
	require.EqualValues(t, 1, total)

	// 管理员看到全部，新的在前；可以分页、可以筛选。
	ids, total = list(admin, "?page=1&pagesize=10")
	require.Equal(t, []string{"o-1", "b-2", "b-1", "a-2", "a-1"}, ids)
	require.EqualValues(t, 5, total)
	ids, total = list(admin, "?page=2&pagesize=2")
	require.Equal(t, []string{"b-1", "a-2"}, ids)
	require.EqualValues(t, 5, total)
	ids, total = list(admin, fmt.Sprintf("?page=1&pagesize=10&status=%d", model.StatusMap["create"]))
	require.Equal(t, []string{"a-2"}, ids)
	require.EqualValues(t, 1, total)

	// 每页最多 100 条。
	many := make([]model.ChargeOrder, 0, 150)
	for i := 0; i < 150; i++ {
		many = append(many, model.ChargeOrder{UserId: bob.Id, AppOrderId: fmt.Sprintf("bulk-%03d", i), Status: model.StatusMap["success"]})
	}
	// 分批写：SQLite 一条语句最多 999 个参数。
	require.NoError(t, env.db.CreateInBatches(&many, 50).Error)
	for _, query := range []string{"?page=1&pagesize=100000", "?page=1&pagesize=101"} {
		ids, total = list(bob, query)
		require.Len(t, ids, 100, query)
		require.EqualValues(t, 152, total, query)
	}
	// 没有给每页的条数（或者给的不是正数）时是 10 条，不是全部。
	ids, _ = list(bob, "?page=1&pagesize=-1")
	require.Len(t, ids, 10)
	ids, _ = list(bob, "?page=1")
	require.Len(t, ids, 10)
	// 响应里的页码和每页条数是实际生效的值，不是请求里的原值：按它翻页不会漏。
	for query, want := range map[string][2]int{
		"?page=1&pagesize=100000": {1, 100},
		"?page=2&pagesize=101":    {2, 100},
		"?page=0&pagesize=-1":     {1, 10},
		"?page=-3":                {1, 10},
		"":                        {1, 10},
		"?page=3&pagesize=7":      {3, 7},
	} {
		result := env.as(bob).get("/api/charge/get_order" + query)
		require.True(t, result.Success, result.Raw)
		var data page
		result.decode(t, &data)
		require.Equal(t, want, [2]int{data.CurrentPage, data.PageSize}, query)
	}
	// 没有登录不能看。
	require.False(t, env.withToken("").get("/api/charge/get_order?page=1&pagesize=10").Success)
}

// 自己的消耗合计（GET /api/log/self/stat）按账号统计，不按用户名：用户名被别的账号再用之后，
// 新账号不会看到旧账号的消耗。删除成员之后用户名就空出来了，这在有了成员之后是常有的事。
func TestSelfLogStatCountsByUserId(t *testing.T) {
	env := newConsoleEnv(t)
	ownerA := env.addOwner("owner-a", 2)
	ownerB := env.addOwner("owner-b", 2)
	first := env.reload(env.newMember(ownerA, "bob").Id)
	logs := func(user model.User, username string, quotas ...int) {
		t.Helper()
		for i, quota := range quotas {
			require.NoError(t, env.db.Create(&model.Log{
				UserId: user.Id, Username: username, Type: model.LogTypeConsume, Quota: quota,
				ModelName: fmt.Sprintf("model-%d", i%2), TokenName: "key", CreatedAt: int64(1000 + i),
			}).Error)
		}
	}
	stat := func(user model.User, query string) int64 {
		t.Helper()
		result := env.as(user).get("/api/log/self/stat" + query)
		require.True(t, result.Success, result.Raw)
		var data struct {
			Quota int64 `json:"quota"`
		}
		result.decode(t, &data)
		return data.Quota
	}
	logs(first, "bob", 400, 600)
	// 不是消费的日志不算。
	require.NoError(t, env.db.Create(&model.Log{UserId: first.Id, Username: "bob", Type: model.LogTypeManage, Quota: 9999}).Error)
	require.EqualValues(t, 1000, stat(first, ""))
	require.EqualValues(t, 400, stat(first, "?model_name=model-0"))
	require.EqualValues(t, 1000, stat(first, "?token_name=key"))
	require.Zero(t, stat(first, "?token_name=other"))

	// 团队 A 删掉了 bob，团队 B 又建了一个 bob：是另一个账号。
	removed := env.as(ownerA).call("POST", "/api/sub-user/manage", map[string]interface{}{"id": first.Id, "action": "delete"})
	require.True(t, removed.Success, removed.Raw)
	second := env.reload(env.newMember(ownerB, "bob").Id)
	require.NotEqual(t, first.Id, second.Id)
	require.Zero(t, stat(second, ""), "新的 bob 看不到旧的 bob 的消耗")
	logs(second, "bob", 30)
	require.EqualValues(t, 30, stat(second, ""))
	require.Zero(t, stat(second, "?model_name=model-1"))

	// 自己改过用户名的账号，改名之前的消耗仍然算在自己名下。
	solo := env.addUser("solo", common.RoleCommonUser)
	logs(solo, "solo", 70)
	require.NoError(t, env.db.Model(&model.User{}).Where("id = ?", solo.Id).Update("username", "renamed").Error)
	logs(solo, "renamed", 5)
	require.EqualValues(t, 75, stat(solo, ""))
}

// 只给管理员看的渠道明细（GET /api/model-plaza/metrics/detail 里的 channels）：按库里当前的状态和角色判断。
// 原来在账号不可用时还会去读 cookie 会话里登录时存下的角色，被禁用、被删除的前管理员带着旧的 cookie 仍然看得到。
func TestChannelDetailsFollowCurrentAdminStatus(t *testing.T) {
	env := newConsoleEnv(t)
	oldEnabled, oldV2 := config.ModelMetricsEnabled, config.ModelMetricsV2Enabled
	config.ModelMetricsEnabled, config.ModelMetricsV2Enabled = true, false
	t.Cleanup(func() { config.ModelMetricsEnabled, config.ModelMetricsV2Enabled = oldEnabled, oldV2 })
	admin := env.addUser("admin", common.RoleAdminUser)
	plain := env.addUser("plain", common.RoleCommonUser)
	const path = "/api/model-plaza/metrics/detail?model_name=some-model"
	// 管理员看到的是一个数组（这个测试库里没有数据，是空的）；别人看到的是 null。
	const visible, hidden = `"channels":[]`, `"channels":null`
	seen := func(client *consoleClient) string {
		t.Helper()
		result := client.get(path)
		require.True(t, result.Success, result.Raw)
		switch {
		case containsText(result.Raw, visible):
			return "visible"
		case containsText(result.Raw, hidden):
			return "hidden"
		}
		t.Fatalf("unexpected response: %s", result.Raw)
		return ""
	}

	session := env.browser()
	require.True(t, session.login("admin").Success)
	require.Equal(t, "visible", seen(session), "cookie 会话登录的管理员")
	require.Equal(t, "visible", seen(env.as(admin)), "access token 登录的管理员")
	require.Equal(t, "hidden", seen(env.as(plain)))
	require.Equal(t, "hidden", seen(env.browser()), "没有登录")

	for name, columns := range map[string]map[string]interface{}{
		"被禁用": {"status": common.UserStatusDisabled},
		"被删除": {"status": common.UserStatusDeleted},
		"被降级": {"role": common.RoleCommonUser},
	} {
		env.setUserColumns(admin.Id, columns)
		require.Equal(t, "hidden", seen(session), "%s之后，旧的 cookie 会话", name)
		require.Equal(t, "hidden", seen(env.as(admin)), "%s之后，access token", name)
		env.setUserColumns(admin.Id, map[string]interface{}{"status": common.UserStatusEnabled, "role": common.RoleAdminUser})
		require.Equal(t, "visible", seen(session), "恢复之后")
	}
}

func containsText(text string, part string) bool {
	for i := 0; i+len(part) <= len(text); i++ {
		if text[i:i+len(part)] == part {
			return true
		}
	}
	return false
}

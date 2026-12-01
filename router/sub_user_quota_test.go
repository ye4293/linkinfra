package router

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/model"
	"github.com/stretchr/testify/require"
)

// 子用户余额接口的测试：划拨、回收、流水，以及创建时同时划拨。

type quotaChange struct {
	Member     memberView `json:"member"`
	OwnerQuota int64      `json:"owner_quota"`
	Quota      int64      `json:"quota"`
}

type transferRow struct {
	Id         int    `json:"id"`
	ParentId   int    `json:"parent_id"`
	SubUserId  int    `json:"sub_user_id"`
	Username   string `json:"username"`
	Type       int    `json:"type"`
	Quota      int64  `json:"quota"`
	OperatorId int    `json:"operator_id"`
	CreatedAt  int64  `json:"created_at"`
}

type transferPage struct {
	List        []transferRow `json:"list"`
	CurrentPage int           `json:"currentPage"`
	PageSize    int           `json:"pageSize"`
	Total       int64         `json:"total"`
}

func withBalance(quota int64) func(*model.User) {
	return func(user *model.User) { user.Quota = quota }
}

func (env *consoleEnv) listTransfers(owner model.User, query string) transferPage {
	env.t.Helper()
	result := env.as(owner).get("/api/sub-user/transfers" + query)
	require.True(env.t, result.Success, result.Raw)
	var page transferPage
	result.decode(env.t, &page)
	return page
}

func transferQuotas(rows []transferRow) []int64 {
	quotas := make([]int64, 0, len(rows))
	for _, row := range rows {
		quotas = append(quotas, row.Quota)
	}
	return quotas
}

func TestSubUserQuotaAPI(t *testing.T) {
	env := newConsoleEnv(t, &model.SubUserTransfer{})
	owner := env.addOwner("owner", 5, withBalance(1000))
	member := env.newMember(owner, "member")
	client := env.as(owner)
	change := func(body interface{}) apiResult {
		t.Helper()
		return client.call("POST", "/api/sub-user/quota", body)
	}
	expect := func(result apiResult, want quotaChange) {
		t.Helper()
		require.True(t, result.Success, result.Raw)
		var got quotaChange
		result.decode(t, &got)
		require.Equal(t, want.Quota, got.Quota)
		require.Equal(t, want.OwnerQuota, got.OwnerQuota)
		require.Equal(t, member.Id, got.Member.Id)
		require.Equal(t, want.Member.Quota, got.Member.Quota)
		require.Equal(t, want.OwnerQuota, env.reload(owner.Id).Quota)
		require.Equal(t, want.Member.Quota, env.reload(member.Id).Quota)
		require.NotContains(t, result.Raw, "access_token")
		require.NotContains(t, result.Raw, "password")
	}

	expect(change(map[string]interface{}{"id": member.Id, "action": "allocate", "quota": 300}),
		quotaChange{Quota: 300, OwnerQuota: 700, Member: memberView{Quota: 300}})
	expect(change(map[string]interface{}{"id": member.Id, "action": "reclaim", "quota": 100}),
		quotaChange{Quota: 100, OwnerQuota: 800, Member: memberView{Quota: 200}})
	// 全部收回：不用填金额。
	expect(change(map[string]interface{}{"id": member.Id, "action": "reclaim", "all": true}),
		quotaChange{Quota: 200, OwnerQuota: 1000, Member: memberView{Quota: 0}})

	// 被拒绝的请求：给出原因，不改任何数据，不写流水。
	before := env.userRows()
	const invalid = "Invalid parameter"
	cases := []struct {
		name    string
		body    string
		message string
	}{
		{"划拨 0", `{"id":%d,"action":"allocate","quota":0}`, "The amount must be greater than 0."},
		{"划拨没有填金额", `{"id":%d,"action":"allocate"}`, "The amount must be greater than 0."},
		{"划拨负数", `{"id":%d,"action":"allocate","quota":-5}`, "The amount must be greater than 0."},
		{"划拨超过余额", `{"id":%d,"action":"allocate","quota":1001}`, "Your balance is not enough."},
		{"划拨不能用“全部”", `{"id":%d,"action":"allocate","all":true}`, invalid},
		{"划拨带了金额也不能用“全部”", `{"id":%d,"action":"allocate","quota":10,"all":true}`, invalid},
		{"回收 0", `{"id":%d,"action":"reclaim","quota":0}`, "The amount must be greater than 0."},
		{"回收超过子用户的余额", `{"id":%d,"action":"reclaim","quota":1}`, "The member's balance is lower than this amount."},
		{"没有余额时全部收回", `{"id":%d,"action":"reclaim","all":true}`, "This member has no balance to reclaim."},
		{"不认识的操作", `{"id":%d,"action":"transfer","quota":10}`, "Unsupported action."},
		{"没有填操作", `{"id":%d,"quota":10}`, "Unsupported action."},
		{"金额是字符串", `{"id":%d,"action":"allocate","quota":"300"}`, invalid},
		{"金额是小数", `{"id":%d,"action":"allocate","quota":1.5}`, invalid},
		{"金额超出范围", `{"id":%d,"action":"allocate","quota":99999999999999999999}`, invalid},
		{"id 是字符串", `{"id":"%d","action":"allocate","quota":10}`, invalid},
		{"不是 JSON", `id=%d`, invalid},
	}
	for _, tc := range cases {
		result := change(fmt.Sprintf(tc.body, member.Id))
		require.Equal(t, http.StatusOK, result.Status, tc.name)
		require.False(t, result.Success, "%s: %s", tc.name, result.Raw)
		require.Equal(t, tc.message, result.Message, tc.name)
		require.Equal(t, before, env.userRows(), tc.name)
	}
	require.EqualValues(t, 3, env.listTransfers(owner, "").Total)
}

// 余额接口同样只能作用在自己名下的子用户上。
func TestSubUserQuotaOwnership(t *testing.T) {
	env := newConsoleEnv(t, &model.SubUserTransfer{})
	alpha := env.addOwner("alpha", 5, withBalance(1000))
	beta := env.addOwner("beta", 5, withBalance(1000))
	removed := env.newMember(alpha, "a-gone")
	theirs := env.newMember(beta, "b-one")
	env.setUserColumns(removed.Id, map[string]interface{}{"status": common.UserStatusDeleted, "username": "deleted_a"})
	env.setUserColumns(theirs.Id, map[string]interface{}{"quota": 400})
	// 让列表先清算一次，后面比较的就是稳定的状态。
	env.listMembers(alpha, "")
	before := env.userRows()

	client := env.as(alpha)
	for name, id := range map[string]int{
		"别人的子用户": theirs.Id, "别的主用户": beta.Id, "自己": alpha.Id,
		"已删除的子用户": removed.Id, "不存在的 id": 99999, "0": 0, "负数": -1,
	} {
		for action, body := range map[string]map[string]interface{}{
			"划拨":   {"id": id, "action": "allocate", "quota": 100},
			"回收":   {"id": id, "action": "reclaim", "quota": 100},
			"全部收回": {"id": id, "action": "reclaim", "all": true},
		} {
			result := client.call("POST", "/api/sub-user/quota", body)
			require.False(t, result.Success, "%s %s: %s", name, action, result.Raw)
			require.Equal(t, memberNotFound, result.Message, "%s %s", name, action)
		}
		require.Equal(t, before, env.userRows(), name)
	}
	require.Zero(t, env.listTransfers(alpha, "").Total)

	// 流水也只能看到自己的。
	allocated := env.as(beta).call("POST", "/api/sub-user/quota", map[string]interface{}{"id": theirs.Id, "action": "allocate", "quota": 50})
	require.True(t, allocated.Success, allocated.Raw)
	require.EqualValues(t, 1, env.listTransfers(beta, "").Total)
	require.Zero(t, env.listTransfers(alpha, "").Total)
	require.Zero(t, env.listTransfers(alpha, fmt.Sprintf("?user_id=%d", theirs.Id)).Total)
	require.NotNil(t, env.listTransfers(alpha, "").List)

	// 子用户不能调用这两个接口。
	member := env.reload(theirs.Id)
	denied := env.as(member).call("POST", "/api/sub-user/quota", map[string]interface{}{"id": theirs.Id, "action": "allocate", "quota": 1})
	require.Equal(t, http.StatusForbidden, denied.Status)
	require.Equal(t, http.StatusForbidden, env.as(member).get("/api/sub-user/transfers").Status)
	require.Equal(t, http.StatusUnauthorized, env.withToken("").get("/api/sub-user/transfers").Status)
	require.Equal(t, http.StatusUnauthorized, env.withToken("").call("POST", "/api/sub-user/quota", `{}`).Status)
}

// 流水列表：新的在前，可以按子用户、类型和时间筛选。
func TestSubUserTransfersAPI(t *testing.T) {
	env := newConsoleEnv(t, &model.SubUserTransfer{})
	owner := env.addOwner("owner", 5, withBalance(10000))
	first := env.newMember(owner, "first")
	second := env.newMember(owner, "second")
	change := func(id int, action string, quota int64) {
		t.Helper()
		result := env.as(owner).call("POST", "/api/sub-user/quota", map[string]interface{}{"id": id, "action": action, "quota": quota})
		require.True(t, result.Success, result.Raw)
	}
	change(first.Id, "allocate", 500)
	change(second.Id, "allocate", 300)
	change(first.Id, "reclaim", 120)
	change(first.Id, "allocate", 40)

	page := env.listTransfers(owner, "")
	require.Equal(t, []int64{40, 120, 300, 500}, transferQuotas(page.List))
	require.EqualValues(t, 4, page.Total)
	require.Equal(t, 1, page.CurrentPage)
	require.Equal(t, 10, page.PageSize)
	newest := page.List[0]
	require.Equal(t, owner.Id, newest.ParentId)
	require.Equal(t, first.Id, newest.SubUserId)
	require.Equal(t, "first", newest.Username)
	require.Equal(t, model.SubUserTransferAllocate, newest.Type)
	require.Equal(t, owner.Id, newest.OperatorId)
	require.Positive(t, newest.CreatedAt)
	require.Equal(t, model.SubUserTransferReclaim, page.List[1].Type)

	// 筛选和分页。
	require.Equal(t, []int64{40, 120, 500}, transferQuotas(env.listTransfers(owner, fmt.Sprintf("?user_id=%d", first.Id)).List))
	require.Equal(t, []int64{300}, transferQuotas(env.listTransfers(owner, fmt.Sprintf("?user_id=%d", second.Id)).List))
	require.Equal(t, []int64{120}, transferQuotas(env.listTransfers(owner, "?type=2").List))
	require.Equal(t, []int64{40, 500}, transferQuotas(env.listTransfers(owner, fmt.Sprintf("?type=1&user_id=%d", first.Id)).List))
	paged := env.listTransfers(owner, "?page=2&pagesize=3")
	require.Equal(t, []int64{500}, transferQuotas(paged.List))
	require.EqualValues(t, 4, paged.Total)
	require.Equal(t, []int64{40, 120, 300}, transferQuotas(env.listTransfers(owner, "?page=1&pagesize=3").List))
	require.Equal(t, 100, env.listTransfers(owner, "?pagesize=100000").PageSize)
	require.Equal(t, 1, env.listTransfers(owner, "?page=-3").CurrentPage)
	// 时间范围：把最早的一条挪到很久以前。
	require.NoError(t, env.db.Model(&model.SubUserTransfer{}).Where("quota = ?", 500).Update("created_at", 1000).Error)
	require.Equal(t, []int64{500}, transferQuotas(env.listTransfers(owner, "?end_timestamp=2000").List))
	require.Equal(t, []int64{40, 120, 300}, transferQuotas(env.listTransfers(owner, "?start_timestamp=2000").List))
	require.Empty(t, env.listTransfers(owner, "?start_timestamp=1001&end_timestamp=2000").List)

	// 子用户删除后用户名会变，流水里留着当时的用户名。
	env.setUserColumns(first.Id, map[string]interface{}{"status": common.UserStatusDeleted, "username": "deleted_first"})
	require.Equal(t, "first", env.listTransfers(owner, "?type=2").List[0].Username)
}

// 创建时同时划拨：余额不够时不创建。
func TestCreateSubUserWithQuotaAPI(t *testing.T) {
	env := newConsoleEnv(t, &model.SubUserTransfer{})
	owner := env.addOwner("owner", 5, withBalance(1000))
	create := func(body string) apiResult {
		t.Helper()
		return env.as(owner).call("POST", "/api/sub-user/", body)
	}

	funded := create(`{"username":"funded","password":"console-pass-1","quota":400}`)
	require.True(t, funded.Success, funded.Raw)
	var member memberView
	funded.decode(t, &member)
	require.EqualValues(t, 400, member.Quota)
	require.EqualValues(t, 400, env.reload(member.Id).Quota)
	require.EqualValues(t, 600, env.reload(owner.Id).Quota)
	page := env.listTransfers(owner, "")
	require.Equal(t, []int64{400}, transferQuotas(page.List))
	require.Equal(t, "funded", page.List[0].Username)

	before := env.userRows()
	for name, tc := range map[string][2]string{
		"余额不够":   {`{"username":"toorich","password":"console-pass-1","quota":601}`, "Your balance is not enough."},
		"金额是负数":  {`{"username":"negative","password":"console-pass-1","quota":-1}`, "The amount must be greater than 0."},
		"金额是字符串": {`{"username":"stringy","password":"console-pass-1","quota":"5"}`, "Invalid parameter"},
	} {
		result := create(tc[0])
		require.False(t, result.Success, "%s: %s", name, result.Raw)
		require.Equal(t, tc[1], result.Message, name)
		require.Equal(t, before, env.userRows(), name)
	}
	require.EqualValues(t, 1, env.listTransfers(owner, "").Total)

	// 不填金额或填 0：不划拨。
	plain := create(`{"username":"plain","password":"console-pass-1","quota":0}`)
	require.True(t, plain.Success, plain.Raw)
	require.EqualValues(t, 600, env.reload(owner.Id).Quota)
	require.EqualValues(t, 1, env.listTransfers(owner, "").Total)
}

// 打开成员列表时先清算：子用户的欠款记到主用户头上，已删除子用户剩下的余额回到主用户。
func TestSubUserListSettlesBalances(t *testing.T) {
	env := newConsoleEnv(t, &model.SubUserTransfer{})
	owner := env.addOwner("owner", 5, withBalance(1000))
	debtor := env.newMember(owner, "debtor")
	gone := env.newMember(owner, "gone")
	env.newMember(owner, "fine")
	env.setUserColumns(debtor.Id, map[string]interface{}{"quota": -150})
	env.setUserColumns(gone.Id, map[string]interface{}{"quota": 60, "status": common.UserStatusDeleted, "username": "deleted_gone"})

	page := env.listMembers(owner, "")
	require.Equal(t, []string{"fine", "debtor"}, usernamesOf(page.List))
	require.Zero(t, page.List[1].Quota)
	require.Equal(t, memberSummary{SeatLimit: 5, SeatsUsed: 2}, page.Summary)
	require.EqualValues(t, 1000-150+60, env.reload(owner.Id).Quota)
	require.Zero(t, env.reload(debtor.Id).Quota)
	require.Zero(t, env.reload(gone.Id).Quota)

	transfers := env.listTransfers(owner, "")
	require.Equal(t, []int64{60, 150}, transferQuotas(transfers.List))
	require.Equal(t, model.SubUserTransferReclaimDeleted, transfers.List[0].Type)
	require.Equal(t, model.SubUserTransferSettleDebt, transfers.List[1].Type)
	require.Zero(t, transfers.List[0].OperatorId, "系统执行的清算没有操作人")

	// 再打开一次不会重复清算。
	env.listMembers(owner, "")
	require.EqualValues(t, 910, env.reload(owner.Id).Quota)
	require.EqualValues(t, 2, env.listTransfers(owner, "").Total)
}

// 流水表还没有建出来（发布期间）：子用户的表结构不算就绪。列表照常显示（空的），其余接口返回“还不可用”。
func TestSubUserAPIBeforeLedgerTableExists(t *testing.T) {
	env := newConsoleEnv(t, notMigrated{&model.SubUserTransfer{}})
	require.False(t, env.db.Migrator().HasTable(&model.SubUserTransfer{}))
	owner := env.addOwner("owner", 5, withBalance(1000))
	before := env.userRows()
	const notReady = "Team management is not available yet, please try again in a few minutes."

	listed := env.as(owner).get("/api/sub-user/")
	require.True(t, listed.Success, listed.Raw)
	var page memberPage
	listed.decode(t, &page)
	require.Empty(t, page.List)
	for name, result := range map[string]apiResult{
		"创建":    env.as(owner).call("POST", "/api/sub-user/", `{"username":"early","password":"console-pass-1"}`),
		"创建时划拨": env.as(owner).call("POST", "/api/sub-user/", `{"username":"funded","password":"console-pass-1","quota":100}`),
		"划拨":    env.as(owner).call("POST", "/api/sub-user/quota", `{"id":5,"action":"allocate","quota":100}`),
		"流水":    env.as(owner).get("/api/sub-user/transfers"),
		"日志":    env.as(owner).get("/api/sub-user/logs"),
	} {
		require.False(t, result.Success, name)
		require.Equal(t, notReady, result.Message, name)
	}
	require.Equal(t, before, env.userRows())
}

// 表结构就绪之后流水表读写不了了（例如被误删）：余额接口报错而不是假装成功，余额不动，不把数据库的报错带给用户。
func TestSubUserQuotaAPIWhenLedgerTableIsGone(t *testing.T) {
	env := newConsoleEnv(t)
	owner := env.addOwner("owner", 5, withBalance(1000))
	member := env.newMember(owner, "member")
	env.breakTable("sub_user_transfers")
	before := env.userRows()
	const generic = "The operation failed, please try again later."

	for name, result := range map[string]apiResult{
		"划拨":    env.as(owner).call("POST", "/api/sub-user/quota", map[string]interface{}{"id": member.Id, "action": "allocate", "quota": 100}),
		"流水":    env.as(owner).get("/api/sub-user/transfers"),
		"创建时划拨": env.as(owner).call("POST", "/api/sub-user/", `{"username":"funded","password":"console-pass-1","quota":100}`),
	} {
		require.False(t, result.Success, name)
		require.Equal(t, generic, result.Message, name)
		require.NotContains(t, result.Raw, "sub_user_transfers", name)
	}
	require.Equal(t, before, env.userRows())
	// 列表本身照常显示：清算失败只记日志。
	env.setUserColumns(member.Id, map[string]interface{}{"quota": -20})
	listed := env.as(owner).get("/api/sub-user/")
	require.True(t, listed.Success, listed.Raw)
	require.EqualValues(t, -20, env.reload(member.Id).Quota)
	require.EqualValues(t, 1000, env.reload(owner.Id).Quota)
}

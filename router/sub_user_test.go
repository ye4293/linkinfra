package router

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/config"
	"github.com/songquanpeng/one-api/model"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// 子用户（团队成员）管理接口的测试：真实的路由和中间件。

type memberView struct {
	Id           int    `json:"id"`
	Username     string `json:"username"`
	DisplayName  string `json:"display_name"`
	Email        string `json:"email"`
	Status       int    `json:"status"`
	Quota        int64  `json:"quota"`
	UsedQuota    int64  `json:"used_quota"`
	RequestCount int    `json:"request_count"`
}

type memberSummary struct {
	SeatLimit  int   `json:"seat_limit"`
	SeatsUsed  int   `json:"seats_used"`
	QuotaTotal int64 `json:"quota_total"`
}

type memberPage struct {
	List        []memberView  `json:"list"`
	CurrentPage int           `json:"currentPage"`
	PageSize    int           `json:"pageSize"`
	Total       int64         `json:"total"`
	Summary     memberSummary `json:"summary"`
}

const memberNotFound = "Member not found."

// addOwner 建一个主用户，管理员给它单独设置了 seats 个席位。
func (env *consoleEnv) addOwner(name string, seats int, mutate ...func(*model.User)) model.User {
	env.t.Helper()
	owner := env.addUser(name, common.RoleCommonUser, mutate...)
	env.setUserColumns(owner.Id, map[string]interface{}{"sub_user_seats": seats})
	return env.reload(owner.Id)
}

// newMember 通过接口给 owner 创建一个子用户，密码是 consolePassword。
func (env *consoleEnv) newMember(owner model.User, username string) memberView {
	env.t.Helper()
	result := env.as(owner).call("POST", "/api/sub-user/", map[string]string{"username": username, "password": consolePassword})
	require.True(env.t, result.Success, result.Raw)
	var member memberView
	result.decode(env.t, &member)
	require.NotZero(env.t, member.Id)
	return member
}

// listMembers 调列表接口。query 形如 "?page=1"，可以为空。
func (env *consoleEnv) listMembers(owner model.User, query string) memberPage {
	env.t.Helper()
	result := env.as(owner).get("/api/sub-user/" + query)
	require.True(env.t, result.Success, result.Raw)
	var page memberPage
	result.decode(env.t, &page)
	return page
}

// userRows 返回 users 表的全部内容，用来确认一次被拒绝的请求没有改动任何数据。
func (env *consoleEnv) userRows() []model.User {
	env.t.Helper()
	var rows []model.User
	require.NoError(env.t, env.db.Order("id").Find(&rows).Error)
	return rows
}

func usernamesOf(members []memberView) []string {
	names := make([]string, 0, len(members))
	for _, member := range members {
		names = append(names, member.Username)
	}
	return names
}

// 创建出来的子用户：归属、分组、余额和凭证都符合预期，没有注册赠额和邀请码，可以登录。
func TestCreateSubUser(t *testing.T) {
	env := newConsoleEnv(t)
	oldBonus, oldRegister, oldPasswordRegister := config.QuotaForNewUser, config.RegisterEnabled, config.PasswordRegisterEnabled
	t.Cleanup(func() {
		config.QuotaForNewUser, config.RegisterEnabled, config.PasswordRegisterEnabled = oldBonus, oldRegister, oldPasswordRegister
	})
	// 有注册赠额，并且关闭了注册：都不影响创建子用户。
	config.QuotaForNewUser = 5000
	config.RegisterEnabled, config.PasswordRegisterEnabled = false, false
	owner := env.addOwner("owner", 3, func(u *model.User) {
		u.Group = "Scale"
		u.Quota = 900
	})

	created := env.as(owner).call("POST", "/api/sub-user/", map[string]string{"username": "  alice ", "password": consolePassword})
	require.True(t, created.Success, created.Raw)
	require.NotContains(t, created.Raw, "access_token")
	require.NotContains(t, created.Raw, "password")
	var member memberView
	created.decode(t, &member)
	require.Equal(t, memberView{Id: member.Id, Username: "alice", DisplayName: "alice", Status: common.UserStatusEnabled}, member)

	row := env.reload(member.Id)
	require.Equal(t, owner.Id, row.ParentId)
	require.Equal(t, common.RoleCommonUser, row.Role)
	require.Equal(t, "Scale", row.Group, "行上的分组是主用户当时的分组")
	require.Zero(t, row.Quota, "新建的子用户余额为 0，没有注册赠额")
	require.Zero(t, row.GiftQuota)
	require.Zero(t, row.TopupQuota)
	require.Zero(t, row.InviterId)
	require.Empty(t, row.Email)
	require.Len(t, row.AccessToken, 32)
	require.NotEqual(t, consolePassword, row.Password)
	require.True(t, common.ValidatePasswordAndHash(consolePassword, row.Password))
	var affCodeIsNull bool
	require.NoError(t, env.db.Raw("SELECT aff_code IS NULL FROM users WHERE id = ?", member.Id).Scan(&affCodeIsNull).Error)
	require.True(t, affCodeIsNull, "子用户没有邀请码")
	require.EqualValues(t, 900, env.reload(owner.Id).Quota, "创建不动主用户的余额")

	// 操作记在主用户的日志里；子用户没有赠额日志。
	var logs []model.Log
	require.NoError(t, env.db.Order("id").Find(&logs).Error)
	var ownerLogs, bonusLogs int
	for _, log := range logs {
		if log.UserId == owner.Id && log.Type == model.LogTypeManage && strings.Contains(log.Content, "alice") {
			ownerLogs++
		}
		if strings.Contains(log.Content, "bonus") {
			bonusLogs++
		}
	}
	require.Equal(t, 1, ownerLogs)
	require.Zero(t, bonusLogs)

	// 子用户可以登录，按主用户的分组计价。
	browser := env.browser()
	login := browser.login("alice")
	require.True(t, login.Success, login.Raw)
	require.True(t, browser.get("/api/user/self").Success)
	// 读自己的资料不会给子用户补上邀请码（主用户没有邀请码时这个接口会兜底生成一个）。
	require.NoError(t, env.db.Raw("SELECT aff_code IS NULL FROM users WHERE id = ?", member.Id).Scan(&affCodeIsNull).Error)
	require.True(t, affCodeIsNull, "读自己的资料之后子用户仍然没有邀请码")
	relayed := env.withToken(env.addToken(row, "alicekey00001")).get("/test/relay")
	require.Equal(t, http.StatusOK, relayed.Status, relayed.Raw)
	require.Contains(t, relayed.Raw, `"group":"Scale"`)

	// 可以指定显示名。
	named := env.as(owner).call("POST", "/api/sub-user/", map[string]string{"username": "bob", "password": consolePassword, "display_name": " Bob B. "})
	require.True(t, named.Success, named.Raw)
	named.decode(t, &member)
	require.Equal(t, "Bob B.", member.DisplayName)
}

// 不合规范的输入一律拒绝，不留下任何记录。
func TestCreateSubUserValidation(t *testing.T) {
	env := newConsoleEnv(t)
	owner := env.addOwner("owner", 5)
	other := env.addOwner("other", 5)
	env.newMember(other, "taken")
	before := env.userRows()

	const (
		usernameRequired = "Username is required."
		usernameTooLong  = "Username must be at most 12 characters."
		usernameChars    = "Username cannot contain '@' or whitespace."
		passwordLength   = "Password must be 8 to 20 characters."
		displayNameLong  = "Display name must be at most 20 characters."
		usernameTaken    = "This username is already taken."
		invalidParameter = "Invalid parameter"
	)
	cases := []struct {
		name string
		// body 是字符串时原样作为请求体，否则编码成 JSON。
		body    interface{}
		message string
	}{
		{"没有用户名", `{"password":"console-pass-1"}`, usernameRequired},
		{"用户名只有空白", `{"username":"   ","password":"console-pass-1"}`, usernameRequired},
		{"用户名超过 12 个字符", `{"username":"abcdefghijklm","password":"console-pass-1"}`, usernameTooLong},
		{"用户名带 @", `{"username":"a@b.co","password":"console-pass-1"}`, usernameChars},
		{"用户名带空格", `{"username":"a b","password":"console-pass-1"}`, usernameChars},
		{"用户名带制表符", map[string]string{"username": "a" + string(rune(9)) + "b", "password": consolePassword}, usernameChars},
		// 不是空白的控制字符（响铃）。用码点构造，交给 JSON 编码去转义。
		{"用户名带控制字符", map[string]string{"username": "a" + string(rune(7)) + "b", "password": consolePassword}, usernameChars},
		{"没有密码", `{"username":"carol"}`, passwordLength},
		{"密码少于 8 位", `{"username":"carol","password":"1234567"}`, passwordLength},
		{"密码超过 20 位", `{"username":"carol","password":"123456789012345678901"}`, passwordLength},
		{"显示名超过 20 个字符", `{"username":"carol","password":"console-pass-1","display_name":"123456789012345678901"}`, displayNameLong},
		{"用户名已被别人的子用户占用", `{"username":"taken","password":"console-pass-1"}`, usernameTaken},
		{"用户名已被主用户占用", `{"username":"other","password":"console-pass-1"}`, usernameTaken},
		{"用户名与自己相同", `{"username":"owner","password":"console-pass-1"}`, usernameTaken},
		{"类型不对", `{"username":123,"password":"console-pass-1"}`, invalidParameter},
		{"不是 JSON", `username=carol`, invalidParameter},
		{"空请求体", ``, invalidParameter},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result := env.as(owner).call("POST", "/api/sub-user/", tc.body)
			require.Equal(t, http.StatusOK, result.Status, result.Raw)
			require.False(t, result.Success, result.Raw)
			require.Equal(t, tc.message, result.Message)
			require.Equal(t, before, env.userRows())
		})
	}

	// 边界上的值可以通过：12 个字符的用户名（含中文）、8 位和 20 位的密码、20 个字符的显示名。
	for _, body := range []string{
		`{"username":"abcdefghijkl","password":"12345678"}`,
		`{"username":"团队成员一二三四五六七八","password":"12345678901234567890","display_name":"12345678901234567890"}`,
	} {
		result := env.as(owner).call("POST", "/api/sub-user/", body)
		require.True(t, result.Success, "%s: %s", body, result.Raw)
	}
}

// 席位：按等级取，管理员单独设置的优先；启用和禁用的子用户都占席位，删除后空出。
func TestSubUserSeats(t *testing.T) {
	env := newConsoleEnv(t)
	require.NoError(t, env.db.Create(&[]model.GroupConfig{
		{GroupKey: "Start", DisplayName: "Start", Discount: 1, SubUserSeats: 2},
		{GroupKey: "Enterprise", DisplayName: "Enterprise", Discount: 1, SortOrder: 1, SubUserSeats: 10},
	}).Error)
	create := func(owner model.User, username string) apiResult {
		t.Helper()
		return env.as(owner).call("POST", "/api/sub-user/", map[string]string{"username": username, "password": consolePassword})
	}

	// 按等级：Start 有 2 个席位。
	starter := env.addUser("starter", common.RoleCommonUser)
	require.Equal(t, memberSummary{SeatLimit: 2}, env.listMembers(starter, "").Summary)
	first := env.newMember(starter, "s1")
	second := env.newMember(starter, "s2")
	full := create(starter, "s3")
	require.False(t, full.Success)
	require.Equal(t, "All seats are in use.", full.Message)

	// 禁用的子用户仍然占着席位。
	disabled := env.as(starter).call("POST", "/api/sub-user/manage", map[string]interface{}{"id": first.Id, "action": "disable"})
	require.True(t, disabled.Success, disabled.Raw)
	require.False(t, create(starter, "s3").Success)
	require.Equal(t, memberSummary{SeatLimit: 2, SeatsUsed: 2}, env.listMembers(starter, "").Summary)

	// 删除（这里直接改库）之后席位空出。
	env.setUserColumns(second.Id, map[string]interface{}{"status": common.UserStatusDeleted, "username": "deleted_s2"})
	require.Equal(t, memberSummary{SeatLimit: 2, SeatsUsed: 1}, env.listMembers(starter, "").Summary)
	require.True(t, create(starter, "s3").Success)
	require.False(t, create(starter, "s4").Success)

	// 升到 Enterprise：席位变成 10，可以继续创建。
	env.setUserColumns(starter.Id, map[string]interface{}{"group": "Enterprise"})
	require.Equal(t, 10, env.listMembers(starter, "").Summary.SeatLimit)
	require.True(t, create(starter, "s4").Success)

	// 管理员把席位调到比已用数少：已有的子用户不受影响，只是不能再建。
	env.setUserColumns(starter.Id, map[string]interface{}{"sub_user_seats": 1})
	page := env.listMembers(starter, "")
	require.Equal(t, memberSummary{SeatLimit: 1, SeatsUsed: 3}, page.Summary)
	require.Len(t, page.List, 3)
	require.False(t, create(starter, "s5").Success)
	require.True(t, env.browser().login("s3").Success, "已有的子用户照常可用")

	// 单独设置为 0：即使等级有席位也不能创建。
	blocked := env.addUser("blocked", common.RoleCommonUser, func(u *model.User) { u.Group = "Enterprise" })
	env.setUserColumns(blocked.Id, map[string]interface{}{"sub_user_seats": 0})
	none := create(blocked, "b1")
	require.False(t, none.Success)
	require.Equal(t, "Your account has no seats for members.", none.Message)
	require.Zero(t, env.listMembers(blocked, "").Summary.SeatLimit)

	// 分组不在等级配置里：没有席位。
	legacy := env.addUser("legacy", common.RoleCommonUser, func(u *model.User) { u.Group = "Lv3" })
	require.False(t, create(legacy, "l1").Success)
	// 管理员单独给了席位就可以。
	env.setUserColumns(legacy.Id, map[string]interface{}{"sub_user_seats": 1})
	require.True(t, create(legacy, "l1").Success)
}

// 只能操作自己名下的子用户：别人的子用户、主用户的 id、已删除的子用户，一律按找不到处理，不改任何数据。
func TestSubUserOwnership(t *testing.T) {
	env := newConsoleEnv(t)
	alpha := env.addOwner("alpha", 5)
	beta := env.addOwner("beta", 5)
	stranger := env.addUser("stranger", common.RoleCommonUser)
	mine := env.newMember(alpha, "a-one")
	removed := env.newMember(alpha, "a-gone")
	theirs := env.newMember(beta, "b-one")
	env.setUserColumns(removed.Id, map[string]interface{}{"status": common.UserStatusDeleted, "username": "deleted_a"})
	before := env.userRows()

	client := env.as(alpha)
	targets := map[string]int{
		"别人的子用户":  theirs.Id,
		"别的主用户":   beta.Id,
		"不相干的主用户": stranger.Id,
		"自己":      alpha.Id,
		"已删除的子用户": removed.Id,
		"不存在的 id": 99999,
		"0":       0,
		"负数":      -1,
	}
	for name, id := range targets {
		t.Run(name, func(t *testing.T) {
			requests := map[string]apiResult{
				"详情":   client.get(fmt.Sprintf("/api/sub-user/%d", id)),
				"改显示名": client.call("PUT", "/api/sub-user/", map[string]interface{}{"id": id, "display_name": "hijacked"}),
				"重置密码": client.call("PUT", "/api/sub-user/", map[string]interface{}{"id": id, "password": "hijacked-pass"}),
				"禁用":   client.call("POST", "/api/sub-user/manage", map[string]interface{}{"id": id, "action": "disable"}),
				"启用":   client.call("POST", "/api/sub-user/manage", map[string]interface{}{"id": id, "action": "enable"}),
			}
			for action, result := range requests {
				require.False(t, result.Success, "%s: %s", action, result.Raw)
				require.Equal(t, memberNotFound, result.Message, action)
				require.Empty(t, result.Data, action)
			}
			require.Equal(t, before, env.userRows())
		})
	}
	// 路径里的 id 不是数字。
	require.Equal(t, memberNotFound, client.get("/api/sub-user/abc").Message)

	// 列表里只有自己名下没有删除的子用户。
	require.Equal(t, []string{"a-one"}, usernamesOf(env.listMembers(alpha, "").List))
	require.Equal(t, []string{"b-one"}, usernamesOf(env.listMembers(beta, "").List))
	require.Empty(t, env.listMembers(stranger, "").List)

	// 自己的子用户可以正常操作。
	detail := client.get(fmt.Sprintf("/api/sub-user/%d", mine.Id))
	require.True(t, detail.Success, detail.Raw)
	require.NotContains(t, detail.Raw, "access_token")
	require.NotContains(t, detail.Raw, "password")
}

// 子用户不能管理子用户，也不能充值、用兑换码、参与邀请、注销自己；主用户不受影响。
func TestSubUserRestrictedEndpoints(t *testing.T) {
	env := newConsoleEnv(t, &model.AffCommissionRecord{}, &model.TopUp{}, &model.Redemption{})
	owner := env.addOwner("owner", 5, func(u *model.User) { u.Quota = 1000 })
	member := env.reload(env.newMember(owner, "member").Id)
	sibling := env.newMember(owner, "sibling")
	disposable := env.newMember(owner, "disposable")
	require.NoError(t, env.db.Create(&model.Redemption{UserId: owner.Id, Key: "0123456789abcdef0123456789abcdef", Status: common.RedemptionCodeStatusEnabled, Name: "gift", Quota: 777}).Error)
	before := env.userRows()

	type request struct {
		name, method, path string
		body               interface{}
	}
	restricted := []request{
		{"成员列表", "GET", "/api/sub-user/", nil},
		{"创建成员", "POST", "/api/sub-user/", map[string]string{"username": "nested", "password": consolePassword}},
		{"成员详情", "GET", fmt.Sprintf("/api/sub-user/%d", sibling.Id), nil},
		{"修改成员", "PUT", "/api/sub-user/", map[string]interface{}{"id": sibling.Id, "display_name": "x"}},
		{"禁用成员", "POST", "/api/sub-user/manage", map[string]interface{}{"id": sibling.Id, "action": "disable"}},
		// 下面主用户也会把这张表里的请求发一遍，所以删除的对象是一个专门建出来的成员。
		{"删除成员", "POST", "/api/sub-user/manage", map[string]interface{}{"id": disposable.Id, "action": "delete"}},
		{"兑换码", "POST", "/api/user/topup", map[string]string{"key": "0123456789abcdef0123456789abcdef"}},
		{"Stripe 充值", "POST", "/api/user/stripe/pay", map[string]interface{}{"amount": 10, "payment_method": "stripe"}},
		{"充值下单", "POST", "/api/charge/create_order", map[string]int{"charge_id": 1}},
		{"加密货币充值", "GET", "/api/pay/get_qrcode", nil},
		{"邀请码", "GET", "/api/user/aff", nil},
		{"邀请统计", "GET", "/api/user/aff/stats", nil},
		{"返现明细", "GET", "/api/user/aff/records", nil},
		{"被邀请人", "GET", "/api/user/invitees", nil},
		{"注销自己", "DELETE", "/api/user/self", nil},
	}
	for _, req := range restricted {
		result := env.as(member).call(req.method, req.path, req.body)
		require.Equal(t, http.StatusForbidden, result.Status, "%s: %s", req.name, result.Raw)
		require.False(t, result.Success, req.name)
		require.Empty(t, result.Data, req.name)
	}
	require.Equal(t, before, env.userRows(), "被拒绝的请求没有改动任何数据")
	var redemption model.Redemption
	require.NoError(t, env.db.First(&redemption).Error)
	require.Equal(t, common.RedemptionCodeStatusEnabled, redemption.Status, "兑换码没有被用掉")

	// 没有登录：401。
	for _, req := range restricted {
		result := env.withToken("").call(req.method, req.path, req.body)
		require.Equal(t, http.StatusUnauthorized, result.Status, "%s: %s", req.name, result.Raw)
	}

	// 主用户调同样的接口不会被这道检查拦下（各接口自己的结果不在这里判断）。
	throwaway := env.addUser("throwaway", common.RoleCommonUser)
	for _, req := range restricted {
		caller := owner
		if req.name == "注销自己" {
			caller = throwaway
		}
		result := env.as(caller).call(req.method, req.path, req.body)
		require.NotEqual(t, http.StatusForbidden, result.Status, "%s: %s", req.name, result.Raw)
		require.NotEqual(t, http.StatusUnauthorized, result.Status, "%s: %s", req.name, result.Raw)
	}
	require.EqualValues(t, 1777, env.reload(owner.Id).Quota, "主用户可以用兑换码")

	// 子用户自己的资料、令牌这些接口照常可用。
	for _, path := range []string{"/api/user/self", "/api/token/?page=1&pagesize=10", "/api/log/self?page=1&pagesize=10", "/api/user/topup/self"} {
		result := env.as(member).get(path)
		require.Equal(t, http.StatusOK, result.Status, "%s: %s", path, result.Raw)
		require.True(t, result.Success, "%s: %s", path, result.Raw)
	}
}

// 修改显示名、重置密码。重置密码同时让这个子用户已登录的控制台会话失效，API key 不受影响。
func TestUpdateSubUser(t *testing.T) {
	env := newConsoleEnv(t)
	owner := env.addOwner("owner", 5)
	member := env.newMember(owner, "member")
	row := env.reload(member.Id)
	apiKey := env.addToken(row, "memberkey0002")
	client := env.as(owner)
	update := func(body string) apiResult {
		t.Helper()
		return client.call("PUT", "/api/sub-user/", fmt.Sprintf(body, member.Id))
	}

	// 改显示名：其余字段不动。读出和写入之间的余额变化不能被盖掉。
	env.beforeNextUserUpdate(func(conn *gorm.DB) {
		require.NoError(t, conn.Exec("UPDATE users SET quota = quota + 300 WHERE id = ?", member.Id).Error)
	})
	renamed := update(`{"id":%d,"display_name":"  Member One "}`)
	require.True(t, renamed.Success, renamed.Raw)
	var view memberView
	renamed.decode(t, &view)
	require.Equal(t, "Member One", view.DisplayName)
	require.EqualValues(t, 300, view.Quota)
	after := env.reload(member.Id)
	require.Equal(t, "Member One", after.DisplayName)
	require.EqualValues(t, 300, after.Quota)
	require.Equal(t, row.Password, after.Password)
	require.Equal(t, row.AccessToken, after.AccessToken, "只改显示名时不换 access token")
	require.Equal(t, row.Username, after.Username)

	// 重置密码。
	browser := env.browser()
	require.True(t, browser.login("member").Success)
	reset := update(`{"id":%d,"password":"new-secret-9"}`)
	require.True(t, reset.Success, reset.Raw)
	require.NotContains(t, reset.Raw, "new-secret-9")
	require.NotContains(t, reset.Raw, "access_token")
	after = env.reload(member.Id)
	require.True(t, common.ValidatePasswordAndHash("new-secret-9", after.Password))
	require.NotEqual(t, row.AccessToken, after.AccessToken)
	require.Len(t, after.AccessToken, 32)
	require.Equal(t, "Member One", after.DisplayName)
	// 旧密码不能登录，新密码可以；旧的 access token 失效，API key 照常。
	require.False(t, env.browser().login("member").Success)
	relogin := env.browser().call("POST", "/api/user/login", map[string]string{"username": "member", "password": "new-secret-9"})
	require.True(t, relogin.Success, relogin.Raw)
	require.False(t, env.as(row).get("/api/user/self").Success, "旧的 access token 应当失效")
	require.True(t, env.as(after).get("/api/user/self").Success)
	require.Equal(t, http.StatusOK, env.withToken(apiKey).get("/test/relay").Status)
	// 重置之前登录的 cookie 会话也失效：否则它可以用这个会话把密码再改回去。
	stale := browser.get("/api/user/self")
	require.False(t, stale.Success, stale.Raw)
	require.Equal(t, http.StatusUnauthorized, stale.Status)
	changed := browser.call("PUT", "/api/user/self", map[string]string{"password": "taken-back-1"})
	require.False(t, changed.Success, changed.Raw)
	require.False(t, browser.get("/api/user/token").Success)
	require.True(t, common.ValidatePasswordAndHash("new-secret-9", env.reload(member.Id).Password), "密码没有被改回去")
	// 用新密码登录的会话照常可用。
	fresh := env.browser()
	require.True(t, fresh.call("POST", "/api/user/login", map[string]string{"username": "member", "password": "new-secret-9"}).Success)
	require.True(t, fresh.get("/api/user/self").Success)

	// 两项一起改。
	both := update(`{"id":%d,"display_name":"Both","password":"both-secret-1"}`)
	require.True(t, both.Success, both.Raw)
	after = env.reload(member.Id)
	require.Equal(t, "Both", after.DisplayName)
	require.True(t, common.ValidatePasswordAndHash("both-secret-1", after.Password))

	// 被拒绝的请求不改任何数据。
	before := env.userRows()
	for name, body := range map[string]string{
		"什么都没提交":    `{"id":%d}`,
		"两项都是 null": `{"id":%d,"display_name":null,"password":null}`,
		"显示名为空":     `{"id":%d,"display_name":"   "}`,
		"显示名太长":     `{"id":%d,"display_name":"123456789012345678901"}`,
		"密码太短":      `{"id":%d,"password":"short"}`,
		"密码太长":      `{"id":%d,"password":"123456789012345678901"}`,
		"一项合法一项不合法": `{"id":%d,"display_name":"Fine","password":"short"}`,
		"类型不对":      `{"id":"%d","display_name":"Fine"}`,
	} {
		result := update(body)
		require.False(t, result.Success, "%s: %s", name, result.Raw)
		require.Equal(t, before, env.userRows(), name)
	}
}

// cookie 会话与 access token 的指纹：只对成员生效，自己换 access token 不会把自己踢出去，
// 没有指纹的会话（滚动发布期间在旧版本的实例上登录的）照旧放行。
func TestSubUserSessionFollowsAccessToken(t *testing.T) {
	env := newConsoleEnv(t)
	owner := env.addOwner("owner", 3)
	member := env.newMember(owner, "member")

	// 成员用 cookie 会话自己重新生成 access token：这个会话继续可用（指纹跟着换了）。
	browser := env.browser()
	require.True(t, browser.login("member").Success)
	regenerated := browser.get("/api/user/token")
	require.True(t, regenerated.Success, regenerated.Raw)
	require.NotEqual(t, member.Id, 0)
	require.True(t, browser.get("/api/user/self").Success, "自己换 access token 之后会话还在")
	// 之后 access token 被别人换掉（主用户重置密码就是这样）：会话失效。
	env.setUserColumns(member.Id, map[string]interface{}{"access_token": "rotated-by-the-owner"})
	require.False(t, browser.get("/api/user/self").Success)

	// 没有指纹的会话：照旧放行，即使 access token 换过。
	legacy := env.browser()
	require.True(t, legacy.get(fmt.Sprintf("/test/legacy-login/%d", member.Id)).Success)
	require.True(t, legacy.get("/api/user/self").Success)
	env.setUserColumns(member.Id, map[string]interface{}{"access_token": "rotated-again"})
	require.True(t, legacy.get("/api/user/self").Success, "没有指纹的会话不受影响")
	// 但状态照样每次读库：禁用之后这个会话也不能用。
	env.setUserColumns(member.Id, map[string]interface{}{"status": common.UserStatusDisabled})
	require.False(t, legacy.get("/api/user/self").Success)

	// 主用户的会话不看指纹：access token 换了，会话照旧（原有的行为）。
	ownerBrowser := env.browser()
	require.True(t, ownerBrowser.login("owner").Success)
	env.setUserColumns(owner.Id, map[string]interface{}{"access_token": "owner-token-rotated"})
	require.True(t, ownerBrowser.get("/api/user/self").Success)
}

// 禁用子用户立即生效：API key、控制台和登录都不能用；启用后恢复。
func TestManageSubUser(t *testing.T) {
	env := newConsoleEnv(t)
	owner := env.addOwner("owner", 5)
	member := env.newMember(owner, "member")
	other := env.newMember(owner, "other")
	row := env.reload(member.Id)
	apiKey := env.addToken(row, "memberkey0003")
	otherKey := env.addToken(env.reload(other.Id), "otherkey00003")
	client := env.as(owner)
	manage := func(id int, action string) apiResult {
		t.Helper()
		return client.call("POST", "/api/sub-user/manage", map[string]interface{}{"id": id, "action": action})
	}
	assertUsable := func(usable bool) {
		t.Helper()
		require.Equal(t, usable, env.as(row).get("/api/user/self").Success, "控制台")
		require.Equal(t, usable, env.browser().login("member").Success, "登录")
		status := env.withToken(apiKey).get("/test/relay").Status
		if usable {
			require.Equal(t, http.StatusOK, status, "API key")
		} else {
			require.Equal(t, http.StatusForbidden, status, "API key")
		}
	}
	assertUsable(true)

	disabled := manage(member.Id, "disable")
	require.True(t, disabled.Success, disabled.Raw)
	var view memberView
	disabled.decode(t, &view)
	require.Equal(t, common.UserStatusDisabled, view.Status)
	assertUsable(false)
	// 另一个子用户和主用户不受影响。
	require.Equal(t, http.StatusOK, env.withToken(otherKey).get("/test/relay").Status)
	require.True(t, client.get("/api/user/self").Success)
	// 重复禁用不报错。
	require.True(t, manage(member.Id, "disable").Success)
	assertUsable(false)

	enabled := manage(member.Id, "enable")
	require.True(t, enabled.Success, enabled.Raw)
	enabled.decode(t, &view)
	require.Equal(t, common.UserStatusEnabled, view.Status)
	assertUsable(true)

	// 只改了状态。
	after := env.reload(member.Id)
	require.Equal(t, row, after)

	// 不支持的操作。
	before := env.userRows()
	for _, action := range []string{"promote", "demote", "", "Disable", "Delete", "remove"} {
		result := manage(member.Id, action)
		require.False(t, result.Success, "%q: %s", action, result.Raw)
		require.Equal(t, "Unsupported action.", result.Message)
	}
	require.False(t, client.call("POST", "/api/sub-user/manage", `{"id":"1","action":"disable"}`).Success)
	require.Equal(t, before, env.userRows())
}

// 删除成员：余额回到主用户，席位空出，它的登录、控制台和 API key 立即失效，行上不留登录信息。
func TestDeleteSubUserAPI(t *testing.T) {
	env := newConsoleEnv(t)
	owner := env.addOwner("owner", 2, func(u *model.User) { u.Quota = 1000 })
	stranger := env.addOwner("stranger", 2, func(u *model.User) { u.Quota = 500 })
	member := env.newMember(owner, "member")
	keeper := env.newMember(owner, "keeper")
	theirs := env.newMember(stranger, "theirs")
	client := env.as(owner)
	manage := func(as *consoleClient, id int) apiResult {
		t.Helper()
		return as.call("POST", "/api/sub-user/manage", map[string]interface{}{"id": id, "action": "delete"})
	}
	moved := client.call("POST", "/api/sub-user/quota", map[string]interface{}{"id": member.Id, "action": "allocate", "quota": 300})
	require.True(t, moved.Success, moved.Raw)
	env.setUserColumns(member.Id, map[string]interface{}{"email": "member@example.com", "used_quota": 70, "request_count": 4})
	row := env.reload(member.Id)
	apiKey := env.addToken(row, "memberkey0009")
	keeperKey := env.addToken(env.reload(keeper.Id), "keeperkey0009")
	require.True(t, env.as(row).get("/api/user/self").Success)
	require.Equal(t, http.StatusOK, env.withToken(apiKey).get("/test/relay").Status)

	// 不是自己名下的、主用户、自己、不存在的 id：找不到，什么都不改。成员自己不能调用。
	before := env.userRows()
	for _, id := range []int{theirs.Id, stranger.Id, owner.Id, 99999, 0, -1} {
		result := manage(client, id)
		require.False(t, result.Success, "id %d: %s", id, result.Raw)
		require.Equal(t, memberNotFound, result.Message)
	}
	require.Equal(t, http.StatusForbidden, manage(env.as(row), keeper.Id).Status)
	require.Equal(t, http.StatusUnauthorized, manage(env.browser(), member.Id).Status)
	require.Equal(t, before, env.userRows())

	deleted := manage(client, member.Id)
	require.True(t, deleted.Success, deleted.Raw)
	var result struct {
		Member     memberView `json:"member"`
		OwnerQuota int64      `json:"owner_quota"`
		Returned   int64      `json:"returned"`
	}
	deleted.decode(t, &result)
	// 响应里是删除之前的成员、收回的额度和主用户之后的余额。
	require.Equal(t, memberView{
		Id: member.Id, Username: "member", DisplayName: "member", Email: "member@example.com",
		Status: common.UserStatusEnabled, Quota: 300, UsedQuota: 70, RequestCount: 4,
	}, result.Member)
	require.EqualValues(t, 300, result.Returned)
	require.EqualValues(t, 1000, result.OwnerQuota)
	require.NotContains(t, deleted.Raw, row.AccessToken)
	require.NotContains(t, deleted.Raw, "password")

	// 库里：行还在，余额回到了主用户，登录信息清掉了，记账用的字段不动。
	after := env.reload(member.Id)
	require.Equal(t, common.UserStatusDeleted, after.Status)
	require.True(t, strings.HasPrefix(after.Username, "deleted_"), after.Username)
	require.Empty(t, after.Password)
	require.Empty(t, after.Email)
	require.Len(t, after.AccessToken, 32)
	require.NotEqual(t, row.AccessToken, after.AccessToken)
	require.Zero(t, after.Quota)
	require.Equal(t, owner.Id, after.ParentId)
	require.EqualValues(t, 70, after.UsedQuota)
	require.Equal(t, 4, after.RequestCount)
	require.EqualValues(t, 1000, env.reload(owner.Id).Quota)

	// 立即失效：登录、控制台、API key。另一个成员和主用户不受影响。
	require.False(t, env.browser().login("member").Success)
	require.False(t, env.as(row).get("/api/user/self").Success)
	require.Equal(t, http.StatusForbidden, env.withToken(apiKey).get("/test/relay").Status)
	require.Equal(t, http.StatusOK, env.withToken(keeperKey).get("/test/relay").Status)
	require.True(t, env.browser().login("keeper").Success)
	require.True(t, client.get("/api/user/self").Success)

	// 列表里没有它了，席位空出一个；流水里有一条“删除后退回”，记的是它原来的用户名。
	page := env.listMembers(owner, "")
	require.Equal(t, []string{"keeper"}, usernamesOf(page.List))
	require.Equal(t, memberSummary{SeatLimit: 2, SeatsUsed: 1, QuotaTotal: 0}, page.Summary)
	var transfers []model.SubUserTransfer
	require.NoError(t, env.db.Where("parent_id = ?", owner.Id).Order("id").Find(&transfers).Error)
	require.Len(t, transfers, 2)
	require.Equal(t, model.SubUserTransferReclaimDeleted, transfers[1].Type)
	require.Equal(t, "member", transfers[1].Username)
	require.EqualValues(t, 300, transfers[1].Quota)
	require.Equal(t, member.Id, transfers[1].SubUserId)

	// 已经删除的不能再删，不能再操作；主用户仍然可以按 id 查它的流水。
	again := manage(client, member.Id)
	require.False(t, again.Success)
	require.Equal(t, memberNotFound, again.Message)
	for _, request := range []apiResult{
		client.call("POST", "/api/sub-user/manage", map[string]interface{}{"id": member.Id, "action": "enable"}),
		client.call("POST", "/api/sub-user/quota", map[string]interface{}{"id": member.Id, "action": "allocate", "quota": 10}),
		client.call("PUT", "/api/sub-user/", map[string]interface{}{"id": member.Id, "password": consolePassword}),
	} {
		require.False(t, request.Success, request.Raw)
		require.Equal(t, memberNotFound, request.Message)
	}
	require.EqualValues(t, 1000, env.reload(owner.Id).Quota)
	history := client.get(fmt.Sprintf("/api/sub-user/transfers?user_id=%d", member.Id))
	require.True(t, history.Success, history.Raw)

	// 空出来的席位可以再用，原来的用户名也可以再用：是一个新的账号。
	replacement := env.newMember(owner, "member")
	require.NotEqual(t, member.Id, replacement.Id)
	require.Zero(t, replacement.Quota)
	require.True(t, env.browser().login("member").Success)
	// 席位又满了。
	full := client.call("POST", "/api/sub-user/", map[string]string{"username": "third", "password": consolePassword})
	require.False(t, full.Success)
	require.Equal(t, "All seats are in use.", full.Message)
}

// 列表：分页、搜索、按状态筛选，以及席位和余额的合计。
func TestListSubUsers(t *testing.T) {
	env := newConsoleEnv(t)
	owner := env.addOwner("owner", 10)
	neighbour := env.addOwner("neighbour", 10)
	names := []string{"dev-anna", "dev-ben", "ops-cara", "ops-dan", "qa-eve"}
	ids := map[string]int{}
	for _, name := range names {
		ids[name] = env.newMember(owner, name).Id
	}
	env.newMember(neighbour, "dev-zed")
	env.setUserColumns(ids["dev-ben"], map[string]interface{}{"status": common.UserStatusDisabled, "quota": 200, "used_quota": 70, "request_count": 3})
	env.setUserColumns(ids["ops-cara"], map[string]interface{}{"quota": 500, "display_name": "Cara (Ops Lead)", "email": "cara@example.com"})
	env.setUserColumns(ids["qa-eve"], map[string]interface{}{"status": common.UserStatusDeleted, "username": "deleted_qa", "quota": 9999})

	// 默认：第 1 页、每页 10 条，按 id 从新到旧；不含已删除的和别人的。
	page := env.listMembers(owner, "")
	require.Equal(t, []string{"ops-dan", "ops-cara", "dev-ben", "dev-anna"}, usernamesOf(page.List))
	require.EqualValues(t, 4, page.Total)
	require.Equal(t, 1, page.CurrentPage)
	require.Equal(t, 10, page.PageSize)
	require.Equal(t, memberSummary{SeatLimit: 10, SeatsUsed: 4, QuotaTotal: 700}, page.Summary, "合计不含已删除的子用户")
	ben := page.List[2]
	require.Equal(t, memberView{Id: ids["dev-ben"], Username: "dev-ben", DisplayName: "dev-ben", Status: common.UserStatusDisabled, Quota: 200, UsedQuota: 70, RequestCount: 3}, ben)
	require.Equal(t, "cara@example.com", page.List[1].Email)

	// 响应里没有任何凭证。
	raw := env.as(owner).get("/api/sub-user/").Raw
	require.NotContains(t, raw, "access_token")
	require.NotContains(t, raw, "password")
	require.NotContains(t, raw, env.reload(ids["dev-anna"]).AccessToken)

	// 分页。
	require.Equal(t, []string{"ops-dan", "ops-cara", "dev-ben"}, usernamesOf(env.listMembers(owner, "?page=1&pagesize=3").List))
	second := env.listMembers(owner, "?page=2&pagesize=3")
	require.Equal(t, []string{"dev-anna"}, usernamesOf(second.List))
	require.EqualValues(t, 4, second.Total)
	require.Equal(t, 2, second.CurrentPage)
	require.Equal(t, 3, second.PageSize)
	beyond := env.listMembers(owner, "?page=9&pagesize=3")
	require.Empty(t, beyond.List)
	require.NotNil(t, beyond.List, "没有数据时返回空数组而不是 null")
	// 不合法的分页参数退回默认值，每页最多 100 条。
	require.Equal(t, 1, env.listMembers(owner, "?page=0&pagesize=-5").CurrentPage)
	require.Equal(t, 10, env.listMembers(owner, "?page=abc&pagesize=abc").PageSize)
	require.Equal(t, 100, env.listMembers(owner, "?pagesize=100000").PageSize)

	// 搜索：用户名或显示名。筛选不影响合计。
	found := env.listMembers(owner, "?keyword=dev-")
	require.Equal(t, []string{"dev-ben", "dev-anna"}, usernamesOf(found.List))
	require.EqualValues(t, 2, found.Total)
	require.Equal(t, memberSummary{SeatLimit: 10, SeatsUsed: 4, QuotaTotal: 700}, found.Summary)
	require.Equal(t, []string{"ops-cara"}, usernamesOf(env.listMembers(owner, "?keyword=Lead").List))
	require.Empty(t, env.listMembers(owner, "?keyword=zed").List, "搜不到别人的子用户")
	require.Empty(t, env.listMembers(owner, "?keyword=deleted_").List, "搜不到已删除的子用户")
	// 关键词里的通配符不会绕过归属条件。
	require.Len(t, env.listMembers(owner, "?keyword=%25").List, 4)

	// 按状态筛选。
	require.Equal(t, []string{"dev-ben"}, usernamesOf(env.listMembers(owner, "?status=2").List))
	require.Equal(t, []string{"ops-dan", "ops-cara", "dev-anna"}, usernamesOf(env.listMembers(owner, "?status=1").List))
	require.Len(t, env.listMembers(owner, "?status=3").List, 4, "不认识的状态值不筛选，也不会列出已删除的")
	require.Equal(t, []string{"dev-ben"}, usernamesOf(env.listMembers(owner, "?status=2&keyword=dev").List))
}

// 创建频率上限：24 小时内最多 max(10, 席位数的 2 倍) 个；没有成功的创建不计入。
func TestSubUserCreateRateLimit(t *testing.T) {
	env := newConsoleEnv(t)
	owner := env.addOwner("owner", 1)
	other := env.addOwner("other", 1)
	create := func(as model.User, username string) apiResult {
		t.Helper()
		return env.as(as).call("POST", "/api/sub-user/", map[string]string{"username": username, "password": consolePassword})
	}

	for i := 0; i < 10; i++ {
		username := fmt.Sprintf("m%02d", i)
		result := create(owner, username)
		require.True(t, result.Success, "第 %d 个：%s", i+1, result.Raw)
		// 被拒绝的请求不占额度：席位已满、用户名重复、输入不合法。
		require.False(t, create(owner, username+"x").Success)
		var member memberView
		result.decode(t, &member)
		// 腾出席位（删除接口之外，这里直接改库）。
		env.setUserColumns(member.Id, map[string]interface{}{"status": common.UserStatusDeleted, "username": "deleted_" + username})
		require.False(t, create(owner, "other").Success)
		require.False(t, create(owner, "bad name").Success)
	}
	limited := create(owner, "m10")
	require.False(t, limited.Success)
	require.Equal(t, "Too many members were created recently, please try again later.", limited.Message)
	var count int64
	require.NoError(t, env.db.Model(&model.User{}).Where("parent_id = ?", owner.Id).Count(&count).Error)
	require.EqualValues(t, 10, count)

	// 别的主用户不受影响。
	require.True(t, create(other, "o1").Success)
}

// 发布期间表结构还没有准备好：列表返回空，其余的子用户接口报错而不是假装成功。
func TestSubUserAPIBeforeColumnsExist(t *testing.T) {
	env := newConsoleEnv(t)
	dropSubUserColumns(t, env.db)
	require.NoError(t, env.db.Table("users").Create(map[string]interface{}{
		"id": 1, "username": "early", "password": "x", "display_name": "early", "role": common.RoleCommonUser,
		"status": common.UserStatusEnabled, "access_token": "access-early", "aff_code": "aff-early", "group": "Start",
	}).Error)
	client := env.withToken("Bearer access-early")

	listed := client.get("/api/sub-user/")
	require.True(t, listed.Success, listed.Raw)
	var page memberPage
	listed.decode(t, &page)
	require.Empty(t, page.List)
	require.NotNil(t, page.List)
	require.Equal(t, memberSummary{}, page.Summary)

	const notReady = "Team management is not available yet, please try again in a few minutes."
	for name, result := range map[string]apiResult{
		"创建": client.call("POST", "/api/sub-user/", map[string]string{"username": "m1", "password": consolePassword}),
		"详情": client.get("/api/sub-user/5"),
		"修改": client.call("PUT", "/api/sub-user/", `{"id":5,"display_name":"x"}`),
		"禁用": client.call("POST", "/api/sub-user/manage", `{"id":5,"action":"disable"}`),
		"删除": client.call("POST", "/api/sub-user/manage", `{"id":5,"action":"delete"}`),
		"划拨": client.call("POST", "/api/sub-user/quota", `{"id":5,"action":"allocate","quota":10}`),
		"回收": client.call("POST", "/api/sub-user/quota", `{"id":5,"action":"reclaim","quota":10}`),
		"流水": client.get("/api/sub-user/transfers"),
	} {
		require.False(t, result.Success, name)
		require.Equal(t, notReady, result.Message, name)
	}
	var count int64
	require.NoError(t, env.db.Table("users").Count(&count).Error)
	require.EqualValues(t, 1, count)
}

// 内部错误（这里是等级配置表读不了）只给笼统的提示，不把数据库的报错带给用户。
func TestSubUserAPIHidesInternalErrors(t *testing.T) {
	env := newConsoleEnv(t)
	owner := env.addUser("owner", common.RoleCommonUser)
	// 这个实例先确认过表结构就绪，之后等级配置表读不了了。
	require.True(t, env.as(owner).get("/api/sub-user/").Success)
	require.NoError(t, env.db.Migrator().DropTable(&model.GroupConfig{}))

	const generic = "The operation failed, please try again later."
	for name, result := range map[string]apiResult{
		"列表": env.as(owner).get("/api/sub-user/"),
		"创建": env.as(owner).call("POST", "/api/sub-user/", map[string]string{"username": "m1", "password": consolePassword}),
	} {
		require.Equal(t, http.StatusOK, result.Status, name)
		require.False(t, result.Success, name)
		require.Equal(t, generic, result.Message, name)
		require.NotContains(t, result.Raw, "group_configs", name)
	}
}

package router

import (
	"fmt"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/model"
	"github.com/stretchr/testify/require"
)

// 主用户查看子用户调用日志的测试。

type logRow struct {
	Id         int    `json:"id"`
	UserId     int    `json:"user_id"`
	Type       int    `json:"type"`
	Username   string `json:"username"`
	TokenName  string `json:"token_name"`
	ModelName  string `json:"model_name"`
	Quota      int    `json:"quota"`
	Content    string `json:"content"`
	Other      string `json:"other"`
	XRequestID string `json:"x_request_id"`
	Source     string `json:"source"`
	CreatedAt  int64  `json:"created_at"`
}

type logPage struct {
	List        []logRow `json:"list"`
	CurrentPage int      `json:"currentPage"`
	PageSize    int      `json:"pageSize"`
	Total       int64    `json:"total"`
}

func logQuotas(rows []logRow) []int {
	quotas := make([]int, 0, len(rows))
	for _, row := range rows {
		quotas = append(quotas, row.Quota)
	}
	return quotas
}

// subUserLogFixture 是日志测试共用的数据：两个主用户各自的子用户和一批日志。
// 每条日志的 quota 都不一样，测试里用 quota 认日志。
type subUserLogFixture struct {
	env                   *consoleEnv
	owner, other          model.User
	first, second, theirs memberView
	now                   int64
}

func newSubUserLogFixture(t *testing.T) *subUserLogFixture {
	t.Helper()
	env := newConsoleEnv(t, &model.Channel{})
	f := &subUserLogFixture{env: env, now: time.Now().Unix()}
	f.owner = env.addOwner("owner", 5)
	f.other = env.addOwner("other", 5)
	f.first = env.newMember(f.owner, "first")
	f.second = env.newMember(f.owner, "second")
	f.theirs = env.newMember(f.other, "theirs")
	// 创建子用户时写了几条操作日志，清掉，下面只留测试自己写的。
	require.NoError(t, env.db.Exec("DELETE FROM logs WHERE id > 0").Error)
	require.NoError(t, env.db.Create(&model.Channel{Id: 7, Name: "upstream", Type: common.ChannelTypeAnthropic, Status: common.ChannelStatusEnabled, Key: "k", Config: `{"provider":"anthropic"}`}).Error)

	const day = int64(24 * 3600)
	add := func(userId int, username string, logType int, quota int, age int64, mutate ...func(*model.Log)) {
		t.Helper()
		log := model.Log{UserId: userId, Username: username, Type: logType, Quota: quota, CreatedAt: f.now - age, Content: fmt.Sprintf("log-%d", quota)}
		for _, fn := range mutate {
			fn(&log)
		}
		require.NoError(t, env.db.Create(&log).Error)
	}
	model_ := func(name, token string) func(*model.Log) {
		return func(log *model.Log) { log.ModelName, log.TokenName = name, token }
	}
	// 按时间从旧到新写入：日志按时间筛选时靠的是 id 随时间递增。
	add(f.first.Id, "first", model.LogTypeConsume, 100, 40*day, model_("gpt-a", "k1"))
	add(f.first.Id, "first", model.LogTypeConsume, 200, 10*day, model_("gpt-a", "k1"))
	add(f.second.Id, "second", model.LogTypeConsume, 300, 9*day, model_("gpt-b", "k2"))
	add(f.theirs.Id, "theirs", model.LogTypeConsume, 999, 8*day, model_("gpt-a", "k1"))
	add(f.owner.Id, "owner", model.LogTypeConsume, 555, 7*day, model_("gpt-a", "k1"))
	add(f.first.Id, "first", model.LogTypeManage, 6, 6*day)
	add(f.first.Id, "first", model.LogTypeConsume, 50, 2*3600, model_("gpt-b", "k1"), func(log *model.Log) {
		log.ChannelId = 7
		log.XRequestID = "req-1"
		log.Other = `adminInfo:[7,8];usageDetails:{"input":1}`
	})
	add(f.second.Id, "second", model.LogTypeError, 8, 3600)
	add(f.first.Id, "first", model.LogTypeConsume, 25, 1800, model_("gpt-a", "k1"), func(log *model.Log) {
		log.XResponseID = "resp-9"
	})
	// 第二个子用户后来被删除了：历史日志仍然可以查。
	env.setUserColumns(f.second.Id, map[string]interface{}{"status": common.UserStatusDeleted, "username": "deleted_second"})
	return f
}

func (f *subUserLogFixture) logs(owner model.User, query string) logPage {
	f.env.t.Helper()
	result := f.env.as(owner).get("/api/sub-user/logs" + query)
	require.True(f.env.t, result.Success, result.Raw)
	var page logPage
	result.decode(f.env.t, &page)
	return page
}

func (f *subUserLogFixture) stat(owner model.User, query string) int64 {
	f.env.t.Helper()
	result := f.env.as(owner).get("/api/sub-user/logs/stat" + query)
	require.True(f.env.t, result.Success, result.Raw)
	var data struct {
		Quota int64 `json:"quota"`
	}
	result.decode(f.env.t, &data)
	return data.Quota
}

func TestSubUserLogsAPI(t *testing.T) {
	f := newSubUserLogFixture(t)
	const day = int64(24 * 3600)
	since := func(days int64) string { return fmt.Sprintf("start_timestamp=%d", f.now-days*day) }

	// 不带任何参数：全部子用户，最近 24 小时，新的在前。看不到自己的和别人的子用户的日志。
	page := f.logs(f.owner, "")
	require.Equal(t, []int{25, 8, 50}, logQuotas(page.List))
	require.EqualValues(t, 3, page.Total)
	require.Equal(t, 1, page.CurrentPage)
	require.Equal(t, 10, page.PageSize)

	// 给了时间范围：包括已删除子用户的日志。
	page = f.logs(f.owner, "?"+since(11))
	require.Equal(t, []int{25, 8, 50, 6, 300, 200}, logQuotas(page.List))
	require.EqualValues(t, 6, page.Total)
	require.Equal(t, "second", page.List[4].Username, "日志里是当时的用户名")
	require.Equal(t, f.second.Id, page.List[4].UserId)

	// 查全部子用户时时间范围最长 31 天；结束时间给得早就可以查更早的。
	tooLong := f.env.as(f.owner).get("/api/sub-user/logs?" + since(45))
	require.False(t, tooLong.Success)
	require.Equal(t, "The time range cannot exceed 31 days when viewing all members.", tooLong.Message)
	page = f.logs(f.owner, fmt.Sprintf("?%s&end_timestamp=%d", since(45), f.now-20*day))
	require.Equal(t, []int{100}, logQuotas(page.List))
	// 恰好 31 天可以，多一秒不行。
	page = f.logs(f.owner, fmt.Sprintf("?start_timestamp=%d&end_timestamp=%d", f.now-41*day, f.now-10*day))
	require.Equal(t, []int{200, 100}, logQuotas(page.List))
	oneSecondMore := f.env.as(f.owner).get(fmt.Sprintf("/api/sub-user/logs?start_timestamp=%d&end_timestamp=%d", f.now-41*day-1, f.now-10*day))
	require.False(t, oneSecondMore.Success)
	// 只给结束时间：往前 24 小时。
	page = f.logs(f.owner, fmt.Sprintf("?end_timestamp=%d", f.now-9*day+3600))
	require.Equal(t, []int{300}, logQuotas(page.List))

	// 查单个子用户：没有时间限制。
	page = f.logs(f.owner, fmt.Sprintf("?user_id=%d", f.first.Id))
	require.Equal(t, []int{25, 50, 6, 200, 100}, logQuotas(page.List))
	require.EqualValues(t, 5, page.Total)
	page = f.logs(f.owner, fmt.Sprintf("?user_id=%d", f.second.Id))
	require.Equal(t, []int{8, 300}, logQuotas(page.List), "已删除的子用户仍然可以查")

	// 筛选项与查自己的日志相同。
	require.Equal(t, []int{25, 50, 200, 100}, logQuotas(f.logs(f.owner, fmt.Sprintf("?user_id=%d&type=%d", f.first.Id, model.LogTypeConsume)).List))
	require.Equal(t, []int{6}, logQuotas(f.logs(f.owner, fmt.Sprintf("?%s&type=%d", since(11), model.LogTypeManage)).List))
	require.Equal(t, []int{50, 300}, logQuotas(f.logs(f.owner, "?"+since(11)+"&model_name=gpt-b").List))
	require.Equal(t, []int{300}, logQuotas(f.logs(f.owner, "?"+since(11)+"&token_name=k2").List))
	require.Equal(t, []int{50}, logQuotas(f.logs(f.owner, "?"+since(11)+"&x_request_id=req-1").List))
	require.Equal(t, []int{25}, logQuotas(f.logs(f.owner, "?"+since(11)+"&x_response_id=resp-9").List))
	require.Equal(t, []int{200}, logQuotas(f.logs(f.owner, fmt.Sprintf("?user_id=%d&%s&end_timestamp=%d", f.first.Id, since(11), f.now-9*day)).List))

	// 分页。
	page = f.logs(f.owner, "?"+since(11)+"&page=2&pagesize=2")
	require.Equal(t, []int{50, 6}, logQuotas(page.List))
	require.EqualValues(t, 6, page.Total)
	require.Equal(t, 2, page.CurrentPage)
	require.Equal(t, 100, f.logs(f.owner, "?pagesize=100000").PageSize)

	// 与查自己的日志一样：渠道链路被去掉，补上来源名。
	detail := f.logs(f.owner, "?x_request_id=req-1").List[0]
	require.NotContains(t, detail.Other, "adminInfo")
	require.Contains(t, detail.Other, "usageDetails")
	require.Equal(t, "anthropic", detail.Source)
	require.Equal(t, "gpt-b", detail.ModelName)
	require.Equal(t, "k1", detail.TokenName)
	require.Equal(t, "log-50", detail.Content)
	require.Equal(t, f.now-2*3600, detail.CreatedAt)

	// 另一个主用户只能看到自己的子用户的。
	require.Equal(t, []int{999}, logQuotas(f.logs(f.other, "?"+since(11)).List))
	// 没有子用户的主用户：空列表。
	loner := f.env.addUser("loner", common.RoleCommonUser)
	empty := f.logs(loner, "")
	require.Empty(t, empty.List)
	require.NotNil(t, empty.List)
	require.Zero(t, empty.Total)
}

// user_id 必须是自己名下的子用户。
func TestSubUserLogsOwnership(t *testing.T) {
	f := newSubUserLogFixture(t)
	for name, value := range map[string]string{
		"别人的子用户": fmt.Sprint(f.theirs.Id), "别的主用户": fmt.Sprint(f.other.Id), "自己": fmt.Sprint(f.owner.Id),
		"不存在的 id": "99999", "0": "0", "负数": "-1", "不是数字": "abc", "带空格": "1 OR 1=1",
	} {
		for _, path := range []string{"/api/sub-user/logs", "/api/sub-user/logs/stat"} {
			result := f.env.as(f.owner).call("GET", path+"?user_id="+url.QueryEscape(value), nil)
			require.Equal(t, http.StatusOK, result.Status, "%s %s", name, path)
			require.False(t, result.Success, "%s %s: %s", name, path, result.Raw)
			require.Equal(t, memberNotFound, result.Message, "%s %s", name, path)
			require.Empty(t, result.Data, "%s %s", name, path)
		}
	}

	// 子用户不能调用；没有登录是 401。
	member := f.env.reload(f.first.Id)
	for _, path := range []string{"/api/sub-user/logs", "/api/sub-user/logs/stat"} {
		require.Equal(t, http.StatusForbidden, f.env.as(member).get(path).Status, path)
		require.Equal(t, http.StatusUnauthorized, f.env.withToken("").get(path).Status, path)
	}
	// 子用户自己的日志接口照常，只有自己的。
	own := f.env.as(member).get("/api/log/self?page=1&pagesize=50")
	require.True(t, own.Success, own.Raw)
	var page logPage
	own.decode(t, &page)
	require.Equal(t, []int{25, 50, 6, 200, 100}, logQuotas(page.List))
}

// 消耗合计：只算消费日志，筛选条件与列表相同。
func TestSubUserLogsStatAPI(t *testing.T) {
	f := newSubUserLogFixture(t)
	const day = int64(24 * 3600)
	since := func(days int64) string { return fmt.Sprintf("start_timestamp=%d", f.now-days*day) }

	require.EqualValues(t, 50+25, f.stat(f.owner, ""), "默认是最近 24 小时，不含错误日志")
	require.EqualValues(t, 200+300+50+25, f.stat(f.owner, "?"+since(11)), "不含操作日志和错误日志")
	require.EqualValues(t, 100+200+50+25, f.stat(f.owner, fmt.Sprintf("?user_id=%d", f.first.Id)))
	require.EqualValues(t, 300, f.stat(f.owner, fmt.Sprintf("?user_id=%d", f.second.Id)))
	require.EqualValues(t, 100+200+25, f.stat(f.owner, fmt.Sprintf("?user_id=%d&model_name=gpt-a", f.first.Id)))
	require.EqualValues(t, 300, f.stat(f.owner, "?"+since(11)+"&token_name=k2"))
	// 日志类型这个筛选项对合计不起作用：合计总是消费日志的。
	require.EqualValues(t, 200+300+50+25, f.stat(f.owner, fmt.Sprintf("?%s&type=%d", since(11), model.LogTypeManage)))
	require.EqualValues(t, 999, f.stat(f.other, "?"+since(11)))

	tooLong := f.env.as(f.owner).get("/api/sub-user/logs/stat?" + since(45))
	require.False(t, tooLong.Success)
	require.Equal(t, "The time range cannot exceed 31 days when viewing all members.", tooLong.Message)
	loner := f.env.addUser("loner", common.RoleCommonUser)
	require.Zero(t, f.stat(loner, ""))
}

// 表结构还没有准备好（发布期间）：报错而不是返回别人的日志。
func TestSubUserLogsAPIBeforeColumnsExist(t *testing.T) {
	env := newConsoleEnv(t)
	dropSubUserColumns(t, env.db)
	require.NoError(t, env.db.Table("users").Create(map[string]interface{}{
		"id": 1, "username": "early", "password": "x", "display_name": "early", "role": common.RoleCommonUser,
		"status": common.UserStatusEnabled, "access_token": "access-early", "aff_code": "aff-early", "group": "Start",
	}).Error)
	require.NoError(t, env.db.Create(&model.Log{UserId: 2, Username: "someone", Type: model.LogTypeConsume, Quota: 77, CreatedAt: time.Now().Unix()}).Error)
	client := env.withToken("Bearer access-early")
	const notReady = "Team management is not available yet, please try again in a few minutes."
	for _, path := range []string{"/api/sub-user/logs", "/api/sub-user/logs/stat", "/api/sub-user/logs?user_id=2"} {
		result := client.get(path)
		require.False(t, result.Success, path)
		require.Equal(t, notReady, result.Message, path)
		require.NotContains(t, result.Raw, "someone", path)
	}
}

package model

import (
	"fmt"
	"testing"

	"github.com/songquanpeng/one-api/common"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// 主用户查看子用户日志的模型层测试。接口层的测试在 router/sub_user_log_test.go。

// useSeparateLogDB 把日志库换成另一个库（线上可以用 LOG_SQL_DSN 把日志单独放一个库）。
// 这个库里只有 logs 表，没有 users：子用户日志的查询如果去连 users 表，在这里会直接报错。
func useSeparateLogDB(t *testing.T) *gorm.DB {
	t.Helper()
	logDB, err := gorm.Open(sqlite.Open("file::memory:"), &gorm.Config{Logger: gormlogger.Default.LogMode(gormlogger.Silent)})
	require.NoError(t, err)
	sqlDB, err := logDB.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, logDB.AutoMigrate(&Log{}))
	old := LOG_DB
	LOG_DB = logDB
	t.Cleanup(func() {
		LOG_DB = old
		_ = sqlDB.Close()
	})
	return logDB
}

func logQuotasOf(logs []*Log) []int {
	quotas := make([]int, 0, len(logs))
	for _, log := range logs {
		quotas = append(quotas, log.Quota)
	}
	return quotas
}

// 日志库是单独的库时：先在主库取子用户的 id，再到日志库按 user_id 查，不连表。
func TestSubUserLogsWithSeparateLogDB(t *testing.T) {
	db := newSubUserTestDB(t)
	logDB := useSeparateLogDB(t)
	owner := addTestUser(t, db, 1, "owner")
	first := addTestUser(t, db, 2, "first", childOf(owner.Id))
	gone := addTestUser(t, db, 3, "gone", childOf(owner.Id), func(u *User) { u.Status = common.UserStatusDeleted })
	other := addTestUser(t, db, 10, "other")
	theirs := addTestUser(t, db, 11, "theirs", childOf(other.Id))
	require.NoError(t, logDB.Create(&[]Log{
		{UserId: first.Id, Username: "first", Type: LogTypeConsume, Quota: 100, CreatedAt: 1000, ModelName: "gpt-a"},
		{UserId: gone.Id, Username: "gone", Type: LogTypeConsume, Quota: 200, CreatedAt: 2000, ModelName: "gpt-b"},
		{UserId: theirs.Id, Username: "theirs", Type: LogTypeConsume, Quota: 999, CreatedAt: 3000, ModelName: "gpt-a"},
		{UserId: owner.Id, Username: "owner", Type: LogTypeConsume, Quota: 555, CreatedAt: 4000, ModelName: "gpt-a"},
		{UserId: first.Id, Username: "first", Type: LogTypeManage, Quota: 7, CreatedAt: 5000},
		{UserId: first.Id, Username: "first", Type: LogTypeConsume, Quota: 30, CreatedAt: 6000, ModelName: "gpt-a"},
	}).Error)

	// 全部子用户：包括已删除的（排在没有删除的后面），不包括主用户自己和别人的子用户。
	ids, err := SubUserIdsForLogs(owner.Id, 0)
	require.NoError(t, err)
	require.Equal(t, []int{first.Id, gone.Id}, ids)
	logs, total, err := GetSubUserLogsAndCount(ids, SubUserLogFilter{}, 1, 10)
	require.NoError(t, err)
	require.Equal(t, []int{30, 7, 200, 100}, logQuotasOf(logs))
	require.EqualValues(t, 4, total)
	quota, err := SumSubUserUsedQuota(ids, SubUserLogFilter{})
	require.NoError(t, err)
	require.EqualValues(t, 330, quota, "只算消费日志")
	// 合计忽略筛选条件里的日志类型，其余筛选项照常。
	quota, err = SumSubUserUsedQuota(ids, SubUserLogFilter{LogType: LogTypeManage, ModelName: "gpt-a"})
	require.NoError(t, err)
	require.EqualValues(t, 130, quota)

	// 指定一个子用户。
	ids, err = SubUserIdsForLogs(owner.Id, gone.Id)
	require.NoError(t, err)
	require.Equal(t, []int{gone.Id}, ids)
	logs, total, err = GetSubUserLogsAndCount(ids, SubUserLogFilter{}, 1, 10)
	require.NoError(t, err)
	require.Equal(t, []int{200}, logQuotasOf(logs))
	require.EqualValues(t, 1, total)

	// 筛选和分页。
	ids, err = SubUserIdsForLogs(owner.Id, 0)
	require.NoError(t, err)
	logs, total, err = GetSubUserLogsAndCount(ids, SubUserLogFilter{LogType: LogTypeConsume, StartTimestamp: 1500, EndTimestamp: 6000}, 1, 10)
	require.NoError(t, err)
	require.Equal(t, []int{30, 200}, logQuotasOf(logs))
	require.EqualValues(t, 2, total)
	logs, total, err = GetSubUserLogsAndCount(ids, SubUserLogFilter{}, 2, 3)
	require.NoError(t, err)
	require.Equal(t, []int{100}, logQuotasOf(logs))
	require.EqualValues(t, 4, total)
	logs, _, err = GetSubUserLogsAndCount(ids, SubUserLogFilter{}, 1, 3)
	require.NoError(t, err)
	require.Equal(t, []int{30, 7, 200}, logQuotasOf(logs))

	// 不是自己的子用户、主用户自己、不合法的主用户 id。
	for name, args := range map[string][2]int{
		"别人的子用户": {owner.Id, theirs.Id}, "另一个主用户": {owner.Id, other.Id}, "自己": {owner.Id, owner.Id},
		"不存在的用户": {owner.Id, 999}, "主用户 id 是 0": {0, first.Id}, "主用户 id 是负数": {-1, first.Id},
		"主用户 id 是 0、不指定子用户": {0, 0},
	} {
		_, err := SubUserIdsForLogs(args[0], args[1])
		require.ErrorIs(t, err, ErrSubUserNotFound, name)
	}
	// 子用户名下没有子用户。
	ids, err = SubUserIdsForLogs(first.Id, 0)
	require.NoError(t, err)
	require.Empty(t, ids)

	// 没有子用户时不去查日志库：空列表，合计为 0。
	logs, total, err = GetSubUserLogsAndCount(nil, SubUserLogFilter{}, 1, 10)
	require.NoError(t, err)
	require.NotNil(t, logs)
	require.Empty(t, logs)
	require.Zero(t, total)
	quota, err = SumSubUserUsedQuota(nil, SubUserLogFilter{})
	require.NoError(t, err)
	require.Zero(t, quota)
}

// 查全部子用户的日志时，最多带 subUserLogMemberLimit 个子用户：没有删除的优先，其次是最近删除的。
func TestSubUserIdsForLogsIsCapped(t *testing.T) {
	db := newSubUserTestDB(t)
	logDB := useSeparateLogDB(t)
	owner := addTestUser(t, db, 1, "owner")
	// 5 个一直在用的老成员（id 最小），之后反复创建、删除过很多成员。
	const veterans, churned = 5, subUserLogMemberLimit + 20
	members := make([]User, 0, veterans+churned)
	for i := 0; i < veterans+churned; i++ {
		id := 100 + i
		status := common.UserStatusDeleted
		if i < veterans {
			status = common.UserStatusEnabled
		}
		members = append(members, User{
			Id: id, Username: fmt.Sprintf("m%d", id), Status: status,
			AccessToken: fmt.Sprintf("at-m%d", id), ParentId: owner.Id,
		})
	}
	// SQLite 一条语句最多 999 个参数，分小批写入。
	require.NoError(t, db.Omit("aff_code").CreateInBatches(&members, 40).Error)
	// 其中一个老成员后来被禁用了：禁用的仍然算“没有删除”。
	require.NoError(t, db.Model(&User{}).Where("id = ?", 101).Update("status", common.UserStatusDisabled).Error)

	ids, err := SubUserIdsForLogs(owner.Id, 0)
	require.NoError(t, err)
	require.Len(t, ids, subUserLogMemberLimit)
	require.Equal(t, []int{104, 103, 102, 101, 100}, ids[:veterans], "还在用的成员排在最前面，不会被挤掉")
	newest := 100 + veterans + churned - 1
	require.Equal(t, newest, ids[veterans], "其次是最近删除的")
	require.Equal(t, newest-(subUserLogMemberLimit-veterans)+1, ids[len(ids)-1])
	require.NotContains(t, ids, 100+veterans, "最早删除的那些不在里面")
	// 没有进入“全部”的子用户，单独指定仍然查得到。
	single, err := SubUserIdsForLogs(owner.Id, 100+veterans)
	require.NoError(t, err)
	require.Equal(t, []int{100 + veterans}, single)

	// 带满上限个 id、所有筛选项都用上的查询在 SQLite 上也跑得通（参数个数不超过它的上限）。
	require.NoError(t, logDB.Create(&[]Log{
		{UserId: 100, Username: "m100", Type: LogTypeConsume, Quota: 11, CreatedAt: 1000, ModelName: "gpt-a", TokenName: "k", XRequestID: "r", XResponseID: "s"},
		{UserId: 100 + veterans, Username: "old", Type: LogTypeConsume, Quota: 99, CreatedAt: 1000, ModelName: "gpt-a", TokenName: "k", XRequestID: "r", XResponseID: "s"},
		{UserId: newest, Username: "new", Type: LogTypeConsume, Quota: 22, CreatedAt: 2000, ModelName: "gpt-a", TokenName: "k", XRequestID: "r", XResponseID: "s"},
	}).Error)
	filter := SubUserLogFilter{
		LogType: LogTypeConsume, StartTimestamp: 500, EndTimestamp: 2500,
		ModelName: "gpt-a", TokenName: "k", XRequestId: "r", XResponseId: "s",
	}
	logs, total, err := GetSubUserLogsAndCount(ids, filter, 1, 10)
	require.NoError(t, err)
	require.Equal(t, []int{22, 11}, logQuotasOf(logs))
	require.EqualValues(t, 2, total)
	quota, err := SumSubUserUsedQuota(ids, filter)
	require.NoError(t, err)
	require.EqualValues(t, 33, quota)
	require.LessOrEqual(t, subUserLogMemberLimit, 900, "再大的话在 SQLite 上会超过一条语句的参数上限")
	require.GreaterOrEqual(t, subUserLogMemberLimit, SubUserSeatsMax, "没有删除的子用户必须能全部带上")
}

// 表结构还没有准备好（发布期间）。
func TestSubUserIdsForLogsBeforeColumnsExist(t *testing.T) {
	db := newSubUserTestDB(t)
	dropSubUserColumns(t, db)
	_, err := SubUserIdsForLogs(1, 0)
	require.ErrorIs(t, err, ErrSubUserNotReady)
	_, err = SubUserIdsForLogs(1, 2)
	require.ErrorIs(t, err, ErrSubUserNotReady)
}

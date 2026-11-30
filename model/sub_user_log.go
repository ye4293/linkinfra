package model

import (
	"fmt"

	"github.com/songquanpeng/one-api/common"
	"gorm.io/gorm"
)

// 主用户查看子用户的调用日志。
//
// 日志库可以是单独的库（LOG_DB），不能和 users 连表：先在主库取子用户的 id，再按 user_id 查日志。
// 不改 logs 的表结构和索引；按单个子用户查时走的是 /api/log/self 用的同一个索引。

// subUserLogMemberLimit 是“全部子用户”的查询最多带多少个子用户。
//
// 这些 id 会作为 user_id IN (...) 的参数。SQLite 一条语句最多 999 个参数（PostgreSQL 和 MySQL 是 65535），
// 留出其余筛选条件用的几个，所以是 900。席位上限是 500，没有删除的子用户总能全部带上；
// 超出的只会是最早删除的那些，它们的日志仍然可以单独指定 user_id 来查。
const subUserLogMemberLimit = 900

// ErrSubUserLogRangeTooLong 表示查全部子用户的日志时时间范围超过了上限。
var ErrSubUserLogRangeTooLong = &SubUserError{"The time range cannot exceed 31 days when viewing all members."}

// SubUserIdsForLogs 返回日志查询要用的子用户 id。
//
// subUserId 不为 0 时，它必须是 parentId 名下的子用户，否则返回 ErrSubUserNotFound；
// 为 0 时返回名下全部子用户，最多 subUserLogMemberLimit 个：没有删除的在前，其次是最近删除的。
// 两种情况都包括已删除的子用户：主用户仍然可以查已删除成员的历史日志。
func SubUserIdsForLogs(parentId int, subUserId int) ([]int, error) {
	if !subUserSchemaReady() {
		return nil, ErrSubUserNotReady
	}
	if parentId <= 0 {
		// parent_id = 0 匹配的是全部主用户，绝不能让它成为条件。
		return nil, ErrSubUserNotFound
	}
	query := DB.Model(&User{}).Where("parent_id = ?", parentId)
	if subUserId != 0 {
		query = query.Where("id = ?", subUserId)
	}
	var ids []int
	// 先按“是否已删除”排，再按 id 从新到旧：截断时留下的是还在用的成员，而不是 id 最大的那些。
	// 长期在用的老成员 id 最小，只按 id 排的话，反复创建、删除过很多成员之后它们反而会被挤出去。
	// 排序表达式直接写进 SQL（状态值是代码里的常量）：GORM 的 Order 只认字符串和它自己的排序类型，
	// 传别的表达式类型会被直接忽略，不报错。
	order := fmt.Sprintf("CASE WHEN status = %d THEN 1 ELSE 0 END, id DESC", common.UserStatusDeleted)
	if err := query.Order(order).Limit(subUserLogMemberLimit).Pluck("id", &ids).Error; err != nil {
		return nil, err
	}
	if subUserId != 0 && len(ids) == 0 {
		return nil, ErrSubUserNotFound
	}
	return ids, nil
}

// SubUserLogFilter 是子用户日志的筛选条件，与用户查自己日志时的筛选项相同。零值表示不筛选。
type SubUserLogFilter struct {
	LogType        int
	StartTimestamp int64
	EndTimestamp   int64
	ModelName      string
	TokenName      string
	XRequestId     string
	XResponseId    string
}

func (filter SubUserLogFilter) apply(userIds []int) *gorm.DB {
	tx := LOG_DB.Model(&Log{}).Where("user_id IN ?", userIds)
	if filter.LogType != LogTypeUnknown {
		tx = tx.Where("type = ?", filter.LogType)
	}
	// 时间范围转 id 范围（二分查找主键）
	tx = applyLogIdRange(tx, filter.StartTimestamp, filter.EndTimestamp)
	if filter.ModelName != "" {
		tx = tx.Where("model_name = ?", filter.ModelName)
	}
	if filter.TokenName != "" {
		tx = tx.Where("token_name = ?", filter.TokenName)
	}
	if filter.XRequestId != "" {
		tx = tx.Where("x_request_id = ?", filter.XRequestId)
	}
	if filter.XResponseId != "" {
		tx = tx.Where("x_response_id = ?", filter.XResponseId)
	}
	return tx
}

// GetSubUserLogsAndCount 分页返回这些用户的日志，新的在前。返回的列与用户查自己的日志时相同。
func GetSubUserLogsAndCount(userIds []int, filter SubUserLogFilter, page int, pageSize int) ([]*Log, int64, error) {
	logs := make([]*Log, 0, pageSize)
	if len(userIds) == 0 {
		return logs, 0, nil
	}
	var total int64
	if err := filter.apply(userIds).Count(&total).Error; err != nil {
		return nil, 0, err
	}
	err := filter.apply(userIds).Select(userLogColumns).
		Order("id desc").Offset((page - 1) * pageSize).Limit(pageSize).Find(&logs).Error
	if err != nil {
		return nil, 0, err
	}
	return logs, total, nil
}

// SumSubUserUsedQuota 返回这些用户在同样筛选条件下消费的额度合计。只算消费日志，忽略筛选条件里的日志类型。
//
// 按 user_id 统计，不用现有的 SumUsedQuota：那个函数按用户名统计，而子用户删除后用户名会变。
func SumSubUserUsedQuota(userIds []int, filter SubUserLogFilter) (int64, error) {
	if len(userIds) == 0 {
		return 0, nil
	}
	filter.LogType = LogTypeConsume
	var quota int64
	err := filter.apply(userIds).Select("COALESCE(SUM(quota), 0)").Scan(&quota).Error
	return quota, err
}

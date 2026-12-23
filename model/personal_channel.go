package model

import (
	"errors"
	"reflect"

	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/helper"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ChannelSummary 用独立投影，避免把密钥、请求头、原始配置、上游地址和错误详情交给脚本。
// 不经过后台的列表读取流程，避免查询时触发多密钥修复或以密钥为条件搜索。
type ChannelSummary struct {
	Id                 int      `json:"id"`
	Type               int      `json:"type"`
	Status             int      `json:"status"`
	Name               string   `json:"name"`
	Group              string   `json:"group"`
	Models             string   `json:"models"`
	Weight             *uint    `json:"weight"`
	Priority           *int64   `json:"priority"`
	CreatedTime        int64    `json:"created_time"`
	TestTime           int64    `json:"test_time"`
	ResponseTime       int      `json:"response_time"`
	Balance            float64  `json:"balance"`
	BalanceUpdatedTime int64    `json:"balance_updated_time"`
	UsedQuota          int64    `json:"used_quota"`
	Discount           *float64 `json:"discount"`
}

// UpdateScopedChannel 只写经授权的列。并发修改时避免旧的凭据、余额和用量被部分更新覆盖。
func UpdateScopedChannel(before, next *Channel, fields map[string]any) error {
	var columns []string
	var keys, routing bool
	for field := range fields {
		switch field {
		case "id", "status_only":
			continue
		case "key_selection_mode", "batch_import_mode":
			if !before.MultiKeyInfo.IsMultiKey {
				return errors.New("not a multi-key channel")
			}
			keys = true
			continue
		case "key":
			keys = true
		case "models", "group", "priority":
			routing = true
		case "status", "config", "name", "model_mapping", "weight", "auto_disabled", "auto_enabled", "test_model", "discount":
		default:
			return errors.New("unsupported channel field")
		}
		columns = append(columns, field)
	}
	if keys && before.MultiKeyInfo.IsMultiKey {
		columns = append(columns, "multi_key_info")
	}
	if len(columns) == 0 {
		return errors.New("empty update")
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		var current Channel
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&current, before.Id).Error; err != nil {
			return err
		}
		if current.Config != before.Config || current.Key != before.Key || current.Type != before.Type || current.GetBaseURL() != before.GetBaseURL() {
			return errors.New("channel configuration changed")
		}
		if keys && !reflect.DeepEqual(current.MultiKeyInfo, before.MultiKeyInfo) {
			return errors.New("channel key state changed")
		}
		if err := tx.Model(&current).Select(columns).Updates(next).Error; err != nil {
			return err
		}
		if routing {
			if err := tx.Where("channel_id = ?", current.Id).Delete(&Ability{}).Error; err != nil {
				return err
			}
			return current.addAbilities(tx)
		}
		if _, ok := fields["status"]; ok {
			return tx.Model(&Ability{}).Where("channel_id = ?", current.Id).Update("enabled", next.Status == common.ChannelStatusEnabled).Error
		}
		return nil
	})
}

func GetChannelSummary(id int) (ChannelSummary, error) {
	var result ChannelSummary
	err := DB.Model(&Channel{}).Where("id = ?", id).Take(&result).Error
	return result, err
}

func ListChannelSummaries(keyword string, status, channelType *int, page, size int) ([]ChannelSummary, int64, map[int]int64, error) {
	base := DB.Model(&Channel{})
	if keyword != "" {
		base = base.Where("(id = ? OR "+likeClause("name")+")", helper.String2Int(keyword), likeContains(keyword))
	}
	if status != nil {
		base = base.Where("status = ?", *status)
	}
	var rows []struct {
		Type  int
		Count int64
	}
	if err := base.Session(&gorm.Session{}).Select("type, count(*) as count").Group("type").Scan(&rows).Error; err != nil {
		return nil, 0, nil, err
	}
	counts := make(map[int]int64)
	var total int64
	for _, row := range rows {
		counts[row.Type] = row.Count
		if channelType == nil || *channelType == row.Type {
			total += row.Count
		}
	}
	if channelType != nil {
		base = base.Where("type = ?", *channelType)
	}
	result := []ChannelSummary{}
	err := base.Order("id DESC").Offset((page - 1) * size).Limit(size).Find(&result).Error
	return result, total, counts, err
}

package model

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"

	"github.com/songquanpeng/one-api/common"
	"gorm.io/gorm"
)

var contextPricingMu sync.Mutex

type ContextPricingUpdate struct {
	ModelName string                 `json:"model_name" binding:"required"`
	Previous  *common.ContextPricing `json:"previous"`
	Pricing   *common.ContextPricing `json:"pricing"`
	Remove    bool                   `json:"remove"`
}

// 读取数据库最新规则，按模型合并。不同实例并发保存时拒绝覆盖新配置。
func UpdateModelContextPricing(change ContextPricingUpdate) (string, error) {
	name := change.ModelName
	if strings.TrimSpace(name) != name || name == "" || change.Remove == (change.Pricing != nil) {
		return "", fmt.Errorf("invalid model or pricing")
	}
	contextPricingMu.Lock()
	defer contextPricingMu.Unlock()
	var current Option
	err := DB.Where(&Option{Key: common.ContextPricingOption}).First(&current).Error
	fresh := errors.Is(err, gorm.ErrRecordNotFound)
	if err != nil && !fresh {
		return "", err
	}
	if fresh {
		current = Option{Key: common.ContextPricingOption, Value: common.DefaultContextPricing()}
	}
	prices, err := common.ParseContextPricing(current.Value)
	if err != nil {
		return "", err
	}
	previous, exists := prices[name]
	if exists != (change.Previous != nil) || (exists && !reflect.DeepEqual(previous, *change.Previous)) {
		return "", fmt.Errorf("pricing changed, refresh before saving")
	}
	if change.Remove {
		delete(prices, name)
	} else {
		prices[name] = *change.Pricing
	}
	raw, err := json.Marshal(prices)
	if err != nil {
		return "", err
	}
	value := string(raw)
	if _, err = common.ParseContextPricing(value); err != nil {
		return "", err
	}
	if fresh {
		err = DB.Create(&Option{Key: common.ContextPricingOption, Value: value}).Error
	} else if value != current.Value {
		result := DB.Model(&Option{}).Where(&current).Update("value", value)
		err = result.Error
		if err == nil && result.RowsAffected != 1 {
			return "", fmt.Errorf("pricing changed, refresh before saving")
		}
	}
	if err != nil {
		return "", err
	}
	return value, updateOptionMap(common.ContextPricingOption, value)
}

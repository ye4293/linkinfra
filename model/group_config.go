package model

import (
	"errors"
	"fmt"
	"sort"

	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/logger"
	"gorm.io/gorm"
)

// GroupConfig 分组等级配置表
type GroupConfig struct {
	ID          int     `json:"id" gorm:"primaryKey;autoIncrement"`
	GroupKey    string  `json:"group_key" gorm:"type:varchar(32);uniqueIndex;not null"` // 对应 GroupRatio 的 key
	DisplayName string  `json:"display_name" gorm:"type:varchar(64);not null"`          // 显示名称，如 "Start"
	Discount    float64 `json:"discount" gorm:"type:decimal(4,2);default:1.0"`          // 等级折扣倍率
	SortOrder   int     `json:"sort_order" gorm:"default:0"`                            // 显示排序
	Description string  `json:"description" gorm:"type:varchar(255)"`                   // 等级描述
	// CommissionRate 该等级的邀请返现比例，[0, 1]。默认 0 = 该等级不返现。
	// 取值时看的是「邀请人」自己的等级，而非被邀请人的。
	CommissionRate float64 `json:"commission_rate" gorm:"type:decimal(5,4);default:0"`
	// UpgradeThreshold 升到本等级所需的累计真实充值 quota（对应 users.topup_quota）。
	// 0 表示无门槛。等级判定取「满足门槛的最高等级」，并列时取 SortOrder 较小者。
	UpgradeThreshold int64 `json:"upgrade_threshold" gorm:"type:bigint;default:0"`
	// SubUserSeats 这个等级的账号默认有多少个子用户席位，0 表示没有。
	// 管理员给单个账号单独设置过席位时不看这里（见 EffectiveSubUserSeats）。
	SubUserSeats int `json:"sub_user_seats" gorm:"type:int;default:0;column:sub_user_seats"`
}

// groupConfigSeatsColumn 是等级配置里的席位列。创建和保存等级配置时都不带这一列，要改席位时单独写：
//   - 还没有更新的前端提交的内容里没有它，整个对象保存会把它清成 0；
//   - 发布期间如果有实例先于主节点（负责加列）启动，这一列还不存在，带上它整个保存会失败。
const groupConfigSeatsColumn = "sub_user_seats"

func GetAllGroupConfigs() (configs []GroupConfig, err error) {
	err = DB.Order("sort_order asc, id asc").Find(&configs).Error
	return configs, err
}

func GetGroupConfigByKey(key string) (*GroupConfig, error) {
	var config GroupConfig
	err := DB.Where("group_key = ?", key).First(&config).Error
	return &config, err
}

// CreateGroupConfig 创建等级配置。subUserSeats 为 nil 时不写席位（数据库默认 0）。
func CreateGroupConfig(config *GroupConfig, subUserSeats *int) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Omit(groupConfigSeatsColumn).Create(config).Error; err != nil {
			return err
		}
		return writeGroupConfigSeats(tx, config, subUserSeats)
	})
}

// UpdateGroupConfig 保存等级配置（席位以外的全部字段）。subUserSeats 为 nil 时不动席位。
func UpdateGroupConfig(config *GroupConfig, subUserSeats *int) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Omit(groupConfigSeatsColumn).Save(config).Error; err != nil {
			return err
		}
		return writeGroupConfigSeats(tx, config, subUserSeats)
	})
}

func writeGroupConfigSeats(tx *gorm.DB, config *GroupConfig, subUserSeats *int) error {
	if subUserSeats == nil {
		return nil
	}
	if err := tx.Model(&GroupConfig{}).Where("id = ?", config.ID).
		Update(groupConfigSeatsColumn, *subUserSeats).Error; err != nil {
		return err
	}
	config.SubUserSeats = *subUserSeats
	return nil
}

func DeleteGroupConfigByID(id int) error {
	return DB.Delete(&GroupConfig{}, id).Error
}

func GetGroupConfigByID(id int) (*GroupConfig, error) {
	var config GroupConfig
	err := DB.First(&config, id).Error
	return &config, err
}

// defaultUpgradeThresholds 各等级的默认升级门槛（单位 quota）。
// 仅供全新库使用，已有配置保持不变。
var defaultUpgradeThresholds = map[string]int64{
	"Start":      0,
	"Build":      50 * 500000,
	"Scale":      300 * 500000,
	"Enterprise": 1000 * 500000,
}

// defaultSubUserSeats 各等级默认的子用户席位数。全新的库在初始化等级配置时写入，
// 已有的库由 SeedSubUserSeatDefaults 按键名写入一次。之后以管理员在等级配置页填的为准。
var defaultSubUserSeats = map[string]int{
	"Start":      2,
	"Build":      3,
	"Scale":      6,
	"Enterprise": 10,
}

// migratedSubUserSeatsOptionKey options 表里的一次性迁移标记位。
const migratedSubUserSeatsOptionKey = "MigratedSubUserSeatsV1"

// SeedSubUserSeatDefaults 给已有的等级配置写入默认的子用户席位数，只做一次。
//
// group_configs.sub_user_seats 这一列是新加的，加列之后已有的等级全是 0（没有席位）。
// 这里按键名给四个等级写入默认值，只改还是 0 的行；键名对不上的等级保持 0，由管理员手动填。
//
// 幂等：靠 options 表的标记位保证只执行一次。标记写入之后，管理员把某个等级改回 0
// 不会在下次启动时又被写成默认值。
func SeedSubUserSeatDefaults(db *gorm.DB) error {
	var opt Option
	// 用结构体条件而非 Where("key = ?")，理由同 BackfillTopupQuota。
	err := db.Where(&Option{Key: migratedSubUserSeatsOptionKey}).First(&opt).Error
	if err == nil {
		return nil // 已迁移过
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}

	keys := make([]string, 0, len(defaultSubUserSeats))
	for key := range defaultSubUserSeats {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	var seeded, skipped []string
	err = db.Transaction(func(tx *gorm.DB) error {
		for _, key := range keys {
			result := tx.Model(&GroupConfig{}).
				Where("group_key = ? AND "+groupConfigSeatsColumn+" = ?", key, 0).
				Update(groupConfigSeatsColumn, defaultSubUserSeats[key])
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected > 0 {
				seeded = append(seeded, fmt.Sprintf("%s=%d", key, defaultSubUserSeats[key]))
			} else {
				skipped = append(skipped, key)
			}
		}
		return tx.Create(&Option{Key: migratedSubUserSeatsOptionKey, Value: "1"}).Error
	})
	if err != nil {
		return err
	}
	logger.SysLog(fmt.Sprintf(
		"seed sub-user seats done: set %v; left unchanged (no such tier, or already set) %v", seeded, skipped))
	return nil
}

// finishSubUserSchema 是子用户表结构迁移的最后两步，顺序不能反：先写入各等级的默认席位，再建余额流水表。
//
// 余额流水表是“子用户的表结构已经就绪”的最后一项（见 subUserSchemaReady）。它建在默认席位写入之后，
// 别的实例一旦看到就绪，读到的等级席位就已经是写好的默认值，不会读到加列之后、写入之前的那一批 0
// （后台的表单把它带回来保存，默认席位就没了）。
//
// 写默认席位失败只记 log 不阻止启动：席位保持 0（没有人能创建子用户），管理员可以在等级配置页手动填。
func finishSubUserSchema(db *gorm.DB) error {
	if err := SeedSubUserSeatDefaults(db); err != nil {
		logger.SysError("failed to seed sub-user seats: " + err.Error())
	}
	return db.AutoMigrate(&SubUserTransfer{})
}

// InitGroupConfigs 在表为空时，从现有 GroupRatio 初始化默认配置。
//
// 默认档位按门槛排序，其余 key 排在后面按字典序排列。
func InitGroupConfigs(db *gorm.DB) error {
	var count int64
	if err := db.Model(&GroupConfig{}).Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return nil
	}

	keys := make([]string, 0, len(common.GroupRatio))
	for key := range common.GroupRatio {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, aKnown := defaultUpgradeThresholds[keys[i]]
		b, bKnown := defaultUpgradeThresholds[keys[j]]
		if aKnown != bKnown {
			return aKnown
		}
		if aKnown && a != b {
			return a < b
		}
		return keys[i] < keys[j]
	})

	for order, key := range keys {
		config := GroupConfig{
			GroupKey:    key,
			DisplayName: key,
			Discount:    common.GroupRatio[key],
			SortOrder:   order,
			// CommissionRate 保持零值：返现默认全局关闭，由管理员在后台逐级开启
			UpgradeThreshold: defaultUpgradeThresholds[key],
			// 不在默认四档里的 key 取到零值，没有席位。
			SubUserSeats: defaultSubUserSeats[key],
		}
		if err := db.Create(&config).Error; err != nil {
			return err
		}
	}
	return nil
}

// GetGroupConfigsByThresholdDesc 按升级门槛降序返回全部分组配置。
// 门槛并列时按 sort_order 升序，即并列时较低等级排在前面——
// 等级判定取第一个满足门槛的分组，这个顺序保证运营新增分组时
// 若忘记设门槛（默认 0），用户会落到入门档而不是被拉到新分组。
//
// 只读出判定等级要用的两列：分组的 key 和升级门槛，返回的配置里其他字段都是零值。
// 不读整行的原因见 RecalcUserLevel。
func GetGroupConfigsByThresholdDesc() (configs []GroupConfig, err error) {
	err = DB.Select("group_key", "upgrade_threshold").Order("upgrade_threshold desc, sort_order asc, id asc").Find(&configs).Error
	return configs, err
}

// GetGroupConfigByKeyTx 在给定事务内按 key 查询分组配置。
// 返现发放必须与充值入账同事务，因此不能复用走全局 DB 的 GetGroupConfigByKey。
func GetGroupConfigByKeyTx(tx *gorm.DB, key string) (*GroupConfig, error) {
	var config GroupConfig
	err := tx.Where("group_key = ?", key).First(&config).Error
	return &config, err
}

// GetDefaultGroup 返回当前配置的入门档；空表或查询失败时回退到 Start。
func GetDefaultGroup() string {
	return getDefaultGroupTx(DB)
}

func getDefaultGroupTx(tx *gorm.DB) string {
	if tx == nil {
		return "Start"
	}
	var entry GroupConfig
	// NewDB 清除创建语句的条件，但保留连接和事务。嵌套事务的保存点
	// 让 PostgreSQL 查询失败后仍可创建用户，避免整个创建事务被标记为失败。
	err := tx.Session(&gorm.Session{NewDB: true}).Transaction(func(query *gorm.DB) error {
		return query.Order("upgrade_threshold asc, sort_order asc, id asc").Limit(1).Find(&entry).Error
	})
	if err != nil || entry.GroupKey == "" {
		return "Start"
	}
	return entry.GroupKey
}

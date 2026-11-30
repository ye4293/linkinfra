package model

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/logger"
	"gorm.io/gorm"
)

// 子用户：users.parent_id 指向所属的主用户，0 表示这个账号本身是主用户。
// 子用户是普通的一行用户，有自己的登录、令牌、余额和日志；
// 等级分组和渠道折扣取主用户的（读取时取，不复制），主用户不可用时子用户也不可用。
// 设计见 docs/plans/2026-11-30-sub-user-management.md。

const (
	// SubUserSeatsFollowTier 是 users.sub_user_seats 的默认值：管理员没有给这个账号单独设置席位，
	// 席位数按账号所在等级的配置（group_configs.sub_user_seats）取。
	SubUserSeatsFollowTier = -1
	// SubUserSeatsMax 是席位数的上限，等级配置和单个账号的设置都不能超过它。
	SubUserSeatsMax = 500
)

// ErrSubUserNotReady 表示 users 表还没有子用户用的两列（见 subUserSchemaReady）。
var ErrSubUserNotReady = errors.New("sub-user management is not available yet, please try again in a few minutes")

// subUserSchemaProbeInterval 是确认“列还不存在”之后，隔多久再查一次。
var subUserSchemaProbeInterval = 5 * time.Second

var (
	// subUserSchemaReadyFor 记下已经确认过有这两列的数据库连接。按连接记而不是记一个布尔值：
	// 测试会把全局 DB 换成别的库，换过之后要重新确认。
	subUserSchemaReadyFor atomic.Pointer[gorm.DB]
	subUserSchemaMu       sync.Mutex
	subUserSchemaProbedDB *gorm.DB
	subUserSchemaProbedAt time.Time
)

// subUserSchemaReady 报告 users 表是否已经有 parent_id 和 sub_user_seats 两列。
//
// 这两列由主节点的 AutoMigrate 创建。发布期间可能有新版本的实例先于主节点启动，
// 这时列还不存在：点名这两列的查询会报错，库里也不可能有子用户。
// 所以按 parent_id 查子用户的地方先问这里，没准备好时直接跳过。
//
// 确认存在之后不再查询；不存在时最多每 subUserSchemaProbeInterval 查一次。
// 不要在事务里调用：查询用的是全局连接，连接池只有一个连接时（SQLite）会和事务互相等待。
func subUserSchemaReady() bool {
	db := DB
	if db == nil {
		return false
	}
	if subUserSchemaReadyFor.Load() == db {
		return true
	}
	subUserSchemaMu.Lock()
	defer subUserSchemaMu.Unlock()
	if subUserSchemaReadyFor.Load() == db {
		return true
	}
	now := time.Now()
	if subUserSchemaProbedDB == db && now.Sub(subUserSchemaProbedAt) < subUserSchemaProbeInterval {
		return false
	}
	subUserSchemaProbedDB, subUserSchemaProbedAt = db, now
	migrator := db.Migrator()
	if migrator.HasColumn(&User{}, "parent_id") && migrator.HasColumn(&User{}, "sub_user_seats") {
		subUserSchemaReadyFor.Store(db)
		return true
	}
	return false
}

// IsAccountUsable 判断账号现在能不能用：自己是启用状态；子用户还要求主用户也是启用状态。
// user 必须是从库里读出来的（要用到 Status 和 ParentId）。
//
// 主用户被禁用、被删除时，名下的子用户全部不可用；主用户恢复后子用户随之恢复，
// 子用户自己的状态不动。
func IsAccountUsable(user *User) (bool, error) {
	if user == nil || user.Status != common.UserStatusEnabled {
		return false, nil
	}
	if user.ParentId == 0 {
		return true, nil
	}
	var parent User
	if err := DB.Select("status").Where("id = ?", user.ParentId).Limit(1).Find(&parent).Error; err != nil {
		return false, err
	}
	// 主用户的行不存在时 Status 是零值，同样不可用。
	return parent.Status == common.UserStatusEnabled, nil
}

// billingOwner 返回计价时要看的那个账号：子用户看主用户，主用户看自己。
//
// 读整行而不是点名几列：要用到 parent_id，而这一列在发布期间可能还不存在，
// SELECT * 不依赖它（这时读到的 ParentId 是 0，按主用户处理）。
// 用户不存在时返回一个零值的 User，不报错，与原来按列读取时的行为一致。
func billingOwner(userId int) (*User, error) {
	var user User
	if err := DB.Where("id = ?", userId).Limit(1).Find(&user).Error; err != nil {
		return nil, err
	}
	if user.ParentId <= 0 {
		return &user, nil
	}
	var parent User
	if err := DB.Where("id = ?", user.ParentId).Limit(1).Find(&parent).Error; err != nil {
		return nil, err
	}
	if parent.Id == 0 {
		// 主用户的行不在了（只可能来自直接改库）。这个子用户已经不可用，这里退回它自己的值。
		return &user, nil
	}
	return &parent, nil
}

// subUserIds 返回主用户名下全部子用户的 id，包括已禁用和已删除的。出错时记日志并返回空。
func subUserIds(parentId int) []int {
	if parentId <= 0 || !subUserSchemaReady() {
		return nil
	}
	var ids []int
	if err := DB.Model(&User{}).Where("parent_id = ?", parentId).Pluck("id", &ids).Error; err != nil {
		logger.SysError(fmt.Sprintf("failed to list sub-users of user %d: %s", parentId, err.Error()))
		return nil
	}
	return ids
}

// syncSubUserGroupColumn 把主用户的新分组写到子用户自己的行上。
//
// 计价不看这一列（见 billingOwner），写它是为了管理后台的用户列表显示正确，
// 以及回滚到不认识子用户的旧版本时，子用户按主用户当时的等级计价。失败只记日志。
func syncSubUserGroupColumn(parentId int, group string) {
	if parentId <= 0 || group == "" || !subUserSchemaReady() {
		return
	}
	if err := DB.Model(&User{}).Where("parent_id = ?", parentId).Update("group", group).Error; err != nil {
		logger.SysError(fmt.Sprintf("failed to sync group of sub-users of user %d: %s", parentId, err.Error()))
	}
}

// clampSubUserSeats 把席位数限制在 0 到 SubUserSeatsMax 之间。
func clampSubUserSeats(seats int) int {
	if seats < 0 {
		return 0
	}
	if seats > SubUserSeatsMax {
		return SubUserSeatsMax
	}
	return seats
}

// EffectiveSubUserSeats 返回账号当前生效的席位数：最多可以同时拥有多少个子用户。
//
// 管理员给这个账号单独设置过（sub_user_seats >= 0）就用设置的值，否则按账号所在等级的配置取；
// 分组不在等级配置里时为 0。子用户不能再有子用户，总是 0。
func EffectiveSubUserSeats(user *User) (int, error) {
	return effectiveSubUserSeats(DB, user)
}

func effectiveSubUserSeats(tx *gorm.DB, user *User) (int, error) {
	if user == nil || user.ParentId != 0 {
		return 0, nil
	}
	if user.SubUserSeats >= 0 {
		return clampSubUserSeats(user.SubUserSeats), nil
	}
	var config GroupConfig
	if err := tx.Where("group_key = ?", user.Group).Limit(1).Find(&config).Error; err != nil {
		return 0, err
	}
	// 分组不在等级配置里时 config 是零值，席位为 0。
	return clampSubUserSeats(config.SubUserSeats), nil
}

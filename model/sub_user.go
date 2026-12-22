package model

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/helper"
	"github.com/songquanpeng/one-api/common/logger"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	gormlogger "gorm.io/gorm/logger"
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

// SubUserError 是可以直接把信息给用户看的错误：提交的内容不合规范、席位已满、找不到成员等。
// 其余的错误（数据库出错等）由接口层记日志，只给用户一个笼统的提示。
type SubUserError struct{ message string }

func (e *SubUserError) Error() string { return e.message }

func newSubUserError(format string, args ...interface{}) *SubUserError {
	return &SubUserError{message: fmt.Sprintf(format, args...)}
}

var (
	// ErrSubUserNotReady 表示 users 表还没有子用户用的两列（见 subUserSchemaReady）。
	ErrSubUserNotReady = &SubUserError{"Team management is not available yet, please try again in a few minutes."}
	// ErrSubUserNotFound 表示要操作的 id 不是当前主用户名下没有删除的子用户。
	// 不区分“不存在”和“是别人的”，免得被用来探测别人的账号。
	ErrSubUserNotFound = &SubUserError{"Member not found."}
	// ErrSubUserNoSeats 表示这个账号没有席位（等级没有席位，或者管理员把它设成了 0）。
	ErrSubUserNoSeats = &SubUserError{"Your account has no seats for members."}
	// ErrSubUserSeatsFull 表示席位已经用完。
	ErrSubUserSeatsFull = &SubUserError{"All seats are in use."}
	// ErrSubUserUsernameTaken 表示用户名已经被占用（用户名在全站唯一）。
	ErrSubUserUsernameTaken = &SubUserError{"This username is already taken."}
	// ErrSubUserOwnerUnavailable 表示发起操作的账号不能管理子用户：它本身是子用户，或者不是启用状态。
	ErrSubUserOwnerUnavailable = &SubUserError{"This account cannot manage members."}
	// ErrSubUserCreateTooFrequent 表示这个主用户最近创建的子用户太多（见 subUserCreateLimit）。
	ErrSubUserCreateTooFrequent = &SubUserError{"Too many members were created recently, please try again later."}
	// ErrUserHasSubUsers 表示要删除的账号名下还有没有删除的子用户。
	ErrUserHasSubUsers = &SubUserError{"This account still has team members. Remove the members first."}
	// ErrTeamAccountsBatchDelete 表示批量删除的账号里有子用户，或者有名下有过子用户的主用户。
	// 批量删除是把行从库里删掉：子用户的余额没有地方可退，主用户的行没了之后名下的子用户也没有人管。
	ErrTeamAccountsBatchDelete = &SubUserError{"Team member accounts, and accounts that have team members, cannot be deleted in batch. Delete them one by one."}
	// ErrSubUserCannotBeAdmin 表示试图把子用户提升为管理员。
	ErrSubUserCannotBeAdmin = &SubUserError{"Team member accounts cannot be administrators."}
	// ErrSubUserInheritsBilling 表示试图单独修改子用户的等级分组或渠道折扣：这两项跟随主用户。
	ErrSubUserInheritsBilling = &SubUserError{"The tier and channel discounts of a team member follow the owner account and cannot be changed here."}
	// ErrSubUserHasNoSeats 表示试图给子用户设置席位：子用户不能再有子用户。
	ErrSubUserHasNoSeats = &SubUserError{"Team member accounts cannot have seats."}
	// ErrSubUserRemoved 表示这个子用户已经被删除。删除不能撤销：登录信息已经清掉，余额已经归到主用户，
	// 管理员的接口也不能再改它（否则可以把它的状态改回启用）。
	ErrSubUserRemoved = &SubUserError{"This team member has been removed and can no longer be changed."}
	// ErrSubUserChangedSinceLoaded 表示管理员保存子用户时带回来的状态或 access token 与库里的不一样。
	// 这两项不通过管理员的保存接口改（状态用启用和禁用，access token 只在重置密码时换）。后台的表单会把
	// 读到的整个对象带回来：表单打开之后主用户禁用了这个成员、重置了它的密码，带回来的就是旧值，
	// 照着写会把主用户做的事撤销掉。
	ErrSubUserChangedSinceLoaded = &SubUserError{"This team member was changed after this page was loaded. Reload the page and try again."}
)

// SubUserSchemaProbeInterval 是确认“表结构还没有就绪”之后，隔多久再查一次。
// 是变量而不是常量：测试里要调它来模拟“这个实例还不知道主节点已经完成迁移”的那几秒。
var SubUserSchemaProbeInterval = 5 * time.Second

// subUserSchemaRetryAfterError 是探测的查询出错（不知道有没有就绪）之后，隔多久再查一次。
// 是变量而不是常量：测试里要把它调成 0。
var subUserSchemaRetryAfterError = time.Second

var (
	// subUserSchemaReadyFor 记下已经确认过有这两列的数据库连接。按连接记而不是记一个布尔值：
	// 测试会把全局 DB 换成别的库，换过之后要重新确认。
	subUserSchemaReadyFor atomic.Pointer[gorm.DB]
	subUserSchemaMu       sync.Mutex
	// 下面几项由 subUserSchemaMu 保护，说的都是 subUserSchemaProbedDB 这一个连接。
	subUserSchemaProbedDB *gorm.DB
	// subUserSchemaProbedAt 是上一次得出“还没有就绪”的时间。
	subUserSchemaProbedAt time.Time
	// subUserSchemaSeenMissing 表示数据库曾经明确回答过“还没有就绪”。
	subUserSchemaSeenMissing bool
	// subUserSchemaErroredAt 是上一次探测出错、并且按“已经就绪”处理的时间。
	subUserSchemaErroredAt time.Time
)

// subUserSchemaReady 报告子用户用到的表结构是否已经全部就绪：users 的 parent_id 和 sub_user_seats 两列、
// group_configs 的 sub_user_seats 一列，以及 sub_user_transfers 表。
//
// 它们由主节点的 AutoMigrate 创建。发布期间可能有新版本的实例先于主节点启动，
// 这时它们还不存在：点名这些列的查询会报错，库里也不可能有子用户。
// 所以按 parent_id 查子用户的地方先问这里，没准备好时直接跳过；子用户的接口这时返回“还不可用”。
//
// 确认存在之后不再查询；不存在时最多每 SubUserSchemaProbeInterval 查一次。
// 不要在事务里调用：查询用的是全局连接，连接池只有一个连接时（SQLite）会和事务互相等待。
//
// “还没有就绪”只在数据库明确这样回答时才成立（见 probeSubUserSchema）。探测的查询因为别的原因失败
// （连接断了、超时）时不知道答案：
//   - 之前明确查到过没有就绪：维持这个结论，过一个间隔再查；
//   - 这个进程还没有得到过明确的答案：按已经就绪处理，不记住，很快再查。
//
// 后一种是有意的选择。功能上线之后表结构一直都在，这时猜“没有就绪”是错的，而且错得没有声音：
// 所有“没有就绪”的分支都假定库里没有子用户，于是主用户已被禁用的子用户照常可用、子用户不按主用户的
// 折扣计价（结果还会进缓存）、退款不从子用户扣回、删除子用户不退余额。
//
// 猜“已经就绪”而实际没有时（只可能是发布期间、新版本的实例先于主节点启动，而且它的第一次探测就出了错）：
//   - 点名新列的查询会报“没有这一列”。大多数地方就是这次请求失败，下一次探测纠正；
//   - 每个 API 请求都要跑的三条读用户的查询不能这样：其中计价那一条出错时折扣按 1.0 算，按邀请码找邀请人
//     那一条出错时被当成没有邀请人，都没有声音。它们拿到“没有这一列”时自己纠正（见 readRelayUser）；
//   - 读整行的查询不报错，读出来的是零值。所以把席位返回给后台表单的地方（等级配置的读取接口）
//     只认确认过的就绪（SubUserSchemaConfirmed），不认猜的。
func subUserSchemaReady() bool {
	ready, _ := subUserSchemaState()
	return ready
}

// subUserSchemaState 是 subUserSchemaReady 的实现，另外说明这个结论是不是确认过的：
// confirmed 只在数据库明确回答过“都在”时为 true；ready 为 true 而 confirmed 为 false 是探测出了错、猜的。
func subUserSchemaState() (ready bool, confirmed bool) {
	db := DB
	if db == nil {
		return false, false
	}
	if subUserSchemaReadyFor.Load() == db {
		return true, true
	}
	subUserSchemaMu.Lock()
	defer subUserSchemaMu.Unlock()
	if subUserSchemaReadyFor.Load() == db {
		return true, true
	}
	now := time.Now()
	if subUserSchemaProbedDB != db {
		// 换了连接（只在测试里发生）：之前的结论属于另一个库。
		subUserSchemaProbedDB = db
		subUserSchemaProbedAt, subUserSchemaErroredAt, subUserSchemaSeenMissing = time.Time{}, time.Time{}, false
	}
	if subUserSchemaSeenMissing && now.Sub(subUserSchemaProbedAt) < SubUserSchemaProbeInterval {
		return false, false
	}
	if !subUserSchemaSeenMissing && !subUserSchemaErroredAt.IsZero() && now.Sub(subUserSchemaErroredAt) < subUserSchemaRetryAfterError {
		return true, false
	}
	probed, err := probeSubUserSchema(db)
	// 间隔从探测返回的时候算起，不从它开始的时候：数据库没有响应时探测本身就可能比间隔还久，
	// 按开始的时间记的话，排在这把锁后面的每一个调用都会再探测一次、再等一次。
	now = time.Now()
	switch {
	case err != nil && subUserSchemaSeenMissing:
		subUserSchemaProbedAt = now
		logger.SysError("failed to probe the sub-user schema, still treating it as not ready: " + err.Error())
		return false, false
	case err != nil:
		subUserSchemaErroredAt = now
		logger.SysError("failed to probe the sub-user schema, treating it as ready until the next probe: " + err.Error())
		return true, false
	case !probed:
		subUserSchemaSeenMissing, subUserSchemaProbedAt = true, now
		return false, false
	default:
		subUserSchemaReadyFor.Store(db)
		return true, true
	}
}

// noteSubUserSchemaMissing 在一条点名新列的查询得到“没有这一列”之后调用：这是数据库明确的回答，
// 与探测得出“还没有就绪”等价，记下来，之后按没有就绪处理，过一个间隔再探测。
// 已经确认过就绪的不动：列不会凭空消失，那种情况让错误照常报出去。
func noteSubUserSchemaMissing(db *gorm.DB) {
	if db == nil {
		return
	}
	subUserSchemaMu.Lock()
	defer subUserSchemaMu.Unlock()
	if subUserSchemaReadyFor.Load() == db {
		return
	}
	if subUserSchemaProbedDB != db {
		subUserSchemaProbedDB = db
		subUserSchemaErroredAt = time.Time{}
	}
	subUserSchemaSeenMissing, subUserSchemaProbedAt = true, time.Now()
}

// probeSubUserSchema 查子用户用到的表结构是不是都在：每一处读一行，点名要确认的列。
// 数据库明确回答“没有这一列”或“没有这张表”时返回 (false, nil)；查询因为别的原因失败时返回 err。
//
// 不用 Migrator().HasColumn / HasTable：它们把查询的错误丢掉、直接返回 false，
// 一次连接失败就会被当成“还没有就绪”。
func probeSubUserSchema(db *gorm.DB) (ready bool, err error) {
	// 没有就绪时这几条查询每隔几秒失败一次，是预期之中的，不让 GORM 把它们当成错误打出来。
	quiet := db.Session(&gorm.Session{NewDB: true, Logger: gormlogger.Discard})
	checks := []func() error{
		func() error {
			var users []User
			return quiet.Select("parent_id", "sub_user_seats").Limit(1).Find(&users).Error
		},
		func() error {
			var configs []GroupConfig
			return quiet.Select(groupConfigSeatsColumn).Limit(1).Find(&configs).Error
		},
		func() error {
			var transfers []SubUserTransfer
			return quiet.Select("id").Limit(1).Find(&transfers).Error
		},
	}
	for _, check := range checks {
		if err := check(); err != nil {
			if isMissingSchemaError(err) {
				return false, nil
			}
			return false, err
		}
	}
	return true, nil
}

// isMissingSchemaError 判断数据库的报错是不是“没有这一列”或“没有这张表”。
//
// 按报错的文本判断，理由同 isDuplicateKeyError。PostgreSQL 的文字会随服务端的语言设置变，
// 认的是报错里带的 SQLSTATE；MySQL 认的是错误号。
func isMissingSchemaError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, marker := range []string{
		"sqlstate 42703", // postgres：undefined_column
		"sqlstate 42p01", // postgres：undefined_table
		"no such column", // sqlite
		"no such table",  // sqlite
		"error 1054 (",   // mysql：Unknown column
		"error 1054:",    // mysql，旧版本驱动的写法
		"error 1146 (",   // mysql：Table doesn't exist
		"error 1146:",
	} {
		if strings.Contains(msg, marker) {
			return true
		}
	}
	return false
}

// SubUserSchemaReady 报告子用户用到的表结构是否已经全部就绪（见 subUserSchemaReady）。
func SubUserSchemaReady() bool {
	return subUserSchemaReady()
}

// SubUserSchemaConfirmed 只在数据库明确回答过“表结构都在”时返回 true；探测出了错、按已经就绪处理的
// 那一小段时间里返回 false。
//
// 把读整行得到的新列的值返回给后台表单的地方用它：列还不存在时读整行不报错，读出来的是零值 0，
// 表单把它带回来保存，就会把迁移之后的真实值盖成 0。这种地方宁可暂时不返回这个字段。
func SubUserSchemaConfirmed() bool {
	_, confirmed := subUserSchemaState()
	return confirmed
}

// userRead 是“把用户读出来返回给接口”的一次读取对表结构的判断：读之前问一次（beginUserRead），
// 不取哪些列（omits）和读完补什么默认值（fill）都按这一次的答案来。
//
// 两处各问各的话，两次之间表结构可能正好就绪（主节点刚迁移完，这个实例的探测间隔正好到期）：
// 读的时候没有取 sub_user_seats，读完又不补默认值，返回的就是 Go 的零值 0。0 的含义是“管理员把这个账号的
// 席位设成了 0”，后台的用户表单把读到的整个对象带回来保存，这个账号的席位就真的被写成 0。
//
// 只用在不在事务里的读取上（见 subUserSchemaReady 关于事务的说明）。
type userRead struct{ schemaReady bool }

func beginUserRead() userRead {
	return userRead{schemaReady: subUserSchemaReady()}
}

// omits 是这次读取不取的列。密码不出库。parent_id 和 sub_user_seats 在发布期间可能还不存在，
// 而 Omit 会让 GORM 把其余的列逐个点名，点到不存在的列整条查询就报错，所以这时一并不取。
func (r userRead) omits() []string {
	if r.schemaReady {
		return []string{"password"}
	}
	return []string{"password", "parent_id", "sub_user_seats"}
}

// fill 在表结构还没有就绪时，把读出来的用户的席位设置标成“按等级”（-1），也就是加列之后这一列的默认值。
func (r userRead) fill(users ...*User) {
	if r.schemaReady {
		return
	}
	for _, user := range users {
		if user != nil {
			user.SubUserSeats = SubUserSeatsFollowTier
		}
	}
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

// readRelayUser 执行一条“每个 API 请求都要读的用户查询”：点名调用方要用的几列（columns），
// 表结构就绪之后再加上 parent_id。find 在给它的查询上加条件、执行，并返回错误；它可能被调用两次（见下），
// 每次都要从头填结果。注册时按邀请码找邀请人的查询也用它（出错会被当成没有邀请人）。
//
// 这些查询必须点名要读的列，不能读整行（SELECT *）。后端开着预编译语句，而 PostgreSQL 上
// 表加了列之后，已经预编译的 SELECT * 再执行会报 "cached plan must not change result type"
// （这条语句的结果多了一列），直到重新预编译。滚动发布时一直在运行的实例上，每条这样的语句
// 都会失败，至少一次：鉴权那一条让一个 API 请求返回 500；计价那一条更糟，读取失败时折扣按 1.0 算
// （见 ResolveBillingTagDiscount），那个请求会按没有折扣的价格扣费，而且没有任何报错。
// 点名的列不受加列影响。SQLite 没有这个现象，在它上面的测试只能检查发出去的 SQL
// （TestRelayUserQueriesNameTheirColumns）；真实的 PostgreSQL 上的行为见
// TestPGRelayUserQueriesSurviveAddColumn 和 scripts/sub-user-e2e/scenario_pg_rolling.py。
//
// parent_id 在发布期间可能还不存在（见 subUserSchemaReady），没有就绪时不读它：读到的 ParentId
// 是 0，按主用户处理，这时库里也不可能有子用户。就绪前后是两条不同的语句，带 parent_id 的那一条
// 只会在这一列存在之后才被预编译。
//
// “已经就绪”是猜的（探测出了错，见 subUserSchemaReady）而这一列实际还不存在时，带 parent_id 的那一条
// 会得到“没有这一列”。这是数据库明确的回答：记下来（noteSubUserSchemaMissing），不带这一列再查一次。
// 不这样做的话，这次读取以出错告终，而调用方对出错的处理是没有声音的（折扣按 1.0 算、当成没有邀请人）。
func readRelayUser(columns []string, find func(query *gorm.DB) error) error {
	db := DB
	ready, confirmed := subUserSchemaState()
	if !ready {
		return find(db.Select(columns))
	}
	err := find(db.Select(append(append(make([]string, 0, len(columns)+1), columns...), "parent_id")))
	if err != nil && !confirmed && isMissingSchemaError(err) {
		noteSubUserSchemaMissing(db)
		return find(db.Select(columns))
	}
	return err
}

// billingOwner 返回计价时要看的那个账号：子用户看主用户，主用户看自己。
// 只读计价用到的几列（id、等级分组、渠道折扣），理由见 readRelayUser。
// 用户不存在时返回一个零值的 User，不报错，与原来按列读取时的行为一致。
func billingOwner(userId int) (*User, error) {
	var user User
	err := readRelayUser([]string{"id", "group", "channel_ratios"}, func(query *gorm.DB) error {
		user = User{}
		return query.Where("id = ?", userId).Limit(1).Find(&user).Error
	})
	if err != nil {
		return nil, err
	}
	if user.ParentId <= 0 {
		return &user, nil
	}
	var parent User
	if err := DB.Select([]string{"id", "group", "channel_ratios"}).
		Where("id = ?", user.ParentId).Limit(1).Find(&parent).Error; err != nil {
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

// OnUserGroupChanged 在一个用户的等级分组被改掉之后调用（管理员在后台修改时）：
// 清掉它和名下子用户的分组缓存，新的分组立即用于计价；并把子用户行上的分组也改过来。
func OnUserGroupChanged(userId int, group string) {
	InvalidateUserGroupCache(userId)
	syncSubUserGroupColumn(userId, group)
}

// ValidateUserSubUserSeats 检查一个席位数能不能写给账号：范围对不对，表结构是否就绪。不写库。
// 管理员保存用户时先用它检查，其他字段保存成功之后再写席位（SetUserSubUserSeats）。
func ValidateUserSubUserSeats(seats int) error {
	if seats < SubUserSeatsFollowTier || seats > SubUserSeatsMax {
		return newSubUserError("sub_user_seats must be between %d and %d.", SubUserSeatsFollowTier, SubUserSeatsMax)
	}
	if !subUserSchemaReady() {
		return ErrSubUserNotReady
	}
	return nil
}

// SetUserSubUserSeats 设置管理员给一个主用户单独指定的席位数，SubUserSeatsFollowTier（-1）表示改回按等级取。
// 只写这一列。0 也能写进去：GORM 按结构体更新时会跳过零值，所以不能和用户的其他字段一起写。
func SetUserSubUserSeats(userId int, seats int) error {
	if err := ValidateUserSubUserSeats(seats); err != nil {
		return err
	}
	var user User
	if err := DB.Where("id = ?", userId).First(&user).Error; err != nil {
		return err
	}
	if user.ParentId != 0 {
		return ErrSubUserHasNoSeats
	}
	return DB.Model(&User{}).Where("id = ? AND parent_id = 0", userId).Update("sub_user_seats", seats).Error
}

// ensureNoSubUsersLeft 在事务里确认一个账号名下没有“没有删除的子用户”，否则返回 ErrUserHasSubUsers。
// 先锁住这个账号的行：创建子用户时也要先拿这把锁，所以“检查通过之后、删除之前又建了一个子用户”不会发生。
func ensureNoSubUsersLeft(tx *gorm.DB, userId int) error {
	var owner User
	if err := forUpdate(tx).Where("id = ?", userId).Limit(1).Find(&owner).Error; err != nil {
		return err
	}
	var count int64
	if err := ownedSubUsers(tx, userId).Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return ErrUserHasSubUsers
	}
	return nil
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
//
// 表结构还没有就绪时返回 0：这时子用户的接口都还不可用，席位数要和它们一致，
// “席位大于 0”才是界面上可以放心显示成员管理入口的信号。
func EffectiveSubUserSeats(user *User) (int, error) {
	if !subUserSchemaReady() {
		return 0, nil
	}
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

// ---- 子用户的创建和管理 ----

// 与 User 上 validate 标签的限制一致：子用户之后在个人设置里保存资料时走的是同一套校验，
// 这里放进去的值必须能通过它。
const (
	subUserUsernameMaxLength    = 12
	subUserDisplayNameMaxLength = 20
	subUserPasswordMinLength    = 8
	subUserPasswordMaxLength    = 20
)

// SubUserView 是主用户能看到的子用户资料。不含密码、access token 等任何凭证。
type SubUserView struct {
	Id           int    `json:"id"`
	Username     string `json:"username"`
	DisplayName  string `json:"display_name"`
	Email        string `json:"email"`
	Status       int    `json:"status"`
	Quota        int64  `json:"quota"`
	UsedQuota    int64  `json:"used_quota"`
	RequestCount int    `json:"request_count"`
}

var subUserViewColumns = []string{"id", "username", "display_name", "email", "status", "quota", "used_quota", "request_count"}

// SubUserSummary 是主用户的席位和子用户余额的合计。
type SubUserSummary struct {
	// SeatLimit 是当前生效的席位数，SeatsUsed 是没有删除的子用户数（启用和禁用的都占席位）。
	SeatLimit int `json:"seat_limit"`
	SeatsUsed int `json:"seats_used"`
	// QuotaTotal 是没有删除的子用户的余额合计。
	QuotaTotal int64 `json:"quota_total"`
}

// ownedSubUsers 是“parentId 名下没有删除的子用户”这个范围，所有按 id 操作子用户的查询都从它开始。
// 归属条件和 id 在同一条 SQL 里：别人的子用户、主用户的 id、已经删除的子用户，一律查不到、改不到。
func ownedSubUsers(tx *gorm.DB, parentId int) *gorm.DB {
	if parentId <= 0 {
		// parent_id = 0 匹配的是全部主用户，绝不能让它成为条件。
		return tx.Model(&User{}).Where("1 = 0")
	}
	return tx.Model(&User{}).Where("parent_id = ? AND status <> ?", parentId, common.UserStatusDeleted)
}

// forUpdate 给接下来的查询加上行锁（SELECT ... FOR UPDATE），只在事务里有意义。
// SQLite 没有行锁，它的驱动会去掉这个子句。
func forUpdate(tx *gorm.DB) *gorm.DB {
	return tx.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate})
}

// lockSubUserOwner 在事务里锁住主用户这一行并返回它。
// 同一个主用户名下的创建、划拨、回收都先拿这把锁，所以它们是串行的：
// 两个并发的创建不会超出席位，互相之间也不会死锁。
func lockSubUserOwner(tx *gorm.DB, parentId int) (*User, error) {
	var owner User
	err := forUpdate(tx).Where("id = ?", parentId).First(&owner).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrSubUserOwnerUnavailable
	}
	if err != nil {
		return nil, err
	}
	if owner.ParentId != 0 || owner.Status != common.UserStatusEnabled {
		return nil, ErrSubUserOwnerUnavailable
	}
	return &owner, nil
}

// NormalizeSubUserUsername 检查一个用户名能不能给子用户用，返回去掉首尾空白之后的用户名（规则见下）。
// 创建子用户、子用户自己改用户名时都用它。
func NormalizeSubUserUsername(raw string) (string, error) {
	return normalizeSubUserUsername(raw)
}

func normalizeSubUserUsername(raw string) (string, error) {
	username := strings.TrimSpace(raw)
	if username == "" {
		return "", newSubUserError("Username is required.")
	}
	if utf8.RuneCountInString(username) > subUserUsernameMaxLength {
		return "", newSubUserError("Username must be at most %d characters.", subUserUsernameMaxLength)
	}
	for _, r := range username {
		// 登录时用户名和邮箱填在同一个输入框里，先按用户名查，所以用户名不能长得像邮箱。
		if r == '@' || unicode.IsSpace(r) || unicode.IsControl(r) {
			return "", newSubUserError("Username cannot contain '@' or whitespace.")
		}
	}
	return username, nil
}

func validateSubUserPassword(password string) error {
	length := utf8.RuneCountInString(password)
	if length < subUserPasswordMinLength || length > subUserPasswordMaxLength {
		return newSubUserError("Password must be %d to %d characters.", subUserPasswordMinLength, subUserPasswordMaxLength)
	}
	return nil
}

func normalizeSubUserDisplayName(raw string) (string, error) {
	displayName := strings.TrimSpace(raw)
	if utf8.RuneCountInString(displayName) > subUserDisplayNameMaxLength {
		return "", newSubUserError("Display name must be at most %d characters.", subUserDisplayNameMaxLength)
	}
	return displayName, nil
}

// subUserCreateWindow 是创建频率上限的统计窗口。
const subUserCreateWindow = 24 * time.Hour

// subUserCreateLimit 返回一个主用户在一个窗口内最多可以创建多少个子用户。
//
// 删除子用户之后行还留在库里，席位却空出来了，可以再建。没有这个上限的话，
// 反复创建和删除可以把 users 表撑大。
func subUserCreateLimit(seats int) int {
	return max(10, 2*seats)
}

// subUserCreateLimiter 记录每个主用户最近创建子用户的时间。只在本进程的内存里：
// 有多个实例时，实际的上限是这个数乘以实例数。
type subUserCreateLimiter struct {
	mu      sync.Mutex
	db      *gorm.DB
	created map[int][]time.Time
	sweptAt time.Time
}

var subUserCreations = &subUserCreateLimiter{}

// reserve 在窗口内的创建次数还没有到 limit 时记下一次并返回 true。创建没有成功要调 release 撤销。
func (l *subUserCreateLimiter) reserve(parentId int, limit int, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.created == nil || l.db != DB {
		// 换了数据库（只在测试里发生）：之前的记录属于另一个库里的用户。
		l.db, l.created, l.sweptAt = DB, map[int][]time.Time{}, now
	}
	cutoff := now.Add(-subUserCreateWindow)
	if now.Sub(l.sweptAt) >= time.Hour {
		// 顺手清掉所有主用户的过期记录，不让只创建过一次的主用户一直占着内存。
		for id, times := range l.created {
			if kept := timesAfter(times, cutoff); len(kept) == 0 {
				delete(l.created, id)
			} else {
				l.created[id] = kept
			}
		}
		l.sweptAt = now
	}
	recent := timesAfter(l.created[parentId], cutoff)
	if len(recent) >= limit {
		l.created[parentId] = recent
		return false
	}
	l.created[parentId] = append(recent, now)
	return true
}

// release 撤销最近的一次 reserve。
func (l *subUserCreateLimiter) release(parentId int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if times := l.created[parentId]; len(times) > 0 {
		l.created[parentId] = times[:len(times)-1]
	}
}

// timesAfter 返回 times 里晚于 cutoff 的那些（times 按时间升序）。
func timesAfter(times []time.Time, cutoff time.Time) []time.Time {
	for len(times) > 0 && !times[0].After(cutoff) {
		times = times[1:]
	}
	return times
}

// CreateSubUser 在席位以内给主用户创建一个子用户。initialQuota 大于 0 时同时从主用户的余额里划拨这么多给它。
//
// 不走 User.Insert：那个函数会发注册赠额、生成邀请码。子用户没有赠额（否则反复创建就能刷赠额）、
// 没有邀请码和邀请人，余额只来自主用户的划拨。不受注册开关限制。
//
// 创建和划拨在同一个事务里：主用户的余额不够时整个创建不生效，不会留下一个没有余额的子用户。
func CreateSubUser(parentId int, username string, password string, displayName string, initialQuota int64) (*SubUserView, error) {
	if !subUserSchemaReady() {
		return nil, ErrSubUserNotReady
	}
	if initialQuota < 0 {
		return nil, ErrSubUserInvalidAmount
	}
	username, err := normalizeSubUserUsername(username)
	if err != nil {
		return nil, err
	}
	if err := validateSubUserPassword(password); err != nil {
		return nil, err
	}
	displayName, err = normalizeSubUserDisplayName(displayName)
	if err != nil {
		return nil, err
	}
	if displayName == "" {
		displayName = username
	}
	// 哈希很慢，放在事务外面算，不占着主用户那一行的锁。
	passwordHash, err := common.Password2Hash(password)
	if err != nil {
		return nil, err
	}

	child := User{
		Username:    username,
		Password:    passwordHash,
		DisplayName: displayName,
		Role:        common.RoleCommonUser,
		Status:      common.UserStatusEnabled,
		AccessToken: helper.GetUUID(),
		ParentId:    parentId,
	}
	// reserved 记下这次创建是否已经计入频率上限；创建没有成功时要撤销。
	reserved := false
	var settled []int
	err = DB.Transaction(func(tx *gorm.DB) error {
		owner, err := lockSubUserOwner(tx, parentId)
		if err != nil {
			return err
		}
		// 先把已有子用户的欠款记到主用户头上，再看余额够不够划拨。
		if settled, err = settleSubUserDebts(tx, parentId); err != nil {
			return err
		}
		seats, err := effectiveSubUserSeats(tx, owner)
		if err != nil {
			return err
		}
		if seats <= 0 {
			return ErrSubUserNoSeats
		}
		var used int64
		if err := ownedSubUsers(tx, parentId).Count(&used).Error; err != nil {
			return err
		}
		if used >= int64(seats) {
			return ErrSubUserSeatsFull
		}
		var taken int64
		if err := tx.Model(&User{}).Where("username = ?", username).Count(&taken).Error; err != nil {
			return err
		}
		if taken > 0 {
			return ErrSubUserUsernameTaken
		}
		// 放在其他检查之后：被别的原因拒绝的请求不占用额度。
		if !subUserCreations.reserve(parentId, subUserCreateLimit(seats), time.Now()) {
			return ErrSubUserCreateTooFrequent
		}
		reserved = true
		// 行上的分组写成主用户当前的值。计价不看它（见 billingOwner），只用于显示和回滚到旧版本时。
		child.Group = owner.Group
		// aff_code 上有唯一索引，不能写空串，留 NULL。
		if err := tx.Omit("aff_code").Create(&child).Error; err != nil {
			if isDuplicateKeyError(err) {
				// 上面查过之后、插入之前被别人占用了。
				return ErrSubUserUsernameTaken
			}
			return err
		}
		if initialQuota > 0 {
			if err := moveQuotaToSubUser(tx, parentId, child.Id, initialQuota); err != nil {
				return err
			}
			child.Quota = initialQuota
			return recordSubUserTransfer(tx, parentId, &child, SubUserTransferAllocate, initialQuota, parentId, "")
		}
		return nil
	})
	if err != nil {
		if reserved {
			subUserCreations.release(parentId)
		}
		return nil, err
	}

	RecordLog(parentId, LogTypeManage, fmt.Sprintf("Created member %s (id %d)", child.Username, child.Id))
	RecordLog(child.Id, LogTypeSystem, "Account created by the team owner")
	// 余额变过的账号：被清算的子用户、新建并划拨了余额的子用户，以及主用户。
	touched := settled
	if initialQuota > 0 {
		touched = append(touched, child.Id)
		RecordLog(parentId, LogTypeManage, fmt.Sprintf("Allocated %s to member %s (id %d)", common.LogQuota(initialQuota), child.Username, child.Id))
		RecordLog(child.Id, LogTypeManage, fmt.Sprintf("Received %s from the team owner", common.LogQuota(initialQuota)))
	}
	if len(touched) > 0 {
		refreshQuotaCaches(append(touched, parentId)...)
	}
	view := subUserViewOf(&child)
	return &view, nil
}

func subUserViewOf(user *User) SubUserView {
	return SubUserView{
		Id:           user.Id,
		Username:     user.Username,
		DisplayName:  user.DisplayName,
		Email:        user.Email,
		Status:       user.Status,
		Quota:        user.Quota,
		UsedQuota:    user.UsedQuota,
		RequestCount: user.RequestCount,
	}
}

// findOwnedSubUser 读出 parentId 名下的一个子用户，找不到时返回 ErrSubUserNotFound。
func findOwnedSubUser(tx *gorm.DB, parentId int, id int) (*SubUserView, error) {
	var views []SubUserView
	if err := ownedSubUsers(tx, parentId).Select(subUserViewColumns).Where("id = ?", id).Limit(1).Find(&views).Error; err != nil {
		return nil, err
	}
	if len(views) == 0 {
		return nil, ErrSubUserNotFound
	}
	return &views[0], nil
}

// GetSubUser 返回主用户名下的一个子用户。
func GetSubUser(parentId int, id int) (*SubUserView, error) {
	if !subUserSchemaReady() {
		return nil, ErrSubUserNotReady
	}
	return findOwnedSubUser(DB, parentId, id)
}

// ListSubUsers 分页列出主用户名下没有删除的子用户。keyword 匹配用户名和显示名；
// status 是启用或禁用时按状态筛选，其他值不筛选。
func ListSubUsers(parentId int, keyword string, status int, page int, pageSize int) ([]SubUserView, int64, error) {
	if !subUserSchemaReady() {
		return nil, 0, ErrSubUserNotReady
	}
	query := ownedSubUsers(DB, parentId)
	if keyword != "" {
		like := likeContains(keyword)
		query = query.Where("("+likeClause("username")+" OR "+likeClause("display_name")+")", like, like)
	}
	if status == common.UserStatusEnabled || status == common.UserStatusDisabled {
		query = query.Where("status = ?", status)
	}
	// 计数和取列表各用一份条件，互不影响。
	var total int64
	if err := query.Session(&gorm.Session{}).Count(&total).Error; err != nil {
		return nil, 0, err
	}
	views := make([]SubUserView, 0, pageSize)
	err := query.Session(&gorm.Session{}).Select(subUserViewColumns).
		Order("id desc").Offset((page - 1) * pageSize).Limit(pageSize).Find(&views).Error
	if err != nil {
		return nil, 0, err
	}
	return views, total, nil
}

// GetSubUserSummary 返回主用户的席位数、已用席位和子用户余额合计。
func GetSubUserSummary(parentId int) (*SubUserSummary, error) {
	var owner User
	if err := DB.Where("id = ?", parentId).First(&owner).Error; err != nil {
		return nil, err
	}
	seats, err := EffectiveSubUserSeats(&owner)
	if err != nil {
		return nil, err
	}
	summary := &SubUserSummary{SeatLimit: seats}
	if !subUserSchemaReady() {
		return summary, nil
	}
	var totals struct {
		Used  int64
		Total int64
	}
	if err := ownedSubUsers(DB, parentId).
		Select("COUNT(*) AS used, COALESCE(SUM(quota), 0) AS total").Scan(&totals).Error; err != nil {
		return nil, err
	}
	summary.SeatsUsed = int(totals.Used)
	summary.QuotaTotal = totals.Total
	return summary, nil
}

// CountSubUsers 返回主用户名下没有删除的子用户数，也就是已用的席位数。
//
// 前端靠它决定显不显示成员管理的入口：席位被管理员调成 0 之后，已有的成员仍然要能管理
// （禁用、收回余额），所以入口不能只看席位数。
// 表结构还没有准备好时（发布期间）不可能有子用户，返回 0，不去查还不存在的列。
func CountSubUsers(parentId int) (int, error) {
	if !subUserSchemaReady() {
		return 0, nil
	}
	var count int64
	if err := ownedSubUsers(DB, parentId).Count(&count).Error; err != nil {
		return 0, err
	}
	return int(count), nil
}

// UpdateSubUser 修改子用户的显示名、重置密码。两个参数为 nil 表示不改那一项。
//
// 重置密码时同时换掉 access token：这个子用户已经登录的控制台会话随之失效，
// 要用新密码重新登录。API key 不受影响。
func UpdateSubUser(parentId int, id int, displayName *string, password *string) (*SubUserView, error) {
	if !subUserSchemaReady() {
		return nil, ErrSubUserNotReady
	}
	updates := map[string]interface{}{}
	if displayName != nil {
		name, err := normalizeSubUserDisplayName(*displayName)
		if err != nil {
			return nil, err
		}
		if name == "" {
			return nil, newSubUserError("Display name cannot be empty.")
		}
		updates["display_name"] = name
	}
	if password != nil {
		if err := validateSubUserPassword(*password); err != nil {
			return nil, err
		}
		passwordHash, err := common.Password2Hash(*password)
		if err != nil {
			return nil, err
		}
		updates["password"] = passwordHash
		updates["access_token"] = helper.GetUUID()
	}
	if len(updates) == 0 {
		return nil, newSubUserError("Nothing to update.")
	}

	// 归属条件在 UPDATE 自己的 WHERE 里：不是自己名下的子用户时一行也改不到。
	// 不看影响行数（值没有变时 MySQL 报 0 行），改完按同样的条件读一次，读不到就是找不到。
	if err := ownedSubUsers(DB, parentId).Where("id = ?", id).Updates(updates).Error; err != nil {
		return nil, err
	}
	view, err := findOwnedSubUser(DB, parentId, id)
	if err != nil {
		return nil, err
	}
	if password != nil {
		RecordLog(parentId, LogTypeManage, fmt.Sprintf("Reset the password of member %s (id %d)", view.Username, view.Id))
		RecordLog(view.Id, LogTypeSystem, "Password was reset by the team owner")
	}
	return view, nil
}

// SetSubUserStatus 启用或禁用子用户，立即生效：它的 API key、控制台和登录都随状态变化。
func SetSubUserStatus(parentId int, id int, status int) (*SubUserView, error) {
	if !subUserSchemaReady() {
		return nil, ErrSubUserNotReady
	}
	if status != common.UserStatusEnabled && status != common.UserStatusDisabled {
		return nil, newSubUserError("Unsupported status.")
	}
	// 先读出来：不是自己名下的子用户时到这里就返回了。
	current, err := findOwnedSubUser(DB, parentId, id)
	if err != nil {
		return nil, err
	}
	changed := current.Status != status
	if changed {
		if err := ownedSubUsers(DB, parentId).Where("id = ?", id).Update("status", status).Error; err != nil {
			return nil, err
		}
	}
	// 状态没有变也清一次：缓存里可能留着别的实例写入的旧值。
	InvalidateUserEnabledCache(id)
	view, err := findOwnedSubUser(DB, parentId, id)
	if err != nil {
		return nil, err
	}
	if changed {
		action := "Enabled"
		if status == common.UserStatusDisabled {
			action = "Disabled"
		}
		RecordLog(parentId, LogTypeManage, fmt.Sprintf("%s member %s (id %d)", action, view.Username, view.Id))
	}
	return view, nil
}

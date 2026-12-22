package model

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/config"
	"github.com/songquanpeng/one-api/common/helper"
	"github.com/songquanpeng/one-api/common/logger"
	"gorm.io/gorm"
)

// User if you add sensitive fields, don't forget to clean them in setupLogin function.
// Otherwise, the sensitive information will be saved on local storage in plain text!
type User struct {
	Id               int    `json:"id"`
	Username         string `json:"username" gorm:"unique;index" validate:"max=12"`
	Password         string `json:"password" gorm:"not null;" validate:"min=8,max=20"`
	DisplayName      string `json:"display_name" gorm:"index" validate:"max=20"`
	Role             int    `json:"role" gorm:"type:int;default:1"`   // admin, util
	Status           int    `json:"status" gorm:"type:int;default:1"` // enabled, disabled
	Email            string `json:"email" gorm:"index" validate:"max=50"`
	GitHubId         string `json:"github_id" gorm:"column:github_id;index"`
	GoogleId         string `json:"google_id" gorm:"column:google_id;index"`
	VerificationCode string `json:"verification_code" gorm:"-:all"`                                    // this field is only for Email verification, don't save it to database!
	AccessToken      string `json:"access_token" gorm:"type:char(32);column:access_token;uniqueIndex"` // this token is for system management
	Quota            int64  `json:"quota" gorm:"type:bigint;default:0"`
	UsedQuota        int64  `json:"used_quota" gorm:"type:bigint;default:0;column:used_quota"` // used quota
	RequestCount     int    `json:"request_count" gorm:"type:int;default:0;"`                  // request number
	// 保留原默认值 tag，避免滚动发布时 AutoMigrate 修改 users 列；实际默认值由 BeforeCreate 按配置填入。
	Group                    string `json:"group" gorm:"type:varchar(32);default:'Lv1"`
	AffCode                  string `json:"aff_code" gorm:"type:varchar(32);column:aff_code;uniqueIndex"`
	InviterId                int    `json:"inviter_id" gorm:"type:int;column:inviter_id;index"`
	UserRemindThreshold      int64  `json:"user_remind_threshold"`
	UserLastNoticeTime       int64  `json:"user_last_notice_time" gorm:"default:0"`
	BillingTagDiscountConfig string `json:"-" gorm:"column:channel_ratios;type:text"`
	// GiftQuota 累计获赠总额（注册奖励 + 邀请返现），只增不减；
	// 退款冲正是唯一例外。这是累计量，不是可用余额——可用余额始终是 Quota。
	GiftQuota int64 `json:"gift_quota" gorm:"type:bigint;default:0;column:gift_quota"`
	// TopupQuota 累计真实充值总额（仅 Stripe 入账），只增不减；退款冲正例外。
	// 用户等级升级以此为唯一依据，赠金不计入。
	TopupQuota int64 `json:"topup_quota" gorm:"type:bigint;default:0;column:topup_quota"`
	// ParentId 是所属主用户的 id，0 表示这个账号本身是主用户。只在创建子用户时写入，之后不改。
	ParentId int `json:"parent_id" gorm:"type:int;default:0;column:parent_id;index"`
	// SubUserSeats 是管理员给这个账号单独设置的子用户席位数；-1（SubUserSeatsFollowTier）表示
	// 没有单独设置，按等级取。生效的席位数见 EffectiveSubUserSeats。
	//
	// 注意：GORM 创建记录时把带 default 的零值字段当成“没有填”，写入的是默认值 -1。
	// 要把席位设成 0，只能在创建之后单独更新这一列（见 SetUserSubUserSeats）。
	SubUserSeats int `json:"sub_user_seats" gorm:"type:int;default:-1;column:sub_user_seats"`
}

// BeforeCreate 覆盖注册、OAuth、管理员建用户和根账号，显式指定的分组不变。
func (user *User) BeforeCreate(tx *gorm.DB) error {
	if user.Group == "" {
		user.Group = getDefaultGroupTx(tx)
	}
	return nil
}

func GetMaxUserId() int {
	var user User
	DB.Last(&user)
	return user.Id
}

func GetCurrentPageUsersAndCount(page int, pageSize int) (users []*User, total int64, err error) {
	// 首先计算用户总数
	err = DB.Model(&User{}).Count(&total).Error
	if err != nil {
		return nil, 0, err
	}

	// 计算起始索引，基于page和pageSize。第一页的起始索引为0。
	offset := (page - 1) * pageSize

	// 获取当前页面的用户列表，忽略密码字段
	read := beginUserRead()
	err = DB.Order("id desc").Limit(pageSize).Offset(offset).Omit(read.omits()...).Find(&users).Error
	if err != nil {
		return nil, total, err
	}
	read.fill(users...)

	// 返回用户列表、总数以及可能的错误信息
	return users, total, nil
}

func GetAllUsers(startIdx int, num int) (users []*User, err error) {
	read := beginUserRead()
	err = DB.Order("id desc").Limit(num).Offset(startIdx).Omit(read.omits()...).Where("status != ?", common.UserStatusDeleted).Find(&users).Error
	read.fill(users...)
	return users, err
}

func SearchUsersAndCount(keyword string, page int, pageSize int, status *int) (users []*User, total int64, err error) {
	likeKeyword := likeContains(keyword)
	// 统一走 helper.String2Int：id 是整型列，直接把用户输入的字符串比给它
	// 在 PG 上会报 invalid input syntax for type integer。
	//
	// 原实现是给 PG 单开一个分支、把 id 条件整个删掉 —— 那不是兼容而是
	// 放弃功能：管理员在 PG 上输入用户 ID 会搜不到人，且不报错。
	// 与 channel.go / redemption.go / log.go 的处理方式对齐。
	read := beginUserRead()
	query := DB.Omit(read.omits()...).
		Where("id = ? or "+likeClause("username")+" or "+likeClause("email")+" or "+likeClause("display_name"),
			helper.String2Int(keyword), likeKeyword, likeKeyword, likeKeyword)
	if status != nil {
		query = query.Where("status = ?", *status)
	}

	// 先计算总数
	err = query.Model(&User{}).Count(&total).Error
	if err != nil {
		return nil, 0, err
	}

	// 计算偏移量
	offset := (page - 1) * pageSize

	// 分页查询
	err = query.Order("id DESC").Offset(offset).Limit(pageSize).Find(&users).Error
	read.fill(users...)
	return users, total, err
}

func SearchUsers(keyword string) (users []*User, err error) {
	// 同上：统一用 String2Int，不再为 PG 砍掉 id 搜索
	read := beginUserRead()
	err = DB.Omit(read.omits()...).
		Where("id = ? or "+likeClause("username")+" or "+likeClause("email")+" or "+likeClause("display_name"),
			helper.String2Int(keyword), likePrefix(keyword), likePrefix(keyword), likePrefix(keyword)).
		Find(&users).Error
	read.fill(users...)
	return users, err
}

func GetUserById(id int, selectAll bool) (*User, error) {
	if id == 0 {
		return nil, errors.New("id is required")
	}
	user := User{Id: id}
	var err error = nil
	read := beginUserRead()
	if selectAll {
		err = DB.First(&user, "id = ?", id).Error
	} else {
		err = DB.Omit(read.omits()...).First(&user, "id = ?", id).Error
	}
	read.fill(&user)
	return &user, err
}

func GetUserByUsername(username string, selectAll bool) (*User, error) {
	if username == "" {
		return nil, errors.New("username is required")
	}
	var user User
	err := DB.Where("username = ?", username).First(&user).Error
	if err != nil {
		return nil, err
	}
	return &user, nil
}

func GetUserIdByAffCode(affCode string) (int, error) {
	if affCode == "" {
		return 0, errors.New("affCode is required")
	}
	// 只读 id 和归属，不读整行（理由见 readRelayUser）：读整行的语句在 users 加列之后会失败，
	// 而注册的两个入口都把这里的错误当成“没有邀请人”，注册照常成功，邀请关系就悄悄丢了。
	var user User
	err := readRelayUser([]string{"id"}, func(query *gorm.DB) error {
		user = User{}
		return query.First(&user, "aff_code = ?", affCode).Error
	})
	if err != nil {
		return 0, err
	}
	// 子用户不能当邀请人。它们本来就没有邀请码，这里是防止库里的数据被直接改过。
	if user.ParentId != 0 {
		return 0, gorm.ErrRecordNotFound
	}
	return user.Id, nil
}

func GetUserByEmail(email string) (*User, error) {
	if email == "" {
		return nil, errors.New("email is required")
	}
	var user User
	err := DB.Where("email = ?", email).First(&user).Error
	if err != nil {
		return nil, err
	}
	return &user, nil
}

func GetUserByEmail2(email string) (user *User, err error) {
	user = &User{}
	err = DB.Where("email = ?", email).First(user).Error
	return user, err
}

func DeleteUserById(id int) (err error) {
	if id == 0 {
		return errors.New("id is required")
	}
	user := User{Id: id}
	return user.Delete()
}

func DeleteUsersByIds(ids []int) error {
	// 这里是把行从库里删掉。子用户的余额没有地方可退；主用户的行没了之后，名下的子用户
	// （包括已经删除、余额还没有清算完的）也没有人管了。这两种账号都不能批量删除，要逐个删除。
	if subUserSchemaReady() && len(ids) > 0 {
		var inTeams int64
		err := DB.Model(&User{}).
			Where("(id IN ? AND parent_id <> 0) OR parent_id IN ?", ids, ids).Count(&inTeams).Error
		if err != nil {
			return err
		}
		if inTeams > 0 {
			return ErrTeamAccountsBatchDelete
		}
	}

	// 假设有一个全局的DB对象用于数据库操作
	// 这里使用了GORM的Delete方法，其中`id IN (?)`是SQL语句的一部分，用于匹配IDs列表中的任何ID
	result := DB.Where("id IN (?)", ids).Delete(&User{})
	if result.Error != nil {
		return result.Error
	}

	// 行已经删除，这些用户的令牌要立即失效。
	for _, id := range ids {
		InvalidateUserEnabledCache(id)
	}

	// 如果你需要检查是否所有的用户都被成功删除（比如有些ID可能不存在），你可以检查result.RowsAffected
	if result.RowsAffected != int64(len(ids)) {
		return errors.New("not all specified users were deleted")
	}

	return nil
}

func (user *User) Insert(inviterId int) error {
	var err error
	if user.Password != "" {
		user.Password, err = common.Password2Hash(user.Password)
		if err != nil {
			return err
		}
	}
	// 注册赠额同时记入 gift_quota（累计获赠总额）。
	// 原实现只设 Quota，导致注册赠额完全漏记，邀请汇总接口里的
	// 「累计获赠」会偏小。
	user.Quota = config.QuotaForNewUser
	user.GiftQuota = config.QuotaForNewUser
	user.AccessToken = helper.GetUUID()
	// 不能用裸的 helper.GetRandomString(4)：aff_code 上有 uniqueIndex，
	// 碰撞会让整个注册失败。见 GenerateUniqueAffCode 的注释。
	if user.AffCode == "" {
		affCode, affErr := GenerateUniqueAffCode()
		if affErr != nil {
			return affErr
		}
		user.AffCode = affCode
	}
	// 这个函数只用来建主用户（注册、OAuth、管理员建用户），不写 parent_id 和 sub_user_seats，
	// 由数据库填默认值（0 和 -1）。发布期间如果有实例先于主节点（负责加列）启动，注册不受影响。
	user.ParentId = 0
	user.SubUserSeats = SubUserSeatsFollowTier
	result := DB.Omit("parent_id", "sub_user_seats").Create(user)
	if result.Error != nil {
		return result.Error
	}
	if config.QuotaForNewUser > 0 {
		RecordLog(user.Id, LogTypeSystem, fmt.Sprintf("new user registration bonus %s", common.LogQuota(config.QuotaForNewUser)))
	}
	if inviterId != 0 {
		if config.QuotaForInvitee > 0 {
			_ = IncreaseUserQuotaAndGift(user.Id, config.QuotaForInvitee)
			RecordLog(user.Id, LogTypeSystem, fmt.Sprintf("invited by referral bonus %s", common.LogQuota(config.QuotaForInvitee)))
		}
		if config.QuotaForInviter > 0 {
			_ = IncreaseUserQuotaAndGift(inviterId, config.QuotaForInviter)
			RecordLog(inviterId, LogTypeSystem, fmt.Sprintf("referral bonus %s", common.LogQuota(config.QuotaForInviter)))
		}
	}
	return nil
}

func (user *User) Update(updatePassword bool) error {
	var err error
	if updatePassword {
		user.Password, err = common.Password2Hash(user.Password)
		if err != nil {
			return err
		}
	}
	err = DB.Model(user).Updates(user).Error
	if user.Status != 0 {
		// 这次更新写了状态。令牌鉴权读的是缓存里的“是否可用”，不清的话禁用和重新启用
		// 都要等一个同步周期才生效。写库报错时也清：报错不一定代表没有写进去。
		InvalidateUserEnabledCache(user.Id)
	}
	return err
}

// UpdateUnlessRemoved 与 Update 相同，但只在这一行还没有被删除时才写；已经删除时返回 ErrSubUserRemoved，
// 什么都不写。管理员保存子用户时用它。
//
// 调用方读出这一行、确认它没有被删除之后，主用户的删除可能正好落在写入之前。那时再把表单带回来的字段
// 写上去：已删除的行上会重新出现用户名和邮箱（主用户不能再用这个名字建成员），带回来的余额还会在下一次
// 清算时再归主用户一次（凭空多出一笔）。条件放在 UPDATE 自己的 WHERE 里，这个窗口就不存在了：
// 删除先提交，这条 UPDATE 一行也改不到；这条 UPDATE 先执行，删除照常在它之后进行。
func (user *User) UpdateUnlessRemoved(updatePassword bool) error {
	if user.Id == 0 {
		// 主键是零值时 GORM 不把它放进条件里，而下面那个“没有删除”的条件又让“没有条件的 UPDATE”
		// 的保护不起作用：这条语句会改到所有没有删除的用户。现在的调用方都带着 id，这里是兜底。
		return errors.New("id is required")
	}
	var err error
	if updatePassword {
		user.Password, err = common.Password2Hash(user.Password)
		if err != nil {
			return err
		}
	}
	result := DB.Model(user).Where("status <> ?", common.UserStatusDeleted).Updates(user)
	if user.Status != 0 {
		InvalidateUserEnabledCache(user.Id)
	}
	if result.Error != nil {
		return result.Error
	}
	return removedIfUntouched(user.Id, result.RowsAffected)
}

// removedIfUntouched 在一条“只改没有删除的行”的 UPDATE 一行都没有改到时，判断是不是因为这一行已经被删除了：
// 是就返回 ErrSubUserRemoved。一行都没有改到还有别的原因（没有要写的字段；MySQL 上值没有变），那时返回 nil。
func removedIfUntouched(userId int, rowsAffected int64) error {
	if rowsAffected > 0 {
		return nil
	}
	var current User
	if err := DB.Select("status").Where("id = ?", userId).Limit(1).Find(&current).Error; err != nil {
		return err
	}
	if current.Status == common.UserStatusDeleted {
		return ErrSubUserRemoved
	}
	return nil
}

// ErrUserQuotaBusy 表示按差额调整余额时，余额一直在被别的请求改动，没能调整。
var ErrUserQuotaBusy = errors.New("the balance kept changing while it was being adjusted, please try again")

// AdjustUserQuota 按差额调整一个用户的余额，返回调整前后的余额。管理员在后台改余额时使用。
//
// 用差额而不是“改成多少”：后台表单里的余额是打开表单时读到的，按它整个覆盖会把这期间
// 发生的充值、扣费和划拨盖掉。
//
// 扣减（delta 为负）最多扣到 0，余额本来就不大于 0 时不扣：与后台“余额不能低于 0”的约定、
// 退款扣回的规则一致。实际改动的数额是 after - before，可能比 delta 小。
func AdjustUserQuota(userId int, delta int64) (before int64, after int64, err error) {
	if delta == math.MinInt64 {
		// 这个数取负会溢出（结果仍然是它自己），下面“最多扣到 0”的比较就不成立了。
		delta = -math.MaxInt64
	}
	err = DB.Transaction(func(tx *gorm.DB) error {
		// 有行锁的数据库上第一次就成功。SQLite 没有行锁，余额可能在读出之后被别的请求扣掉一部分，
		// 这时带条件的 UPDATE 改不到行，按新的余额重算一次。
		for attempt := 0; attempt < 3; attempt++ {
			var user User
			if err := forUpdate(tx).Where("id = ?", userId).First(&user).Error; err != nil {
				return err
			}
			before, after = user.Quota, user.Quota
			applied := delta
			if delta < 0 {
				available := user.Quota
				if available < 0 {
					available = 0
				}
				if -applied > available {
					applied = -available
				}
			}
			if applied == 0 {
				return nil
			}
			// 写的是差额，不是算出来的结果：余额在读出之后增加了也不会被盖掉。
			// 扣减带着条件（余额至少还有这么多），保证不会把余额扣成负数。
			update := tx.Model(&User{}).Where("id = ?", userId)
			if applied < 0 {
				update = update.Where("quota >= ?", -applied)
			}
			result := update.Update("quota", gorm.Expr("quota + ?", applied))
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				continue
			}
			if err := tx.Model(&User{}).Where("id = ?", userId).Select("quota").Scan(&after).Error; err != nil {
				return err
			}
			// 调整前的余额按写进去的差额倒推：返回的两个数之差一定是这次实际改动的数额，
			// 即使余额在读出之后又被别的请求改过。
			before = after - applied
			return nil
		}
		return ErrUserQuotaBusy
	})
	if err != nil {
		return 0, 0, err
	}
	if after != before {
		refreshQuotaCaches(userId)
	}
	return before, after, nil
}

// Delete 把用户标记为已删除：用户名换成 deleted_<uuid>，状态改为已删除，行留在库里。
//
// 只写这两列。调用方手里的 user 可能是之前读出来的整行，把整行写回去会用读到的旧值
// 覆盖这期间变化的余额和用量。
//
// 名下还有没有删除的子用户时不能删（返回 ErrUserHasSubUsers）：主用户不可用时子用户也不可用，
// 它们的余额也回不来了，要先把子用户处理掉。被删除的如果是子用户，它剩下的余额归主用户。
func (user *User) Delete() error {
	if user.Id == 0 {
		return errors.New("id is required")
	}
	// 表结构是否准备好要在事务外面问（见 subUserSchemaReady）。没有准备好时不可能有子用户。
	guardSubUsers := subUserSchemaReady()
	username := fmt.Sprintf("deleted_%s", helper.GetUUID())
	var balancesMoved []int
	err := DB.Transaction(func(tx *gorm.DB) error {
		updates := map[string]interface{}{
			"username": username,
			"status":   common.UserStatusDeleted,
		}
		if guardSubUsers {
			moved, subUser, err := prepareUserDeletion(tx, user.Id)
			if err != nil {
				return err
			}
			balancesMoved = moved
			if subUser {
				// 子用户不管是谁删的（管理员从这里，主用户从 DeleteSubUser），都同样清掉登录信息。
				updates = deletedSubUserColumns()
				username = updates["username"].(string)
			}
		}
		return tx.Model(&User{}).Where("id = ?", user.Id).Updates(updates).Error
	})
	// 写库报错时也清缓存：报错不一定代表没有写进去。
	InvalidateUserEnabledCache(user.Id)
	if err != nil {
		return err
	}
	user.Username = username
	user.Status = common.UserStatusDeleted
	refreshQuotaCaches(balancesMoved...)
	return nil
}

// UpdateUserStatusAndRole 只写状态和角色两列，传 0 的那一项不写。
// 管理员启用、禁用、升降级用户时使用：这些操作不应该动到用户的其他字段。
func UpdateUserStatusAndRole(id int, status int, role int) error {
	return updateUserStatusAndRole(id, status, role, false)
}

// UpdateUserStatusAndRoleUnlessRemoved 与 UpdateUserStatusAndRole 相同，但只在这一行还没有被删除时才写，
// 已经删除时返回 ErrSubUserRemoved。管理员启用、禁用子用户时用它：主用户的删除可能正好落在
// “读出这个子用户”和“写状态”之间，无条件地写会把已删除的子用户改回启用或禁用（见 UpdateUnlessRemoved）。
func UpdateUserStatusAndRoleUnlessRemoved(id int, status int, role int) error {
	return updateUserStatusAndRole(id, status, role, true)
}

func updateUserStatusAndRole(id int, status int, role int, unlessRemoved bool) error {
	if id == 0 {
		return errors.New("id is required")
	}
	updates := map[string]interface{}{}
	if status != 0 {
		updates["status"] = status
	}
	if role != 0 {
		updates["role"] = role
	}
	if len(updates) == 0 {
		return nil
	}
	update := DB.Model(&User{}).Where("id = ?", id)
	if unlessRemoved {
		update = update.Where("status <> ?", common.UserStatusDeleted)
	}
	result := update.Updates(updates)
	if status != 0 {
		InvalidateUserEnabledCache(id)
	}
	if result.Error != nil || !unlessRemoved {
		return result.Error
	}
	return removedIfUntouched(id, result.RowsAffected)
}

// SessionKeyTokenTag 是 cookie 会话里存 access token 指纹的 key（见 SessionTokenTag）。
const SessionKeyTokenTag = "token_tag"

// SessionTokenTag 返回 access token 的一个指纹。登录时存进 cookie 会话，之后每次用会话鉴权时与库里的
// access token 比对（见 middleware 的 resolveConsoleUser）：主用户重置子用户的密码时会换掉它的 access token，
// 这个子用户之前登录的会话随之失效。存指纹而不是 access token 本身：cookie 只签名、不加密。
func SessionTokenTag(accessToken string) string {
	sum := sha256.Sum256([]byte(accessToken))
	return hex.EncodeToString(sum[:8])
}

// ErrCurrentPasswordIncorrect 修改密码时提交的当前密码不对。
var ErrCurrentPasswordIncorrect = errors.New("The current password is incorrect")

// ErrNoPasswordSet 账号还没有密码（GitHub / Google 登录创建的账号），不能在个人设置里直接设置：
// 否则拿到这个账号 token 的人可以给它设一个自己知道的密码。要通过邮箱找回密码来设置。
var ErrNoPasswordSet = errors.New("This account has no password yet. Use \"Forgot password\" on the sign-in page to set one by email")

// VerifyCurrentPassword 校验用户当前的密码。
func VerifyCurrentPassword(id int, password string) error {
	var hash string
	if err := DB.Model(&User{}).Where("id = ?", id).Select("password").Scan(&hash).Error; err != nil {
		return err
	}
	if hash == "" {
		return ErrNoPasswordSet
	}
	if password == "" || !common.ValidatePasswordAndHash(password, hash) {
		return ErrCurrentPasswordIncorrect
	}
	return nil
}

// RegenerateUserAccessToken 给用户换一个新的 access token 并返回它，旧的立即失效。只写这一列。
func RegenerateUserAccessToken(id int) (string, error) {
	if id == 0 {
		return "", errors.New("id is required")
	}
	var err error
	// access_token 上有唯一索引。UUID 实际上不会重复，重试只是不把这种情况交给调用方处理。
	for attempt := 0; attempt < 3; attempt++ {
		token := helper.GetUUID()
		result := DB.Model(&User{}).Where("id = ?", id).Update("access_token", token)
		if result.Error == nil {
			if result.RowsAffected != 1 {
				return "", errors.New("user not found")
			}
			return token, nil
		}
		err = result.Error
	}
	return "", err
}

// UpdateUserEmail 只写 email 一列。邮箱是否已被占用由调用方先检查。
func UpdateUserEmail(id int, email string) error {
	if id == 0 {
		return errors.New("id is required")
	}
	return DB.Model(&User{}).Where("id = ?", id).Update("email", email).Error
}

// EnsureUserAffCode 返回用户的邀请码；还没有时生成一个并写入。只写 aff_code 一列。
//
// 写入带着“这一列还是空的”条件：两个请求同时为同一个用户生成时，后到的那个改不到行，
// 改为读出先写入的码，两边拿到的是同一个。
func EnsureUserAffCode(id int) (string, error) {
	if id == 0 {
		return "", errors.New("id is required")
	}
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		code, err := GenerateUniqueAffCode()
		if err != nil {
			return "", err
		}
		result := DB.Model(&User{}).
			Where("id = ? AND (aff_code IS NULL OR aff_code = '')", id).
			Update("aff_code", code)
		if result.Error != nil {
			// 唯一索引冲突：另一个用户刚好先用了这个码，换一个再试。
			lastErr = result.Error
			continue
		}
		if result.RowsAffected == 1 {
			return code, nil
		}
		// 没有改到行：这个用户已经有邀请码了，或者用户不存在。
		var user User
		if err := DB.Select("aff_code").Where("id = ?", id).First(&user).Error; err != nil {
			return "", err
		}
		if user.AffCode != "" {
			return user.AffCode, nil
		}
		lastErr = errors.New("failed to assign an aff code")
	}
	return "", lastErr
}

// ValidateAndFill check password & user status
func (user *User) ValidateAndFill() (err error) {
	// When querying with struct, GORM will only query with non-zero fields,
	// that means if your field’s value is 0, '', false or other zero values,
	// it won’t be used to build query conditions
	password := user.Password
	if user.Username == "" || password == "" {
		return errors.New("username and password are required")
	}
	err = DB.Where("username = ?", user.Username).First(user).Error
	if err != nil {
		// we must make sure check username firstly
		// consider this case: a malicious user set his username as other's email
		err := DB.Where("email = ?", user.Username).First(user).Error
		if err != nil {
			return errors.New("invalid username or password, or account is suspended")
		}
	}
	okay := common.ValidatePasswordAndHash(password, user.Password)
	if !okay || user.Status != common.UserStatusEnabled {
		return errors.New("invalid username or password, or account is suspended")
	}
	// 子用户的主用户不可用时，子用户也不能登录。
	usable, err := IsAccountUsable(user)
	if err != nil {
		return err
	}
	if !usable {
		return errors.New("invalid username or password, or account is suspended")
	}
	return nil
}

func (user *User) FillUserById() error {
	if user.Id == 0 {
		return errors.New("id is required")
	}
	DB.Where(User{Id: user.Id}).First(user)
	return nil
}

func (user *User) FillUserByEmail() error {
	if user.Email == "" {
		return errors.New("email is required")
	}
	DB.Where(User{Email: user.Email}).First(user)
	return nil
}

// GetUserByGitHubId 按 GitHub id 查用户，找不到时返回 gorm.ErrRecordNotFound。
//
// OAuth 登录必须按 provider id 认人而不是按 email：email 可能为空
// （GitHub 用户不公开邮箱），而 email 相同也不代表是同一个人。
//
// 早先这里还有一组 FillUserByGitHubId / IsGitHubIdAlreadyTaken，前者把
// First 的 error 丢掉并 return nil（找不到记录时交回 Id=0 的空 User，据此
// setupLogin 会建出 id=0 的 session）。它们随老 OAuth 流程下线后已无调用
// 方，一并删除，这里是按 provider id 查用户的唯一入口。
func GetUserByGitHubId(githubId string) (*User, error) {
	if githubId == "" {
		return nil, errors.New("GitHub id is required")
	}
	var user User
	if err := DB.Where("github_id = ?", githubId).First(&user).Error; err != nil {
		return nil, err
	}
	return &user, nil
}

// GetUserByGoogleId 按 Google id 查用户，语义同 GetUserByGitHubId。
func GetUserByGoogleId(googleId string) (*User, error) {
	if googleId == "" {
		return nil, errors.New("Google id is required")
	}
	var user User
	if err := DB.Where("google_id = ?", googleId).First(&user).Error; err != nil {
		return nil, err
	}
	return &user, nil
}

func (user *User) FillUserByUsername() error {
	if user.Username == "" {
		return errors.New("username is required")
	}
	DB.Where(User{Username: user.Username}).First(user)
	return nil
}

func IsEmailAlreadyTaken(email string) bool {
	var count int64
	err := DB.Model(&User{}).Where("LOWER(email) = ?", strings.ToLower(strings.TrimSpace(email))).Count(&count).Error
	// 查询失败时拒绝继续注册或绑定，已有多条重复记录时也必须视为占用。
	return err != nil || count > 0
}

func IsUsernameAlreadyTaken(username string) bool {
	// 只需要知道存不存在，不必把整行（含 password hash、access_token）
	// 拉回来。username 列有唯一索引，Limit(1) 也不会漏判。
	var count int64
	DB.Model(&User{}).Where("username = ?", username).Limit(1).Count(&count)
	return count > 0
}

func ResetUserPasswordByEmail(email string, password string) error {
	if email == "" || password == "" {
		return errors.New("email and password are required")
	}
	hashedPassword, err := common.Password2Hash(password)
	if err != nil {
		return err
	}
	// email 列上没有唯一约束，历史数据里可能存在多个同 email 的账号。
	// 原实现是一条无 LIMIT 的 UPDATE，一次找回会把所有同 email 账号的密码
	// 一起改掉。这里先定位到唯一一行再改；命中多行时拒绝并报错，让问题
	// 显式暴露而不是静默改掉一批账号的密码。
	var ids []int
	if err := DB.Model(&User{}).Where("email = ?", email).Pluck("id", &ids).Error; err != nil {
		return err
	}
	switch len(ids) {
	case 0:
		return errors.New("user not found")
	case 1:
		// 正常路径
	default:
		logger.SysError(fmt.Sprintf(
			"password reset aborted: %d accounts share email %s; refusing to overwrite all of them",
			len(ids), email))
		return errors.New("multiple accounts share this email, please contact support")
	}
	err = DB.Model(&User{}).Where("id = ?", ids[0]).Update("password", hashedPassword).Error
	return err
}

func IsAdmin(userId int) bool {
	if userId == 0 {
		return false
	}
	var user User
	err := DB.Where("id = ?", userId).Select("role").Find(&user).Error
	if err != nil {
		logger.SysError("no such user " + err.Error())
		return false
	}
	return user.Role >= common.RoleAdminUser
}

// IsUserEnabled 判断用户现在能不能用（令牌鉴权用，结果会被缓存，见 CacheIsUserEnabled）。
// 子用户还要求主用户是启用状态。用户不存在时返回 false，不报错。
func IsUserEnabled(userId int) (bool, error) {
	if userId == 0 {
		return false, errors.New("user id is empty")
	}
	// 只读要用的列，不读整行，理由见 readRelayUser。
	var user User
	err := readRelayUser([]string{"status"}, func(query *gorm.DB) error {
		user = User{}
		return query.Where("id = ?", userId).Limit(1).Find(&user).Error
	})
	if err != nil {
		return false, err
	}
	return IsAccountUsable(&user)
}

func ValidateAccessToken(token string) (user *User) {
	if token == "" {
		return nil
	}
	token = strings.Replace(token, "Bearer ", "", 1)
	user = &User{}
	if DB.Where("access_token = ?", token).First(user).RowsAffected == 1 {
		return user
	}
	return nil
}

func GetUserQuota(id int) (quota int64, err error) {
	err = DB.Model(&User{}).Where("id = ?", id).Select("quota").Find(&quota).Error
	return quota, err
}

func GetUserUsedQuota(id int) (quota int64, err error) {
	err = DB.Model(&User{}).Where("id = ?", id).Select("used_quota").Find(&quota).Error
	return quota, err
}

func GetUserEmail(id int) (email string, err error) {
	err = DB.Model(&User{}).Where("id = ?", id).Select("email").Find(&email).Error
	return email, err
}

// GetUserGroup 返回计价和选渠用的等级分组。子用户用主用户的分组：读取时取主用户当前的值，
// 所以主用户升级、管理员改分组、等级改名之后，子用户不需要任何同步就跟着变。
// 用户不存在时返回空串，不报错。
func GetUserGroup(id int) (group string, err error) {
	owner, err := billingOwner(id)
	if err != nil {
		return "", err
	}
	return owner.Group, nil
}

func IncreaseUserQuota(id int, quota int64) (err error) {
	if quota < 0 {
		return errors.New("quota cannot be negative")
	}
	if config.BatchUpdateEnabled {
		addNewRecord(BatchUpdateTypeUserQuota, id, quota)
		return nil
	}
	return increaseUserQuota(id, quota)
}

// IncreaseUserQuotaAndGift 同时累加可用余额与累计获赠额。
//
// 用于注册奖励、邀请奖励这类赠送场景 —— gift_quota 的语义是「累计获赠
// 总额」，只加 quota 不加 gift_quota 会让赠额漏记。
//
// 刻意不走 BatchUpdateEnabled 的批量通道：那个机制只处理 quota 一列，
// 无法带上 gift_quota；而赠送是低频操作，直接一条 SQL 更新两列反而更
// 简单、更准确。
func IncreaseUserQuotaAndGift(id int, quota int64) error {
	if id <= 0 || quota <= 0 {
		return nil
	}
	return DB.Model(&User{}).Where("id = ?", id).Updates(map[string]interface{}{
		"quota":      gorm.Expr("quota + ?", quota),
		"gift_quota": gorm.Expr("gift_quota + ?", quota),
	}).Error
}

const (
	// affCodeBaseLength 邀请码初始长度。字符集 62 位，4 位 = 1477 万组合。
	affCodeBaseLength = 4
	// affCodeMaxAttempts 最多尝试次数；每 3 次失败加长一位，
	// 因此最坏情况会尝试到 7 位（62^7 ≈ 3.5 万亿组合）。
	affCodeMaxAttempts = 9
)

// GenerateUniqueAffCode 生成一个当前未被占用的邀请码。
//
// aff_code 列上有 uniqueIndex，而原实现直接用 helper.GetRandomString(4)
// 不做任何检查。按生日问题，62^4 的空间在约 4800 个用户时就有 50% 概率
// 出现碰撞，之后新用户注册会直接因唯一键冲突失败。
//
// 每 3 次失败加长一位，保证用户量增长后仍能拿到可用的码。
//
// 已知的残留竞态：这是「先查再插」，两个并发注册理论上可能选到同一个码，
// 此时靠 uniqueIndex 兜底、后者的 DB.Create 失败。但那要求两次注册在同一
// 瞬间从 1477 万个值里选中同一个，概率可以忽略；相比原实现（用户量到几千
// 就必然频繁碰撞）已是天壤之别。
func GenerateUniqueAffCode() (string, error) {
	length := affCodeBaseLength
	for attempt := 0; attempt < affCodeMaxAttempts; attempt++ {
		if attempt > 0 && attempt%3 == 0 {
			length++
		}
		code := helper.GetRandomString(length)
		var count int64
		if err := DB.Model(&User{}).Where("aff_code = ?", code).Count(&count).Error; err != nil {
			return "", err
		}
		if count == 0 {
			return code, nil
		}
	}
	return "", errors.New("failed to generate a unique aff code")
}

func increaseUserQuota(id int, quota int64) (err error) {
	err = DB.Model(&User{}).Where("id = ?", id).Update("quota", gorm.Expr("quota + ?", quota)).Error
	return err
}

func DecreaseUserQuota(id int, quota int64) (err error) {
	if quota < 0 {
		return errors.New("quota cannot be negative")
	}
	if config.BatchUpdateEnabled {
		addNewRecord(BatchUpdateTypeUserQuota, id, -quota)
		return nil
	}
	return decreaseUserQuota(id, quota)
}

func decreaseUserQuota(id int, quota int64) (err error) {
	err = DB.Model(&User{}).Where("id = ?", id).Update("quota", gorm.Expr("quota - ?", quota)).Error
	return err
}

func GetRootUserEmail() (email string) {
	DB.Model(&User{}).Where("role = ?", common.RoleRootUser).Select("email").Find(&email)
	return email
}

func UpdateUserUsedQuotaAndRequestCount(id int, quota int64) {
	if config.BatchUpdateEnabled {
		addNewRecord(BatchUpdateTypeUsedQuota, id, quota)
		addNewRecord(BatchUpdateTypeRequestCount, id, 1)
		return
	}
	updateUserUsedQuotaAndRequestCount(id, quota, 1)
}

func updateUserUsedQuotaAndRequestCount(id int, quota int64, count int) {
	err := DB.Model(&User{}).Where("id = ?", id).Updates(
		map[string]interface{}{
			"used_quota":    gorm.Expr("used_quota + ?", quota),
			"request_count": gorm.Expr("request_count + ?", count),
		},
	).Error
	if err != nil {
		logger.SysError("failed to update user used quota and request count: " + err.Error())
	}
}

func updateUserUsedQuota(id int, quota int64) {
	err := DB.Model(&User{}).Where("id = ?", id).Updates(
		map[string]interface{}{
			"used_quota": gorm.Expr("used_quota + ?", quota),
		},
	).Error
	if err != nil {
		logger.SysError("failed to update user used quota: " + err.Error())
	}
}

func updateUserRequestCount(id int, count int) {
	err := DB.Model(&User{}).Where("id = ?", id).Update("request_count", gorm.Expr("request_count + ?", count)).Error
	if err != nil {
		logger.SysError("failed to update user request count: " + err.Error())
	}
}

func GetUsernameById(id int) (username string) {
	DB.Model(&User{}).Where("id = ?", id).Select("username").Find(&username)
	return username
}

// CompensateVideoTaskQuota 补偿视频任务失败时的用户配额
// 单条 SQL 同时更新余额、已使用配额和请求次数
func CompensateVideoTaskQuota(userId int, quota int64) error {
	return DB.Model(&User{}).Where("id = ?", userId).Updates(
		map[string]interface{}{
			"quota":         gorm.Expr("quota + ?", quota),
			"used_quota":    gorm.Expr("used_quota - ?", quota),
			"request_count": gorm.Expr("request_count - 1"),
		},
	).Error
}

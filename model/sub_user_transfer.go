package model

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/helper"
	"github.com/songquanpeng/one-api/common/logger"
	"gorm.io/gorm"
)

// 子用户的余额：划拨、回收、清算和流水。设计见 docs/plans/2026-11-30-sub-user-management.md 的 2.4。
//
// 子用户有自己的余额（users.quota），请求扣的是子用户自己的余额，计费代码不知道主用户的存在。
// 这个文件里的函数只在主用户和它名下的子用户之间搬钱：
//   - 每一次搬动都在一个事务里，先锁主用户行，需要时再锁子用户行，顺序固定，互相之间不会死锁；
//   - 出钱的一方用带条件的 UPDATE，钱不够时一行也改不到，整个事务回滚；
//   - 每一次搬动写一条流水（sub_user_transfers），和余额的变化在同一个事务里。
//
// 所以划拨、回收和清算都不改变“主用户余额 + 名下全部子用户余额”的总和。

// 流水的类型。写进库里的值，只能在后面追加，不能改已有的。
const (
	// SubUserTransferAllocate 划拨：主用户 → 子用户。
	SubUserTransferAllocate = 1
	// SubUserTransferReclaim 回收：子用户 → 主用户。
	SubUserTransferReclaim = 2
	// SubUserTransferReclaimDeleted 已删除的子用户剩下的余额：子用户 → 主用户。
	SubUserTransferReclaimDeleted = 3
	// SubUserTransferSettleDebt 清算欠款：主用户补上子用户的负余额，主用户 → 子用户。
	SubUserTransferSettleDebt = 4
	// SubUserTransferRefundClawback 主用户的充值被退款而余额不够扣回，从子用户的余额里扣。这笔钱不回到主用户。
	SubUserTransferRefundClawback = 5
)

// SubUserTransfer 是主用户和子用户之间的一条余额流水。
type SubUserTransfer struct {
	Id        int `json:"id"`
	ParentId  int `json:"parent_id" gorm:"type:int;index"`
	SubUserId int `json:"sub_user_id" gorm:"type:int;index"`
	// Username 是写流水时子用户的用户名。子用户删除后用户名会变，这里留着当时的。
	Username string `json:"username" gorm:"type:varchar(64)"`
	Type     int    `json:"type" gorm:"type:int"`
	// Quota 是搬动的额度，总是正数，方向由 Type 决定。
	Quota int64 `json:"quota" gorm:"type:bigint"`
	// OperatorId 是发起操作的用户；系统自动执行的（清算、退款扣回）为 0。
	OperatorId int    `json:"operator_id" gorm:"type:int"`
	Remark     string `json:"remark" gorm:"type:varchar(255)"`
	CreatedAt  int64  `json:"created_at" gorm:"bigint;index"`
}

var (
	// ErrSubUserInvalidAmount 表示金额不是正数。
	ErrSubUserInvalidAmount = &SubUserError{"The amount must be greater than 0."}
	// ErrSubUserInsufficientBalance 表示主用户的余额不够划拨。
	ErrSubUserInsufficientBalance = &SubUserError{"Your balance is not enough."}
	// ErrSubUserMemberBalanceTooLow 表示要回收的金额超过了子用户的余额。
	ErrSubUserMemberBalanceTooLow = &SubUserError{"The member's balance is lower than this amount."}
	// ErrSubUserNothingToReclaim 表示“全部收回”时子用户没有余额。
	ErrSubUserNothingToReclaim = &SubUserError{"This member has no balance to reclaim."}
	// ErrSubUserBalanceChanged 表示“全部收回”时子用户的余额在读出之后又变了。
	ErrSubUserBalanceChanged = &SubUserError{"The member's balance just changed, please try again."}
)

// SubUserTransferResult 是一次划拨或回收的结果。
type SubUserTransferResult struct {
	Member *SubUserView `json:"member"`
	// OwnerQuota 是主用户在这次操作之后的余额。
	OwnerQuota int64 `json:"owner_quota"`
	// Quota 是这次实际搬动的额度。
	Quota int64 `json:"quota"`
}

// lockOwnedSubUser 锁住主用户名下一个没有删除的子用户行并返回它。调用前必须已经锁住主用户行。
func lockOwnedSubUser(tx *gorm.DB, parentId int, id int) (*User, error) {
	var child User
	err := forUpdate(ownedSubUsers(tx, parentId)).Where("id = ?", id).First(&child).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrSubUserNotFound
	}
	if err != nil {
		return nil, err
	}
	return &child, nil
}

// moveQuotaToSubUser 把 quota 从主用户的余额搬到子用户的余额。主用户的余额不够时返回
// ErrSubUserInsufficientBalance，什么也不改。
func moveQuotaToSubUser(tx *gorm.DB, parentId int, subUserId int, quota int64) error {
	result := tx.Model(&User{}).Where("id = ? AND quota >= ?", parentId, quota).
		Update("quota", gorm.Expr("quota - ?", quota))
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrSubUserInsufficientBalance
	}
	result = ownedSubUsers(tx, parentId).Where("id = ?", subUserId).
		Update("quota", gorm.Expr("quota + ?", quota))
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		// 主用户那一步已经扣了：返回错误，由事务回滚。
		return ErrSubUserNotFound
	}
	return nil
}

// moveQuotaFromSubUser 把 quota 从子用户的余额搬回主用户的余额。子用户的余额不够时返回 notEnough，什么也不改。
func moveQuotaFromSubUser(tx *gorm.DB, parentId int, subUserId int, quota int64, notEnough error) error {
	result := ownedSubUsers(tx, parentId).Where("id = ? AND quota >= ?", subUserId, quota).
		Update("quota", gorm.Expr("quota - ?", quota))
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return notEnough
	}
	result = tx.Model(&User{}).Where("id = ?", parentId).Update("quota", gorm.Expr("quota + ?", quota))
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return fmt.Errorf("owner %d missing while reclaiming quota", parentId)
	}
	return nil
}

func recordSubUserTransfer(tx *gorm.DB, parentId int, child *User, transferType int, quota int64, operatorId int, remark string) error {
	return tx.Create(&SubUserTransfer{
		ParentId:   parentId,
		SubUserId:  child.Id,
		Username:   child.Username,
		Type:       transferType,
		Quota:      quota,
		OperatorId: operatorId,
		Remark:     remark,
		CreatedAt:  helper.GetTimestamp(),
	}).Error
}

// fillSubUserTransferResult 读出这次操作之后子用户和主用户的余额。
func fillSubUserTransferResult(tx *gorm.DB, parentId int, subUserId int, quota int64, result *SubUserTransferResult) error {
	member, err := findOwnedSubUser(tx, parentId, subUserId)
	if err != nil {
		return err
	}
	var owner User
	if err := tx.Select("quota").Where("id = ?", parentId).First(&owner).Error; err != nil {
		return err
	}
	result.Member, result.OwnerQuota, result.Quota = member, owner.Quota, quota
	return nil
}

// refreshQuotaCaches 让余额的变化对转发时的余额检查立即可见。失败只记日志：缓存会自己过期。
func refreshQuotaCaches(userIds ...int) {
	if !common.RedisEnabled || common.RDB == nil {
		return
	}
	for _, id := range userIds {
		if err := CacheUpdateUserQuota2(id); err != nil {
			logger.SysError(fmt.Sprintf("failed to refresh quota cache of user %d: %s", id, err.Error()))
		}
	}
}

// AllocateSubUserQuota 主用户把 quota 划拨给自己名下的一个子用户。
func AllocateSubUserQuota(parentId int, subUserId int, quota int64) (*SubUserTransferResult, error) {
	if !subUserSchemaReady() {
		return nil, ErrSubUserNotReady
	}
	if quota <= 0 {
		return nil, ErrSubUserInvalidAmount
	}
	var result SubUserTransferResult
	var settled []int
	err := DB.Transaction(func(tx *gorm.DB) error {
		if _, err := lockSubUserOwner(tx, parentId); err != nil {
			return err
		}
		var err error
		if settled, err = settleSubUserDebts(tx, parentId); err != nil {
			return err
		}
		child, err := lockOwnedSubUser(tx, parentId, subUserId)
		if err != nil {
			return err
		}
		if err := moveQuotaToSubUser(tx, parentId, child.Id, quota); err != nil {
			return err
		}
		if err := recordSubUserTransfer(tx, parentId, child, SubUserTransferAllocate, quota, parentId, ""); err != nil {
			return err
		}
		return fillSubUserTransferResult(tx, parentId, child.Id, quota, &result)
	})
	if err != nil {
		return nil, err
	}
	refreshQuotaCaches(append(settled, parentId, subUserId)...)
	RecordLog(parentId, LogTypeManage, fmt.Sprintf("Allocated %s to member %s (id %d)", common.LogQuota(quota), result.Member.Username, subUserId))
	RecordLog(subUserId, LogTypeManage, fmt.Sprintf("Received %s from the team owner", common.LogQuota(quota)))
	return &result, nil
}

// ReclaimSubUserQuota 主用户从自己名下的一个子用户收回余额。all 为 true 时收回子用户当前的全部余额，忽略 quota。
//
// 最多收到子用户的余额为 0。子用户正在进行的请求还没有结算，收回之后它的余额可能变成负数；
// 这笔欠款由清算记到主用户头上（见 settleSubUserDebts）。
func ReclaimSubUserQuota(parentId int, subUserId int, quota int64, all bool) (*SubUserTransferResult, error) {
	if !subUserSchemaReady() {
		return nil, ErrSubUserNotReady
	}
	if !all && quota <= 0 {
		return nil, ErrSubUserInvalidAmount
	}
	var result SubUserTransferResult
	var settled []int
	err := DB.Transaction(func(tx *gorm.DB) error {
		if _, err := lockSubUserOwner(tx, parentId); err != nil {
			return err
		}
		var err error
		if settled, err = settleSubUserDebts(tx, parentId); err != nil {
			return err
		}
		child, err := lockOwnedSubUser(tx, parentId, subUserId)
		if err != nil {
			return err
		}
		amount, notEnough := quota, error(ErrSubUserMemberBalanceTooLow)
		if all {
			// 子用户行已经锁住，余额不会再变（SQLite 没有行锁，靠下面带条件的 UPDATE 兜底）。
			amount, notEnough = child.Quota, ErrSubUserBalanceChanged
			if amount <= 0 {
				return ErrSubUserNothingToReclaim
			}
		}
		if err := moveQuotaFromSubUser(tx, parentId, child.Id, amount, notEnough); err != nil {
			return err
		}
		if err := recordSubUserTransfer(tx, parentId, child, SubUserTransferReclaim, amount, parentId, ""); err != nil {
			return err
		}
		return fillSubUserTransferResult(tx, parentId, child.Id, amount, &result)
	})
	if err != nil {
		return nil, err
	}
	refreshQuotaCaches(append(settled, parentId, subUserId)...)
	RecordLog(parentId, LogTypeManage, fmt.Sprintf("Reclaimed %s from member %s (id %d)", common.LogQuota(result.Quota), result.Member.Username, subUserId))
	RecordLog(subUserId, LogTypeManage, fmt.Sprintf("The team owner reclaimed %s", common.LogQuota(result.Quota)))
	return &result, nil
}

// subUsersNeedingSettlement 是“需要清算的子用户”的条件：余额为负的，以及已删除而余额不为 0 的。
const subUsersNeedingSettlement = "(quota < 0 OR (status = ? AND quota <> 0))"

// settleSubUserDebts 清算主用户名下的子用户，返回清算过的子用户 id。调用前必须已经锁住主用户行。
//
// 现有的计费允许余额变成负数（请求结束时才按实际用量扣费；批量更新开启时扣费还会晚几秒落库）。
// 主用户把余额收回之后，子用户还没结算的用量会把它的余额扣成负数：本金收走了，这部分用量没有付钱。
// 规则是子用户的负余额算主用户的欠款：把子用户的余额补到 0，从主用户的余额里扣同样的数，
// 主用户不够时扣成负数（与单个账号透支之后的状态相同，充值后恢复）。
//
// 已删除的子用户不会再有新的请求，但删除之后才到账的结算和退款仍然会改它的余额，
// 所以它的余额只要不为 0（正的或负的）都归到主用户。
func settleSubUserDebts(tx *gorm.DB, parentId int) ([]int, error) {
	if parentId <= 0 {
		return nil, nil
	}
	var ids []int
	err := tx.Model(&User{}).
		Where("parent_id = ? AND "+subUsersNeedingSettlement, parentId, common.UserStatusDeleted).
		Order("id").Pluck("id", &ids).Error
	if err != nil {
		return nil, err
	}
	var settled []int
	for _, id := range ids {
		moved, err := settleOneSubUser(tx, parentId, id, false)
		if err != nil {
			return nil, err
		}
		if moved {
			settled = append(settled, id)
		}
	}
	return settled, nil
}

// settleOneSubUser 清算一个子用户，返回是否动了余额。调用前必须已经锁住主用户行。
//
// 余额为负时记为主用户的欠款。余额为正时，只有这个子用户已经删除、或者 closing 为 true
// （正在被删除，状态还没有改）才收回主用户；没有删除的子用户，正的余额不归清算管。
func settleOneSubUser(tx *gorm.DB, parentId int, id int, closing bool) (bool, error) {
	var child User
	err := forUpdate(tx).Where("id = ? AND parent_id = ?", id, parentId).First(&child).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	balance := child.Quota
	transferType := SubUserTransferSettleDebt
	switch {
	case balance < 0:
	case balance > 0 && (closing || child.Status == common.UserStatusDeleted):
		transferType = SubUserTransferReclaimDeleted
	default:
		// 锁到手的时候已经不需要清算了。
		return false, nil
	}
	// 子用户的余额归零。条件里带着读到的余额：SQLite 没有行锁，余额在读出之后变了就不动它，留给下一次。
	result := tx.Model(&User{}).Where("id = ? AND parent_id = ? AND quota = ?", id, parentId, balance).
		Update("quota", gorm.Expr("quota - ?", balance))
	if result.Error != nil {
		return false, result.Error
	}
	if result.RowsAffected != 1 {
		return false, nil
	}
	// 差额记到主用户头上：balance 为负时主用户出钱，为正时主用户收回。不带条件，主用户可以被扣成负数。
	result = tx.Model(&User{}).Where("id = ?", parentId).Update("quota", gorm.Expr("quota + ?", balance))
	if result.Error != nil {
		return false, result.Error
	}
	if result.RowsAffected != 1 {
		return false, fmt.Errorf("owner %d missing while settling sub-user %d", parentId, id)
	}
	amount := balance
	if amount < 0 {
		amount = -amount
	}
	if err := recordSubUserTransfer(tx, parentId, &child, transferType, amount, 0, ""); err != nil {
		return false, err
	}
	return true, nil
}

// prepareUserDeletion 在删除一个账号的事务里、改掉它的用户名和状态之前调用。
// 返回余额被动过的账号 id，以及这个账号是不是子用户（子用户删除时要另外清掉登录信息，
// 见 deletedSubUserColumns）。
//
//   - 主用户：名下还有没有删除的子用户时拒绝（ErrUserHasSubUsers）。
//   - 子用户：把它剩下的余额归到主用户（正的收回，负的记为主用户的欠款）。放在改名之前做，
//     流水里记下的才是它原来的用户名；和删除在同一个事务里，不会出现删掉了而余额没有回去的情况。
//     删除之后才到账的结算和退款由定时清算处理。
func prepareUserDeletion(tx *gorm.DB, userId int) (moved []int, subUser bool, err error) {
	var target User
	if err := tx.Where("id = ?", userId).Limit(1).Find(&target).Error; err != nil {
		return nil, false, err
	}
	if target.Id == 0 {
		// 没有这个账号：后面的 UPDATE 改不到任何行。
		return nil, false, nil
	}
	if target.ParentId == 0 {
		return nil, false, ensureNoSubUsersLeft(tx, userId)
	}
	// 先锁主用户行，再锁子用户行，与划拨、回收的加锁顺序相同。
	var owner User
	if err := forUpdate(tx).Where("id = ?", target.ParentId).Limit(1).Find(&owner).Error; err != nil {
		return nil, true, err
	}
	if owner.Id == 0 {
		// 主用户的行不存在（只可能来自直接改库）：余额没有地方可退，留在原处；删除照常进行。
		// 不提前返回的话，下面的清算会因为找不到主用户而报错，这个账号就删不掉了。
		return nil, true, nil
	}
	settled, err := settleOneSubUser(tx, target.ParentId, userId, true)
	if err != nil || !settled {
		return nil, true, err
	}
	return []int{target.ParentId, userId}, true, nil
}

// deletedSubUserColumns 是删除一个子用户时写进它那一行的内容。
//
// 和现有的删除一样是状态层面的：行留在库里，用户名改掉、状态改成已删除。行不能直接删：
// 删除时还没有结算的扣费（进行中的请求、批量更新里还没落库的部分）、日志和流水的归属、
// 异步任务失败后的退款都是按用户 id 找这一行的。
//
// 另外清掉能用来登录的东西，只留 id、余额、归属这些记账用的字段：
//   - 密码清空（空的哈希对不上任何密码）；
//   - access token 换成一个新的随机值而不是清空：这一列有唯一索引，新的值谁也不知道；
//   - 邮箱和第三方登录的账号 id 清空，被删成员的邮箱可以重新注册。
func deletedSubUserColumns() map[string]interface{} {
	return map[string]interface{}{
		"username":     fmt.Sprintf("deleted_%s", helper.GetUUID()),
		"status":       common.UserStatusDeleted,
		"password":     "",
		"access_token": helper.GetUUID(),
		"email":        "",
		"github_id":    "",
		"google_id":    "",
	}
}

// SubUserDeleteResult 是主用户删除一个子用户的结果。
type SubUserDeleteResult struct {
	// Member 是删除之前的子用户：用户名和余额都是删除之前的。
	Member *SubUserView `json:"member"`
	// OwnerQuota 是主用户在删除之后的余额。
	OwnerQuota int64 `json:"owner_quota"`
	// Returned 是随删除归到主用户的额度：正数是收回的余额，负数是替它补上的欠款，0 是没有动余额。
	Returned int64 `json:"returned"`
}

// DeleteSubUser 删除主用户名下的一个子用户。
//
// 在一个事务里：剩下的余额归到主用户（正的收回，负的记为主用户的欠款，写流水），
// 再改名、改状态、清掉登录信息（deletedSubUserColumns）。席位随之空出。
// 它的 API key、控制台和登录立即失效；历史日志和流水保留，主用户仍然可以查。
func DeleteSubUser(parentId int, id int) (*SubUserDeleteResult, error) {
	if !subUserSchemaReady() {
		return nil, ErrSubUserNotReady
	}
	result := &SubUserDeleteResult{}
	err := DB.Transaction(func(tx *gorm.DB) error {
		// 锁的顺序与创建、划拨、回收相同：先主用户，再子用户。
		owner, err := lockSubUserOwner(tx, parentId)
		if err != nil {
			return err
		}
		// 不是自己名下的、已经删除的，到这里就是“找不到”。
		child, err := lockOwnedSubUser(tx, parentId, id)
		if err != nil {
			return err
		}
		result.Member = &SubUserView{
			Id: child.Id, Username: child.Username, DisplayName: child.DisplayName, Email: child.Email,
			Status: child.Status, Quota: child.Quota, UsedQuota: child.UsedQuota, RequestCount: child.RequestCount,
		}
		// 余额先归到主用户，再改名：流水里记下的是它原来的用户名。
		// 余额在读出之后被别的请求改了的话这一步不动它（见 settleOneSubUser），删除照常进行，
		// 留在行上的余额由之后的清算归到主用户。
		if _, err := settleOneSubUser(tx, parentId, id, true); err != nil {
			return err
		}
		// 主用户的行一直被这个事务锁着：前后的差就是这次归过来的额度。
		var ownerQuota int64
		if err := tx.Model(&User{}).Where("id = ?", parentId).Select("quota").Scan(&ownerQuota).Error; err != nil {
			return err
		}
		result.OwnerQuota = ownerQuota
		result.Returned = ownerQuota - owner.Quota
		// 归属条件在 UPDATE 自己的 WHERE 里。
		updated := ownedSubUsers(tx, parentId).Where("id = ?", id).Updates(deletedSubUserColumns())
		if updated.Error != nil {
			return updated.Error
		}
		if updated.RowsAffected != 1 {
			return ErrSubUserNotFound
		}
		return nil
	})
	// 写库报错时也清缓存：报错不一定代表没有写进去。
	InvalidateUserEnabledCache(id)
	if err != nil {
		return nil, err
	}
	refreshQuotaCaches(parentId, id)
	member := result.Member
	switch {
	case result.Returned > 0:
		RecordLog(parentId, LogTypeManage, fmt.Sprintf("Removed member %s (id %d), %s returned to balance", member.Username, member.Id, common.LogQuota(result.Returned)))
	case result.Returned < 0:
		RecordLog(parentId, LogTypeManage, fmt.Sprintf("Removed member %s (id %d), %s charged for its overdraft", member.Username, member.Id, common.LogQuota(-result.Returned)))
	default:
		RecordLog(parentId, LogTypeManage, fmt.Sprintf("Removed member %s (id %d)", member.Username, member.Id))
	}
	RecordLog(member.Id, LogTypeSystem, "Account removed by the team owner")
	return result, nil
}

// subUserClawback 是退款时从一个子用户的余额里扣回的额度。
type subUserClawback struct {
	SubUserId int
	Quota     int64
}

// clawBackFromSubUsers 从主用户名下子用户的余额里扣回最多 amount，返回每个子用户被扣了多少和合计。
//
// 用在主用户的充值被退款（或者它拿到的邀请返现要冲正）、而它自己的余额已经不够扣的时候。
// 没有这一步的话，主用户把余额划给子用户再去退款，钱退回去了，额度却还留在子用户那里照样可以用。
//
// 只动正的余额，按 id 从小到大扣，已删除的子用户剩下的余额也算；不会把谁扣成负数。
// 扣掉的额度不回到主用户：那笔钱已经退给付款人了。每个被扣的子用户写一条流水，remark 里是原因。
// 调用前必须已经锁住主用户行。
func clawBackFromSubUsers(tx *gorm.DB, parentId int, amount int64, remark string) ([]subUserClawback, int64, error) {
	if parentId <= 0 || amount <= 0 {
		return nil, 0, nil
	}
	var ids []int
	err := tx.Model(&User{}).Where("parent_id = ? AND quota > 0", parentId).Order("id").Pluck("id", &ids).Error
	if err != nil {
		return nil, 0, err
	}
	var clawbacks []subUserClawback
	var taken int64
	for _, id := range ids {
		if taken >= amount {
			break
		}
		var child User
		err := forUpdate(tx).Where("id = ? AND parent_id = ?", id, parentId).First(&child).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			continue
		}
		if err != nil {
			return nil, 0, err
		}
		take := min(child.Quota, amount-taken)
		if take <= 0 {
			continue
		}
		// 条件里带着要扣的数：SQLite 没有行锁，余额在读出之后掉到不够了就不动它。
		result := tx.Model(&User{}).Where("id = ? AND parent_id = ? AND quota >= ?", id, parentId, take).
			Update("quota", gorm.Expr("quota - ?", take))
		if result.Error != nil {
			return nil, 0, result.Error
		}
		if result.RowsAffected != 1 {
			continue
		}
		if err := recordSubUserTransfer(tx, parentId, &child, SubUserTransferRefundClawback, take, 0, remark); err != nil {
			return nil, 0, err
		}
		clawbacks = append(clawbacks, subUserClawback{SubUserId: id, Quota: take})
		taken += take
	}
	return clawbacks, taken, nil
}

// logSubUserClawbacks 在事务提交之后，给被扣的子用户和主用户各写一条日志并刷新余额缓存。
// reason 是给用户看的原因，例如 "order X of the team owner was refunded"。
func logSubUserClawbacks(parentId int, clawbacks []subUserClawback, reason string) {
	if len(clawbacks) == 0 {
		return
	}
	var total int64
	ids := make([]int, 0, len(clawbacks)+1)
	for _, clawback := range clawbacks {
		total += clawback.Quota
		ids = append(ids, clawback.SubUserId)
		RecordLog(clawback.SubUserId, LogTypeSystem, fmt.Sprintf("%s was deducted from this account: %s", common.LogQuota(clawback.Quota), reason))
	}
	RecordLog(parentId, LogTypeSystem, fmt.Sprintf("%s was deducted from the balances of team members: %s", common.LogQuota(total), reason))
	refreshQuotaCaches(append(ids, parentId)...)
}

// SettleSubUserDebts 清算一个主用户名下的子用户（见 settleSubUserDebts）。没有需要清算的时候只做一次查询。
func SettleSubUserDebts(parentId int) error {
	if parentId <= 0 || !subUserSchemaReady() {
		return nil
	}
	var pending int64
	err := DB.Model(&User{}).
		Where("parent_id = ? AND "+subUsersNeedingSettlement, parentId, common.UserStatusDeleted).
		Limit(1).Count(&pending).Error
	if err != nil {
		return err
	}
	if pending == 0 {
		return nil
	}
	var settled []int
	err = DB.Transaction(func(tx *gorm.DB) error {
		// 主用户被禁用、被删除时照样清算：欠款是它的。行不存在时没有地方可记，跳过。
		var owner User
		err := forUpdate(tx).Where("id = ?", parentId).First(&owner).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		settled, err = settleSubUserDebts(tx, parentId)
		return err
	})
	if err != nil {
		return err
	}
	if len(settled) > 0 {
		refreshQuotaCaches(append(settled, parentId)...)
		logger.SysLog(fmt.Sprintf("settled balances of sub-users %v to their owner %d", settled, parentId))
	}
	return nil
}

// SettleAllSubUserDebts 清算所有主用户名下的子用户，返回处理了多少个主用户。由主节点定时调用。
// 只扫子用户的行（parent_id > 0，这一列有索引）。
func SettleAllSubUserDebts() (int, error) {
	if !subUserSchemaReady() {
		return 0, nil
	}
	var parentIds []int
	err := DB.Model(&User{}).
		Where("parent_id > 0 AND "+subUsersNeedingSettlement, common.UserStatusDeleted).
		Distinct("parent_id").Order("parent_id").Pluck("parent_id", &parentIds).Error
	if err != nil {
		return 0, err
	}
	for _, parentId := range parentIds {
		if err := SettleSubUserDebts(parentId); err != nil {
			logger.SysError(fmt.Sprintf("failed to settle sub-users of user %d: %s", parentId, err.Error()))
		}
	}
	return len(parentIds), nil
}

// subUserSettlementInterval 是主节点定时清算的间隔。
const subUserSettlementInterval = 10 * time.Minute

// RunSubUserSettlement 定时清算，直到 ctx 结束。只在主节点上启动，多个实例同时清算没有意义。
func RunSubUserSettlement(ctx context.Context) {
	runSubUserSettlement(ctx, subUserSettlementInterval)
}

func runSubUserSettlement(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := SettleAllSubUserDebts(); err != nil {
				logger.SysError("failed to settle sub-user balances: " + err.Error())
			}
		}
	}
}

// ListSubUserTransfers 分页列出主用户的余额流水，新的在前。
// subUserId、transferType 为 0 表示不筛选；时间为 0 表示不限。
func ListSubUserTransfers(parentId int, subUserId int, transferType int, startTimestamp int64, endTimestamp int64, page int, pageSize int) ([]SubUserTransfer, int64, error) {
	if !subUserSchemaReady() {
		return nil, 0, ErrSubUserNotReady
	}
	transfers := make([]SubUserTransfer, 0, pageSize)
	if parentId <= 0 {
		return transfers, 0, nil
	}
	query := DB.Model(&SubUserTransfer{}).Where("parent_id = ?", parentId)
	if subUserId != 0 {
		query = query.Where("sub_user_id = ?", subUserId)
	}
	if transferType != 0 {
		query = query.Where("type = ?", transferType)
	}
	if startTimestamp > 0 {
		query = query.Where("created_at >= ?", startTimestamp)
	}
	if endTimestamp > 0 {
		query = query.Where("created_at <= ?", endTimestamp)
	}
	var total int64
	if err := query.Session(&gorm.Session{}).Count(&total).Error; err != nil {
		return nil, 0, err
	}
	err := query.Session(&gorm.Session{}).Order("id desc").
		Offset((page - 1) * pageSize).Limit(pageSize).Find(&transfers).Error
	if err != nil {
		return nil, 0, err
	}
	return transfers, total, nil
}

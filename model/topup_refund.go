package model

import (
	"errors"
	"fmt"

	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/helper"
	"github.com/songquanpeng/one-api/common/logger"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Checkout 充值（/api/user/stripe/pay）被 Stripe 退款之后扣回额度。
// 方案见 docs/plans/2026-12-01-admin-quota-delta-and-checkout-refund.md 的 2.2。
//
// 另一条充值链路（套餐订单）的退款在 charge_order.go 的 stripeChargeRefund，规则相同，
// 区别是那边不分部分退款和全额退款，这里按退款占扣款的比例扣回。

// TopUpStatusRefunded 是充值订单全额退款之后的状态。部分退款的订单仍然是 "success"。
const TopUpStatusRefunded = "refunded"

var (
	// ErrTopUpOrderNotFound 表示没有这个订单号的充值订单：这笔退款不是 Checkout 充值的。
	ErrTopUpOrderNotFound = errors.New("top-up order not found")
	// ErrTopUpOrderNotCompleted 表示订单还没有入账。退款的事件可能先于支付完成的事件到达，
	// 这时不能处理（额度还没有加上去），要等支付完成之后重试。
	ErrTopUpOrderNotCompleted = errors.New("top-up order is not completed yet")
	// ErrTopUpRefundBalanceChanged 表示扣回的那一刻余额正好被别的请求改了。有行锁的数据库上不会发生；
	// 没有行锁时整个处理回滚，等下一次重试。
	ErrTopUpRefundBalanceChanged = errors.New("the balance changed while the refund was being applied")
)

// TopUpRefund 记一笔充值订单（top_ups）的退款处理到哪了。每个订单最多一行，
// 在第一次处理它的退款时创建。
//
// Stripe 的退款事件带的是累计已退的金额，同一个事件可能重发，几次部分退款的事件也可能乱序到达。
// 每次按累计数算出“应当扣回到多少”，减去这里记的，差额才是这一次要扣的：
// 重发的事件差额是 0，乱序到达的旧事件差额不大于 0，都不会重复扣。
//
// 单独一张表，不往 top_ups 上加列：top_ups 的写入用的是 Save 整个对象，新版本的实例先于
// 主节点启动时会因为列不存在而让下单和入账失败。也不写进 top_ups.other：总览的充值统计
// 用 other 为空来识别真实支付。
type TopUpRefund struct {
	Id      int    `json:"id"`
	TradeNo string `json:"trade_no" gorm:"type:varchar(255);uniqueIndex"`
	UserId  int    `json:"user_id" gorm:"type:int;index"`
	// ChargeAmount 是 Stripe 这笔扣款的总额，AmountRefunded 是累计已退的金额，都是最小货币单位。
	ChargeAmount   int64 `json:"charge_amount" gorm:"type:bigint"`
	AmountRefunded int64 `json:"amount_refunded" gorm:"type:bigint"`
	// QuotaGranted 是这笔订单入账时加的额度。
	QuotaGranted int64 `json:"quota_granted" gorm:"type:bigint"`
	// QuotaDue 是按退款比例累计应当扣回的额度，QuotaRevoked 是累计实际扣回的
	// （充值用户自己的余额，加上从它名下子用户扣的）。两者的差是余额不够而没有扣回的部分。
	QuotaDue     int64 `json:"quota_due" gorm:"type:bigint"`
	QuotaRevoked int64 `json:"quota_revoked" gorm:"type:bigint"`
	// CommissionDue 和 CommissionReversed 同上，针对这笔充值发给邀请人的返现。
	CommissionDue      int64 `json:"commission_due" gorm:"type:bigint"`
	CommissionReversed int64 `json:"commission_reversed" gorm:"type:bigint"`
	CreatedTime        int64 `json:"created_time" gorm:"type:bigint"`
	UpdatedTime        int64 `json:"updated_time" gorm:"type:bigint"`
}

// TopUpRefundResult 是处理一次退款事件的结果。
type TopUpRefundResult struct {
	TradeNo string
	UserId  int
	// Applied 为 false 表示这个事件没有带来要处理的东西：重发的事件、乱序到达的旧事件，
	// 或者订单没有入过账（过期、失败）。
	Applied bool
	// Full 表示累计已经全额退款，订单状态改成了已退款。
	Full bool
	// QuotaDue 是这一次应当扣回的额度，QuotaRevoked 是这一次实际扣回的。
	QuotaDue     int64
	QuotaRevoked int64
	// CommissionReversed 是这一次从邀请人那里实际冲正的返现。
	CommissionReversed int64
}

// topUpGrantedQuota 返回一笔已完成的充值订单入账时加的额度，以及它是不是真实支付。
// 订单上没有存入账的额度，要按入账时的算法重新算。入账的算法变过（见 completeTopUpOrder 的历史）：
//
//   - 管理员补单的订单（other 不为空）：按 amount 折算，不计入累计充值、没有返现；
//   - 2026-08-20 起 Stripe 回调入账的订单：money 是扣手续费后的净额（结算货币），按它折算；
//   - 更早的 Stripe 订单：按 amount 折算，money 里是 Checkout 的实付总额。它用的是展示币种，
//     不一定是美元（日元的订单 money 是一千多），用了优惠码时又比 amount 小。
//
// 后两种靠收据链接区分：这一列是改成按净额入账之后才有的，只有净额入账的路径会写它。
// 没有收据链接的订单分不清是哪一种（净额入账时 Stripe 也可能没给收据），取两种算法里小的那个：
// 算多了会把这笔订单之外的余额扣走，算少了只是少扣，可以人工补。
func topUpGrantedQuota(topUp *TopUp) (quota int64, realPayment bool) {
	byAmount := AmountToQuota(float64(topUp.Amount))
	if topUp.Other != "" {
		return byAmount, false
	}
	byMoney := AmountToQuota(topUp.Money)
	if topUp.ReceiptUrl != "" || byMoney < byAmount {
		return byMoney, true
	}
	return byAmount, true
}

// RefundTopUpOrder 处理一笔 Checkout 充值的退款：chargeAmount 是 Stripe 这笔扣款的总额，
// amountRefunded 是累计已退的金额（都是最小货币单位）。
//
// 按退款占扣款的比例扣回入账的额度，规则与套餐订单的退款相同：
//   - 从充值用户的余额里扣，余额不够时扣到 0 为止，绝不产生负余额；真实支付的订单同时减累计充值；
//   - 它是主用户而自己的余额不够时，剩下的从名下子用户的余额里扣；仍然不够的记为损失；
//   - 冲正这笔充值发给邀请人的返现，同样按比例；
//   - 不重算等级：等级只升不降。
//
// 全额退款时订单状态改成已退款。重发的事件、乱序到达的旧事件不会重复扣（见 TopUpRefund）。
func RefundTopUpOrder(tradeNo string, chargeAmount int64, amountRefunded int64) (*TopUpRefundResult, error) {
	if tradeNo == "" {
		return nil, errors.New("trade number not provided")
	}
	result := &TopUpRefundResult{TradeNo: tradeNo}
	if chargeAmount <= 0 || amountRefunded <= 0 {
		return result, nil
	}
	if amountRefunded > chargeAmount {
		amountRefunded = chargeAmount
	}
	full := amountRefunded >= chargeAmount

	// 子用户的表结构是否就绪要在事务外面问（见 subUserSchemaReady）。没有就绪时不可能有子用户。
	subUsersReady := subUserSchemaReady()
	var fromSubUsers []subUserClawback
	var reversal commissionReversal
	var fromOwnBalance int64
	userMissing := false

	err := DB.Transaction(func(tx *gorm.DB) error {
		var topUp TopUp
		if err := tx.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).
			Where("trade_no = ?", tradeNo).First(&topUp).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrTopUpOrderNotFound
			}
			return err
		}
		result.UserId = topUp.UserId
		switch topUp.Status {
		case "success", TopUpStatusRefunded:
		case "pending":
			return ErrTopUpOrderNotCompleted
		default:
			// 过期、失败的订单没有入过账，没有可扣回的。
			return nil
		}

		// 这张表还不存在时（发布期间新版本的实例先于主节点启动）这里报错，整个处理不做，等重试。
		var progress TopUpRefund
		if err := tx.Where("trade_no = ?", tradeNo).Limit(1).Find(&progress).Error; err != nil {
			return err
		}

		granted, realPayment := topUpGrantedQuota(&topUp)
		due := proportionOf(granted, amountRefunded, chargeAmount)
		toRevoke := due - progress.QuotaDue
		if toRevoke < 0 {
			toRevoke = 0
		}

		var revoked int64
		if toRevoke > 0 {
			// 锁住充值用户这一行：它向子用户划拨时也要先拿这把锁，划拨不会落在“读余额”和“扣余额”之间。
			var user User
			err := forUpdate(tx).Where("id = ?", topUp.UserId).First(&user).Error
			switch {
			case errors.Is(err, gorm.ErrRecordNotFound):
				// 账号的行已经不在了（批量删除是从库里删行）：没有地方可扣，记为损失。
				userMissing = true
			case err != nil:
				return err
			default:
				own := toRevoke
				if user.Quota < own {
					own = user.Quota
				}
				if own < 0 {
					own = 0
				}
				updates := map[string]interface{}{}
				if own > 0 {
					updates["quota"] = gorm.Expr("quota - ?", own)
				}
				if realPayment {
					// 累计充值跟着减（它是等级的依据）；补单的订单当初没有计入，不减。
					topup := toRevoke
					if user.TopupQuota < topup {
						topup = user.TopupQuota
					}
					if topup > 0 {
						updates["topup_quota"] = gorm.Expr("topup_quota - ?", topup)
					}
				}
				if len(updates) > 0 {
					update := tx.Model(&User{}).Where("id = ?", user.Id)
					if own > 0 {
						// 条件里带着“余额至少还有这么多”：余额在读出之后被别的请求扣掉了的话一行也改不到，
						// 不会把余额扣成负数。只减累计充值的时候（余额已经不大于 0）不带这个条件。
						update = update.Where("quota >= ?", own)
					}
					updated := update.Updates(updates)
					if updated.Error != nil {
						return updated.Error
					}
					if updated.RowsAffected != 1 {
						return ErrTopUpRefundBalanceChanged
					}
				}
				fromOwnBalance = own
				revoked = own
				// 自己的余额不够扣：剩下的从名下子用户的余额里扣。否则把充值划给子用户再退款，
				// 钱退回去了，额度却还留在子用户那里照样可以用。
				if shortfall := toRevoke - own; subUsersReady && shortfall > 0 && user.ParentId == 0 {
					var clawed int64
					fromSubUsers, clawed, err = clawBackFromSubUsers(tx, user.Id, shortfall, "refund of top-up "+tradeNo)
					if err != nil {
						return err
					}
					revoked += clawed
				}
			}
		}

		// 冲正这笔充值产生的邀请返现，防“充值、拿返现、退款”套利。
		var commissionDue int64
		var err error
		reversal, commissionDue, err = reverseCommissionUpTo(tx, tradeNo, amountRefunded, chargeAmount, progress.CommissionDue, subUsersReady)
		if err != nil {
			return err
		}

		statusChanged := full && topUp.Status != TopUpStatusRefunded
		if toRevoke == 0 && commissionDue == progress.CommissionDue && !statusChanged {
			// 重发的事件，或者乱序到达的旧事件：没有新的要处理。
			// （返现这一次有扣回的话，commissionDue 一定比记着的大，不用单独判断。）
			return nil
		}

		now := helper.GetTimestamp()
		if progress.Id == 0 {
			progress = TopUpRefund{TradeNo: tradeNo, UserId: topUp.UserId, CreatedTime: now}
		}
		// 走到这里的事件都比已经处理过的更新（见上面的判断），累计数只会变大。
		progress.ChargeAmount = chargeAmount
		progress.AmountRefunded = amountRefunded
		progress.QuotaGranted = granted
		progress.QuotaDue += toRevoke
		progress.QuotaRevoked += revoked
		progress.CommissionDue = commissionDue
		progress.CommissionReversed += reversal.Reversed
		progress.UpdatedTime = now
		if err := tx.Save(&progress).Error; err != nil {
			return err
		}
		if statusChanged {
			// 只写状态这一列。
			if err := tx.Model(&TopUp{}).Where("id = ?", topUp.Id).Update("status", TopUpStatusRefunded).Error; err != nil {
				return err
			}
		}

		result.Applied = true
		result.Full = full
		result.QuotaDue = toRevoke
		result.QuotaRevoked = revoked
		result.CommissionReversed = reversal.Reversed
		return nil
	})
	if err != nil {
		return nil, err
	}
	if !result.Applied {
		return result, nil
	}

	// 以下都在事务提交之后做：日志和 Redis 都不参与事务回滚。
	if result.QuotaRevoked < result.QuotaDue {
		reason := "balance insufficient"
		if userMissing {
			reason = "the account no longer exists"
		}
		logger.SysError(fmt.Sprintf("refund for top-up %s: revoked %d of %d quota from user %d (%s)",
			tradeNo, result.QuotaRevoked, result.QuotaDue, result.UserId, reason))
	}
	if result.QuotaDue > 0 && !userMissing {
		kind := "partially refunded"
		if result.Full {
			kind = "refunded"
		}
		RecordLog(result.UserId, LogTypeTopup, fmt.Sprintf("Top-up %s was %s, %s deducted from the balance",
			tradeNo, kind, common.LogQuota(fromOwnBalance)))
		if err := CacheUpdateUserQuota2(result.UserId); err != nil {
			logger.SysError("failed to refresh quota cache after refund: " + err.Error())
		}
	}
	logSubUserClawbacks(result.UserId, fromSubUsers, fmt.Sprintf("top-up %s of the team owner was refunded", tradeNo))
	if reversal.InviterId > 0 && reversal.Reversed > 0 {
		RecordLog(reversal.InviterId, LogTypeAffCommission, fmt.Sprintf(
			"referral commission reversed %s due to top-up %s refund",
			common.LogQuota(reversal.Reversed), tradeNo))
		if err := CacheUpdateUserQuota2(reversal.InviterId); err != nil {
			logger.SysError("failed to refresh inviter quota cache after refund: " + err.Error())
		}
	}
	logSubUserClawbacks(reversal.InviterId, reversal.FromSubUsers, fmt.Sprintf("the referral commission of top-up %s was reversed", tradeNo))
	return result, nil
}

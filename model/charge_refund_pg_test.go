package model

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/stripe/stripe-go/v78"
)

// 套餐订单的退款回调收到不是这条链路的扣款（没有我们的订单号和用户 id）时不报错。
// 这只在 PostgreSQL 上测得出来：拿空串去和整数的 user_id 比较，PostgreSQL 报类型错误，SQLite 不报。
func TestPGChargeRefundWithoutOurMetadata(t *testing.T) {
	db := newPGTestDB(t, &User{}, &GroupConfig{}, &SubUserTransfer{}, &Log{}, &Option{}, &ChargeOrder{}, &AffCommissionRecord{})
	buyer := addTestUser(t, db, 0, "buyer", withQuota(1000))
	require.NoError(t, db.Create(&ChargeOrder{UserId: buyer.Id, AppOrderId: "order-pg-1", Status: StatusMap["success"], Amount: 1}).Error)

	for name, metadata := range map[string]map[string]string{
		"没有 metadata": nil,
		"用户 id 是空串":   {"appOrderId": "order-pg-1", "userId": ""},
		"用户 id 不是数字":  {"appOrderId": "order-pg-1", "userId": "abc"},
	} {
		require.NoError(t, stripeChargeRefund(&stripe.Charge{Status: "succeeded", Metadata: metadata}), name)
	}
	var order ChargeOrder
	require.NoError(t, db.First(&order, "app_order_id = ?", "order-pg-1").Error)
	require.Equal(t, StatusMap["success"], order.Status)
	require.EqualValues(t, 1000, quotaOf(t, db, buyer.Id))
}

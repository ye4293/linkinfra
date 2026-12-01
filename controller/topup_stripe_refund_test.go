package controller

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/config"
	"github.com/songquanpeng/one-api/model"
	"github.com/stretchr/testify/require"
	"github.com/stripe/stripe-go/v78"
	"github.com/stripe/stripe-go/v78/webhook"
	"gorm.io/gorm"
)

// /api/stripe/webhook 收到 charge.refunded 时的处理（Checkout 充值的退款）。
// 扣回的规则在 model/topup_refund_test.go 里测，这里测的是 webhook 这一层：
// 验签、从事件里取出扣款、按 PaymentIntent 找到订单号、哪些情况回 200、哪些回 503 让 Stripe 重试。
//
// 事件用 stripe-go 自带的工具签名，走真实的验签；“按 PaymentIntent 查 Checkout 会话”
// 换成测试替身，不请求 Stripe。

const refundWebhookSecret = "whsec_test_refund"

type refundWebhookEnv struct {
	t      *testing.T
	db     *gorm.DB
	router *gin.Engine
	// sessions 是替身里“PaymentIntent 对应的订单号”；lookups 记下每一次查询。
	sessions  map[string]string
	lookupErr error
	lookups   []string
}

func newRefundWebhookEnv(t *testing.T) *refundWebhookEnv {
	t.Helper()
	return newRefundWebhookEnvWith(t, &model.TopUpRefund{})
}

// newRefundWebhookEnvWith 建退款 webhook 的测试环境。progressTable 不给时不建记录退款进度的表：
// 发布期间新版本的实例先于主节点启动时，看到的库就是这样。
func newRefundWebhookEnvWith(t *testing.T, progressTable ...interface{}) *refundWebhookEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db := setupTestDB(t)
	require.NoError(t, db.AutoMigrate(append([]interface{}{&model.TopUp{}, &model.GroupConfig{},
		&model.SubUserTransfer{}, &model.AffCommissionRecord{}, &model.Option{}}, progressTable...)...))
	require.NoError(t, db.Create(&model.GroupConfig{GroupKey: "Start", DisplayName: "Start", Discount: 1}).Error)

	env := &refundWebhookEnv{t: t, db: db, sessions: map[string]string{}}
	oldSecret, oldPerUnit, oldLookup := config.StripeWebhookSecret, config.QuotaPerUnit, lookupStripeTradeNo
	config.StripeWebhookSecret, config.QuotaPerUnit = refundWebhookSecret, 500000
	lookupStripeTradeNo = func(paymentIntentId string) (string, error) {
		env.lookups = append(env.lookups, paymentIntentId)
		if env.lookupErr != nil {
			return "", env.lookupErr
		}
		return env.sessions[paymentIntentId], nil
	}
	t.Cleanup(func() {
		config.StripeWebhookSecret, config.QuotaPerUnit, lookupStripeTradeNo = oldSecret, oldPerUnit, oldLookup
	})
	env.router = gin.New()
	env.router.POST("/api/stripe/webhook", StripeWebhook)
	return env
}

// addPayer 建一个用户，并让它用 Checkout 充一笔 10 美元（净额 9.70 美元），订单号 tradeNo。
// 返回用户 id 和入账的额度。
func (env *refundWebhookEnv) addPayer(name string, tradeNo string) (int, int64) {
	env.t.Helper()
	user := model.User{
		Username: name, Password: "x", DisplayName: name, Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, AccessToken: "at-" + name, AffCode: "aff-" + name, Group: "Start",
	}
	require.NoError(env.t, env.db.Create(&user).Error)
	require.NoError(env.t, model.CreateStripeTopUp(user.Id, 10, tradeNo))
	require.NoError(env.t, model.CompleteStripeTopUpFromCheckout(tradeNo, 970, "usd", ""))
	granted := env.quota(user.Id)
	require.EqualValues(env.t, 4850000, granted)
	return user.Id, granted
}

func (env *refundWebhookEnv) quota(userId int) int64 {
	env.t.Helper()
	var user model.User
	require.NoError(env.t, env.db.First(&user, "id = ?", userId).Error)
	return user.Quota
}

func (env *refundWebhookEnv) orderStatus(tradeNo string) string {
	env.t.Helper()
	var topUp model.TopUp
	require.NoError(env.t, env.db.Where("trade_no = ?", tradeNo).First(&topUp).Error)
	return topUp.Status
}

func (env *refundWebhookEnv) refundRows() int64 {
	env.t.Helper()
	var count int64
	require.NoError(env.t, env.db.Model(&model.TopUpRefund{}).Count(&count).Error)
	return count
}

// chargeRefunded 是一个 charge.refunded 事件的内容。charge 里的字段可以用 overrides 改掉或加上。
func chargeRefunded(paymentIntent interface{}, amount int64, refunded int64, overrides map[string]interface{}) []byte {
	charge := map[string]interface{}{
		"id": "ch_test", "object": "charge", "status": "succeeded", "currency": "usd",
		"amount": amount, "amount_refunded": refunded, "refunded": refunded >= amount,
		"payment_intent": paymentIntent,
	}
	for key, value := range overrides {
		charge[key] = value
	}
	payload, _ := json.Marshal(map[string]interface{}{
		"id": "evt_test", "object": "event", "api_version": "2024-04-10", "type": "charge.refunded",
		"data": map[string]interface{}{"object": charge},
	})
	return payload
}

// post 把事件发给 webhook，返回 HTTP 状态码。secret 是签名用的密钥。
func (env *refundWebhookEnv) post(payload []byte, secret string) int {
	env.t.Helper()
	signed := webhook.GenerateTestSignedPayload(&webhook.UnsignedPayload{Payload: payload, Secret: secret})
	request := httptest.NewRequest(http.MethodPost, "/api/stripe/webhook", bytes.NewReader(payload))
	request.Header.Set("Stripe-Signature", signed.Header)
	recorder := httptest.NewRecorder()
	env.router.ServeHTTP(recorder, request)
	return recorder.Code
}

// 退款事件：按 PaymentIntent 找到订单，按比例扣回；重发不重复扣；全额后订单变成已退款。
func TestStripeWebhookChargeRefunded(t *testing.T) {
	env := newRefundWebhookEnv(t)
	userId, granted := env.addPayer("payer", "ref_trade_1")
	env.sessions["pi_1"] = "ref_trade_1"

	// 扣款 10.00 美元，退了 2.50 美元。
	require.Equal(t, http.StatusOK, env.post(chargeRefunded("pi_1", 1000, 250, nil), refundWebhookSecret))
	require.Equal(t, []string{"pi_1"}, env.lookups, "用事件里的 PaymentIntent 去查订单号")
	require.EqualValues(t, granted-granted/4, env.quota(userId))
	require.Equal(t, "success", env.orderStatus("ref_trade_1"))

	// Stripe 重发同一个事件：仍然回 200，不重复扣。
	require.Equal(t, http.StatusOK, env.post(chargeRefunded("pi_1", 1000, 250, nil), refundWebhookSecret))
	require.EqualValues(t, granted-granted/4, env.quota(userId))

	// 全部退完。事件里的 payment_intent 是展开的对象时同样认得。
	expanded := map[string]interface{}{"id": "pi_1", "object": "payment_intent"}
	require.Equal(t, http.StatusOK, env.post(chargeRefunded(expanded, 1000, 1000, nil), refundWebhookSecret))
	require.Zero(t, env.quota(userId))
	require.Equal(t, model.TopUpStatusRefunded, env.orderStatus("ref_trade_1"))
	require.EqualValues(t, 1, env.refundRows())
	require.Equal(t, []string{"pi_1", "pi_1", "pi_1"}, env.lookups)
}

// 不是 Checkout 充值的扣款、没有可处理内容的事件：回 200，不动任何数据。
func TestStripeWebhookChargeRefundedIgnoresOtherCharges(t *testing.T) {
	env := newRefundWebhookEnv(t)
	userId, granted := env.addPayer("payer", "ref_trade_1")
	env.sessions["pi_1"] = "ref_trade_1"
	env.sessions["pi_other"] = "order-of-another-pipeline"

	cases := []struct {
		name    string
		payload []byte
		// lookup 表示这个事件会不会去查订单号。
		lookup bool
	}{
		{"找不到 Checkout 会话", chargeRefunded("pi_unknown", 1000, 1000, nil), true},
		{"订单号不是 Checkout 充值的（套餐订单的扣款）", chargeRefunded("pi_other", 1000, 1000, nil), true},
		{"没有 payment_intent", chargeRefunded(nil, 1000, 1000, nil), false},
		{"扣款没有成功", chargeRefunded("pi_1", 1000, 1000, map[string]interface{}{"status": "failed"}), false},
		{"退款金额是 0", chargeRefunded("pi_1", 1000, 0, nil), false},
		{"扣款金额是 0", chargeRefunded("pi_1", 0, 500, nil), false},
		{"payment_intent 是展开的对象但没有 id", chargeRefunded(map[string]interface{}{"object": "payment_intent"}, 1000, 1000, nil), false},
	}
	for _, tc := range cases {
		env.lookups = nil
		require.Equal(t, http.StatusOK, env.post(tc.payload, refundWebhookSecret), tc.name)
		require.Equal(t, tc.lookup, len(env.lookups) == 1, tc.name)
		require.EqualValues(t, granted, env.quota(userId), tc.name)
		require.Equal(t, "success", env.orderStatus("ref_trade_1"), tc.name)
		require.Zero(t, env.refundRows(), tc.name)
	}
}

// 处理不了的时候回 503，让 Stripe 之后重试；重试时能处理了就处理。
func TestStripeWebhookChargeRefundedRetries(t *testing.T) {
	env := newRefundWebhookEnv(t)
	userId, granted := env.addPayer("payer", "ref_trade_1")
	env.sessions["pi_1"] = "ref_trade_1"
	event := chargeRefunded("pi_1", 1000, 1000, nil)

	// 向 Stripe 查会话失败：不知道是哪个订单，不能当成“不是我们的”放过去。
	env.lookupErr = errors.New("stripe is unreachable")
	require.Equal(t, http.StatusServiceUnavailable, env.post(event, refundWebhookSecret))
	require.EqualValues(t, granted, env.quota(userId))
	require.Zero(t, env.refundRows())
	env.lookupErr = nil

	// 订单还没有入账（退款的事件先于支付完成的事件到达）。
	require.NoError(t, model.CreateStripeTopUp(userId, 10, "ref_trade_pending"))
	env.sessions["pi_pending"] = "ref_trade_pending"
	pending := chargeRefunded("pi_pending", 1000, 1000, nil)
	require.Equal(t, http.StatusServiceUnavailable, env.post(pending, refundWebhookSecret))
	require.EqualValues(t, granted, env.quota(userId))
	require.Equal(t, "pending", env.orderStatus("ref_trade_pending"))
	// 支付完成的事件处理之后，重试的退款事件就能处理了。
	require.NoError(t, model.CompleteStripeTopUpFromCheckout("ref_trade_pending", 970, "usd", ""))
	require.EqualValues(t, 2*granted, env.quota(userId))
	require.Equal(t, http.StatusOK, env.post(pending, refundWebhookSecret))
	require.EqualValues(t, granted, env.quota(userId))
	require.Equal(t, model.TopUpStatusRefunded, env.orderStatus("ref_trade_pending"))
}

// 记录进度的表还不存在（发布期间新版本的实例先于主节点启动）：503，不动数据；表建好之后重试就能处理。
func TestStripeWebhookChargeRefundedBeforeProgressTableExists(t *testing.T) {
	env := newRefundWebhookEnvWith(t)
	require.False(t, env.db.Migrator().HasTable(&model.TopUpRefund{}))
	userId, granted := env.addPayer("payer", "ref_trade_1")
	env.sessions["pi_1"] = "ref_trade_1"
	event := chargeRefunded("pi_1", 1000, 1000, nil)

	for i := 0; i < 2; i++ {
		require.Equal(t, http.StatusServiceUnavailable, env.post(event, refundWebhookSecret))
		require.EqualValues(t, granted, env.quota(userId))
		require.Equal(t, "success", env.orderStatus("ref_trade_1"))
	}
	// 主节点建好表之后，重试的事件就能处理了。
	require.NoError(t, env.db.AutoMigrate(&model.TopUpRefund{}))
	require.Equal(t, http.StatusOK, env.post(event, refundWebhookSecret))
	require.Zero(t, env.quota(userId))
	require.Equal(t, model.TopUpStatusRefunded, env.orderStatus("ref_trade_1"))
	require.EqualValues(t, 1, env.refundRows())
}

// 事件里只取用得到的几项。别的字段长什么样不影响处理；用得到的字段解不出来时回 503，
// 让 Stripe 重试、它的后台也看得到，而不是回 200 把这笔退款悄悄丢掉。
func TestStripeWebhookChargeRefundedDecoding(t *testing.T) {
	env := newRefundWebhookEnv(t)
	userId, granted := env.addPayer("payer", "ref_trade_1")
	env.sessions["pi_1"] = "ref_trade_1"

	// 用得到的字段解不出来：503，不查订单，不动数据。
	for name, payload := range map[string][]byte{
		"扣款金额不是数字":           chargeRefunded("pi_1", 1000, 1000, map[string]interface{}{"amount": "not a number"}),
		"已退金额不是数字":           chargeRefunded("pi_1", 1000, 1000, map[string]interface{}{"amount_refunded": []int{1}}),
		"状态不是字符串":            chargeRefunded("pi_1", 1000, 1000, map[string]interface{}{"status": 1}),
		"payment_intent 是数字": chargeRefunded(12345, 1000, 1000, nil),
	} {
		env.lookups = nil
		require.Equal(t, http.StatusServiceUnavailable, env.post(payload, refundWebhookSecret), name)
		require.Empty(t, env.lookups, name)
		require.EqualValues(t, granted, env.quota(userId), name)
		require.Equal(t, "success", env.orderStatus("ref_trade_1"), name)
		require.Zero(t, env.refundRows(), name)
	}

	// 用不到的字段和 stripe-go 的结构体对不上（事件的 API 版本可以和 stripe-go 的不一样）：照常处理。
	// 整个事件解到 stripe-go 的 Charge 里的话，这样的事件一个都解不出来。
	odd := chargeRefunded("pi_1", 1000, 500, map[string]interface{}{
		"payment_method_details": map[string]interface{}{"card": map[string]interface{}{"exp_month": "12", "exp_year": "2030"}},
		"a_field_added_later":    map[string]interface{}{"anything": []int{1, 2, 3}},
	})
	require.Error(t, json.Unmarshal(chargeObjectOf(t, odd), new(stripe.Charge)), "测试的前提：stripe-go 的结构体解不了这个事件")
	require.Equal(t, http.StatusOK, env.post(odd, refundWebhookSecret))
	require.EqualValues(t, granted-granted/2, env.quota(userId))
	require.EqualValues(t, 1, env.refundRows())
}

// chargeObjectOf 取出事件里的 data.object。
func chargeObjectOf(t *testing.T, payload []byte) []byte {
	t.Helper()
	var event struct {
		Data struct {
			Object json.RawMessage `json:"object"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(payload, &event))
	return event.Data.Object
}

// 按 PaymentIntent 查订单号：运行项目里安装的 stripe-go 的代码，把它的接口地址指向本地的
// 假服务器，核对它实际发出的请求和对响应的解析。响应的内容是按 stripe-go 的类型写的，
// 不是真实的 Stripe 返回的；真实的返回要上线之后用一笔真实的退款确认。
func TestLookupStripeTradeNoRequest(t *testing.T) {
	type seen struct {
		Method, Path, PaymentIntent, Limit, Authorization string
	}
	var requests []seen
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		requests = append(requests, seen{r.Method, r.URL.Path, query.Get("payment_intent"), query.Get("limit"), r.Header.Get("Authorization")})
		w.Header().Set("Content-Type", "application/json")
		switch query.Get("payment_intent") {
		case "pi_found":
			_, _ = w.Write([]byte(`{"object":"list","url":"/v1/checkout/sessions","has_more":false,"data":[
				{"id":"cs_test_1","object":"checkout.session","client_reference_id":"ref_abc","payment_intent":"pi_found","status":"complete"}]}`))
		case "pi_no_reference":
			_, _ = w.Write([]byte(`{"object":"list","url":"/v1/checkout/sessions","has_more":false,"data":[
				{"id":"cs_test_2","object":"checkout.session","client_reference_id":null,"payment_intent":"pi_no_reference"}]}`))
		case "pi_payment_link", "pi_payment_link_expanded":
			link := `"plink_1"`
			if query.Get("payment_intent") == "pi_payment_link_expanded" {
				link = `{"id":"plink_1","object":"payment_link","active":true}`
			}
			_, _ = w.Write([]byte(`{"object":"list","url":"/v1/checkout/sessions","has_more":false,"data":[
				{"id":"cs_test_3","object":"checkout.session","client_reference_id":"ref_typed_by_the_payer","payment_link":` + link + `}]}`))
		case "pi_error":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":{"type":"api_error","message":"boom"}}`))
		default:
			_, _ = w.Write([]byte(`{"object":"list","url":"/v1/checkout/sessions","has_more":false,"data":[]}`))
		}
	}))
	t.Cleanup(server.Close)

	oldKey, oldConfigKey := stripe.Key, config.StripeApiSecret
	config.StripeApiSecret = "sk_test_lookup"
	stripe.SetBackend(stripe.APIBackend, stripe.GetBackendWithConfig(stripe.APIBackend, &stripe.BackendConfig{
		URL:               stripe.String(server.URL),
		MaxNetworkRetries: stripe.Int64(0),
		LeveledLogger:     &stripe.LeveledLogger{Level: stripe.LevelNull},
	}))
	t.Cleanup(func() {
		// 设回 nil：下一次用到时 stripe-go 会按默认配置重新建。
		stripe.SetBackend(stripe.APIBackend, nil)
		stripe.Key, config.StripeApiSecret = oldKey, oldConfigKey
	})

	tradeNo, err := lookupStripeTradeNo("pi_found")
	require.NoError(t, err)
	require.Equal(t, "ref_abc", tradeNo)
	require.Equal(t, []seen{{"GET", "/v1/checkout/sessions", "pi_found", "1", "Bearer sk_test_lookup"}}, requests)

	// 没有这个 PaymentIntent 的会话、会话上没有订单号：都是空串，不是错误。
	for _, id := range []string{"pi_unknown", "pi_no_reference"} {
		tradeNo, err = lookupStripeTradeNo(id)
		require.NoError(t, err, id)
		require.Empty(t, tradeNo, id)
	}
	// 套餐订单的 Payment Link 建出来的会话：上面的订单号是付款人自己填的，不算这条链路的订单。
	for _, id := range []string{"pi_payment_link", "pi_payment_link_expanded"} {
		tradeNo, err = lookupStripeTradeNo(id)
		require.NoError(t, err, id)
		require.Empty(t, tradeNo, id)
	}
	// Stripe 报错：返回错误（调用方据此回 503 让 Stripe 重试），不能当成“没有这个会话”。
	tradeNo, err = lookupStripeTradeNo("pi_error")
	require.Error(t, err)
	require.Empty(t, tradeNo)
	require.Len(t, requests, 6)
}

// checkoutSessionEvent 是一个 Checkout 会话的事件（完成或过期）。paymentLink 是会话上的 payment_link：
// 用 API 建的会话是 nil，由 Payment Link 建出来的会话是它的 id（也可能是展开的对象）。
func checkoutSessionEvent(eventType string, tradeNo string, paymentIntent string, paymentLink interface{}) []byte {
	status := "complete"
	if eventType == "checkout.session.expired" {
		status = "expired"
	}
	payload, _ := json.Marshal(map[string]interface{}{
		"id": "evt_session", "object": "event", "api_version": "2024-04-10", "type": eventType,
		"data": map[string]interface{}{"object": map[string]interface{}{
			"id": "cs_test", "object": "checkout.session", "mode": "payment", "status": status,
			"client_reference_id": tradeNo, "payment_intent": paymentIntent, "payment_link": paymentLink,
		}},
	})
	return payload
}

// 套餐订单用的 Payment Link 允许付款人在地址后面自己加 client_reference_id。这样建出来的会话完成时，
// Checkout 充值的 webhook 不能按上面的订单号入账：否则付一次套餐的钱，另一笔没有付款的充值订单也入账了。
// 取净额那一步运行的是项目里安装的 stripe-go 的代码，请求发到本机的假服务器上。
func TestStripeWebhookIgnoresSessionsCreatedByPaymentLinks(t *testing.T) {
	env := newRefundWebhookEnv(t)
	var fetched []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fetched = append(fetched, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		// 扣款 100 美元，净额 97 美元。
		_, _ = w.Write([]byte(`{"id":"pi_any","object":"payment_intent","latest_charge":{"id":"ch_any","object":"charge",
			"receipt_url":"https://pay.example/receipt","balance_transaction":{"id":"txn_any","object":"balance_transaction","net":9700,"currency":"usd"}}}`))
	}))
	t.Cleanup(server.Close)
	oldKey, oldConfigKey := stripe.Key, config.StripeApiSecret
	config.StripeApiSecret = "sk_test_session"
	stripe.SetBackend(stripe.APIBackend, stripe.GetBackendWithConfig(stripe.APIBackend, &stripe.BackendConfig{
		URL:               stripe.String(server.URL),
		MaxNetworkRetries: stripe.Int64(0),
		LeveledLogger:     &stripe.LeveledLogger{Level: stripe.LevelNull},
	}))
	t.Cleanup(func() {
		stripe.SetBackend(stripe.APIBackend, nil)
		stripe.Key, config.StripeApiSecret = oldKey, oldConfigKey
	})

	user := model.User{
		Username: "payer", Password: "x", DisplayName: "payer", Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, AccessToken: "at-payer", AffCode: "aff-payer", Group: "Start",
	}
	require.NoError(t, env.db.Create(&user).Error)
	// 三笔没有付款的充值订单，各 10 美元。
	for _, tradeNo := range []string{"ref_unpaid_1", "ref_unpaid_2", "ref_unpaid_3"} {
		require.NoError(t, model.CreateStripeTopUp(user.Id, 10, tradeNo))
	}

	// 付款人打开套餐的 Payment Link 时加上了 ?client_reference_id=ref_unpaid_1，付了套餐的钱。
	for name, link := range map[string]interface{}{
		"payment_link 是 id":   "plink_plan",
		"payment_link 是展开的对象": map[string]interface{}{"id": "plink_plan", "object": "payment_link"},
	} {
		completed := checkoutSessionEvent("checkout.session.completed", "ref_unpaid_1", "pi_plan", link)
		require.Equal(t, http.StatusOK, env.post(completed, refundWebhookSecret), name)
		require.Zero(t, env.quota(user.Id), "%s：没有入账", name)
		require.Equal(t, "pending", env.orderStatus("ref_unpaid_1"), name)
		require.Empty(t, fetched, "%s：不去取这笔付款的净额", name)
		// 这样的会话过期时，也不把订单标成过期。
		expired := checkoutSessionEvent("checkout.session.expired", "ref_unpaid_1", "", link)
		require.Equal(t, http.StatusOK, env.post(expired, refundWebhookSecret), name)
		require.Equal(t, "pending", env.orderStatus("ref_unpaid_1"), name)
	}

	// 这条链路自己建的会话（payment_link 是 null，或者事件里根本没有这一项）照常入账。
	own := checkoutSessionEvent("checkout.session.completed", "ref_unpaid_1", "pi_own", nil)
	require.Equal(t, http.StatusOK, env.post(own, refundWebhookSecret))
	require.Equal(t, []string{"GET /v1/payment_intents/pi_own"}, fetched)
	require.EqualValues(t, 97*500000, env.quota(user.Id))
	require.Equal(t, "success", env.orderStatus("ref_unpaid_1"))
	legacy := []byte(`{"id":"evt_legacy","object":"event","api_version":"2024-04-10","type":"checkout.session.completed","data":{"object":{
		"id":"cs_legacy","object":"checkout.session","status":"complete","client_reference_id":"ref_unpaid_2","payment_intent":"pi_legacy"}}}`)
	require.Equal(t, http.StatusOK, env.post(legacy, refundWebhookSecret))
	require.EqualValues(t, 2*97*500000, env.quota(user.Id))
	require.Equal(t, "success", env.orderStatus("ref_unpaid_2"))
	// 自己的会话过期：订单标成过期。
	require.Equal(t, http.StatusOK, env.post(checkoutSessionEvent("checkout.session.expired", "ref_unpaid_3", "", nil), refundWebhookSecret))
	require.Equal(t, "expired", env.orderStatus("ref_unpaid_3"))
}

// 签名不对的退款事件：400，不查订单，不动数据。
func TestStripeWebhookChargeRefundedRequiresSignature(t *testing.T) {
	env := newRefundWebhookEnv(t)
	userId, granted := env.addPayer("payer", "ref_trade_1")
	env.sessions["pi_1"] = "ref_trade_1"
	event := chargeRefunded("pi_1", 1000, 1000, nil)

	require.Equal(t, http.StatusBadRequest, env.post(event, "whsec_someone_else"))
	// 没有签名头。
	request := httptest.NewRequest(http.MethodPost, "/api/stripe/webhook", bytes.NewReader(event))
	recorder := httptest.NewRecorder()
	env.router.ServeHTTP(recorder, request)
	require.Equal(t, http.StatusBadRequest, recorder.Code)

	require.Empty(t, env.lookups)
	require.EqualValues(t, granted, env.quota(userId))
	require.Equal(t, "success", env.orderStatus("ref_trade_1"))
	require.Zero(t, env.refundRows())
}

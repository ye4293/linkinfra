package controller

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/songquanpeng/one-api/common/config"
	"github.com/songquanpeng/one-api/common/helper"
	"github.com/songquanpeng/one-api/model"
	"github.com/stripe/stripe-go/v78"
	"github.com/stripe/stripe-go/v78/checkout/session"
	"github.com/stripe/stripe-go/v78/paymentintent"
	"github.com/stripe/stripe-go/v78/webhook"
)

const PaymentMethodStripe = "stripe"

type StripePayRequest struct {
	Amount        int64  `json:"amount"`
	PaymentMethod string `json:"payment_method"`
	SuccessURL    string `json:"success_url,omitempty"`
	CancelURL     string `json:"cancel_url,omitempty"`
}

func getStripeAvailability() (bool, string) {
	if !config.StripePaymentEnabled {
		return false, "Stripe payments are not enabled."
	}
	if config.StripeApiSecret == "" {
		return false, "Stripe API Secret is not configured."
	}
	if config.StripeWebhookSecret == "" {
		return false, "Stripe Webhook Secret is not configured."
	}
	if config.StripePriceId == "" {
		return false, "Stripe Price ID is not configured."
	}
	return true, ""
}

func genStripeTradeNo(userId int) string {
	raw := fmt.Sprintf("one-api-ref-%d-%d-%s", userId, time.Now().UnixMilli(), helper.GetRandomString(6))
	hash := sha256.Sum256([]byte(raw))
	return "ref_" + fmt.Sprintf("%x", hash[:16])
}

func RequestStripePay(c *gin.Context) {
	var req StripePayRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusOK, gin.H{"success": false, "message": "Invalid parameters."})
		return
	}

	enabled, reason := getStripeAvailability()
	if !enabled {
		c.JSON(http.StatusOK, gin.H{"success": false, "message": reason})
		return
	}

	if req.PaymentMethod == "" {
		req.PaymentMethod = PaymentMethodStripe
	}
	if req.PaymentMethod != PaymentMethodStripe {
		c.JSON(http.StatusOK, gin.H{"success": false, "message": "Unsupported payment method."})
		return
	}
	if req.Amount < int64(config.StripeMinTopUp) {
		c.JSON(http.StatusOK, gin.H{"success": false, "message": fmt.Sprintf("Minimum top-up amount is %d.", config.StripeMinTopUp)})
		return
	}
	if req.Amount > 10000 {
		c.JSON(http.StatusOK, gin.H{"success": false, "message": "Top-up amount cannot exceed 10,000."})
		return
	}

	userId := c.GetInt("id")

	// 防 pending 堆积：该用户未完成订单过多则拒绝（阈值 5），避免反复点击
	// 或脚本刷出大量 pending 订单。按 user_id 限制，不靠 IP，换代理也绕不过。
	// 查询失败时 fail open（记日志继续），不阻断正常充值可用性。
	pendingCount, pendingErr := model.CountPendingTopUp(userId)
	if pendingErr == nil && pendingCount >= 5 {
		c.JSON(http.StatusOK, gin.H{"success": false, "message": "You have too many pending payments. Please complete them or try again later."})
		return
	} else if pendingErr != nil {
		log.Printf("查询用户 %d pending 订单数失败，放行创建: %v\n", userId, pendingErr)
	}

	tradeNo := genStripeTradeNo(userId)

	payLink, err := genStripeCheckoutLink(tradeNo, req.Amount, req.SuccessURL, req.CancelURL)
	if err != nil {
		log.Printf("创建 Stripe Checkout 失败: %v\n", err)
		c.JSON(http.StatusOK, gin.H{"success": false, "message": "Failed to initiate payment."})
		return
	}

	if err := model.CreateStripeTopUp(userId, req.Amount, tradeNo); err != nil {
		c.JSON(http.StatusOK, gin.H{"success": false, "message": "Failed to create order."})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data": gin.H{
			"pay_link": payLink,
		},
	})
}

func genStripeCheckoutLink(referenceId string, amount int64, successURL string, cancelURL string) (string, error) {
	if !strings.HasPrefix(config.StripeApiSecret, "sk_") && !strings.HasPrefix(config.StripeApiSecret, "rk_") {
		return "", fmt.Errorf("invalid Stripe API key")
	}

	stripe.Key = config.StripeApiSecret

	
	if config.FrontendServerAddress != "" {
		successURL = config.FrontendServerAddress + "/dashboard/topup?paid=1"
		cancelURL = config.FrontendServerAddress + "/dashboard/topup"
	}else if config.ServerAddress != "" {
		successURL = config.ServerAddress + "/dashboard/topup?paid=1"
		cancelURL = config.ServerAddress + "/dashboard/topup"
	}

	params := &stripe.CheckoutSessionParams{
		ClientReferenceID: stripe.String(referenceId),
		SuccessURL:        stripe.String(successURL),
		CancelURL:         stripe.String(cancelURL),
		LineItems: []*stripe.CheckoutSessionLineItemParams{
			{
				Price:    stripe.String(config.StripePriceId),
				Quantity: stripe.Int64(amount),
			},
		},
		Mode:                stripe.String(string(stripe.CheckoutSessionModePayment)),
		AllowPromotionCodes: stripe.Bool(config.StripePromotionCodesEnabled),
	}

	params.CustomerCreation = stripe.String(string(stripe.CheckoutSessionCustomerCreationAlways))

	result, err := session.New(params)
	if err != nil {
		return "", err
	}

	return result.URL, nil
}

func StripeWebhook(c *gin.Context) {
	// 没配置签名密钥时一律拒绝：空密钥照样能算出签名，谁都可以伪造事件。
	if config.StripeWebhookSecret == "" {
		log.Printf("Stripe Webhook 被拒绝：未配置 StripeWebhookSecret\n")
		c.AbortWithStatus(http.StatusServiceUnavailable)
		return
	}
	payload, err := io.ReadAll(io.LimitReader(c.Request.Body, model.StripeWebhookMaxBody+1))
	if err != nil {
		log.Printf("读取 Stripe Webhook 请求体失败: %v\n", err)
		c.AbortWithStatus(http.StatusServiceUnavailable)
		return
	}
	if len(payload) > model.StripeWebhookMaxBody {
		c.AbortWithStatus(http.StatusRequestEntityTooLarge)
		return
	}

	signature := c.GetHeader("Stripe-Signature")
	event, err := webhook.ConstructEventWithOptions(payload, signature, config.StripeWebhookSecret, webhook.ConstructEventOptions{
		IgnoreAPIVersionMismatch: true,
	})
	if err != nil {
		log.Printf("Stripe Webhook 验签失败: %v\n", err)
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}

	switch event.Type {
	case stripe.EventTypeCheckoutSessionCompleted:
		if err := stripeSessionCompleted(event); err != nil {
			// 返回非 2xx 让 Stripe 重试（拿不到净额、入账失败等）。
			// 已完成的订单重试时由 status != pending 幂等早退，不会重复加额度。
			log.Printf("Stripe Webhook 处理失败，将重试: %v\n", err)
			c.AbortWithStatus(http.StatusServiceUnavailable)
			return
		}
	case stripe.EventTypeCheckoutSessionExpired:
		stripeSessionExpired(event)
	case stripe.EventTypeChargeRefunded:
		if err := stripeChargeRefunded(event); err != nil {
			// 返回非 2xx 让 Stripe 重试（查不到会话、支付完成的事件还没有处理、扣回失败等）。
			// 已经处理过的退款重试时差额是 0，不会重复扣（见 model.TopUpRefund）。
			log.Printf("Stripe 退款处理失败，将重试: %v\n", err)
			c.AbortWithStatus(http.StatusServiceUnavailable)
			return
		}
	default:
		log.Printf("不支持的 Stripe Webhook 事件类型: %s\n", event.Type)
	}

	c.Status(http.StatusOK)
}

// lookupStripeTradeNo 按 PaymentIntent 找到 Checkout 会话，返回创建会话时带上的订单号
// （client_reference_id，也就是 top_ups.trade_no）。找不到会话时返回空串。
//
// 退款事件里是这笔扣款（Charge），上面没有订单号，充值订单上也没有存 PaymentIntent 的 id，
// 所以向 Stripe 查一次。是个变量，测试里换成不请求 Stripe 的实现。
var lookupStripeTradeNo = func(paymentIntentId string) (string, error) {
	stripe.Key = config.StripeApiSecret
	params := &stripe.CheckoutSessionListParams{PaymentIntent: stripe.String(paymentIntentId)}
	params.Limit = stripe.Int64(1)
	iter := session.List(params)
	if iter.Next() {
		found := iter.CheckoutSession()
		if found.PaymentLink != nil && found.PaymentLink.ID != "" {
			// 套餐订单的 Payment Link 建出来的会话，不是这条链路的充值（见 fromPaymentLink）。
			return "", nil
		}
		return found.ClientReferenceID, nil
	}
	return "", iter.Err()
}

// fromPaymentLink 判断一个 Checkout 会话的事件是不是由 Payment Link 建出来的会话发的，是的话返回它的 id。
//
// 这条链路的会话是下单时用 API 建的（genStripeCheckoutLink），订单号由我们写在 client_reference_id 里。
// 套餐订单（/api/charge）用的是 Payment Link：它的会话同样会触发 checkout.session.completed，
// 而 Payment Link 的地址允许付款人自己在后面加上 client_reference_id。不排除这种会话的话，付一次套餐的钱，
// 套餐那条链路入账一次，这里又按这笔付款的净额给付款人指定的充值订单入账一次（连同累计充值、等级和邀请返现）。
// 由 Payment Link 建出来的会话带着 payment_link，用 API 建的会话这一项是 null，付款人改不了它。
func fromPaymentLink(event stripe.Event) string {
	return event.GetObjectValue("payment_link")
}

// refundedCharge 是 charge.refunded 事件里的扣款（Charge），只取这里要用的几项。
//
// 不解到 stripe-go 的 Charge 结构体里：那个结构体有上百个字段，而这个 webhook 不要求事件的 API 版本
// 与 stripe-go 的一致（IgnoreAPIVersionMismatch）。任何一个用不到的字段类型对不上，整个事件就解不出来。
type refundedCharge struct {
	ID             string          `json:"id"`
	Status         string          `json:"status"`
	Amount         int64           `json:"amount"`
	AmountRefunded int64           `json:"amount_refunded"`
	PaymentIntent  json.RawMessage `json:"payment_intent"`
}

// paymentIntentId 取出 payment_intent 的 id：事件里它可能是一个 id，也可能是展开的对象；没有时返回空串。
func (charge *refundedCharge) paymentIntentId() (string, error) {
	raw := bytes.TrimSpace(charge.PaymentIntent)
	if len(raw) == 0 || string(raw) == "null" {
		return "", nil
	}
	if raw[0] == '"' {
		var id string
		err := json.Unmarshal(raw, &id)
		return id, err
	}
	var expanded struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &expanded); err != nil {
		return "", err
	}
	return expanded.ID, nil
}

// stripeChargeRefunded 处理 charge.refunded：Checkout 充值被退款之后扣回额度、冲正返现。
// 规则见 model.RefundTopUpOrder。返回错误时 webhook 回非 2xx，Stripe 之后会重试。
//
// 不是这条链路的扣款（套餐订单的扣款也会触发同一个事件）不处理，返回 nil。
func stripeChargeRefunded(event stripe.Event) error {
	var charge refundedCharge
	if err := json.Unmarshal(event.Data.Raw, &charge); err != nil {
		// 只取了几项基本的字段还解不出来：不知道这是不是一笔要扣回的退款。回非 2xx，Stripe 会重试，
		// 它的后台也看得到这个事件一直失败；回 200 的话这笔退款就再也没有人处理了。
		return fmt.Errorf("decode the charge of event %s: %w", event.ID, err)
	}
	if charge.Status != string(stripe.ChargeStatusSucceeded) || charge.Amount <= 0 || charge.AmountRefunded <= 0 {
		return nil
	}
	piId, err := charge.paymentIntentId()
	if err != nil {
		return fmt.Errorf("decode payment_intent of event %s: %w", event.ID, err)
	}
	if piId == "" {
		log.Printf("Stripe 退款事件没有 payment_intent，不是 Checkout 充值: charge=%s\n", charge.ID)
		return nil
	}

	tradeNo, err := lookupStripeTradeNo(piId)
	if err != nil {
		return fmt.Errorf("look up checkout session of %s: %w", piId, err)
	}
	if tradeNo == "" {
		log.Printf("Stripe 退款事件找不到 Checkout 订单号，不处理: payment_intent=%s\n", piId)
		return nil
	}

	LockOrder(tradeNo)
	defer UnlockOrder(tradeNo)

	result, err := model.RefundTopUpOrder(tradeNo, charge.Amount, charge.AmountRefunded)
	if errors.Is(err, model.ErrTopUpOrderNotFound) {
		// 这个订单号不是 Checkout 充值的（例如套餐订单链路的扣款）。
		log.Printf("Stripe 退款事件对应的不是 Checkout 充值订单，不处理: tradeNo=%s\n", tradeNo)
		return nil
	}
	if err != nil {
		return fmt.Errorf("refund top-up %s: %w", tradeNo, err)
	}
	if !result.Applied {
		log.Printf("Stripe 退款事件没有新的要处理: tradeNo=%s, refunded=%d/%d\n", tradeNo, charge.AmountRefunded, charge.Amount)
		return nil
	}
	log.Printf("Stripe 退款已处理: tradeNo=%s, userId=%d, refunded=%d/%d, quota revoked %d of %d, commission reversed %d, full=%v\n",
		tradeNo, result.UserId, charge.AmountRefunded, charge.Amount, result.QuotaRevoked, result.QuotaDue, result.CommissionReversed, result.Full)
	return nil
}

func stripeSessionCompleted(event stripe.Event) error {
	referenceId := event.GetObjectValue("client_reference_id")
	if link := fromPaymentLink(event); link != "" {
		log.Printf("Stripe Checkout 会话来自 Payment Link，不是这条链路的充值，不处理: payment_link=%s, client_reference_id=%s\n", link, referenceId)
		return nil
	}
	status := event.GetObjectValue("status")
	if status != "complete" {
		log.Printf("Stripe Checkout 状态异常: %s, 订单: %s\n", status, referenceId)
		return nil
	}

	if referenceId == "" {
		log.Println("Stripe Webhook 未提供 client_reference_id")
		return nil
	}

	LockOrder(referenceId)
	defer UnlockOrder(referenceId)

	piId := event.GetObjectValue("payment_intent")
	if piId == "" {
		log.Printf("Stripe Webhook 未提供 payment_intent: tradeNo=%s\n", referenceId)
		return errors.New("missing payment_intent")
	}

	// 取扣手续费后的净额（balance_transaction.net）作为额度基准，
	// 而非 Checkout 的 amount_total 毛额。
	netTotal, currency, receiptUrl, err := fetchStripeNetAmount(piId)
	if err != nil {
		log.Printf("Stripe 获取净额失败: %s, payment_intent=%s, 错误: %v\n", referenceId, piId, err)
		return err
	}

	if strings.ToUpper(currency) != "USD" {
		// QuotaPerUnit 按 USD 定义，非 USD 结算需人工核查。不阻断但告警。
		log.Printf("Stripe 结算货币非 USD: %s, tradeNo=%s, 需人工核查\n", currency, referenceId)
	}

	if err := model.CompleteStripeTopUpFromCheckout(referenceId, netTotal, currency, receiptUrl); err != nil {
		log.Printf("Stripe 充值完成失败: %s, 错误: %v\n", referenceId, err)
		return err
	}

	netMajor := model.StripeAmountTotalToMajor(netTotal, currency)
	log.Printf("Stripe 净收入账: %s, %.2f %s\n", referenceId, netMajor, strings.ToUpper(currency))
	return nil
}

// fetchStripeNetAmount 通过 PaymentIntent 取扣手续费后的净额与收据链接。
// 路径：payment_intent → latest_charge → balance_transaction → net；
// charge.receipt_url 同在 latest_charge 上。
// checkout.session.completed 事件对象不含 balance_transaction，需主动检索。
// 异步支付方式下 balance_transaction 可能尚未就绪，此时返回错误让 webhook 重试。
func fetchStripeNetAmount(paymentIntentId string) (netTotal int64, currency string, receiptUrl string, err error) {
	stripe.Key = config.StripeApiSecret

	params := &stripe.PaymentIntentParams{}
	params.AddExpand("latest_charge.balance_transaction")

	pi, err := paymentintent.Get(paymentIntentId, params)
	if err != nil {
		return 0, "", "", err
	}
	if pi.LatestCharge == nil || pi.LatestCharge.BalanceTransaction == nil {
		return 0, "", "", errors.New("balance_transaction not ready")
	}

	bt := pi.LatestCharge.BalanceTransaction
	return bt.Net, string(bt.Currency), pi.LatestCharge.ReceiptURL, nil
}

func stripeSessionExpired(event stripe.Event) {
	referenceId := event.GetObjectValue("client_reference_id")
	if fromPaymentLink(event) != "" {
		// 同 stripeSessionCompleted：这个会话上的订单号是付款人自己填的，不能据此把一笔充值订单标成过期。
		return
	}
	if referenceId == "" {
		log.Println("Stripe Webhook 过期事件未提供订单号")
		return
	}

	LockOrder(referenceId)
	defer UnlockOrder(referenceId)

	if err := model.ExpireStripeTopUp(referenceId); err != nil {
		log.Printf("Stripe 订单过期处理失败: %s, 错误: %v\n", referenceId, err)
		return
	}

	log.Printf("Stripe 订单已过期: %s\n", referenceId)
}

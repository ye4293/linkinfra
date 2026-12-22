package controller

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/songquanpeng/one-api/common/config"
	"github.com/stripe/stripe-go/v78/webhook"
)

// 没配置签名密钥时，Stripe 回调一律拒绝。
//
// 空密钥照样能算出签名：攻击者用空密钥给伪造的“支付成功”事件签名，原实现会验签通过并给订单入账。
func TestStripeWebhooksRejectWhenSecretMissing(t *testing.T) {
	oldEndpoint, oldWebhook := config.StripeEndpointSecret, config.StripeWebhookSecret
	t.Cleanup(func() { config.StripeEndpointSecret, config.StripeWebhookSecret = oldEndpoint, oldWebhook })
	config.StripeEndpointSecret, config.StripeWebhookSecret = "", ""

	payload := []byte(`{"id":"evt_forged","object":"event","type":"payment_intent.succeeded","data":{"object":{"id":"ch_forged","amount":100000,"metadata":{"app_order_id":"order-1"}}}}`)
	forged := webhook.GenerateTestSignedPayload(&webhook.UnsignedPayload{Payload: payload, Secret: ""})

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/api/charge/stripe_callback", StripeCallback)
	r.POST("/api/stripe/webhook", StripeWebhook)

	for _, path := range []string{"/api/charge/stripe_callback", "/api/stripe/webhook"} {
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(forged.Payload))
		req.Header.Set("Stripe-Signature", forged.Header)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusServiceUnavailable {
			t.Errorf("%s: status = %d, want 503", path, w.Code)
		}
	}
}

// 配置了密钥时，用别的密钥（包括空密钥）签的事件验签失败。
func TestStripeChargeCallbackRejectsForeignSignature(t *testing.T) {
	old := config.StripeEndpointSecret
	t.Cleanup(func() { config.StripeEndpointSecret = old })
	config.StripeEndpointSecret = "whsec_real"

	payload := []byte(`{"id":"evt_forged","object":"event","type":"payment_intent.succeeded","data":{"object":{"id":"ch_forged","amount":100000}}}`)
	forged := webhook.GenerateTestSignedPayload(&webhook.UnsignedPayload{Payload: payload, Secret: ""})

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/api/charge/stripe_callback", StripeCallback)
	req := httptest.NewRequest(http.MethodPost, "/api/charge/stripe_callback", bytes.NewReader(forged.Payload))
	req.Header.Set("Stripe-Signature", forged.Header)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", w.Code)
	}
}

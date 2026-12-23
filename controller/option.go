package controller

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/config"
	"github.com/songquanpeng/one-api/common/helper"
	"github.com/songquanpeng/one-api/common/outbound"
	"github.com/songquanpeng/one-api/middleware"
	"github.com/songquanpeng/one-api/model"

	"github.com/gin-gonic/gin"
)

func validateOptionUpdate(option model.Option) string {
	switch option.Key {
	case "CfFileEndpoint", "CfImageEndpoint":
		for _, raw := range strings.Split(option.Value, "\n") {
			if address := strings.TrimSpace(raw); address != "" && outbound.ValidateURL(context.Background(), address) != nil {
				return "Invalid or disallowed outbound address."
			}
		}
	case common.ModelDiscountOption:
		if _, err := common.ParseModelDiscounts(option.Value); err != nil {
			return err.Error()
		}
	case common.AudioDurationPricesOption:
		if _, err := common.ParseAudioDurationPrices(option.Value); err != nil {
			return err.Error()
		}
	case "FeishuWebhookUrls":
		for _, raw := range strings.FieldsFunc(option.Value, func(r rune) bool { return r == ',' || r == '\n' || r == ';' }) {
			if raw = strings.TrimSpace(raw); raw == "" {
				continue
			}
			if err := outbound.ValidateURL(context.Background(), raw); err != nil {
				return "Invalid webhook URL: " + err.Error()
			}
		}
	case "Theme":
		if !config.ValidThemes[option.Value] {
			return "Invalid theme."
		}
	case "GitHubOAuthEnabled":
		if option.Value == "true" && (config.GitHubClientId == "" || config.GitHubClientSecret == "") {
			return "Cannot enable GitHub OAuth before configuring the Client ID and Client Secret."
		}
	case "GoogleOAuthEnabled":
		if option.Value == "true" && (config.GoogleClientId == "" || config.GoogleClientSecret == "") {
			return "Cannot enable Google OAuth before configuring the Client ID and Client Secret."
		}
	case "EmailVerificationEnabled":
		if option.Value != "true" {
			return "Email verification is required for password registration and cannot be disabled."
		}
		if option.Value == "true" && (config.ResendApiKey == "" || config.ResendFrom == "") {
			return "Cannot enable email verification before configuring the Resend API key and sender address."
		}
	case "EmailDomainRestrictionEnabled":
		if option.Value == "true" && len(config.EmailDomainWhitelist) == 0 {
			return "Cannot enable email domain restriction. Please fill in the allowed email domains first."
		}
	case "TurnstileCheckEnabled":
		if option.Value == "true" && (config.TurnstileSiteKey == "" || config.TurnstileSecretKey == "") {
			return "Cannot enable Turnstile verification. Please fill in the Turnstile configuration first."
		}
	case "CryptPaymentEnabled":
		if option.Value == "true" && (config.AddressOut == "" || config.CryptCallbackUrl == "") {
			return "Cannot enable crypto payment. Please fill in the server callback URL and wallet receiving address first."
		}
	case "StripePaymentEnabled":
		if option.Value == "true" && (config.StripeApiSecret == "" || config.StripeWebhookSecret == "" || config.StripePriceId == "") {
			return "Cannot enable Stripe payment. Please fill in the Stripe API Secret, Webhook Secret, and Price ID first."
		}
	case "QuotaPerUnit":
		// QuotaPerUnit 是「$1 换多少 quota」的汇率，充值入账直接乘它。
		// model/option.go 里的 strconv.ParseFloat 会丢弃错误，非法输入会让
		// 它静默变成 0 —— 之后所有充值都入账 0 quota，而消费侧仍照常扣费，
		// 用户付了钱拿不到额度。必须在写入前挡住。
		v, err := strconv.ParseFloat(strings.TrimSpace(option.Value), 64)
		if err != nil {
			return "QuotaPerUnit must be a number."
		}
		if v <= 0 {
			return "QuotaPerUnit must be greater than 0."
		}
	}
	return ""
}

// 仅开放展示和统计开关。凭据、认证、请求头和支付配置留给已登录的 Root。
func personalOption(key string) bool {
	switch key {
	case "SystemName", "DisplayInCurrencyEnabled", "DisplayTokenStatEnabled", "ModelMetricsEnabled":
		return true
	}
	return false
}

func GetOptions(c *gin.Context) {
	var options []*model.Option
	config.OptionMapRWMutex.Lock()
	for k, v := range config.OptionMap {
		if middleware.UsingPersonalAccessToken(c) && !personalOption(k) {
			continue
		}
		if strings.HasSuffix(k, "Token") || strings.HasSuffix(k, "Secret") ||
			(strings.HasSuffix(k, "Key") && k != "TurnstileSiteKey" && k != "StripePublicKey") ||
			k == "FeishuWebhookUrls" || strings.HasSuffix(k, "Password") {
			continue
		}
		options = append(options, &model.Option{
			Key:   k,
			Value: helper.Interface2String(v),
		})
	}
	config.OptionMapRWMutex.Unlock()
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    options,
	})
	return
}

func UpdateOption(c *gin.Context) {
	var option model.Option
	err := json.NewDecoder(c.Request.Body).Decode(&option)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": "Invalid parameter",
		})
		return
	}
	if middleware.UsingPersonalAccessToken(c) && !personalOption(option.Key) {
		middleware.RequirePrimaryCredential(c)
		return
	}
	if errMsg := validateOptionUpdate(option); errMsg != "" {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": errMsg,
		})
		return
	}
	err = model.UpdateOption(option.Key, option.Value)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
	return
}

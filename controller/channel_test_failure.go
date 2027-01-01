package controller

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"unicode"

	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/outbound"
	"github.com/songquanpeng/one-api/common/safehttp"
	"github.com/songquanpeng/one-api/model"
	"github.com/tidwall/gjson"
)

// status 只记录实际收到的上游状态，不能把适配器内部错误码当成上游 HTTP 状态。
type channelTestFailure struct {
	status int
	code   string
	reason string
}

func (f *channelTestFailure) Error() string { return f.reason }

const testResponsePreviewSize = 64 << 10

// 手动测试在适配器转换前检查原始错误，避免 HTTP 200 的错误对象被当作成功。
// 正常响应交还适配器，超过预读长度时再检查它写入的完整测试结果。
func inspectChannelTestResponse(resp *http.Response) *channelTestFailure {
	limit := int64(testResponsePreviewSize)
	if resp.StatusCode != http.StatusOK {
		limit = 4 << 20
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		resp.Body.Close()
		return &channelTestFailure{resp.StatusCode, "read_response_body_failed", "Could not read the upstream response"}
	}
	if failure := channelTestResponseFailure(resp.StatusCode, body); failure != nil {
		resp.Body.Close()
		return failure
	}
	resp.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(body), resp.Body), resp.Body}
	return nil
}

// 只提取错误字段，不把原始响应、调试字段或网关 HTML 发到控制台。
func channelTestResponseFailure(status int, body []byte) *channelTestFailure {
	var root gjson.Result
	if gjson.ValidBytes(body) {
		root = gjson.ParseBytes(body)
	}
	if status == http.StatusOK {
		detail := root.Get("error")
		failed := root.Get("status").String() == "failed" || root.Get("type").String() == "error" ||
			detail.IsObject() || detail.Type == gjson.String && detail.Str != ""
		if !failed {
			return nil
		}
	}
	first := func(root gjson.Result, paths ...string) string {
		for _, path := range paths {
			value := root.Get(path)
			if value.Type == gjson.String || value.Type == gjson.Number {
				if s := strings.TrimSpace(value.String()); s != "" {
					return s
				}
			}
		}
		return ""
	}
	reason := first(root, "error.error.message", "error.message", "error", "message", "detail", "detail.0.msg",
		"error_description", "msg", "err", "error_msg", "header.message", "response.error.message")
	// OpenRouter 可能把提供商的真实错误放在 metadata.raw 的 JSON 字符串里。
	if raw := root.Get("error.metadata.raw"); raw.Type == gjson.String {
		if msg := first(gjson.Parse(raw.Str), "error.message", "message"); msg != "" {
			reason = msg
		}
	}
	code := first(root, "error.error.code", "error.code", "code", "error.type", "error.status")
	if code == "" {
		code = "bad_response"
		if status == http.StatusOK {
			code = "bad_response_body"
		}
	}
	// 纯文本错误只接受简短的单行说明，排除 HTML、结构化数据及堆栈。
	if reason == "" && !root.Exists() && len(body) <= 256 {
		if line := strings.TrimSpace(string(body)); !strings.ContainsAny(line, "<>{}[]\r\n") {
			reason = line
		}
	}
	if reason == "" {
		reason = http.StatusText(status)
		if status == http.StatusOK || reason == "" {
			reason = "Upstream returned an error without a message"
		}
	}
	return &channelTestFailure{status, code, reason}
}

var (
	channelErrorURL    = regexp.MustCompile(`(?i)\b(?:https?|socks5h?)://\S+|\b(?:\d{1,3}\.){3}\d{1,3}\b(?::\d+)?|\[[0-9a-f]*:[0-9a-f:]+\](?::\d+)?`)
	channelErrorSecret = regexp.MustCompile(`(?i)\b(?:bearer|basic)\s+\S+|\b(?:sk-|AIza)[a-z0-9_.*-]+|\b(?:api[ _-]?key|access_token|password|secret|authorization|token|key)["']?\s*[:=]\s*["']?(?:(?:bearer|basic)\s+)?[^\s"',}]+`)
	testErrorCode      = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,80}$`)
)

func redactChannelErrorText(text string, keys []string, headers map[string]string, cfg model.ChannelConfig) string {
	// 先删除完整凭据，再截断，防止在长度边界留下部分密钥。
	text = channelErrorURL.ReplaceAllString(text, "***")
	redact := func(secret string) {
		if secret != "" {
			text = strings.ReplaceAll(text, secret, "***")
		}
	}
	for _, key := range keys {
		redact(key)
	}
	for _, value := range headers {
		redact(value)
	}
	redact(cfg.VertexAIADC)
	redact(cfg.AK)
	redact(cfg.SK)
	if proxy, _ := outbound.ParseProxy(cfg.Proxy); proxy != nil && proxy.User != nil {
		password, _ := proxy.User.Password()
		redact(password)
	}
	return channelErrorSecret.ReplaceAllString(text, "***")
}

func safeChannelTestText(ch *model.Channel, text string) string {
	cfg, _ := ch.LoadConfig()
	text = redactChannelErrorText(text, append([]string{ch.Key}, ch.ParseKeys()...), ch.GetHeaderOverride(), cfg)
	text = common.MaskSensitiveInfo(text)
	text = strings.Join(strings.FieldsFunc(text, func(r rune) bool {
		return unicode.IsControl(r) || unicode.IsSpace(r)
	}), " ")
	if runes := []rune(text); len(runes) > 512 {
		return string(runes[:512]) + "…"
	}
	return text
}

func channelTestErrorDetails(ch *model.Channel, err error) channelTestFailure {
	var failure *channelTestFailure
	switch {
	case errors.Is(err, outbound.ErrBlocked):
		return channelTestFailure{0, "outbound_blocked", "Upstream address is invalid, cannot be resolved or is blocked by outbound policy"}
	case errors.Is(err, outbound.ErrInvalidProxy):
		return channelTestFailure{0, "invalid_proxy", "Invalid channel proxy URL"}
	case errors.Is(err, context.DeadlineExceeded):
		return channelTestFailure{0, "do_request_failed", "Upstream request timed out"}
	case !errors.As(err, &failure):
		if reason, ok := safehttp.RedactNetworkError(err); ok {
			// 出站传输层会将代理拒绝和拨号失败包装成不含地址的固定错误。
			var requestErr *url.Error
			if errors.As(err, &requestErr) {
				switch requestErr.Err.Error() {
				case "channel proxy refused connection", "upstream connection failed":
					reason = requestErr.Err.Error()
				}
			}
			return channelTestFailure{0, "do_request_failed", reason}
		}
		failure = &channelTestFailure{0, "channel_test_failed", err.Error()}
	}
	result := *failure
	if !testErrorCode.MatchString(result.code) || safeChannelTestText(ch, result.code) != result.code {
		result.code = "upstream_error"
	}
	result.reason = safeChannelTestText(ch, result.reason)
	if result.reason == "" {
		result.reason = "Upstream returned an error without a message"
	}
	if result.status != 0 {
		result.reason = fmt.Sprintf("HTTP %d · %s", result.status, result.reason)
	}
	return result
}

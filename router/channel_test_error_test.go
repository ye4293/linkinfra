package router

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/model"
	"github.com/stretchr/testify/require"
)

func TestManualChannelTestErrors(t *testing.T) {
	t.Setenv("UPSTREAM_ALLOWED_IPS", "127.0.0.1")
	env := newConsoleEnv(t, &model.Channel{}, &model.Ability{}, &model.UserAuditLog{})
	client := env.as(env.addUser("test-errors", common.RoleRootUser))
	for _, tc := range []struct {
		name, model        string
		status             int
		body, code, reason string
	}{
		{"rate limit", "gpt-4o", 429, `{"error":{"code":"rate_limit_exceeded","message":"Retry after 20 seconds"}}`, "rate_limit_exceeded", "Retry after 20 seconds"},
		{"auth", "gpt-4o", 401, `{"error":{"type":"authentication_error","message":"Incorrect API key provided: private-one.\nAuthorization: Bearer hidden-value https://internal.example.com/path?key=hidden-param socks5://admin:hidden-pass@10.1.2.3:4040"}}`, "authentication_error", "Incorrect API key"},
		{"detail", "gpt-5-codex", 403, `{"detail":"Deployment disabled","debug":"hidden-field"}`, "bad_response", "Deployment disabled"},
		{"openrouter", "gpt-4o", 400, `{"error":{"message":"Provider returned error","metadata":{"raw":"{\"error\":{\"message\":\"Unsupported parameter\"}}"}}}`, "bad_response", "Unsupported parameter"},
		{"plain", "gpt-4o", 503, "No capacity in region", "bad_response", "No capacity in region"},
		{"systemone", "jev-latest", 422, `{"detail":[{"msg":"invalid question","input":"hidden-data"}]}`, "bad_response", "invalid question"},
		{"invalid json", "gpt-4o", 200, "<html>hidden-dump</html>", "unmarshal_response_body_failed", "Invalid JSON"},
		{"invalid gateway", "gpt-5-codex", 502, "<html>hidden-dump</html>", "bad_response", "Bad Gateway"},
		{"nested", "gpt-4o", 200, `{"error":{"error":{"code":"model_not_found","message":"Model does not exist"}}}`, "model_not_found", "Model does not exist"},
		{"string", "gpt-5-codex", 200, `{"error":"Service quota exhausted"}`, "bad_response_body", "Service quota exhausted"},
		{"failed", "gpt-5-codex", 200, `{"status":"failed","error":{"code":429,"message":"并发超限"}}`, "429", "并发超限"},
		{"no model", "missing-model", 0, "", "model_not_supported", "not supported"},
		{"partial model", "gpt-4", 0, "", "model_not_supported", "not supported"},
		{"large error", "gpt-4o", 200, `{"padding":"` + strings.Repeat("a", 128<<10) + `","error":{"code":"no_quota","message":"No quota left"}}`, "no_quota", "No quota left"},
		{"no upstream", "gpt-4o", 0, "", "outbound_blocked", "address"},
		{"success", "gpt-4o", 200, `{"error":null,"usage":{"prompt_tokens":1,"completion_tokens":2}}`, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.status == 0 {
					t.Error("本地校验失败时不应请求上游")
					w.WriteHeader(500)
					return
				}
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer upstream.Close()
			base := upstream.URL
			if tc.name == "no upstream" {
				base = "http://10.1.2.3:4040"
			}
			ch := model.Channel{Name: "test-channel", Type: common.ChannelTypeOpenAI, BaseURL: &base, Key: "private-one\nprivate-two",
				Models: "gpt-4o,gpt-5-codex,jev-latest", MultiKeyInfo: model.MultiKeyInfo{IsMultiKey: true, KeyCount: 2}}
			require.NoError(t, env.db.Create(&ch).Error)
			payload := map[string]string{}
			if tc.name != "rate limit" {
				payload["model"] = tc.model
			}
			result := client.call(http.MethodPost, fmt.Sprintf("/api/channel/test/%d", ch.Id), payload)
			// 等待异步回写，避免测试结束时切换数据库。
			require.Eventually(t, func() bool {
				var stored model.Channel
				return env.db.First(&stored, ch.Id).Error == nil && stored.TestTime > 0
			}, time.Second, 10*time.Millisecond)
			require.Equal(t, http.StatusOK, result.Status)
			require.Equal(t, tc.code == "", result.Success, result.Raw)
			var data struct {
				Code     string   `json:"error_code"`
				Status   int      `json:"status_code"`
				Model    string   `json:"model"`
				KeyIndex *int     `json:"used_key_index"`
				Time     *float64 `json:"time"`
			}
			require.NoError(t, json.Unmarshal([]byte(result.Raw), &data))
			require.Equal(t, tc.model, data.Model)
			require.NotNil(t, data.Time)
			require.NotNil(t, data.KeyIndex)
			require.Equal(t, tc.code, data.Code, result.Raw)
			if result.Success {
				return
			}
			require.Equal(t, tc.status, data.Status)
			if tc.status > 0 {
				require.Contains(t, result.Message, fmt.Sprintf("HTTP %d", tc.status))
			}
			require.Contains(t, result.Message, tc.reason)
			require.NotContains(t, result.Message, "\n")
			for _, secret := range []string{"private-one", "private-two", "hidden-", "10.1.2.3", "internal.example.com", "admin:"} {
				require.NotContains(t, strings.ToLower(result.Raw), secret)
			}
		})
	}
}

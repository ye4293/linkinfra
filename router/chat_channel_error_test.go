package router

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/config"
	"github.com/songquanpeng/one-api/model"
	"github.com/songquanpeng/one-api/relay/util"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const (
	chatErrorPath = "/v1/chat/completions"
	chatErrorBody = `{"model":"gpt-5.5","messages":[{"role":"user","content":"hi"}]}`
)

func chatAttempts(t *testing.T, entry model.Log) []util.RetryAttempt {
	t.Helper()
	_, history, ok := strings.Cut(entry.Other, "retryHistory:")
	require.True(t, ok)
	var attempts []util.RetryAttempt
	require.NoError(t, json.NewDecoder(strings.NewReader(history)).Decode(&attempts))
	return attempts
}

func TestChatRetryBudgetKeepsLastError(t *testing.T) {
	env := newCrossProviderEnv(t, common.ChannelTypeOpenAI, "gpt-5.5")
	env.setProviders("openai", "openai")
	config.RetryTimes = 1
	config.AutomaticDisableChannelEnabled = true

	// 三档同来源，重试预算只够用到第二档。
	var third model.Channel
	require.NoError(t, env.db.First(&third, 2).Error)
	low := int64(1)
	third.Id, third.Priority = 3, &low
	require.NoError(t, env.db.Create(&third).Error)
	require.NoError(t, env.db.Create(&model.Ability{ChannelId: 3, Group: third.Group, Model: third.Models, Enabled: true, Priority: &low}).Error)
	require.NoError(t, env.db.Model(&model.Channel{}).Where("id = ?", 2).Update("header_override", `{"X-Secret":"custom-secret"}`).Error)
	first := upstreamReply{status: 401, body: `{"error":{"message":"first upstream-key-1","type":"authentication_error"}}`}
	last := upstreamReply{status: 429, body: `{"error":{"message":"last: wait 12 seconds upstream-key-2 custom-secret https://hidden.test/v1 Bearer confidential","type":"rate_limit_error","code":"rate_limit_exceeded","param":"messages[1].content","status":{"private":"do-not-return"}}}`}
	status, body, hits := env.send(chatErrorPath, chatErrorBody, first, last)
	require.Equal(t, []int{1, 2}, hits)
	require.Equal(t, 429, status, body)
	require.Contains(t, body, "last: wait 12 seconds")
	require.Contains(t, body, `"type":"rate_limit_error"`)
	require.Contains(t, body, `"code":"rate_limit_exceeded"`)
	require.Contains(t, body, `"param":"messages[1].content"`)
	entry := env.errorLog()
	attempts := chatAttempts(t, entry)
	require.Len(t, attempts, 2)
	require.Equal(t, 401, attempts[0].Status)
	require.Equal(t, 429, attempts[1].Status)
	require.Equal(t, "retry_limit_reached", attempts[1].StopReason)
	require.Equal(t, entry.Content, attempts[1].Error)
	require.Contains(t, entry.Content, "last: wait 12 seconds")
	for _, secret := range []string{"upstream-key-1", "upstream-key-2", "custom-secret", "hidden.test", "confidential", "do-not-return"} {
		require.NotContains(t, body+entry.Content+entry.Other, secret)
	}
}

func TestChatRetryExhaustion(t *testing.T) {
	unauthorized := upstreamReply{status: 401, body: `{"error":{"message":"account deactivated","type":"authentication_error"}}`}
	for _, tc := range []struct {
		name     string
		provider string
		retries  int
	}{
		{"最后一次重试禁用最后一个渠道", "openai", 1},
		{"无来源也不能用已禁用的旧对象兜底", "", 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newCrossProviderEnv(t, common.ChannelTypeOpenAI, "gpt-5.5")
			env.setProviders(tc.provider, tc.provider)
			config.RetryTimes, config.AutomaticDisableChannelEnabled = tc.retries, true
			status, body, hits := env.send(chatErrorPath, chatErrorBody, unauthorized, unauthorized)
			require.Equal(t, []int{1, 2}, hits)
			require.Equal(t, http.StatusServiceUnavailable, status, body)
			require.Contains(t, body, "no_available_channel")
			attempts := chatAttempts(t, env.errorLog())
			require.Len(t, attempts, 2)
			for _, attempt := range attempts {
				require.Equal(t, 401, attempt.Status)
				require.Equal(t, "account deactivated", attempt.Error)
			}
			require.Equal(t, "no_available_channel", attempts[1].StopReason)
			status, body, hits = env.send(chatErrorPath, chatErrorBody, unauthorized, unauthorized)
			require.Equal(t, 503, status, body)
			require.Empty(t, hits)
			require.Contains(t, body, "under the current group")
		})
	}
}

func TestChatTokenRoutingStillAppliesAfterDisable(t *testing.T) {
	env := newCrossProviderEnv(t, common.ChannelTypeOpenAI, "gpt-5.5")
	require.NoError(t, common.UpdateProviderInteropRulesByJSONString(crossProviderRules))
	config.AutomaticDisableChannelEnabled = true
	require.NoError(t, env.db.Model(&model.Token{}).Where("name = ?", "cross").Update("provider_routing", `{"only":true,"order":["p-first"]}`).Error)
	first := upstreamReply{status: 401, body: `{"error":{"message":"account deactivated"}}`}
	status, body, hits := env.send(chatErrorPath, chatErrorBody, first, first)
	require.Equal(t, []int{1}, hits)
	require.Equal(t, 503, status, body)
	require.Contains(t, body, "provider routing of this API key")
}

// 同一来源的两档始终有记录。读取失败不可推断为无候选，也不能造成额外的上游请求。
func TestChatChannelLookupErrors(t *testing.T) {
	for _, tc := range []struct {
		name, table    string
		query, retries int
		wantStatus     int
	}{
		{"初选读取优先级失败", "abilities", 1, 3, 500},
		{"初选读取最高档失败", "channels", 1, 3, 500},
		{"重试选渠失败", "abilities", 2, 3, 429},
		{"核实渠道失败", "channels", 2, 0, 429},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newCrossProviderEnv(t, common.ChannelTypeOpenAI, "gpt-5.5")
			env.setProviders("openai", "openai")
			config.RetryTimes = tc.retries
			queries := 0
			require.NoError(t, env.db.Callback().Query().Before("gorm:query").Register("test:fail_channel_query", func(tx *gorm.DB) {
				if tx.Statement.Table != tc.table || len(tx.Statement.Joins) == 0 {
					return
				}
				queries++
				if queries == tc.query {
					_ = tx.AddError(fmt.Errorf("private-database-detail: %w", context.DeadlineExceeded))
				}
			}))
			reply := upstreamReply{status: 429, body: `{"error":{"message":"wait 23 seconds","type":"rate_limit_error"}}`}
			status, body, hits := env.send(chatErrorPath, chatErrorBody, reply, reply)
			require.Equal(t, tc.wantStatus, status, body)
			require.NotContains(t, body, "private-database-detail")
			require.NotContains(t, body, "no channels available")
			if tc.wantStatus == 500 {
				require.Empty(t, hits)
				require.Contains(t, body, "Failed to look up channels")
			} else {
				require.Equal(t, []int{1}, hits)
				require.Contains(t, body, "wait 23 seconds")
				attempts := chatAttempts(t, env.errorLog())
				require.Len(t, attempts, 1)
				require.Equal(t, 429, attempts[0].Status)
				require.Equal(t, "channel_lookup_failed", attempts[0].StopReason)
			}
		})
	}
}

// 重试时在本地拒绝了不支持 Chat 的渠道，不能把它算成又一次上游请求。
func TestChatRetryStopsBeforeUpstream(t *testing.T) {
	env := newCrossProviderEnv(t, common.ChannelTypeOpenAI, "gpt-5.5")
	env.setProviders("openai", "openai")
	require.NoError(t, env.db.Model(&model.Channel{}).Where("id = ?", 2).Update("type", common.ChannelTypeTypesafe).Error)
	first := upstreamReply{status: 429, body: `{"error":{"message":"upstream busy","type":"rate_limit_error"}}`}
	status, body, hits := env.send(chatErrorPath, chatErrorBody, first, first)
	require.Equal(t, []int{1}, hits)
	require.Equal(t, 429, status, body)
	require.Contains(t, body, "upstream busy")
	entry := env.errorLog()
	require.Equal(t, 1, entry.ChannelId)
	attempts := chatAttempts(t, entry)
	require.Len(t, attempts, 1)
	require.Equal(t, 429, attempts[0].Status)
	require.Equal(t, "retry_preparation_failed", attempts[0].StopReason)
}

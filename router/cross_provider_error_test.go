package router

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/config"
	"github.com/songquanpeng/one-api/model"
	"github.com/songquanpeng/one-api/relay/util"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// upstreamReply 是模拟上游的一次应答。contentType 为空时是 application/json。
type upstreamReply struct {
	status      int
	body        string
	contentType string
}

// crossProviderEnv 是「跨 provider 重试后返回哪个错误」的测试环境：真实的鉴权、分发和重试循环，
// 两个渠道各有一个本地模拟上游：#1（优先级 100，provider p-first）和 #2（优先级 50，provider p-second）。
type crossProviderEnv struct {
	t       *testing.T
	db      *gorm.DB
	gateway *httptest.Server
	mu      sync.Mutex
	hits    []int
	replies map[int]upstreamReply
}

func newCrossProviderEnv(t *testing.T, channelType int, modelName string) *crossProviderEnv {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file::memory:"), &gorm.Config{Logger: gormlogger.Default.LogMode(gormlogger.Silent)})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Token{}, &model.Channel{}, &model.Ability{}, &model.Log{}))
	oldDB, oldLogDB, oldClient := model.DB, model.LOG_DB, util.HTTPClient
	oldRedis, oldBatch, oldLog := common.RedisEnabled, config.BatchUpdateEnabled, config.LogConsumeEnabled
	oldRetry, oldDisable, oldMemory := config.RetryTimes, config.AutomaticDisableChannelEnabled, config.MemoryCacheEnabled
	oldMetrics, oldMetricsV2, oldGroups := config.ModelMetricsEnabled, config.ModelMetricsV2Enabled, common.GroupRatio
	oldPing, oldApproximate := config.PingIntervalEnabled, config.ApproximateTokenEnabled
	t.Cleanup(func() {
		model.DB, model.LOG_DB, util.HTTPClient = oldDB, oldLogDB, oldClient
		common.RedisEnabled, config.BatchUpdateEnabled, config.LogConsumeEnabled = oldRedis, oldBatch, oldLog
		config.RetryTimes, config.AutomaticDisableChannelEnabled, config.MemoryCacheEnabled = oldRetry, oldDisable, oldMemory
		config.ModelMetricsEnabled, config.ModelMetricsV2Enabled, common.GroupRatio = oldMetrics, oldMetricsV2, oldGroups
		config.PingIntervalEnabled, config.ApproximateTokenEnabled = oldPing, oldApproximate
		require.NoError(t, common.UpdateProviderInteropRulesByJSONString(""))
		_ = sqlDB.Close()
	})
	model.DB, model.LOG_DB = db, db
	common.RedisEnabled, config.BatchUpdateEnabled, config.LogConsumeEnabled = false, false, true
	config.RetryTimes, config.AutomaticDisableChannelEnabled, config.MemoryCacheEnabled = 3, false, false
	config.ModelMetricsEnabled, config.ModelMetricsV2Enabled = false, false
	config.PingIntervalEnabled = false
	// 测试进程没有加载分词器（服务启动时才加载），预扣费的 token 数用近似算法。
	config.ApproximateTokenEnabled = true
	const group = "cross-provider"
	common.GroupRatio = map[string]float64{group: 1}

	user := model.User{Username: "cross-provider", Group: group, Status: common.UserStatusEnabled, Quota: 100000000000, AccessToken: "cross-provider-access", AffCode: "cross-provider"}
	require.NoError(t, db.Create(&user).Error)
	token := model.Token{UserId: user.Id, Name: "cross", Key: "crossprovider", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true}
	require.NoError(t, token.Insert())

	env := &crossProviderEnv{t: t, db: db, replies: map[int]upstreamReply{}}
	for _, spec := range []struct {
		id       int
		provider string
		priority int64
	}{{1, "p-first", 100}, {2, "p-second", 50}} {
		id := spec.id
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			env.mu.Lock()
			env.hits = append(env.hits, id)
			reply := env.replies[id]
			env.mu.Unlock()
			contentType := reply.contentType
			if contentType == "" {
				contentType = "application/json"
			}
			w.Header().Set("Content-Type", contentType)
			w.WriteHeader(reply.status)
			_, _ = io.WriteString(w, reply.body)
		}))
		t.Cleanup(server.Close)
		util.HTTPClient = server.Client()
		weight, baseURL := uint(1), server.URL
		channel := model.Channel{Id: id, Name: fmt.Sprintf("%s-%d", spec.provider, id), Type: channelType, Key: fmt.Sprintf("upstream-key-%d", id), BaseURL: &baseURL,
			Status: common.ChannelStatusEnabled, Models: modelName, Group: group, Priority: &spec.priority, Weight: &weight, Config: `{"provider":"` + spec.provider + `"}`}
		require.NoError(t, db.Create(&channel).Error)
		require.NoError(t, db.Create(&model.Ability{ChannelId: id, Group: group, Model: modelName, Enabled: true, Priority: &spec.priority}).Error)
	}

	r := gin.New()
	r.Use(sessions.Sessions("cross-provider", cookie.NewStore([]byte("test-session-secret-only"))))
	SetRelayRouter(r)
	env.gateway = httptest.NewServer(r)
	t.Cleanup(env.gateway.Close)
	return env
}

// setProviders 改两个渠道的 provider，空串表示不填。
func (env *crossProviderEnv) setProviders(first, second string) {
	env.t.Helper()
	for id, provider := range map[int]string{1: first, 2: second} {
		channelConfig := ""
		if provider != "" {
			channelConfig = `{"provider":"` + provider + `"}`
		}
		require.NoError(env.t, env.db.Model(&model.Channel{}).Where("id = ?", id).Update("config", channelConfig).Error)
	}
}

// send 让两个上游按指定的内容应答，发一次请求，返回状态码、响应体和上游被请求的先后。
func (env *crossProviderEnv) send(path, body string, first, second upstreamReply) (int, string, []int) {
	env.t.Helper()
	env.mu.Lock()
	env.hits = nil
	env.replies = map[int]upstreamReply{1: first, 2: second}
	env.mu.Unlock()
	req, err := http.NewRequest("POST", env.gateway.URL+path, strings.NewReader(body))
	require.NoError(env.t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer sk-crossprovider")
	res, err := env.gateway.Client().Do(req)
	require.NoError(env.t, err)
	defer res.Body.Close()
	responseBody, err := io.ReadAll(res.Body)
	require.NoError(env.t, err)
	env.mu.Lock()
	defer env.mu.Unlock()
	return res.StatusCode, string(responseBody), append([]int(nil), env.hits...)
}

// errorLog 返回唯一的一条错误日志，并清空日志表。
func (env *crossProviderEnv) errorLog() model.Log {
	env.t.Helper()
	var logs []model.Log
	require.NoError(env.t, env.db.Where("type = ?", model.LogTypeError).Find(&logs).Error)
	require.Len(env.t, logs, 1)
	require.NoError(env.t, env.db.Where("1 = 1").Delete(&model.Log{}).Error)
	return logs[0]
}

const (
	crossFirstMessage = "rate limit reached on the first provider"
	crossOtherMessage = "this provider does not support the requested feature"
	// 通用循环（systemone 除外）把 429 的文案换成这一句。
	saturatedMessage = "The current group upstream load is saturated, please try again later."
)

const crossProviderRules = `[{"models":["^(jev|claude|gemini|gpt)-"],"providers":["p-first","p-second"]}]`

// 互通规则让重试可以换到另一个 provider。换过去之后得到不可重试的错误（那个 provider 不支持请求里的功能）时，
// 客户端看到的是首次尝试的错误（限流），而不是后一个 provider 的 400：原 provider 恢复后同样的请求可以成功。
// 通用、Claude、Gemini、Responses 四个重试循环的行为一致；其余情况返回的错误与之前相同。
func TestCrossProviderRetryKeepsOriginalError(t *testing.T) {
	openAIError := func(status int, message, kind string) upstreamReply {
		return upstreamReply{status: status, body: `{"error":{"message":"` + message + `","type":"` + kind + `"}}`}
	}
	for _, protocol := range []struct {
		name                                 string
		channelType                          int
		model, path, body                    string
		rateLimited, unsupported, overloaded upstreamReply
		// rateLimitText 是首次的 429 返回给客户端时的文案。
		rateLimitText string
	}{
		{
			name: "通用（systemone）", channelType: common.ChannelTypeTypesafe, model: "jev-latest", path: "/v1/systemone",
			body:          `{"model":"jev-latest","state":"hello","questions":{"check":{"type":"noul","instructions":"Greeting?"}}}`,
			rateLimited:   upstreamReply{status: 429, body: `{"detail":"` + crossFirstMessage + `"}`},
			unsupported:   upstreamReply{status: 400, body: `{"detail":"` + crossOtherMessage + `"}`},
			overloaded:    upstreamReply{status: 529, body: `{"detail":"overloaded"}`},
			rateLimitText: crossFirstMessage,
		},
		{
			name: "通用（chat）", channelType: common.ChannelTypeOpenAI, model: "gpt-test", path: "/v1/chat/completions",
			body:          `{"model":"gpt-test","messages":[{"role":"user","content":"hi"}]}`,
			rateLimited:   openAIError(429, crossFirstMessage, "rate_limit_error"),
			unsupported:   openAIError(400, crossOtherMessage, "invalid_request_error"),
			overloaded:    openAIError(503, "overloaded", "server_error"),
			rateLimitText: saturatedMessage,
		},
		{
			name: "Claude", channelType: common.ChannelTypeAnthropic, model: "claude-test", path: "/v1/messages",
			body:          `{"model":"claude-test","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`,
			rateLimited:   upstreamReply{status: 429, body: `{"type":"error","error":{"type":"rate_limit_error","message":"` + crossFirstMessage + `"}}`},
			unsupported:   upstreamReply{status: 400, body: `{"type":"error","error":{"type":"invalid_request_error","message":"` + crossOtherMessage + `"}}`},
			overloaded:    upstreamReply{status: 529, body: `{"type":"error","error":{"type":"overloaded_error","message":"overloaded"}}`},
			rateLimitText: crossFirstMessage,
		},
		{
			name: "Gemini", channelType: common.ChannelTypeGemini, model: "gemini-test", path: "/v1beta/models/gemini-test:generateContent",
			body:          `{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`,
			rateLimited:   upstreamReply{status: 429, body: `{"error":{"code":429,"message":"` + crossFirstMessage + `","status":"RESOURCE_EXHAUSTED"}}`},
			unsupported:   upstreamReply{status: 400, body: `{"error":{"code":400,"message":"` + crossOtherMessage + `","status":"INVALID_ARGUMENT"}}`},
			overloaded:    upstreamReply{status: 503, body: `{"error":{"code":503,"message":"overloaded","status":"UNAVAILABLE"}}`},
			rateLimitText: crossFirstMessage,
		},
		{
			name: "Responses", channelType: common.ChannelTypeOpenAI, model: "gpt-test", path: "/v1/responses",
			body:          `{"model":"gpt-test","input":"hi"}`,
			rateLimited:   openAIError(429, crossFirstMessage, "rate_limit_error"),
			unsupported:   openAIError(400, crossOtherMessage, "invalid_request_error"),
			overloaded:    openAIError(503, "overloaded", "server_error"),
			rateLimitText: crossFirstMessage,
		},
	} {
		t.Run(protocol.name, func(t *testing.T) {
			env := newCrossProviderEnv(t, protocol.channelType, protocol.model)
			send := func(first, second upstreamReply) (int, string, []int) {
				t.Helper()
				return env.send(protocol.path, protocol.body, first, second)
			}

			// 没有互通规则：重试只在首选渠道的 provider 内，返回它的错误。
			status, body, hits := send(protocol.rateLimited, protocol.unsupported)
			require.Equal(t, []int{1, 1, 1, 1}, hits, "首选 Provider 只有一个渠道，仍可用完三次重试")
			require.Equal(t, http.StatusTooManyRequests, status, body)
			require.Contains(t, body, protocol.rateLimitText)
			env.errorLog()

			require.NoError(t, common.UpdateProviderInteropRulesByJSONString(crossProviderRules))

			// 换到另一个 provider 后得到不可重试的错误：返回首次尝试的错误。
			status, body, hits = send(protocol.rateLimited, protocol.unsupported)
			require.Equal(t, []int{1, 2}, hits)
			require.Equal(t, http.StatusTooManyRequests, status, body)
			require.Contains(t, body, protocol.rateLimitText)
			require.NotContains(t, body, crossOtherMessage)
			// 错误日志记的是返回给客户端的错误；后一个 provider 的错误保留在重试明细里。
			entry := env.errorLog()
			require.Contains(t, entry.Content, protocol.rateLimitText)
			require.NotContains(t, entry.Content, crossOtherMessage)
			require.Contains(t, entry.Other, "retryHistory:")
			require.Contains(t, entry.Other, protocol.rateLimitText)
			require.Contains(t, entry.Other, crossOtherMessage)

			// 另一个 provider 的过载可以重试，在最低档用完剩余次数，返回最后一次的错误。
			status, body, hits = send(protocol.rateLimited, protocol.overloaded)
			require.Equal(t, []int{1, 2, 2, 2}, hits)
			require.Equal(t, protocol.overloaded.status, status, body)
			require.Contains(t, body, "overloaded")
			env.errorLog()

			// 不可重试的错误来自首选渠道的同一个 provider：请求本身有问题，照常返回它。
			env.setProviders("p-first", "p-first")
			status, body, hits = send(protocol.rateLimited, protocol.unsupported)
			require.Equal(t, []int{1, 2}, hits)
			require.Equal(t, http.StatusBadRequest, status, body)
			require.Contains(t, body, crossOtherMessage)
			require.Contains(t, env.errorLog().Content, crossOtherMessage)

			// 渠道都没有填 provider（重试不受限制，原有行为）：照常返回最后一次的错误。
			env.setProviders("", "")
			status, body, hits = send(protocol.rateLimited, protocol.unsupported)
			require.Equal(t, []int{1, 2}, hits)
			require.Equal(t, http.StatusBadRequest, status, body)
			require.Contains(t, body, crossOtherMessage)
		})
	}
}

// 同档的 401 按配置处理。关闭自动禁用时轮换，开启时只换到仍可用的渠道。
func TestChatRetrySingleTierUnauthorized(t *testing.T) {
	env := newCrossProviderEnv(t, common.ChannelTypeOpenAI, "gpt-4o")
	env.setProviders("openai", "openai")
	require.NoError(t, env.db.Model(&model.Channel{}).Where("id = ?", 2).Update("priority", 100).Error)
	require.NoError(t, env.db.Model(&model.Ability{}).Where("channel_id = ?", 2).Update("priority", 100).Error)
	unauthorized := upstreamReply{status: http.StatusUnauthorized, body: `{"error":{"message":"account deactivated","type":"authentication_error"}}`}
	send := func() []int {
		t.Helper()
		status, body, hits := env.send("/v1/chat/completions", `{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`, unauthorized, unauthorized)
		require.Equal(t, http.StatusUnauthorized, status, body)
		return hits
	}
	hits := send()
	require.Len(t, hits, 4)
	require.NotEqual(t, hits[0], hits[1])
	require.Equal(t, hits[:2], hits[2:])
	log := env.errorLog()
	_, history, ok := strings.Cut(log.Other, "retryHistory:")
	require.True(t, ok)
	var attempts []util.RetryAttempt
	require.NoError(t, json.NewDecoder(strings.NewReader(history)).Decode(&attempts))
	require.Len(t, attempts, len(hits))
	for i, id := range hits {
		require.Equal(t, i+1, attempts[i].Attempt)
		require.Equal(t, id, attempts[i].ChannelId)
		require.Equal(t, http.StatusUnauthorized, attempts[i].Status)
	}

	// 五个同档渠道共用两个本地模拟上游，前三次失败后仍应发出第四次请求。
	config.AutomaticDisableChannelEnabled = true
	var seed model.Channel
	require.NoError(t, env.db.First(&seed, 1).Error)
	for id := 3; id <= 5; id++ {
		channel := seed
		channel.Id = id
		require.NoError(t, env.db.Create(&channel).Error)
		require.NoError(t, env.db.Create(&model.Ability{ChannelId: id, Group: seed.Group, Model: seed.Models, Enabled: true, Priority: seed.Priority}).Error)
	}
	require.Len(t, send(), 4)
	var disabled int64
	require.NoError(t, env.db.Model(&model.Channel{}).Where("status = ?", common.ChannelStatusAutoDisabled).Count(&disabled).Error)
	require.EqualValues(t, 4, disabled, "四次尝试必须使用四个不同的渠道")
	require.Len(t, send(), 1, "最后一个渠道也被禁用后必须停止")
}

// 最低档只剩一个多 Key 渠道。每次转发只应轮询一次，日志里的索引应对应实际使用的 Key。
func TestChatRetryLowestTierPolling(t *testing.T) {
	env := newCrossProviderEnv(t, common.ChannelTypeOpenAI, "gpt-4o")
	keys := model.MultiKeyInfo{IsMultiKey: true, KeyCount: 2, EnabledKeyCount: 2, KeySelectionMode: model.KeySelectionPolling}
	require.NoError(t, env.db.Model(&model.Channel{}).Where("id = ?", 1).Updates(map[string]any{
		"key": "test-a\ntest-b", "multi_key_info": keys,
	}).Error)
	unauthorized := upstreamReply{status: 401, body: `{"error":{"message":"account deactivated","type":"authentication_error"}}`}
	for _, disable := range []bool{false, true} {
		config.AutomaticDisableChannelEnabled = disable
		status, body, hits := env.send("/v1/chat/completions", `{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`, unauthorized, unauthorized)
		require.Equal(t, 401, status, body)
		if disable {
			require.Equal(t, []int{1, 1}, hits, "两把 Key 都禁用后停止")
		} else {
			require.Equal(t, []int{1, 1, 1, 1}, hits)
		}
		_, history, ok := strings.Cut(env.errorLog().Other, "retryHistory:")
		require.True(t, ok)
		var attempts []util.RetryAttempt
		require.NoError(t, json.NewDecoder(strings.NewReader(history)).Decode(&attempts))
		require.Len(t, attempts, len(hits))
		for i := 1; i < len(attempts); i++ {
			require.NotEqual(t, attempts[i-1].KeyIndex, attempts[i].KeyIndex)
		}
	}
}

// Responses 请求在另一个 provider 上已经开始向客户端输出之后才失败：
// 不能再换成首次的错误，错误日志记录的是实际发生的这次失败。
func TestCrossProviderRetryKeepsLateStreamError(t *testing.T) {
	env := newCrossProviderEnv(t, common.ChannelTypeOpenAI, "gpt-test")
	require.NoError(t, common.UpdateProviderInteropRulesByJSONString(crossProviderRules))
	const lateMessage = "stream failed on the second provider"
	rateLimited := upstreamReply{status: 429, body: `{"error":{"message":"` + crossFirstMessage + `","type":"rate_limit_error"}}`}
	started := upstreamReply{status: 200, contentType: "text/event-stream", body: "data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_late\"}}\n\n" +
		"data: {\"type\":\"response.output_item.added\",\"item\":{\"type\":\"reasoning\"}}\n\n" +
		"data: {\"type\":\"response.failed\",\"response\":{\"status\":\"failed\",\"error\":{\"code\":\"server_error\",\"message\":\"" + lateMessage + "\"}}}\n\n"}

	status, body, hits := env.send("/v1/responses", `{"model":"gpt-test","input":"hi","stream":true}`, rateLimited, started)
	require.Equal(t, []int{1, 2}, hits)
	require.Equal(t, http.StatusOK, status, body)
	require.Contains(t, body, "response.output_item.added")
	require.Contains(t, body, lateMessage)
	entry := env.errorLog()
	require.Contains(t, entry.Content, lateMessage)
	require.NotContains(t, entry.Content, crossFirstMessage)
	require.Contains(t, entry.Other, `"stop_reason":"response_already_started"`)
}

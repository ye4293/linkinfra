package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/config"
	dbmodel "github.com/songquanpeng/one-api/model"
	"github.com/songquanpeng/one-api/relay/util"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestRelayClaudeNativeModelMapping(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	defer sqlDB.Close()
	if err := db.AutoMigrate(&dbmodel.User{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&dbmodel.User{Id: 1, Username: "mapping-test", Quota: 1000000}).Error; err != nil {
		t.Fatal(err)
	}
	previousDB, previousRedis, previousClient := dbmodel.DB, common.RedisEnabled, util.HTTPClient
	dbmodel.DB, common.RedisEnabled = db, false
	t.Cleanup(func() {
		dbmodel.DB, common.RedisEnabled, util.HTTPClient = previousDB, previousRedis, previousClient
	})
	for _, stream := range []bool{false, true} {
		for _, maxTokens := range []string{"", `,"max_tokens":8192`} {
			input := `{"model":"alias","messages":[{"role":"user","content":"hi"}],"extra":{"integer":9007199254740993}` + maxTokens
			if stream {
				input += `,"stream":true`
			}
			input += `}`
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(input))
			c.Set("id", 1)
			c.Set("channel", common.ChannelTypeAnthropic)
			c.Set("original_model", "alias")
			// Reuse one context to exercise channel retries, including a channel without mapping.
			for _, attempt := range []struct {
				channelType int
				target      string
				upstream    string
			}{
				{common.ChannelTypeVercel, "anthropic/claude-opus-4-7", "anthropic/claude-opus-4.7"},
				{common.ChannelTypeVercel, "anthropic/claude-sonnet-4.6", "anthropic/claude-sonnet-4.6"},
				{common.ChannelTypeAnthropic, "claude-sonnet-4-6", "claude-sonnet-4-6"},
				{common.ChannelTypeAnthropic, "alias", "alias"},
			} {
				c.Set("channel", attempt.channelType)
				var received map[string]json.RawMessage
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
						t.Error(err)
					}
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"test rejection"}}`))
				}))
				util.HTTPClient = server.Client()
				c.Set("base_url", server.URL)
				mapping := map[string]string{}
				if attempt.target != "alias" {
					mapping["alias"] = attempt.target
				}
				c.Set("model_mapping", mapping)
				relayErr := RelayClaudeNative(c)
				server.Close()
				if relayErr == nil || relayErr.StatusCode != http.StatusBadRequest {
					t.Fatalf("expected upstream rejection, got %+v", relayErr)
				}
				if string(received["model"]) != `"`+attempt.upstream+`"` {
					t.Errorf("upstream model = %s, want %q", received["model"], attempt.upstream)
				}
				if string(received["extra"]) != `{"integer":9007199254740993}` {
					t.Errorf("native extension was changed: %s", received["extra"])
				}
				wantMax := "4096"
				if maxTokens != "" {
					wantMax = "8192"
				}
				if string(received["max_tokens"]) != wantMax {
					t.Errorf("max_tokens = %s, want %s", received["max_tokens"], wantMax)
				}
				original, err := common.GetRequestBody(c)
				if err != nil || string(original) != input {
					t.Fatalf("original request not preserved for retries: %s, %v", original, err)
				}
			}
		}
	}
}

func TestVercelNativeRelayChargesRequestedModel(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(&dbmodel.User{}, &dbmodel.Token{}, &dbmodel.Channel{}, &dbmodel.Log{}))
	const (
		modelName     = "claude-sonnet-4-6"
		upstreamModel = "anthropic/claude-sonnet-4.6"
	)
	oldDB, oldLogDB, oldClient := dbmodel.DB, dbmodel.LOG_DB, util.HTTPClient
	oldRedis, oldBatch, oldLog := common.RedisEnabled, config.BatchUpdateEnabled, config.LogConsumeEnabled
	oldMetrics, oldGroup, oldInput, oldOutput := config.ModelMetricsV2Enabled, common.GroupRatio, common.ModelRatio, common.CompletionRatio
	oldQuotaPerUnit := config.QuotaPerUnit
	t.Cleanup(func() {
		dbmodel.DB, dbmodel.LOG_DB, util.HTTPClient = oldDB, oldLogDB, oldClient
		common.RedisEnabled, config.BatchUpdateEnabled, config.LogConsumeEnabled = oldRedis, oldBatch, oldLog
		config.ModelMetricsV2Enabled, common.GroupRatio, common.ModelRatio, common.CompletionRatio = oldMetrics, oldGroup, oldInput, oldOutput
		config.QuotaPerUnit = oldQuotaPerUnit
		_ = sqlDB.Close()
	})
	dbmodel.DB, dbmodel.LOG_DB = db, db
	common.RedisEnabled, config.BatchUpdateEnabled, config.LogConsumeEnabled = false, false, true
	config.ModelMetricsV2Enabled = false
	config.QuotaPerUnit = 500000
	common.GroupRatio = map[string]float64{"vercel-test": 1}
	common.ModelRatio = map[string]float64{modelName: 2, upstreamModel: 100}
	common.CompletionRatio = map[string]float64{modelName: 5, upstreamModel: 100}
	user := dbmodel.User{Username: "vercel-test", Quota: 1000000}
	require.NoError(t, db.Create(&user).Error)
	token := dbmodel.Token{UserId: user.Id, Key: "vercel-client-test", RemainQuota: 1000000}
	require.NoError(t, db.Create(&token).Error)
	channel := dbmodel.Channel{Type: common.ChannelTypeVercel, Name: "vercel-test", Key: "vercel-channel-test"}
	require.NoError(t, db.Create(&channel).Error)

	for _, stream := range []bool{false, true} {
		response := `{"id":"msg_vercel","type":"message","role":"assistant","model":"anthropic/claude-sonnet-4.6","content":[{"type":"text","text":"OK"}],"usage":{"input_tokens":10,"output_tokens":4}}`
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body struct {
				Model  string `json:"model"`
				Stream bool   `json:"stream"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Model != upstreamModel || body.Stream != stream {
				t.Errorf("unexpected upstream request %+v, error %v", body, err)
			}
			if r.Header.Get("x-api-key") != channel.Key || r.Header.Get("Authorization") != "" {
				t.Error("Vercel did not receive the selected channel key")
			}
			if stream {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte("event: message_start\ndata: {\"type\":\"message_start\",\"message\":" + response + "}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"))
			} else {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(response))
			}
		}))
		t.Cleanup(server.Close)
		util.HTTPClient = server.Client()
		writer := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(writer)
		input := `{"model":"claude-sonnet-4-6","messages":[{"role":"user","content":"hi"}],"max_tokens":16,"stream":` + strconv.FormatBool(stream) + "}"
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(input))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Set("id", user.Id)
		c.Set("token_id", token.Id)
		c.Set("channel", channel.Type)
		c.Set("channel_id", channel.Id)
		c.Set("actual_key", channel.Key)
		c.Set("group", "vercel-test")
		c.Set("original_model", modelName)
		c.Set("base_url", server.URL)
		require.Nil(t, RelayClaudeNative(c))
		require.Contains(t, writer.Body.String(), upstreamModel)
		if stream {
			require.Contains(t, writer.Body.String(), "message_stop")
		}

		var log dbmodel.Log
		require.Eventually(t, func() bool {
			return db.Where("channel_id = ? AND is_stream = ?", channel.Id, stream).Take(&log).Error == nil
		}, time.Second, 10*time.Millisecond)
		require.Equal(t, modelName, log.ModelName)
		require.Equal(t, 60, log.Quota)
	}
	var stored dbmodel.User
	require.NoError(t, db.First(&stored, user.Id).Error)
	require.EqualValues(t, 1000000-120, stored.Quota)
}

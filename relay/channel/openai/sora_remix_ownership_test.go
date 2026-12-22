package openai

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/config"
	dbmodel "github.com/songquanpeng/one-api/model"
	"github.com/songquanpeng/one-api/relay/util"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// /v1/video/generations 的 sora remix 用原视频所在渠道的 key 请求上游：只能 remix 自己的视频。
func TestSoraRemixRequiresOwnVideo(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: gormlogger.Default.LogMode(gormlogger.Silent)})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(&dbmodel.User{}, &dbmodel.Video{}, &dbmodel.Channel{}))
	oldDB, oldRedis := dbmodel.DB, common.RedisEnabled
	t.Cleanup(func() {
		dbmodel.DB, common.RedisEnabled = oldDB, oldRedis
		_ = sqlDB.Close()
	})
	dbmodel.DB, common.RedisEnabled = db, false

	var hits atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"rejected by test upstream"}}`))
	}))
	t.Cleanup(upstream.Close)
	base := upstream.URL
	require.NoError(t, db.Create(&dbmodel.Channel{Id: 7, Key: "owner-channel-key", BaseURL: &base, Status: 1}).Error)
	require.NoError(t, db.Create(&dbmodel.User{Id: 1, Username: "owner", Quota: int64(100 * config.QuotaPerUnit), AccessToken: "t1", AffCode: "a1"}).Error)
	require.NoError(t, db.Create(&dbmodel.User{Id: 2, Username: "other", Quota: int64(100 * config.QuotaPerUnit), AccessToken: "t2", AffCode: "a2"}).Error)
	require.NoError(t, db.Create(&dbmodel.Video{TaskId: "task-sora-owner", VideoId: "video_owner", Provider: "sora", UserId: 1, ChannelId: 7}).Error)

	gin.SetMode(gin.TestMode)
	remix := func(userID int, videoID string) (int, string) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		body := `{"model":"sora-2-remix","video_id":"` + videoID + `","prompt":"again"}`
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/video/generations", strings.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")
		meta := &util.RelayMeta{UserId: userID, ActualModelName: "sora-2-remix", OriginModelName: "sora-2-remix"}
		_, apiErr := (&VideoAdaptor{}).HandleVideoRequest(c, nil, meta)
		require.NotNil(t, apiErr)
		return apiErr.StatusCode, strings.ReplaceAll(apiErr.Error.Message, videoID, "{id}")
	}

	missingStatus, missingMessage := remix(2, "video_missing")
	otherStatus, otherMessage := remix(2, "video_owner")
	require.Equal(t, int64(0), hits.Load(), "不能用原视频渠道的 key 去 remix 别人的视频")
	require.Equal(t, http.StatusNotFound, otherStatus)
	require.Equal(t, missingStatus, otherStatus)
	require.Equal(t, missingMessage, otherMessage)

	// 视频主人照常转发到原视频所在的渠道。
	remix(1, "video_owner")
	require.Equal(t, int64(1), hits.Load())
}

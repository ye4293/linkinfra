package keling

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/songquanpeng/one-api/common"
	dbmodel "github.com/songquanpeng/one-api/model"
	"github.com/songquanpeng/one-api/relay/util"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// kling-lip 按 video_id 找原视频所在的渠道并对这个视频做对口型：只能用自己的视频。
func TestKlingLipRequiresOwnVideo(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: gormlogger.Default.LogMode(gormlogger.Silent)})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(&dbmodel.Video{}, &dbmodel.Channel{}))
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
		_, _ = w.Write([]byte(`{"code":1201,"message":"rejected by test upstream"}`))
	}))
	t.Cleanup(upstream.Close)
	base := upstream.URL
	require.NoError(t, db.Create(&dbmodel.Channel{Id: 7, Type: common.ChannelTypeOpenAI, Key: "owner-channel-key", BaseURL: &base, Status: 1}).Error)
	require.NoError(t, db.Create(&dbmodel.Video{TaskId: "task-kling-owner", VideoId: "video_owner", Provider: "kling", UserId: 1, ChannelId: 7}).Error)

	gin.SetMode(gin.TestMode)
	lip := func(userID int, videoID string) (int, string) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		body := `{"input":{"video_id":"` + videoID + `","mode":"text2video","text":"hi"}}`
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/video/generations", strings.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")
		meta := &util.RelayMeta{UserId: userID, OriginModelName: "kling-lip", ActualModelName: "kling-lip",
			ChannelType: common.ChannelTypeOpenAI, BaseURL: base, APIKey: "requester-channel-key"}
		_, apiErr := (&VideoAdaptor{}).HandleVideoRequest(c, nil, meta)
		require.NotNil(t, apiErr)
		return apiErr.StatusCode, strings.ReplaceAll(apiErr.Error.Message, videoID, "{id}")
	}

	missingStatus, missingMessage := lip(2, "video_missing")
	otherStatus, otherMessage := lip(2, "video_owner")
	require.Equal(t, int64(0), hits.Load(), "不能对别人的视频做对口型")
	require.Equal(t, missingStatus, otherStatus)
	require.Equal(t, missingMessage, otherMessage)

	// 视频主人照常请求上游。
	lip(1, "video_owner")
	require.Equal(t, int64(1), hits.Load())
}

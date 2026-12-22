package controller

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/songquanpeng/one-api/common/config"
	"github.com/songquanpeng/one-api/model"
	"github.com/songquanpeng/one-api/relay/channel/doubao"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

func setupVideoSettlementDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: gormlogger.Default.LogMode(gormlogger.Silent)})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Video{}, &model.Channel{}, &model.Log{}))
	oldDB, oldLogs, oldBatch := model.DB, model.LOG_DB, config.BatchUpdateEnabled
	t.Cleanup(func() {
		model.DB, model.LOG_DB, config.BatchUpdateEnabled = oldDB, oldLogs, oldBatch
		_ = sqlDB.Close()
	})
	model.DB, model.LOG_DB, config.BatchUpdateEnabled = db, db, false
	require.NoError(t, db.Create(&model.User{Id: 1, Username: "owner", Quota: 1000, AccessToken: "t1", AffCode: "a1"}).Error)
	require.NoError(t, db.Create(&model.User{Id: 2, Username: "other", Quota: 1000, AccessToken: "t2", AffCode: "a2"}).Error)
	return db
}

func userQuota(t *testing.T, id int) int64 {
	t.Helper()
	var u model.User
	require.NoError(t, model.DB.First(&u, id).Error)
	return u.Quota
}

// 并发查询同一个失败的任务：只能退一次款；失败之后状态不再变化。
func TestVideoTaskFailureRefundsOnce(t *testing.T) {
	db := setupVideoSettlementDB(t)
	require.NoError(t, db.Create(&model.Video{TaskId: "task-f", Provider: "minimax", Status: "processing", Quota: 100, UserId: 1}).Error)

	var wg sync.WaitGroup
	var mu sync.Mutex
	refunds := 0
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if UpdateVideoTaskStatus("task-f", "failed", "upstream failed") {
				CompensateVideoTask("task-f")
				mu.Lock()
				refunds++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	require.Equal(t, 1, refunds)
	require.Equal(t, int64(1100), userQuota(t, 1))

	// 失败之后改回处理中、再失败：不能再退一次。
	require.False(t, UpdateVideoTaskStatus("task-f", "processing", ""))
	require.False(t, UpdateVideoTaskStatus("task-f", "failed", "again"))
	require.Equal(t, int64(1100), userQuota(t, 1))
}

// 豆包任务成功后每查一次结果都会走结算：只能按实际用量结算一次，差额记在任务主人身上。
func TestDoubaoVideoResultSettlesOnce(t *testing.T) {
	db := setupVideoSettlementDB(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"id":"cgt-1","model":"doubao-seedance-1-0-lite","status":"succeeded","content":{"video_url":"https://example.com/v.mp4"},"usage":{"completion_tokens":10,"total_tokens":10}}`))
	}))
	t.Cleanup(upstream.Close)
	base := upstream.URL
	channel := model.Channel{Id: 9, Key: "sk", BaseURL: &base, Status: 1}
	require.NoError(t, db.Create(&channel).Error)
	// 预扣了 100000，实际用量（10 token）远低于它：差额是退款。
	require.NoError(t, db.Create(&model.Video{TaskId: "cgt-1", Provider: "doubao", Status: "processing", Quota: 100000, UserId: 1, ChannelId: 9}).Error)

	gin.SetMode(gin.TestMode)
	adaptor := &doubao.VideoAdaptor{}
	for i := 0; i < 3; i++ {
		var task model.Video
		require.NoError(t, db.Where("task_id = ?", "cgt-1").First(&task).Error)
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/v1/video/generations/result", nil)
		c.Set("token_id", 12345) // 发起查询的令牌不属于任务主人
		_, apiErr := adaptor.HandleVideoResult(c, &task, &channel, nil)
		require.Nil(t, apiErr)
	}

	var task model.Video
	require.NoError(t, db.Where("task_id = ?", "cgt-1").First(&task).Error)
	require.Less(t, task.Quota, int64(100000), "记录上的额度改成实际额度")
	require.Equal(t, int64(1000)+100000-task.Quota, userQuota(t, 1), "只退一次差额")
	require.Equal(t, int64(1000), userQuota(t, 2))
}

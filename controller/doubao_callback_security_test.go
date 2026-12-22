package controller

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/songquanpeng/one-api/model"
	doubaomodel "github.com/songquanpeng/one-api/relay/channel/doubao"
)

// fakeDoubaoUpstream 模拟豆包的任务查询接口，返回的状态由测试控制。
type fakeDoubaoUpstream struct {
	status  atomic.Value // string
	queries atomic.Int32
	server  *httptest.Server
}

func newFakeDoubaoUpstream(t *testing.T, status string) *fakeDoubaoUpstream {
	t.Helper()
	f := &fakeDoubaoUpstream{}
	f.status.Store(status)
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.queries.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"cgt-task-1","status":"` + f.status.Load().(string) + `"}`))
	}))
	t.Cleanup(f.server.Close)
	return f
}

// setupDoubaoCallbackTest 建一个用户（余额 1000）、一个指向假上游的渠道和一个 processing 中、预扣了 100 的豆包任务。
func setupDoubaoCallbackTest(t *testing.T, upstreamStatus string) (*fakeDoubaoUpstream, *gin.Engine) {
	t.Helper()
	db := setupTestDB(t)
	if err := db.AutoMigrate(&model.Video{}, &model.Channel{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	upstream := newFakeDoubaoUpstream(t, upstreamStatus)

	if err := db.Create(&model.User{Id: 7, Username: "victim", Password: "x", Quota: 1000, Status: 1}).Error; err != nil {
		t.Fatalf("create user: %v", err)
	}
	baseURL := upstream.server.URL
	if err := db.Create(&model.Channel{Id: 3, Name: "doubao", Key: "sk-channel", BaseURL: &baseURL, Status: 1}).Error; err != nil {
		t.Fatalf("create channel: %v", err)
	}
	if err := db.Create(&model.Video{TaskId: "cgt-task-1", Provider: doubaoVideoProvider, Status: "processing", Quota: 100, UserId: 7, ChannelId: 3}).Error; err != nil {
		t.Fatalf("create video: %v", err)
	}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/doubao/internal/callback", HandleDoubaoCallback)
	return upstream, r
}

func postDoubaoCallback(t *testing.T, r *gin.Engine, status string) {
	t.Helper()
	// 每次回调前清掉节流记录，测试关心的是状态机，不是节流。
	doubaoCallbackLastRefresh = sync.Map{}
	req := httptest.NewRequest(http.MethodPost, "/doubao/internal/callback",
		bytes.NewBufferString(`{"id":"cgt-task-1","status":"`+status+`"}`))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("callback status = %d, body = %s", w.Code, w.Body.String())
	}
}

func doubaoTestState(t *testing.T) (quota int64, status string) {
	t.Helper()
	var u model.User
	if err := model.DB.First(&u, 7).Error; err != nil {
		t.Fatalf("load user: %v", err)
	}
	var v model.Video
	if err := model.DB.Where("task_id = ?", "cgt-task-1").First(&v).Error; err != nil {
		t.Fatalf("load video: %v", err)
	}
	return u.Quota, v.Status
}

// 伪造的 failed 回调不能改状态、不能退款：以上游查询结果为准。
func TestDoubaoCallbackIgnoresForgedPayload(t *testing.T) {
	upstream, r := setupDoubaoCallbackTest(t, "running")

	postDoubaoCallback(t, r, "failed")

	quota, status := doubaoTestState(t)
	if status != "processing" || quota != 1000 {
		t.Fatalf("forged callback changed state: status=%s quota=%d", status, quota)
	}
	if upstream.queries.Load() != 1 {
		t.Fatalf("callback should trigger exactly one upstream query, got %d", upstream.queries.Load())
	}
}

// 交替发 failed / running 回调刷退款：只能退一次，终态不能回退。
func TestDoubaoCallbackRefundsOnlyOnce(t *testing.T) {
	upstream, r := setupDoubaoCallbackTest(t, "failed")

	postDoubaoCallback(t, r, "failed")
	quota, status := doubaoTestState(t)
	if status != "failed" || quota != 1100 {
		t.Fatalf("after real failure: status=%s quota=%d, want failed/1100", status, quota)
	}

	// 即使上游此后（被认为）返回 running，也不能把终态改回 processing。
	upstream.status.Store("running")
	postDoubaoCallback(t, r, "running")
	upstream.status.Store("failed")
	postDoubaoCallback(t, r, "failed")

	quota, status = doubaoTestState(t)
	if status != "failed" || quota != 1100 {
		t.Fatalf("after replay: status=%s quota=%d, want failed/1100", status, quota)
	}
}

// GET 查询、回调和轮询可能同时处理同一个任务：并发下也只能退一次。
func TestDoubaoConcurrentFailureRefundsOnce(t *testing.T) {
	setupDoubaoCallbackTest(t, "failed")

	var task model.Video
	if err := model.DB.Where("task_id = ?", "cgt-task-1").First(&task).Error; err != nil {
		t.Fatalf("load video: %v", err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			snapshot := task // 每个请求都读到了 processing
			updateDoubaoTaskStatus(context.Background(), "cgt-task-1", &snapshot, &doubaomodel.DoubaoVideoResult{ID: "cgt-task-1", Status: "failed"})
		}()
	}
	wg.Wait()

	quota, status := doubaoTestState(t)
	if status != "failed" || quota != 1100 {
		t.Fatalf("concurrent failure: status=%s quota=%d, want failed/1100", status, quota)
	}
}

// 已结束的任务收到回调不再查上游。
func TestDoubaoCallbackSkipsFinishedTask(t *testing.T) {
	upstream, r := setupDoubaoCallbackTest(t, "failed")
	if err := model.DB.Model(&model.Video{}).Where("task_id = ?", "cgt-task-1").Update("status", "succeed").Error; err != nil {
		t.Fatalf("update: %v", err)
	}

	postDoubaoCallback(t, r, "failed")

	if upstream.queries.Load() != 0 {
		t.Fatalf("finished task should not query upstream, got %d queries", upstream.queries.Load())
	}
	quota, status := doubaoTestState(t)
	if status != "succeed" || quota != 1000 {
		t.Fatalf("finished task changed: status=%s quota=%d", status, quota)
	}
}

// GET 查询路径不经过回调入口的过滤，直接调 updateDoubaoTaskStatus：
// 已失败（已退款）的任务不能被改回 processing，否则下一次 failed 又会退款。
func TestDoubaoFinishedTaskCannotRevert(t *testing.T) {
	setupDoubaoCallbackTest(t, "failed")
	ctx := context.Background()
	load := func() model.Video {
		var v model.Video
		if err := model.DB.Where("task_id = ?", "cgt-task-1").First(&v).Error; err != nil {
			t.Fatalf("load video: %v", err)
		}
		return v
	}

	v := load()
	updateDoubaoTaskStatus(ctx, "cgt-task-1", &v, &doubaomodel.DoubaoVideoResult{ID: "cgt-task-1", Status: "failed"})
	v = load()
	updateDoubaoTaskStatus(ctx, "cgt-task-1", &v, &doubaomodel.DoubaoVideoResult{ID: "cgt-task-1", Status: "running"})
	v = load()
	updateDoubaoTaskStatus(ctx, "cgt-task-1", &v, &doubaomodel.DoubaoVideoResult{ID: "cgt-task-1", Status: "failed"})

	quota, status := doubaoTestState(t)
	if status != "failed" || quota != 1100 {
		t.Fatalf("status=%s quota=%d, want failed/1100", status, quota)
	}
}

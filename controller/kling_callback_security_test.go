package controller

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/model"
	"github.com/songquanpeng/one-api/relay/channel/kling"
)

const klingTestUserQuota = int64(10_000_000)

// setupKlingCallbackTest 建两个用户各一个已提交的可灵视频任务，返回 (受害者任务 id, 攻击者任务 id, router)。
// 计价规则用 USD 固定价，避免测试去请求汇率接口。
func setupKlingCallbackTest(t *testing.T) (victimTask, attackerTask model.Video, r *gin.Engine) {
	t.Helper()
	db := setupTestDB(t)
	if err := db.AutoMigrate(&model.Video{}, &model.Image{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	oldRules := common.VideoPricingRules2JSONString()
	if err := common.UpdateVideoPricingRulesByJSONString(`[{"model":"kling-sec-test","type":"*","mode":"*","duration":"*","resolution":"*","sound":"*","pricing_type":"fixed","price":1,"currency":"USD","priority":100}]`); err != nil {
		t.Fatalf("set pricing: %v", err)
	}
	t.Cleanup(func() { _ = common.UpdateVideoPricingRulesByJSONString(oldRules) })

	for _, u := range []model.User{
		{Id: 7, Username: "victim", Password: "x", Quota: klingTestUserQuota, Status: 1, AccessToken: "at-victim", AffCode: "aff7"},
		{Id: 8, Username: "attacker", Password: "x", Quota: klingTestUserQuota, Status: 1, AccessToken: "at-attacker", AffCode: "aff8"},
	} {
		if err := db.Create(&u).Error; err != nil {
			t.Fatalf("create user: %v", err)
		}
	}
	victimTask = model.Video{TaskId: "kt-victim", Provider: "kling", Status: kling.TaskStatusSubmitted, UserId: 7, Model: "kling-sec-test", Type: "text2video", Duration: "5"}
	attackerTask = model.Video{TaskId: "kt-attacker", Provider: "kling", Status: kling.TaskStatusSubmitted, UserId: 8, Model: "kling-sec-test", Type: "text2video", Duration: "5"}
	for _, v := range []*model.Video{&victimTask, &attackerTask} {
		if err := db.Create(v).Error; err != nil {
			t.Fatalf("create video: %v", err)
		}
	}

	gin.SetMode(gin.TestMode)
	r = gin.New()
	r.POST("/kling/internal/callback", HandleKlingCallback)
	return victimTask, attackerTask, r
}

func postKlingCallback(r *gin.Engine, target, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, target, bytes.NewBufferString(body))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

// signedKlingPath 取 BuildSignedCallbackURL 生成的地址里的路径和查询串。
func signedKlingPath(kind string, id int64) string {
	return kling.BuildSignedCallbackURL("", kind, id)
}

func loadKlingTestState(t *testing.T, userId int, taskId int64) (quota int64, status string) {
	t.Helper()
	var u model.User
	if err := model.DB.First(&u, userId).Error; err != nil {
		t.Fatalf("load user: %v", err)
	}
	var v model.Video
	if err := model.DB.First(&v, taskId).Error; err != nil {
		t.Fatalf("load video: %v", err)
	}
	return u.Quota, v.Status
}

func klingSucceedBody(taskID string, extra string) string {
	return fmt.Sprintf(`{"task_id":%q,"task_status":"succeed","task_result":{"videos":[{"id":"v1","url":"https://example.com/v.mp4","duration":"5"}]}%s}`, taskID, extra)
}

// 签名不对的回调直接拒绝，不改任务。
func TestKlingCallbackRejectsBadSignature(t *testing.T) {
	victim, _, r := setupKlingCallbackTest(t)

	w := postKlingCallback(r, fmt.Sprintf("/kling/internal/callback?kind=video&tid=%d&sig=deadbeef", victim.Id), klingSucceedBody("kt-victim", ""))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", w.Code)
	}
	// 视频任务的签名不能拿来冒充同 id 的图片任务。
	videoSig := signedKlingPath(kling.CallbackKindVideo, victim.Id)
	asImage := bytes.Replace([]byte(videoSig), []byte("kind=video"), []byte("kind=image"), 1)
	if w := postKlingCallback(r, string(asImage), klingSucceedBody("kt-victim", "")); w.Code != http.StatusUnauthorized {
		t.Fatalf("kind swap status = %d, want 401", w.Code)
	}

	if quota, status := loadKlingTestState(t, 7, victim.Id); quota != klingTestUserQuota || status != kling.TaskStatusSubmitted {
		t.Fatalf("task changed: quota=%d status=%s", quota, status)
	}
}

// 回调体里的 external_task_id 是我们的自增 id，不能再用它找任务（否则可以改任意用户的任务）。
func TestKlingCallbackIgnoresExternalTaskID(t *testing.T) {
	victim, attacker, r := setupKlingCallbackTest(t)

	// 攻击者拿自己任务的合法回调地址（假设泄露），在回调体里指向受害者的任务。
	body := fmt.Sprintf(`{"task_id":"kt-attacker","task_status":"failed","external_task_id":"%d"}`, victim.Id)
	if w := postKlingCallback(r, signedKlingPath(kling.CallbackKindVideo, attacker.Id), body); w.Code != http.StatusOK {
		t.Fatalf("signed callback status = %d, body = %s", w.Code, w.Body.String())
	}
	// 宽限期内的未签名回调同样不认 external_task_id。
	body = fmt.Sprintf(`{"task_status":"failed","external_task_id":"%d"}`, victim.Id)
	postKlingCallback(r, "/kling/internal/callback", body)

	if _, status := loadKlingTestState(t, 7, victim.Id); status != kling.TaskStatusSubmitted {
		t.Fatalf("victim task changed to %s", status)
	}
	if _, status := loadKlingTestState(t, 8, attacker.Id); status != kling.TaskStatusFailed {
		t.Fatalf("attacker task status = %s, want failed", status)
	}
}

// 签名地址里的任务与回调体里的 task_id 对不上时拒绝。
func TestKlingCallbackRejectsTaskMismatch(t *testing.T) {
	victim, attacker, r := setupKlingCallbackTest(t)

	w := postKlingCallback(r, signedKlingPath(kling.CallbackKindVideo, attacker.Id), klingSucceedBody(victim.TaskId, ""))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", w.Code)
	}
	if _, status := loadKlingTestState(t, 8, attacker.Id); status != kling.TaskStatusSubmitted {
		t.Fatalf("attacker task changed to %s", status)
	}
}

// 可灵重发的成功回调并发到达时只扣一次费。
func TestKlingDuplicateSucceedCallbacksChargeOnce(t *testing.T) {
	victim, _, r := setupKlingCallbackTest(t)
	path := signedKlingPath(kling.CallbackKindVideo, victim.Id)

	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			postKlingCallback(r, path, klingSucceedBody("kt-victim", ""))
		}()
	}
	wg.Wait()

	quota, status := loadKlingTestState(t, 7, victim.Id)
	if status != kling.TaskStatusSucceed {
		t.Fatalf("status = %s, want succeed", status)
	}
	var v model.Video
	model.DB.First(&v, victim.Id)
	if v.Quota <= 0 {
		t.Fatalf("expected a positive charge, got %d", v.Quota)
	}
	if quota != klingTestUserQuota-v.Quota {
		t.Fatalf("quota = %d, want %d (charged once)", quota, klingTestUserQuota-v.Quota)
	}
}

// 已结束的任务不能被处理中的回调改回去。
func TestKlingProgressCallbackDoesNotReopenFinishedTask(t *testing.T) {
	victim, _, r := setupKlingCallbackTest(t)
	path := signedKlingPath(kling.CallbackKindVideo, victim.Id)

	postKlingCallback(r, path, `{"task_id":"kt-victim","task_status":"failed"}`)
	postKlingCallback(r, path, `{"task_id":"kt-victim","task_status":"processing"}`)
	postKlingCallback(r, path, klingSucceedBody("kt-victim", ""))

	quota, status := loadKlingTestState(t, 7, victim.Id)
	if status != kling.TaskStatusFailed || quota != klingTestUserQuota {
		t.Fatalf("status=%s quota=%d, want failed/unchanged", status, quota)
	}
}

// 处理中回调读到任务后、写库前，另一个回调先把任务改成了终态：处理中回调不能用整行保存把终态覆盖回去。
func TestKlingStaleProgressCallbackDoesNotOverwriteFinalStatus(t *testing.T) {
	victim, _, r := setupKlingCallbackTest(t)

	stale, err := kling.NewTaskManager().FindTaskByCallbackAuth(kling.CallbackAuth{Kind: kling.CallbackKindVideo, ID: victim.Id, Signed: true})
	if err != nil {
		t.Fatalf("find task: %v", err)
	}
	postKlingCallback(r, signedKlingPath(kling.CallbackKindVideo, victim.Id), `{"task_id":"kt-victim","task_status":"failed"}`)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/kling/internal/callback", nil)
	handleCallback(c, stale, &kling.CallbackNotification{TaskID: "kt-victim", TaskStatus: kling.TaskStatusProcessing})

	if _, status := loadKlingTestState(t, 7, victim.Id); status != kling.TaskStatusFailed {
		t.Fatalf("final status overwritten to %s", status)
	}
}

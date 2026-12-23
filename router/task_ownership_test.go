package router

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/config"
	"github.com/songquanpeng/one-api/model"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// taskOwnershipEnv：真实的转发路由和令牌鉴权，内存 SQLite，一个会计数的假上游。
// 所有任务都属于 owner；other 是另一个正常用户，拿到了 owner 的任务 id。
type taskOwnershipEnv struct {
	t         *testing.T
	db        *gorm.DB
	gateway   *httptest.Server
	hits      atomic.Int64
	ownerAuth string
	otherAuth string
	owner     model.User
}

type taskResponse struct {
	status int
	body   string
}

func newTaskOwnershipEnv(t *testing.T) *taskOwnershipEnv {
	t.Helper()
	// 假上游是本机的 httptest 服务器，相当于自建在内网的上游。
	t.Setenv("UPSTREAM_ALLOWED_IPS", "127.0.0.1")
	gin.SetMode(gin.TestMode)
	db := useConsoleDB(t, &model.Channel{}, &model.Ability{}, &model.Video{}, &model.Image{})
	oldBatch := config.BatchUpdateEnabled
	t.Cleanup(func() { config.BatchUpdateEnabled = oldBatch })
	config.BatchUpdateEnabled = false

	env := &taskOwnershipEnv{t: t, db: db}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		env.hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if r.Method != http.MethodGet {
			// 生成类请求一律拒绝，避免走到结算；测试只关心有没有请求上游。
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"message":"rejected by test upstream"}}`)
			return
		}
		_, _ = io.WriteString(w, `{"id":"upstream-task","status":"running"}`)
	}))
	t.Cleanup(upstream.Close)

	base := upstream.URL
	channel := model.Channel{Id: 1, Name: "shared", Type: common.ChannelTypeOpenAI, Key: "upstream-key", BaseURL: &base,
		Status: common.ChannelStatusEnabled, Group: "Start", Models: "wan2.6-i2v"}
	require.NoError(t, db.Create(&channel).Error)
	// 阿里视频的查询路由经过 Distribute：两个用户都能分到这个渠道，否则测不出“用自己的渠道去查别人的任务”。
	require.NoError(t, db.Create(&model.Ability{Group: "Start", Model: "wan2.6-i2v", ChannelId: 1, Enabled: true}).Error)

	newUser := func(name string) (model.User, string) {
		user := model.User{Username: name, DisplayName: name, Role: common.RoleCommonUser, Status: common.UserStatusEnabled,
			AccessToken: "access-" + name, AffCode: "aff-" + name, Group: "Start", Quota: 1000000}
		require.NoError(t, db.Create(&user).Error)
		require.NoError(t, db.Create(&model.Token{UserId: user.Id, Key: "task" + name, Name: name, Status: common.TokenStatusEnabled,
			ExpiredTime: -1, UnlimitedQuota: true}).Error)
		return user, "Bearer sk-task" + name
	}
	env.owner, env.ownerAuth = newUser("owner")
	_, env.otherAuth = newUser("other")

	r := gin.New()
	SetRelayRouter(r)
	env.gateway = httptest.NewServer(r)
	t.Cleanup(env.gateway.Close)
	return env
}

func (env *taskOwnershipEnv) addVideo(v model.Video) {
	env.t.Helper()
	v.UserId, v.ChannelId = env.owner.Id, 1
	require.NoError(env.t, env.db.Create(&v).Error)
}

func (env *taskOwnershipEnv) addImage(img model.Image) {
	env.t.Helper()
	img.UserId, img.ChannelId = env.owner.Id, 1
	require.NoError(env.t, env.db.Create(&img).Error)
}

func (env *taskOwnershipEnv) do(method, path, auth, body string) taskResponse {
	env.t.Helper()
	var reader io.Reader
	if body != "" {
		reader = bytes.NewReader([]byte(body))
	}
	req, err := http.NewRequest(method, env.gateway.URL+path, reader)
	require.NoError(env.t, err)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	res, err := env.gateway.Client().Do(req)
	require.NoError(env.t, err)
	defer res.Body.Close()
	raw, err := io.ReadAll(res.Body)
	require.NoError(env.t, err)
	return taskResponse{status: res.StatusCode, body: string(raw)}
}

// taskOwnershipCase 描述一个“按用户给的 id 查任务”的入口。
// path / body 里的 {id} 替换成任务 id；missing 是库里不存在的 id（Runway 要带前缀）。
type taskOwnershipCase struct {
	name    string
	method  string
	path    string
	body    string
	ownedID string
	missing string
	// ownerStatus 是任务主人自己请求时应得的状态码。
	ownerStatus int
	// ownerUpstream 任务主人自己请求时是否应该请求上游。
	ownerUpstream bool
	// ownerContains 任务主人自己请求时响应里应有的内容（为空不检查）。
	ownerContains string
}

func (env *taskOwnershipEnv) run(tc taskOwnershipCase) {
	t := env.t
	fill := func(s, id string) string { return strings.ReplaceAll(s, "{id}", id) }
	missing := tc.missing
	if missing == "" {
		missing = "missing-task-id"
	}

	before := env.hits.Load()
	notFound := env.do(tc.method, fill(tc.path, missing), env.otherAuth, fill(tc.body, missing))
	require.Equal(t, before, env.hits.Load(), "%s: 不存在的任务不应请求上游", tc.name)

	// 别人的任务：响应与不存在的任务完全一样（id 换回来之后），且不请求上游。
	before = env.hits.Load()
	other := env.do(tc.method, fill(tc.path, tc.ownedID), env.otherAuth, fill(tc.body, tc.ownedID))
	require.Equal(t, before, env.hits.Load(), "%s: 查别人的任务不应请求上游，响应: %d %s", tc.name, other.status, other.body)
	require.Equal(t, notFound.status, other.status, "%s: 查别人的任务应与任务不存在同样处理，响应: %s", tc.name, other.body)
	require.Equal(t, strings.ReplaceAll(notFound.body, missing, tc.ownedID), other.body, "%s", tc.name)
	require.NotEqual(t, http.StatusOK, other.status, "%s", tc.name)

	// 任务主人自己查询照常。
	before = env.hits.Load()
	owner := env.do(tc.method, fill(tc.path, tc.ownedID), env.ownerAuth, fill(tc.body, tc.ownedID))
	require.Equal(t, tc.ownerStatus, owner.status, "%s: 任务主人的响应: %s", tc.name, owner.body)
	if tc.ownerUpstream {
		require.Greater(t, env.hits.Load(), before, "%s: 任务主人的请求应转发到上游", tc.name)
	} else {
		require.Equal(t, before, env.hits.Load(), "%s: 任务主人的这个请求不需要上游", tc.name)
	}
	if tc.ownerContains != "" {
		require.Contains(t, owner.body, tc.ownerContains, tc.name)
	}
}

// 视频任务结果（统一入口 /v1/video/generations/result 和豆包兼容路径）只能查自己的任务。
func TestTaskOwnershipVideoResult(t *testing.T) {
	env := newTaskOwnershipEnv(t)
	env.addVideo(model.Video{TaskId: "cgt-owner-1", Provider: "doubao", Status: "processing", Quota: 100})
	for _, tc := range []taskOwnershipCase{
		{name: "video result", method: "GET", path: "/v1/video/generations/result?taskid={id}", ownedID: "cgt-owner-1", ownerStatus: http.StatusOK, ownerUpstream: true},
		{name: "doubao compat result", method: "GET", path: "/api/v3/contents/generations/tasks/{id}", ownedID: "cgt-owner-1", ownerStatus: http.StatusOK, ownerUpstream: true},
	} {
		env.run(tc)
	}
}

// 豆包 v2 查询需要令牌，且只能查自己的任务（包括已经成功、直接返回缓存地址的任务）。
func TestTaskOwnershipDoubaoV2Result(t *testing.T) {
	env := newTaskOwnershipEnv(t)
	env.addVideo(model.Video{TaskId: "cgt-v2-run", Provider: "doubao", Status: "processing", Quota: 100})
	env.addVideo(model.Video{TaskId: "cgt-v2-done", Provider: "doubao", Status: "succeed", StoreUrl: "https://cdn.example/owner.mp4"})

	for _, auth := range []string{"", "Bearer sk-not-a-token"} {
		before := env.hits.Load()
		res := env.do("GET", "/doubao/api/v3/contents/generations/tasks/cgt-v2-done", auth, "")
		require.Equal(t, http.StatusUnauthorized, res.status, res.body)
		require.NotContains(t, res.body, "owner.mp4")
		require.Equal(t, before, env.hits.Load())
	}

	env.run(taskOwnershipCase{name: "doubao v2 running", method: "GET", path: "/doubao/api/v3/contents/generations/tasks/{id}",
		ownedID: "cgt-v2-run", ownerStatus: http.StatusOK, ownerUpstream: true})
	env.run(taskOwnershipCase{name: "doubao v2 cached", method: "GET", path: "/doubao/api/v3/contents/generations/tasks/{id}",
		ownedID: "cgt-v2-done", ownerStatus: http.StatusOK, ownerContains: "owner.mp4"})
}

// Sora：结果、内容下载、character 查询，以及基于已有视频的 remix / edit / extension。
func TestTaskOwnershipSora(t *testing.T) {
	env := newTaskOwnershipEnv(t)
	env.addVideo(model.Video{TaskId: "video_owner_sora", Provider: "sora", Status: "processing", Quota: 100})
	env.addVideo(model.Video{TaskId: "char_owner_sora", Provider: "sora", Status: "succeed"})
	for _, tc := range []taskOwnershipCase{
		{name: "sora result", method: "GET", path: "/v1/videos/{id}", ownedID: "video_owner_sora", ownerStatus: http.StatusOK, ownerUpstream: true},
		{name: "sora content", method: "GET", path: "/v1/videos/{id}/content", ownedID: "video_owner_sora", ownerStatus: http.StatusOK, ownerUpstream: true},
		{name: "sora character", method: "GET", path: "/v1/videos/characters/{id}", ownedID: "char_owner_sora", ownerStatus: http.StatusOK, ownerUpstream: true},
		{name: "sora remix", method: "POST", path: "/v1/videos/{id}/remix", body: `{"prompt":"again"}`, ownedID: "video_owner_sora", ownerStatus: http.StatusBadRequest, ownerUpstream: true},
		{name: "sora edit", method: "POST", path: "/v1/videos/edits", body: `{"prompt":"again","video":{"id":"{id}"}}`, ownedID: "video_owner_sora", ownerStatus: http.StatusBadRequest, ownerUpstream: true},
		{name: "sora extension", method: "POST", path: "/v1/videos/extensions", body: `{"prompt":"again","video":{"id":"{id}"}}`, ownedID: "video_owner_sora", ownerStatus: http.StatusBadRequest, ownerUpstream: true},
	} {
		env.run(tc)
	}
}

// Runway 查询：视频任务和图片任务分别查两张表。
func TestTaskOwnershipRunway(t *testing.T) {
	env := newTaskOwnershipEnv(t)
	env.addVideo(model.Video{TaskId: "video-rw-owner", Provider: "runway", Status: "running"})
	env.addImage(model.Image{TaskId: "image-rw-owner", Provider: "runway", Status: "running"})
	for _, tc := range []taskOwnershipCase{
		{name: "runway video", method: "GET", path: "/runway/v1/tasks/{id}", ownedID: "video-rw-owner", missing: "video-rw-missing", ownerStatus: http.StatusOK, ownerUpstream: true},
		{name: "runway image", method: "GET", path: "/runway/v1/tasks/{id}", ownedID: "image-rw-owner", missing: "image-rw-missing", ownerStatus: http.StatusOK, ownerUpstream: true},
	} {
		env.run(tc)
	}
}

// xAI 和 Kling 的结果查询直接返回库里保存的结果。
func TestTaskOwnershipXaiAndKling(t *testing.T) {
	env := newTaskOwnershipEnv(t)
	env.addVideo(model.Video{TaskId: "xai-owner", Provider: "xai", Status: "succeed", Result: `{"status":"done","video":{"url":"https://cdn.example/xai-owner.mp4"}}`})
	env.addVideo(model.Video{TaskId: "kling-video-owner", Provider: "kling", Status: "succeed", Result: `{"task_id":"kling-video-owner","task_status":"succeed","task_result":{"videos":[{"url":"https://cdn.example/kling-owner.mp4"}]}}`})
	env.addImage(model.Image{TaskId: "kling-image-owner", Provider: "kling", Status: "processing"})
	for _, tc := range []taskOwnershipCase{
		{name: "xai result", method: "GET", path: "/xai/v1/videos/{id}", ownedID: "xai-owner", ownerStatus: http.StatusOK, ownerContains: "xai-owner.mp4"},
		{name: "kling video", method: "GET", path: "/kling/v1/video/{id}", ownedID: "kling-video-owner", ownerStatus: http.StatusOK, ownerContains: "kling-owner.mp4"},
		{name: "kling image", method: "GET", path: "/kling/v1/video/{id}", ownedID: "kling-image-owner", ownerStatus: http.StatusOK, ownerContains: "kling-image-owner"},
	} {
		env.run(tc)
	}
}

// 图片任务结果（/v1/async/images/result）和 Flux 查询（本地结果与 from_source 回源）。
func TestTaskOwnershipImageAndFlux(t *testing.T) {
	env := newTaskOwnershipEnv(t)
	env.addImage(model.Image{TaskId: "flux-run-owner", Provider: "flux", Status: "processing"})
	env.addImage(model.Image{TaskId: "flux-done-owner", Provider: "flux", Status: "success", Result: `{"id":"flux-done-owner","status":"Ready","result":{"sample":"https://cdn.example/flux-owner.png"}}`})
	for _, tc := range []taskOwnershipCase{
		{name: "async image result", method: "GET", path: "/v1/async/images/result?taskid={id}", ownedID: "flux-run-owner", ownerStatus: http.StatusOK, ownerUpstream: true},
		{name: "flux local", method: "GET", path: "/flux/v1/get_result?id={id}", ownedID: "flux-done-owner", ownerStatus: http.StatusOK, ownerContains: "flux-owner.png"},
		{name: "flux from source", method: "GET", path: "/flux/v1/get_result?id={id}&from_source=true", ownedID: "flux-done-owner", ownerStatus: http.StatusOK, ownerUpstream: true},
	} {
		env.run(tc)
	}
}

// 阿里万相查询：已成功的任务直接返回缓存地址；未完成的任务会用分发到的渠道查上游。
// 两个用户分到的是同一个渠道，所以不校验归属时 other 能用共享渠道查到 owner 的任务。
func TestTaskOwnershipAliVideo(t *testing.T) {
	env := newTaskOwnershipEnv(t)
	env.addVideo(model.Video{TaskId: "ali-done-owner", Provider: "ali", Status: "succeed", StoreUrl: "https://cdn.example/ali-owner.mp4"})
	env.addVideo(model.Video{TaskId: "ali-run-owner", Provider: "ali", Status: "processing"})
	for _, tc := range []taskOwnershipCase{
		{name: "ali cached", method: "GET", path: "/ali/api/v1/tasks/{id}", ownedID: "ali-done-owner", ownerStatus: http.StatusOK, ownerContains: "ali-owner.mp4"},
		{name: "ali running", method: "GET", path: "/ali/api/v1/tasks/{id}", ownedID: "ali-run-owner", ownerStatus: http.StatusOK, ownerUpstream: true},
	} {
		env.run(tc)
	}
}

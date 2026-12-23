package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/songquanpeng/one-api/common/config"
	"github.com/songquanpeng/one-api/common/logger"
	dbmodel "github.com/songquanpeng/one-api/model"
	doubaomodel "github.com/songquanpeng/one-api/relay/channel/doubao"
	"github.com/songquanpeng/one-api/relay/util"
)

const doubaoVideoProvider = "doubao"

// ─── 状态映射 ─────────────────────────────────────────────────────────────────

func mapDoubaoStatus(status string) string {
	switch status {
	case "succeeded":
		return "succeed"
	case "failed", "cancelled", "expired":
		return "failed"
	default: // queued, running
		return "processing"
	}
}

// ─── 请求上下文 ───────────────────────────────────────────────────────────────

// buildDoubaoMeta 从渠道信息构造最小 RelayMeta（供 poller 使用）
func buildDoubaoMeta(channel *dbmodel.Channel) *util.RelayMeta {
	meta := &util.RelayMeta{
		APIKey:    channel.Key,
		ChannelId: channel.Id,
		Config:    dbmodel.ChannelConfig{Proxy: channel.GetProxy()},
	}
	if channel.BaseURL != nil && *channel.BaseURL != "" {
		meta.BaseURL = *channel.BaseURL
	}
	return meta
}

// ─── 创建任务 ─────────────────────────────────────────────────────────────────

// RelayDoubaoVideoCreate 处理 POST doubao/api/v3/contents/generations/tasks
func RelayDoubaoVideoCreate(c *gin.Context) {
	ctx := c.Request.Context()
	meta := util.GetRelayMeta(c)

	body, err := io.ReadAll(c.Request.Body)
	if err != nil {
		respondError(c, err, "read_body_failed", http.StatusBadRequest)
		return
	}

	// 预扣费额度检查
	quota := doubaomodel.CalcPrePayQuota()
	userQuota, err := dbmodel.CacheGetUserQuota(ctx, meta.UserId)
	if err != nil {
		respondError(c, err, "get_quota_failed", http.StatusInternalServerError)
		return
	}
	if userQuota < quota {
		respondError(c, fmt.Errorf("insufficient quota"), "insufficient_quota", http.StatusPaymentRequired)
		return
	}

	// 获取渠道信息
	channel, err := dbmodel.GetChannelById(meta.ChannelId, true)
	if err != nil {
		respondError(c, err, "get_channel_failed", http.StatusInternalServerError)
		return
	}
	meta.APIKey = channel.Key
	if channel.BaseURL != nil && *channel.BaseURL != "" {
		meta.BaseURL = *channel.BaseURL
	}

	// 注入回调地址，让豆包上游在任务完成后主动通知我们
	body = injectDoubaoCallbackURL(ctx, body)

	adaptor := &doubaomodel.VideoAdaptor{}
	resp, err := adaptor.DoCreate(ctx, meta, body)
	if err != nil {
		respondError(c, err, "upstream_request_failed", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		respondError(c, err, "read_upstream_response_failed", http.StatusInternalServerError)
		return
	}

	createResp, parseErr := adaptor.ParseCreateResponse(respBody)
	if parseErr != nil {
		// 解析失败：透传原始响应，不扣费
		c.Data(resp.StatusCode, "application/json", respBody)
		return
	}

	// 上游业务错误：不扣费
	if createResp.Error != nil {
		logger.Error(ctx, fmt.Sprintf("[doubao] upstream error: code=%s, msg=%s", createResp.Error.Code, createResp.Error.Message))
		c.Data(resp.StatusCode, "application/json", respBody)
		return
	}

	taskID := createResp.ID

	// 预扣费
	if err := dbmodel.PostConsumeTokenQuota(meta.TokenId, quota); err != nil {
		logger.Error(ctx, fmt.Sprintf("[doubao] pre-deduct quota failed: %v", err))
	}
	_ = dbmodel.CacheUpdateUserQuota(ctx, meta.UserId)

	// 解析模型和提示词（供 DB 记录）
	model, prompt := parseDoubaoRequestMeta(body)

	// 写 DB 记录
	video := &dbmodel.Video{
		TaskId:    taskID,
		Provider:  doubaoVideoProvider,
		Model:     model,
		Type:      "text-to-video",
		Prompt:    prompt,
		Status:    "processing",
		Quota:     quota,
		UserId:    meta.UserId,
		Username:  dbmodel.GetUsernameById(meta.UserId),
		ChannelId: meta.ChannelId,
		CreatedAt: time.Now().Unix(),
	}
	if err := video.Insert(); err != nil {
		logger.Error(ctx, fmt.Sprintf("[doubao] insert video record failed: task_id=%s, %v", taskID, err))
	}

	logger.Info(ctx, fmt.Sprintf("[doubao] task created: task_id=%s, model=%s, user_id=%d, channel_id=%d, quota=%d", taskID, model, meta.UserId, meta.ChannelId, quota))

	c.Data(resp.StatusCode, "application/json", respBody)
}

// parseDoubaoRequestMeta 从请求体提取 model 和 prompt
func parseDoubaoRequestMeta(body []byte) (model, prompt string) {
	var req struct {
		Model   string `json:"model"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return "doubao-unknown", ""
	}
	model = req.Model
	if model == "" {
		model = "doubao-unknown"
	}
	for _, item := range req.Content {
		if item.Type == "text" && item.Text != "" {
			prompt = item.Text
			break
		}
	}
	return
}

// ─── 查询任务结果 ──────────────────────────────────────────────────────────────

// RelayDoubaoVideoResult 查询任务状态，同步更新 DB 并透传上游响应
func RelayDoubaoVideoResult(c *gin.Context) {
	ctx := c.Request.Context()
	taskID := c.Param("taskId")

	// 只查当前用户自己的任务：别人的任务按“不存在”处理，不返回缓存地址，也不请求上游
	videoTask, err := dbmodel.GetVideoTaskByIdAndUserId(taskID, c.GetInt("id"))
	if err != nil {
		respondError(c, fmt.Errorf("task not found: %s", taskID), "task_not_found", http.StatusNotFound)
		return
	}

	// 已成功且有缓存 URL，直接返回
	if videoTask.Status == "succeed" && videoTask.StoreUrl != "" {
		c.JSON(http.StatusOK, buildDoubaoCachedResponse(videoTask))
		return
	}

	channel, err := dbmodel.GetChannelById(videoTask.ChannelId, true)
	if err != nil {
		respondError(c, err, "get_channel_failed", http.StatusInternalServerError)
		return
	}

	adaptor := &doubaomodel.VideoAdaptor{}
	meta := buildDoubaoMeta(channel)

	resp, err := adaptor.DoQuery(ctx, meta, taskID)
	if err != nil {
		respondError(c, err, "upstream_request_failed", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		respondError(c, err, "read_response_failed", http.StatusInternalServerError)
		return
	}

	if queryResp, parseErr := adaptor.ParseQueryResponse(respBody); parseErr == nil {
		updateDoubaoTaskStatus(ctx, taskID, videoTask, queryResp)
	}

	c.Data(resp.StatusCode, "application/json", respBody)
}

func buildDoubaoCachedResponse(v *dbmodel.Video) map[string]interface{} {
	return map[string]interface{}{
		"id":     v.TaskId,
		"status": "succeeded",
		"content": map[string]interface{}{
			"video_url": v.StoreUrl,
		},
	}
}

// ─── 共享：任务状态更新 ────────────────────────────────────────────────────────

// isDoubaoTerminalStatus 判断任务是否已到终态。终态之后状态不再变化：
// 退款只在 processing→failed 这一步发生，允许终态回退的话同一个任务可以被反复退款。
func isDoubaoTerminalStatus(status string) bool {
	return status == "succeed" || status == "failed"
}

// updateDoubaoTaskStatus 处理状态变更并更新 DB（查询、回调、轮询共用）。
//
// queryResp 必须来自用我们自己的渠道 key 向上游查询的结果，不能是回调请求体：
// 回调接口没有鉴权，请求体谁都能伪造。
//
// 写库带上读到的旧状态作条件：GET 查询、回调和轮询可能同时处理同一个任务，
// 只有真正把状态改掉的那一次（RowsAffected == 1）才执行退款。
func updateDoubaoTaskStatus(ctx context.Context, taskID string, videoTask *dbmodel.Video, queryResp *doubaomodel.DoubaoVideoResult) {
	dbStatus := mapDoubaoStatus(queryResp.Status)

	if dbStatus == videoTask.Status {
		return
	}
	if isDoubaoTerminalStatus(videoTask.Status) {
		logger.Warn(ctx, fmt.Sprintf("[doubao] ignore status change of a finished task: task_id=%s, %s -> %s", taskID, videoTask.Status, dbStatus))
		return
	}

	updates := map[string]interface{}{
		"status":     dbStatus,
		"updated_at": time.Now().Unix(),
	}
	if queryResp.Status == "succeeded" && queryResp.Content != nil && queryResp.Content.VideoURL != "" {
		updates["store_url"] = queryResp.Content.VideoURL
	}
	if dbStatus == "failed" {
		updates["fail_reason"] = buildDoubaoFailMessage(queryResp)
	}
	if raw, err := json.Marshal(queryResp); err == nil {
		updates["result"] = string(raw)
	}

	result := dbmodel.DB.Model(&dbmodel.Video{}).
		Where("task_id = ? AND provider = ? AND status = ?", taskID, doubaoVideoProvider, videoTask.Status).
		Updates(updates)
	if result.Error != nil {
		logger.Error(ctx, fmt.Sprintf("[doubao] update task status failed: task_id=%s, %v", taskID, result.Error))
		return
	}
	if result.RowsAffected == 0 {
		// 别的请求已经先一步改了状态，由它负责后续处理。
		logger.Info(ctx, fmt.Sprintf("[doubao] status already changed by another request: task_id=%s", taskID))
		return
	}

	logger.Info(ctx, fmt.Sprintf("[doubao] status updated: task_id=%s, %s -> %s", taskID, videoTask.Status, dbStatus))

	if dbStatus == "failed" && videoTask.Status == "processing" {
		compensateDoubaoTask(taskID, videoTask)
	}
}

func buildDoubaoFailMessage(resp *doubaomodel.DoubaoVideoResult) string {
	if resp.Error != nil && resp.Error.Message != "" {
		if resp.Error.Code != "" {
			return fmt.Sprintf("[%s] %s", resp.Error.Code, resp.Error.Message)
		}
		return resp.Error.Message
	}
	return "task failed"
}

func compensateDoubaoTask(taskID string, v *dbmodel.Video) {
	ctx := context.Background()
	if v.Quota <= 0 {
		return
	}
	if err := dbmodel.IncreaseUserQuota(v.UserId, v.Quota); err != nil {
		logger.Error(ctx, fmt.Sprintf("[doubao] compensate quota failed: task_id=%s, user_id=%d, quota=%d, err=%v", taskID, v.UserId, v.Quota, err))
		return
	}
	logger.Info(ctx, fmt.Sprintf("[doubao] compensated: task_id=%s, user_id=%d, quota=%d", taskID, v.UserId, v.Quota))
}

// ─── 回调 Handler ─────────────────────────────────────────────────────────────

// doubaoCallbackMaxBody 回调请求体上限。正常回调只有几 KB，接口不需要鉴权，不能无限读。
const doubaoCallbackMaxBody = 64 << 10

// doubaoCallbackRefreshInterval 同一个任务两次因回调去查上游的最小间隔，
// 防止有人刷回调接口，借我们的渠道 key 放大上游请求。
const doubaoCallbackRefreshInterval = 5 * time.Second

var doubaoCallbackLastRefresh sync.Map // task_id -> time.Time

// HandleDoubaoCallback 接收豆包上游的任务完成回调。
//
// 这个接口不需要鉴权（豆包不会带我们的凭证），请求体谁都能伪造，所以回调内容一概不信：
// 只把它当作“这个任务可能有变化”的通知，再用渠道 key 向上游查询真实状态。
// 伪造的回调最多让我们多查一次上游，改不了任务状态，也触发不了退款。
func HandleDoubaoCallback(c *gin.Context) {
	ctx := c.Request.Context()

	bodyBytes, err := io.ReadAll(io.LimitReader(c.Request.Body, doubaoCallbackMaxBody+1))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
		return
	}
	if len(bodyBytes) > doubaoCallbackMaxBody {
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "payload too large"})
		return
	}

	var payload struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(bodyBytes, &payload); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid payload"})
		return
	}
	taskID := payload.ID
	if taskID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "missing task id"})
		return
	}
	logger.Info(ctx, fmt.Sprintf("[doubao-callback] received: task_id=%q, claimed_status=%q", truncateForLog(taskID, 128), truncateForLog(payload.Status, 32)))

	videoTask, err := dbmodel.GetVideoTaskById(taskID)
	if err != nil || videoTask.Provider != doubaoVideoProvider {
		// 仍返回 200，避免豆包重试
		c.JSON(http.StatusOK, gin.H{"message": "ok"})
		return
	}
	if videoTask.Status != "processing" {
		c.JSON(http.StatusOK, gin.H{"message": "ok"})
		return
	}

	now := time.Now()
	if last, ok := doubaoCallbackLastRefresh.Load(taskID); ok && now.Sub(last.(time.Time)) < doubaoCallbackRefreshInterval {
		c.JSON(http.StatusOK, gin.H{"message": "ok"})
		return
	}
	doubaoCallbackLastRefresh.Store(taskID, now)

	if err := refreshDoubaoTask(ctx, videoTask); err != nil {
		logger.Error(ctx, fmt.Sprintf("[doubao-callback] refresh task failed: task_id=%s, err=%v", taskID, err))
	}
	c.JSON(http.StatusOK, gin.H{"message": "ok"})
}

// doubaoQueryMaxBody 上游查询响应的读取上限。
const doubaoQueryMaxBody = 1 << 20

// refreshDoubaoTask 用渠道 key 向豆包查询任务的真实状态并写回 DB（回调和轮询共用）。
func refreshDoubaoTask(ctx context.Context, task *dbmodel.Video) error {
	channel, err := dbmodel.GetChannelById(task.ChannelId, true)
	if err != nil {
		return fmt.Errorf("get channel %d: %w", task.ChannelId, err)
	}

	adaptor := &doubaomodel.VideoAdaptor{}
	resp, err := adaptor.DoQuery(ctx, buildDoubaoMeta(channel), task.TaskId)
	if err != nil {
		return fmt.Errorf("query upstream: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, doubaoQueryMaxBody))
	if err != nil {
		return fmt.Errorf("read upstream response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("upstream status %d", resp.StatusCode)
	}

	queryResp, err := adaptor.ParseQueryResponse(respBody)
	if err != nil {
		return fmt.Errorf("parse upstream response: %w", err)
	}
	if queryResp.ID != "" && queryResp.ID != task.TaskId {
		return fmt.Errorf("upstream returned task %q", queryResp.ID)
	}

	updateDoubaoTaskStatus(ctx, task.TaskId, task, queryResp)
	return nil
}

// truncateForLog 截断写进日志的外部输入，避免超长内容撑爆日志。
func truncateForLog(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "...(truncated)"
}

// ─── 工具函数 ─────────────────────────────────────────────────────────────────

// injectDoubaoCallbackURL 在请求体中注入 callback_url 字段。
// 如果 ServerAddress 未配置或 body 解析失败，返回原始 body 不做修改。
func injectDoubaoCallbackURL(ctx context.Context, body []byte) []byte {
	if config.ServerAddress == "" {
		logger.Error(ctx, "[doubao] ServerAddress not configured, skipping callback_url injection")
		return body
	}
	callbackURL := config.ServerAddress + "/doubao/internal/callback"

	var req map[string]interface{}
	if err := json.Unmarshal(body, &req); err != nil {
		logger.Error(ctx, fmt.Sprintf("[doubao] failed to parse body for callback injection: %v", err))
		return body
	}
	req["callback_url"] = callbackURL

	injected, err := json.Marshal(req)
	if err != nil {
		logger.Error(ctx, fmt.Sprintf("[doubao] failed to re-marshal body after callback injection: %v", err))
		return body
	}
	logger.Info(ctx, fmt.Sprintf("[doubao] callback_url injected: %s", callbackURL))
	return injected
}

// ─── 定时轮询器 ───────────────────────────────────────────────────────────────

const doubaoVideoPollingInterval = 10 * time.Minute

func isDoubaoVideoPollerEnabled() bool {
	v := strings.TrimSpace(strings.ToLower(os.Getenv("ENABLE_VIDEO_TASK_POLLER")))
	return v == "true" || v == "1"
}

// StartDoubaoVideoTaskPoller 启动轮询器，定期扫描 processing 状态的豆包视频任务
func StartDoubaoVideoTaskPoller(ctx context.Context) {
	if !isDoubaoVideoPollerEnabled() {
		logger.Info(ctx, "[doubao-poller] disabled by ENABLE_VIDEO_TASK_POLLER env, not starting")
		return
	}

	ticker := time.NewTicker(doubaoVideoPollingInterval)
	defer ticker.Stop()

	logger.Info(ctx, fmt.Sprintf("[doubao-poller] started, interval=%v", doubaoVideoPollingInterval))

	pollDoubaoVideoTasks(ctx)

	for {
		select {
		case <-ctx.Done():
			logger.Info(ctx, "[doubao-poller] stopped")
			return
		case <-ticker.C:
			pollDoubaoVideoTasks(ctx)
		}
	}
}

func pollDoubaoVideoTasks(ctx context.Context) {
	var tasks []dbmodel.Video
	if err := dbmodel.DB.Where("provider = ? AND status = ?", doubaoVideoProvider, "processing").
		Order("id ASC").Limit(50).
		Find(&tasks).Error; err != nil {
		logger.Error(ctx, fmt.Sprintf("[doubao-poller] query tasks failed: %v", err))
		return
	}

	if len(tasks) == 0 {
		return
	}

	logger.Info(ctx, fmt.Sprintf("[doubao-poller] found %d processing tasks", len(tasks)))

	for _, task := range tasks {
		go pollSingleDoubaoVideoTask(ctx, task)
	}
}

func pollSingleDoubaoVideoTask(ctx context.Context, task dbmodel.Video) {
	defer func() {
		if r := recover(); r != nil {
			logger.SysError(fmt.Sprintf("[doubao-poller] panic: task_id=%s, err=%v", task.TaskId, r))
		}
	}()

	if err := refreshDoubaoTask(ctx, &task); err != nil {
		logger.Error(ctx, fmt.Sprintf("[doubao-poller] refresh task failed: task_id=%s, err=%v", task.TaskId, err))
	}
}

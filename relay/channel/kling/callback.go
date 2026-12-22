package kling

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/songquanpeng/one-api/common/logger"
	"github.com/songquanpeng/one-api/common/safehttp"
	dbmodel "github.com/songquanpeng/one-api/model"
)

// IsValidCallbackURL 验证用户回调 URL 的格式（只允许 http / https）。
// 目标地址是否在内网由 safehttp 的严格客户端在建立连接时检查（解析之后的真实 IP，包括重定向之后的），
// 原先在发请求之前解析一次域名再检查，DNS rebinding 和重定向都能绕过，网段也不全。
func IsValidCallbackURL(callbackURL string) error {
	if callbackURL == "" {
		return nil // 空 URL 不是错误，只是不需要回调
	}
	return safehttp.ValidateURL(callbackURL)
}

// userCallbackClient 向用户回调地址发通知用的客户端：不能连内网和云元数据。
var userCallbackClient = safehttp.NewUserURLClient(5 * time.Second)

// callbackRequestError 写进 callback_error 的失败原因：用户能看到这个字段，不能带网络细节
// （内网地址、端口是否开放），否则它可以拿回调地址探测我们的内网。
func callbackRequestError(err error) string {
	if errors.Is(err, safehttp.ErrBlockedAddress) {
		return "request failed: the callback URL points to a private or reserved address"
	}
	return "request failed"
}

// NotifyUserCallback 向用户的回调地址发送通知
// 此函数设计为在 goroutine 中运行，因此包含 panic 恢复机制
func NotifyUserCallback(ctx context.Context, video *dbmodel.Video, callbackData []byte) {
	// 添加 panic 恢复机制，防止 goroutine 崩溃影响主程序
	defer func() {
		if r := recover(); r != nil {
			logger.Error(ctx, fmt.Sprintf("Panic in NotifyUserCallback: task_id=%s, error=%v",
				video.TaskId, r))
		}
	}()

	if video.CallbackUrl == "" {
		return
	}

	// 验证 URL
	if err := IsValidCallbackURL(video.CallbackUrl); err != nil {
		logger.Error(ctx, fmt.Sprintf("Invalid callback URL: task_id=%s, url=%s, error=%v",
			video.TaskId, video.CallbackUrl, err))
		video.CallbackStatus = "failed"
		video.CallbackError = fmt.Sprintf("invalid URL: %v", err)
		video.CallbackTime = time.Now().Unix()
		if err := video.Update(); err != nil {
			logger.Error(ctx, fmt.Sprintf("Failed to update video callback status: task_id=%s, error=%v",
				video.TaskId, err))
		}
		return
	}

	client := userCallbackClient

	// 发送 POST 请求
	req, err := http.NewRequest("POST", video.CallbackUrl, bytes.NewReader(callbackData))
	if err != nil {
		logger.Error(ctx, fmt.Sprintf("Create callback request failed: task_id=%s, url=%s, error=%v",
			video.TaskId, video.CallbackUrl, err))
		video.CallbackStatus = "failed"
		video.CallbackError = fmt.Sprintf("create request failed: %v", err)
		video.CallbackTime = time.Now().Unix()
		if err := video.Update(); err != nil {
			logger.Error(ctx, fmt.Sprintf("Failed to update video callback status: task_id=%s, error=%v",
				video.TaskId, err))
		}
		return
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "OneAPI-Kling-Callback/1.0")

	// 发送请求
	resp, err := client.Do(req)
	if err != nil {
		logger.Error(ctx, fmt.Sprintf("User callback request failed: task_id=%s, url=%s, error=%v",
			video.TaskId, video.CallbackUrl, err))
		video.CallbackStatus = "failed"
		video.CallbackError = callbackRequestError(err)
		video.CallbackTime = time.Now().Unix()
		if err := video.Update(); err != nil {
			logger.Error(ctx, fmt.Sprintf("Failed to update video callback status: task_id=%s, error=%v",
				video.TaskId, err))
		}
		return
	}
	defer resp.Body.Close()

	// 只读一小段用于日志；响应内容不写进用户能看到的 callback_error。
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024))
	if err != nil {
		logger.Error(ctx, fmt.Sprintf("Read callback response failed: task_id=%s, url=%s, error=%v",
			video.TaskId, video.CallbackUrl, err))
	}

	// 检查响应状态码
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		video.CallbackStatus = "success"
		video.CallbackTime = time.Now().Unix()
		logger.Info(ctx, fmt.Sprintf("User callback success: task_id=%s, url=%s, status_code=%d",
			video.TaskId, video.CallbackUrl, resp.StatusCode))
	} else {
		video.CallbackStatus = "failed"
		video.CallbackError = fmt.Sprintf("status_code=%d", resp.StatusCode)
		video.CallbackTime = time.Now().Unix()
		logger.Error(ctx, fmt.Sprintf("User callback failed: task_id=%s, url=%s, status_code=%d, response=%s",
			video.TaskId, video.CallbackUrl, resp.StatusCode, string(respBody)))
	}

	// 更新数据库
	if err := video.Update(); err != nil {
		logger.Error(ctx, fmt.Sprintf("Failed to update video callback status: task_id=%s, error=%v",
			video.TaskId, err))
	}
}

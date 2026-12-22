package kling

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/songquanpeng/one-api/common/config"
	dbmodel "github.com/songquanpeng/one-api/model"
	"gorm.io/gorm"
)

// 回调地址签名。
//
// /kling/internal/callback 没有鉴权（可灵不会带我们的凭证），而回调内容决定了任务状态和扣费金额。
// 原实现直接信任回调体：用户可以给自己的任务伪造 succeed + 极低的 final_unit_deduction 白用服务；
// 回调体里的 external_task_id 又是我们的自增 id，可以拿它改任意用户的任务。
//
// 现在交给可灵的回调地址带上 kind、tid（我们的任务 id）和 HMAC 签名。签名只有我们和可灵知道，
// 回调时按地址里的 tid 找任务，不再按回调体里的字段找。

const (
	CallbackKindVideo = "video"
	CallbackKindImage = "image"
)

// legacyCallbackGrace 上线后继续接受未签名回调的时长。
// 旧版本提交、还没完成的任务回调地址里没有签名，宽限期内放行这些回调（但不信任其中的金额），
// 免得发版那一刻在途的任务一直卡在处理中。
const legacyCallbackGrace = 6 * time.Hour

var processStartedAt = time.Now()

var ErrCallbackUnauthorized = errors.New("kling callback signature is missing or invalid")

func callbackSigningKey() []byte {
	secret := config.CallbackSecret
	if secret == "" {
		secret = config.SessionSecret
	}
	// 派生一把专用的 key，签名不直接用会话密钥本身。
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("kling-callback-v1"))
	return mac.Sum(nil)
}

func callbackSignature(kind string, id int64) string {
	mac := hmac.New(sha256.New, callbackSigningKey())
	_, _ = fmt.Fprintf(mac, "%s:%d", kind, id)
	return hex.EncodeToString(mac.Sum(nil))
}

// BuildSignedCallbackURL 生成交给可灵的回调地址。
func BuildSignedCallbackURL(serverAddress, kind string, id int64) string {
	q := url.Values{}
	q.Set("kind", kind)
	q.Set("tid", strconv.FormatInt(id, 10))
	q.Set("sig", callbackSignature(kind, id))
	return strings.TrimRight(serverAddress, "/") + "/kling/internal/callback?" + q.Encode()
}

// CallbackAuth 是验证回调地址后的结果。Signed 为 false 表示宽限期内放行的旧版未签名回调。
type CallbackAuth struct {
	Kind   string
	ID     int64
	Signed bool
}

// AuthenticateCallback 校验回调地址上的签名。
func AuthenticateCallback(query url.Values, now time.Time) (CallbackAuth, error) {
	sig := query.Get("sig")
	if sig == "" {
		if now.Before(processStartedAt.Add(legacyCallbackGrace)) {
			return CallbackAuth{}, nil
		}
		return CallbackAuth{}, ErrCallbackUnauthorized
	}
	kind := query.Get("kind")
	if kind != CallbackKindVideo && kind != CallbackKindImage {
		return CallbackAuth{}, ErrCallbackUnauthorized
	}
	id, err := strconv.ParseInt(query.Get("tid"), 10, 64)
	if err != nil || id <= 0 {
		return CallbackAuth{}, ErrCallbackUnauthorized
	}
	if !hmac.Equal([]byte(sig), []byte(callbackSignature(kind, id))) {
		return CallbackAuth{}, ErrCallbackUnauthorized
	}
	return CallbackAuth{Kind: kind, ID: id, Signed: true}, nil
}

// FindTaskByCallbackAuth 按签名回调地址里的任务 id 找任务。
func (tm *TaskManager) FindTaskByCallbackAuth(auth CallbackAuth) (*TaskWrapper, error) {
	switch auth.Kind {
	case CallbackKindVideo:
		video, err := dbmodel.GetVideoTaskByInternalId(auth.ID)
		if err != nil {
			return nil, fmt.Errorf("video task not found: %w", err)
		}
		if video.Provider != "kling" {
			return nil, fmt.Errorf("video task %d is not a kling task", auth.ID)
		}
		return &TaskWrapper{video: video}, nil
	case CallbackKindImage:
		image, err := dbmodel.GetImageById(auth.ID)
		if err != nil {
			return nil, fmt.Errorf("image task not found: %w", err)
		}
		if image.Provider != "kling" {
			return nil, fmt.Errorf("image task %d is not a kling task", auth.ID)
		}
		return &TaskWrapper{image: image}, nil
	}
	return nil, fmt.Errorf("unknown callback kind %q", auth.Kind)
}

// CallbackKind 返回这个任务在回调地址里的类型。
func (tw *TaskWrapper) CallbackKind() string {
	if tw.video != nil {
		return CallbackKindVideo
	}
	return CallbackKindImage
}

// IsFinalStatus 判断可灵任务是否已结束。
func IsFinalStatus(status string) bool {
	return status == TaskStatusSucceed || status == TaskStatusFailed
}

func (tw *TaskWrapper) statusQuery() *gorm.DB {
	finals := []string{TaskStatusSucceed, TaskStatusFailed}
	if tw.video != nil {
		return dbmodel.DB.Model(&dbmodel.Video{}).Where("id = ? AND status NOT IN ?", tw.video.Id, finals)
	}
	return dbmodel.DB.Model(&dbmodel.Image{}).Where("id = ? AND status NOT IN ?", tw.image.Id, finals)
}

// ClaimFinalStatus 原子地把还没结束的任务改成终态 status。
// 返回 false 表示任务已经结束（别的回调先处理了），调用方不能再扣费。
// 可灵会重发回调，不加这一步，两次并发的成功回调会扣两次费。
func (tw *TaskWrapper) ClaimFinalStatus(status string) (bool, error) {
	result := tw.statusQuery().Update("status", status)
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected > 0, nil
}

// UpdateProgressIfNotFinal 记录处理中的状态和回调内容，不覆盖已经结束的任务。
func (tw *TaskWrapper) UpdateProgressIfNotFinal(status, result string) error {
	return tw.statusQuery().Updates(map[string]interface{}{"status": status, "result": result}).Error
}

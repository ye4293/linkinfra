package model

import (
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
)

type Video struct {
	Id             int64   `json:"id" gorm:"primaryKey;autoIncrement"`                           // 自增主键,用于高效范围查询和排序
	TaskId         string  `json:"task_id" gorm:"type:varchar(200);index:idx_videos_task_id,length:40"` // 唯一索引,用于业务查询
	Prompt         string  `json:"prompt"`
	CreatedAt      int64   `json:"created_at"`     // 创建时间戳
	UpdatedAt      int64   `json:"updated_at"`     // 更新时间戳
	TotalDuration  int64   `json:"total_duration"` // 请求总耗时(秒)
	Type           string  `json:"type"`
	Provider       string  `json:"provider" gorm:"index:idx_videos_provider;index:idx_videos_provider_status,priority:1"`
	Mode           string  `json:"mode"`
	Duration       string  `json:"duration"`
	Resolution     string  `json:"resolution"` // 视频分辨率
	Username       string  `json:"username" gorm:"index:idx_videos_username"`
	ChannelId      int     `json:"channel_id" gorm:"index:idx_videos_channel_id"`
	UserId         int     `json:"user_id" gorm:"index:idx_videos_user_id"` // 添加用户索引
	Model          string  `json:"model" gorm:"index:idx_videos_model"`
	Status         string  `json:"status" gorm:"index:idx_videos_status;index:idx_videos_provider_status,priority:2"` // 添加状态索引
	FailReason     string  `json:"fail_reason"`
	VideoId        string  `json:"video_id" gorm:"index:idx_videos_video_id"` // 添加视频ID索引
	StoreUrl       string  `json:"store_url"`                          // 直接存储JSON化的URL数组字符串
	Quota          int64   `json:"quota"`
	N              int     `json:"n"`
	Credentials    string  `json:"credentials"`                     // 保存任务创建时使用的完整JSON凭证
	Result         string  `json:"result" gorm:"type:text"`         // 保存 Kling 回调的完整 JSON 数据
	CallbackUrl    string  `json:"callback_url"`                    // 用户提供的回调地址
	CallbackStatus string  `json:"callback_status"`                 // 回调状态：pending/success/failed/none
	CallbackTime   int64   `json:"callback_time"`                   // 回调时间戳
	CallbackError  string  `json:"callback_error" gorm:"type:text"` // 回调失败原因
	Sound          string  `json:"sound"`                            // 是否有声：on/off（视频V2.6模型）
	VoiceList      string  `json:"voice_list" gorm:"type:text"`     // 指定的音色列表（JSON格式，视频V2.6模型）
	VideoDuration  float64 `json:"video_duration"`                   // 输入视频时长（秒），仅编辑/延伸场景
}

// applyVideoIdRange 将时间范围转为 id 范围并应用到 videos 查询
func applyVideoIdRange(tx *gorm.DB, startTimestamp, endTimestamp int64) *gorm.DB {
	return applyTimestampIdRange(tx, DB, "videos", startTimestamp, endTimestamp)
}

func (video *Video) Insert() error {
	now := time.Now().Unix()
	if video.CreatedAt == 0 {
		video.CreatedAt = now
	}
	video.CreatedAt = now
	video.UpdatedAt = now
	return DB.Create(video).Error
}

func (video *Video) Update() error {
	//if video.TaskId == "" {
	//	return fmt.Errorf("TaskId must be provided for update")
	//}
	// 自动更新 updated_at 字段
	video.UpdatedAt = time.Now().Unix()
	return DB.Model(&Video{}).Where("id = ?", video.Id).Updates(video).Error
}

func GetVideoTaskById(taskId string) (*Video, error) {
	var video Video
	result := DB.Where("task_id = ?", taskId).First(&video)
	if result.Error != nil {
		if errors.Is(result.Error, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("no record found for task_id: %s", taskId)
		}
		return nil, result.Error
	}
	return &video, nil
}

func GetVideoTaskByInternalId(id int64) (*Video, error) {
	var video Video
	result := DB.Where("id = ?", id).First(&video)
	if result.Error != nil {
		if errors.Is(result.Error, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("no record found for id: %d", id)
		}
		return nil, result.Error
	}
	return &video, nil
}

func GetVideoTaskByVideoId(videoId string) (*Video, error) {
	var video Video
	result := DB.Where("video_id = ?", videoId).First(&video)
	if result.Error != nil {
		if errors.Is(result.Error, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("no record found for video_id: %s", videoId)
		}
		return nil, result.Error
	}
	return &video, nil
}

func GetVideoTaskByIdAndUserId(taskId string, userId int) (*Video, error) {
	var video Video
	result := DB.Where("task_id = ? AND user_id = ?", taskId, userId).First(&video)
	if result.Error != nil {
		if errors.Is(result.Error, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("no record found for task_id: %s and user_id: %d", taskId, userId)
		}
		return nil, result.Error
	}
	return &video, nil
}

func GetVideoTaskByVideoIdAndUserId(videoId string, userId int) (*Video, error) {
	var video Video
	result := DB.Where("video_id = ? AND user_id = ?", videoId, userId).First(&video)
	if result.Error != nil {
		if errors.Is(result.Error, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("no record found for video_id: %s and user_id: %d", videoId, userId)
		}
		return nil, result.Error
	}
	return &video, nil
}

// UpdateVideoTaskStatusWithCondition 原子性更新视频任务状态，防止并发冲突
// 只有当当前状态等于expectedStatus时才更新为newStatus
func UpdateVideoTaskStatusWithCondition(taskId string, expectedStatus string, newStatus string, quota int64) bool {
	// 使用WHERE条件确保原子性更新
	result := DB.Model(&Video{}).
		Where("task_id = ? AND status = ?", taskId, expectedStatus).
		Updates(map[string]interface{}{
			"status": newStatus,
			"quota":  quota,
		})

	// 如果RowsAffected为1，说明更新成功
	return result.RowsAffected == 1
}

func GetCurrentAllVideosAndCount(
	startTimestamp int64,
	endTimestamp int64,
	taskId string,
	provider string,
	username string,
	modelName string,
	page int,
	pageSize int,
	channel int,
) (videos []*Video, total int64, err error) {
	// 初始化查询，直接指定模型
	tx := DB.Model(&Video{})

	// 时间范围转 id 范围（二分查找主键）
	tx = applyVideoIdRange(tx, startTimestamp, endTimestamp)

	// 添加查询条件
	if taskId != "" {
		tx = tx.Where("task_id = ?", taskId)
	}
	if provider != "" {
		tx = tx.Where("provider = ?", provider)
	}
	if username != "" {
		tx = tx.Where("username = ?", username)
	}
	if modelName != "" {
		tx = tx.Where("model = ?", modelName)
	}
	if channel != 0 {
		tx = tx.Where("channel_id = ?", channel)
	}

	// 获取总数
	err = tx.Count(&total).Error
	if err != nil {
		return nil, 0, fmt.Errorf("count videos error: %w", err)
	}

	// 如果没有数据，直接返回空结果
	if total == 0 {
		return make([]*Video, 0), 0, nil
	}

	// 处理分页参数
	if pageSize <= 0 {
		pageSize = 10
	}
	if page <= 0 {
		page = 1
	}
	offset := (page - 1) * pageSize

	// 执行分页查询
	err = tx.
		Order("id DESC").
		Offset(offset).
		Limit(pageSize).
		Find(&videos).Error

	if err != nil {
		return nil, 0, fmt.Errorf("find videos error: %w", err)
	}

	return videos, total, nil
}

func GetCurrentUserVideosAndCount(
	startTimestamp int64,
	endTimestamp int64,
	taskId string,
	provider string,
	userId int,
	modelName string,
	page int,
	pageSize int,
) (videos []*Video, total int64, err error) {
	// 初始化查询，并指定模型
	tx := DB.Model(&Video{})

	// 构建查询条件
	tx = tx.Where("user_id = ?", userId)

	// 时间范围转 id 范围（二分查找主键）
	tx = applyVideoIdRange(tx, startTimestamp, endTimestamp)

	// 添加其他可选条件
	if taskId != "" {
		tx = tx.Where("task_id = ?", taskId)
	}
	if provider != "" {
		tx = tx.Where("provider = ?", provider)
	}
	if modelName != "" {
		tx = tx.Where("model_name = ?", modelName)
	}

	// 获取总数
	err = tx.Count(&total).Error
	if err != nil {
		return nil, 0, fmt.Errorf("count videos error: %w", err)
	}

	// 如果没有数据，直接返回空结果
	if total == 0 {
		return make([]*Video, 0), 0, nil
	}

	// 处理分页参数
	if pageSize <= 0 {
		pageSize = 10 // 默认每页10条
	}
	if page <= 0 {
		page = 1 // 默认第1页
	}
	offset := (page - 1) * pageSize

	// 执行分页查询
	err = tx.
		Order("id DESC"). // 按 id 降序（与创建时间正相关）
		Offset(offset).
		Limit(pageSize).
		Find(&videos).Error

	if err != nil {
		return nil, 0, fmt.Errorf("tx videos error: %w", err)
	}

	return videos, total, nil
}

// UpdateStoreUrl 更新视频任务的存储URL
func UpdateVideoStoreUrl(taskId string, storeUrl string) error {
	result := DB.Model(&Video{}).
		Where("task_id = ?", taskId).
		Update("store_url", storeUrl)

	if result.Error != nil {
		return fmt.Errorf("failed to update store_url for task_id %s: %w", taskId, result.Error)
	}

	if result.RowsAffected == 0 {
		return fmt.Errorf("no record found for task_id: %s", taskId)
	}

	return nil
}

// UpdateVideoCredentials 更新视频任务的凭证信息（用于保存 API Key）
func UpdateVideoCredentials(taskId string, credentials string) error {
	result := DB.Model(&Video{}).
		Where("task_id = ?", taskId).
		Update("credentials", credentials)

	if result.Error != nil {
		return fmt.Errorf("failed to update credentials for task_id %s: %w", taskId, result.Error)
	}

	if result.RowsAffected == 0 {
		return fmt.Errorf("no record found for task_id: %s", taskId)
	}

	return nil
}

// ClaimVideoQuotaSettlement 把任务记录的额度从 preQuota 改成 actualQuota（按实际用量结算）。
// 返回 true 表示这次调用完成了结算，调用方据此按差额补扣或退还；返回 false 表示已经结算过
// （或另一个请求正在同时结算）。
//
// 查询结果的接口每次都会走结算逻辑，不以记录上的额度为条件的话，每查一次就再结算一次：
// 实际用量低于预扣时，用户反复查询就能反复拿到退款。
func ClaimVideoQuotaSettlement(id int64, preQuota int64, actualQuota int64) (bool, error) {
	if preQuota == actualQuota {
		return false, nil
	}
	result := DB.Model(&Video{}).Where("id = ? AND quota = ?", id, preQuota).Update("quota", actualQuota)
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected == 1, nil
}

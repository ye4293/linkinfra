package model

import (
	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/helper"
	"github.com/songquanpeng/one-api/common/logger"
	"gorm.io/gorm"
)

// UserAuditLog 用户行为审计：登录、凭据变更和所有管理写操作。
//
// 与 logs 表分开：logs 里的消费记录会被 DeleteOldLog 定期清理，审计记录不参与；
// 原来的管理日志也不记录是哪个管理员操作的。
//
// 只记录操作的元数据（谁、何时、从哪里、对什么、结果），不记录请求体和响应体：
// 请求里有密码、渠道 key、系统设置里的各种 secret。detail 里只有提交了哪些字段，
// 以及白名单里的字段值（见 middleware.BehaviorAudit）。
type UserAuditLog struct {
	Id           int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	CreatedAt    int64  `json:"created_at" gorm:"index:idx_ual_created_at;index:idx_ual_user_created,priority:2;index:idx_ual_action_created,priority:2"`
	UserId       int    `json:"user_id" gorm:"index:idx_ual_user_created,priority:1"`
	Username     string `json:"username" gorm:"type:varchar(64);index:idx_ual_username"`
	ActorRole    int    `json:"actor_role" gorm:"index:idx_ual_actor_role"`
	AuthMethod   string `json:"auth_method" gorm:"type:varchar(32)"`
	Action       string `json:"action" gorm:"type:varchar(100);index:idx_ual_action_created,priority:1"`
	ResourceType string `json:"resource_type" gorm:"type:varchar(50);index:idx_ual_resource,priority:1"`
	ResourceId   string `json:"resource_id" gorm:"type:varchar(100);index:idx_ual_resource,priority:2"`
	Method       string `json:"method" gorm:"type:varchar(10)"`
	Path         string `json:"path" gorm:"type:varchar(255)"`
	StatusCode   int    `json:"status_code"`
	Success      bool   `json:"success" gorm:"index:idx_ual_success"`
	ClientIp     string `json:"client_ip" gorm:"type:varchar(64);index:idx_ual_client_ip"`
	UserAgent    string `json:"user_agent" gorm:"type:varchar(255)"`
	RequestId    string `json:"request_id" gorm:"type:varchar(64);index:idx_ual_request_id"`
	Detail       string `json:"detail" gorm:"type:text"`
	ErrorMsg     string `json:"error_msg" gorm:"type:varchar(255)"`
}

func (UserAuditLog) TableName() string {
	return "user_audit_logs"
}

// truncateRunes 按字符截断（不截断半个 UTF-8 字符），超长时整体不超过 max 个字符。
func truncateRunes(s string, max int) string {
	if len(s) <= max {
		return s
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}

// RecordUserAudit 写一条审计记录，失败只记系统日志，不影响业务请求。
//
// 来自客户端的字段（用户名、UA、X-Request-ID、路径等）一律按列宽截断：
// 超长写入在 PostgreSQL / MySQL 严格模式下会让整条 INSERT 失败，客户端带一个超长的请求头
// 就能让自己的操作不留记录（one-api 的实现里 request_id 没截断，就有这个问题）。
func RecordUserAudit(entry *UserAuditLog) {
	if entry == nil {
		return
	}
	if entry.CreatedAt == 0 {
		entry.CreatedAt = helper.GetTimestamp()
	}
	entry.Username = truncateRunes(entry.Username, 64)
	entry.AuthMethod = truncateRunes(entry.AuthMethod, 32)
	entry.Action = truncateRunes(entry.Action, 100)
	entry.ResourceType = truncateRunes(entry.ResourceType, 50)
	entry.ResourceId = truncateRunes(entry.ResourceId, 100)
	entry.Method = truncateRunes(entry.Method, 10)
	entry.Path = truncateRunes(entry.Path, 255)
	entry.ClientIp = truncateRunes(entry.ClientIp, 64)
	entry.UserAgent = truncateRunes(entry.UserAgent, 255)
	entry.RequestId = truncateRunes(entry.RequestId, 64)
	entry.ErrorMsg = truncateRunes(entry.ErrorMsg, 255)
	entry.Detail = truncateRunes(entry.Detail, 8192)
	db := LOG_DB
	if db == nil {
		db = DB
	}
	if db == nil {
		return
	}
	if err := db.Create(entry).Error; err != nil {
		logger.SysError("failed to record user audit log: " + err.Error())
	}
}

// UserAuditFilter 审计记录的查询条件，都是精确匹配（不做 LIKE 模糊查询）。
type UserAuditFilter struct {
	UserId       int
	Username     string
	Action       string
	ResourceType string
	ResourceId   string
	ClientIp     string
	Success      *bool
	StartTime    int64
	EndTime      int64
}

// MaxUserAuditPageSize 每页最多返回的记录数。
const MaxUserAuditPageSize = 100

// GetUserAuditLogs 分页查询审计记录。viewerRole 低于 root 时看不到 root 的操作：
// 被盗的管理员账号不能借此观察 root 在做什么。
func GetUserAuditLogs(filter UserAuditFilter, viewerRole int, page int, pageSize int) ([]UserAuditLog, int64, error) {
	if page < 1 {
		page = 1
	}
	if pageSize <= 0 || pageSize > MaxUserAuditPageSize {
		pageSize = 20
	}
	db := LOG_DB
	if db == nil {
		db = DB
	}
	query := db.Model(&UserAuditLog{})
	if viewerRole < common.RoleRootUser {
		query = query.Where("actor_role < ?", common.RoleRootUser)
	}
	query = applyUserAuditFilter(query, filter)
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	logs := make([]UserAuditLog, 0)
	err := query.Order("id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&logs).Error
	return logs, total, err
}

func applyUserAuditFilter(query *gorm.DB, f UserAuditFilter) *gorm.DB {
	if f.UserId > 0 {
		query = query.Where("user_id = ?", f.UserId)
	}
	if f.Username != "" {
		query = query.Where("username = ?", f.Username)
	}
	if f.Action != "" {
		query = query.Where("action = ?", f.Action)
	}
	if f.ResourceType != "" {
		query = query.Where("resource_type = ?", f.ResourceType)
	}
	if f.ResourceId != "" {
		query = query.Where("resource_id = ?", f.ResourceId)
	}
	if f.ClientIp != "" {
		query = query.Where("client_ip = ?", f.ClientIp)
	}
	if f.Success != nil {
		query = query.Where("success = ?", *f.Success)
	}
	if f.StartTime > 0 {
		query = query.Where("created_at >= ?", f.StartTime)
	}
	if f.EndTime > 0 {
		query = query.Where("created_at <= ?", f.EndTime)
	}
	return query
}

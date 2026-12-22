package model

import (
	"strings"
	"testing"
)

// 来自客户端的字段按列宽截断：PostgreSQL / MySQL 严格模式下超长写入会让整条 INSERT 失败，
// 客户端带一个超长的请求头就能让自己的操作不留记录。
func TestRecordUserAuditTruncatesClientFields(t *testing.T) {
	db := setupTestDB(t)
	if err := db.AutoMigrate(&UserAuditLog{}); err != nil {
		t.Fatal(err)
	}
	RecordUserAudit(&UserAuditLog{
		Username:  strings.Repeat("名", 100),
		RequestId: strings.Repeat("r", 500),
		UserAgent: strings.Repeat("u", 2000),
		Path:      strings.Repeat("p", 500),
		ClientIp:  strings.Repeat("1", 200),
		ErrorMsg:  strings.Repeat("e", 1000),
		Action:    "test.truncate",
	})
	var row UserAuditLog
	if err := db.Where("action = ?", "test.truncate").Take(&row).Error; err != nil {
		t.Fatalf("audit row not written: %v", err)
	}
	for name, got := range map[string]struct {
		value string
		max   int
	}{
		"username":   {row.Username, 64},
		"request_id": {row.RequestId, 64},
		"user_agent": {row.UserAgent, 255},
		"path":       {row.Path, 255},
		"client_ip":  {row.ClientIp, 64},
		"error_msg":  {row.ErrorMsg, 255},
	} {
		if n := len([]rune(got.value)); n == 0 || n > got.max {
			t.Errorf("%s: %d runes, want 1..%d", name, n, got.max)
		}
	}
}

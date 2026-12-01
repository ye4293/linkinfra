package model

import (
	"fmt"
	"strings"
	"testing"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// setupTestDB 建立一个隔离的 in-memory sqlite 库并替换全局 DB / LOG_DB。
// 测试结束后自动还原，供 model 包内所有需要 DB 的测试复用。
func setupTestDB(t *testing.T, models ...interface{}) *gorm.DB {
	t.Helper()

	db, err := gorm.Open(sqlite.Open("file::memory:"), &gorm.Config{
		Logger: gormlogger.Default.LogMode(gormlogger.Silent),
	})
	if err != nil {
		t.Fatalf("failed to open in-memory sqlite: %v", err)
	}

	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("failed to get underlying sql.DB: %v", err)
	}
	// ":memory:" 下每个连接是一个独立的库。限制为单连接，
	// 否则同一个测试里的两次查询可能落在不同的空库上。
	sqlDB.SetMaxOpenConns(1)

	if len(models) > 0 {
		if err := db.AutoMigrate(models...); err != nil {
			t.Fatalf("failed to migrate test models: %v", err)
		}
	}

	origDB, origLogDB := DB, LOG_DB
	DB, LOG_DB = db, db
	t.Cleanup(func() {
		DB, LOG_DB = origDB, origLogDB
		_ = sqlDB.Close()
	})

	return db
}

// TestSetupTestDB 自检：基座能建表、能写读、单连接可见性正确。
func TestSetupTestDB(t *testing.T) {
	db := setupTestDB(t, &GroupConfig{})

	if err := db.Create(&GroupConfig{GroupKey: "Lv1", DisplayName: "Lv1", Discount: 1.0}).Error; err != nil {
		t.Fatalf("create failed: %v", err)
	}

	var got GroupConfig
	if err := DB.Where("group_key = ?", "Lv1").First(&got).Error; err != nil {
		t.Fatalf("read back through global DB failed: %v", err)
	}
	if got.DisplayName != "Lv1" {
		t.Errorf("DisplayName = %q, want %q", got.DisplayName, "Lv1")
	}
}

// breakTestTable 让之后读写 table 这张表的语句都失败，报的错和这张表不存在时数据库给的一样。
// 用来测“表结构确认就绪之后，这张表读写不了了”时的表现。不真的删表。
func breakTestTable(t *testing.T, db *gorm.DB, table string) {
	t.Helper()
	fail := func(tx *gorm.DB) {
		if tx.Statement == nil {
			return
		}
		if tx.Statement.Table == table || strings.Contains(tx.Statement.SQL.String(), table) {
			_ = tx.AddError(fmt.Errorf("no such table: %s", table))
		}
	}
	name := "test:break_" + table
	callbacks := db.Callback()
	for _, err := range []error{
		callbacks.Create().Before("gorm:create").Register(name, fail),
		callbacks.Query().Before("gorm:query").Register(name, fail),
		callbacks.Update().Before("gorm:update").Register(name, fail),
		callbacks.Delete().Before("gorm:delete").Register(name, fail),
		callbacks.Row().Before("gorm:row").Register(name, fail),
		callbacks.Raw().Before("gorm:raw").Register(name, fail),
	} {
		if err != nil {
			t.Fatalf("failed to register the callback that breaks %s: %v", table, err)
		}
	}
}

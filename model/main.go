package model

import (
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/config"
	"github.com/songquanpeng/one-api/common/env"
	"github.com/songquanpeng/one-api/common/helper"
	"github.com/songquanpeng/one-api/common/logger"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

var DB *gorm.DB
var LOG_DB *gorm.DB

func CreateRootAccountIfNeed() error {
	var user User
	//if user.Status != util.UserStatusEnabled {
	if err := DB.First(&user).Error; err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		password := os.Getenv("INITIAL_ROOT_PASSWORD")
		if common.Validate.Var(password, "min=14,max=20") != nil {
			return errors.New("empty database: set INITIAL_ROOT_PASSWORD to a unique 14-20 character password")
		}
		hashedPassword, err := common.Password2Hash(password)
		if err != nil {
			return err
		}
		rootUser := User{
			Username:    "root",
			Password:    hashedPassword,
			Role:        common.RoleRootUser,
			Status:      common.UserStatusEnabled,
			DisplayName: "Root User",
			AccessToken: helper.GetUUID(),
			Quota:       500000000000000,
		}
		if err := DB.Create(&rootUser).Error; err != nil {
			return err
		}
		if config.InitialRootToken != "" {
			logger.SysLog("creating initial root token as requested")
			token := Token{
				Id:             1,
				UserId:         rootUser.Id,
				Key:            config.InitialRootToken,
				Status:         common.TokenStatusEnabled,
				Name:           "Initial Root Token",
				CreatedTime:    helper.GetTimestamp(),
				AccessedTime:   helper.GetTimestamp(),
				ExpiredTime:    -1,
				RemainQuota:    500000000000000,
				UnlimitedQuota: true,
			}
			DB.Create(&token)
		}
	}
	return nil
}

func chooseDB(envName string) (*gorm.DB, error) {
	if os.Getenv(envName) != "" {
		dsn := os.Getenv(envName)
		if strings.HasPrefix(dsn, "postgres://") {
			// Use PostgreSQL
			logger.SysLog("using PostgreSQL as database")
			common.UsingPostgreSQL = true
			return gorm.Open(postgres.New(postgres.Config{
				DSN:                  dsn,
				PreferSimpleProtocol: true, // disables implicit prepared statement usage
			}), &gorm.Config{
				PrepareStmt: true, // precompile SQL
			})
		}
		// Use MySQL
		logger.SysLog("using MySQL as database")
		common.UsingMySQL = true
		return gorm.Open(mysql.Open(dsn), &gorm.Config{
			PrepareStmt: true, // precompile SQL
		})
	}
	// Use SQLite
	logger.SysLog("SQL_DSN not set, using SQLite as database")
	common.UsingSQLite = true
	config := fmt.Sprintf("?_busy_timeout=%d&_journal_mode=WAL", common.SQLiteBusyTimeout)
	return gorm.Open(sqlite.Open(common.SQLitePath+config), &gorm.Config{
		PrepareStmt: true, // precompile SQL
	})
}

func InitDB(envName string) (db *gorm.DB, err error) {
	db, err = chooseDB(envName)
	if err == nil {
		if config.DebugSQLEnabled {
			// 调试日志只输出语句结构，不打印绑定的参数值（密码哈希、access token、渠道 key 都会出现在参数里）。
			db = db.Session(&gorm.Session{Logger: gormlogger.New(log.New(os.Stdout, "\r\n", log.LstdFlags), gormlogger.Config{
				SlowThreshold:        200 * time.Millisecond,
				LogLevel:             gormlogger.Info,
				Colorful:             false,
				ParameterizedQueries: true,
			})})
		}
		sqlDB, err := db.DB()
		if err != nil {
			return nil, err
		}
		defaultIdle, defaultOpen := 100, 1000
		if config.ModelMetricsV2Enabled {
			defaultIdle, defaultOpen = 5, 20
		}
		sqlDB.SetMaxIdleConns(env.Int("SQL_MAX_IDLE_CONNS", defaultIdle))
		maxOpenConns := env.Int("SQL_MAX_OPEN_CONNS", defaultOpen)
		if common.UsingSQLite && maxOpenConns > 1 {
			maxOpenConns = 1
		}
		sqlDB.SetMaxOpenConns(maxOpenConns)
		sqlDB.SetConnMaxLifetime(time.Second * time.Duration(env.Int("SQL_MAX_LIFETIME", 60)))

		if !config.IsMasterNode {
			return db, err
		}
		if common.UsingMySQL {
			_, _ = sqlDB.Exec("DROP INDEX idx_channels_key ON channels;") // TODO: delete this line when most users have upgraded
		}
		logger.SysLog("database migration started")
		err = db.AutoMigrate(&Channel{})
		if err != nil {
			return nil, err
		}
		err = db.AutoMigrate(&Token{})
		if err != nil {
			return nil, err
		}
		err = db.AutoMigrate(&User{})
		if err != nil {
			return nil, err
		}
		err = db.AutoMigrate(&PersonalAccessToken{}, &AccountSecurity{}, &MFAKeyIdentity{})
		if err != nil {
			return nil, err
		}
		err = db.AutoMigrate(&Option{})
		if err != nil {
			return nil, err
		}
		err = db.AutoMigrate(&NewsletterSubscriber{})
		if err != nil {
			return nil, err
		}
		err = db.AutoMigrate(&Redemption{})
		if err != nil {
			return nil, err
		}
		err = db.AutoMigrate(&Ability{})
		if err != nil {
			return nil, err
		}
		err = db.AutoMigrate(&Log{})
		if err != nil {
			return nil, err
		}
		if err = EnsureRankingLogIndex(db); err != nil {
			return nil, err
		}
		err = db.AutoMigrate(&Order{})
		if err != nil {
			return nil, err
		}
		err = db.AutoMigrate(&File{})
		if err != nil {
			return nil, err
		}
		err = db.AutoMigrate(&Bill{})
		if err != nil {
			return nil, err
		}
		err = db.AutoMigrate(&Flux{})
		if err != nil {
			return nil, err
		}
		err = db.AutoMigrate(&Video{})
		if err != nil {
			return nil, err
		}
		err = db.AutoMigrate(&Image{})
		if err != nil {
			return nil, err
		}
		err = db.AutoMigrate(&TopUp{})
		if err != nil {
			return nil, err
		}
		// Checkout 充值的退款处理到哪了。只有退款处理会读写这张表。
		err = db.AutoMigrate(&TopUpRefund{})
		if err != nil {
			return nil, err
		}
		err = db.AutoMigrate(&GroupConfig{})
		if err != nil {
			return nil, err
		}
		err = db.AutoMigrate(&RankingDaily{}, &RankingState{}, &RankingJob{}, &RankingSnapshot{})
		if err != nil {
			return nil, err
		}
		err = db.AutoMigrate(&ModelMetrics{})
		if err != nil {
			return nil, err
		}
		err = db.AutoMigrate(&AffCommissionRecord{})
		if err != nil {
			return nil, err
		}
		err = db.AutoMigrate(&UserAuditLog{})
		if err != nil {
			return nil, err
		}
		logger.SysLog("database migrated")
		if err := InitGroupConfigs(db); err != nil {
			logger.SysError("failed to init group configs: " + err.Error())
		}
		// 各等级默认的子用户席位，然后是子用户的余额流水表（顺序见 finishSubUserSchema）。
		err = finishSubUserSchema(db)
		if err != nil {
			return nil, err
		}
		// provider id 的部分唯一索引。失败只记 log 不阻止启动：通常是已有
		// 重复数据，那需要人工决定怎么合并，不该让服务起不来。应用层的
		// 「先查再建」仍在，只是关不掉并发竞态窗口。
		if err := EnsureProviderIdUniqueIndexes(db); err != nil {
			logger.SysError("failed to ensure provider id unique indexes: " + err.Error())
		}
		// 回填失败只记 log 不阻止启动：等级判定会偏保守（只升不降保住现状），
		// 管理员可修好问题后删除 options 表里的 MigratedTopupQuotaV1 再重启。
		if err := BackfillTopupQuota(db); err != nil {
			logger.SysError("failed to backfill topup_quota: " + err.Error())
		}
		return db, err
	} else {
		logger.FatalLog(err)
	}
	return db, err
}

func closeDB(db *gorm.DB) error {
	sqlDB, err := db.DB()
	if err != nil {
		return err
	}
	err = sqlDB.Close()
	return err
}

func CloseDB() error {
	if LOG_DB != DB {
		err := closeDB(LOG_DB)
		if err != nil {
			return err
		}
	}
	return closeDB(DB)
}

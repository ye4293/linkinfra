package router

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/config"
	"github.com/songquanpeng/one-api/middleware"
	"github.com/songquanpeng/one-api/model"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// consolePassword 是 addUser 建出来的用户的登录密码。
const consolePassword = "console-pass-1"

var (
	consolePasswordHashOnce sync.Once
	consolePasswordHash     string
)

// consoleEnv 是控制台接口（/api 下的管理接口）测试用的环境：
// 真实的路由和中间件，内存里的 SQLite，不开 Redis。
type consoleEnv struct {
	t      *testing.T
	db     *gorm.DB
	server *httptest.Server

	mu sync.Mutex
	// pendingUserWrite 见 beforeNextUserUpdate。
	pendingUserWrite func(conn *gorm.DB)
}

// notMigrated 作为 newConsoleEnv / useConsoleDB 的参数：列出的表不建。
// 用来得到“发布期间这张表还没有建出来”的库：一开始就不建，而不是建出来再删掉。
type notMigrated []interface{}

// useConsoleDB 把全局数据库换成内存里的 SQLite 并关掉 Redis，测试结束后还原。
// 控制台接口的鉴权每次都按库里的用户判断，所以经过鉴权中间件的测试都需要一个有用户的库。
func useConsoleDB(t *testing.T, extraModels ...interface{}) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file::memory:"), &gorm.Config{Logger: gormlogger.Default.LogMode(gormlogger.Silent)})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	// ":memory:" 下每个连接是一个独立的库，限制为单连接。
	sqlDB.SetMaxOpenConns(1)
	models := []interface{}{
		&model.User{}, &model.Token{}, &model.Log{}, &model.Option{},
		// 子用户的表结构：users 的两列、等级配置的席位列和余额流水表都在，才算就绪。
		&model.GroupConfig{}, &model.SubUserTransfer{},
	}
	skipped := map[reflect.Type]bool{}
	for _, extra := range extraModels {
		if list, ok := extra.(notMigrated); ok {
			for _, table := range list {
				skipped[reflect.TypeOf(table)] = true
			}
			continue
		}
		models = append(models, extra)
	}
	models = slices.DeleteFunc(models, func(table interface{}) bool { return skipped[reflect.TypeOf(table)] })
	require.NoError(t, db.AutoMigrate(models...))

	oldDB, oldLogDB := model.DB, model.LOG_DB
	oldRedis, oldMemory := common.RedisEnabled, config.MemoryCacheEnabled
	// 保存系统设置和等级配置的接口会改这两个进程内的全局状态。
	oldOptions, oldGroupRatio := config.OptionMap, maps.Clone(common.GroupRatio)
	t.Cleanup(func() {
		model.DB, model.LOG_DB = oldDB, oldLogDB
		common.RedisEnabled, config.MemoryCacheEnabled = oldRedis, oldMemory
		config.OptionMap, common.GroupRatio = oldOptions, oldGroupRatio
		_ = sqlDB.Close()
	})
	model.DB, model.LOG_DB = db, db
	config.OptionMap = map[string]string{}
	// 限流中间件在注册路由时按这个开关选实现，必须在 SetApiRouter 之前关掉。
	common.RedisEnabled, config.MemoryCacheEnabled = false, false
	return db
}

func newConsoleEnv(t *testing.T, extraModels ...interface{}) *consoleEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db := useConsoleDB(t, extraModels...)

	env := &consoleEnv{t: t, db: db}
	// 在 UPDATE 开事务之前执行：这时连接是空闲的，可以用它写入“另一个请求”的改动。
	require.NoError(t, db.Callback().Update().Before("gorm:begin_transaction").
		Register("console_env:before_user_update", env.runPendingUserWrite))

	r := gin.New()
	r.Use(sessions.Sessions("session", cookie.NewStore([]byte("console-env-session-secret"))))
	setupSecurityFixture(t)
	SetApiRouter(r)
	// 只在测试里有的入口：返回可选认证中间件认出来的身份。
	r.GET("/test/whoami", middleware.TryUserAuth(), func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{
			"id": c.GetInt("id"), "role": c.GetInt("role"), "username": c.GetString("username"),
		}})
	})
	// 只在测试里有的入口：建一个上一个版本那样的 cookie 会话（里面没有 access token 的指纹）。
	r.GET("/test/legacy-login/:id", func(c *gin.Context) {
		var user model.User
		if err := db.First(&user, "id = ?", c.Param("id")).Error; err != nil {
			c.JSON(http.StatusOK, gin.H{"success": false, "message": err.Error()})
			return
		}
		session := sessions.Default(c)
		session.Set("id", user.Id)
		session.Set("username", user.Username)
		session.Set("role", user.Role)
		session.Set("status", user.Status)
		if err := session.Save(); err != nil {
			c.JSON(http.StatusOK, gin.H{"success": false, "message": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"success": true})
	})
	// 只在测试里有的入口：经过令牌鉴权（转发接口用的那一个），返回计价用的分组。不请求上游。
	r.GET("/test/relay", middleware.TokenAuth(), func(c *gin.Context) {
		group, err := model.CacheGetUserGroup(c.GetInt("id"))
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"id": c.GetInt("id"), "group": group}})
	})
	env.server = httptest.NewServer(r)
	t.Cleanup(env.server.Close)
	return env
}

// breakTable 让之后读写 table 这张表的语句都失败，报的错和这张表不存在时数据库给的一样。
// 用来测“表结构确认就绪之后，这张表读不了了”时接口的表现。不真的删表。
func (env *consoleEnv) breakTable(table string) {
	env.t.Helper()
	fail := func(tx *gorm.DB) {
		if tx.Statement == nil {
			return
		}
		if tx.Statement.Table == table || strings.Contains(tx.Statement.SQL.String(), table) {
			_ = tx.AddError(fmt.Errorf("no such table: %s", table))
		}
	}
	name := "console_env:break_" + table
	callbacks := env.db.Callback()
	require.NoError(env.t, callbacks.Create().Before("gorm:create").Register(name, fail))
	require.NoError(env.t, callbacks.Query().Before("gorm:query").Register(name, fail))
	require.NoError(env.t, callbacks.Update().Before("gorm:update").Register(name, fail))
	require.NoError(env.t, callbacks.Delete().Before("gorm:delete").Register(name, fail))
	require.NoError(env.t, callbacks.Row().Before("gorm:row").Register(name, fail))
	require.NoError(env.t, callbacks.Raw().Before("gorm:raw").Register(name, fail))
}

// addToken 给用户建一个不限额度的 API key，返回请求头里要带的值。
func (env *consoleEnv) addToken(user model.User, key string) string {
	env.t.Helper()
	require.NoError(env.t, env.db.Create(&model.Token{
		UserId: user.Id, Key: key, Name: key, Status: common.TokenStatusEnabled,
		ExpiredTime: -1, UnlimitedQuota: true,
	}).Error)
	return "Bearer sk-" + key
}

// beforeNextUserUpdate 让 fn 在下一条写 users 表的 UPDATE 之前执行一次。
// 处理函数通常先读出用户、再写回去；fn 落在这两步之间，用来模拟另一个请求在这期间改了同一行。
//
// fn 里的写入必须用传进来的 conn：被测的 UPDATE 在事务里时，测试库唯一的连接正被这个事务占着，
// 再去拿连接会一直等下去。conn 用的就是当前这个连接（在事务里时是同一个事务）。
func (env *consoleEnv) beforeNextUserUpdate(fn func(conn *gorm.DB)) {
	env.mu.Lock()
	defer env.mu.Unlock()
	env.pendingUserWrite = fn
}

func (env *consoleEnv) runPendingUserWrite(tx *gorm.DB) {
	if tx.Statement == nil || tx.Statement.Table != "users" {
		return
	}
	env.mu.Lock()
	fn := env.pendingUserWrite
	env.pendingUserWrite = nil
	env.mu.Unlock()
	if fn != nil {
		fn(tx.Session(&gorm.Session{NewDB: true}))
	}
}

// addUser 直接在库里建一个启用状态的用户，密码是 consolePassword。
func (env *consoleEnv) addUser(name string, role int, mutate ...func(*model.User)) model.User {
	env.t.Helper()
	consolePasswordHashOnce.Do(func() {
		hash, err := common.Password2Hash(consolePassword)
		require.NoError(env.t, err)
		consolePasswordHash = hash
	})
	user := model.User{
		Username:    name,
		Password:    consolePasswordHash,
		DisplayName: name,
		Role:        role,
		Status:      common.UserStatusEnabled,
		AccessToken: "access-" + name,
		AffCode:     "aff-" + name,
		Group:       "Start",
	}
	for _, fn := range mutate {
		fn(&user)
	}
	require.NoError(env.t, env.db.Create(&user).Error)
	return user
}

// reload 读出用户当前在库里的记录。
func (env *consoleEnv) reload(id int) model.User {
	env.t.Helper()
	var user model.User
	require.NoError(env.t, env.db.First(&user, "id = ?", id).Error)
	return user
}

// setUserColumns 直接改库，不经过任何接口：模拟改动发生在另一个实例上，
// 这个进程的内存里没有留下任何痕迹。
func (env *consoleEnv) setUserColumns(id int, values map[string]interface{}) {
	env.t.Helper()
	require.NoError(env.t, env.db.Table("users").Where("id = ?", id).UpdateColumns(values).Error)
}

type apiResult struct {
	Status  int             `json:"-"`
	Success bool            `json:"success"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
	Raw     string          `json:"-"`
}

// decode 把 data 解析到 out。
func (r apiResult) decode(t *testing.T, out interface{}) {
	t.Helper()
	require.NoError(t, json.Unmarshal(r.Data, out), r.Raw)
}

// consoleClient 是一个调用方：带 access token（与前端相同），或者带 cookie 会话。
type consoleClient struct {
	env           *consoleEnv
	http          *http.Client
	auth          string
	grant         string
	sessionID     string
	recoveryProof string
	loginProof    string
}

// as 返回用 user 的 access token 调接口的调用方。
func (env *consoleEnv) as(user model.User) *consoleClient {
	return &consoleClient{env: env, http: env.server.Client(), auth: "Bearer " + user.AccessToken}
}

// withToken 返回带任意 Authorization 值的调用方。
func (env *consoleEnv) withToken(auth string) *consoleClient {
	return &consoleClient{env: env, http: env.server.Client(), auth: auth}
}

// browser 返回一个只带 cookie 的调用方（先 login 才有会话）。
func (env *consoleEnv) browser() *consoleClient {
	env.t.Helper()
	jar, err := cookiejar.New(nil)
	require.NoError(env.t, err)
	client := *env.server.Client()
	client.Jar = jar
	return &consoleClient{env: env, http: &client}
}

func (c *consoleClient) login(username string) apiResult {
	c.env.t.Helper()
	return c.call("POST", "/api/user/login", map[string]string{"username": username, "password": consolePassword})
}

// call 发请求。payload 是字符串时原样作为请求体，nil 表示没有请求体。
func (c *consoleClient) call(method, path string, payload interface{}) apiResult {
	c.env.t.Helper()
	var data []byte
	switch body := payload.(type) {
	case nil:
	case string:
		data = []byte(body)
	default:
		var err error
		data, err = json.Marshal(payload)
		require.NoError(c.env.t, err)
	}
	req, err := http.NewRequest(method, c.env.server.URL+path, bytes.NewReader(data))
	require.NoError(c.env.t, err)
	if data != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.auth != "" {
		req.Header.Set("Authorization", c.auth)
	}
	if c.grant != "" {
		req.Header.Set("X-MFA-Grant", c.grant)
	}
	if c.recoveryProof != "" {
		req.Header.Set("X-MFA-Recovery", c.recoveryProof)
	}
	if c.loginProof != "" {
		req.Header.Set("X-Login-Proof", c.loginProof)
	}
	if c.sessionID != "" {
		req.Header.Set("X-MFA-Session", c.sessionID)
	}
	res, err := c.http.Do(req)
	require.NoError(c.env.t, err)
	defer res.Body.Close()
	raw, err := io.ReadAll(res.Body)
	require.NoError(c.env.t, err)
	result := apiResult{Status: res.StatusCode, Raw: string(raw)}
	// 被中间件拦下的请求不一定返回 JSON（例如限流只有状态码），解析失败时保留原文。
	_ = json.Unmarshal(raw, &result)
	return result
}

func (c *consoleClient) get(path string) apiResult {
	c.env.t.Helper()
	return c.call("GET", path, nil)
}

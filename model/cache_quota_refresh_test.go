package model

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/go-redis/redis/v8"
	"github.com/songquanpeng/one-api/common"
)

// fakeRedis 只实现测试用到的几个命令（RESP2：GET / SET / DECRBY / PING），不引入额外依赖。
type fakeRedis struct {
	mu   sync.Mutex
	data map[string]string
}

func startFakeRedis(t *testing.T) (*fakeRedis, string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeRedis{data: map[string]string{}}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go f.serve(conn)
		}
	}()
	return f, ln.Addr().String()
}

func (f *fakeRedis) serve(conn net.Conn) {
	defer conn.Close()
	r := bufio.NewReader(conn)
	for {
		args, err := readRESPArray(r)
		if err != nil {
			return
		}
		var reply string
		f.mu.Lock()
		switch strings.ToUpper(args[0]) {
		case "PING":
			reply = "+PONG\r\n"
		case "GET":
			if v, ok := f.data[args[1]]; ok {
				reply = fmt.Sprintf("$%d\r\n%s\r\n", len(v), v)
			} else {
				reply = "$-1\r\n"
			}
		case "SET":
			f.data[args[1]] = args[2]
			reply = "+OK\r\n"
		case "DECRBY":
			n, _ := strconv.ParseInt(f.data[args[1]], 10, 64)
			d, _ := strconv.ParseInt(args[2], 10, 64)
			f.data[args[1]] = strconv.FormatInt(n-d, 10)
			reply = ":" + f.data[args[1]] + "\r\n"
		default:
			reply = "-ERR unsupported\r\n"
		}
		f.mu.Unlock()
		if _, err := io.WriteString(conn, reply); err != nil {
			return
		}
	}
}

func readRESPArray(r *bufio.Reader) ([]string, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return nil, err
	}
	n, err := strconv.Atoi(strings.TrimSpace(line[1:]))
	if err != nil {
		return nil, err
	}
	args := make([]string, 0, n)
	for i := 0; i < n; i++ {
		if _, err := r.ReadString('\n'); err != nil { // $len
			return nil, err
		}
		v, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		args = append(args, strings.TrimSuffix(v, "\r\n"))
	}
	return args, nil
}

// 结算后刷新缓存要以库为准：缓存只减过预扣的估算值，实际费用记在库里。
// 原实现读回缓存原样写回，缓存余额一直偏高，按缓存放行的请求可以远超实际余额。
func TestCacheUpdateUserQuotaUsesDatabaseBalance(t *testing.T) {
	db := setupTestDB(t)
	if err := db.AutoMigrate(&User{}); err != nil {
		t.Fatal(err)
	}
	f, addr := startFakeRedis(t)
	oldEnabled, oldRDB := common.RedisEnabled, common.RDB
	common.RedisEnabled, common.RDB = true, redis.NewClient(&redis.Options{Addr: addr})
	t.Cleanup(func() { common.RDB.Close(); common.RedisEnabled, common.RDB = oldEnabled, oldRDB })

	if err := db.Create(&User{Id: 3, Username: "u3", Quota: 1_000_000, AccessToken: "t3", AffCode: "a3"}).Error; err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := CacheGetUserQuota(ctx, 3); err != nil { // 预热缓存
		t.Fatal(err)
	}
	// 一次请求：缓存预扣 1000（估算），库里结算实际费用 900000。
	if err := CacheDecreaseUserQuota(3, 1000); err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&User{}).Where("id = ?", 3).Update("quota", 100_000).Error; err != nil {
		t.Fatal(err)
	}
	if err := CacheUpdateUserQuota(ctx, 3); err != nil {
		t.Fatal(err)
	}

	f.mu.Lock()
	cached := f.data["user_quota:3"]
	f.mu.Unlock()
	if cached != "100000" {
		t.Fatalf("cached quota = %s, want 100000 (the database balance)", cached)
	}
}

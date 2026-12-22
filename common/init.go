package common

import (
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"testing"

	"github.com/songquanpeng/one-api/common/config"
	"github.com/songquanpeng/one-api/common/logger"
)

var (
	Port         = flag.Int("port", 3000, "the listening port")
	PrintVersion = flag.Bool("version", false, "print version and exit")
	PrintHelp    = flag.Bool("help", false, "print help and exit")
	LogDir       = flag.String("log-dir", "./logs", "specify the log directory")
	// PreviewLevels 只读地打印等级重算的影响面后退出，不启动服务、不改任何数据。
	// 供运营在上线前评估「有多少历史用户会因等级补正而折扣变低」。
	PreviewLevels = flag.Bool("preview-levels", false,
		"print user level recalculation impact (read-only) and exit")
)

func printHelp() {
	fmt.Println("One API " + Version + " - All in one API service for OpenAI API.")
	fmt.Println("Copyright (C) 2023 JustSong. All rights reserved.")
	fmt.Println("GitHub: https://github.com/songquanpeng/one-api")
	fmt.Println("Usage: one-api [--port <port>] [--log-dir <log directory>] [--preview-levels] [--version] [--help]")
}

func init() {
	// 跳过测试二进制：go test 生成的二进制会在 testing.Main 里自行注册 -test.* 标志，
	// 那个时机晚于 init()。若在 init 里 flag.Parse() 会遇到未注册的 -test.* 而 os.Exit(2)，
	// 导致本项目所有依赖 common 包的单元测试无法运行。
	// testing.Testing() 是 Go 1.21+ 标准 API，只在 testing.Main 驱动的二进制里返回 true。
	if testing.Testing() {
		return
	}

	flag.Parse()

	if *PrintVersion {
		fmt.Println(Version)
		os.Exit(0)
	}

	if *PrintHelp {
		printHelp()
		os.Exit(0)
	}

	// SESSION_SECRET 用来签 cookie 会话、找回密码链接和（未配置 CALLBACK_SECRET 时）上游回调地址。
	// 配了但很弱（示例值、太短）时拒绝启动：拿到它就能伪造这些签名。原来只打一行日志照常启动。
	// 没配置时每个进程随机生成，不拒绝启动，但多实例之间、重启前后签发的链接互相验不过。
	if secret := os.Getenv("SESSION_SECRET"); secret != "" {
		if secret == "random_string" || len(secret) < 16 {
			logger.FatalLog("SESSION_SECRET is an example value or shorter than 16 characters; set it to a long random string.")
		}
		config.SessionSecret = secret
	} else {
		logger.SysError("SESSION_SECRET is not set: sessions, password reset links and callback signatures use a per-process random key and will not work across instances or restarts.")
	}
	if os.Getenv("SQLITE_PATH") != "" {
		SQLitePath = os.Getenv("SQLITE_PATH")
	}
	if *LogDir != "" {
		var err error
		*LogDir, err = filepath.Abs(*LogDir)
		if err != nil {
			log.Fatal(err)
		}
		if _, err := os.Stat(*LogDir); os.IsNotExist(err) {
			err = os.Mkdir(*LogDir, 0777)
			if err != nil {
				log.Fatal(err)
			}
		}
		logger.LogDir = *LogDir
	}
}

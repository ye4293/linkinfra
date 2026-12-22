package middleware

import (
	"fmt"
	"os"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/songquanpeng/one-api/common/logger"
)

// 客户端 IP 从哪里取。
//
// gin 默认信任所有来源的 X-Forwarded-For / X-Real-IP：任何人在请求里带一个伪造的头，
// c.ClientIP() 就是他想要的值。按 IP 的限流（登录、注册、找回密码）因此可以换个头就绕过，
// 审计日志里的 IP 也不可信。
//
// 线上前面是 AWS ALB：ALB 的节点在 VPC 里，用私有地址连到这里，并把真实客户端地址追加到
// X-Forwarded-For 的末尾。所以默认只信任私有网段来的代理：gin 从右往左跳过受信任的地址，
// 取到的是 ALB 追加的真实地址；客户端自己写在左边的内容会被忽略。直连（不经过代理）的请求，
// 对端地址不在受信任网段里，X-Forwarded-For 整个不看。
//
// 环境变量：
//   - TRUSTED_PROXIES：逗号分隔的 IP 或 CIDR，覆盖默认的私有网段；设为 none 表示不信任任何代理。
//   - TRUSTED_PLATFORM：cloudflare 时改读 CF-Connecting-IP（前面是 Cloudflare 时用）。
var defaultTrustedProxies = []string{
	"10.0.0.0/8",
	"172.16.0.0/12",
	"192.168.0.0/16",
	"127.0.0.0/8",
	"::1/128",
	"fc00::/7",
}

// trustedProxySettings 解析环境变量。返回 nil 的 proxies 表示不信任任何代理。
func trustedProxySettings(proxiesEnv, platformEnv string) (proxies []string, platform string, err error) {
	switch strings.ToLower(strings.TrimSpace(platformEnv)) {
	case "":
	case "cloudflare":
		platform = gin.PlatformCloudflare
	default:
		return nil, "", fmt.Errorf("unsupported TRUSTED_PLATFORM %q", platformEnv)
	}

	raw := strings.TrimSpace(proxiesEnv)
	switch strings.ToLower(raw) {
	case "":
		return defaultTrustedProxies, platform, nil
	case "none":
		return nil, platform, nil
	}
	for _, item := range strings.Split(raw, ",") {
		if item = strings.TrimSpace(item); item != "" {
			proxies = append(proxies, item)
		}
	}
	return proxies, platform, nil
}

// ConfigureClientIP 按环境变量设置 server 从哪里取客户端 IP。配置有误时返回错误，调用方应拒绝启动：
// 悄悄退回 gin 的默认值就等于信任所有人。
func ConfigureClientIP(server *gin.Engine) error {
	proxies, platform, err := trustedProxySettings(os.Getenv("TRUSTED_PROXIES"), os.Getenv("TRUSTED_PLATFORM"))
	if err != nil {
		return err
	}
	if err := server.SetTrustedProxies(proxies); err != nil {
		return fmt.Errorf("invalid TRUSTED_PROXIES: %w", err)
	}
	// ALB 只维护 X-Forwarded-For；X-Real-IP 会被原样转发，客户端可以随便填。
	server.RemoteIPHeaders = []string{"X-Forwarded-For"}
	server.TrustedPlatform = platform
	logger.SysLog(fmt.Sprintf("client IP: trusted proxies=%v, platform=%q", proxies, platform))
	return nil
}

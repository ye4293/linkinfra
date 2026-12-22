package middleware

import "github.com/gin-gonic/gin"

// SecurityHeaders 给所有响应加上基础的安全响应头：浏览器不猜内容类型、页面不能被别的站点嵌入、
// 跳转时不带完整的 Referer（找回密码链接等地址里有令牌）。
func SecurityHeaders() gin.HandlerFunc {
	return func(c *gin.Context) {
		h := c.Writer.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		c.Next()
	}
}

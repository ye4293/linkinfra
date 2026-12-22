package middleware

import (
	"strconv"

	"github.com/gin-gonic/gin"
)

// 分页参数统一在这里规范，不靠每个接口自己检查（/api 下有二十多处读 pagesize，大多不检查）。
//
// 不检查的后果：
//   - pagesize 没有上限，?pagesize=10000000 让数据库试着返回上千万行；
//   - GORM 的 Limit(-1) 表示取消限制，?pagesize=-1 一次读出整张表；负的 page 算出负的 offset。
//
// 处理方式：小于等于 0 或不是整数的每页条数直接去掉（接口用自己的默认值），超过上限的截到上限；
// 负的页码去掉。日志、视频、图片列表支持前端整表导出（每次请求 1 万条），上限放宽。
const (
	defaultMaxPageSize = 500
	exportMaxPageSize  = 10000
)

var pageSizeParams = []string{"pagesize", "page_size", "pageSize"}
var pageParams = []string{"page", "p"}

// exportRoutes 前端整表导出用到的列表接口（见 linkinfra-web 的日志、视频、图片表格）。
var exportRoutes = map[string]bool{
	"/api/log/":            true,
	"/api/log/self":        true,
	"/api/log/search":      true,
	"/api/log/self/search": true,
	"/api/video/":          true,
	"/api/video/self":      true,
	"/api/image/":          true,
	"/api/image/self":      true,
}

// NormalizePagination 规范 /api 请求的分页参数。
func NormalizePagination() gin.HandlerFunc {
	return func(c *gin.Context) {
		query := c.Request.URL.Query()
		changed := false
		max := defaultMaxPageSize
		if exportRoutes[c.FullPath()] {
			max = exportMaxPageSize
		}
		for _, key := range pageSizeParams {
			raw, ok := query[key]
			if !ok || len(raw) == 0 {
				continue
			}
			size, err := strconv.Atoi(raw[0])
			switch {
			case err != nil || size <= 0:
				query.Del(key)
				changed = true
			case size > max:
				query.Set(key, strconv.Itoa(max))
				changed = true
			}
		}
		for _, key := range pageParams {
			raw, ok := query[key]
			if !ok || len(raw) == 0 {
				continue
			}
			if page, err := strconv.Atoi(raw[0]); err != nil || page < 0 {
				query.Del(key)
				changed = true
			}
		}
		if changed {
			c.Request.URL.RawQuery = query.Encode()
		}
		c.Next()
	}
}

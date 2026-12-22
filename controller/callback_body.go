package controller

import (
	"errors"
	"io"

	"github.com/gin-gonic/gin"
)

// callbackMaxBody 上游回调请求体的上限。回调接口不需要登录，不能无限读进内存。
const callbackMaxBody = 1 << 20

var errCallbackBodyTooLarge = errors.New("callback body is too large")

// readCallbackBody 最多读 max 字节的请求体，超过时返回错误。
func readCallbackBody(c *gin.Context, max int64) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > max {
		return nil, errCallbackBodyTooLarge
	}
	return body, nil
}

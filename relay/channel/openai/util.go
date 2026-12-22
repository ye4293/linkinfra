package openai

import (
	"github.com/songquanpeng/one-api/common/logger"
	"github.com/songquanpeng/one-api/common/safehttp"
	"github.com/songquanpeng/one-api/relay/model"
)

func ErrorWrapper(err error, code string, statusCode int) *model.ErrorWithStatusCode {
	message := err.Error()
	// 网络层错误里有渠道的 base_url、内网地址和端口：返回给用户的只留错误类别，原文写系统日志。
	if redacted, ok := safehttp.RedactNetworkError(err); ok {
		logger.SysError("upstream network error (" + code + "): " + message)
		message = redacted
	}
	Error := model.Error{
		Message: message,
		Type:    "api_error",
		Code:    code,
	}
	return &model.ErrorWithStatusCode{
		Error:      Error,
		StatusCode: statusCode,
	}
}

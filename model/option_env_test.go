package model

import (
	"testing"

	"github.com/songquanpeng/one-api/common/config"
)

func TestGetOptionsHidesAccessKeys(t *testing.T) {
	// 这里只验证 config 默认空值不会把 secret 写死；实际过滤逻辑在 controller/option_test.go。
	if config.CfFileSecretKey != "" || config.CfFileAccessKey != "" {
		t.Fatalf("storage credentials must not be hardcoded, got access=%q secret=%q", config.CfFileAccessKey, config.CfFileSecretKey)
	}
}

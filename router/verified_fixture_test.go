package router

import (
	"strings"
	"testing"

	"github.com/songquanpeng/one-api/common/config"
	"github.com/songquanpeng/one-api/model"
	"github.com/stretchr/testify/require"
)

func setupSecurityFixture(t *testing.T) {
	require.NoError(t, model.DB.AutoMigrate(&model.AccountSecurity{}))
	sessionKey, encryptionKey := config.SessionSecret, config.MFAEncryptionKey
	config.SessionSecret = strings.Repeat("test-key", 6)
	config.MFAEncryptionKey = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
	t.Cleanup(func() { config.SessionSecret, config.MFAEncryptionKey = sessionKey, encryptionKey })
}

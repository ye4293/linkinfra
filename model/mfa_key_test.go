package model

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/songquanpeng/one-api/common/config"
	"github.com/stretchr/testify/require"
)

func prepareMFAStorage(t *testing.T) string {
	t.Helper()
	setupTestDB(t, &MFAKeyIdentity{}, &AccountSecurity{})
	// 让文件模式不受宿主环境影响，测试结束后由 Setenv 恢复原值。
	t.Setenv("MFA_ENCRYPTION_KEY", "")
	require.NoError(t, os.Unsetenv("MFA_ENCRYPTION_KEY"))
	previous, session, oauth := config.MFAEncryptionKey, config.SessionSecret, config.OAuthLoginSecret
	t.Cleanup(func() {
		config.MFAEncryptionKey, config.SessionSecret, config.OAuthLoginSecret = previous, session, oauth
	})
	config.MFAEncryptionKey = ""
	config.SessionSecret = strings.Repeat("s", 32)
	config.OAuthLoginSecret = strings.Repeat("o", 32)
	return filepath.Join(t.TempDir(), ".linkinfra")
}

func TestMFAKeyEnvironmentAcrossNodes(t *testing.T) {
	dir := prepareMFAStorage(t)
	key := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("a", 32)))
	t.Setenv("MFA_ENCRYPTION_KEY", key+"\n")
	require.NoError(t, InitializeMFA(dir))
	require.Equal(t, key, config.MFAEncryptionKey)
	require.NoDirExists(t, dir)
	sealed, err := sealSeed(1, "enrolled")
	require.NoError(t, err)
	require.NoError(t, DB.Create(&AccountSecurity{UserID: 1, EncryptedSeed: sealed}).Error)

	// 另一台机器上有不同的旧文件。环境变量优先，旧文件不应被改写。
	other := t.TempDir()
	path := filepath.Join(other, "mfa.key")
	require.NoError(t, publishMFAKey(path))
	before, err := os.ReadFile(path)
	require.NoError(t, err)
	config.MFAEncryptionKey = ""
	t.Setenv("MFA_ENCRYPTION_KEY", key)
	require.NoError(t, InitializeMFA(other))
	seed, err := openSeed(1, sealed)
	require.NoError(t, err)
	require.Equal(t, "enrolled", seed)
	after, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, before, after)

	require.NoError(t, os.Unsetenv("MFA_ENCRYPTION_KEY"))
	require.Error(t, InitializeMFA(dir))
	require.NoDirExists(t, dir)
}

func TestMFAKeyMigrateFileToEnvironment(t *testing.T) {
	dir := prepareMFAStorage(t)
	require.NoError(t, InitializeMFA(dir))
	key := config.MFAEncryptionKey
	sealed, err := sealSeed(3, "existing-device")
	require.NoError(t, err)
	require.NoError(t, DB.Create(&AccountSecurity{UserID: 3, EncryptedSeed: sealed}).Error)
	config.MFAEncryptionKey = ""

	// 即使原文件正确，也不能用它掩盖环境变量和数据库指纹不匹配。
	wrong := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("w", 32)))
	t.Setenv("MFA_ENCRYPTION_KEY", wrong)
	err = InitializeMFA(dir)
	require.ErrorContains(t, err, "does not match")
	require.NotContains(t, err.Error(), wrong)
	require.Empty(t, config.MFAEncryptionKey)

	raw, err := os.ReadFile(filepath.Join(dir, "mfa.key"))
	require.NoError(t, err)
	require.Equal(t, key, strings.TrimSpace(string(raw)))
	t.Setenv("MFA_ENCRYPTION_KEY", string(raw))
	other := filepath.Join(t.TempDir(), ".linkinfra")
	require.NoError(t, InitializeMFA(other))
	require.NoDirExists(t, other)
	seed, err := openSeed(3, sealed)
	require.NoError(t, err)
	require.Equal(t, "existing-device", seed)
}

func TestMFAKeyInvalidEnvironmentNeverFallsBack(t *testing.T) {
	dir := prepareMFAStorage(t)
	require.NoError(t, os.Mkdir(dir, 0700))
	require.NoError(t, publishMFAKey(filepath.Join(dir, "mfa.key")))
	for _, tc := range []struct{ name, value string }{
		{"empty", ""},
		{"whitespace", " \t "},
		{"invalid-base64", "invalid-secret-value"},
		{"short", base64.StdEncoding.EncodeToString([]byte("too-short"))},
		{"session-raw", base64.StdEncoding.EncodeToString([]byte(config.SessionSecret))},
		{"oauth-raw", base64.StdEncoding.EncodeToString([]byte(config.OAuthLoginSecret))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("MFA_ENCRYPTION_KEY", tc.value)
			err := InitializeMFA(dir)
			require.ErrorContains(t, err, "MFA_ENCRYPTION_KEY")
			if tc.value != "" {
				require.NotContains(t, err.Error(), tc.value)
			}
			require.Empty(t, config.MFAEncryptionKey)
		})
	}
	config.SessionSecret = base64.StdEncoding.EncodeToString([]byte(config.SessionSecret))
	t.Setenv("MFA_ENCRYPTION_KEY", config.SessionSecret)
	require.ErrorContains(t, InitializeMFA(dir), "independent")
	var count int64
	require.NoError(t, DB.Model(&MFAKeyIdentity{}).Count(&count).Error)
	require.Zero(t, count)
}

func TestMFAKeyPersistsAcrossSessionRotation(t *testing.T) {
	dir := prepareMFAStorage(t)
	require.NoError(t, InitializeMFA(dir))
	info, err := os.Stat(filepath.Join(dir, "mfa.key"))
	require.NoError(t, err)
	if runtime.GOOS != "windows" {
		require.Equal(t, os.FileMode(0600), info.Mode().Perm())
	}
	key := config.MFAEncryptionKey
	decoded, err := base64.StdEncoding.DecodeString(key)
	require.NoError(t, err)
	require.Len(t, decoded, 32)
	var fingerprint MFAKeyIdentity
	require.NoError(t, DB.First(&fingerprint).Error)
	require.NotContains(t, fingerprint.Fingerprint, key)
	sealed, err := sealSeed(1, "member-only")
	require.NoError(t, err)
	require.NoError(t, DB.Create(&AccountSecurity{UserID: 1, EncryptedSeed: sealed}).Error)
	config.MFAEncryptionKey = ""
	config.SessionSecret = strings.Repeat("second", 6)
	require.NoError(t, InitializeMFA(dir))
	seed, err := openSeed(1, sealed)
	require.NoError(t, err)
	require.Equal(t, "member-only", seed)
	_, err = openSeed(2, sealed)
	require.Error(t, err)
	other := filepath.Join(t.TempDir(), ".linkinfra")
	require.Error(t, InitializeMFA(other))
	require.NoFileExists(t, filepath.Join(other, "mfa.key"))
	require.NoError(t, os.Mkdir(other, 0700))
	require.NoError(t, publishMFAKey(filepath.Join(other, "mfa.key")))
	require.Error(t, InitializeMFA(other))
	require.Equal(t, key, config.MFAEncryptionKey)
}

func TestMFAKeyHonorsExistingEnrollment(t *testing.T) {
	dir := prepareMFAStorage(t)
	prior := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("x", 32)))
	config.MFAEncryptionKey = prior
	value, err := sealSeed(51, "previous-device")
	require.NoError(t, err)
	require.NoError(t, DB.Create(&AccountSecurity{UserID: 51, EncryptedSeed: value}).Error)
	config.MFAEncryptionKey = ""
	require.Error(t, InitializeMFA(dir))
	require.NoError(t, os.Mkdir(dir, 0700))
	file := filepath.Join(dir, "mfa.key")
	require.NoError(t, publishMFAKey(file))
	require.Error(t, InitializeMFA(dir))
	require.Empty(t, config.MFAEncryptionKey)
	require.NoError(t, os.WriteFile(file, []byte(prior), 0600))
	require.NoError(t, InitializeMFA(dir))
	require.Equal(t, prior, config.MFAEncryptionKey)
}

func TestMFAKeyPublicationIsAtomic(t *testing.T) {
	dir := prepareMFAStorage(t)
	type keyResult struct {
		key string
		err error
	}
	results := make(chan keyResult, 8)
	for index := 0; index < cap(results); index++ {
		go func() {
			key, err := loadMFAKey(dir, true)
			results <- keyResult{key, err}
		}()
	}
	first := <-results
	require.NoError(t, first.err)
	for index := 1; index < cap(results); index++ {
		other := <-results
		require.NoError(t, other.err)
		require.Equal(t, first.key, other.key)
	}
	path := filepath.Join(dir, "mfa.key")
	if runtime.GOOS != "windows" {
		require.NoError(t, os.Chmod(path, 0644))
		require.Error(t, InitializeMFA(dir))
		require.NoError(t, os.Chmod(path, 0600))
	}
	require.NoError(t, os.WriteFile(path, []byte("damaged"), 0600))
	require.Error(t, InitializeMFA(dir))
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "damaged", string(raw))
}

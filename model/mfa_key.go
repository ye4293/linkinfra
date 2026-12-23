package model

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/songquanpeng/one-api/common/config"
	"gorm.io/gorm/clause"
)

type MFAKeyIdentity struct {
	ID          int    `gorm:"primaryKey;autoIncrement:false"`
	Fingerprint string `gorm:"size:64;not null"`
}

func publishMFAKey(path string) error {
	var key [32]byte
	if _, err := rand.Read(key[:]); err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".mfa-key-")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	if _, err = temp.WriteString(base64.StdEncoding.EncodeToString(key[:]) + "\n"); err == nil {
		err = temp.Sync()
	}
	closeErr := temp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = os.Link(temp.Name(), path); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return nil
}

func loadMFAKey(directory string, allowCreate bool) (string, error) {
	// 显式配置（包括空值）必须通过校验，防止多实例配置错误时静默生成本地密钥。
	if value, ok := os.LookupEnv("MFA_ENCRYPTION_KEY"); ok {
		return validateMFAKey("MFA_ENCRYPTION_KEY", value)
	}
	if allowCreate {
		if err := os.Mkdir(directory, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return "", err
		}
	}
	path := filepath.Join(directory, "mfa.key")
	dir, err := os.Lstat(directory)
	if err != nil || !dir.IsDir() || (runtime.GOOS != "windows" && dir.Mode().Perm()&0022 != 0) {
		return "", fmt.Errorf("restore the private MFA key directory %s and check its permissions", directory)
	}
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) && allowCreate {
		if err = publishMFAKey(path); err != nil {
			return "", err
		}
		info, err = os.Lstat(path)
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > 128 || (runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
		return "", fmt.Errorf("restore %s as a private file readable only by the service account", path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return validateMFAKey(path, string(raw))
}

func validateMFAKey(source, value string) (string, error) {
	encoded := strings.TrimSpace(value)
	key, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(key) != 32 || base64.StdEncoding.EncodeToString(key) != encoded {
		return "", fmt.Errorf("invalid %s: expected 32 bytes encoded in standard Base64", source)
	}
	for _, secret := range []string{config.SessionSecret, config.OAuthLoginSecret} {
		if secret == encoded || secret == string(key) {
			return "", fmt.Errorf("%s must be independent from the session and OAuth secrets", source)
		}
	}
	return encoded, nil
}

func InitializeMFA(directory string) error {
	var identity MFAKeyIdentity
	if err := DB.Where("id = ?", 1).Limit(1).Find(&identity).Error; err != nil {
		return err
	}
	var existing AccountSecurity
	if identity.ID == 0 {
		if err := DB.Select("user_id", "encrypted_seed").Where("encrypted_seed <> ?", "").Limit(1).Find(&existing).Error; err != nil {
			return err
		}
	}
	key, err := loadMFAKey(directory, identity.ID == 0 && !existing.Enabled())
	if err != nil {
		return err
	}
	if existing.Enabled() {
		if _, err := openSeedWithKey(existing.UserID, existing.EncryptedSeed, key); err != nil {
			return errors.New("the MFA key does not match existing enrollments, restore the original key")
		}
	}
	fingerprint := securityDigest("LinkInfra MFA key v1:" + key)
	if identity.ID == 0 {
		candidate := MFAKeyIdentity{ID: 1, Fingerprint: fingerprint}
		if err := DB.Clauses(clause.OnConflict{DoNothing: true}).Create(&candidate).Error; err != nil {
			return err
		}
		if err := DB.First(&identity, 1).Error; err != nil {
			return err
		}
	}
	if identity.Fingerprint != fingerprint {
		return errors.New("the MFA key does not match this database, restore the original key on all instances")
	}
	config.MFAEncryptionKey = key
	return nil
}

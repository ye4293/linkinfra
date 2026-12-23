package model

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"
)

const PersonalAccessTokenPrefix = "pat_"

type PersonalAccessToken struct {
	Id          int      `json:"id"`
	UserId      int      `json:"-" gorm:"not null;index"`
	Name        string   `json:"name" gorm:"type:varchar(80);not null"`
	LastFour    string   `json:"last_four" gorm:"type:char(4);not null"`
	CreatedAt   int64    `json:"created_at"`
	Digest      string   `json:"-" gorm:"type:char(64);not null;uniqueIndex"`
	PasswordTag string   `json:"-" gorm:"type:char(64);not null"`
	Scopes      []string `json:"scopes" gorm:"serializer:json;type:text"`
	ExpiresAt   int64    `json:"expires_at" gorm:"default:0"`
	LastUsedAt  int64    `json:"last_used_at" gorm:"default:0"`
	LastUsedIP  string   `json:"last_used_ip" gorm:"type:varchar(64)"`
}

func personalAccessTokenDigest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func ListPersonalAccessTokens(userId int, passwordTag string) ([]PersonalAccessToken, error) {
	tokens := []PersonalAccessToken{}
	err := DB.Omit("digest", "password_tag").
		Where("user_id = ? AND password_tag = ?", userId, passwordTag).
		Order("id DESC").Find(&tokens).Error
	return tokens, err
}

func CreatePersonalAccessToken(userId int, passwordTag, name string, scopes []string, expiresAt int64) (*PersonalAccessToken, string, error) {
	var random [32]byte
	if _, err := rand.Read(random[:]); err != nil {
		return nil, "", err
	}
	secret := PersonalAccessTokenPrefix + hex.EncodeToString(random[:])
	token := PersonalAccessToken{
		UserId: userId, Name: name, LastFour: secret[len(secret)-4:],
		// 旧节点不理解 scopes 和过期时间，不能把新令牌当成永久个人令牌。
		Digest:      personalAccessTokenDigest("scoped:" + secret),
		PasswordTag: passwordTag, Scopes: scopes, ExpiresAt: expiresAt,
	}
	if err := DB.Create(&token).Error; err != nil {
		return nil, "", err
	}
	return &token, secret, nil
}

// 修改不能延长有效期、恢复过期令牌、覆盖撤销或更新其他账号的令牌。
func UpdatePersonalAccessToken(userID, tokenID int, passwordTag, name string, scopes []string) (*PersonalAccessToken, error) {
	var token PersonalAccessToken
	err := DB.Transaction(func(tx *gorm.DB) error {
		own := func() *gorm.DB {
			return tx.Model(&PersonalAccessToken{}).
				Where("id = ? AND user_id = ? AND password_tag = ?", tokenID, userID, passwordTag).
				Where("expires_at = 0 OR expires_at > ?", time.Now().Unix())
		}
		if err := own().Select("name", "scopes").Updates(&PersonalAccessToken{Name: name, Scopes: scopes}).Error; err != nil {
			return err
		}
		return own().Omit("digest", "password_tag").Take(&token).Error
	})
	return &token, err
}

// PersonalAccessTokenPasswordTag 将密钥绑定到签发时的账号密码。密码更新后旧密钥立即失效。
func (user *User) PersonalAccessTokenPasswordTag() string {
	return personalAccessTokenDigest(user.Password)
}

func RevokePersonalAccessToken(userId, tokenId int) error {
	// 已撤销的密钥可以安全重试。其他账号的密钥不会被改动。
	return DB.Where("user_id = ? AND id = ?", userId, tokenId).Delete(&PersonalAccessToken{}).Error
}

func ValidatePersonalAccessToken(secret string) (*User, *PersonalAccessToken, error) {
	if len(secret) != len(PersonalAccessTokenPrefix)+64 || !strings.HasPrefix(secret, PersonalAccessTokenPrefix) {
		return nil, nil, nil
	}
	var token PersonalAccessToken
	scoped := personalAccessTokenDigest("scoped:" + secret)
	err := DB.Where("digest IN ?", []string{scoped, personalAccessTokenDigest(secret)}).Take(&token).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if token.Digest == scoped && len(token.Scopes) == 0 {
		return nil, nil, nil
	}
	var user User
	err = DB.First(&user, token.UserId).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if token.PasswordTag != user.PersonalAccessTokenPasswordTag() {
		return nil, nil, nil
	}
	return &user, &token, nil
}

func (t *PersonalAccessToken) Expired() bool {
	return t.ExpiresAt != 0 && t.ExpiresAt <= time.Now().Unix()
}

// 只写使用信息，避免与撤销和改权互相覆盖。
func (t *PersonalAccessToken) MarkUsed(ip string) error {
	now := time.Now().Unix()
	if t.LastUsedAt == now && t.LastUsedIP == ip {
		return nil
	}
	return DB.Model(&PersonalAccessToken{}).Where("id = ? AND last_used_at <= ?", t.Id, now).
		Updates(map[string]any{"last_used_at": now, "last_used_ip": ip}).Error
}

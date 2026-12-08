package model

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"

	"gorm.io/gorm"
)

const PersonalAccessTokenPrefix = "pat_"

type PersonalAccessToken struct {
	Id          int    `json:"id"`
	UserId      int    `json:"-" gorm:"not null;index"`
	Name        string `json:"name" gorm:"type:varchar(80);not null"`
	LastFour    string `json:"last_four" gorm:"type:char(4);not null"`
	CreatedAt   int64  `json:"created_at"`
	Digest      string `json:"-" gorm:"type:char(64);not null;uniqueIndex"`
	PasswordTag string `json:"-" gorm:"type:char(64);not null"`
}

func personalAccessTokenDigest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func ListPersonalAccessTokens(userId int, passwordTag string) ([]PersonalAccessToken, error) {
	tokens := []PersonalAccessToken{}
	err := DB.Select("id", "name", "last_four", "created_at").
		Where("user_id = ? AND password_tag = ?", userId, passwordTag).
		Order("id DESC").Find(&tokens).Error
	return tokens, err
}

func CreatePersonalAccessToken(userId int, passwordTag, name string) (*PersonalAccessToken, string, error) {
	var random [32]byte
	if _, err := rand.Read(random[:]); err != nil {
		return nil, "", err
	}
	secret := PersonalAccessTokenPrefix + hex.EncodeToString(random[:])
	token := PersonalAccessToken{
		UserId:      userId,
		Name:        name,
		LastFour:    secret[len(secret)-4:],
		Digest:      personalAccessTokenDigest(secret),
		PasswordTag: passwordTag,
	}
	if err := DB.Create(&token).Error; err != nil {
		return nil, "", err
	}
	return &token, secret, nil
}

// PersonalAccessTokenPasswordTag 将密钥绑定到签发时的账号密码。密码更新后旧密钥立即失效。
func (user *User) PersonalAccessTokenPasswordTag() string {
	return personalAccessTokenDigest(user.Password)
}

func RevokePersonalAccessToken(userId, tokenId int) error {
	// 已撤销的密钥可以安全重试。其他账号的密钥不会被改动。
	return DB.Where("user_id = ? AND id = ?", userId, tokenId).Delete(&PersonalAccessToken{}).Error
}

func ValidatePersonalAccessToken(secret string) (*User, error) {
	if len(secret) != len(PersonalAccessTokenPrefix)+64 || !strings.HasPrefix(secret, PersonalAccessTokenPrefix) {
		return nil, nil
	}
	var record struct {
		User
		PasswordTag string
	}
	err := DB.Table("users").Select("users.*, personal_access_tokens.password_tag").
		Joins("JOIN personal_access_tokens ON personal_access_tokens.user_id = users.id").
		Where("personal_access_tokens.digest = ?", personalAccessTokenDigest(secret)).
		Take(&record).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if record.PasswordTag != record.User.PersonalAccessTokenPasswordTag() {
		return nil, nil
	}
	return &record.User, nil
}

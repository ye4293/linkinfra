package model

import (
	"crypto/subtle"
	"time"

	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/helper"
	"gorm.io/gorm"
)

func resetAccount(email string) (*User, error) {
	var users []User
	if email == "" || DB.Where("email = ?", email).Limit(2).Find(&users).Error != nil || len(users) != 1 ||
		users[0].Status != common.UserStatusEnabled || users[0].ParentId != 0 || users[0].Password == "" {
		return nil, ErrSecurityCheck
	}
	return &users[0], nil
}

func resetDigest(user *User, token string) string {
	return securityDigest(user.CredentialTag() + ":" + user.Email + ":" + token)
}

func IssuePasswordReset(email string) (string, error) {
	user, err := resetAccount(email)
	if err != nil {
		return "", err
	}
	if err := ensureSecurityRow(user.Id); err != nil {
		return "", err
	}
	token, err := newSecurityCode()
	if err != nil {
		return "", err
	}
	now := time.Now().Unix()
	query := DB.Model(&AccountSecurity{}).Where("user_id = ? AND reset_sent_at <= ?", user.Id, now-60)
	result := query.Updates(map[string]any{"reset_digest": resetDigest(user, token), "reset_sent_at": now})
	if result.Error != nil || result.RowsAffected != 1 {
		return "", ErrSecurityCheck
	}
	return token, nil
}

// CompletePasswordReset 只在事务成功后返回已验证的账户身份，供审计使用。
func CompletePasswordReset(email, token, password, code string) (*User, error) {
	if len(token) != 32 || common.Validate.Var(password, "min=8,max=20") != nil || len(password) > 72 {
		return nil, ErrSecurityCheck
	}
	user, err := resetAccount(email)
	if err != nil {
		return nil, ErrSecurityCheck
	}
	state, err := SecurityState(user.Id)
	if err != nil || state.ResetSentAt <= time.Now().Unix()-600 ||
		subtle.ConstantTimeCompare([]byte(resetDigest(user, token)), []byte(state.ResetDigest)) != 1 {
		return nil, ErrSecurityCheck
	}
	updates := map[string]any{"reset_digest": "", "login_digest": "", "login_expires_at": 0, "pending_digest": "", "attempts": 0}
	if state.Enabled() {
		if _, err = reserveAttempt(user.Id); err != nil {
			return nil, err
		}
		seed, err := openSeed(user.Id, state.EncryptedSeed)
		if err != nil {
			return nil, ErrSecurityCheck
		}
		counter, err := matchCounter(seed, code, state.LastCounter)
		if err != nil {
			return nil, err
		}
		updates["last_counter"] = counter
	}
	hash, err := common.Password2Hash(password)
	if err != nil {
		return nil, err
	}
	err = DB.Transaction(func(tx *gorm.DB) error {
		consume := tx.Model(&AccountSecurity{}).
			Where("user_id = ? AND reset_digest = ? AND reset_sent_at > ? AND encrypted_seed = ? AND last_counter = ?",
				user.Id, state.ResetDigest, time.Now().Unix()-600, state.EncryptedSeed, state.LastCounter).
			Updates(updates)
		if consume.Error != nil || consume.RowsAffected != 1 {
			return ErrSecurityCheck
		}
		result := tx.Model(&User{}).
			Where("id = ? AND access_token = ? AND email = ? AND role = ? AND status = ?", user.Id, user.AccessToken, user.Email, user.Role, common.UserStatusEnabled).
			Updates(map[string]any{"password": hash, "access_token": helper.GetUUID()})
		if result.Error != nil || result.RowsAffected != 1 {
			return ErrSecurityCheck
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &User{Id: user.Id, Username: user.Username, Role: user.Role}, nil
}

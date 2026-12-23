package model

import (
	"crypto/subtle"
	"strconv"
	"strings"
	"time"

	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/helper"
	"gorm.io/gorm"
)

// 只保存挑战摘要。密码、角色、管理令牌或验证器发生变化时，旧挑战随之失效。
func loginDigest(user *User, state *AccountSecurity, challenge string) string {
	return securityDigest(state.GrantSubject(user.MFASubject("login")) + ":" + challenge)
}

// BeginMFALogin 在密码或第三方身份验证成功后调用。空挑战表示未启用 MFA。
func BeginMFALogin(user *User) (string, error) {
	state, err := SecurityState(user.Id)
	if err != nil || !state.Enabled() {
		return "", err
	}
	secret, err := newSecurityCode()
	if err != nil {
		return "", err
	}
	challenge := strconv.Itoa(user.Id) + "." + secret
	err = state.updateEnrollment(map[string]any{
		"login_digest":     loginDigest(user, state, challenge),
		"login_expires_at": time.Now().Add(ProofLifetime).Unix(),
	})
	if err != nil {
		return "", err
	}
	return challenge, nil
}

// 备用码登录后可在短时间内换机，仍需确认主凭据。此证明不能用于签发令牌或关闭 MFA。
type MFALoginResult struct {
	User          *User
	RecoveryProof string
}

func (state *AccountSecurity) recoverySubject(user *User) string {
	return state.GrantSubject(user.MFASubject("device-recovery") + ":" + securityDigest(state.RecoveryDigest))
}

func (state *AccountSecurity) RecoveryExpiry(user *User, proof string) int64 {
	return ProofExpiry("device-recovery", state.recoverySubject(user), proof)
}

func CompleteMFALogin(challenge, code string) (*MFALoginResult, error) {
	id, secret, ok := strings.Cut(challenge, ".")
	uid, err := strconv.Atoi(id)
	if !ok || len(secret) != 32 || err != nil || uid <= 0 {
		return nil, ErrSecurityCheck
	}
	user, err := GetUserById(uid, true)
	if err != nil || user.Status != common.UserStatusEnabled {
		return nil, ErrSecurityCheck
	}
	state, err := SecurityState(uid)
	if err != nil || !state.Enabled() || state.LoginExpiresAt <= time.Now().Unix() ||
		subtle.ConstantTimeCompare([]byte(state.LoginDigest), []byte(loginDigest(user, state, challenge))) != 1 {
		return nil, ErrSecurityCheck
	}
	if usable, err := IsAccountUsable(user); err != nil || !usable {
		return nil, ErrSecurityCheck
	}
	if _, err = reserveAttempt(uid); err != nil {
		return nil, err
	}
	updates := map[string]any{"login_digest": "", "login_expires_at": 0, "attempts": 0}
	login := &MFALoginResult{User: user}
	code = strings.TrimSpace(code)
	if len(code) == 32 {
		code = strings.ToLower(code)
		if !state.matchesRecoveryCode(code) {
			return nil, ErrSecurityCheck
		}
		var remaining []string
		digest := securityDigest(code)
		for _, entry := range strings.Split(state.RecoveryDigest, ",") {
			if entry != digest {
				remaining = append(remaining, entry)
			}
		}
		next := *state
		next.RecoveryDigest = strings.Join(remaining, ",")
		login.RecoveryProof, err = SignSecurityProof("device-recovery", next.recoverySubject(user))
		if err != nil {
			return nil, err
		}
		updates["recovery_digest"] = next.RecoveryDigest
		updates["pending_digest"] = ""
	} else {
		seed, err := openSeed(uid, state.EncryptedSeed)
		if err != nil {
			return nil, ErrSecurityCheck
		}
		counter, err := matchCounter(seed, code, state.LastCounter)
		if err != nil {
			return nil, err
		}
		updates["last_counter"] = counter
	}
	// 同一挑战或验证码只能被一个并发请求消费。失败时一并回滚备用码消费。
	err = DB.Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&AccountSecurity{}).
			Where("user_id = ? AND login_digest = ? AND login_expires_at > ? AND encrypted_seed = ? AND recovery_digest = ? AND last_counter = ?",
				uid, state.LoginDigest, time.Now().Unix(), state.EncryptedSeed, state.RecoveryDigest, state.LastCounter).
			Updates(updates)
		if result.Error != nil || result.RowsAffected != 1 {
			return ErrSecurityCheck
		}
		var current User
		if err := forUpdate(tx).First(&current, uid).Error; err != nil || current.CredentialTag() != user.CredentialTag() ||
			current.Role != user.Role || current.Status != common.UserStatusEnabled {
			return ErrSecurityCheck
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return login, nil
}

// 创建个人令牌时，未绑定验证器的用户仍需证明其拥有账号主凭据。
func ConfirmUnenrolledIdentity(user *User, identity MFAIdentity) error {
	state, err := identity.confirm(user)
	if err != nil {
		return err
	}
	if state.Enabled() {
		return ErrSecurityCheck
	}
	return state.updateEnrollment(map[string]any{"attempts": 0})
}

func DisableMFA(user *User, subject, grant string, identity MFAIdentity) error {
	state, err := identity.confirm(user)
	if err != nil {
		return err
	}
	if !state.Enabled() || ProofExpiry("step-up", state.GrantSubject(subject), grant) == 0 {
		return ErrSecurityCheck
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&AccountSecurity{}).
			Where("user_id = ? AND encrypted_seed = ? AND recovery_digest = ?", user.Id, state.EncryptedSeed, state.RecoveryDigest).
			Updates(map[string]any{
				"encrypted_seed": "", "recovery_digest": "", "pending_digest": "", "last_counter": 0,
				"attempts": 0, "window_start": 0, "reset_digest": "", "reset_sent_at": 0,
				"login_digest": "", "login_expires_at": 0,
			})
		if result.Error != nil || result.RowsAffected != 1 {
			return ErrSecurityCheck
		}
		result = tx.Model(&User{}).Where("id = ? AND access_token = ? AND role = ? AND status = ?", user.Id, user.AccessToken, user.Role, common.UserStatusEnabled).
			Update("access_token", helper.GetUUID())
		if result.Error != nil || result.RowsAffected != 1 {
			return ErrSecurityCheck
		}
		return nil
	})
}

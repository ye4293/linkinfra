package model

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/gorilla/securecookie"
	"github.com/pquerna/otp/hotp"
	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/config"
	"github.com/songquanpeng/one-api/common/helper"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const ProofLifetime = 5 * time.Minute

var ErrSecurityCheck = errors.New("security verification failed")
var ErrTooManyAttempts = errors.New("too many verification attempts")

type AccountSecurity struct {
	LoginDigest    string `gorm:"size:64;not null;default:''" json:"-"`
	LoginExpiresAt int64  `gorm:"not null;default:0" json:"-"`
	UserID         int    `gorm:"primaryKey;autoIncrement:false" json:"-"`
	EncryptedSeed  string `gorm:"type:text" json:"-"`
	RecoveryDigest string `gorm:"type:text" json:"-"`
	PendingDigest  string `gorm:"size:64;not null;default:''" json:"-"`
	LastCounter    int64  `json:"-"`
	WindowStart    int64  `json:"-"`
	Attempts       int    `json:"-"`
	ResetDigest    string `json:"-"`
	ResetSentAt    int64  `json:"-"`
}

func (user *User) MFASubject(sessionID string) string {
	return fmt.Sprintf("%s:%d:%s", user.CredentialTag(), user.Role, sessionID)
}

func SignSecurityProof(purpose, subject string) (string, error) {
	if len(config.SessionSecret) < 32 || subject == "" {
		return "", ErrSecurityCheck
	}
	expires := time.Now().Add(ProofLifetime).Unix()
	return securecookie.New([]byte(config.SessionSecret), nil).Encode(purpose+":"+subject, expires)
}

func ProofExpiry(purpose, subject, token string) int64 {
	if len(config.SessionSecret) < 32 || subject == "" || token == "" {
		return 0
	}
	var expires int64
	codec := securecookie.New([]byte(config.SessionSecret), nil).MaxAge(int(ProofLifetime.Seconds()))
	if codec.Decode(purpose+":"+subject, token, &expires) != nil || expires <= time.Now().Unix() {
		return 0
	}
	return expires
}

func securityCipher(encoded string) (cipher.AEAD, error) {
	key, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(key) != 32 {
		return nil, ErrSecurityCheck
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func sealSeed(id int, seed string) (string, error) {
	aead, err := securityCipher(config.MFAEncryptionKey)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := aead.Seal(nonce, nonce, []byte(seed), []byte(fmt.Sprintf("totp:%d", id)))
	return base64.RawStdEncoding.EncodeToString(sealed), nil
}

func openSeed(id int, value string) (string, error) {
	return openSeedWithKey(id, value, config.MFAEncryptionKey)
}

func openSeedWithKey(id int, value, encoded string) (string, error) {
	aead, err := securityCipher(encoded)
	if err != nil {
		return "", err
	}
	raw, err := base64.RawStdEncoding.DecodeString(value)
	if err != nil || len(raw) < aead.NonceSize()+aead.Overhead() {
		return "", ErrSecurityCheck
	}
	seed, err := aead.Open(nil, raw[:aead.NonceSize()], raw[aead.NonceSize():], []byte(fmt.Sprintf("totp:%d", id)))
	return string(seed), err
}

func securityDigest(value string) string {
	digest := sha256.Sum256([]byte(value))
	return hex.EncodeToString(digest[:])
}

func newSecurityCode() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}

func ensureSecurityRow(id int) error {
	return DB.Clauses(clause.OnConflict{DoNothing: true}).Create(&AccountSecurity{UserID: id}).Error
}

func SecurityState(id int) (*AccountSecurity, error) {
	state := AccountSecurity{UserID: id}
	err := DB.Where("user_id = ?", id).Limit(1).Find(&state).Error
	return &state, err
}

func reserveAttempt(id int) (*AccountSecurity, error) {
	if err := ensureSecurityRow(id); err != nil {
		return nil, err
	}
	now := time.Now().Unix()
	cutoff := now - int64(ProofLifetime.Seconds())
	result := DB.Model(&AccountSecurity{}).Where("user_id = ? AND (attempts < 6 OR window_start <= ?)", id, cutoff).
		Updates(map[string]any{
			"attempts":     gorm.Expr("CASE WHEN window_start <= ? THEN 1 ELSE attempts + 1 END", cutoff),
			"window_start": gorm.Expr("CASE WHEN window_start <= ? THEN ? ELSE window_start END", cutoff, now),
		})
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected != 1 {
		return nil, ErrTooManyAttempts
	}
	return SecurityState(id)
}

func (state *AccountSecurity) Enabled() bool {
	return state.EncryptedSeed != ""
}

func (state *AccountSecurity) GrantSubject(subject string) string {
	if !state.Enabled() || subject == "" {
		return ""
	}
	return subject + ":" + securityDigest(state.EncryptedSeed)
}

func (state *AccountSecurity) enrollmentSubject(subject, sealed string) string {
	return subject + ":" + securityDigest(state.EncryptedSeed) + ":" + securityDigest(sealed)
}

type MFAIdentity struct {
	Password      string `json:"password"`
	LoginProof    string `json:"login_proof"`
	Recovery      string `json:"recovery_code"`
	RecoveryProof string `json:"-"`
	Replace       bool   `json:"replace"`
}

func (identity MFAIdentity) confirm(user *User) (*AccountSecurity, error) {
	state, err := reserveAttempt(user.Id)
	if err != nil {
		return nil, err
	}
	if user.Password != "" {
		if !common.ValidatePasswordAndHash(identity.Password, user.Password) {
			return nil, ErrSecurityCheck
		}
	} else if ProofExpiry("oauth-login", user.CredentialTag(), identity.LoginProof) == 0 {
		return nil, ErrSecurityCheck
	}
	return state, nil
}

func newRecoveryCodes() ([]string, string, error) {
	codes := make([]string, 4)
	hashes := make([]string, len(codes))
	for index := range codes {
		code, err := newSecurityCode()
		if err != nil {
			return nil, "", err
		}
		codes[index] = code
		hashes[index] = securityDigest(code)
	}
	return codes, strings.Join(hashes, ","), nil
}

func (state *AccountSecurity) RecoveryCount() int {
	if state.RecoveryDigest == "" || !state.Enabled() {
		return 0
	}
	return strings.Count(state.RecoveryDigest, ",") + 1
}

func (state *AccountSecurity) matchesRecoveryCode(code string) bool {
	if len(code) != 32 {
		return false
	}
	candidate := []byte(securityDigest(code))
	match := 0
	for _, digest := range strings.Split(state.RecoveryDigest, ",") {
		match |= subtle.ConstantTimeCompare([]byte(digest), candidate)
	}
	return match == 1
}

func (state *AccountSecurity) updateEnrollment(values map[string]any) error {
	result := DB.Model(&AccountSecurity{}).
		Where("user_id = ? AND encrypted_seed = ? AND recovery_digest = ?", state.UserID, state.EncryptedSeed, state.RecoveryDigest).
		Updates(values)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrSecurityCheck
	}
	return nil
}

func RotateRecoveryCodes(user *User, subject, grant string, identity MFAIdentity) ([]string, error) {
	state, err := identity.confirm(user)
	if err != nil {
		return nil, err
	}
	if ProofExpiry("step-up", state.GrantSubject(subject), grant) == 0 {
		return nil, ErrSecurityCheck
	}
	codes, digest, err := newRecoveryCodes()
	if err != nil {
		return nil, err
	}
	if err = state.updateEnrollment(map[string]any{"recovery_digest": digest, "pending_digest": "", "attempts": 0}); err != nil {
		return nil, err
	}
	return codes, nil
}

func StartEnrollment(user *User, subject, grant string, identity MFAIdentity, seed string) (string, string, error) {
	state, err := identity.confirm(user)
	if err != nil {
		return "", "", err
	}
	if state.Enabled() {
		authorized := identity.Replace && ProofExpiry("step-up", state.GrantSubject(subject), grant) != 0
		if !authorized && !state.matchesRecoveryCode(identity.Recovery) && state.RecoveryExpiry(user, identity.RecoveryProof) == 0 {
			return "", "", ErrSecurityCheck
		}
	} else if identity.Replace || identity.Recovery != "" {
		return "", "", ErrSecurityCheck
	}
	sealed, err := sealSeed(user.Id, seed)
	if err != nil {
		return "", "", err
	}
	ticket, err := SignSecurityProof("enroll", state.enrollmentSubject(subject, sealed))
	if err != nil {
		return "", "", err
	}
	if err = state.updateEnrollment(map[string]any{"pending_digest": securityDigest(sealed)}); err != nil {
		return "", "", err
	}
	return sealed, ticket, nil
}

func matchCounter(seed, code string, last int64) (int64, error) {
	if len(code) != 6 {
		return 0, ErrSecurityCheck
	}
	current := time.Now().Unix() / 30
	for _, counter := range []int64{current, current - 1, current + 1} {
		if hotp.Validate(code, uint64(counter), seed) {
			if counter <= last {
				return 0, ErrSecurityCheck
			}
			return counter, nil
		}
	}
	return 0, ErrSecurityCheck
}

type MFAVerification struct {
	RecoveryCode   string   `json:"recovery_code,omitempty"`
	RecoveryCodes  []string `json:"recovery_codes,omitempty"`
	Reauthenticate bool     `json:"reauthenticate"`
	Grant          string   `json:"grant,omitempty"`
	ExpiresAt      int64    `json:"expires_at,omitempty"`
}

func VerifyMFA(user *User, subject, code, sealed, ticket string) (*MFAVerification, error) {
	state, err := reserveAttempt(user.Id)
	if err != nil {
		return nil, err
	}
	enrolling := sealed != "" || ticket != ""
	if enrolling {
		if state.PendingDigest != securityDigest(sealed) || ProofExpiry("enroll", state.enrollmentSubject(subject, sealed), ticket) == 0 {
			return nil, ErrSecurityCheck
		}
	} else {
		sealed = state.EncryptedSeed
	}
	seed, err := openSeed(user.Id, sealed)
	if err != nil {
		return nil, ErrSecurityCheck
	}
	previousCounter := state.LastCounter
	if enrolling {
		previousCounter = 0
	}
	counter, err := matchCounter(seed, code, previousCounter)
	if err != nil {
		return nil, err
	}
	replacing := enrolling && state.Enabled()
	verification := &MFAVerification{Reauthenticate: replacing}
	updates := map[string]any{"last_counter": counter, "attempts": 0}
	if enrolling {
		codes, digest, err := newRecoveryCodes()
		if err != nil {
			return nil, err
		}
		verification.RecoveryCode = codes[0]
		verification.RecoveryCodes = codes
		updates["encrypted_seed"] = sealed
		updates["recovery_digest"] = digest
		updates["pending_digest"] = ""
		updates["reset_digest"] = ""
		updates["reset_sent_at"] = 0
		updates["login_digest"] = ""
		updates["login_expires_at"] = 0
	}
	if !replacing {
		active := AccountSecurity{EncryptedSeed: sealed}
		bound := active.GrantSubject(subject)
		verification.Grant, err = SignSecurityProof("step-up", bound)
		if err != nil {
			return nil, err
		}
		verification.ExpiresAt = ProofExpiry("step-up", bound, verification.Grant)
	}
	err = DB.Transaction(func(tx *gorm.DB) error {
		query := tx.Model(&AccountSecurity{}).Where("user_id = ? AND encrypted_seed = ?", user.Id, state.EncryptedSeed)
		if enrolling {
			query = query.Where("pending_digest = ?", state.PendingDigest)
		} else {
			query = query.Where("last_counter < ?", counter)
		}
		result := query.Updates(updates)
		if result.Error != nil || result.RowsAffected != 1 {
			return ErrSecurityCheck
		}
		var current User
		if err := forUpdate(tx).First(&current, user.Id).Error; err != nil || current.CredentialTag() != user.CredentialTag() || current.Status != common.UserStatusEnabled || current.Role != user.Role {
			return ErrSecurityCheck
		}
		if replacing {
			return tx.Model(&current).Update("access_token", helper.GetUUID()).Error
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return verification, nil
}

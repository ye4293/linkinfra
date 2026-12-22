package model

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/config"
	"github.com/songquanpeng/one-api/common/helper"
	"github.com/songquanpeng/one-api/common/logger"
)

// 找回密码的链接令牌。
//
// 原流程是未登录的 GET /api/reset_password?email= 直接把密码改成随机值并发到邮箱：
// 知道邮箱就能让对方登不上（可以反复触发），新密码还以明文出现在邮件里。
// 现在只发一封带链接的邮件，用户点开链接、自己设置新密码之后才改。
//
// 令牌不落库：验证码存放在进程内存里，多实例下发信和点链接可能落在不同实例。
// 改为 HMAC(用户 id | 过期时间 | 邮箱 | 当前密码哈希)：任何实例都能验证；
// 密码一改，哈希变了，令牌随之失效，所以一条链接只能用一次。

// PasswordResetTokenTTL 链接的有效期。
const PasswordResetTokenTTL = 30 * time.Minute

// ErrPasswordResetLinkInvalid 链接不对、过期、已经用过，或者账号已不可用。
var ErrPasswordResetLinkInvalid = errors.New("the reset link is invalid or has expired")

// passwordResetAccount 是签发和验证令牌用到的列。
type passwordResetAccount struct {
	Id       int
	Email    string
	Password string
	Status   int
	ParentId int
}

func passwordResetKey() []byte {
	mac := hmac.New(sha256.New, []byte(config.SessionSecret))
	mac.Write([]byte("password-reset-v1"))
	return mac.Sum(nil)
}

func passwordResetSignature(account *passwordResetAccount, expires int64) string {
	mac := hmac.New(sha256.New, passwordResetKey())
	_, _ = fmt.Fprintf(mac, "%d|%d|%s|%s", account.Id, expires, strings.ToLower(account.Email), account.Password)
	return hex.EncodeToString(mac.Sum(nil))
}

func loadPasswordResetAccount(id int) (*passwordResetAccount, error) {
	var account passwordResetAccount
	err := DB.Model(&User{}).Select("id", "email", "password", "status", "parent_id").
		Where("id = ?", id).Take(&account).Error
	if err != nil {
		return nil, err
	}
	return &account, nil
}

// PasswordResetLinkForEmail 为这个邮箱对应的账号生成找回密码链接（链接指向 baseURL 下的确认页）。
// 邮箱没有对应账号、对应多个账号、账号不可用时返回空串，调用方对外的响应不能因此不同。
func PasswordResetLinkForEmail(email string, baseURL string, now time.Time) (string, error) {
	var ids []int
	if err := DB.Model(&User{}).Where("email = ?", email).Pluck("id", &ids).Error; err != nil {
		return "", err
	}
	if len(ids) != 1 {
		if len(ids) > 1 {
			// 同一邮箱多个账号：不知道要重置哪一个，交给客服处理（原实现同样拒绝）。
			logger.SysError(fmt.Sprintf("password reset skipped: %d accounts share one email", len(ids)))
		}
		return "", nil
	}
	account, err := loadPasswordResetAccount(ids[0])
	if err != nil {
		return "", err
	}
	if usable, err := IsAccountUsable(&User{Id: account.Id, Status: account.Status, ParentId: account.ParentId}); err != nil || !usable {
		return "", err
	}
	expires := now.Add(PasswordResetTokenTTL).Unix()
	q := url.Values{}
	q.Set("uid", strconv.Itoa(account.Id))
	q.Set("exp", strconv.FormatInt(expires, 10))
	q.Set("sig", passwordResetSignature(account, expires))
	return strings.TrimRight(baseURL, "/") + "/api/user/reset/confirm?" + q.Encode(), nil
}

// verifyPasswordReset 校验链接参数，返回对应的账号。
func verifyPasswordReset(uid string, exp string, sig string, now time.Time) (*passwordResetAccount, error) {
	id, err := strconv.Atoi(uid)
	if err != nil || id <= 0 {
		return nil, ErrPasswordResetLinkInvalid
	}
	expires, err := strconv.ParseInt(exp, 10, 64)
	if err != nil || now.Unix() >= expires || expires > now.Add(PasswordResetTokenTTL).Unix() {
		return nil, ErrPasswordResetLinkInvalid
	}
	account, err := loadPasswordResetAccount(id)
	if err != nil {
		return nil, ErrPasswordResetLinkInvalid
	}
	if !hmac.Equal([]byte(sig), []byte(passwordResetSignature(account, expires))) {
		return nil, ErrPasswordResetLinkInvalid
	}
	usable, err := IsAccountUsable(&User{Id: account.Id, Status: account.Status, ParentId: account.ParentId})
	if err != nil {
		return nil, err
	}
	if !usable {
		return nil, ErrPasswordResetLinkInvalid
	}
	return account, nil
}

// CheckPasswordResetLink 只校验链接（确认页展示表单前用），不修改任何数据。
func CheckPasswordResetLink(uid string, exp string, sig string, now time.Time) error {
	_, err := verifyPasswordReset(uid, exp, sig, now)
	return err
}

// ResetPasswordWithLink 校验链接并把密码改成 newPassword，同时换掉 access token，
// 之前用旧凭据登录的地方全部失效。
//
// 写库以读到的旧密码哈希为条件：同一条链接并发提交两次，只有一次成功。
func ResetPasswordWithLink(uid string, exp string, sig string, newPassword string, now time.Time) (int, error) {
	account, err := verifyPasswordReset(uid, exp, sig, now)
	if err != nil {
		return 0, err
	}
	hashed, err := common.Password2Hash(newPassword)
	if err != nil {
		return 0, err
	}
	result := DB.Model(&User{}).Where("id = ? AND password = ?", account.Id, account.Password).
		Updates(map[string]interface{}{"password": hashed, "access_token": helper.GetUUID()})
	if result.Error != nil {
		return 0, result.Error
	}
	if result.RowsAffected != 1 {
		return 0, ErrPasswordResetLinkInvalid
	}
	// access token 的校验每次读库，没有缓存要清。
	return account.Id, nil
}

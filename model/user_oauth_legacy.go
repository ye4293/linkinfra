package model

import (
	"errors"
	"fmt"
	"strings"
)

// 这个文件处理 2026-11-29 之前通过 OAuth 建的账号。
//
// 那段时间前端把 next-auth 的 user.id 当成 provider 的账号 ID 发给后端，
// 而 user.id 是每次登录新生成的随机 UUID（@auth/core 的
// lib/actions/callback/oauth/callback.js：id: crypto.randomUUID()）。
// 所以这些账号的 github_id / google_id 里存的是一个再也不会出现的随机值，
// 真实的账号 ID 从来没有到过后端。
//
// 下面的函数用来识别这样的旧值，并在本人带着真实账号 ID 登录时把它换掉。
// 什么时候可以换由 controller/oauth_login.go 决定。

// ProviderIdColumn 是 users 表里存 OAuth provider 账号 ID 的列。
//
// 列名要拼进 SQL，所以用具名类型并只接受下面两个值，不接受任意字符串。
type ProviderIdColumn string

const (
	ProviderIdColumnGitHub ProviderIdColumn = "github_id"
	ProviderIdColumnGoogle ProviderIdColumn = "google_id"
)

func (column ProviderIdColumn) validate() error {
	switch column {
	case ProviderIdColumnGitHub, ProviderIdColumnGoogle:
		return nil
	}
	return fmt.Errorf("unsupported provider id column %q", string(column))
}

// ValueOf 返回 user 在这一列上的值。
func (column ProviderIdColumn) ValueOf(user *User) string {
	if user == nil {
		return ""
	}
	switch column {
	case ProviderIdColumnGitHub:
		return user.GitHubId
	case ProviderIdColumnGoogle:
		return user.GoogleId
	}
	return ""
}

// IsNextAuthGeneratedId 判断一个值是不是 UUID 的标准写法
// （xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx，十六进制，不分大小写）。
//
// 谷歌的 sub 和 GitHub 的账号 ID 都是纯数字，不会是这个形状；是这个形状的
// 只能是 next-auth 生成的 user.id。它有两个用途：拒绝把这种值当账号 ID 的
// 登录请求，以及识别库里存着这种值的旧账号。
//
// 故意不用 uuid.Parse：它还接受不带连字符、带花括号、带 urn:uuid: 前缀的
// 写法，而 next-auth 只会产生标准写法，判断越窄越不容易误伤真实的账号 ID。
func IsNextAuthGeneratedId(id string) bool {
	if len(id) != 36 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
			if !isHex {
				return false
			}
		}
	}
	return true
}

// FindLegacyOAuthUsersByEmail 返回邮箱与 email 相同（不分大小写）、并且
// column 这一列存着 next-auth 随机值的账号，按 id 升序。
//
// 不按状态过滤：封禁和已删除的账号也要返回，调用方据此拒绝登录，
// 而不是当成没有账号去另建一个。
//
// email 为空时一律返回空：这段时间多建出来的账号都没有邮箱，
// 空邮箱不能算作邮箱相同。
func FindLegacyOAuthUsersByEmail(column ProviderIdColumn, email string) ([]*User, error) {
	if err := column.validate(); err != nil {
		return nil, err
	}
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" {
		return nil, nil
	}

	var rows []*User
	err := DB.Where("LOWER(email) = ? AND "+string(column)+" <> ''", email).
		Order("id").
		Find(&rows).Error
	if err != nil {
		return nil, err
	}

	// 是不是旧值在这里判断而不是写进 SQL：三种数据库的正则写法各不相同，
	// 而同一个邮箱下的行数很少。
	legacy := make([]*User, 0, len(rows))
	for _, user := range rows {
		if IsNextAuthGeneratedId(column.ValueOf(user)) {
			legacy = append(legacy, user)
		}
	}
	return legacy, nil
}

// ReplaceLegacyProviderId 把用户 userId 在 column 这一列上的旧值 legacyId
// 换成 provider 的真实账号 ID providerId。
//
// 返回 true 表示这次调用完成了替换。返回 false（且没有 error）表示这一列
// 现在已经不是 legacyId，通常是同一个人的另一个并发请求先换过了；
// 调用方按 providerId 重查即可。
//
// 这个函数只会把随机值换成真实 ID，其余情况一律拒绝，包括调用方传错了
// 账号的情况：
//   - legacyId 必须是 next-auth 的随机值，真实的账号 ID 不会被它覆盖
//   - providerId 不能是随机值，不然只是把一个无意义的值换成另一个
//   - 更新带着 column = legacyId 的条件，读出候选账号之后这一列如果被
//     改过，更新影响 0 行
func ReplaceLegacyProviderId(userId int, column ProviderIdColumn, legacyId string, providerId string) (bool, error) {
	if err := column.validate(); err != nil {
		return false, err
	}
	if userId == 0 {
		return false, errors.New("user id is required")
	}
	if !IsNextAuthGeneratedId(legacyId) {
		return false, errors.New("refusing to replace a provider id that is not a NextAuth-generated value")
	}
	if providerId == "" || IsNextAuthGeneratedId(providerId) {
		return false, errors.New("refusing to store a provider id that is empty or a NextAuth-generated value")
	}

	result := DB.Model(&User{}).
		Where("id = ? AND "+string(column)+" = ?", userId, legacyId).
		Update(string(column), providerId)
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected == 1, nil
}

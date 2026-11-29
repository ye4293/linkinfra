package controller

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/config"
	"github.com/songquanpeng/one-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// 这个文件里的测试都按前端的真实传参发请求：next-auth 的 user.id 是每次登录
// 新生成的随机 UUID，provider 的账号 ID 在 account.providerAccountId 里。
//
// 2026-11-29 的线上问题（同一个谷歌账号每登录一次就多一个新账号）之所以漏到
// 线上，就是因为原有测试用同一个固定 id 登录两次，没有模拟出 id 会变这件事。

// 真实的 provider 账号 ID 的样子：谷歌的 sub 是约 21 位的数字，GitHub 是数字 ID。
const (
	testGoogleSub = "112233445566778899001"
	testGitHubId  = "583231"
)

// nextAuthUserId 模拟 next-auth 给 user.id 的值（crypto.randomUUID()）。
func nextAuthUserId() string {
	return uuid.NewString()
}

type oauthTestProvider struct {
	name string
	path string
	// accountId 是这个 provider 的一个真实账号 ID
	accountId string
	// otherAccountId 是同一个 provider 的另一个真实账号 ID
	otherAccountId string
	stored         func(u model.User) string
	bind           func(u *model.User, providerId string)
}

var oauthTestProviders = []oauthTestProvider{
	{
		name:           "google",
		path:           "/api/google/login",
		accountId:      testGoogleSub,
		otherAccountId: "998877665544332211009",
		stored:         func(u model.User) string { return u.GoogleId },
		bind:           func(u *model.User, providerId string) { u.GoogleId = providerId },
	},
	{
		name:           "github",
		path:           "/api/github/login",
		accountId:      testGitHubId,
		otherAccountId: "424242",
		stored:         func(u model.User) string { return u.GitHubId },
		bind:           func(u *model.User, providerId string) { u.GitHubId = providerId },
	},
}

func marshalOAuthBody(t *testing.T, fields map[string]interface{}) string {
	t.Helper()
	raw, err := json.Marshal(fields)
	if err != nil {
		t.Fatalf("marshal request body failed: %v", err)
	}
	return string(raw)
}

// frontendLoginBody 是修复后的前端发的请求体：id 仍是随机 UUID（旧后端只认它），
// provider 的账号 ID 和邮箱是否已验证放在新字段里。
func frontendLoginBody(t *testing.T, providerAccountId, name, email string, emailVerified bool) string {
	t.Helper()
	return marshalOAuthBody(t, map[string]interface{}{
		"id":                  nextAuthUserId(),
		"provider_account_id": providerAccountId,
		"email_verified":      emailVerified,
		"name":                name,
		"email":               email,
		"image":               "https://example.com/avatar.png",
	})
}

// frontendLoginBodyWithoutEmailVerified 带账号 ID 但不带 email_verified。
func frontendLoginBodyWithoutEmailVerified(t *testing.T, providerAccountId, name, email string) string {
	t.Helper()
	return marshalOAuthBody(t, map[string]interface{}{
		"id":                  nextAuthUserId(),
		"provider_account_id": providerAccountId,
		"name":                name,
		"email":               email,
	})
}

// legacyFrontendLoginBody 是修复前的前端发的请求体：把 next-auth 的 user 对象原样发出。
func legacyFrontendLoginBody(t *testing.T, name, email string) string {
	t.Helper()
	return marshalOAuthBody(t, map[string]interface{}{
		"id":    nextAuthUserId(),
		"name":  name,
		"email": email,
		"image": "https://example.com/avatar.png",
	})
}

// seedOAuthTestUser 建一个用户。aff_code 和 access_token 上有唯一索引，没给时自动生成。
func seedOAuthTestUser(t *testing.T, db *gorm.DB, user model.User) model.User {
	t.Helper()
	if user.AffCode == "" {
		user.AffCode = strings.ToUpper(uuid.NewString()[:8])
	}
	if user.AccessToken == "" {
		user.AccessToken = strings.ReplaceAll(uuid.NewString(), "-", "")
	}
	if user.Status == 0 {
		user.Status = common.UserStatusEnabled
	}
	if err := db.Create(&user).Error; err != nil {
		t.Fatalf("seed user %q failed: %v", user.Username, err)
	}
	return user
}

// seedLegacyOAuthUser 建一个修复前通过 OAuth 注册的账号：provider 的 ID 列里
// 存的是当时 next-auth 的随机 user.id。
func seedLegacyOAuthUser(t *testing.T, db *gorm.DB, p oauthTestProvider, user model.User) model.User {
	t.Helper()
	p.bind(&user, nextAuthUserId())
	return seedOAuthTestUser(t, db, user)
}

func reloadOAuthTestUser(t *testing.T, db *gorm.DB, id int) model.User {
	t.Helper()
	var user model.User
	if err := db.First(&user, id).Error; err != nil {
		t.Fatalf("reload user %d failed: %v", id, err)
	}
	return user
}

func countSystemLogs(t *testing.T, db *gorm.DB, userId int) int64 {
	t.Helper()
	var n int64
	if err := db.Model(&model.Log{}).
		Where("user_id = ? AND type = ?", userId, model.LogTypeSystem).
		Count(&n).Error; err != nil {
		t.Fatalf("count system logs failed: %v", err)
	}
	return n
}

// TestOAuthLoginIdentifiesUserByProviderAccountId 是 2026-11-29 线上问题的回归测试。
//
// 同一个人登录三次：next-auth 的 user.id 每次都不同，provider 的账号 ID 不变。
// 修复前后端按 id 认人，三次登录建出三个账号，后两个没有邮箱（邮箱已属于第一个）。
func TestOAuthLoginIdentifiesUserByProviderAccountId(t *testing.T) {
	for _, p := range oauthTestProviders {
		t.Run(p.name, func(t *testing.T) {
			db := setupTestDB(t)
			withOAuthConfig(t, true)
			config.QuotaForNewUser = 5000
			r := newOAuthTestRouter()

			var ids []int
			for i := 0; i < 3; i++ {
				resp := postOAuth(t, r, p.path,
					frontendLoginBody(t, p.accountId, "Returning User", "returning.user@example.com", true))
				if !resp.Success {
					t.Fatalf("第 %d 次登录失败: %s", i+1, resp.Message)
				}
				ids = append(ids, resp.Data.Id)

				// 每次登录后都核对库里的值。只在最后核对的话，注册时写错的值
				// 会被后面的旧账号认领换成对的，看不出来。
				if got := reloadOAuthTestUser(t, db, resp.Data.Id); p.stored(got) != p.accountId {
					t.Errorf("第 %d 次登录后库里存的 provider id = %q, want %q（应是 provider 的账号 ID，不是 next-auth 的 user.id）",
						i+1, p.stored(got), p.accountId)
				}
			}

			if n := countUsers(t, db); n != 1 {
				t.Errorf("同一个账号登录三次后用户数 = %d, want 1", n)
			}
			if ids[0] != ids[1] || ids[1] != ids[2] {
				t.Errorf("三次登录进了不同的账号: %v", ids)
			}

			got := reloadOAuthTestUser(t, db, ids[0])
			if got.Email != "returning.user@example.com" {
				t.Errorf("email = %q, want returning.user@example.com", got.Email)
			}
			if n := countSystemLogs(t, db, ids[0]); n != 1 {
				t.Errorf("系统日志数 = %d, want 1（只有注册赠额那一条；多出来说明新注册的账号又走了一次旧账号认领）", n)
			}

			var total int64
			if err := db.Model(&model.User{}).Select("COALESCE(SUM(quota),0)").Scan(&total).Error; err != nil {
				t.Fatalf("sum quota failed: %v", err)
			}
			if total != 5000 {
				t.Errorf("发放的总额度 = %d, want 5000（一个人只该拿一份注册赠额）", total)
			}
		})
	}
}

// TestOAuthLoginRejectsNextAuthGeneratedUserId UUID 形状的值不可能是谷歌或 GitHub
// 的账号 ID，只能是 next-auth 的 user.id。接受它就会回到每次登录建一个新号，
// 所以必须拒绝并且不建号。
func TestOAuthLoginRejectsNextAuthGeneratedUserId(t *testing.T) {
	bodies := map[string]func(t *testing.T) string{
		"修复前的前端，只有随机 id": func(t *testing.T) string {
			return legacyFrontendLoginBody(t, "Someone", "someone@example.com")
		},
		"provider_account_id 是随机 UUID": func(t *testing.T) string {
			return frontendLoginBody(t, nextAuthUserId(), "Someone", "someone@example.com", true)
		},
		"大写的 UUID": func(t *testing.T) string {
			return frontendLoginBody(t, strings.ToUpper(nextAuthUserId()), "Someone", "someone@example.com", true)
		},
		"前后带空白的 UUID": func(t *testing.T) string {
			return frontendLoginBody(t, "  "+nextAuthUserId()+" ", "Someone", "someone@example.com", true)
		},
	}

	for _, p := range oauthTestProviders {
		for name, body := range bodies {
			t.Run(p.name+"/"+name, func(t *testing.T) {
				db := setupTestDB(t)
				withOAuthConfig(t, true)
				r := newOAuthTestRouter()

				resp := postOAuth(t, r, p.path, body(t))
				if resp.Success {
					t.Errorf("把 next-auth 的随机 user.id 当成账号 ID 登录成功了（建出 id=%d）", resp.Data.Id)
				}
				if n := countUsers(t, db); n != 0 {
					t.Errorf("用户数 = %d, want 0（不该用随机 ID 建号）", n)
				}
			})
		}
	}
}

// TestOAuthLoginPrefersProviderAccountIdOverId 两个字段都是真实 ID 的样子时，
// 认人只看 provider_account_id。
func TestOAuthLoginPrefersProviderAccountIdOverId(t *testing.T) {
	for _, p := range oauthTestProviders {
		t.Run(p.name, func(t *testing.T) {
			db := setupTestDB(t)
			withOAuthConfig(t, true)
			r := newOAuthTestRouter()

			mine := model.User{Username: "mine"}
			p.bind(&mine, p.accountId)
			mine = seedOAuthTestUser(t, db, mine)
			other := model.User{Username: "other"}
			p.bind(&other, p.otherAccountId)
			other = seedOAuthTestUser(t, db, other)

			resp := postOAuth(t, r, p.path, marshalOAuthBody(t, map[string]interface{}{
				"id":                  p.otherAccountId,
				"provider_account_id": p.accountId,
				"name":                "Mine",
				"email":               "",
			}))
			if !resp.Success {
				t.Fatalf("登录失败: %s", resp.Message)
			}
			if resp.Data.Id != mine.Id {
				t.Errorf("登录到了 id=%d, want %d（应按 provider_account_id 认人，id=%d 是 id 字段对应的账号）",
					resp.Data.Id, mine.Id, other.Id)
			}
		})
	}
}

// TestOAuthLoginClaimsLegacyAccountByVerifiedEmail 按线上的数据复现并验证认领：
// 一个带邮箱的旧账号（第一次登录建的），加上后来每次登录多出来的没有邮箱的账号。
// 修复后本人带着真实的账号 ID 和已验证的邮箱登录，应当回到带邮箱的那个账号。
func TestOAuthLoginClaimsLegacyAccountByVerifiedEmail(t *testing.T) {
	for _, p := range oauthTestProviders {
		t.Run(p.name, func(t *testing.T) {
			db := setupTestDB(t)
			withOAuthConfig(t, true)
			config.QuotaForNewUser = 5000
			config.QuotaForInviter = 3000
			config.QuotaForInvitee = 1000
			r := newOAuthTestRouter()

			inviter := seedOAuthTestUser(t, db, model.User{Username: "host", AffCode: "HOST"})
			original := seedLegacyOAuthUser(t, db, p, model.User{
				Username:    "gg21",
				DisplayName: "Returning User",
				Email:       "returning.user@example.com",
				Quota:       500000,
			})
			var extras []model.User
			for _, username := range []string{"gg22", "gg23", "gg24"} {
				extras = append(extras, seedLegacyOAuthUser(t, db, p, model.User{
					Username:    username,
					DisplayName: "Returning User",
				}))
			}
			usersBefore := countUsers(t, db)

			path := p.path + "?aff_code=HOST"
			first := postOAuth(t, r, path,
				frontendLoginBody(t, p.accountId, "Returning User", "returning.user@example.com", true))
			if !first.Success {
				t.Fatalf("登录失败: %s", first.Message)
			}
			if first.Data.Id != original.Id {
				t.Errorf("登录到了 id=%d, want 原账号 %d", first.Data.Id, original.Id)
			}
			if first.Data.Username != "gg21" {
				t.Errorf("username = %q, want gg21", first.Data.Username)
			}

			claimed := reloadOAuthTestUser(t, db, original.Id)
			if p.stored(claimed) != p.accountId {
				t.Errorf("原账号的 provider id = %q, want %q（认领后应换成真实的账号 ID）",
					p.stored(claimed), p.accountId)
			}
			if claimed.Quota != 500000 {
				t.Errorf("原账号额度 = %d, want 500000（认领不是注册，不该发赠额）", claimed.Quota)
			}
			if claimed.Username != "gg21" || claimed.Email != "returning.user@example.com" {
				t.Errorf("认领改动了用户名或邮箱: username=%q email=%q", claimed.Username, claimed.Email)
			}
			if got := reloadOAuthTestUser(t, db, inviter.Id); got.Quota != 0 {
				t.Errorf("邀请人额度 = %d, want 0（认领不该发邀请奖励）", got.Quota)
			}
			if n := countUsers(t, db); n != usersBefore {
				t.Errorf("用户数 = %d, want %d（不该新增账号）", n, usersBefore)
			}
			for _, extra := range extras {
				got := reloadOAuthTestUser(t, db, extra.Id)
				if p.stored(got) != p.stored(extra) {
					t.Errorf("没有邮箱的账号 %s 的 provider id 被改成了 %q", extra.Username, p.stored(got))
				}
			}
			if n := countSystemLogs(t, db, original.Id); n != 1 {
				t.Errorf("原账号的系统日志数 = %d, want 1（认领要留一条记录）", n)
			}

			// 再登录一次：已经是普通的按账号 ID 登录，不再认领。
			second := postOAuth(t, r, path,
				frontendLoginBody(t, p.accountId, "Returning User", "returning.user@example.com", true))
			if !second.Success {
				t.Fatalf("第二次登录失败: %s", second.Message)
			}
			if second.Data.Id != original.Id {
				t.Errorf("第二次登录到了 id=%d, want %d", second.Data.Id, original.Id)
			}
			if n := countUsers(t, db); n != usersBefore {
				t.Errorf("第二次登录后用户数 = %d, want %d", n, usersBefore)
			}
			if n := countSystemLogs(t, db, original.Id); n != 1 {
				t.Errorf("第二次登录后系统日志数 = %d, want 1（不该重复认领）", n)
			}
		})
	}
}

// TestOAuthLegacyClaimRequiresVerifiedEmail 认领是按邮箱把登录的人和一个已有
// 账号关联起来，只有 provider 确认这个邮箱属于登录的人时才能做。
//
// 邮箱没有验证时既不能认领，也不能建新号：建了新号，真实的账号 ID 就绑在
// 新号上，原账号再也认不回来。
func TestOAuthLegacyClaimRequiresVerifiedEmail(t *testing.T) {
	bodies := map[string]func(t *testing.T, p oauthTestProvider) string{
		"email_verified 为 false": func(t *testing.T, p oauthTestProvider) string {
			return frontendLoginBody(t, p.accountId, "Returning User", "returning.user@example.com", false)
		},
		"不带 email_verified": func(t *testing.T, p oauthTestProvider) string {
			return frontendLoginBodyWithoutEmailVerified(t, p.accountId, "Returning User", "returning.user@example.com")
		},
	}

	for _, p := range oauthTestProviders {
		for name, body := range bodies {
			t.Run(p.name+"/"+name, func(t *testing.T) {
				db := setupTestDB(t)
				withOAuthConfig(t, true)
				r := newOAuthTestRouter()

				original := seedLegacyOAuthUser(t, db, p, model.User{
					Username: "gg21",
					Email:    "returning.user@example.com",
				})

				resp := postOAuth(t, r, p.path, body(t, p))
				if resp.Success {
					t.Errorf("邮箱没有验证，登录却成功了（进了 id=%d）", resp.Data.Id)
				}
				if n := countUsers(t, db); n != 1 {
					t.Errorf("用户数 = %d, want 1（不该建新号）", n)
				}
				if got := reloadOAuthTestUser(t, db, original.Id); p.stored(got) != p.stored(original) {
					t.Errorf("原账号的 provider id 被改成了 %q", p.stored(got))
				}

				// 邮箱验证通过后再登录，仍然能认回原账号。
				retry := postOAuth(t, r, p.path,
					frontendLoginBody(t, p.accountId, "Returning User", "returning.user@example.com", true))
				if !retry.Success {
					t.Fatalf("邮箱已验证后登录失败: %s", retry.Message)
				}
				if retry.Data.Id != original.Id {
					t.Errorf("邮箱已验证后登录到了 id=%d, want %d", retry.Data.Id, original.Id)
				}
			})
		}
	}
}

// TestOAuthLegacyClaimNeverTakesOverOtherAccounts 认领只针对 ID 列里存着随机 UUID
// 的旧账号。其余账号即使邮箱相同、邮箱已验证，也不能登进去，
// 这是 2026-07-30 关掉的“邮箱相同就能接管账号”。
func TestOAuthLegacyClaimNeverTakesOverOtherAccounts(t *testing.T) {
	for _, p := range oauthTestProviders {
		victims := map[string]func(t *testing.T, db *gorm.DB) model.User{
			"邮箱注册的账号": func(t *testing.T, db *gorm.DB) model.User {
				return seedOAuthTestUser(t, db, model.User{Username: "victim", Email: "shared@example.com"})
			},
			"已经绑定另一个真实账号 ID 的账号": func(t *testing.T, db *gorm.DB) model.User {
				victim := model.User{Username: "victim", Email: "shared@example.com"}
				p.bind(&victim, p.otherAccountId)
				return seedOAuthTestUser(t, db, victim)
			},
		}

		for name, seed := range victims {
			t.Run(p.name+"/"+name, func(t *testing.T) {
				db := setupTestDB(t)
				withOAuthConfig(t, true)
				r := newOAuthTestRouter()
				victim := seed(t, db)

				resp := postOAuth(t, r, p.path,
					frontendLoginBody(t, p.accountId, "Visitor", "shared@example.com", true))
				if !resp.Success {
					t.Fatalf("登录失败: %s", resp.Message)
				}
				if resp.Data.Id == victim.Id {
					t.Error("靠相同的邮箱登进了别人的账号")
				}
				if n := countUsers(t, db); n != 2 {
					t.Errorf("用户数 = %d, want 2（来访者应得到自己的新账号）", n)
				}
				got := reloadOAuthTestUser(t, db, victim.Id)
				if p.stored(got) != p.stored(victim) {
					t.Errorf("受害者账号的 provider id 从 %q 变成了 %q", p.stored(victim), p.stored(got))
				}
			})
		}
	}
}

// TestOAuthLegacyClaimIsPerProvider 谷歌登录只认领谷歌的旧账号，GitHub 同理。
// 只用另一个 provider 登录过的账号不在范围内。
func TestOAuthLegacyClaimIsPerProvider(t *testing.T) {
	for i, p := range oauthTestProviders {
		other := oauthTestProviders[(i+1)%len(oauthTestProviders)]
		t.Run(p.name+" 登录不认领 "+other.name+" 的旧账号", func(t *testing.T) {
			db := setupTestDB(t)
			withOAuthConfig(t, true)
			r := newOAuthTestRouter()

			victim := seedLegacyOAuthUser(t, db, other, model.User{
				Username: "victim",
				Email:    "shared@example.com",
			})

			resp := postOAuth(t, r, p.path,
				frontendLoginBody(t, p.accountId, "Visitor", "shared@example.com", true))
			if !resp.Success {
				t.Fatalf("登录失败: %s", resp.Message)
			}
			if resp.Data.Id == victim.Id {
				t.Errorf("%s 登录认领了只绑过 %s 的账号", p.name, other.name)
			}
			got := reloadOAuthTestUser(t, db, victim.Id)
			if p.stored(got) != "" {
				t.Errorf("账号被绑上了 %s 的 id %q", p.name, p.stored(got))
			}
			if other.stored(got) != other.stored(victim) {
				t.Errorf("账号的 %s id 被改动了", other.name)
			}
		})
	}
}

// TestOAuthLegacyClaimKeepsBanAndDeletion 被封禁或已删除的旧账号不能登录，
// 也不能因为“认领不了”而另建一个新号（那样等于绕过封禁）。
func TestOAuthLegacyClaimKeepsBanAndDeletion(t *testing.T) {
	statuses := map[string]int{
		"封禁":  common.UserStatusDisabled,
		"已删除": common.UserStatusDeleted,
	}
	for _, p := range oauthTestProviders {
		for name, status := range statuses {
			t.Run(p.name+"/"+name, func(t *testing.T) {
				db := setupTestDB(t)
				withOAuthConfig(t, true)
				r := newOAuthTestRouter()

				seedLegacyOAuthUser(t, db, p, model.User{
					Username: "blocked",
					Email:    "blocked@example.com",
					Status:   status,
				})

				for i := 0; i < 2; i++ {
					resp := postOAuth(t, r, p.path,
						frontendLoginBody(t, p.accountId, "Blocked", "blocked@example.com", true))
					if resp.Success {
						t.Errorf("第 %d 次：%s的用户登录成功了（进了 id=%d）", i+1, name, resp.Data.Id)
					}
					if n := countUsers(t, db); n != 1 {
						t.Errorf("第 %d 次：用户数 = %d, want 1（不该另建新号）", i+1, n)
					}
				}
			})
		}
	}
}

// TestOAuthLegacyClaimWorksWhenRegistrationIsClosed 旧账号的主人是老用户，
// 关闭注册不该把他们挡在外面；没有账号的人仍然不能注册。
func TestOAuthLegacyClaimWorksWhenRegistrationIsClosed(t *testing.T) {
	for _, p := range oauthTestProviders {
		t.Run(p.name, func(t *testing.T) {
			db := setupTestDB(t)
			withOAuthConfig(t, false) // RegisterEnabled = false
			r := newOAuthTestRouter()

			original := seedLegacyOAuthUser(t, db, p, model.User{
				Username: "gg21",
				Email:    "returning.user@example.com",
			})

			resp := postOAuth(t, r, p.path,
				frontendLoginBody(t, p.accountId, "Returning User", "returning.user@example.com", true))
			if !resp.Success {
				t.Fatalf("老用户在注册关闭时登录失败: %s", resp.Message)
			}
			if resp.Data.Id != original.Id {
				t.Errorf("登录到了 id=%d, want %d", resp.Data.Id, original.Id)
			}

			stranger := postOAuth(t, r, p.path,
				frontendLoginBody(t, p.otherAccountId, "Stranger", "stranger@example.com", true))
			if stranger.Success {
				t.Error("注册已关闭，没有账号的人却登录成功了")
			}
			if n := countUsers(t, db); n != 1 {
				t.Errorf("用户数 = %d, want 1", n)
			}
		})
	}
}

// TestOAuthLegacyClaimRefusesAmbiguousMatch 同一个邮箱下有不止一个旧账号时
// 无法判断该回到哪一个：不挑，也不建新号，留给管理员处理。
func TestOAuthLegacyClaimRefusesAmbiguousMatch(t *testing.T) {
	for _, p := range oauthTestProviders {
		t.Run(p.name, func(t *testing.T) {
			db := setupTestDB(t)
			withOAuthConfig(t, true)
			r := newOAuthTestRouter()

			first := seedLegacyOAuthUser(t, db, p, model.User{Username: "dup1", Email: "dup@example.com"})
			second := seedLegacyOAuthUser(t, db, p, model.User{Username: "dup2", Email: "dup@example.com"})

			resp := postOAuth(t, r, p.path,
				frontendLoginBody(t, p.accountId, "Dup", "dup@example.com", true))
			if resp.Success {
				t.Errorf("有两个候选账号时登录成功了（进了 id=%d）", resp.Data.Id)
			}
			if n := countUsers(t, db); n != 2 {
				t.Errorf("用户数 = %d, want 2（不该建新号）", n)
			}
			for _, seeded := range []model.User{first, second} {
				if got := reloadOAuthTestUser(t, db, seeded.Id); p.stored(got) != p.stored(seeded) {
					t.Errorf("账号 %s 的 provider id 被改成了 %q", seeded.Username, p.stored(got))
				}
			}
		})
	}
}

// TestOAuthLegacyClaimMatchesEmailCaseInsensitively next-auth 把邮箱转成小写，
// 库里的邮箱可能是用户自己绑定时输入的大小写。
func TestOAuthLegacyClaimMatchesEmailCaseInsensitively(t *testing.T) {
	for _, p := range oauthTestProviders {
		t.Run(p.name, func(t *testing.T) {
			db := setupTestDB(t)
			withOAuthConfig(t, true)
			r := newOAuthTestRouter()

			original := seedLegacyOAuthUser(t, db, p, model.User{
				Username: "gg21",
				Email:    "Returning.User@Example.COM",
			})

			resp := postOAuth(t, r, p.path,
				frontendLoginBody(t, p.accountId, "Returning User", " returning.user@example.com ", true))
			if !resp.Success {
				t.Fatalf("登录失败: %s", resp.Message)
			}
			if resp.Data.Id != original.Id {
				t.Errorf("登录到了 id=%d, want %d", resp.Data.Id, original.Id)
			}
			if n := countUsers(t, db); n != 1 {
				t.Errorf("用户数 = %d, want 1", n)
			}
		})
	}
}

// TestOAuthLegacyClaimNeverMatchesEmptyEmail 多出来的账号都没有邮箱。
// 登录请求没有邮箱时，空邮箱不能算“邮箱相同”，否则会认领到别人多出来的账号上。
func TestOAuthLegacyClaimNeverMatchesEmptyEmail(t *testing.T) {
	for _, p := range oauthTestProviders {
		for name, email := range map[string]string{"空串": "", "只有空白": "   "} {
			t.Run(p.name+"/"+name, func(t *testing.T) {
				db := setupTestDB(t)
				withOAuthConfig(t, true)
				r := newOAuthTestRouter()

				extra := seedLegacyOAuthUser(t, db, p, model.User{Username: "gg22"})

				resp := postOAuth(t, r, p.path, frontendLoginBody(t, p.accountId, "No Email", email, true))
				if !resp.Success {
					t.Fatalf("登录失败: %s", resp.Message)
				}
				if resp.Data.Id == extra.Id {
					t.Error("没有邮箱的登录认领了一个没有邮箱的旧账号")
				}
				if got := reloadOAuthTestUser(t, db, extra.Id); p.stored(got) != p.stored(extra) {
					t.Errorf("没有邮箱的旧账号的 provider id 被改成了 %q", p.stored(got))
				}
				if n := countUsers(t, db); n != 2 {
					t.Errorf("用户数 = %d, want 2", n)
				}
			})
		}
	}
}

// TestOAuthLegacyClaimLosesRaceToAnotherRequest 同一个人的两个登录请求同时到达，
// 都查到了同一个候选账号。后执行更新的那个影响 0 行，应当改为登进已经认领好的
// 账号，而不是报错或另建新号。
//
// 用 GORM 的回调在本次请求的更新执行之前，先替另一个请求完成认领，
// 这样两个请求的先后是确定的。
func TestOAuthLegacyClaimLosesRaceToAnotherRequest(t *testing.T) {
	for _, p := range oauthTestProviders {
		t.Run(p.name, func(t *testing.T) {
			db := setupTestDB(t)
			withOAuthConfig(t, true)
			r := newOAuthTestRouter()

			original := seedLegacyOAuthUser(t, db, p, model.User{
				Username: "gg21",
				Email:    "returning.user@example.com",
			})

			column := map[string]string{"google": "google_id", "github": "github_id"}[p.name]
			stolen := false
			callbackName := "test:claim_by_another_request"
			err := db.Callback().Update().Before("gorm:begin_transaction").Register(callbackName, func(tx *gorm.DB) {
				if stolen || tx.Statement.Table != "users" {
					return
				}
				stolen = true
				other := tx.Session(&gorm.Session{NewDB: true})
				if err := other.Exec("UPDATE users SET "+column+" = ? WHERE id = ?", p.accountId, original.Id).Error; err != nil {
					t.Errorf("模拟另一个请求的认领失败: %v", err)
				}
			})
			if err != nil {
				t.Fatalf("register callback failed: %v", err)
			}

			resp := postOAuth(t, r, p.path,
				frontendLoginBody(t, p.accountId, "Returning User", "returning.user@example.com", true))
			if !stolen {
				t.Fatal("回调没有触发，没有模拟出并发")
			}
			if !resp.Success {
				t.Fatalf("另一个请求先认领后，本次登录失败: %s", resp.Message)
			}
			if resp.Data.Id != original.Id {
				t.Errorf("登录到了 id=%d, want %d", resp.Data.Id, original.Id)
			}
			if n := countUsers(t, db); n != 1 {
				t.Errorf("用户数 = %d, want 1", n)
			}
			if got := reloadOAuthTestUser(t, db, original.Id); p.stored(got) != p.accountId {
				t.Errorf("provider id = %q, want %q", p.stored(got), p.accountId)
			}
			if n := countSystemLogs(t, db, original.Id); n != 0 {
				t.Errorf("系统日志数 = %d, want 0（本次请求没有完成认领，不该记认领日志）", n)
			}
		})
	}
}

// TestOAuthLegacyClaimSeesAnotherRequestFinishFirst 是上面那种并发的另一个时序：
// 本次请求按账号 ID 没查到用户，随后另一个请求完成了认领，本次请求再找候选
// 账号时已经找不到（那一列不再是旧值）。这时不能当成新用户去注册。
//
// 这个时序是 TestOAuthLegacyClaimConcurrentLogins 最初跑出来的：没有唯一索引
// 兜底时，多出来一个绑着同一个账号 ID 的新号。
func TestOAuthLegacyClaimSeesAnotherRequestFinishFirst(t *testing.T) {
	for _, p := range oauthTestProviders {
		t.Run(p.name, func(t *testing.T) {
			db := setupTestDB(t)
			withOAuthConfig(t, true)
			config.QuotaForNewUser = 5000
			r := newOAuthTestRouter()

			original := seedLegacyOAuthUser(t, db, p, model.User{
				Username: "gg21",
				Email:    "returning.user@example.com",
			})

			column := map[string]string{"google": "google_id", "github": "github_id"}[p.name]
			stolen := false
			err := db.Callback().Query().Before("gorm:query").Register("test:claim_before_candidate_search", func(tx *gorm.DB) {
				if stolen || tx.Statement.Table != "users" || !whereClauseContains(tx, "LOWER(email)") {
					return
				}
				stolen = true
				other := tx.Session(&gorm.Session{NewDB: true})
				if err := other.Exec("UPDATE users SET "+column+" = ? WHERE id = ?", p.accountId, original.Id).Error; err != nil {
					t.Errorf("模拟另一个请求的认领失败: %v", err)
				}
			})
			if err != nil {
				t.Fatalf("register callback failed: %v", err)
			}

			resp := postOAuth(t, r, p.path,
				frontendLoginBody(t, p.accountId, "Returning User", "returning.user@example.com", true))
			if !stolen {
				t.Fatal("回调没有触发，没有模拟出并发")
			}
			if !resp.Success {
				t.Fatalf("另一个请求先认领后，本次登录失败: %s", resp.Message)
			}
			if resp.Data.Id != original.Id {
				t.Errorf("登录到了 id=%d, want %d（另一个请求已经认领，本次应登进同一个账号）", resp.Data.Id, original.Id)
			}
			if n := countUsers(t, db); n != 1 {
				t.Errorf("用户数 = %d, want 1（不该注册新号）", n)
			}
			var total int64
			if err := db.Model(&model.User{}).Select("COALESCE(SUM(quota),0)").Scan(&total).Error; err != nil {
				t.Fatalf("sum quota failed: %v", err)
			}
			if total != 0 {
				t.Errorf("发放的总额度 = %d, want 0（没有发生注册，不该发赠额）", total)
			}
		})
	}
}

// whereClauseContains 判断即将执行的语句的 WHERE 里有没有某段 SQL 文本。
func whereClauseContains(tx *gorm.DB, fragment string) bool {
	where, ok := tx.Statement.Clauses["WHERE"].Expression.(clause.Where)
	if !ok {
		return false
	}
	for _, expr := range where.Exprs {
		if e, ok := expr.(clause.Expr); ok && strings.Contains(e.SQL, fragment) {
			return true
		}
	}
	return false
}

// TestOAuthRegistrationRaceRecoversByProviderAccountId 新用户的两个注册请求同时到达：
// 唯一索引让后写入的那个失败，它应当按账号 ID 重查，登进另一个请求刚建好的账号。
//
// 重查用的必须是 provider 的账号 ID。用请求体的 id（next-auth 的随机 user.id）
// 查不到任何人，用户会看到“创建用户失败”。
func TestOAuthRegistrationRaceRecoversByProviderAccountId(t *testing.T) {
	for _, p := range oauthTestProviders {
		t.Run(p.name, func(t *testing.T) {
			db := setupTestDB(t)
			withOAuthConfig(t, true)
			if err := model.EnsureProviderIdUniqueIndexes(db); err != nil {
				t.Fatalf("create unique indexes failed: %v", err)
			}
			r := newOAuthTestRouter()

			var winner model.User
			created := false
			err := db.Callback().Create().Before("gorm:begin_transaction").Register("test:register_by_another_request", func(tx *gorm.DB) {
				if created || tx.Statement.Table != "users" {
					return
				}
				created = true
				winner = model.User{
					Username:    "winner",
					Status:      common.UserStatusEnabled,
					AffCode:     "WIN1",
					AccessToken: strings.ReplaceAll(uuid.NewString(), "-", ""),
				}
				p.bind(&winner, p.accountId)
				if err := tx.Session(&gorm.Session{NewDB: true}).Create(&winner).Error; err != nil {
					t.Errorf("模拟另一个请求的注册失败: %v", err)
				}
			})
			if err != nil {
				t.Fatalf("register callback failed: %v", err)
			}

			resp := postOAuth(t, r, p.path,
				frontendLoginBody(t, p.accountId, "New User", "new.user@example.com", true))
			if !created {
				t.Fatal("回调没有触发，没有模拟出并发")
			}
			if !resp.Success {
				t.Fatalf("另一个请求先注册后，本次登录失败: %s", resp.Message)
			}
			if resp.Data.Id != winner.Id {
				t.Errorf("登录到了 id=%d, want %d（应登进另一个请求建好的账号）", resp.Data.Id, winner.Id)
			}
			if n := countUsers(t, db); n != 1 {
				t.Errorf("用户数 = %d, want 1", n)
			}
		})
	}
}

// TestOAuthLegacyClaimConcurrentLogins 多个请求真的同时到达时的整体结果：
// 都登进原账号，不多建账号，认领只记一次。
func TestOAuthLegacyClaimConcurrentLogins(t *testing.T) {
	for _, p := range oauthTestProviders {
		t.Run(p.name, func(t *testing.T) {
			db := setupTestDB(t)
			withOAuthConfig(t, true)
			r := newOAuthTestRouter()

			original := seedLegacyOAuthUser(t, db, p, model.User{
				Username: "gg21",
				Email:    "returning.user@example.com",
			})

			const requests = 8
			bodies := make([]string, requests)
			for i := range bodies {
				bodies[i] = frontendLoginBody(t, p.accountId, "Returning User", "returning.user@example.com", true)
			}

			results := make([]oauthResp, requests)
			errs := make([]error, requests)
			var wg sync.WaitGroup
			for i := 0; i < requests; i++ {
				wg.Add(1)
				go func(i int) {
					defer wg.Done()
					results[i], errs[i] = doOAuthRequest(r, p.path, bodies[i])
				}(i)
			}
			wg.Wait()

			for i := 0; i < requests; i++ {
				if errs[i] != nil {
					t.Fatalf("请求 %d 失败: %v", i, errs[i])
				}
				if !results[i].Success {
					t.Errorf("请求 %d 登录失败: %s", i, results[i].Message)
					continue
				}
				if results[i].Data.Id != original.Id {
					t.Errorf("请求 %d 登录到了 id=%d, want %d", i, results[i].Data.Id, original.Id)
				}
			}
			if n := countUsers(t, db); n != 1 {
				t.Errorf("用户数 = %d, want 1", n)
			}
			if n := countSystemLogs(t, db, original.Id); n != 1 {
				t.Errorf("系统日志数 = %d, want 1（认领只应发生一次）", n)
			}
		})
	}
}

// doOAuthRequest 与 postOAuth 相同，但不调用 t.Fatalf，可以在协程里用。
func doOAuthRequest(r *gin.Engine, path, body string) (oauthResp, error) {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(oauthLoginSecretHeader, config.OAuthLoginSecret)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	var got oauthResp
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		return got, fmt.Errorf("decode response %q: %w", w.Body.String(), err)
	}
	return got, nil
}

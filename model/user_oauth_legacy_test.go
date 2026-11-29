package model

import (
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/songquanpeng/one-api/common"
)

func TestIsNextAuthGeneratedId(t *testing.T) {
	generated := []string{
		"ce809e0b-6948-4cca-b06c-f343c549c26a",
		"CE809E0B-6948-4CCA-B06C-F343C549C26A",
		"00000000-0000-0000-0000-000000000000",
		uuid.NewString(),
	}
	for _, id := range generated {
		if !IsNextAuthGeneratedId(id) {
			t.Errorf("IsNextAuthGeneratedId(%q) = false, want true", id)
		}
	}

	// 真实账号 ID 的样子，以及容易被宽松的 UUID 解析误判的写法。
	real := []string{
		"",
		"583231",                                 // GitHub 的数字 ID
		"112233445566778899001",                  // 谷歌的 sub，21 位数字
		strings.Repeat("1", 36),                  // 36 位纯数字：长度对，但没有连字符
		"ce809e0b69484ccab06cf343c549c26a",       // 不带连字符的 UUID
		"{ce809e0b-6948-4cca-b06c-f343c549c26a}", // 带花括号
		"urn:uuid:ce809e0b-6948-4cca-b06c-f343c549c26a", // 带前缀
		" ce809e0b-6948-4cca-b06c-f343c549c26a",         // 多一个空格
		"ce809e0b-6948-4cca-b06c-f343c549c26",           // 少一位
		"ce809e0b-6948-4cca-b06c-f343c549c26a0",         // 多一位
		"ce809e0b-6948-4cca-b06c-f343c549c26g",          // 不是十六进制
		"ce809e0b_6948_4cca_b06c_f343c549c26a",          // 分隔符不对
		"ce809e0b-6948-4cca-b06cf-343c549c26a",          // 连字符位置不对
		"gh-777",
	}
	for _, id := range real {
		if IsNextAuthGeneratedId(id) {
			t.Errorf("IsNextAuthGeneratedId(%q) = true, want false", id)
		}
	}
}

func seedLegacyTestUser(t *testing.T, user User) User {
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
	if err := DB.Create(&user).Error; err != nil {
		t.Fatalf("seed user %q failed: %v", user.Username, err)
	}
	return user
}

func legacyUserIds(users []*User) []int {
	ids := make([]int, 0, len(users))
	for _, user := range users {
		ids = append(ids, user.Id)
	}
	return ids
}

func sameIds(got []int, want ...int) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func TestFindLegacyOAuthUsersByEmail(t *testing.T) {
	setupTestDB(t, &User{})

	googleLegacy := seedLegacyTestUser(t, User{Username: "gg21", Email: "Shared@Example.com", GoogleId: uuid.NewString()})
	// 多出来的账号：有旧值但没有邮箱
	seedLegacyTestUser(t, User{Username: "gg22", GoogleId: uuid.NewString()})
	// 已经是真实账号 ID
	seedLegacyTestUser(t, User{Username: "real", Email: "shared@example.com", GoogleId: "112233445566778899001"})
	// 没有绑过谷歌的邮箱注册账号
	seedLegacyTestUser(t, User{Username: "password", Email: "shared@example.com"})
	// 只在 GitHub 那一列有旧值
	githubLegacy := seedLegacyTestUser(t, User{Username: "gh30", Email: "shared@example.com", GitHubId: uuid.NewString()})
	// 已删除的旧账号也要能查到，调用方据此拒绝登录
	deletedLegacy := seedLegacyTestUser(t, User{
		Username: "deleted", Email: "gone@example.com", GoogleId: uuid.NewString(), Status: common.UserStatusDeleted,
	})

	cases := []struct {
		name   string
		column ProviderIdColumn
		email  string
		want   []int
	}{
		{"只返回这一列存着旧值的账号", ProviderIdColumnGoogle, "shared@example.com", []int{googleLegacy.Id}},
		{"邮箱不分大小写、忽略首尾空白", ProviderIdColumnGoogle, "  SHARED@example.COM ", []int{googleLegacy.Id}},
		{"按列区分 provider", ProviderIdColumnGitHub, "shared@example.com", []int{githubLegacy.Id}},
		{"不按状态过滤", ProviderIdColumnGoogle, "gone@example.com", []int{deletedLegacy.Id}},
		{"没有匹配的邮箱", ProviderIdColumnGoogle, "nobody@example.com", nil},
		{"空邮箱不匹配没有邮箱的账号", ProviderIdColumnGoogle, "", nil},
		{"只有空白的邮箱同样不匹配", ProviderIdColumnGoogle, "   ", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := FindLegacyOAuthUsersByEmail(tc.column, tc.email)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if ids := legacyUserIds(got); !sameIds(ids, tc.want...) {
				t.Errorf("ids = %v, want %v", ids, tc.want)
			}
		})
	}

	t.Run("同一个邮箱下的多个旧账号全部返回，按 id 升序", func(t *testing.T) {
		second := seedLegacyTestUser(t, User{Username: "gg40", Email: "shared@example.com", GoogleId: uuid.NewString()})
		got, err := FindLegacyOAuthUsersByEmail(ProviderIdColumnGoogle, "shared@example.com")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if ids := legacyUserIds(got); !sameIds(ids, googleLegacy.Id, second.Id) {
			t.Errorf("ids = %v, want [%d %d]", ids, googleLegacy.Id, second.Id)
		}
	})

	t.Run("不接受其他列名", func(t *testing.T) {
		for _, column := range []ProviderIdColumn{"", "email", "wechat_id", "google_id; DROP TABLE users"} {
			if _, err := FindLegacyOAuthUsersByEmail(column, "shared@example.com"); err == nil {
				t.Errorf("column %q 被接受了", column)
			}
		}
	})
}

func TestReplaceLegacyProviderId(t *testing.T) {
	const realId = "112233445566778899001"

	reload := func(t *testing.T, id int) User {
		t.Helper()
		var user User
		if err := DB.First(&user, id).Error; err != nil {
			t.Fatalf("reload user %d failed: %v", id, err)
		}
		return user
	}

	t.Run("把旧值换成真实账号 ID，只动这一行这一列", func(t *testing.T) {
		setupTestDB(t, &User{})
		legacyGoogle, legacyGitHub := uuid.NewString(), uuid.NewString()
		target := seedLegacyTestUser(t, User{
			Username: "gg21", Email: "a@example.com", GoogleId: legacyGoogle, GitHubId: legacyGitHub, Quota: 1234,
		})
		bystander := seedLegacyTestUser(t, User{Username: "gg22", GoogleId: uuid.NewString()})

		replaced, err := ReplaceLegacyProviderId(target.Id, ProviderIdColumnGoogle, legacyGoogle, realId)
		if err != nil || !replaced {
			t.Fatalf("replaced = %v, err = %v, want true, nil", replaced, err)
		}

		got := reload(t, target.Id)
		if got.GoogleId != realId {
			t.Errorf("google_id = %q, want %q", got.GoogleId, realId)
		}
		if got.GitHubId != legacyGitHub || got.Email != "a@example.com" || got.Username != "gg21" || got.Quota != 1234 {
			t.Errorf("其他字段被改动了: %+v", got)
		}
		if other := reload(t, bystander.Id); other.GoogleId != bystander.GoogleId {
			t.Errorf("另一行的 google_id 被改成了 %q", other.GoogleId)
		}
	})

	t.Run("这一列已经不是传入的旧值时不改，返回 false", func(t *testing.T) {
		setupTestDB(t, &User{})
		legacy := uuid.NewString()
		target := seedLegacyTestUser(t, User{Username: "gg21", GoogleId: legacy})

		// 第一次换成功，模拟另一个请求已经认领。
		if replaced, err := ReplaceLegacyProviderId(target.Id, ProviderIdColumnGoogle, legacy, realId); err != nil || !replaced {
			t.Fatalf("first replace: replaced = %v, err = %v", replaced, err)
		}
		// 第二次带着同一个旧值再来：不应该再改，也不应该报错。
		replaced, err := ReplaceLegacyProviderId(target.Id, ProviderIdColumnGoogle, legacy, "998877665544332211009")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if replaced {
			t.Error("这一列已经是真实账号 ID，却又被换了一次")
		}
		if got := reload(t, target.Id); got.GoogleId != realId {
			t.Errorf("google_id = %q, want %q（已经写入的真实账号 ID 不能被覆盖）", got.GoogleId, realId)
		}
	})

	t.Run("用户不存在时返回 false", func(t *testing.T) {
		setupTestDB(t, &User{})
		replaced, err := ReplaceLegacyProviderId(4242, ProviderIdColumnGoogle, uuid.NewString(), realId)
		if err != nil || replaced {
			t.Errorf("replaced = %v, err = %v, want false, nil", replaced, err)
		}
	})

	t.Run("拒绝不合理的参数，库里的值不变", func(t *testing.T) {
		setupTestDB(t, &User{})
		legacy := uuid.NewString()
		target := seedLegacyTestUser(t, User{Username: "gg21", GoogleId: legacy})
		bound := seedLegacyTestUser(t, User{Username: "bound", GoogleId: realId})

		cases := []struct {
			name       string
			userId     int
			column     ProviderIdColumn
			legacyId   string
			providerId string
		}{
			{"旧值不是随机值（不能覆盖真实账号 ID）", bound.Id, ProviderIdColumnGoogle, realId, "998877665544332211009"},
			{"旧值为空", target.Id, ProviderIdColumnGoogle, "", realId},
			{"新值为空", target.Id, ProviderIdColumnGoogle, legacy, ""},
			{"新值还是随机值", target.Id, ProviderIdColumnGoogle, legacy, uuid.NewString()},
			{"没有用户 id", 0, ProviderIdColumnGoogle, legacy, realId},
			{"不认识的列", target.Id, ProviderIdColumn("email"), legacy, realId},
		}
		for _, tc := range cases {
			replaced, err := ReplaceLegacyProviderId(tc.userId, tc.column, tc.legacyId, tc.providerId)
			if err == nil || replaced {
				t.Errorf("%s: replaced = %v, err = %v, want false 和一个 error", tc.name, replaced, err)
			}
		}
		if got := reload(t, target.Id); got.GoogleId != legacy {
			t.Errorf("target 的 google_id 被改成了 %q", got.GoogleId)
		}
		if got := reload(t, bound.Id); got.GoogleId != realId {
			t.Errorf("bound 的 google_id 被改成了 %q", got.GoogleId)
		}
	})

	t.Run("GitHub 那一列同样适用", func(t *testing.T) {
		setupTestDB(t, &User{})
		legacy := uuid.NewString()
		target := seedLegacyTestUser(t, User{Username: "gh21", GitHubId: legacy})

		replaced, err := ReplaceLegacyProviderId(target.Id, ProviderIdColumnGitHub, legacy, "583231")
		if err != nil || !replaced {
			t.Fatalf("replaced = %v, err = %v, want true, nil", replaced, err)
		}
		if got := reload(t, target.Id); got.GitHubId != "583231" || got.GoogleId != "" {
			t.Errorf("github_id = %q, google_id = %q", got.GitHubId, got.GoogleId)
		}
	})
}

func TestProviderIdColumnValueOf(t *testing.T) {
	user := &User{GitHubId: "583231", GoogleId: "112233445566778899001"}
	if got := ProviderIdColumnGitHub.ValueOf(user); got != "583231" {
		t.Errorf("github = %q", got)
	}
	if got := ProviderIdColumnGoogle.ValueOf(user); got != "112233445566778899001" {
		t.Errorf("google = %q", got)
	}
	if got := ProviderIdColumn("email").ValueOf(user); got != "" {
		t.Errorf("unknown column = %q, want empty", got)
	}
	if got := ProviderIdColumnGoogle.ValueOf(nil); got != "" {
		t.Errorf("nil user = %q, want empty", got)
	}
}

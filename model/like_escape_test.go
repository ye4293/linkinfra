package model

import (
	"sort"
	"testing"
)

// 用户输入的 % 和 _ 按字面匹配，不再是通配符（搜 "%" 不能列出全部）。
func TestLikeSearchTreatsWildcardsLiterally(t *testing.T) {
	db := setupTestDB(t)
	if err := db.AutoMigrate(&Token{}); err != nil {
		t.Fatal(err)
	}
	for i, name := range []string{"100% off", "plain", "under_score", "underXscore", "bang!x"} {
		if err := db.Create(&Token{Id: i + 1, UserId: 1, Key: name + "-key", Name: name}).Error; err != nil {
			t.Fatal(err)
		}
	}
	search := func(keyword string) []string {
		tokens, _, err := SearchUserTokensAndCount(1, keyword, 1, 50, nil)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, tok := range tokens {
			names = append(names, tok.Name)
		}
		sort.Strings(names)
		return names
	}
	cases := map[string][]string{
		"%":       {"100% off"},
		"_":       {"under_score"},
		"under_s": {"under_score"},
		"!":       {"bang!x"},
		"plain":   {"plain"},
	}
	for keyword, want := range cases {
		got := search(keyword)
		if len(got) != len(want) || (len(got) > 0 && got[0] != want[0]) {
			t.Errorf("search %q = %v, want %v", keyword, got, want)
		}
	}
}

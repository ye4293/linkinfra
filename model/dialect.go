package model

import (
	"strings"

	"github.com/songquanpeng/one-api/common"
)

// likeOp 返回当前数据库下「大小写不敏感的模糊匹配」运算符。
//
// 三库的默认行为并不一致：
//   - MySQL：默认排序规则 utf8mb4_general_ci 是大小写不敏感的，LIKE 即可
//   - sqlite：LIKE 对 ASCII 默认大小写不敏感
//   - PostgreSQL：LIKE 严格区分大小写，必须用 ILIKE
//
// 不加区分地用 LIKE 会让运营在 PG 上搜 "GPT-4" 什么都搜不到，而同样的
// 关键词在 MySQL 上能搜到 —— 是一种迁库后才暴露、且不报错的行为回退。
func likeOp() string {
	if common.UsingPostgreSQL {
		return "ILIKE"
	}
	return "LIKE"
}

// LIKE 查询里用户输入的 % 和 _ 原本会被当成通配符：搜 "%" 等于列出全部，
// "%_%_%_%" 这类模式还会让匹配变慢（new-api GHSA-w6x6-9fp7-fqm4）。
// 统一用 ! 作转义符：MySQL 字符串里的反斜杠本身要转义、SQLite 没有默认转义符，! 在三种库里写法一致。
var likeEscaper = strings.NewReplacer("!", "!!", "%", "!%", "_", "!_")

// likeClause 返回 "<column> LIKE ? ESCAPE '!'"（PostgreSQL 下是 ILIKE）。参数要用 likeContains / likePrefix 生成。
func likeClause(column string) string {
	return column + " " + likeOp() + " ? ESCAPE '!'"
}

// likeContains 生成“包含 keyword”的匹配串，keyword 里的通配符按字面匹配。
func likeContains(keyword string) string {
	return "%" + likeEscaper.Replace(keyword) + "%"
}

// likePrefix 生成“以 keyword 开头”的匹配串，keyword 里的通配符按字面匹配。
func likePrefix(keyword string) string {
	return likeEscaper.Replace(keyword) + "%"
}

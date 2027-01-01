package common

import (
	"strconv"
	"strings"
)

// LogUSD 避免低单价按美分取整，也去掉倍率相乘产生的浮点尾数。
func LogUSD(price float64) string {
	s := strconv.FormatFloat(price, 'f', 10, 64)
	if price > 0 && s == "0.0000000000" {
		return "$" + strconv.FormatFloat(price, 'f', -1, 64)
	}
	return "$" + strings.TrimRight(strings.TrimRight(s, "0"), ".")
}

// TokenPriceLog 使用这次结算的阶梯单价（每百万 token），折扣已体现在实际扣费中。
func TokenPriceLog(input, completion float64) string {
	return "Input " + LogUSD(input*2) + " / 1M tokens, output " + LogUSD(input*2*completion) + " / 1M tokens"
}

func FixedPriceLog(price float64) string {
	return LogUSD(price) + " / request"
}

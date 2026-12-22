package openai

import "testing"

// 秒数为负或超大时按默认 4 秒计费：负数会算出负的费用（结算时反而给用户加余额）。
func TestCalcSoraQuotaRejectsBadSeconds(t *testing.T) {
	base := calcSoraQuota("sora-2", "4", "720x1280")
	for _, seconds := range []string{"-8", "0", "99999", "abc"} {
		if got := calcSoraQuota("sora-2", seconds, "720x1280"); got != base {
			t.Errorf("seconds=%s: quota=%d, want %d", seconds, got, base)
		}
	}
	if calcSoraQuota("sora-2", "8", "720x1280") <= base {
		t.Error("8 seconds should cost more than 4")
	}
}

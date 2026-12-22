package kling

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

func callbackQuery(t *testing.T, kind string, id int64) url.Values {
	t.Helper()
	raw := BuildSignedCallbackURL("https://api.example.com/", kind, id)
	if !strings.HasPrefix(raw, "https://api.example.com/kling/internal/callback?") {
		t.Fatalf("unexpected callback url %s", raw)
	}
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return u.Query()
}

func TestAuthenticateCallbackAcceptsOwnSignature(t *testing.T) {
	auth, err := AuthenticateCallback(callbackQuery(t, CallbackKindImage, 42), time.Now())
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if !auth.Signed || auth.Kind != CallbackKindImage || auth.ID != 42 {
		t.Fatalf("auth = %+v", auth)
	}
}

func TestAuthenticateCallbackRejectsTampering(t *testing.T) {
	cases := map[string]func(url.Values){
		"other id":     func(q url.Values) { q.Set("tid", "43") },
		"other kind":   func(q url.Values) { q.Set("kind", CallbackKindVideo) },
		"bad sig":      func(q url.Values) { q.Set("sig", strings.Repeat("0", 64)) },
		"bad id":       func(q url.Values) { q.Set("tid", "x") },
		"unknown kind": func(q url.Values) { q.Set("kind", "audio") },
	}
	for name, mutate := range cases {
		q := callbackQuery(t, CallbackKindImage, 42)
		mutate(q)
		if _, err := AuthenticateCallback(q, time.Now()); err == nil {
			t.Errorf("%s: expected rejection", name)
		}
	}
}

// 未签名的回调只在上线后的宽限期内放行。
func TestAuthenticateCallbackLegacyGrace(t *testing.T) {
	auth, err := AuthenticateCallback(url.Values{}, processStartedAt.Add(time.Hour))
	if err != nil || auth.Signed {
		t.Fatalf("within grace: auth=%+v err=%v", auth, err)
	}
	if _, err := AuthenticateCallback(url.Values{}, processStartedAt.Add(legacyCallbackGrace+time.Minute)); err == nil {
		t.Fatalf("after grace: expected rejection")
	}
}

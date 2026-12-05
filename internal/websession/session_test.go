package websession

import (
	http "github.com/bogdanfinn/fhttp"
	"maps"
	"testing"
	"time"
)

func TestApplySetCookieSemantics(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	m := map[string]string{"keep": "original", "gone": "old", "expired": "old"}
	r := &http.Response{StatusCode: 200, Header: make(http.Header)}
	for _, v := range []string{"new=value; Path=/; Secure", "gone=; Max-Age=0", "expired=stale; Expires=Thu, 01 Jan 1970 00:00:01 GMT", "both=valid; Max-Age=60; Expires=Thu, 01 Jan 1970 00:00:01 GMT"} {
		r.Header.Add("Set-Cookie", v)
	}
	Apply(m, r, now)
	if !maps.Equal(m, map[string]string{"keep": "original", "new": "value", "both": "valid"}) {
		t.Fatal("incorrect merge or expiry")
	}
	r.Header = make(http.Header)
	r.Header.Add("Set-Cookie", "keep=; Max-Age=0")
	r.StatusCode = 503
	Apply(m, r, now)
	if m["keep"] != "original" {
		t.Fatal("transient error destroyed credentials")
	}
	r.StatusCode = 401
	Apply(m, r, now)
	if _, ok := m["keep"]; ok {
		t.Fatal("explicit revocation ignored")
	}
}
func TestTrustedEndpoint(t *testing.T) {
	for _, s := range []string{"http://setup.icloud.com", "https://icloud.com.example.invalid/x", "https://setup.icloud.com@foo.invalid", "https://icloud.com:8000"} {
		if TrustedEndpoint(s) {
			t.Fatalf("accepted %s", s)
		}
	}
}

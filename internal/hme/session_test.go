package hme

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	http "github.com/bogdanfinn/fhttp"
	tls_client "github.com/bogdanfinn/tls-client"
	"icloud-hme/internal/websession"
)

type probeTransport struct {
	tls_client.HttpClient
	next func(*http.Request) (*http.Response, error)
}

func (p probeTransport) Do(r *http.Request) (*http.Response, error) { return p.next(r) }
func reply(code int, body string, cookies ...string) (*http.Response, error) {
	h := make(http.Header)
	for _, c := range cookies {
		h.Add("Set-Cookie", c)
	}
	return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body)), Header: h}, nil
}
func TestValidateWebIdentityAndCookieRotation(t *testing.T) {
	c := &Client{Host: "icloud.com", Cookies: map[string]string{"token": "old", "gone": "obsolete"}}
	calls := 0
	c.httpc = probeTransport{next: func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != "POST" || r.URL.Path != "/setup/ws/1/validate" || !strings.Contains(r.Header.Get("Cookie"), `token="old"`) {
			t.Fatal("unexpected probe")
		}
		return reply(200, `{"dsInfo":{"dsid":"1"},"webservices":{}}`, `token="new"; Path=/`, `gone=; Max-Age=0; Path=/`)
	}}
	if err := c.ValidateWebSession(context.Background()); err != nil {
		t.Fatal(err)
	}
	if c.Cookies["token"] != "new" || len(c.Cookies) != 1 || c.AccountInfo().DSID != "1" {
		t.Fatal("missing identity, rotation or deletion")
	}
	if _, err := c.ListAliases(); err == nil || errors.Is(err, websession.ErrExpired) || calls != 1 {
		t.Fatal("unavailable HME must not trigger another probe or expire Web session")
	}
}
func TestValidateAmbiguousAndExpired(t *testing.T) {
	for _, tc := range []struct {
		code    int
		body    string
		expired bool
	}{{401, "", true}, {403, "", false}, {429, "", false}, {500, "", false}, {200, "not json", false}, {200, `{}`, false}, {200, `{"hsaChallengeRequired":true}`, true}} {
		c := &Client{Host: "icloud.com", Cookies: map[string]string{"token": "original"}}
		c.httpc = probeTransport{next: func(*http.Request) (*http.Response, error) { return reply(tc.code, tc.body, "token=errorpage; Path=/") }}
		err := c.ValidateWebSession(context.Background())
		if err == nil || errors.Is(err, websession.ErrExpired) != tc.expired || c.Cookies["token"] != "original" {
			t.Fatalf("HTTP %d %s: %v", tc.code, tc.body, err)
		}
	}
}
func TestRegionalRejectionDoesNotPoisonFallback(t *testing.T) {
	c := &Client{Host: "icloud.com.cn", Cookies: map[string]string{"token": "original"}}
	c.httpc = probeTransport{next: func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "setup.icloud.com.cn" {
			return reply(401, "", "token=; Max-Age=0")
		}
		if r.Header.Get("Cookie") != `token="original"` {
			t.Fatal("fallback used cookies from rejected region")
		}
		return reply(200, `{"dsInfo":{"dsid":"1"}}`, "token=rotated")
	}}
	if err := c.ValidateWebSession(context.Background()); err != nil || c.Cookies["token"] != "rotated" {
		t.Fatal(err)
	}
}

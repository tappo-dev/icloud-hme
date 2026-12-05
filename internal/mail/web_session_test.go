package mail

import (
	"io"
	"strings"
	"testing"

	http "github.com/bogdanfinn/fhttp"
	tls_client "github.com/bogdanfinn/tls-client"
)

type mailTransport struct {
	tls_client.HttpClient
	do func(*http.Request) (*http.Response, error)
}

func (c mailTransport) Do(r *http.Request) (*http.Response, error) { return c.do(r) }
func TestWebMailUsesAndRotatesSharedSession(t *testing.T) {
	cookies := map[string]string{"token": "from-validation"}
	c, err := NewWebClient(cookies, "123", "icloud.com.cn", "https://mail.icloud.com.cn", "")
	if err != nil {
		t.Fatal(err)
	}
	c.httpc = mailTransport{do: func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Cookie") != `token="from-validation"` || r.URL.Query().Get("dsid") != "123" || r.URL.Host != "mail.icloud.com.cn" {
			t.Fatal("mail request did not use validated credentials and gateway")
		}
		h := make(http.Header)
		h.Add("Set-Cookie", "token=from-mail")
		return &http.Response{StatusCode: 200, Header: h, Body: io.NopCloser(strings.NewReader(`{"threadList":[]}`))}, nil
	}}
	if _, err = c.ListInbox(1); err != nil || cookies["token"] != "from-mail" {
		t.Fatal("mail rotation was not visible to caller", err)
	}
}

// Package websession contains the shared rules for iCloud Web session traffic.
package websession

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	http "github.com/bogdanfinn/fhttp"
)

var ErrExpired = errors.New("iCloud 会话已失效或需要重新认证")

type HTTPError int

func (e HTTPError) Error() string { return fmt.Sprintf("iCloud HTTP %d", int(e)) }

// Only send imported credentials to HTTPS iCloud endpoints, including regional services.
func TrustedEndpoint(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || (u.Port() != "" && u.Port() != "443") {
		return false
	}
	h := strings.ToLower(u.Hostname())
	return h == "icloud.com" || h == "icloud.com.cn" || strings.HasSuffix(h, ".icloud.com") || strings.HasSuffix(h, ".icloud.com.cn")
}

// Header uses the existing quoted iCloud wire format. Never log this value.
func Header(cookies map[string]string) string {
	parts := make([]string, 0, len(cookies))
	for k, v := range cookies {
		parts = append(parts, k+`="`+strings.Trim(v, `"`)+`"`)
	}
	return strings.Join(parts, "; ")
}

// Apply only authoritative updates. A failed request must not replace working
// credentials with an error page's cookies. Honor explicit expiry/deletion.
func Apply(cookies map[string]string, resp *http.Response, now time.Time) {
	for _, c := range resp.Cookies() {
		if c.Name == "" {
			continue
		}
		deleted := c.MaxAge < 0 || (c.MaxAge == 0 && !c.Expires.IsZero() && !c.Expires.After(now))
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			if deleted {
				delete(cookies, c.Name)
			} else {
				cookies[c.Name] = c.Value
			}
		} else if resp.StatusCode == 401 && deleted {
			delete(cookies, c.Name)
		}
	}
}

// AuthCookie distinguishes a credential rotation from ordinary cookie churn.
func AuthCookie(name string) bool {
	n := strings.ToUpper(name)
	return strings.HasPrefix(n, "X-APPLE-WEBAUTH-") || n == "X-APPLE-DS-WEB-SESSION-TOKEN" || n == "X-APPLE-SESSION-TOKEN"
}

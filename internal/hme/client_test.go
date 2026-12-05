package hme

import (
	"encoding/json"
	http "github.com/bogdanfinn/fhttp"
	tlsclient "github.com/bogdanfinn/tls-client"
	"io"
	"reflect"
	"strings"
	"testing"
)

func TestValidationURLs(t *testing.T) {
	tests := []struct {
		name string
		host string
		want []string
	}{
		{
			name: "全球账号只用全球端点",
			host: "icloud.com",
			want: []string{"https://setup.icloud.com/setup/ws/1/validate"},
		},
		{
			name: "国区账号回退全球端点",
			host: "icloud.com.cn",
			want: []string{
				"https://setup.icloud.com.cn/setup/ws/1/validate",
				"https://setup.icloud.com/setup/ws/1/validate",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := &Client{Host: tt.host}
			if got := client.validationURLs(); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("validationURLs() = %#v, want %#v", got, tt.want)
			}
		})
	}
}

func TestRequestOrigin(t *testing.T) {
	tests := []struct {
		url  string
		want string
	}{
		{"https://setup.icloud.com/setup/ws/1/validate", "https://www.icloud.com"},
		{"https://setup.icloud.com.cn/setup/ws/1/validate", "https://www.icloud.com.cn"},
		{"https://p123-maildomainws.icloud.com.cn/v2/hme/list", "https://www.icloud.com.cn"},
		{"https://p123-maildomainws.icloud.com/v2/hme/list", "https://www.icloud.com"},
	}

	for _, tt := range tests {
		t.Run(tt.url, func(t *testing.T) {
			if got := requestOrigin(tt.url); got != tt.want {
				t.Fatalf("requestOrigin(%q) = %q, want %q", tt.url, got, tt.want)
			}
		})
	}
}

func TestParseAliasListDistinguishesEmptyFromFailure(t *testing.T) {
	for _, input := range []string{`<error>`, `{"success":false,"result":{"hmeEmails":[]}}`, `{}`, `{"result":{"hmeEmails":[{"label":"unknown"}]}}`} {
		if _, err := parseAliasList(input); err == nil {
			t.Fatalf("malformed response accepted: %s", input)
		}
	}
	if rows, err := parseAliasList(`{"success":true,"result":{"hmeEmails":[]}}`); err != nil || rows == nil || len(rows) != 0 {
		t.Fatalf("empty list: %v %v", rows, err)
	}
	rows, err := parseAliasList(`{"result":{"hmeEmails":[{"hme":"one@example.test","isActive":false},{"hme":"two@example.test","isActive":true}]}}`)
	if err != nil || len(rows) != 2 || !rows[0].Active || rows[1].Active {
		t.Fatalf("mixed list: %v %v", rows, err)
	}
}

// Stub the transport, not production's allowlist. No network, cookies or real aliases.
type labelTransport struct {
	tlsclient.HttpClient
	do func(*http.Request) (*http.Response, error)
}

func (tr labelTransport) Do(r *http.Request) (*http.Response, error) { return tr.do(r) }

func TestUpdateLabelMetadataOnly(t *testing.T) {
	for _, tc := range []struct {
		reply string
		ok    bool
	}{{`{"success":true,"result":{"anonymousId":"id"}}`, true}, {`{"success":false}`, false}, {`{}`, false}, {`bad response`, false}} {
		t.Run(tc.reply, func(t *testing.T) {
			calls := 0
			c := &Client{Host: "icloud.com", serviceURL: "https://p01-maildomainws.icloud.com", Cookies: map[string]string{}}
			c.httpc = labelTransport{do: func(r *http.Request) (*http.Response, error) {
				calls++
				if r.Method != "POST" || r.URL.Path != "/v1/hme/updateMetaData" {
					t.Errorf("wrong endpoint: %s %s", r.Method, r.URL.Path)
				}
				var got map[string]string
				if err := json.NewDecoder(r.Body).Decode(&got); err != nil || !reflect.DeepEqual(got, map[string]string{"anonymousId": "id", "label": "购物"}) {
					t.Errorf("unexpected metadata: %v", got)
				}
				return &http.Response{StatusCode: 200, Request: r, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(tc.reply))}, nil
			}}
			if err := c.UpdateLabel("id", "购物"); (err == nil) != tc.ok || calls != 1 {
				t.Fatalf("UpdateLabel: calls=%d err=%v", calls, err)
			}
		})
	}
}

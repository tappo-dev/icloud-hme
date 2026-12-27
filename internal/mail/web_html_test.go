package mail

import (
	"encoding/json"
	"io"
	"strings"
	"testing"

	http "github.com/bogdanfinn/fhttp"
)

func TestExtractWebBodyHTMLSourceByPartType(t *testing.T) {
	const (
		plain = "联系 <brad@example.com>"
		html  = `<p>Hi <a href="https://example.com/">link</a></p>`
	)
	type part struct{ ct, content string }
	cases := []struct {
		name     string
		parts    []part
		wantHTML string
		wantBody string
		wantCT   string
	}{
		// body 与 content_type 固定现有行为:命中 HTML 特征的纯文本仍按 HTML 清洗。
		{"纯文本含 <br 字样", []part{{"text/plain", plain}}, "", "联系", "text/html"},
		{"纯文本类型带参数且大小写不同", []part{{"Text/Plain; charset=UTF-8", plain}}, "", "联系", "text/html"},
		{"纯文本与 HTML 并存", []part{{"text/plain", plain}, {"text/html", html}}, html, "联系\n\nHi link", "text/html"},
		{"HTML 类型带参数", []part{{"TEXT/HTML; charset=UTF-8", html}}, html, "Hi link", "text/html"},
		{"无类型按内容判断", []part{{"", html}}, html, "Hi link", "text/html"},
		{"其他类型按内容判断", []part{{"application/octet-stream", html}}, html, "Hi link", "text/html"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var parts []map[string]string
			for _, p := range tc.parts {
				parts = append(parts, map[string]string{"contentType": p.ct, "content": p.content})
			}
			raw, _ := json.Marshal(map[string]any{"parts": parts})
			var resp webMessageGetResp
			if err := json.Unmarshal(raw, &resp); err != nil {
				t.Fatal(err)
			}
			body, ct, rawHTML := extractWebBody(nil, nil, &resp)
			if rawHTML != tc.wantHTML {
				t.Errorf("html = %q, want %q", rawHTML, tc.wantHTML)
			}
			if body != tc.wantBody || ct != tc.wantCT {
				t.Errorf("body = %q, content_type = %q, want %q, %q", body, ct, tc.wantBody, tc.wantCT)
			}
		})
	}
}

func TestWebMailFallbackHTMLSource(t *testing.T) {
	const first = `<html><img src=x></html>`
	cases := []struct {
		name, fallback, wantHTML, wantBody, wantCT string
	}{
		{"回退为纯文本时保留首次 HTML", `{"contentType":"text/plain","content":"OK"}`, first, "OK", "text/plain"},
		{"回退有 HTML 时使用回退的", `{"contentType":"text/html","content":"<p>OK</p>"}`, "<p>OK</p>", "OK", "text/html"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, err := NewWebClient(map[string]string{"token": "ok"}, "123", "icloud.com", "https://p52-mccgateway.icloud.com", "")
			if err != nil {
				t.Fatal(err)
			}
			c.httpc = mailTransport{do: func(r *http.Request) (*http.Response, error) {
				raw, _ := io.ReadAll(r.Body)
				// 元数据没有 parts,首次请求猜测 "1",正文为空时回退 "2.1"。
				out := `{"messageMetadataList":[{"uid":"1","folder":"INBOX"}]}`
				if r.URL.Path == "/mailws2/v1/message/get" {
					out = `{"parts":[{"contentType":"text/html","content":"` + first + `"}]}`
					if strings.Contains(string(raw), `"2.1"`) {
						out = `{"parts":[` + tc.fallback + `]}`
					}
				}
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(out))}, nil
			}}
			msg, err := c.GetMessage("thread:1")
			if err != nil {
				t.Fatal(err)
			}
			if msg.HTML != tc.wantHTML {
				t.Errorf("html = %q, want %q", msg.HTML, tc.wantHTML)
			}
			if msg.Body != tc.wantBody || msg.Preview != tc.wantBody || msg.ContentType != tc.wantCT {
				t.Errorf("body = %q, preview = %q, content_type = %q", msg.Body, msg.Preview, msg.ContentType)
			}
		})
	}
}

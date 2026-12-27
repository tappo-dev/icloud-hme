package mail

import (
	"encoding/json"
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

func TestWebMailGetMessageFetchesBodyWithoutMarkingRead(t *testing.T) {
	cookies := map[string]string{"token": "ok"}
	c, err := NewWebClient(cookies, "123", "icloud.com", "https://p52-mccgateway.icloud.com:443", "")
	if err != nil {
		t.Fatal(err)
	}
	var calls []string
	c.httpc = mailTransport{do: func(r *http.Request) (*http.Response, error) {
		calls = append(calls, r.URL.Path)
		raw, _ := io.ReadAll(r.Body)
		var req map[string]any
		_ = json.Unmarshal(raw, &req)
		switch r.URL.Path {
		case "/mailws2/v1/thread/get":
			if req["threadId"] != "thread:999888777666" {
				t.Fatalf("unexpected threadId: %v", req["threadId"])
			}
			return &http.Response{
				StatusCode: 200,
				Header:     make(http.Header),
				Body: io.NopCloser(strings.NewReader(`{
					"messageMetadataList": [{
						"uid": "4201",
						"date": 1798214700000,
						"folder": "INBOX",
						"subject": "Your temporary ChatGPT verification code",
						"from": ["ChatGPT <noreply@openai.com>"],
						"to": ["alias123@icloud.com"],
						"parts": [
							{"partId": "1", "contentType": "text/html", "isAttach": false},
							{"partId": "2", "contentType": "application/pdf", "isAttach": true}
						]
					}]
				}`)),
			}, nil
		case "/mailws2/v1/message/get":
			if req["uid"] != "4201" || req["dontMarkAsRead"] != true {
				t.Fatalf("unexpected message/get payload: %s", string(raw))
			}
			return &http.Response{
				StatusCode: 200,
				Header:     make(http.Header),
				Body: io.NopCloser(strings.NewReader(`{
					"guid": "INBOX/4201",
					"from": ["ChatGPT <noreply@openai.com>"],
					"to": ["alias123@icloud.com"],
					"parts": [
						{"guid": "INBOX/4201/1", "content": "<html><head><style>.a{color:red}</style></head><body><p>Enter this temporary verification code:</p><p><b>482913</b></p><a href=\"https://example.com/verify?a=1\">Verify</a></body></html>"}
					]
				}`)),
			}, nil
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
			return nil, nil
		}
	}}

	msg, err := c.GetMessage("thread:999888777666")
	if err != nil {
		t.Fatalf("GetMessage failed: %v", err)
	}
	if len(calls) != 2 {
		t.Fatalf("expected 2 calls, got %v", calls)
	}
	if msg.ID != "thread:999888777666" || msg.To != "alias123@icloud.com" || msg.Subject != "Your temporary ChatGPT verification code" {
		t.Fatalf("unexpected metadata: %+v", msg)
	}
	if !strings.Contains(msg.Body, "482913") || strings.Contains(msg.Body, "<style>") {
		t.Fatalf("unexpected body: %q", msg.Body)
	}
	if !strings.Contains(msg.HTML, "<style>") || !strings.Contains(msg.HTML, `<a href="https://example.com/verify?a=1">`) {
		t.Fatalf("raw HTML source was not preserved: %q", msg.HTML)
	}
}

func TestWebMailDeleteMessageUsesDerivedMailWS(t *testing.T) {
	cookies := map[string]string{"token": "ok"}
	c, err := NewWebClient(cookies, "123", "icloud.com", "https://p52-mccgateway.icloud.com", "")
	if err != nil {
		t.Fatal(err)
	}
	var deletedHost, deletedBody string
	c.httpc = mailTransport{do: func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		switch r.URL.Path {
		case "/mailws2/v1/thread/get":
			return &http.Response{
				StatusCode: 200,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"messageMetadataList":[{"uid":"4201","folder":"INBOX"}]}`)),
			}, nil
		case "/wm/message":
			deletedHost = r.URL.Host
			deletedBody = string(raw)
			return &http.Response{
				StatusCode: 200,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","result":{"deletedUids":["4201"]}}`)),
			}, nil
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
			return nil, nil
		}
	}}

	if err := c.DeleteMessage("thread:999888777666"); err != nil {
		t.Fatalf("DeleteMessage failed: %v", err)
	}
	if deletedHost != "p52-mailws.icloud.com" {
		t.Fatalf("expected derived mailws host, got %q", deletedHost)
	}
	if !strings.Contains(deletedBody, `"method":"delete"`) || !strings.Contains(deletedBody, `"4201"`) {
		t.Fatalf("unexpected delete payload: %s", deletedBody)
	}
}

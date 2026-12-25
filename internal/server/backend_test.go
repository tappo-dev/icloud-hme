package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"icloud-hme/internal/account"
	"icloud-hme/internal/hme"
	"icloud-hme/internal/mail"
)

// fakeBackend 是测试用内存 Backend,记录调用,不访问网络。
type fakeBackend struct {
	accounts []account.Summary
	aliases  []hme.Alias
	inbox    InboxResult
	created  *hme.CreateResult

	addedInput   account.AddAccountInput
	updatedID    string
	updatedInput account.UpdateAccountInput
	proxyID      string
	proxyValue   string
	cookiesID    string
	cookiesValue string
	appPwdID     string
	appPwdEmail  string
	loginID      string
	loginErr     error
	removedID    string
	removedOK    bool

	aliasActID                       string
	aliasActActive                   bool
	aliasActErr                      error
	labelAccount, labelID, labelText string
	labelErr                         error
	aliasDeleteID                    string
	aliasDeleteErr                   error
	listInboxQuery                   InboxQuery
	getMsgAccount, getMsgID          string
	getMsgMethod                     string
	deleteMsgAccount, deleteMsgID    string
	deleteMsgMethod                  string
	reloadCount                      int
}

func (f *fakeBackend) ListAccounts() []account.Summary { return f.accounts }

func (f *fakeBackend) CheckWebSession(_ context.Context, id string) (account.Summary, error) {
	return account.Summary{ID: id, WebSession: account.WebHealth{State: "valid"}}, nil
}

func (f *fakeBackend) AddAccount(in account.AddAccountInput) (account.Summary, error) {
	f.addedInput = in
	return account.Summary{ID: "acc_new", Name: in.Name, Status: "pending"}, nil
}

func (f *fakeBackend) UpdateAccount(id string, in account.UpdateAccountInput) (account.Summary, error) {
	f.updatedID, f.updatedInput = id, in
	if len(f.accounts) == 0 {
		return account.Summary{}, fmt.Errorf("fake: 更新失败")
	}
	return f.accounts[0], nil
}

func (f *fakeBackend) UpdateProxy(id, proxy string) (account.Summary, error) {
	f.proxyID, f.proxyValue = id, proxy
	if len(f.accounts) == 0 {
		return account.Summary{}, fmt.Errorf("fake: 代理更新失败")
	}
	return f.accounts[0], nil
}

func (f *fakeBackend) UpdateCookies(id, cookies string) (account.Summary, error) {
	f.cookiesID, f.cookiesValue = id, cookies
	if len(f.accounts) == 0 {
		return account.Summary{}, fmt.Errorf("fake: cookie 更新失败")
	}
	return f.accounts[0], nil
}

func (f *fakeBackend) SetAppPassword(id, email, appPassword string) (account.Summary, error) {
	f.appPwdID, f.appPwdEmail = id, email
	if len(f.accounts) == 0 {
		return account.Summary{}, fmt.Errorf("fake: 密码设置失败")
	}
	return f.accounts[0], nil
}

func (f *fakeBackend) SetMailbox(id string, config account.MailboxConfig) (account.Summary, error) {
	if len(f.accounts) == 0 {
		return account.Summary{}, fmt.Errorf("fake: 收件邮箱设置失败")
	}
	return f.accounts[0], nil
}

func (f *fakeBackend) ClearMailbox(id string) (account.Summary, error) {
	for i := range f.accounts {
		if f.accounts[i].ID == id {
			f.accounts[i].Mailbox = nil
			return f.accounts[i], nil
		}
	}
	return account.Summary{}, mailboxError(account.ErrAccountMissing)
}

func (f *fakeBackend) LoginAccount(id, password, otp string) (account.Summary, error) {
	f.loginID = id
	if f.loginErr != nil {
		return account.Summary{}, f.loginErr
	}
	if len(f.accounts) == 0 {
		return account.Summary{}, fmt.Errorf("fake: 登录失败")
	}
	return f.accounts[0], nil
}

func (f *fakeBackend) RemoveAccount(id string) bool {
	f.removedID = id
	return f.removedOK
}

func (f *fakeBackend) CreateAlias(accountID, label string) (*hme.CreateResult, error) {
	return f.created, nil
}

func (f *fakeBackend) ListAliases(accountID string) ([]hme.Alias, error) {
	return f.aliases, nil
}

func (f *fakeBackend) SetAliasActive(accountID, anonymousID string, active bool) (bool, error) {
	f.aliasActID, f.aliasActActive = anonymousID, active
	return true, f.aliasActErr
}

func (f *fakeBackend) UpdateAliasLabel(accountID, id, label string) error {
	f.labelAccount, f.labelID, f.labelText = accountID, id, label
	return f.labelErr
}

func (f *fakeBackend) DeleteAlias(accountID, anonymousID string) error {
	f.aliasDeleteID = anonymousID
	return f.aliasDeleteErr
}

func (f *fakeBackend) ListInbox(q InboxQuery) (InboxResult, error) {
	f.listInboxQuery = q
	return f.inbox, nil
}

func (f *fakeBackend) GetMessage(accountID, messageID, method string) (*mail.FullMessage, error) {
	f.getMsgAccount, f.getMsgID, f.getMsgMethod = accountID, messageID, method
	return &mail.FullMessage{
		Message: mail.Message{ID: messageID, Subject: "Test"},
		Body:    "Your verification code is 123456",
	}, nil
}

func (f *fakeBackend) DeleteMessage(accountID, messageID, method string) error {
	f.deleteMsgAccount, f.deleteMsgID, f.deleteMsgMethod = accountID, messageID, method
	return nil
}

func (f *fakeBackend) Reload() error {
	f.reloadCount++
	return nil
}

// newTestServer 构造带固定密码与 fake backend 的测试 Server。
func newTestServer(f *fakeBackend) (*Server, *httptest.Server) {
	cfg := Config{
		Debug:         false,
		AdminPassword: "admin-pass-2026-strong",
		SessionTTL:    12 * time.Hour,
	}
	s := newWithBackend(f, cfg)
	ts := httptest.NewServer(s.Handler())
	return s, ts
}

// login 登录测试服务并返回 session Cookie 与 CSRF。
func login(t *testing.T, ts *httptest.Server, password string) (sessionCookie, csrf string) {
	t.Helper()
	body := fmt.Sprintf(`{"password":%q}`, password)
	req, _ := http.NewRequest("POST", ts.URL+"/api/auth/login", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out struct {
		Success bool `json:"success"`
		Data    struct {
			CSRFToken string `json:"csrf_token"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	for _, c := range resp.Cookies() {
		if c.Name == "hme_session" {
			return c.Value, out.Data.CSRFToken
		}
	}
	t.Fatalf("响应未设置 hme_session Cookie (status=%d)", resp.StatusCode)
	return "", ""
}

// authedReq 构造带会话 Cookie 与 CSRF 头的请求。
func authedReq(t *testing.T, ts *httptest.Server, method, path, body string) *http.Request {
	t.Helper()
	var rd *strings.Reader
	if body == "" {
		rd = strings.NewReader("")
	} else {
		rd = strings.NewReader(body)
	}
	req, _ := http.NewRequest(method, ts.URL+path, rd)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	return req
}

func do(t *testing.T, req *http.Request) (int, string, []*http.Cookie) {
	t.Helper()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(raw), resp.Cookies()
}

func TestUpdateAliasLabel(t *testing.T) {
	f := &fakeBackend{}
	_, ts := newTestServer(f)
	defer ts.Close()
	cookie, csrf := login(t, ts, "admin-pass-2026-strong")
	call := func(data, token string, withCookie bool) int {
		req := authedReq(t, ts, "PATCH", "/api/aliases/abc/label", data)
		if withCookie {
			req.AddCookie(&http.Cookie{Name: "hme_session", Value: cookie})
		}
		req.Header.Set("X-CSRF-Token", token)
		code, _, _ := do(t, req)
		return code
	}
	body := `{"account_id":"acc","label":" 购物 "}`
	if got := call(body, "", false); got != 401 {
		t.Fatalf("auth: %d", got)
	}
	if got := call(body, "", true); got != 403 {
		t.Fatalf("csrf: %d", got)
	}
	for _, s := range []string{`{}`, `{"account_id":"acc","label":"  "}`, `{"account_id":"acc","label":"` + strings.Repeat("中", 201) + `"}`} {
		if code := call(s, csrf, true); code != 400 {
			t.Fatalf("input: %d", code)
		}
	}
	if f.labelID != "" {
		t.Fatal("unexpected mutation")
	}
	if got := call(body, csrf, true); got != 200 || f.labelID != "abc" || f.labelAccount != "acc" || f.labelText != "购物" {
		t.Fatalf("update: %d, %#v", got, f)
	}
	f.labelErr = &BackendError{Status: 502, Code: "UPSTREAM_FAILURE", Message: "修改标签失败"}
	if got := call(body, csrf, true); got != 502 {
		t.Fatalf("upstream: %d", got)
	}
}

func TestInboxMessageGetAndDeleteAcceptsWebAPIThreadIDs(t *testing.T) {
	f := &fakeBackend{}
	_, ts := newTestServer(f)
	defer ts.Close()
	cookie, csrf := login(t, ts, "admin-pass-2026-strong")

	// Web API string thread ID should succeed for GET
	req := authedReq(t, ts, "GET", "/api/inbox/thread%3A999888777666?account_id=acc_1&method=web_api", "")
	req.AddCookie(&http.Cookie{Name: "hme_session", Value: cookie})
	code, body, _ := do(t, req)
	if code != 200 || f.getMsgAccount != "acc_1" || f.getMsgID != "thread:999888777666" || f.getMsgMethod != "web_api" {
		t.Fatalf("GET web_api failed: code=%d body=%s f=%+v", code, body, f)
	}

	// Web API string thread ID should succeed for DELETE with CSRF
	delReq := authedReq(t, ts, "DELETE", "/api/inbox/thread%3A999888777666?account_id=acc_1&method=web_api", "")
	delReq.AddCookie(&http.Cookie{Name: "hme_session", Value: cookie})
	delReq.Header.Set("X-CSRF-Token", csrf)
	code, body, _ = do(t, delReq)
	if code != 200 || f.deleteMsgAccount != "acc_1" || f.deleteMsgID != "thread:999888777666" || f.deleteMsgMethod != "web_api" {
		t.Fatalf("DELETE web_api failed: code=%d body=%s f=%+v", code, body, f)
	}

	// Non-numeric ID with explicit method=imap must still be rejected
	badImap := authedReq(t, ts, "GET", "/api/inbox/thread%3A123?account_id=acc_1&method=imap", "")
	badImap.AddCookie(&http.Cookie{Name: "hme_session", Value: cookie})
	if code, _, _ = do(t, badImap); code != 400 {
		t.Fatalf("expected 400 for non-numeric imap ID, got %d", code)
	}

	// Invalid method query param must be rejected
	badMethod := authedReq(t, ts, "GET", "/api/inbox/123?account_id=acc_1&method=bogus", "")
	badMethod.AddCookie(&http.Cookie{Name: "hme_session", Value: cookie})
	if code, _, _ = do(t, badMethod); code != 400 {
		t.Fatalf("expected 400 for invalid method, got %d", code)
	}
}

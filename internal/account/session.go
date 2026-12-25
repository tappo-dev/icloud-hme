package account

import (
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"sync"
	"time"

	"icloud-hme/internal/hme"
	"icloud-hme/internal/mail"
	"icloud-hme/internal/websession"
)

// WebHealth is safe to expose. LastSuccess does not imply Apple extended the TTL.
type WebHealth struct {
	State        string `json:"state,omitempty"` // valid, retry, reauth; empty = not checked
	LastCheck    string `json:"last_check,omitempty"`
	LastSuccess  string `json:"last_success,omitempty"`
	LastRotation string `json:"last_rotation,omitempty"`
}

var (
	ErrNoCookies          = errors.New("账号未配置 Cookie")
	ErrAccountMissing     = errors.New("账号不存在")
	ErrSessionBusy        = errors.New("该账号正在使用或检查 Web 会话")
	ErrSessionChanged     = errors.New("账号凭据或配置已变化，旧会话结果未写回")
	ErrSessionSave        = errors.New("会话状态未能保存，请检查数据目录")
	ErrInvalidReplacement = errors.New("新 Cookie 未通过校验，原凭据未更改")
)

type sessionMode int

const (
	businessSession sessionMode = iota
	checkSession
	replaceSession
)

func (a *Account) invalidateWeb() {
	a.gate = new(sync.Mutex)
	a.WebSession = WebHealth{}
	a.WebFailures = 0
	a.LastValidated = ""
}

// Ordinary operations serialize per account. An explicit credential replacement
// starts a fresh generation immediately, rather than waiting on stale Apple I/O.
func (m *Manager) acquire(id string, mode sessionMode) (*Account, error) {
	m.mu.Lock()
	a := m.accounts[id]
	if a == nil {
		m.mu.Unlock()
		return nil, fmt.Errorf("%w: %s", ErrAccountMissing, id)
	}
	if mode == replaceSession || a.gate == nil {
		a.gate = new(sync.Mutex)
	}
	g := a.gate
	if mode == replaceSession {
		g.Lock()
	}
	m.mu.Unlock()
	switch mode {
	case businessSession:
		g.Lock()
	case checkSession:
		if !g.TryLock() {
			return nil, ErrSessionBusy
		}
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	a = m.accounts[id]
	if a == nil || a.gate != g {
		g.Unlock()
		return nil, ErrSessionChanged
	}
	if mode != replaceSession && len(a.Cookies) == 0 {
		g.Unlock()
		return nil, ErrNoCookies
	}
	return copyAccount(a), nil
}

func (a *Account) updateIdentity(info *hme.AccountInfo) {
	if info == nil {
		return
	}
	if email := firstNonEmpty(info.AppleID, info.PrimaryEmail); email != "" {
		a.RealEmail = email
	}
	if a.ICloudEmail == "" {
		a.ICloudEmail = deriveICloudEmail(info)
	}
}

func (a *Account) observe(before map[string]string, info *hme.AccountInfo, err error, now time.Time) {
	stamp := now.UTC().Format(time.RFC3339)
	a.WebSession.LastCheck = stamp
	if info != nil {
		a.WebSession.LastSuccess = stamp
		a.LastValidated = stamp
	}
	switch {
	case errors.Is(err, websession.ErrExpired):
		a.WebSession.State = "reauth"
		a.WebFailures = 0
	case info != nil && !errors.Is(err, websession.HTTPError(401)):
		a.WebSession.State = "valid"
		a.WebFailures = 0
	default:
		a.WebSession.State = "retry"
		a.WebFailures = min(a.WebFailures+1, 8)
	}
	// Only a new/changed authentication token counts as rotation. Deletion,
	// an unrelated preference cookie or a successful probe alone does not.
	for k, v := range a.Cookies {
		if websession.AuthCookie(k) && v != "" && before[k] != v {
			a.WebSession.LastRotation = stamp
			break
		}
	}
}

// commit changes only session fields on the current account, preserving unrelated edits.
// Gate identity protects delete/reload/replace/region changes. Roll back on disk failure.
func (m *Manager) commit(base *Account, cookies map[string]string, info *hme.AccountInfo, opErr error, replacement bool) (Summary, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a := m.accounts[base.ID]
	if a == nil || a.gate != base.gate {
		return Summary{}, ErrSessionChanged
	}
	old := *a
	if replacement || !maps.Equal(base.Cookies, cookies) {
		// No other writer of this generation can run while its gate is held.
		a.Cookies = maps.Clone(cookies)
	}
	// Alias work and cookie writeback share the same per-account gate and atomic save.
	a.AliasActive, a.AliasTotal, a.AliasesSyncedAt = base.AliasActive, base.AliasTotal, base.AliasesSyncedAt
	if replacement {
		a.AliasActive, a.AliasTotal, a.AliasesSyncedAt = 0, 0, ""
		a.WebSession = WebHealth{}
		a.WebFailures = 0
		a.Status = "active"
		a.LastError = ""
		a.updateIdentity(info)
	}
	a.observe(base.Cookies, info, opErr, time.Now())
	if err := m.save(); err != nil {
		*a = old
		return Summary{}, ErrSessionSave
	}
	return a.Summary(), nil
}

type sessionProbe func(context.Context, *Account) (*hme.AccountInfo, error)

func probeApple(ctx context.Context, a *Account) (*hme.AccountInfo, error) {
	c, err := hme.NewClient(a.Cookies, a.Host, a.Proxy, false)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	err = c.ValidateWebSession(ctx)
	return c.AccountInfo(), err
}

func (m *Manager) CheckWebSession(ctx context.Context, id string) (Summary, error) {
	return m.checkWebSession(ctx, id, 0)
}
func (m *Manager) checkWebSession(ctx context.Context, id string, ifDue time.Duration) (Summary, error) {
	a, err := m.acquire(id, checkSession)
	if err != nil {
		return Summary{}, err
	}
	defer a.gate.Unlock()
	if ifDue > 0 && !due(a, ifDue, time.Now()) {
		return a.Summary(), nil
	}
	work := *a
	work.Cookies = maps.Clone(a.Cookies)
	info, err := m.probe(ctx, &work)
	if ctx.Err() != nil {
		return Summary{}, ctx.Err()
	}
	if err != nil && !errors.Is(err, websession.ErrExpired) {
		work.Cookies = a.Cookies
	}
	return m.commit(a, work.Cookies, info, err, false)
}

// WithHME and WithWebMail share a single generation/commit path with keepalive.
func (m *Manager) WithHME(id string, fn func(*hme.Client) error) error {
	return m.withHME(id, func(c *hme.Client, _ *Account) error { return fn(c) })
}
func (m *Manager) withHME(id string, fn func(*hme.Client, *Account) error) error {
	a, err := m.acquire(id, businessSession)
	if err != nil {
		return err
	}
	defer a.gate.Unlock()
	c, err := hme.NewClient(maps.Clone(a.Cookies), a.Host, a.Proxy, false)
	if err != nil {
		return err
	}
	defer c.Close()
	err = fn(c, a)
	if _, saveErr := m.commit(a, c.Cookies, c.AccountInfo(), err, false); saveErr != nil {
		return saveErr
	}
	return err
}
func (m *Manager) WithWebMail(id string, fn func(*mail.WebClient) error) error {
	return m.WithHME(id, func(c *hme.Client) error {
		if err := c.ValidateWebSession(context.Background()); err != nil {
			return err
		}
		wc, err := mail.NewWebClient(c.Cookies, c.AccountInfo().DSID, c.Host, c.MailURL(), c.Proxy)
		if err != nil {
			return err
		}
		if ws := c.MailWSURL(); ws != "" {
			wc.SetMailWSURL(ws)
		}
		defer wc.Close()
		return fn(wc)
	})
}

func due(a *Account, interval time.Duration, now time.Time) bool {
	if len(a.Cookies) == 0 || a.WebSession.State == "reauth" {
		return false
	}
	last, _ := time.Parse(time.RFC3339, firstNonEmpty(a.WebSession.LastCheck, a.LastValidated))
	if a.WebSession.State == "retry" {
		base := min(interval, 5*time.Minute)
		interval = min(max(interval, time.Hour), base<<min(max(0, a.WebFailures-1), 7))
	}
	return !last.Add(interval).After(now)
}

// One due account every 15s, even immediately after restart. Never fan out Apple requests.
func (m *Manager) RunKeepalive(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		return
	}
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	m.runKeepalive(ctx, interval, tick.C)
}

func (m *Manager) runKeepalive(ctx context.Context, interval time.Duration, ticks <-chan time.Time) {
	var cursor string
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticks:
			m.mu.RLock()
			var first, next string
			for id, a := range m.accounts {
				if !due(a, interval, now) {
					continue
				}
				if first == "" || id < first {
					first = id
				}
				if id > cursor && (next == "" || id < next) {
					next = id
				}
			}
			m.mu.RUnlock()
			if next == "" {
				next = first
			}
			if next != "" {
				cursor = next
				if _, err := m.checkWebSession(ctx, next, interval); errors.Is(err, ErrSessionSave) {
					log.Printf("iCloud Web 会话保活: %v", err)
				}
			}
		}
	}
}

package account

import (
	"context"
	"errors"
	"maps"
	"path/filepath"
	"testing"
	"time"

	"icloud-hme/internal/hme"
	"icloud-hme/internal/websession"
)

const token = "X-APPLE-WEBAUTH-TOKEN"

func seeded(t *testing.T) *Manager {
	t.Helper()
	m, err := NewManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	m.accounts["id"] = &Account{ID: "id", Status: "active", Host: "icloud.com.cn", Proxy: "http://example.invalid:8080", Cookies: map[string]string{token: "old", "obsolete": "value"}, AppPassword: "imap-secret"}
	if err = m.save(); err != nil {
		t.Fatal(err)
	}
	return m
}
func TestCheckRotationRestartAndBackoff(t *testing.T) {
	m := seeded(t)
	ctx := context.Background()
	m.probe = func(_ context.Context, a *Account) (*hme.AccountInfo, error) {
		if a.Host != "icloud.com.cn" || a.Proxy != "http://example.invalid:8080" {
			t.Fatal("lost account routing")
		}
		a.Cookies[token] = "new"
		delete(a.Cookies, "obsolete")
		return &hme.AccountInfo{DSID: "1"}, nil
	}
	sum, err := m.CheckWebSession(ctx, "id")
	if err != nil || sum.WebSession.State != "valid" || sum.WebSession.LastRotation == "" || sum.WebSession.LastSuccess == "" {
		t.Fatalf("rotation not recorded: %+v %v", sum, err)
	}
	restored, err := NewManager(m.dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	a, _ := restored.GetAccount("id")
	if !maps.Equal(a.Cookies, map[string]string{token: "new"}) || a.WebSession != sum.WebSession || due(a, 6*time.Hour, time.Now()) {
		t.Fatal("rotation/deletion or schedule not preserved across restart")
	}
	m.probe = func(_ context.Context, a *Account) (*hme.AccountInfo, error) {
		a.Cookies[token] = "error-page"
		return nil, websession.HTTPError(503)
	}
	for n := 1; n <= 2; n++ {
		sum, err = m.CheckWebSession(ctx, "id")
		a, _ = m.GetAccount("id")
		last, _ := time.Parse(time.RFC3339, a.WebSession.LastCheck)
		delay := time.Duration(1<<(n-1)) * 5 * time.Minute
		if err != nil || sum.WebSession.State != "retry" || sum.WebSession.LastSuccess == "" || a.Cookies[token] != "new" || due(a, 6*time.Hour, last.Add(delay-time.Second)) || !due(a, 6*time.Hour, last.Add(delay)) {
			t.Fatalf("transient #%d did not preserve credentials and back off: %+v %v", n, sum, err)
		}
	}
	m.probe = func(context.Context, *Account) (*hme.AccountInfo, error) { return nil, websession.ErrExpired }
	sum, err = m.CheckWebSession(ctx, "id")
	a, _ = m.GetAccount("id")
	if err != nil || sum.WebSession.State != "reauth" || due(a, time.Hour, time.Now().Add(24*time.Hour)) || !sum.HasAppPassword || sum.Status != "active" {
		t.Fatalf("revocation should pause only Web checks: %+v %v", sum, err)
	}
}
func TestLateCheckCannotOverwriteNewCredentialsOrStatus(t *testing.T) {
	m := seeded(t)
	ctx := context.Background()
	entered, release := make(chan struct{}), make(chan struct{})
	m.probe = func(_ context.Context, a *Account) (*hme.AccountInfo, error) {
		if a.Cookies[token] == "old" {
			close(entered)
			<-release
			a.Cookies[token] = "stale"
			return nil, websession.ErrExpired
		}
		return &hme.AccountInfo{DSID: "1"}, nil
	}
	result := make(chan error, 1)
	go func() { _, err := m.CheckWebSession(ctx, "id"); result <- err }()
	<-entered
	if _, err := m.CheckWebSession(ctx, "id"); !errors.Is(err, ErrSessionBusy) {
		t.Fatalf("duplicate check: %v", err)
	}
	err := m.UpdateCookies("id", map[string]string{token: "manual"})
	close(release)
	if err != nil {
		t.Fatal(err)
	}
	if err = <-result; !errors.Is(err, ErrSessionChanged) {
		t.Fatal(err)
	}
	a, _ := m.GetAccount("id")
	if a.Cookies[token] != "manual" || a.WebSession.State != "valid" || a.WebSession.LastRotation != "" {
		t.Fatal("late operation replaced live session")
	}
}
func TestInvalidReplacementAndWriteFailureAreNonDestructive(t *testing.T) {
	m := seeded(t)
	before, _ := m.GetAccount("id")
	m.probe = func(context.Context, *Account) (*hme.AccountInfo, error) { return nil, websession.ErrExpired }
	if err := m.UpdateCookies("id", map[string]string{token: "bad"}); !errors.Is(err, ErrInvalidReplacement) {
		t.Fatal(err)
	}
	m.probe = func(_ context.Context, a *Account) (*hme.AccountInfo, error) {
		a.Cookies[token] = "new"
		return &hme.AccountInfo{}, nil
	}
	m.dataFile = filepath.Join(m.dataDir, "missing", "accounts.json")
	if _, err := m.CheckWebSession(context.Background(), "id"); !errors.Is(err, ErrSessionSave) {
		t.Fatal(err)
	}
	after, _ := m.GetAccount("id")
	if !maps.Equal(before.Cookies, after.Cookies) || before.WebSession != after.WebSession {
		t.Fatal("failed write published state")
	}
	restored, err := NewManager(m.dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	a, _ := restored.GetAccount("id")
	if !maps.Equal(a.Cookies, before.Cookies) {
		t.Fatal("failed write damaged original file")
	}
}
func TestReloadAndRegionChangeInvalidateBusinessWriteback(t *testing.T) {
	for _, change := range []string{"host", "proxy", "reload", "delete"} {
		t.Run(change, func(t *testing.T) {
			m := seeded(t)
			err := m.WithHME("id", func(c *hme.Client) error {
				c.Cookies[token] = "stale"
				switch change {
				case "host":
					host := "icloud.com"
					_, err := m.UpdateMetadata("id", UpdateAccountInput{Host: &host})
					return err
				case "proxy":
					_, err := m.UpdateProxy("id", "")
					return err
				case "reload":
					return m.Reload()
				default:
					m.RemoveAccount("id")
					return nil
				}
			})
			if !errors.Is(err, ErrSessionChanged) {
				t.Fatal(err)
			}
			if a, ok := m.GetAccount("id"); ok && a.Cookies[token] != "old" {
				t.Fatal("stale credential written")
			}
		})
	}
}
func TestWorkerSelectsOnlyDueAccountsAndStops(t *testing.T) {
	m := seeded(t)
	for _, id := range []string{"idle", "fresh", "expired", "imap"} {
		a := copyAccount(m.accounts["id"])
		a.ID = id
		m.accounts[id] = a
	}
	m.accounts["fresh"].LastValidated = time.Now().UTC().Format(time.RFC3339)
	m.accounts["expired"].WebSession.State = "reauth"
	m.accounts["imap"].Cookies = nil
	seen := make(chan string, 4)
	m.probe = func(_ context.Context, a *Account) (*hme.AccountInfo, error) {
		seen <- a.ID
		return &hme.AccountInfo{}, nil
	}
	ticks := make(chan time.Time)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); m.runKeepalive(ctx, time.Hour, ticks) }()
	for _, id := range []string{"id", "idle"} {
		ticks <- time.Now()
		select {
		case got := <-seen:
			if got != id {
				t.Fatalf("want %s got %s", id, got)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("no scheduled check")
		}
	}
	ticks <- time.Now()
	cancel()
	<-done
	if len(seen) != 0 {
		t.Fatal("unexpected extra probe")
	}
	m.RunKeepalive(context.Background(), 0)
}

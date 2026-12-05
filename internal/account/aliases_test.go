package account

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"icloud-hme/internal/hme"
)

func TestAliasCountsUseSuccessfulListNotDeltas(t *testing.T) {
	m := seeded(t)
	m.accounts["id"].AliasActive = 1
	m.accounts["id"].AliasTotal = 1
	for _, tc := range []struct {
		list []hme.Alias
		want int
	}{{[]hme.Alias{{Active: true}, {Active: false}, {Active: true}}, 2}, {[]hme.Alias{{Active: false}, {Active: false}, {Active: true}}, 1}, {[]hme.Alias{}, 0}} {
		err := m.withHME("id", func(_ *hme.Client, a *Account) error {
			_, err := a.syncAliasCounts(func() ([]hme.Alias, error) { return tc.list, nil })
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := m.Reload(); err != nil {
			t.Fatal(err)
		}
		a, _ := m.GetAccount("id")
		if a.AliasTotal != len(tc.list) || a.AliasActive != tc.want || a.AliasesSyncedAt == "" {
			t.Fatalf("wrong persisted counts: %+v", a.Summary())
		}
	}
}

func TestFailedListAndMutationRecount(t *testing.T) {
	// Reject every Apple request locally; neither the test nor keepalive contacts Apple.
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusForbidden) }))
	defer proxy.Close()
	m := seeded(t)
	a := m.accounts["id"]
	a.Proxy = proxy.URL
	a.AliasActive, a.AliasTotal, a.AliasesSyncedAt = 1, 3, "2026-01-01T00:00:00Z"
	if _, err := m.ListAliases("id"); err == nil {
		t.Fatal("expected list failure")
	}
	reject := errors.New("mutation rejected")
	if err := m.MutateAliases("id", func(*hme.Client) error { return reject }); !errors.Is(err, reject) {
		t.Fatal(err)
	}
	if a.AliasTotal != 3 || a.AliasesSyncedAt == "" {
		t.Fatal("failure overwrote cached counts")
	}
	if err := m.MutateAliases("id", func(*hme.Client) error { return nil }); err != nil {
		t.Fatalf("successful mutation reported as failed: %v", err)
	}
	if err := m.Reload(); err != nil {
		t.Fatal(err)
	}
	a, _ = m.GetAccount("id")
	if a.AliasesSyncedAt != "" || a.AliasTotal != 3 {
		t.Fatal("failed recount should mark previous snapshot pending, not zero it")
	}
}

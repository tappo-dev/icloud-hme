package account

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestClearMailboxOnlyRemovesExternalConfiguration(t *testing.T) {
	m := seeded(t)
	a := m.accounts["id"]
	a.ICloudEmail = "owner@icloud.com"
	a.AliasActive = 2
	a.Mailbox = &MailboxConfig{Email: "external@example.test", Password: "external-test-secret"}
	m.accounts["other"] = &Account{ID: "other", Mailbox: &MailboxConfig{Email: "other@example.test", Password: "other-secret"}}
	if err := m.save(); err != nil {
		t.Fatal(err)
	}
	before := a.mailboxRevision
	for i := 0; i < 2; i++ {
		sum, err := m.ClearMailbox(a.ID)
		if err != nil || sum.Mailbox != nil || !sum.HasCookies || !sum.HasAppPassword || sum.AliasActive != 2 {
			t.Fatalf("detach #%d: %+v %v", i, sum, err)
		}
	}
	// A verification already in flight may not silently reattach the old mailbox.
	if _, err := m.commitVerifiedMailbox(a.ID, a, before, &MailboxConfig{Email: "stale@example.test"}); !errors.Is(err, ErrMailboxChanged) {
		t.Fatalf("late attach: %v", err)
	}
	if _, err := m.ClearMailbox("missing"); !errors.Is(err, ErrAccountMissing) {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(m.dataFile)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "external-test-secret") {
		t.Fatal("detached credential persisted")
	}
	restored, err := NewManager(m.dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	reload, _ := restored.GetAccount(a.ID)
	if reload.Mailbox != nil || reload.Cookies[token] != "old" || reload.AppPassword != "imap-secret" {
		t.Fatal("unrelated credentials changed")
	}
	email, _, err := restored.imapCreds(a.ID)
	if err != nil || email != "owner@icloud.com" {
		t.Fatal("default IMAP credentials unavailable")
	}
	other, _ := restored.GetAccount("other")
	if other.Mailbox == nil || other.Mailbox.Email != "other@example.test" {
		t.Fatal("changed other account")
	}
}

func TestClearMailboxRollsBackOnSaveFailure(t *testing.T) {
	m := seeded(t)
	a := m.accounts["id"]
	a.Mailbox = &MailboxConfig{Email: "kept@example.test", Password: "keep"}
	if err := m.save(); err != nil {
		t.Fatal(err)
	}
	m.dataFile = filepath.Join(m.dataDir, "nonexistent", "accounts.json")
	if _, err := m.ClearMailbox(a.ID); !errors.Is(err, ErrMailboxSave) {
		t.Fatal(err)
	}
	if a.Mailbox == nil || a.Mailbox.Password != "keep" {
		t.Fatal("lost configuration on save failure")
	}
}

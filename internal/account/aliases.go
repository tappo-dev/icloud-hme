package account

import (
	"time"

	"icloud-hme/internal/hme"
)

// syncAliasCounts runs on a private snapshot. A failed list is not a list with zero aliases.
func (a *Account) syncAliasCounts(list func() ([]hme.Alias, error)) ([]hme.Alias, error) {
	aliases, err := list()
	if err != nil {
		return nil, err
	}
	active := 0
	for _, alias := range aliases {
		if alias.Active {
			active++
		}
	}
	a.AliasActive, a.AliasTotal, a.AliasesSyncedAt = active, len(aliases), time.Now().UTC().Format(time.RFC3339)
	return aliases, nil
}

func (m *Manager) ListAliases(id string) ([]hme.Alias, error) {
	var aliases []hme.Alias
	err := m.withHME(id, func(c *hme.Client, a *Account) error {
		var err error
		aliases, err = a.syncAliasCounts(c.ListAliases)
		return err
	})
	return aliases, err
}

// A mutation may already have taken effect even if recounting fails. Never tell the
// caller to retry a successful create/delete just because the cached count is stale.
func (m *Manager) MutateAliases(id string, mutation func(*hme.Client) error) error {
	return m.withHME(id, func(c *hme.Client, a *Account) error {
		if err := mutation(c); err != nil {
			return err
		}
		a.AliasesSyncedAt = ""
		_, _ = a.syncAliasCounts(c.ListAliases)
		return nil
	})
}

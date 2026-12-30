package main

import (
	"github.com/bofengqiye/ocgo-relay/internal/proxy"
)

type keyState struct {
	Keys     []string `json:"keys"`
	Selected []string `json:"selected,omitempty"`
}

type keySet struct {
	accounts []proxy.Account
	selected map[string]bool
}

func cloneSelection(selected map[string]bool) map[string]bool {
	out := make(map[string]bool, len(selected))
	for id, on := range selected {
		if on {
			out[id] = true
		}
	}
	return out
}

func allSelected(accounts []proxy.Account) map[string]bool {
	selected := make(map[string]bool, len(accounts))
	for _, account := range accounts {
		selected[account.ID] = true
	}
	return selected
}

func selectionFromIDs(accounts []proxy.Account, ids []string) map[string]bool {
	valid := make(map[string]bool, len(accounts))
	for _, account := range accounts {
		valid[account.ID] = true
	}
	selected := make(map[string]bool, len(ids))
	for _, id := range ids {
		if valid[id] {
			selected[id] = true
		}
	}
	return selected
}

func normalizeSelection(accounts []proxy.Account, selected map[string]bool) map[string]bool {
	valid := make(map[string]bool, len(accounts))
	for _, account := range accounts {
		if selected[account.ID] {
			valid[account.ID] = true
		}
	}
	if len(valid) == 0 && len(accounts) > 0 {
		valid[accounts[0].ID] = true
	}
	return valid
}

func loadSelection(accounts []proxy.Account, saved []string) map[string]bool {
	if len(saved) == 0 {
		return allSelected(accounts)
	}
	return normalizeSelection(accounts, selectionFromIDs(accounts, saved))
}

func selectedIDs(accounts []proxy.Account, selected map[string]bool) []string {
	ids := make([]string, 0, len(selected))
	for _, account := range accounts {
		if selected[account.ID] {
			ids = append(ids, account.ID)
		}
	}
	return ids
}

func selectedAccounts(accounts []proxy.Account, selected map[string]bool) []proxy.Account {
	pool := make([]proxy.Account, 0, len(selected))
	for _, account := range accounts {
		if selected[account.ID] {
			pool = append(pool, account)
		}
	}
	return pool
}

func selectedCount(accounts []proxy.Account, selected map[string]bool) int {
	count := 0
	for _, account := range accounts {
		if selected[account.ID] {
			count++
		}
	}
	return count
}

func hasAccount(accounts []proxy.Account, accountID string) bool {
	for _, account := range accounts {
		if account.ID == accountID {
			return true
		}
	}
	return false
}

func keyStateFor(accounts []proxy.Account, selected map[string]bool) keyState {
	return keyState{
		Keys:     proxy.KeysFromAccounts(accounts),
		Selected: selectedIDs(accounts, selected),
	}
}

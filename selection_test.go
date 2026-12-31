package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/bofengqiye/ocgo-relay/internal/proxy"
)

func testAccounts() []proxy.Account {
	return proxy.AccountsFromKeys([]string{"oc_sk_key_a", "oc_sk_key_b", "oc_sk_key_c"})
}

func accountIDs(accounts []proxy.Account) []string {
	ids := make([]string, len(accounts))
	for i, account := range accounts {
		ids[i] = account.ID
	}
	return ids
}

func TestLoadSelection(t *testing.T) {
	accounts := testAccounts()
	ids := accountIDs(accounts)

	legacy := loadSelection(accounts, nil)
	for _, id := range ids {
		if !legacy[id] {
			t.Fatalf("legacy load should select all, missing %s", id)
		}
	}

	partial := loadSelection(accounts, []string{ids[0], ids[2], "acct_unknown"})
	if len(partial) != 2 || !partial[ids[0]] || !partial[ids[2]] {
		t.Fatalf("partial selection = %v", partial)
	}

	unknown := loadSelection(accounts, []string{"acct_unknown"})
	if len(unknown) != 1 || !unknown[ids[0]] {
		t.Fatalf("invalid saved selection should keep one routable key: %v", unknown)
	}

	empty := normalizeSelection(accounts, map[string]bool{})
	if len(empty) != 1 || !empty[ids[0]] {
		t.Fatalf("empty selection should select first key: %v", empty)
	}
}

func TestSelectionHelpers(t *testing.T) {
	accounts := testAccounts()
	ids := accountIDs(accounts)
	selected := map[string]bool{ids[2]: true, ids[0]: true}

	active := selectedAccounts(accounts, selected)
	if len(active) != 2 || active[0].ID != ids[0] || active[1].ID != ids[2] {
		t.Fatalf("selectedAccounts = %+v", active)
	}
	if got := selectedIDs(accounts, selected); len(got) != 2 || got[0] != ids[0] || got[1] != ids[2] {
		t.Fatalf("selectedIDs = %v", got)
	}
	if got := selectedCount(accounts, selected); got != 2 {
		t.Fatalf("selectedCount = %d", got)
	}
	state := keyStateFor(accounts, selected)
	if len(state.Keys) != 3 || len(state.Selected) != 2 || state.Selected[0] != ids[0] || state.Selected[1] != ids[2] {
		t.Fatalf("keyStateFor = %+v", state)
	}
}

func TestParseKeyState(t *testing.T) {
	legacy, err := parseKeyState(` [" oc_sk_key_a ", "oc_sk_key_b", "oc_sk_key_a"] `)
	if err != nil {
		t.Fatalf("legacy parse: %v", err)
	}
	if len(legacy.Keys) != 2 || legacy.Keys[0] != "oc_sk_key_a" || legacy.Keys[1] != "oc_sk_key_b" {
		t.Fatalf("legacy keys = %v", legacy.Keys)
	}
	if len(legacy.Selected) != 0 {
		t.Fatalf("legacy selected = %v, want nil (select all)", legacy.Selected)
	}

	current, err := parseKeyState(`{"keys":["oc_sk_key_a","oc_sk_key_b"],"selected":["acct_a"]}`)
	if err != nil {
		t.Fatalf("current parse: %v", err)
	}
	if len(current.Keys) != 2 || len(current.Selected) != 1 || current.Selected[0] != "acct_a" {
		t.Fatalf("current state = %+v", current)
	}

	if _, err := parseKeyState(`{`); err == nil {
		t.Fatal("malformed state should fail")
	}
}

func TestSelectionFileRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "selection.json")
	if ids, ok := readSelectionFile(path); ok || ids != nil {
		t.Fatalf("missing selection file = %v ok=%v", ids, ok)
	}
	want := []string{"acct_a", "acct_c"}
	if err := writeSelectionFile(path, want); err != nil {
		t.Fatalf("writeSelectionFile: %v", err)
	}
	got, ok := readSelectionFile(path)
	if !ok || len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("readSelectionFile = %v ok=%v, want %v", got, ok, want)
	}
	if err := os.WriteFile(path, []byte(`not-json`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := readSelectionFile(path); ok {
		t.Fatal("malformed selection file should be ignored")
	}
}

package proxy

import (
	"fmt"
	"path/filepath"
	"sync"
	"testing"
)

type memoryBindings struct {
	bindings map[string]string
	saves    int
	loadErr  error
	saveErr  error
}

func (m *memoryBindings) Load() (map[string]string, error) {
	if m.loadErr != nil {
		return nil, m.loadErr
	}
	out := map[string]string{}
	for session, accountID := range m.bindings {
		out[session] = accountID
	}
	return out, nil
}

func (m *memoryBindings) Save(bindings map[string]string) error {
	if m.saveErr != nil {
		return m.saveErr
	}
	m.bindings = map[string]string{}
	for session, accountID := range bindings {
		m.bindings[session] = accountID
	}
	m.saves++
	return nil
}

func testAccounts() []Account {
	return []Account{
		{ID: "acct_a", APIKey: "oc_sk_key_a"},
		{ID: "acct_b", APIKey: "oc_sk_key_b"},
	}
}

func TestRouterSticksAndPersists(t *testing.T) {
	store := &memoryBindings{}
	router := NewRouter(store, nil)
	router.SetAccounts(testAccounts())

	first, ok := router.Resolve("session-1")
	if !ok {
		t.Fatal("Resolve returned no account")
	}
	again, ok := router.Resolve("session-1")
	if !ok || again.ID != first.ID {
		t.Fatalf("same sticky key moved from %q to %q", first.ID, again.ID)
	}
	if store.saves != 1 {
		t.Fatalf("saves = %d, want 1", store.saves)
	}

	reloaded := NewRouter(store, nil)
	reloaded.SetAccounts(testAccounts())
	restored, ok := reloaded.Resolve("session-1")
	if !ok || restored.ID != first.ID {
		t.Fatalf("restored account = %q, want %q", restored.ID, first.ID)
	}

	extended := append(testAccounts(), Account{ID: "acct_c", APIKey: "oc_sk_key_c"})
	router.SetAccounts(extended)
	still, _ := router.Resolve("session-1")
	if still.ID != first.ID {
		t.Fatalf("adding an account moved existing session: %q -> %q", first.ID, still.ID)
	}

	remaining := make([]Account, 0, len(extended)-1)
	for _, account := range extended {
		if account.ID != first.ID {
			remaining = append(remaining, account)
		}
	}
	router.SetAccounts(remaining)
	rebound, ok := router.Resolve("session-1")
	if !ok || rebound.ID == first.ID || rebound.ID == "" {
		t.Fatalf("removing bound account should rebind, got %q", rebound.ID)
	}
}

func TestRouterDistributesNewSessions(t *testing.T) {
	router := NewRouter(&memoryBindings{}, nil)
	router.SetAccounts(testAccounts())
	counts := map[string]int{}
	for i := 0; i < 100; i++ {
		account, ok := router.Resolve("session-" + string(rune('a'+i%26)) + "-" + string(rune('0'+i/26)))
		if !ok {
			t.Fatal("Resolve returned no account")
		}
		counts[account.ID]++
	}
	if counts["acct_a"] != 50 || counts["acct_b"] != 50 {
		t.Fatalf("round robin counts = %v, want 50/50", counts)
	}
}

func TestRouterConcurrentNewSessionsPersist(t *testing.T) {
	store := &memoryBindings{}
	router := NewRouter(store, nil)
	router.SetAccounts(testAccounts())
	const workers = 64
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			if _, ok := router.Resolve(fmt.Sprintf("session-%d", i)); !ok {
				t.Errorf("Resolve(session-%d) failed", i)
			}
		}(i)
	}
	close(start)
	wg.Wait()
	bindings := router.Bindings()
	if len(bindings) != workers {
		t.Fatalf("bindings = %d, want %d", len(bindings), workers)
	}
	if len(store.bindings) != workers {
		t.Fatalf("persisted bindings = %d, want %d", len(store.bindings), workers)
	}
}

func TestRouterEmptyStickyDoesNotBind(t *testing.T) {
	store := &memoryBindings{}
	router := NewRouter(store, nil)
	router.SetAccounts(testAccounts())
	account, ok := router.Resolve("")
	if !ok || account.ID != "acct_a" {
		t.Fatalf("empty sticky account = %q, want acct_a", account.ID)
	}
	if len(router.Bindings()) != 0 || store.saves != 0 {
		t.Fatalf("empty sticky should not create a binding: %v saves=%d", router.Bindings(), store.saves)
	}
}

func TestFileBindingStoreRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "bindings.json")
	store := FileBindingStore{Path: path}
	loaded, err := store.Load()
	if err != nil || len(loaded) != 0 {
		t.Fatalf("missing file load = %v err=%v", loaded, err)
	}
	want := map[string]string{"session-1": "acct_a", "session-2": "acct_b"}
	if err := store.Save(want); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, err := store.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(got) != len(want) || got["session-1"] != "acct_a" || got["session-2"] != "acct_b" {
		t.Fatalf("loaded = %v, want %v", got, want)
	}
}

func TestAccountHelpers(t *testing.T) {
	accounts := AccountsFromKeys([]string{" oc_sk_a ", "oc_sk_b", "oc_sk_a", ""})
	if len(accounts) != 2 {
		t.Fatalf("accounts = %+v", accounts)
	}
	if accounts[0].ID != AccountID("oc_sk_a") {
		t.Fatalf("account id = %q", accounts[0].ID)
	}
	keys := KeysFromAccounts(accounts)
	if len(keys) != 2 || keys[0] != "oc_sk_a" || keys[1] != "oc_sk_b" {
		t.Fatalf("keys = %v", keys)
	}
}

func TestAccountSuffix(t *testing.T) {
	if got := (Account{APIKey: "oc_sk_1234567890abcd"}).Suffix(); got != "…abcd" {
		t.Errorf("Suffix = %q", got)
	}
	if got := (Account{APIKey: "abc"}).Suffix(); got != "…abc" {
		t.Errorf("short Suffix = %q", got)
	}
}

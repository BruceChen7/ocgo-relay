package proxy

import (
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

type memoryBindings struct {
	mu       sync.Mutex
	bindings map[string]string
	saves    int
	loadErr  error
	saveErr  error
}

func (m *memoryBindings) Load() (map[string]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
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
	m.mu.Lock()
	defer m.mu.Unlock()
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

func (m *memoryBindings) counts() (bindings int, saves int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.bindings), m.saves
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
	router.Flush()
	if _, saves := store.counts(); saves != 1 {
		t.Fatalf("saves = %d, want 1", saves)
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
	router.Flush()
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
	router.Flush()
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
	router.Flush()
	bindings := router.Bindings()
	if len(bindings) != workers {
		t.Fatalf("bindings = %d, want %d", len(bindings), workers)
	}
	if persisted, _ := store.counts(); persisted != workers {
		t.Fatalf("persisted bindings = %d, want %d", persisted, workers)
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
	if len(router.Bindings()) != 0 {
		t.Fatalf("empty sticky should not create a binding: %v", router.Bindings())
	}
	router.Flush()
	if _, saves := store.counts(); saves != 0 {
		t.Fatalf("empty sticky should not persist: saves=%d", saves)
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

func TestRouterBindingTTLExpires(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	router := NewRouter(nil, nil)
	router.now = func() time.Time { return now }
	router.ttl = time.Hour
	router.SetAccounts(testAccounts())

	first, ok := router.Resolve("session-ttl")
	if !ok || first.ID != "acct_a" {
		t.Fatalf("first account = %q, want acct_a", first.ID)
	}
	now = now.Add(30 * time.Minute)
	if again, _ := router.Resolve("session-ttl"); again.ID != first.ID {
		t.Fatalf("active session moved after 30m: %q", again.ID)
	}
	now = now.Add(40 * time.Minute)
	if still, _ := router.Resolve("session-ttl"); still.ID != first.ID {
		t.Fatalf("touched session expired too early: %q", still.ID)
	}
	now = now.Add(61 * time.Minute)
	if got := len(router.Bindings()); got != 0 {
		t.Fatalf("expired binding still visible: %d", got)
	}
	rebound, ok := router.Resolve("session-ttl")
	if !ok || rebound.ID == first.ID {
		t.Fatalf("expired session should rebind to another key, got %q", rebound.ID)
	}
	if got := len(router.Bindings()); got != 1 {
		t.Fatalf("bindings after expiry = %d, want 1", got)
	}
}

func TestRouterBindingCapEvictsOldest(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	router := NewRouter(nil, nil)
	router.now = func() time.Time {
		now = now.Add(time.Millisecond)
		return now
	}
	router.ttl = 0
	router.maxBindings = 3
	router.SetAccounts(testAccounts())

	for _, session := range []string{"s1", "s2", "s3", "s1", "s4"} {
		if _, ok := router.Resolve(session); !ok {
			t.Fatalf("Resolve(%q) failed", session)
		}
	}
	bindings := router.Bindings()
	if len(bindings) != 3 {
		t.Fatalf("bindings = %d, want cap 3", len(bindings))
	}
	if _, ok := bindings["s2"]; ok {
		t.Fatal("oldest untouched binding s2 should be evicted")
	}
	for _, session := range []string{"s1", "s3", "s4"} {
		if _, ok := bindings[session]; !ok {
			t.Fatalf("recent binding %q should remain", session)
		}
	}
}

func TestRouterPersistenceCoalesces(t *testing.T) {
	store := &memoryBindings{}
	router := NewRouter(store, nil)
	router.persistDelay = time.Hour
	router.SetAccounts(testAccounts())

	for i := 0; i < 50; i++ {
		router.Resolve(fmt.Sprintf("session-%d", i))
	}
	if _, saves := store.counts(); saves != 0 {
		t.Fatalf("new bindings should not save synchronously, saves=%d", saves)
	}
	router.Flush()
	persisted, saves := store.counts()
	if saves != 1 || persisted != 50 {
		t.Fatalf("after flush: bindings=%d saves=%d, want 50/1", persisted, saves)
	}
	router.Resolve("session-extra")
	router.Flush()
	persisted, saves = store.counts()
	if saves != 2 || persisted != 51 {
		t.Fatalf("after second flush: bindings=%d saves=%d, want 51/2", persisted, saves)
	}
}

func TestRouterDefaultBindingPolicy(t *testing.T) {
	router := NewRouter(nil, nil)
	if router.ttl != 12*time.Hour {
		t.Fatalf("default binding TTL = %v, want 12h", router.ttl)
	}
	if router.maxBindings != 4096 {
		t.Fatalf("default max bindings = %d, want 4096", router.maxBindings)
	}
}

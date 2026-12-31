package proxy

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type Account struct {
	ID     string
	APIKey string
}

func (a Account) Suffix() string {
	key := strings.TrimSpace(a.APIKey)
	if len(key) <= 4 {
		return "…" + key
	}
	return "…" + key[len(key)-4:]
}

func AccountID(apiKey string) string {
	sum := sha256.Sum256([]byte(NormalizeAPIKey(apiKey)))
	return "acct_" + hex.EncodeToString(sum[:4])
}

func NewAccount(apiKey string) Account {
	key := NormalizeAPIKey(apiKey)
	return Account{ID: AccountID(key), APIKey: key}
}

func AccountsFromKeys(keys []string) []Account {
	accounts := make([]Account, 0, len(keys))
	seen := map[string]bool{}
	for _, raw := range keys {
		key := NormalizeAPIKey(raw)
		if key == "" {
			continue
		}
		id := AccountID(key)
		if seen[id] {
			continue
		}
		seen[id] = true
		accounts = append(accounts, Account{ID: id, APIKey: key})
	}
	return accounts
}

func KeysFromAccounts(accounts []Account) []string {
	keys := make([]string, 0, len(accounts))
	for _, account := range accounts {
		if key := NormalizeAPIKey(account.APIKey); key != "" {
			keys = append(keys, key)
		}
	}
	return keys
}

const (
	defaultMaxBindings  = 4096
	defaultBindingTTL   = 12 * time.Hour
	bindingPersistDelay = 500 * time.Millisecond
)

var (
	ErrNoAccounts     = errors.New("no accounts")
	ErrAllRateLimited = errors.New("all accounts rate-limited")
)

type BindingStore interface {
	Load() (map[string]string, error)
	Save(map[string]string) error
}

type FileBindingStore struct {
	Path string
}

func (s FileBindingStore) Load() (map[string]string, error) {
	if s.Path == "" {
		return map[string]string{}, nil
	}
	data, err := os.ReadFile(s.Path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	bindings := map[string]string{}
	if len(data) == 0 {
		return bindings, nil
	}
	if err := json.Unmarshal(data, &bindings); err != nil {
		return nil, err
	}
	if bindings == nil {
		bindings = map[string]string{}
	}
	return bindings, nil
}

func (s FileBindingStore) Save(bindings map[string]string) error {
	if s.Path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(s.Path), 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(bindings)
	if err != nil {
		return err
	}
	tmp := s.Path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.Path)
}

type sessionBinding struct {
	accountID string
	lastUsed  atomic.Int64
}

func newSessionBinding(accountID string, now time.Time) *sessionBinding {
	b := &sessionBinding{accountID: accountID}
	b.lastUsed.Store(now.UnixNano())
	return b
}

type Router struct {
	mu           sync.RWMutex
	saveMu       sync.Mutex
	persistMu    sync.Mutex
	persistTimer *time.Timer
	persistGen   uint64
	accounts     []Account
	byID         map[string]Account
	quotas       map[string]QuotaSnapshot
	bindings     map[string]*sessionBinding
	next         int
	store        BindingStore
	logf         func(format string, args ...any)
	rev          uint64
	savedRev     uint64
	now          func() time.Time
	ttl          time.Duration
	maxBindings  int
	persistDelay time.Duration
}

func NewRouter(store BindingStore, logf func(format string, args ...any)) *Router {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	router := &Router{
		byID:         map[string]Account{},
		quotas:       map[string]QuotaSnapshot{},
		bindings:     map[string]*sessionBinding{},
		store:        store,
		logf:         logf,
		now:          time.Now,
		ttl:          defaultBindingTTL,
		maxBindings:  defaultMaxBindings,
		persistDelay: bindingPersistDelay,
	}
	if store != nil {
		loaded, err := store.Load()
		if err != nil {
			logf("bindings load: %v", err)
		} else {
			now := router.now()
			for session, accountID := range loaded {
				if router.maxBindings > 0 && len(router.bindings) >= router.maxBindings {
					break
				}
				router.bindings[session] = newSessionBinding(accountID, now)
			}
		}
	}
	return router
}

func (r *Router) SetAccounts(accounts []Account) {
	clean := make([]Account, 0, len(accounts))
	seen := map[string]bool{}
	for _, account := range accounts {
		key := strings.TrimSpace(account.APIKey)
		if key == "" {
			continue
		}
		id := account.ID
		if id == "" {
			id = AccountID(key)
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		clean = append(clean, Account{ID: id, APIKey: key})
	}
	sort.Slice(clean, func(i, j int) bool { return clean[i].ID < clean[j].ID })

	r.mu.Lock()
	r.accounts = clean
	r.byID = make(map[string]Account, len(clean))
	for _, account := range clean {
		r.byID[account.ID] = account
	}
	changed := false
	for session, binding := range r.bindings {
		if _, ok := r.byID[binding.accountID]; !ok {
			delete(r.bindings, session)
			changed = true
		}
	}
	if changed {
		r.rev++
	}
	r.mu.Unlock()
	if changed {
		r.schedulePersist()
	}
}

func (r *Router) SetQuotas(quotas map[string]QuotaSnapshot) {
	clean := make(map[string]QuotaSnapshot, len(quotas))
	for id, snapshot := range quotas {
		if snapshot.Quota != nil {
			quota := *snapshot.Quota
			snapshot.Quota = &quota
		}
		clean[id] = snapshot
	}
	r.mu.Lock()
	r.quotas = clean
	r.mu.Unlock()
}

func (r *Router) expired(binding *sessionBinding, nowNano int64) bool {
	return r.ttl > 0 && nowNano-binding.lastUsed.Load() > int64(r.ttl)
}

func (r *Router) pickLocked(now time.Time, advance bool) (Account, error) {
	if len(r.accounts) == 0 {
		return Account{}, ErrNoAccounts
	}
	known := make([]int, 0, len(r.accounts))
	unknown := make([]int, 0, len(r.accounts))
	for i, account := range r.accounts {
		snapshot := r.quotas[account.ID]
		switch quotaSortClass(snapshot, now) {
		case 0:
			known = append(known, i)
		case 1:
			unknown = append(unknown, i)
		}
	}
	pool := known
	bestRolling, bestWeekly, bestMonthly := -1, -1, -1
	if len(pool) > 0 {
		for _, i := range pool {
			q := r.quotas[r.accounts[i].ID].Quota
			if q.Rolling.Remaining > bestRolling ||
				(q.Rolling.Remaining == bestRolling && q.Weekly.Remaining > bestWeekly) ||
				(q.Rolling.Remaining == bestRolling && q.Weekly.Remaining == bestWeekly && q.Monthly.Remaining > bestMonthly) {
				bestRolling = q.Rolling.Remaining
				bestWeekly = q.Weekly.Remaining
				bestMonthly = q.Monthly.Remaining
			}
		}
		tied := make([]int, 0, len(pool))
		for _, i := range pool {
			q := r.quotas[r.accounts[i].ID].Quota
			if q.Rolling.Remaining == bestRolling && q.Weekly.Remaining == bestWeekly && q.Monthly.Remaining == bestMonthly {
				tied = append(tied, i)
			}
		}
		pool = tied
	} else {
		pool = unknown
	}
	if len(pool) == 0 {
		return Account{}, ErrAllRateLimited
	}
	start := r.next % len(r.accounts)
	chosen := pool[0]
	for _, i := range pool {
		if i >= start {
			chosen = i
			break
		}
	}
	if advance {
		r.next = (chosen + 1) % len(r.accounts)
	}
	return r.accounts[chosen], nil
}

func (r *Router) ResolveReason(stickyKey string) (Account, error) {
	stickyKey = strings.TrimSpace(stickyKey)
	now := r.now()
	nowNano := now.UnixNano()
	r.mu.RLock()
	if len(r.accounts) == 0 {
		r.mu.RUnlock()
		return Account{}, ErrNoAccounts
	}
	if stickyKey == "" {
		account, err := r.pickLocked(now, false)
		r.mu.RUnlock()
		return account, err
	}
	if binding, ok := r.bindings[stickyKey]; ok {
		if account, ok := r.byID[binding.accountID]; ok && !r.expired(binding, nowNano) &&
			!r.quotas[account.ID].Blocked(now) {
			binding.lastUsed.Store(nowNano)
			r.mu.RUnlock()
			return account, nil
		}
	}
	r.mu.RUnlock()

	r.mu.Lock()
	if len(r.accounts) == 0 {
		r.mu.Unlock()
		return Account{}, ErrNoAccounts
	}
	now = r.now()
	nowNano = now.UnixNano()
	if binding, ok := r.bindings[stickyKey]; ok {
		if account, ok := r.byID[binding.accountID]; ok && !r.expired(binding, nowNano) &&
			!r.quotas[account.ID].Blocked(now) {
			binding.lastUsed.Store(nowNano)
			r.mu.Unlock()
			return account, nil
		}
	}
	account, err := r.pickLocked(now, true)
	if err != nil {
		r.mu.Unlock()
		return Account{}, err
	}
	if r.maxBindings > 0 {
		for len(r.bindings) >= r.maxBindings {
			if _, bound := r.bindings[stickyKey]; bound {
				break
			}
			if !r.evictOldestLocked() {
				break
			}
		}
	}
	r.bindings[stickyKey] = newSessionBinding(account.ID, now)
	r.rev++
	r.mu.Unlock()
	r.schedulePersist()
	return account, nil
}

func (r *Router) Resolve(stickyKey string) (Account, bool) {
	account, err := r.ResolveReason(stickyKey)
	return account, err == nil
}

func (r *Router) evictOldestLocked() bool {
	oldestKey := ""
	var oldest int64
	found := false
	for session, binding := range r.bindings {
		lastUsed := binding.lastUsed.Load()
		if !found || lastUsed < oldest {
			oldest = lastUsed
			oldestKey = session
			found = true
		}
	}
	if !found {
		return false
	}
	delete(r.bindings, oldestKey)
	r.rev++
	return true
}

func (r *Router) Bindings() map[string]string {
	nowNano := r.now().UnixNano()
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make(map[string]string, len(r.bindings))
	for session, binding := range r.bindings {
		if r.expired(binding, nowNano) {
			continue
		}
		out[session] = binding.accountID
	}
	return out
}

func (r *Router) schedulePersist() {
	if r.store == nil {
		return
	}
	r.persistMu.Lock()
	defer r.persistMu.Unlock()
	if r.persistTimer != nil {
		return
	}
	r.persistGen++
	gen := r.persistGen
	delay := r.persistDelay
	if delay <= 0 {
		delay = bindingPersistDelay
	}
	r.persistTimer = time.AfterFunc(delay, func() {
		r.persistMu.Lock()
		if r.persistGen != gen {
			r.persistMu.Unlock()
			return
		}
		r.persistTimer = nil
		r.persistMu.Unlock()
		r.persistNow()
	})
}

func (r *Router) Flush() {
	if r.store == nil {
		return
	}
	r.persistMu.Lock()
	if r.persistTimer != nil {
		r.persistTimer.Stop()
		r.persistTimer = nil
	}
	r.persistGen++
	r.persistMu.Unlock()
	r.persistNow()
}

func (r *Router) persistNow() {
	if r.store == nil {
		return
	}
	r.saveMu.Lock()
	defer r.saveMu.Unlock()
	r.mu.RLock()
	if r.rev <= r.savedRev {
		r.mu.RUnlock()
		return
	}
	rev := r.rev
	nowNano := r.now().UnixNano()
	snapshot := make(map[string]string, len(r.bindings))
	for session, binding := range r.bindings {
		if r.expired(binding, nowNano) {
			continue
		}
		snapshot[session] = binding.accountID
	}
	r.mu.RUnlock()
	if err := r.store.Save(snapshot); err != nil {
		r.logf("bindings save: %v", err)
		return
	}
	r.mu.Lock()
	if rev > r.savedRev {
		r.savedRev = rev
	}
	r.mu.Unlock()
}

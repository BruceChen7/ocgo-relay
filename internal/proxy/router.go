package proxy

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash/fnv"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

type Account struct {
	ID     string
	APIKey string
}

func AccountID(apiKey string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(apiKey)))
	return "acct_" + hex.EncodeToString(sum[:4])
}

func NewAccount(apiKey string) Account {
	key := strings.TrimSpace(apiKey)
	return Account{ID: AccountID(key), APIKey: key}
}

func AccountsFromKeys(keys []string) []Account {
	accounts := make([]Account, 0, len(keys))
	seen := map[string]bool{}
	for _, raw := range keys {
		key := strings.TrimSpace(raw)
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
		if key := strings.TrimSpace(account.APIKey); key != "" {
			keys = append(keys, key)
		}
	}
	return keys
}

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
	data, err := json.MarshalIndent(bindings, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.Path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.Path)
}

type Router struct {
	mu       sync.Mutex
	accounts []Account
	byID     map[string]Account
	bindings map[string]string
	store    BindingStore
	logf     func(format string, args ...any)
}

func NewRouter(store BindingStore, logf func(format string, args ...any)) *Router {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	router := &Router{
		byID:     map[string]Account{},
		bindings: map[string]string{},
		store:    store,
		logf:     logf,
	}
	if store != nil {
		loaded, err := store.Load()
		if err != nil {
			logf("bindings load: %v", err)
		} else {
			for session, accountID := range loaded {
				router.bindings[session] = accountID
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
	defer r.mu.Unlock()
	r.accounts = clean
	r.byID = make(map[string]Account, len(clean))
	for _, account := range clean {
		r.byID[account.ID] = account
	}
	changed := false
	for session, accountID := range r.bindings {
		if _, ok := r.byID[accountID]; !ok {
			delete(r.bindings, session)
			changed = true
		}
	}
	if changed {
		r.saveLocked()
	}
}

func (r *Router) Resolve(stickyKey string) (Account, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.accounts) == 0 {
		return Account{}, false
	}
	stickyKey = strings.TrimSpace(stickyKey)
	if stickyKey == "" {
		return r.accounts[0], true
	}
	if accountID, ok := r.bindings[stickyKey]; ok {
		if account, ok := r.byID[accountID]; ok {
			return account, true
		}
		delete(r.bindings, stickyKey)
	}
	index := int(hashStickyKey(stickyKey) % uint32(len(r.accounts)))
	account := r.accounts[index]
	r.bindings[stickyKey] = account.ID
	r.saveLocked()
	return account, true
}

func (r *Router) Bindings() map[string]string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[string]string, len(r.bindings))
	for session, accountID := range r.bindings {
		out[session] = accountID
	}
	return out
}

func (r *Router) saveLocked() {
	if r.store == nil {
		return
	}
	snapshot := make(map[string]string, len(r.bindings))
	for session, accountID := range r.bindings {
		snapshot[session] = accountID
	}
	if err := r.store.Save(snapshot); err != nil {
		r.logf("bindings save: %v", err)
	}
}

func hashStickyKey(stickyKey string) uint32 {
	hasher := fnv.New32a()
	_, _ = hasher.Write([]byte(stickyKey))
	return hasher.Sum32()
}

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/bofengqiye/ocgo-relay/internal/proxy"
)

const (
	appTitle            = "OCGo Relay"
	appVersion          = "0.1.0"
	secretAccount       = "opencode-go-accounts-v1"
	legacySecretAccount = "opencode-go-api-key"
	legacyAppID         = "dev.mingchen.ocgorelay"
	consoleURL          = "https://opencode.ai/console"
	panelWidth          = 380
)

type ProxyPhase string

const (
	PhaseLoading  ProxyPhase = "loading"
	PhaseNoKey    ProxyPhase = "no-key"
	PhaseStopped  ProxyPhase = "stopped"
	PhaseStarting ProxyPhase = "starting"
	PhaseRunning  ProxyPhase = "running"
	PhaseStopping ProxyPhase = "stopping"
)

type PanelView string

const (
	ViewHome    PanelView = "home"
	ViewKeyForm PanelView = "key"
)

type ValidationPhase string

const (
	ValidationIdle     ValidationPhase = "idle"
	ValidationChecking ValidationPhase = "checking"
	ValidationOK       ValidationPhase = "ok"
	ValidationFailed   ValidationPhase = "failed"
)

type Validation struct {
	Phase   ValidationPhase
	Message string
}

type controllerConfig struct {
	ListenAddr      string
	UpstreamBaseURL string
	Store           keyStore
	Bindings        proxy.BindingStore
	Validate        func(context.Context, string) (proxy.KeyInfo, error)
	FetchQuota      func(context.Context, string) (proxy.UsageQuota, error)
	LogPath         string
	Logf            func(format string, args ...any)
}

type keyStore interface {
	Load() (keyState, error)
	Save(state keyState) error
}

type secretKeyStore struct {
	secrets       core.Secrets
	selectionPath string
}

func parseKeyState(raw string) (keyState, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return keyState{}, nil
	}
	if strings.HasPrefix(trimmed, "[") {
		var keys []string
		if err := json.Unmarshal([]byte(trimmed), &keys); err != nil {
			return keyState{}, fmt.Errorf("解析已保存的 Key 失败：%w", err)
		}
		return keyState{Keys: normalizeKeys(keys)}, nil
	}
	var state keyState
	if err := json.Unmarshal([]byte(trimmed), &state); err != nil {
		return keyState{}, fmt.Errorf("解析已保存的 Key 失败：%w", err)
	}
	return keyState{Keys: normalizeKeys(state.Keys), Selected: append([]string(nil), state.Selected...)}, nil
}

func (s secretKeyStore) secretSources() []core.Secrets {
	sources := []core.Secrets{s.secrets}
	if s.secrets.Service != "" && s.secrets.Service != legacyAppID {
		legacy := s.secrets
		legacy.Service = legacyAppID
		sources = append(sources, legacy)
	}
	return sources
}

func (s secretKeyStore) Load() (keyState, error) {
	var state keyState
	for index, source := range s.secretSources() {
		raw, ok, err := source.Get(secretAccount)
		if err != nil {
			return keyState{}, err
		}
		if ok && strings.TrimSpace(raw) != "" {
			state, err = parseKeyState(raw)
			if err != nil {
				return keyState{}, err
			}
			if index > 0 {
				_ = s.secrets.Set(secretAccount, raw)
			}
			break
		}
		legacy, legacyOK, err := source.Get(legacySecretAccount)
		if err != nil {
			return keyState{}, err
		}
		if legacyOK {
			keys := normalizeKeys([]string{legacy})
			state = keyState{Keys: keys}
			if index > 0 {
				if data, err := json.Marshal(keys); err == nil {
					_ = s.secrets.Set(secretAccount, string(data))
				}
			}
			break
		}
	}
	if ids, ok := readSelectionFile(s.selectionPath); ok {
		state.Selected = ids
	}
	return state, nil
}

func (s secretKeyStore) Save(state keyState) error {
	keys := normalizeKeys(state.Keys)
	data, err := json.Marshal(keys)
	if err != nil {
		return err
	}
	if err := s.secrets.Set(secretAccount, string(data)); err != nil {
		return err
	}
	_ = s.secrets.Delete(legacySecretAccount)
	return writeSelectionFile(s.selectionPath, state.Selected)
}

func normalizeKeys(keys []string) []string {
	return proxy.KeysFromAccounts(proxy.AccountsFromKeys(keys))
}

func readSelectionFile(path string) ([]string, bool) {
	if path == "" {
		return nil, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	var ids []string
	if err := json.Unmarshal(data, &ids); err != nil {
		return nil, false
	}
	return ids, true
}

func writeSelectionFile(path string, ids []string) error {
	if path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(append([]string(nil), ids...))
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

type Controller struct {
	app      *core.Scope
	cfg      controllerConfig
	proxy    *proxy.Server
	logf     func(format string, args ...any)
	endpoint string

	keys          *core.Signal[keySet]
	quotas        *core.Signal[quotaSet]
	cacheUsage    *core.Signal[cacheHistory]
	phase         *core.Signal[ProxyPhase]
	view          *core.Signal[PanelView]
	validation    *core.Signal[Validation]
	keyDraft      *core.Signal[string]
	keyVisible    *core.Signal[bool]
	keyFocused    *core.Signal[bool]
	launchAtLogin *core.Signal[bool]
	uptime        *core.Signal[string]
	notice        *core.Signal[string]
	copied        *core.Signal[bool]

	baseCtx         context.Context
	baseCancel      context.CancelFunc
	startedUnix     atomic.Int64
	loginTouched    atomic.Bool
	keyGen          atomic.Int64
	quotaRefreshing atomic.Bool
	quotaPending    atomic.Bool

	panel *desktop.Window
	tray  *desktop.Tray
}

func NewController(app *core.Scope, cfg controllerConfig) *Controller {
	if cfg.ListenAddr == "" {
		cfg.ListenAddr = proxy.DefaultListenAddr
	}
	if cfg.UpstreamBaseURL == "" {
		cfg.UpstreamBaseURL = proxy.DefaultUpstreamBaseURL
	}
	if cfg.Validate == nil {
		base := cfg.UpstreamBaseURL
		cfg.Validate = func(ctx context.Context, key string) (proxy.KeyInfo, error) {
			return proxy.ValidateKey(ctx, base, key, nil)
		}
	}
	baseCtx, baseCancel := context.WithCancel(context.Background())
	c := &Controller{
		app:           app,
		cfg:           cfg,
		baseCtx:       baseCtx,
		baseCancel:    baseCancel,
		logf:          cfg.Logf,
		endpoint:      "http://" + cfg.ListenAddr,
		keys:          core.NewSignalFunc(app, keySet{selected: map[string]bool{}}, nil),
		quotas:        core.NewSignalFunc(app, quotaSet{snapshots: map[string]proxy.QuotaSnapshot{}}, nil),
		cacheUsage:    core.NewSignalFunc(app, cacheHistory{}, cacheHistoryEqual),
		phase:         core.NewSignal(app, PhaseLoading),
		view:          core.NewSignal(app, ViewHome),
		validation:    core.NewSignal(app, Validation{Phase: ValidationIdle}),
		keyDraft:      core.NewSignal(app, ""),
		keyVisible:    core.NewSignal(app, false),
		keyFocused:    core.NewSignal(app, false),
		launchAtLogin: core.NewSignal(app, false),
		uptime:        core.NewSignal(app, ""),
		notice:        core.NewSignal(app, ""),
		copied:        core.NewSignal(app, false),
	}
	if c.logf == nil {
		c.logf = func(string, ...any) {}
	}
	server, err := proxy.New(proxy.Config{
		ListenAddr:      cfg.ListenAddr,
		UpstreamBaseURL: cfg.UpstreamBaseURL,
		Bindings:        cfg.Bindings,
		Logf:            c.logf,
		OnPromptCache:   c.recordCacheUsage,
		OnError: func(err error) {
			c.post(func() {
				phase := c.phase.Get()
				if phase != PhaseRunning && phase != PhaseStarting {
					return
				}
				c.startedUnix.Store(0)
				c.uptime.Set("")
				c.phase.Set(PhaseStopped)
				c.notice.Set("代理已停止：" + friendlyListenError(err))
			})
		},
	})
	if err != nil {
		c.logf("init proxy: %v", err)
		c.phase.Set(PhaseNoKey)
		c.notice.Set("代理初始化失败：" + err.Error())
	} else {
		c.proxy = server
	}
	return c
}

func (c *Controller) Start() {
	c.app.Cleanup(c.shutdown)
	desktop.LaunchAtLogin(c.app, func(on bool) {
		c.post(func() {
			if !c.loginTouched.Load() {
				c.launchAtLogin.Set(on)
			}
		})
	})
	go c.loadKey()
	if c.cfg.FetchQuota != nil {
		go c.quotaLoop()
	}
}

func (c *Controller) post(fn func()) { c.app.Post(fn) }

func (c *Controller) shutdown() {
	c.baseCancel()
	if c.proxy != nil {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		_ = c.proxy.Stop(ctx)
		cancel()
	}
}

func (c *Controller) loadKey() {
	state, err := c.cfg.Store.Load()
	c.post(func() {
		if err != nil {
			c.logf("keychain load: %v", err)
			c.phase.Set(PhaseNoKey)
			c.notice.Set("读取钥匙串失败：" + err.Error())
			return
		}
		accounts := proxy.AccountsFromKeys(state.Keys)
		c.applyKeyState(accounts, loadSelection(accounts, state.Selected))
		if len(accounts) == 0 {
			c.phase.Set(PhaseNoKey)
			return
		}
		c.refreshQuotas()
		c.phase.Set(PhaseStopped)
		c.beginStart()
	})
}

func (c *Controller) keySnapshot() keySet {
	state := c.keys.Get()
	return keySet{accounts: state.accounts, selected: state.selected}
}

func (c *Controller) applyKeyState(accounts []proxy.Account, selected map[string]bool) {
	next := keySet{
		accounts: append([]proxy.Account(nil), accounts...),
		selected: normalizeSelection(accounts, selected),
	}
	c.keys.Set(next)
	if c.proxy != nil {
		c.proxy.SetAccounts(selectedAccounts(next.accounts, next.selected))
	}
	c.pruneQuotas()
}

func (c *Controller) saveKeyState(accounts []proxy.Account, selected map[string]bool) bool {
	if err := c.cfg.Store.Save(keyStateFor(accounts, selected)); err != nil {
		c.notice.Set("保存钥匙串失败：" + err.Error())
		return false
	}
	return true
}

func (c *Controller) toggleAccount(accountID string) {
	if c.validation.Get().Phase == ValidationChecking {
		return
	}
	state := c.keySnapshot()
	if !hasAccount(state.accounts, accountID) {
		return
	}
	selected := cloneSelection(state.selected)
	if selected[accountID] {
		if selectedCount(state.accounts, selected) <= 1 {
			return
		}
		delete(selected, accountID)
	} else {
		selected[accountID] = true
	}
	if !c.saveKeyState(state.accounts, selected) {
		return
	}
	c.notice.Set("")
	c.applyKeyState(state.accounts, selected)
}

func (c *Controller) removeAccount(accountID string) {
	current := c.keySnapshot().accounts
	if len(current) <= 1 {
		return
	}
	next := make([]proxy.Account, 0, len(current)-1)
	for _, account := range current {
		if account.ID != accountID {
			next = append(next, account)
		}
	}
	if len(next) == len(current) {
		return
	}
	selected := cloneSelection(c.keySnapshot().selected)
	delete(selected, accountID)
	selected = normalizeSelection(next, selected)
	if !c.saveKeyState(next, selected) {
		return
	}
	c.keyGen.Add(1)
	c.validation.Set(Validation{Phase: ValidationIdle})
	c.notice.Set("")
	c.applyKeyState(next, selected)
}

func (c *Controller) toggleProxy() {
	switch c.phase.Get() {
	case PhaseRunning:
		c.beginStop()
	case PhaseStopped:
		c.beginStart()
	case PhaseNoKey:
		c.openKeyForm()
	}
}

func (c *Controller) onSwitch(on bool) {
	if on {
		c.beginStart()
	} else {
		c.beginStop()
	}
}

func (c *Controller) beginStart() {
	phase := c.phase.Get()
	if phase == PhaseRunning || phase == PhaseStarting || phase == PhaseLoading || phase == PhaseNoKey {
		return
	}
	if c.proxy == nil {
		c.notice.Set("代理初始化失败")
		return
	}
	c.notice.Set("")
	c.phase.Set(PhaseStarting)
	go func() {
		err := c.proxy.Start()
		c.post(func() {
			if err != nil {
				c.phase.Set(PhaseStopped)
				c.notice.Set("启动代理失败：" + friendlyListenError(err))
				return
			}
			if !c.proxy.Running() {
				c.startedUnix.Store(0)
				c.uptime.Set("")
				c.phase.Set(PhaseStopped)
				return
			}
			c.startedUnix.Store(time.Now().Unix())
			c.uptime.Set(formatUptime(0))
			c.phase.Set(PhaseRunning)
		})
	}()
}

func (c *Controller) beginStop() {
	if c.phase.Get() != PhaseRunning || c.proxy == nil {
		return
	}
	c.notice.Set("")
	c.phase.Set(PhaseStopping)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = c.proxy.Stop(ctx)
		c.startedUnix.Store(0)
		c.post(func() {
			c.uptime.Set("")
			c.phase.Set(PhaseStopped)
		})
	}()
}

func (c *Controller) openKeyForm() {
	c.keyGen.Add(1)
	c.keyDraft.Set("")
	c.keyVisible.Set(false)
	c.keyFocused.Set(false)
	c.validation.Set(Validation{Phase: ValidationIdle})
	c.notice.Set("")
	c.view.Set(ViewKeyForm)
}

func (c *Controller) closeKeyForm() {
	c.keyGen.Add(1)
	c.view.Set(ViewHome)
	c.validation.Set(Validation{Phase: ValidationIdle})
	c.keyVisible.Set(false)
}

func (c *Controller) onKeyDraftChange(value string) {
	c.keyDraft.Set(value)
	if c.validation.Get().Phase != ValidationChecking {
		c.validation.Set(Validation{Phase: ValidationIdle})
	}
}

func (c *Controller) submitKey() {
	if c.validation.Get().Phase == ValidationChecking {
		return
	}
	rawDraft := c.keyDraft.Get()
	draft := proxy.NormalizeAPIKey(rawDraft)
	if draft != rawDraft {
		c.keyDraft.Set(draft)
	}
	if draft == "" {
		c.validation.Set(Validation{Phase: ValidationFailed, Message: "请先粘贴 OpenCode Go 密钥"})
		return
	}
	state := c.keySnapshot()
	existing := append([]proxy.Account(nil), state.accounts...)
	existingSelected := cloneSelection(state.selected)
	newAccount := proxy.NewAccount(draft)
	for _, account := range existing {
		if account.ID == newAccount.ID {
			c.validation.Set(Validation{Phase: ValidationFailed, Message: "这个密钥已经添加过了"})
			return
		}
	}
	c.validation.Set(Validation{Phase: ValidationChecking, Message: "正在验证密钥…"})
	gen := c.keyGen.Load()
	go func() {
		ctx, cancel := context.WithTimeout(c.baseCtx, 20*time.Second)
		defer cancel()
		info, err := c.cfg.Validate(ctx, draft)
		if c.baseCtx.Err() != nil || c.keyGen.Load() != gen {
			return
		}
		if err != nil {
			c.logf("key validation failed: %v (len=%d)", err, len(draft))
			c.post(func() {
				if c.keyGen.Load() == gen {
					c.validation.Set(Validation{Phase: ValidationFailed, Message: keyErrorText(err)})
				}
			})
			return
		}
		nextAccounts := append(existing, newAccount)
		nextSelected := cloneSelection(existingSelected)
		nextSelected[newAccount.ID] = true
		if err := c.cfg.Store.Save(keyStateFor(nextAccounts, nextSelected)); err != nil {
			c.logf("key save failed: %v", err)
			c.post(func() {
				if c.keyGen.Load() == gen {
					c.validation.Set(Validation{Phase: ValidationFailed, Message: "保存到钥匙串失败：" + err.Error()})
				}
			})
			return
		}
		if c.baseCtx.Err() != nil || c.keyGen.Load() != gen {
			return
		}
		c.logf("key validated: models=%d len=%d", info.Models, len(draft))
		message := "已验证"
		if info.Models > 0 {
			message = fmt.Sprintf("已验证 · %d 个模型可用", info.Models)
		}
		c.post(func() {
			if c.keyGen.Load() != gen {
				return
			}
			c.applyKeyState(nextAccounts, nextSelected)
			c.refreshQuotas()
			c.validation.Set(Validation{Phase: ValidationOK, Message: message})
			c.keyDraft.Set("")
			c.keyVisible.Set(false)
			c.keyFocused.Set(false)
			c.notice.Set("")
			if len(existing) == 0 {
				c.view.Set(ViewHome)
			}
			phase := c.phase.Get()
			if phase == PhaseNoKey || phase == PhaseLoading || (len(existing) == 0 && phase == PhaseStopped) {
				c.phase.Set(PhaseStopped)
				c.beginStart()
			}
		})
	}()
}

func (c *Controller) copyEndpoint() {
	c.app.SetClipboard(c.endpoint)
	c.copied.Set(true)
	go func() {
		time.Sleep(1500 * time.Millisecond)
		c.post(func() { c.copied.Set(false) })
	}()
}

func (c *Controller) openConsole() {
	c.app.OpenURL(consoleURL, nil)
}

func (c *Controller) openLog() {
	if c.cfg.LogPath == "" {
		return
	}
	if file, err := os.OpenFile(c.cfg.LogPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		_ = file.Close()
	}
	fileURL := (&url.URL{Scheme: "file", Path: c.cfg.LogPath}).String()
	c.app.OpenURL(fileURL, func(opened bool) {
		if !opened {
			desktop.RevealFile(c.app, c.cfg.LogPath, nil)
		}
	})
}

func (c *Controller) toggleLaunchAtLogin() {
	c.loginTouched.Store(true)
	on := !c.launchAtLogin.Get()
	c.launchAtLogin.Set(on)
	desktop.SetLaunchAtLogin(c.app, on)
}

func (c *Controller) quit() {
	c.app.Quit()
}

func (c *Controller) refreshUptime() {
	start := c.startedUnix.Load()
	if start == 0 {
		c.uptime.Set("")
		return
	}
	c.uptime.Set(formatUptime(time.Since(time.Unix(start, 0))))
}

func formatUptime(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	total := int(d / time.Second)
	days := total / 86400
	hours := (total % 86400) / 3600
	minutes := (total % 3600) / 60
	seconds := total % 60
	if days > 0 {
		return fmt.Sprintf("%d 天 %02d 时", days, hours)
	}
	return fmt.Sprintf("%02d:%02d:%02d", hours, minutes, seconds)
}

func maskKey(key string) string {
	key = strings.TrimSpace(key)
	if len(key) <= 4 {
		return "••••"
	}
	if len(key) <= 8 {
		return key[:2] + "…" + key[len(key)-2:]
	}
	return key[:6] + "…" + key[len(key)-4:]
}

func keyErrorText(err error) string {
	switch {
	case errors.Is(err, proxy.ErrInvalidKey):
		return "密钥无效，请检查是否复制完整"
	case errors.Is(err, proxy.ErrNotEntitled):
		return "该密钥没有 OpenCode Go 订阅或额度不可用"
	default:
		return err.Error()
	}
}

func friendlyListenError(err error) string {
	text := strings.ToLower(err.Error())
	if strings.Contains(text, "address already in use") || strings.Contains(text, "only one usage") {
		return "端口已被占用，请关闭占用程序后重试"
	}
	return err.Error()
}

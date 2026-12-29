package main

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/bofengqiye/ocgo-relay/internal/proxy"
)

// TestMain gives the platform the main thread under nsgo test -target.
func TestMain(m *testing.M) { nsgotest.Main(m) }

type fakeStore struct {
	mu      sync.Mutex
	key     string
	has     bool
	saves   int
	loadErr error
	saveErr error
}

func (f *fakeStore) Load() (string, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.key, f.has, f.loadErr
}

func (f *fakeStore) Save(value string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.saveErr != nil {
		return f.saveErr
	}
	f.key = value
	f.has = true
	f.saves++
	return nil
}

func (f *fakeStore) saved() (string, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.key, f.saves
}

type fakeValidator struct {
	mu    sync.Mutex
	calls int
	last  string
	info  proxy.KeyInfo
	err   error
}

func (f *fakeValidator) Validate(_ context.Context, key string) (proxy.KeyInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.last = key
	return f.info, f.err
}

func (f *fakeValidator) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func testControllerConfig(store keyStore, validate func(context.Context, string) (proxy.KeyInfo, error)) controllerConfig {
	return controllerConfig{
		ListenAddr:      "127.0.0.1:0",
		UpstreamBaseURL: "http://127.0.0.1:1",
		Store:           store,
		Validate:        validate,
		Logf:            func(string, ...any) {},
	}
}

func TestFormatUptime(t *testing.T) {
	cases := []struct {
		in   time.Duration
		want string
	}{
		{0, "00:00:00"},
		{65 * time.Second, "00:01:05"},
		{26*time.Hour + 12*time.Minute, "1 天 02 时"},
	}
	for _, tc := range cases {
		if got := formatUptime(tc.in); got != tc.want {
			t.Errorf("formatUptime(%v) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestAddKeyStartsAndControlsProxy(t *testing.T) {
	store := &fakeStore{}
	validator := &fakeValidator{info: proxy.KeyInfo{Models: 34}}
	var ctl *Controller
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		ctl = NewController(cx, testControllerConfig(store, validator.Validate))
		ctl.Start()
		return ctl.panelView(cx)
	}, nsgotest.Size(420, 760))

	app.WaitFor("id:add-key", 2*time.Second)
	if got := app.Find("id:proxy-status").Text; got != "尚未配置密钥" {
		t.Fatalf("initial status = %q", got)
	}

	app.Press("id:add-key")
	app.WaitFor("id:key-input", 2*time.Second)
	app.Type("id:key-input", "oc_sk_test_key")
	app.Press("id:key-save")

	app.WaitUntil(3*time.Second, func() bool {
		return app.Exists("id:proxy-status") && app.Find("id:proxy-status").Text == "代理运行中"
	})
	key, saves := store.saved()
	if key != "oc_sk_test_key" || saves != 1 {
		t.Fatalf("saved key = %q saves=%d", key, saves)
	}
	if validator.count() != 1 || validator.last != "oc_sk_test_key" {
		t.Fatalf("validator calls=%d last=%q", validator.count(), validator.last)
	}
	if ctl.proxy == nil || !ctl.proxy.Running() {
		t.Fatal("proxy should be running")
	}
	if app.Find("id:endpoint-url").Text == "" {
		t.Fatal("endpoint should be visible")
	}

	app.Press("id:proxy-switch")
	app.WaitUntil(3*time.Second, func() bool { return app.Find("id:proxy-status").Text == "代理已停止" })
	if ctl.proxy.Running() {
		t.Fatal("proxy should be stopped")
	}

	app.Press("id:proxy-switch")
	app.WaitUntil(3*time.Second, func() bool { return app.Find("id:proxy-status").Text == "代理运行中" })
	if !ctl.proxy.Running() {
		t.Fatal("proxy should be running again")
	}

	app.Press("id:menu-key")
	app.WaitFor("id:key-input", 2*time.Second)
	app.Press("id:key-close")
	app.WaitFor("id:menu-key", 2*time.Second)
}

func TestSavedKeyAutoStartsProxy(t *testing.T) {
	store := &fakeStore{key: "oc_sk_existing", has: true}
	validator := &fakeValidator{}
	var ctl *Controller
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		ctl = NewController(cx, testControllerConfig(store, validator.Validate))
		ctl.Start()
		return ctl.panelView(cx)
	}, nsgotest.Size(420, 760))

	app.WaitUntil(3*time.Second, func() bool { return app.Find("id:proxy-status").Text == "代理运行中" })
	if validator.count() != 0 {
		t.Errorf("saved key should not be revalidated on launch, calls=%d", validator.count())
	}
	if ctl.proxy == nil || !ctl.proxy.Running() {
		t.Fatal("proxy should auto-start with saved key")
	}
}

func TestInvalidKeyStaysOnForm(t *testing.T) {
	store := &fakeStore{}
	validator := &fakeValidator{err: proxy.ErrInvalidKey}
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		ctl := NewController(cx, testControllerConfig(store, validator.Validate))
		ctl.Start()
		return ctl.panelView(cx)
	}, nsgotest.Size(420, 760))

	app.WaitFor("id:add-key", 2*time.Second)
	app.Press("id:add-key")
	app.WaitFor("id:key-input", 2*time.Second)
	app.Type("id:key-input", "oc_sk_bad")
	app.Press("id:key-save")
	app.WaitUntil(2*time.Second, func() bool {
		return app.Exists("id:key-validation-text") && app.Find("id:key-validation-text").Text != ""
	})
	if !app.Exists("id:key-input") {
		t.Fatal("key form should stay open after failure")
	}
	if _, saves := store.saved(); saves != 0 {
		t.Errorf("invalid key should not be saved, saves=%d", saves)
	}
}

func TestEmptyKeyShowsValidationMessage(t *testing.T) {
	store := &fakeStore{}
	var ctl *Controller
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		ctl = NewController(cx, testControllerConfig(store, (&fakeValidator{}).Validate))
		ctl.Start()
		return ctl.panelView(cx)
	}, nsgotest.Size(420, 760))
	app.WaitFor("id:add-key", 2*time.Second)
	app.Press("id:add-key")
	app.WaitFor("id:key-input", 2*time.Second)
	app.Press("id:key-save")
	app.WaitUntil(2*time.Second, func() bool { return app.Find("id:key-validation-text").Text == "请先粘贴 OpenCode Go 密钥" })
}

func TestTrayOpensPanelAndKeyMenu(t *testing.T) {
	store := &fakeStore{}
	validator := &fakeValidator{info: proxy.KeyInfo{Models: 34}}
	cfg := testControllerConfig(store, validator.Validate)
	cfg.ListenAddr = "127.0.0.1:0"
	opts := []nsgotest.Option{}
	if nsgotest.Target() == "" {
		opts = append(opts, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}))
	}
	app := nsgotest.StartApp(t, func(app *core.Scope) {
		runApp(app, cfg)
	}, opts...)
	app.ClickTray("index:0", core.MouseButtonLeft)
	panel := app.Surface("index:0")
	panel.WaitFor("text:尚未配置密钥", 2*time.Second)

	app.ClickTray("index:0", core.MouseButtonRight)
	app.ChoosePopup("OpenCode Go 密钥…")
	panel.WaitFor("id:key-input", 2*time.Second)
}

func TestLoginMenuRowDoesNotPanic(t *testing.T) {
	store := &fakeStore{key: "oc_sk_existing", has: true}
	validator := &fakeValidator{}
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		ctl := NewController(cx, testControllerConfig(store, validator.Validate))
		ctl.Start()
		return ctl.panelView(cx)
	}, nsgotest.Size(420, 760))
	app.WaitFor("id:menu-login", 2*time.Second)
	app.Press("id:menu-login")
	app.Press("id:menu-login")
	if !app.Exists("id:menu-login") {
		t.Fatal("panel disappeared after toggling login item")
	}
}

func TestStoreSaveErrorShown(t *testing.T) {
	store := &fakeStore{saveErr: errors.New("keychain locked")}
	validator := &fakeValidator{info: proxy.KeyInfo{Models: 34}}
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		ctl := NewController(cx, testControllerConfig(store, validator.Validate))
		ctl.Start()
		return ctl.panelView(cx)
	}, nsgotest.Size(420, 760))
	app.WaitFor("id:add-key", 2*time.Second)
	app.Press("id:add-key")
	app.WaitFor("id:key-input", 2*time.Second)
	app.Type("id:key-input", "oc_sk_test_key")
	app.Press("id:key-save")
	app.WaitUntil(2*time.Second, func() bool {
		return app.Find("id:key-validation-text").Text == "保存到钥匙串失败：keychain locked"
	})
	if !app.Exists("id:key-input") {
		t.Fatal("key form should stay open after save failure")
	}
}

func TestStoreLoadErrorShown(t *testing.T) {
	store := &fakeStore{loadErr: errors.New("keychain denied")}
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		ctl := NewController(cx, testControllerConfig(store, (&fakeValidator{}).Validate))
		ctl.Start()
		return ctl.panelView(cx)
	}, nsgotest.Size(420, 760))
	app.WaitFor("id:notice", 2*time.Second)
	if got := app.Find("id:notice-text").Text; got == "" {
		t.Fatal("notice should mention keychain read failure")
	}
}

func TestKeyErrorTextMapping(t *testing.T) {
	if got := keyErrorText(proxy.ErrInvalidKey); got == "" {
		t.Error("invalid key message is empty")
	}
	if got := keyErrorText(proxy.ErrNotEntitled); got == "" {
		t.Error("not entitled message is empty")
	}
	if got := keyErrorText(errors.New("boom")); got != "boom" {
		t.Errorf("generic message = %q", got)
	}
}

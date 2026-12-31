package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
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
	mu       sync.Mutex
	keys     []string
	selected []string
	saves    int
	loadErr  error
	saveErr  error
}

func (f *fakeStore) Load() (keyState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return keyState{Keys: append([]string(nil), f.keys...), Selected: append([]string(nil), f.selected...)}, f.loadErr
}

func (f *fakeStore) Save(state keyState) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.saveErr != nil {
		return f.saveErr
	}
	f.keys = append([]string(nil), state.Keys...)
	f.selected = append([]string(nil), state.Selected...)
	f.saves++
	return nil
}

func (f *fakeStore) saved() ([]string, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.keys...), f.saves
}

func (f *fakeStore) savedSelected() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.selected...)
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

type authLog struct {
	mu    sync.Mutex
	auths []string
}

func (l *authLog) add(auth string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.auths = append(l.auths, auth)
}

func (l *authLog) last() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.auths) == 0 {
		return ""
	}
	return l.auths[len(l.auths)-1]
}

func newTestUpstream(t *testing.T) (*httptest.Server, *authLog) {
	t.Helper()
	logged := &authLog{}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		logged.add(r.Header.Get("Authorization"))
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	t.Cleanup(upstream.Close)
	return upstream, logged
}

func testConfigWithUpstream(store keyStore, validate func(context.Context, string) (proxy.KeyInfo, error), upstreamURL string) controllerConfig {
	return controllerConfig{
		ListenAddr:      "127.0.0.1:0",
		UpstreamBaseURL: upstreamURL + "/inference/go",
		Store:           store,
		Validate:        validate,
		Logf:            func(string, ...any) {},
	}
}

func sendGatewaySession(t *testing.T, addr, session string) {
	t.Helper()
	body := `{"model":"glm-5.3","messages":[{"role":"user","content":"hello"}]}`
	req, err := http.NewRequest(http.MethodPost, "http://"+addr+"/v1/chat/completions", strings.NewReader(body))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-opencode-session", session)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("gateway request: %v", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("gateway status = %d", resp.StatusCode)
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
	keys, saves := store.saved()
	if len(keys) != 1 || keys[0] != "oc_sk_test_key" || saves != 1 {
		t.Fatalf("saved keys = %v saves=%d", keys, saves)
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
	store := &fakeStore{keys: []string{"oc_sk_existing"}}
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
	if got := len(app.Surfaces()); got != 1 {
		t.Fatalf("surfaces before opening panel = %d, want tray only", got)
	}
	app.ClickTray("index:0", core.MouseButtonLeft)
	panel := app.Surface("id:panel-root")
	panel.WaitFor("text:尚未配置密钥", 2*time.Second)

	app.ClickTray("index:0", core.MouseButtonRight)
	app.ChoosePopup("OpenCode Go 密钥…")
	panel.WaitFor("id:key-input", 2*time.Second)
}

func TestLoginMenuRowDoesNotPanic(t *testing.T) {
	store := &fakeStore{keys: []string{"oc_sk_existing"}}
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

func TestAddSecondKeyAndRemove(t *testing.T) {
	store := &fakeStore{keys: []string{"oc_sk_first_key"}}
	validator := &fakeValidator{info: proxy.KeyInfo{Models: 34}}
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		ctl := NewController(cx, testControllerConfig(store, validator.Validate))
		ctl.Start()
		return ctl.panelView(cx)
	}, nsgotest.Size(420, 900))

	app.WaitUntil(3*time.Second, func() bool {
		return app.Exists("id:proxy-status") && app.Find("id:proxy-status").Text == "代理运行中"
	})
	app.Press("id:menu-key")
	app.WaitFor("id:key-input", 2*time.Second)
	app.Type("id:key-input", "oc_sk_second_key")
	app.Press("id:key-save")
	app.WaitUntil(3*time.Second, func() bool {
		keys, _ := store.saved()
		return len(keys) == 2
	})
	if !app.Exists("id:key-input") {
		t.Fatal("adding another key should stay in the key manager")
	}
	firstID := proxy.AccountID("oc_sk_first_key")
	secondID := proxy.AccountID("oc_sk_second_key")
	if !app.Exists("id:account-key-"+firstID) || !app.Exists("id:account-key-"+secondID) {
		t.Fatal("both account rows should be visible")
	}
	if selected := store.savedSelected(); len(selected) != 2 || selected[0] != firstID || selected[1] != secondID {
		t.Fatalf("new key should be selected by default: %v", selected)
	}
	app.Press("id:account-remove-" + secondID)
	app.WaitUntil(3*time.Second, func() bool {
		keys, _ := store.saved()
		return len(keys) == 1
	})
	if selected := store.savedSelected(); len(selected) != 1 || selected[0] != firstID {
		t.Fatalf("remaining key should stay selected: %v", selected)
	}
	if app.Exists("id:account-remove-" + firstID) {
		t.Fatal("last remaining key should not offer removal")
	}
}

func TestAddKeyNormalizesWrappedInput(t *testing.T) {
	store := &fakeStore{}
	validator := &fakeValidator{info: proxy.KeyInfo{Models: 34}}
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		ctl := NewController(cx, testControllerConfig(store, validator.Validate))
		ctl.Start()
		return ctl.panelView(cx)
	}, nsgotest.Size(420, 760))
	app.WaitFor("id:add-key", 2*time.Second)
	app.Press("id:add-key")
	app.WaitFor("id:key-input", 2*time.Second)
	app.Type("id:key-input", ` "oc_sk_test_key" `)
	app.Press("id:key-save")
	app.WaitUntil(3*time.Second, func() bool {
		return app.Exists("id:proxy-status") && app.Find("id:proxy-status").Text == "代理运行中"
	})
	if validator.last != "oc_sk_test_key" {
		t.Fatalf("validator saw %q", validator.last)
	}
	if keys, _ := store.saved(); len(keys) != 1 || keys[0] != "oc_sk_test_key" {
		t.Fatalf("saved keys = %v", keys)
	}
}

func TestMaskKey(t *testing.T) {
	if got := maskKey("oc_sk_1234567890abcd"); got != "oc_sk_…abcd" {
		t.Errorf("maskKey = %q", got)
	}
	if got := maskKey("short"); got != "sh…rt" {
		t.Errorf("short maskKey = %q", got)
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

func TestKeySelectionControlsRouting(t *testing.T) {
	upstream, logged := newTestUpstream(t)
	store := &fakeStore{keys: []string{"oc_sk_first_key", "oc_sk_second_key"}}
	validator := &fakeValidator{}
	var ctl *Controller
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		ctl = NewController(cx, testConfigWithUpstream(store, validator.Validate, upstream.URL))
		ctl.Start()
		return ctl.panelView(cx)
	}, nsgotest.Size(420, 900))

	app.WaitUntil(3*time.Second, func() bool {
		return app.Exists("id:proxy-status") && app.Find("id:proxy-status").Text == "代理运行中"
	})
	firstID := proxy.AccountID("oc_sk_first_key")
	secondID := proxy.AccountID("oc_sk_second_key")

	if got := app.Find("id:menu-key-count").Text; got != "2 / 2" {
		t.Fatalf("menu key count = %q", got)
	}
	if !app.Exists("id:quota-row-"+firstID) || !app.Exists("id:quota-row-"+secondID) {
		t.Fatal("both selected keys should show quota rows on the home panel")
	}

	for _, session := range []string{"s-1", "s-2"} {
		sendGatewaySession(t, ctl.proxy.Addr(), session)
	}
	var secondSession string
	bindings := ctl.proxy.Bindings()
	for session, accountID := range bindings {
		if accountID == secondID {
			secondSession = session
		}
	}
	if secondSession == "" {
		t.Fatalf("no session bound to second key: %v", bindings)
	}

	app.Press("id:menu-key")
	app.WaitFor("id:account-select-"+secondID, 2*time.Second)
	if app.Exists("id:key-validation") {
		t.Fatal("idle validation row should stay hidden")
	}
	if got := app.Find("id:account-selected-count").Text; got != "已选 2 / 2" {
		t.Fatalf("selected count = %q", got)
	}
	if !app.Find("id:account-select-"+firstID).Props.Checked || !app.Find("id:account-select-"+secondID).Props.Checked {
		t.Fatal("both keys should start selected")
	}

	app.Press("id:account-select-" + secondID)
	app.WaitUntil(2*time.Second, func() bool {
		ids := store.savedSelected()
		return len(ids) == 1 && ids[0] == firstID && app.Find("id:account-selected-count").Text == "已选 1 / 2"
	})
	if app.Find("id:account-select-" + secondID).Props.Checked {
		t.Fatal("deselected key should be unchecked")
	}
	if !app.Exists("id:account-key-" + secondID) {
		t.Fatal("deselected key should stay in the key list")
	}

	app.Press("id:key-close")
	app.WaitFor("id:quota-row-"+firstID, 2*time.Second)
	if got := app.Find("id:menu-key-count").Text; got != "1 / 2" {
		t.Fatalf("menu key count after deselect = %q", got)
	}
	if app.Exists("id:quota-row-" + secondID) {
		t.Fatal("deselected key should not be shown in home quota rows")
	}
	if !app.Exists("id:quota-row-" + firstID) {
		t.Fatal("selected key should be shown in home quota rows")
	}

	sendGatewaySession(t, ctl.proxy.Addr(), secondSession)
	if got := logged.last(); got != "Bearer oc_sk_first_key" {
		t.Fatalf("rebound session used auth %q", got)
	}
	sendGatewaySession(t, ctl.proxy.Addr(), "s-3")
	if got := logged.last(); got != "Bearer oc_sk_first_key" {
		t.Fatalf("new session used auth %q", got)
	}
	if got := ctl.proxy.Bindings()[secondSession]; got != firstID {
		t.Fatalf("session rebound to %q, want %q", got, firstID)
	}

	app.Press("id:menu-key")
	app.WaitFor("id:account-select-"+firstID, 2*time.Second)
	app.Press("id:account-select-" + secondID)
	app.WaitUntil(2*time.Second, func() bool {
		return len(store.savedSelected()) == 2 && app.Find("id:account-selected-count").Text == "已选 2 / 2"
	})
}

func TestRoutingSummaryShowsOverflow(t *testing.T) {
	keys := []string{"oc_sk_k1", "oc_sk_k2", "oc_sk_k3", "oc_sk_k4"}
	store := &fakeStore{keys: keys}
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		ctl := NewController(cx, testControllerConfig(store, (&fakeValidator{}).Validate))
		ctl.Start()
		return ctl.panelView(cx)
	}, nsgotest.Size(420, 1000))
	app.WaitUntil(3*time.Second, func() bool {
		return app.Exists("id:proxy-status") && app.Find("id:proxy-status").Text == "代理运行中"
	})
	ids := make([]string, len(keys))
	for i, key := range keys {
		ids[i] = proxy.AccountID(key)
	}

	if got := app.Find("id:menu-key-count").Text; got != "4 / 4" {
		t.Fatalf("menu key count = %q", got)
	}
	if got := app.Find("id:quota-rule-note").Text; got != "选路规则：新会话选 5 小时剩余最高的 Key；同分比周 / 月，再轮询。" {
		t.Fatalf("quota rule note = %q", got)
	}
	if !app.Exists("id:quota-row-"+ids[0]) || !app.Exists("id:quota-row-"+ids[1]) {
		t.Fatal("first two selected keys should show full quota rows")
	}
	if app.Exists("id:quota-row-"+ids[2]) || app.Exists("id:quota-row-"+ids[3]) {
		t.Fatal("extra selected keys should collapse to compact rows")
	}
	if !app.Exists("id:quota-more-"+ids[2]) || !app.Exists("id:quota-more-"+ids[3]) {
		t.Fatal("extra selected keys should show compact quota rows")
	}

	app.Press("id:quota-more-" + ids[2])
	app.WaitFor("id:key-input", 2*time.Second)
	if got := app.Find("id:account-selected-count").Text; got != "已选 4 / 4" {
		t.Fatalf("selected count = %q", got)
	}
	app.Press("id:account-select-" + ids[3])
	app.WaitUntil(2*time.Second, func() bool { return len(store.savedSelected()) == 3 })
	app.Press("id:key-close")
	app.WaitFor("id:quota-more-"+ids[2], 2*time.Second)
	if got := app.Find("id:menu-key-count").Text; got != "3 / 4" {
		t.Fatalf("menu key count after deselect = %q", got)
	}
	if !app.Exists("id:quota-more-" + ids[2]) {
		t.Fatal("remaining third selected key should stay as compact row")
	}
	if app.Exists("id:quota-more-"+ids[3]) || app.Exists("id:quota-row-"+ids[3]) {
		t.Fatal("deselected fourth key should not show on home panel")
	}
}

func TestSelectionSaveErrorShown(t *testing.T) {
	store := &fakeStore{keys: []string{"oc_sk_a", "oc_sk_b"}, saveErr: errors.New("keychain locked")}
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		ctl := NewController(cx, testControllerConfig(store, (&fakeValidator{}).Validate))
		ctl.Start()
		return ctl.panelView(cx)
	}, nsgotest.Size(420, 900))
	app.WaitUntil(3*time.Second, func() bool {
		return app.Exists("id:proxy-status") && app.Find("id:proxy-status").Text == "代理运行中"
	})
	app.Press("id:menu-key")
	secondID := proxy.AccountID("oc_sk_b")
	app.WaitFor("id:account-select-"+secondID, 2*time.Second)
	app.Press("id:account-select-" + secondID)
	app.WaitUntil(2*time.Second, func() bool {
		return app.Exists("id:notice-text") && app.Find("id:notice-text").Text == "保存钥匙串失败：keychain locked"
	})
	if got := app.Find("id:account-selected-count").Text; got != "已选 2 / 2" {
		t.Fatalf("failed save should keep selection, count = %q", got)
	}
	if _, saves := store.saved(); saves != 0 {
		t.Fatalf("failed save should not record a success, saves = %d", saves)
	}
}

func TestSelectionKeepsAtLeastOneKey(t *testing.T) {
	keys := []string{"oc_sk_a", "oc_sk_b", "oc_sk_c"}
	ids := make([]string, len(keys))
	for i, key := range keys {
		ids[i] = proxy.AccountID(key)
	}
	store := &fakeStore{keys: keys, selected: []string{ids[1]}}
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		ctl := NewController(cx, testControllerConfig(store, (&fakeValidator{}).Validate))
		ctl.Start()
		return ctl.panelView(cx)
	}, nsgotest.Size(420, 900))
	app.WaitUntil(3*time.Second, func() bool {
		return app.Exists("id:proxy-status") && app.Find("id:proxy-status").Text == "代理运行中"
	})
	if got := app.Find("id:menu-key-count").Text; got != "1 / 3" {
		t.Fatalf("menu key count = %q", got)
	}
	if !app.Exists("id:quota-row-"+ids[1]) || app.Exists("id:quota-row-"+ids[0]) {
		t.Fatal("home panel should only show the selected key")
	}

	app.Press("id:menu-key")
	app.WaitFor("id:account-select-"+ids[0], 2*time.Second)
	if got := app.Find("id:account-selected-count").Text; got != "已选 1 / 3" {
		t.Fatalf("selected count = %q", got)
	}
	if app.Find("id:account-select-"+ids[0]).Props.Checked || app.Find("id:account-select-"+ids[0]).Props.Disabled {
		t.Fatal("unselected key should be selectable")
	}
	if !app.Find("id:account-select-"+ids[1]).Props.Checked || !app.Find("id:account-select-"+ids[1]).Props.Disabled {
		t.Fatal("only selected key should be checked and disabled")
	}

	app.Press("id:account-select-" + ids[2])
	app.WaitUntil(2*time.Second, func() bool {
		saved := store.savedSelected()
		return len(saved) == 2 && !app.Find("id:account-select-"+ids[1]).Props.Disabled
	})
	app.Press("id:account-select-" + ids[1])
	app.WaitUntil(2*time.Second, func() bool {
		saved := store.savedSelected()
		return len(saved) == 1 && saved[0] == ids[2] && app.Find("id:account-select-"+ids[2]).Props.Disabled
	})

	app.Press("id:account-remove-" + ids[2])
	app.WaitUntil(2*time.Second, func() bool {
		remaining, _ := store.saved()
		saved := store.savedSelected()
		return len(remaining) == 2 && len(saved) == 1 && saved[0] == ids[0] &&
			app.Find("id:account-selected-count").Text == "已选 1 / 2"
	})
}

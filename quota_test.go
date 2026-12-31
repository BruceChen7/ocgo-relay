package main

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/bofengqiye/ocgo-relay/internal/proxy"
)

type fakeQuotaFetcher struct {
	mu    sync.Mutex
	byKey map[string]proxy.UsageQuota
	errs  map[string]error
	calls int
}

func newFakeQuotaFetcher() *fakeQuotaFetcher {
	return &fakeQuotaFetcher{
		byKey: map[string]proxy.UsageQuota{},
		errs:  map[string]error{},
	}
}

func (f *fakeQuotaFetcher) set(key string, quota proxy.UsageQuota, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err != nil {
		f.errs[key] = err
		delete(f.byKey, key)
		return
	}
	delete(f.errs, key)
	f.byKey[key] = quota
}

func (f *fakeQuotaFetcher) Fetch(_ context.Context, key string) (proxy.UsageQuota, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if err, ok := f.errs[key]; ok {
		return proxy.UsageQuota{}, err
	}
	quota, ok := f.byKey[key]
	if !ok {
		return proxy.UsageQuota{}, errors.New("no fake quota")
	}
	return quota, nil
}

func (f *fakeQuotaFetcher) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func testUsageQuota(now time.Time, rolling, weekly, monthly int, status proxy.QuotaStatus) proxy.UsageQuota {
	return proxy.UsageQuota{
		Rolling: proxy.QuotaWindow{Status: status, Remaining: rolling, ResetsAt: now.Add(2*time.Hour + 14*time.Minute)},
		Weekly:  proxy.QuotaWindow{Status: proxy.QuotaOK, Remaining: weekly, ResetsAt: now.Add(48 * time.Hour)},
		Monthly: proxy.QuotaWindow{Status: proxy.QuotaOK, Remaining: monthly, ResetsAt: now.Add(14 * 24 * time.Hour)},
	}
}

func quotaAppConfig(store keyStore, validate func(context.Context, string) (proxy.KeyInfo, error), fetcher *fakeQuotaFetcher) controllerConfig {
	cfg := testControllerConfig(store, validate)
	cfg.FetchQuota = fetcher.Fetch
	return cfg
}

func TestQuotaDisplayRefreshAndExpiry(t *testing.T) {
	now := time.Now()
	fetcher := newFakeQuotaFetcher()
	keyA, keyB, keyC := "oc_sk_key_a", "oc_sk_key_b", "oc_sk_key_c"
	idA, idB, idC := proxy.AccountID(keyA), proxy.AccountID(keyB), proxy.AccountID(keyC)
	fetcher.set(keyA, testUsageQuota(now, 82, 64, 88, proxy.QuotaOK), nil)
	fetcher.set(keyB, testUsageQuota(now, 38, 71, 92, proxy.QuotaOK), nil)
	fetcher.set(keyC, testUsageQuota(now, 0, 91, 78, proxy.QuotaRateLimited), nil)

	store := &fakeStore{keys: []string{keyA, keyB, keyC}}
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		ctl := NewController(cx, quotaAppConfig(store, (&fakeValidator{}).Validate, fetcher))
		ctl.Start()
		return ctl.panelView(cx)
	}, nsgotest.Size(420, 900))

	app.WaitUntil(3*time.Second, func() bool {
		return app.Exists("id:home-remaining-"+idA) &&
			app.Find("id:home-remaining-"+idA).Text == "82%" &&
			app.Exists("id:home-remaining-"+idB) &&
			app.Find("id:home-remaining-"+idB).Text == "38%"
	})
	if !app.Exists("id:quota-more-" + idC) {
		t.Fatal("third selected key should use compact row")
	}
	if got := app.Find("id:quota-more-value-" + idC).Text; got != "5 小时剩余 0%" {
		t.Fatalf("compact limited row = %q", got)
	}
	if !app.Exists("text:已限流") || !app.Exists("text:额度偏低") {
		t.Fatal("quota status labels should be visible")
	}
	if got := fetcher.count(); got != 3 {
		t.Fatalf("initial fetch calls = %d, want 3", got)
	}

	fetcher.set(keyA, testUsageQuota(now, 55, 64, 88, proxy.QuotaOK), nil)
	fetcher.set(keyB, testUsageQuota(now, 90, 71, 92, proxy.QuotaOK), nil)
	fetcher.set(keyC, testUsageQuota(now, 60, 91, 78, proxy.QuotaOK), nil)
	app.Press("id:quota-refresh-home")
	app.WaitUntil(3*time.Second, func() bool {
		return app.Exists("id:home-remaining-"+idB) && app.Find("id:home-remaining-"+idB).Text == "90%"
	})
	if got := fetcher.count(); got != 6 {
		t.Fatalf("refresh calls = %d, want 6", got)
	}

	fetcher.set(keyA, proxy.UsageQuota{}, errors.New("boom"))
	app.Press("id:quota-refresh-home")
	app.WaitUntil(3*time.Second, func() bool {
		return app.Exists("id:quota-more-"+idA) && app.Exists("text:已过期")
	})
	if got := app.Find("id:quota-more-value-" + idA).Text; got != "5 小时剩余 55%" {
		t.Fatalf("expired row should keep last value, got %q", got)
	}

	fetcher.set(keyA, testUsageQuota(now, 77, 64, 88, proxy.QuotaOK), nil)
	app.Press("id:quota-refresh-home")
	app.WaitUntil(3*time.Second, func() bool {
		return app.Exists("id:home-remaining-"+idA) && app.Find("id:home-remaining-"+idA).Text == "77%"
	})
}

func TestQuotaFetchFailureWithoutPriorValueShowsUnknown(t *testing.T) {
	fetcher := newFakeQuotaFetcher()
	keyA := "oc_sk_key_a"
	idA := proxy.AccountID(keyA)
	fetcher.set(keyA, proxy.UsageQuota{}, errors.New("network down"))
	store := &fakeStore{keys: []string{keyA}}
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		ctl := NewController(cx, quotaAppConfig(store, (&fakeValidator{}).Validate, fetcher))
		ctl.Start()
		return ctl.panelView(cx)
	}, nsgotest.Size(420, 760))
	app.WaitUntil(3*time.Second, func() bool {
		return app.Exists("id:home-remaining-"+idA) &&
			app.Find("id:home-remaining-"+idA).Text == "—" &&
			app.Exists("text:额度未知")
	})
}

func TestQuotaKeyPageShowsAllMetersAndRules(t *testing.T) {
	now := time.Now()
	fetcher := newFakeQuotaFetcher()
	keyA, keyB, keyC := "oc_sk_key_a", "oc_sk_key_b", "oc_sk_key_c"
	idA, idB, idC := proxy.AccountID(keyA), proxy.AccountID(keyB), proxy.AccountID(keyC)
	fetcher.set(keyA, testUsageQuota(now, 82, 64, 88, proxy.QuotaOK), nil)
	fetcher.set(keyB, testUsageQuota(now, 0, 91, 78, proxy.QuotaRateLimited), nil)
	fetcher.set(keyC, testUsageQuota(now, 55, 83, 96, proxy.QuotaOK), nil)
	store := &fakeStore{keys: []string{keyA, keyB, keyC}, selected: []string{idA, idB}}
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		ctl := NewController(cx, quotaAppConfig(store, (&fakeValidator{}).Validate, fetcher))
		ctl.Start()
		return ctl.panelView(cx)
	}, nsgotest.Size(420, 1000))
	app.WaitUntil(3*time.Second, func() bool {
		return app.Exists("id:quota-row-"+idA) && app.Find("id:home-remaining-"+idA).Text == "82%"
	})
	app.Press("id:menu-key")
	app.WaitFor("id:account-row-"+idA, 2*time.Second)
	if !app.Exists("id:account-row-" + idC) {
		t.Fatal("unselected key should still show quota details")
	}
	if got := app.Find("id:account-remaining-" + idA).Text; got != "82%" {
		t.Fatalf("key page remaining = %q", got)
	}
	if got := app.Find("id:account-remaining-" + idB).Text; got != "0%" {
		t.Fatalf("limited key remaining = %q", got)
	}
	if got := app.Find("id:account-remaining-" + idC).Text; got != "55%" {
		t.Fatalf("unselected key remaining = %q", got)
	}
	if !app.Exists("id:quota-rules") || !app.Exists("id:account-hint") {
		t.Fatal("rules callout and hint should be visible on key page")
	}
	if !app.Exists("text:未参与路由") || !app.Exists("text:已限流") {
		t.Fatal("key page should show unselected and limited labels")
	}
	if got := app.Find("id:quota-refresh-key-meta").Text; !strings.Contains(got, "自动每 60 秒") {
		t.Fatalf("refresh meta = %q", got)
	}
}

func TestQuotaRoutingAndRebind(t *testing.T) {
	upstream, logged := newTestUpstream(t)
	now := time.Now()
	fetcher := newFakeQuotaFetcher()
	keyA, keyB, keyC := "oc_sk_key_a", "oc_sk_key_b", "oc_sk_key_c"
	idB := proxy.AccountID(keyB)
	fetcher.set(keyA, testUsageQuota(now, 82, 64, 88, proxy.QuotaOK), nil)
	fetcher.set(keyB, testUsageQuota(now, 38, 71, 92, proxy.QuotaOK), nil)
	fetcher.set(keyC, testUsageQuota(now, 0, 91, 78, proxy.QuotaRateLimited), nil)

	store := &fakeStore{keys: []string{keyA, keyB, keyC}}
	cfg := testConfigWithUpstream(store, (&fakeValidator{}).Validate, upstream.URL)
	cfg.FetchQuota = fetcher.Fetch
	var ctl *Controller
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		ctl = NewController(cx, cfg)
		ctl.Start()
		return ctl.panelView(cx)
	}, nsgotest.Size(420, 900))
	app.WaitUntil(3*time.Second, func() bool {
		return app.Find("id:proxy-status").Text == "代理运行中" &&
			app.Exists("id:home-remaining-"+proxy.AccountID(keyA)) &&
			app.Find("id:home-remaining-"+proxy.AccountID(keyA)).Text == "82%"
	})

	sendGatewaySession(t, ctl.proxy.Addr(), "s1")
	if got := logged.last(); got != "Bearer "+keyA {
		t.Fatalf("new session used %q, want highest quota keyA", got)
	}
	sendGatewaySession(t, ctl.proxy.Addr(), "s2")
	if got := logged.last(); got != "Bearer "+keyA {
		t.Fatalf("second new session used %q, want keyA still highest", got)
	}

	fetcher.set(keyA, testUsageQuota(now, 30, 64, 88, proxy.QuotaOK), nil)
	fetcher.set(keyB, testUsageQuota(now, 95, 71, 92, proxy.QuotaOK), nil)
	app.Press("id:quota-refresh-home")
	app.WaitUntil(3*time.Second, func() bool {
		return app.Exists("id:home-remaining-"+idB) && app.Find("id:home-remaining-"+idB).Text == "95%"
	})
	sendGatewaySession(t, ctl.proxy.Addr(), "s3")
	if got := logged.last(); got != "Bearer "+keyB {
		t.Fatalf("new session after quota change used %q, want keyB", got)
	}
	sendGatewaySession(t, ctl.proxy.Addr(), "s1")
	if got := logged.last(); got != "Bearer "+keyA {
		t.Fatalf("bound session should keep keyA, got %q", got)
	}

	fetcher.set(keyA, testUsageQuota(now, 0, 64, 88, proxy.QuotaRateLimited), nil)
	app.Press("id:quota-refresh-home")
	app.WaitUntil(3*time.Second, func() bool {
		return app.Exists("id:home-remaining-"+proxy.AccountID(keyA)) &&
			app.Find("id:home-remaining-"+proxy.AccountID(keyA)).Text == "0%"
	})
	sendGatewaySession(t, ctl.proxy.Addr(), "s1")
	if got := logged.last(); got != "Bearer "+keyB {
		t.Fatalf("blocked bound session should rebind to keyB, got %q", got)
	}
	if got := ctl.proxy.Bindings()["s1"]; got != idB {
		t.Fatalf("binding after rebind = %q, want %q", got, idB)
	}

	fetcher.set(keyA, testUsageQuota(now, 0, 64, 88, proxy.QuotaRateLimited), nil)
	fetcher.set(keyB, testUsageQuota(now, 0, 71, 92, proxy.QuotaRateLimited), nil)
	app.Press("id:quota-refresh-home")
	app.WaitUntil(3*time.Second, func() bool {
		return fetcher.count() >= 12 &&
			app.Exists("id:home-remaining-"+proxy.AccountID(keyA)) &&
			app.Find("id:home-remaining-"+proxy.AccountID(keyA)).Text == "0%" &&
			app.Exists("id:home-remaining-"+proxy.AccountID(keyB)) &&
			app.Find("id:home-remaining-"+proxy.AccountID(keyB)).Text == "0%"
	})
	request, _ := http.NewRequest(http.MethodPost, "http://"+ctl.proxy.Addr()+"/v1/chat/completions", strings.NewReader(`{"model":"x","messages":[]}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("x-opencode-session", "s4")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("session s4: %v", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("all limited status = %d, want 429", response.StatusCode)
	}
}

func TestQuotaSelectionToggleFromHomeAndKeyPage(t *testing.T) {
	now := time.Now()
	fetcher := newFakeQuotaFetcher()
	keyA, keyB, keyC := "oc_sk_key_a", "oc_sk_key_b", "oc_sk_key_c"
	idA, idB, idC := proxy.AccountID(keyA), proxy.AccountID(keyB), proxy.AccountID(keyC)
	fetcher.set(keyA, testUsageQuota(now, 82, 64, 88, proxy.QuotaOK), nil)
	fetcher.set(keyB, testUsageQuota(now, 38, 71, 92, proxy.QuotaOK), nil)
	fetcher.set(keyC, testUsageQuota(now, 0, 91, 78, proxy.QuotaRateLimited), nil)
	store := &fakeStore{keys: []string{keyA, keyB, keyC}}
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		ctl := NewController(cx, quotaAppConfig(store, (&fakeValidator{}).Validate, fetcher))
		ctl.Start()
		return ctl.panelView(cx)
	}, nsgotest.Size(420, 900))
	app.WaitUntil(3*time.Second, func() bool {
		return app.Exists("id:home-remaining-"+idA) && app.Find("id:home-remaining-"+idA).Text == "82%"
	})
	app.Press("id:account-select-" + idB)
	app.WaitUntil(2*time.Second, func() bool {
		return app.Find("id:menu-key-count").Text == "2 / 3" && !app.Exists("id:quota-row-"+idB)
	})
	if !app.Exists("id:quota-row-"+idA) || !app.Exists("id:quota-row-"+idC) {
		t.Fatal("remaining two selected keys should show on home")
	}
	app.Press("id:menu-key")
	app.WaitFor("id:account-row-"+idB, 2*time.Second)
	if got := app.Find("id:account-selected-count").Text; got != "已选 2 / 3" {
		t.Fatalf("selected count after home toggle = %q", got)
	}
	if app.Find("id:account-select-" + idB).Props.Checked {
		t.Fatal("deselected key should be unchecked on key page")
	}
	app.Press("id:account-select-" + idB)
	app.WaitUntil(2*time.Second, func() bool {
		return app.Find("id:account-selected-count").Text == "已选 3 / 3" &&
			app.Find("id:account-select-"+idB).Props.Checked
	})
	app.Press("id:key-close")
	app.WaitFor("id:quota-row-"+idB, 2*time.Second)
	if got := app.Find("id:menu-key-count").Text; got != "3 / 3" {
		t.Fatalf("menu key count after reselect = %q", got)
	}
}

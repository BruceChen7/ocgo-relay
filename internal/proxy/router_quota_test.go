package proxy

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func testQuotaSnapshot(now time.Time, rolling, weekly, monthly int, status QuotaStatus) QuotaSnapshot {
	return QuotaSnapshot{
		FetchedAt: now,
		Quota: &UsageQuota{
			Rolling: QuotaWindow{Status: status, Remaining: rolling, ResetsAt: now.Add(time.Hour)},
			Weekly:  QuotaWindow{Status: QuotaOK, Remaining: weekly, ResetsAt: now.Add(24 * time.Hour)},
			Monthly: QuotaWindow{Status: QuotaOK, Remaining: monthly, ResetsAt: now.Add(30 * 24 * time.Hour)},
		},
	}
}

func TestRouterPrefersHighestRollingQuotaAndKeepsBinding(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	router := NewRouter(nil, nil)
	router.now = func() time.Time { return now }
	accounts := []Account{{ID: "a", APIKey: "k_a"}, {ID: "b", APIKey: "k_b"}, {ID: "c", APIKey: "k_c"}}
	router.SetAccounts(accounts)
	router.SetQuotas(map[string]QuotaSnapshot{
		"a": testQuotaSnapshot(now, 50, 50, 50, QuotaOK),
		"b": testQuotaSnapshot(now, 82, 50, 50, QuotaOK),
		"c": testQuotaSnapshot(now, 70, 50, 50, QuotaOK),
	})

	first, err := router.ResolveReason("s1")
	if err != nil || first.ID != "b" {
		t.Fatalf("first = %q err=%v, want b", first.ID, err)
	}
	router.SetQuotas(map[string]QuotaSnapshot{
		"a": testQuotaSnapshot(now, 95, 50, 50, QuotaOK),
		"b": testQuotaSnapshot(now, 82, 50, 50, QuotaOK),
		"c": testQuotaSnapshot(now, 70, 50, 50, QuotaOK),
	})
	sticky, err := router.ResolveReason("s1")
	if err != nil || sticky.ID != "b" {
		t.Fatalf("sticky = %q err=%v, want b", sticky.ID, err)
	}
	next, err := router.ResolveReason("s2")
	if err != nil || next.ID != "a" {
		t.Fatalf("new session = %q err=%v, want a", next.ID, err)
	}
}

func TestRouterQuotaTieBreaks(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	router := NewRouter(nil, nil)
	router.now = func() time.Time { return now }
	router.SetAccounts([]Account{{ID: "a", APIKey: "k_a"}, {ID: "b", APIKey: "k_b"}})

	router.SetQuotas(map[string]QuotaSnapshot{
		"a": testQuotaSnapshot(now, 60, 50, 50, QuotaOK),
		"b": testQuotaSnapshot(now, 60, 70, 50, QuotaOK),
	})
	if account, err := router.ResolveReason("s-weekly"); err != nil || account.ID != "b" {
		t.Fatalf("weekly tie-break = %q err=%v, want b", account.ID, err)
	}

	router.SetQuotas(map[string]QuotaSnapshot{
		"a": testQuotaSnapshot(now, 60, 70, 90, QuotaOK),
		"b": testQuotaSnapshot(now, 60, 70, 80, QuotaOK),
	})
	if account, err := router.ResolveReason("s-monthly"); err != nil || account.ID != "a" {
		t.Fatalf("monthly tie-break = %q err=%v, want a", account.ID, err)
	}
}

func TestRouterQuotaTieRotatesFairly(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	router := NewRouter(nil, nil)
	router.now = func() time.Time { return now }
	router.SetAccounts([]Account{{ID: "a", APIKey: "k_a"}, {ID: "b", APIKey: "k_b"}})
	router.SetQuotas(map[string]QuotaSnapshot{
		"a": testQuotaSnapshot(now, 60, 60, 60, QuotaOK),
		"b": testQuotaSnapshot(now, 60, 60, 60, QuotaOK),
	})
	counts := map[string]int{}
	for i := 0; i < 20; i++ {
		account, err := router.ResolveReason("tie-" + string(rune('a'+i)))
		if err != nil {
			t.Fatalf("ResolveReason: %v", err)
		}
		counts[account.ID]++
	}
	if counts["a"] != 10 || counts["b"] != 10 {
		t.Fatalf("tie rotation counts = %v, want 10/10", counts)
	}
}

func TestRouterExcludesBlockedAndRanksUnknownAfterKnown(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	router := NewRouter(nil, nil)
	router.now = func() time.Time { return now }
	router.SetAccounts([]Account{{ID: "a", APIKey: "k_a"}, {ID: "b", APIKey: "k_b"}, {ID: "c", APIKey: "k_c"}, {ID: "u", APIKey: "k_u"}})
	router.SetQuotas(map[string]QuotaSnapshot{
		"a": testQuotaSnapshot(now, 0, 99, 99, QuotaRateLimited),
		"b": testQuotaSnapshot(now, 0, 99, 99, QuotaOK),
		"c": testQuotaSnapshot(now, 30, 10, 10, QuotaOK),
		"u": {FetchedAt: now},
	})
	for i, session := range []string{"s1", "s2", "s3"} {
		account, err := router.ResolveReason(session)
		if err != nil || account.ID != "c" {
			t.Fatalf("session %d = %q err=%v, want c", i, account.ID, err)
		}
	}

	router.SetQuotas(map[string]QuotaSnapshot{
		"a": testQuotaSnapshot(now, 0, 99, 99, QuotaRateLimited),
		"b": testQuotaSnapshot(now, 0, 99, 99, QuotaOK),
		"c": testQuotaSnapshot(now, 0, 99, 99, QuotaOK),
		"u": {FetchedAt: now},
	})
	account, err := router.ResolveReason("unknown-only")
	if err != nil || account.ID != "u" {
		t.Fatalf("unknown fallback = %q err=%v, want u", account.ID, err)
	}
}

func TestRouterRebindsBlockedBindingAndPreservesItOnFailure(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	router := NewRouter(nil, nil)
	router.now = func() time.Time { return now }
	router.SetAccounts([]Account{{ID: "a", APIKey: "k_a"}, {ID: "b", APIKey: "k_b"}})
	router.SetQuotas(map[string]QuotaSnapshot{
		"a": testQuotaSnapshot(now, 20, 20, 20, QuotaOK),
		"b": testQuotaSnapshot(now, 90, 20, 20, QuotaOK),
	})
	first, err := router.ResolveReason("s1")
	if err != nil || first.ID != "b" {
		t.Fatalf("first = %q err=%v, want b", first.ID, err)
	}

	router.SetQuotas(map[string]QuotaSnapshot{
		"a": testQuotaSnapshot(now, 40, 40, 40, QuotaOK),
		"b": testQuotaSnapshot(now, 0, 40, 40, QuotaRateLimited),
	})
	rebound, err := router.ResolveReason("s1")
	if err != nil || rebound.ID != "a" {
		t.Fatalf("rebound = %q err=%v, want a", rebound.ID, err)
	}
	if got := router.Bindings()["s1"]; got != "a" {
		t.Fatalf("binding after rebind = %q, want a", got)
	}

	router.SetQuotas(map[string]QuotaSnapshot{
		"a": testQuotaSnapshot(now, 0, 40, 40, QuotaRateLimited),
		"b": testQuotaSnapshot(now, 0, 40, 40, QuotaRateLimited),
	})
	if _, err := router.ResolveReason("s1"); !errors.Is(err, ErrAllRateLimited) {
		t.Fatalf("all blocked session err = %v, want ErrAllRateLimited", err)
	}
	if _, err := router.ResolveReason("fresh-session"); !errors.Is(err, ErrAllRateLimited) {
		t.Fatalf("all blocked fresh err = %v, want ErrAllRateLimited", err)
	}
	if got := router.Bindings()["s1"]; got != "a" {
		t.Fatalf("blocked failure should keep binding a, got %q", got)
	}

	router.SetQuotas(map[string]QuotaSnapshot{
		"a": testQuotaSnapshot(now, 10, 40, 40, QuotaOK),
		"b": testQuotaSnapshot(now, 95, 40, 40, QuotaOK),
	})
	recovered, err := router.ResolveReason("s1")
	if err != nil || recovered.ID != "a" {
		t.Fatalf("recovered sticky = %q err=%v, want a", recovered.ID, err)
	}
}

func TestRouterStaleAndFailedQuotaTreatedUnknown(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	router := NewRouter(nil, nil)
	router.now = func() time.Time { return now }
	router.SetAccounts([]Account{{ID: "a", APIKey: "k_a"}, {ID: "b", APIKey: "k_b"}})
	stale := testQuotaSnapshot(now.Add(-QuotaStaleAfter-time.Second), 95, 95, 95, QuotaOK)
	failed := testQuotaSnapshot(now, 90, 90, 90, QuotaOK)
	failed.Err = "network"
	router.SetQuotas(map[string]QuotaSnapshot{
		"a": stale,
		"b": testQuotaSnapshot(now, 40, 40, 40, QuotaOK),
	})
	if account, err := router.ResolveReason("s1"); err != nil || account.ID != "b" {
		t.Fatalf("stale should rank after known: %q err=%v", account.ID, err)
	}
	router.SetQuotas(map[string]QuotaSnapshot{
		"a": failed,
		"b": testQuotaSnapshot(now, 40, 40, 40, QuotaOK),
	})
	if account, err := router.ResolveReason("s2"); err != nil || account.ID != "b" {
		t.Fatalf("failed should rank after known: %q err=%v", account.ID, err)
	}
}

func TestProxyReturnsTooManyRequestsWhenAllKeysLimited(t *testing.T) {
	now := time.Now()
	server, err := New(Config{ListenAddr: "127.0.0.1:0", UpstreamBaseURL: "http://127.0.0.1:1"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	server.SetAccounts([]Account{{ID: "a", APIKey: "oc_sk_a"}})
	server.SetQuotas(map[string]QuotaSnapshot{
		"a": testQuotaSnapshot(now, 0, 50, 50, QuotaRateLimited),
	})
	if err := server.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = server.Stop(nil) }()

	request, _ := http.NewRequest(http.MethodPost, "http://"+server.Addr()+"/v1/chat/completions", strings.NewReader(`{"model":"x","messages":[]}`))
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429", response.StatusCode)
	}
}

func TestFetchQuotaUsesProviderUsagePath(t *testing.T) {
	called := false
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/inference/go/v1/usage" {
			t.Errorf("path = %q", r.URL.Path)
		}
		called = true
		_, _ = w.Write([]byte(quotaResponse(0, 0, 0, "ok", time.Now().UTC().Add(time.Hour))))
	}))
	defer upstream.Close()
	if _, err := FetchQuota(t.Context(), upstream.URL+"/inference/go", "oc_sk_x", upstream.Client()); err != nil {
		t.Fatalf("FetchQuota: %v", err)
	}
	if !called {
		t.Fatal("usage endpoint was not called")
	}
}

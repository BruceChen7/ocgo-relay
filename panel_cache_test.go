package main

import (
	"fmt"
	"strings"
	"testing"
	"testing/quick"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/bofengqiye/ocgo-relay/internal/proxy"
)

func TestAppendCacheEventBounded(t *testing.T) {
	check := func(rawCount int, cached, input uint16) bool {
		count := rawCount % 14
		if count < 0 {
			count = -count
		}
		events := make([]proxy.PromptCacheUsage, 0, count)
		for i := 0; i < count; i++ {
			events = append(events, proxy.PromptCacheUsage{
				AccountID:    fmt.Sprintf("acct_%d", i%3),
				CachedTokens: int(cached) % 1000,
				InputTokens:  int(input)%1000 + 1,
			})
		}
		event := proxy.PromptCacheUsage{AccountID: "acct_last", CachedTokens: 500, InputTokens: 1000}
		next := appendCacheEvent(events, event)
		if len(next) > cacheHistoryLimit {
			return false
		}
		if len(next) != min(len(events)+1, cacheHistoryLimit) {
			return false
		}
		if next[len(next)-1] != event {
			return false
		}
		wantKept := len(next) - 1
		if wantKept > len(events) {
			return false
		}
		for i := 0; i < wantKept; i++ {
			if next[i] != events[len(events)-wantKept+i] {
				return false
			}
		}
		return true
	}
	if err := quick.Check(check, &quick.Config{MaxCount: 200}); err != nil {
		t.Fatal(err)
	}
}

func TestCacheBarHeightBounds(t *testing.T) {
	check := func(percent int) bool {
		height := cacheBarHeight(percent)
		return height >= 2 && height <= 18
	}
	if err := quick.Check(check, &quick.Config{MaxCount: 200}); err != nil {
		t.Fatal(err)
	}
	if cacheBarHeight(-10) != cacheBarHeight(0) || cacheBarHeight(140) != cacheBarHeight(100) || cacheBarHeight(50) >= cacheBarHeight(51) {
		t.Fatal("cacheBarHeight is not clamped monotonic")
	}
}

func TestFormatCompactTokens(t *testing.T) {
	cases := map[int]string{
		-5:      "0",
		0:       "0",
		999:     "999",
		1000:    "1k",
		6800:    "6.8k",
		9400:    "9.4k",
		10000:   "10k",
		1000000: "1m",
		1500000: "1.5m",
	}
	for input, want := range cases {
		if got := formatCompactTokens(input); got != want {
			t.Errorf("formatCompactTokens(%d) = %q, want %q", input, got, want)
		}
	}
	if err := quick.Check(func(count int) bool {
		got := formatCompactTokens(count)
		return got != "" && !strings.HasPrefix(got, "-")
	}, &quick.Config{MaxCount: 200}); err != nil {
		t.Fatal(err)
	}
}

func TestBuildCacheCardInvariants(t *testing.T) {
	check := func(rawCount int, cachedA, inputA, cachedB, inputB uint16, switchKeys bool) bool {
		count := rawCount % 13
		if count < 0 {
			count = -count
		}
		events := make([]proxy.PromptCacheUsage, 0, count)
		for i := 0; i < count; i++ {
			cached := int(cachedA) % 20000
			input := int(inputA)%20000 + 1
			if i%2 == 1 {
				cached = int(cachedB) % 20000
				input = int(inputB)%20000 + 1
			}
			if cached > input {
				cached = input
			}
			account := "acct_a"
			if switchKeys && count > 2 && i >= count/2 {
				account = "acct_b"
			}
			events = append(events, proxy.PromptCacheUsage{AccountID: account, CachedTokens: cached, InputTokens: input})
		}
		model := buildCacheCard(events)
		if count == 0 {
			return model.percent == 0 && len(model.bars) == 0 && model.tokensText == "" && model.footLeft == ""
		}
		last := events[len(events)-1]
		if model.percent != last.HitPercent() || model.percent < 0 || model.percent > 100 {
			return false
		}
		if model.tokensText != fmt.Sprintf("%s / %s", formatCompactTokens(last.CachedTokens), formatCompactTokens(last.InputTokens)) {
			return false
		}
		if model.sourceText != fmt.Sprintf("OpenCode Go 响应 · 最近 %d 次", count) {
			return false
		}
		if len(model.bars) != count {
			return false
		}
		for i, bar := range model.bars {
			if bar.percent < 0 || bar.percent > 100 || bar.height < 2 || bar.height > 18 {
				return false
			}
			if bar.last != (i == count-1) || bar.zero != (bar.percent == 0) {
				return false
			}
		}
		if model.hasPrev != (count > 1) {
			return false
		}
		if count > 1 && model.delta != model.percent-events[count-2].HitPercent() {
			return false
		}
		if model.footLeft == "" || model.footRight == "" {
			return false
		}
		if model.footWarn && model.footRight == fmt.Sprintf("最近 %d 次", count) {
			return false
		}
		return true
	}
	if err := quick.Check(check, &quick.Config{MaxCount: 200}); err != nil {
		t.Fatal(err)
	}
}

func TestBuildCacheCardRebuildLabels(t *testing.T) {
	base := proxy.PromptCacheUsage{AccountID: "acct_a", CachedTokens: 5000, InputTokens: 10000}
	cases := []struct {
		name      string
		events    []proxy.PromptCacheUsage
		footRight string
		footWarn  bool
	}{
		{
			name: "explicit no write is not a rebuild",
			events: []proxy.PromptCacheUsage{
				base,
				{AccountID: "acct_a", CachedTokens: 0, InputTokens: 10000, CacheWriteReported: true},
			},
			footRight: "最近 2 次",
			footWarn:  false,
		},
		{
			name: "same key rebuild",
			events: []proxy.PromptCacheUsage{
				base,
				{AccountID: "acct_a", CachedTokens: 0, CacheWriteTokens: 2000, CacheWriteReported: true, InputTokens: 12000},
			},
			footRight: "本次缓存重建",
			footWarn:  true,
		},
		{
			name: "key switch then same key rebuild latest",
			events: []proxy.PromptCacheUsage{
				base,
				{AccountID: "acct_b", CachedTokens: 0, InputTokens: 10000},
				{AccountID: "acct_b", CachedTokens: 3000, InputTokens: 10000},
				{AccountID: "acct_b", CachedTokens: 0, CacheWriteTokens: 1000, CacheWriteReported: true, InputTokens: 11000},
			},
			footRight: "本次缓存重建",
			footWarn:  true,
		},
		{
			name: "earlier rebuild then key switch latest",
			events: []proxy.PromptCacheUsage{
				base,
				{AccountID: "acct_a", CachedTokens: 0, CacheWriteTokens: 2000, CacheWriteReported: true, InputTokens: 12000},
				{AccountID: "acct_a", CachedTokens: 4000, InputTokens: 10000},
				{AccountID: "acct_b", CachedTokens: 0, InputTokens: 10000},
			},
			footRight: "本次换 Key 后重建",
			footWarn:  true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			model := buildCacheCard(tc.events)
			if model.footRight != tc.footRight || model.footWarn != tc.footWarn {
				t.Fatalf("footRight=%q footWarn=%v, want %q / %v", model.footRight, model.footWarn, tc.footRight, tc.footWarn)
			}
		})
	}
}

func TestCacheSectionShowsPromptCacheChanges(t *testing.T) {
	store := &fakeStore{keys: []string{"oc_sk_test_key"}}
	validator := &fakeValidator{info: proxy.KeyInfo{Models: 34}}
	var ctl *Controller
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		ctl = NewController(cx, testControllerConfig(store, validator.Validate))
		ctl.Start()
		return ctl.panelView(cx)
	}, nsgotest.Size(420, 900))
	app.WaitFor("id:endpoint-url", 2*time.Second)
	if app.Exists("id:cache-section") {
		t.Fatal("cache section visible before any usage")
	}

	ctl.recordCacheUsage(proxy.PromptCacheUsage{AccountID: "acct_a", CachedTokens: 5400, InputTokens: 10000})
	app.WaitFor("id:cache-pct", 2*time.Second)
	if got := app.Find("id:cache-pct").Text; got != "54%" {
		t.Fatalf("cache-pct = %q, want 54%%", got)
	}
	if got := app.Find("id:cache-tokens").Text; got != "5.4k / 10k" {
		t.Fatalf("cache-tokens = %q", got)
	}
	if got := app.Find("id:cache-foot-left").Text; got != "首次请求 · 缓存读取 5.4k tokens" {
		t.Fatalf("cache-foot-left = %q", got)
	}
	if app.Exists("id:cache-delta") {
		t.Fatal("first event should not show a delta pill")
	}

	ctl.recordCacheUsage(proxy.PromptCacheUsage{AccountID: "acct_a", CachedTokens: 6800, InputTokens: 9400})
	app.WaitUntil(2*time.Second, func() bool {
		return app.Find("id:cache-pct").Text == "72%"
	})
	if got := app.Find("id:cache-delta").Text; got != "↑ 18%" {
		t.Fatalf("cache-delta = %q, want ↑ 18%%", got)
	}
	if got := app.Find("id:cache-tokens").Text; got != "6.8k / 9.4k" {
		t.Fatalf("cache-tokens = %q, want 6.8k / 9.4k", got)
	}
	if got := app.Find("id:cache-foot-left").Text; got != "上次 54% → 本次 72%" {
		t.Fatalf("cache-foot-left = %q", got)
	}
	if got := app.Find("id:cache-foot-right").Text; got != "最近 2 次" {
		t.Fatalf("cache-foot-right = %q", got)
	}

	ctl.recordCacheUsage(proxy.PromptCacheUsage{AccountID: "acct_b", CachedTokens: 0, InputTokens: 9400})
	app.WaitUntil(2*time.Second, func() bool {
		return app.Find("id:cache-pct").Text == "0%"
	})
	if got := app.Find("id:cache-delta").Text; got != "↓ 72%" {
		t.Fatalf("cache-delta = %q, want ↓ 72%%", got)
	}
	if got := app.Find("id:cache-foot-right").Text; got != "本次换 Key 后重建" {
		t.Fatalf("cache-foot-right = %q", got)
	}
}

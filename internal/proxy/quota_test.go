package proxy

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func quotaResponse(rolling, weekly, monthly int, rollingStatus string, reset time.Time) string {
	at := reset.UTC().Format(time.RFC3339)
	return fmt.Sprintf(`{"usage":{"rolling":{"status":%q,"percent":%d,"resetsAt":%q},"weekly":{"status":"ok","percent":%d,"resetsAt":%q},"monthly":{"status":"ok","percent":%d,"resetsAt":%q}}}`,
		rollingStatus, rolling, at, weekly, at, monthly, at)
}

func TestParseQuota(t *testing.T) {
	reset := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	data := quotaResponse(18, 36, 12, "ok", reset)
	quota, err := ParseQuota([]byte(data))
	if err != nil {
		t.Fatalf("ParseQuota: %v", err)
	}
	if quota.Rolling.Remaining != 82 || quota.Weekly.Remaining != 64 || quota.Monthly.Remaining != 88 {
		t.Fatalf("quota = %+v", quota)
	}
	if quota.Rolling.Status != QuotaOK || !quota.Rolling.ResetsAt.Equal(reset) {
		t.Fatalf("rolling = %+v", quota.Rolling)
	}

	limited, err := ParseQuota([]byte(quotaResponse(100, 9, 22, "rate-limited", reset)))
	if err != nil {
		t.Fatalf("rate-limited parse: %v", err)
	}
	if limited.Rolling.Remaining != 0 || limited.Rolling.Status != QuotaRateLimited {
		t.Fatalf("limited rolling = %+v", limited.Rolling)
	}
}

func TestParseQuotaValidation(t *testing.T) {
	reset := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
	bad := []string{
		`not json`,
		`{}`,
		`{"usage":{}}`,
		fmt.Sprintf(`{"usage":{"rolling":{"status":"ok","percent":10,"resetsAt":%q}}}`, reset),
		`{"usage":{"rolling":{"status":"weird","percent":10,"resetsAt":"2026-01-02T03:04:05Z"},"weekly":{"status":"ok","percent":1,"resetsAt":"2026-01-02T03:04:05Z"},"monthly":{"status":"ok","percent":1,"resetsAt":"2026-01-02T03:04:05Z"}}}`,
		`{"usage":{"rolling":{"status":"ok","percent":10,"resetsAt":"bad"},"weekly":{"status":"ok","percent":1,"resetsAt":"2026-01-02T03:04:05Z"},"monthly":{"status":"ok","percent":1,"resetsAt":"2026-01-02T03:04:05Z"}}}`,
	}
	for _, data := range bad {
		if _, err := ParseQuota([]byte(data)); err == nil {
			t.Errorf("ParseQuota(%s) should fail", data)
		}
	}
}

func TestFetchQuota(t *testing.T) {
	reset := time.Now().UTC().Add(time.Hour)
	var gotPath, gotAuth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(quotaResponse(20, 30, 40, "ok", reset)))
	}))
	defer server.Close()

	quota, err := FetchQuota(context.Background(), server.URL+"/inference/go", "oc_sk_test", server.Client())
	if err != nil {
		t.Fatalf("FetchQuota: %v", err)
	}
	if gotPath != "/inference/go/v1/usage" || gotAuth != "Bearer oc_sk_test" {
		t.Fatalf("request path=%q auth=%q", gotPath, gotAuth)
	}
	if quota.Rolling.Remaining != 80 || quota.Weekly.Remaining != 70 || quota.Monthly.Remaining != 60 {
		t.Fatalf("quota = %+v", quota)
	}
}

func TestFetchQuotaErrors(t *testing.T) {
	status := http.StatusOK
	body := quotaResponse(20, 30, 40, "ok", time.Now().UTC().Add(time.Hour))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		if status == http.StatusOK {
			_, _ = w.Write([]byte(body))
		}
	}))
	defer server.Close()

	cases := []struct {
		status int
		want   error
	}{
		{http.StatusForbidden, ErrNotEntitled},
		{http.StatusUnauthorized, ErrInvalidKey},
		{http.StatusInternalServerError, nil},
	}
	for _, tc := range cases {
		status = tc.status
		_, err := FetchQuota(context.Background(), server.URL, "oc_sk_test", server.Client())
		if err == nil {
			t.Errorf("status %d: expected error", tc.status)
			continue
		}
		if tc.want != nil && !errors.Is(err, tc.want) {
			t.Errorf("status %d: err=%v want %v", tc.status, err, tc.want)
		}
	}

	status = http.StatusOK
	body = `{"usage":`
	_, err := FetchQuota(context.Background(), server.URL, "oc_sk_test", server.Client())
	if err == nil || !strings.Contains(err.Error(), "解析额度失败") {
		t.Fatalf("bad body err = %v", err)
	}

	if _, err := FetchQuota(context.Background(), server.URL, "  ", server.Client()); !errors.Is(err, ErrInvalidKey) {
		t.Fatalf("empty key err = %v", err)
	}
	if _, err := FetchQuota(context.Background(), "://bad", "oc_sk_test", server.Client()); err == nil {
		t.Fatal("bad base URL should fail")
	}
}

func TestQuotaSnapshotFreshnessAndBlocked(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	healthy := QuotaSnapshot{
		FetchedAt: now,
		Quota: &UsageQuota{
			Rolling: QuotaWindow{Status: QuotaOK, Remaining: 50, ResetsAt: now.Add(time.Hour)},
			Weekly:  QuotaWindow{Status: QuotaOK, Remaining: 50, ResetsAt: now.Add(24 * time.Hour)},
			Monthly: QuotaWindow{Status: QuotaOK, Remaining: 50, ResetsAt: now.Add(30 * 24 * time.Hour)},
		},
	}
	if !healthy.Fresh(now) || healthy.Blocked(now) {
		t.Fatalf("healthy snapshot fresh=%v blocked=%v", healthy.Fresh(now), healthy.Blocked(now))
	}
	stale := healthy
	stale.FetchedAt = now.Add(-QuotaStaleAfter - time.Second)
	if stale.Fresh(now) || stale.Blocked(now) {
		t.Fatalf("stale snapshot fresh=%v blocked=%v", stale.Fresh(now), stale.Blocked(now))
	}
	failed := healthy
	failed.Err = "boom"
	if failed.Fresh(now) || failed.Blocked(now) {
		t.Fatalf("failed snapshot fresh=%v blocked=%v", failed.Fresh(now), failed.Blocked(now))
	}
	blocked := healthy
	blocked.Quota = &UsageQuota{
		Rolling: QuotaWindow{Status: QuotaRateLimited, Remaining: 0, ResetsAt: now.Add(time.Minute)},
		Weekly:  healthy.Quota.Weekly,
		Monthly: healthy.Quota.Monthly,
	}
	if !blocked.Blocked(now) {
		t.Fatal("rate-limited snapshot should be blocked")
	}
	blocked.Quota.Rolling = QuotaWindow{Status: QuotaOK, Remaining: 0, ResetsAt: now.Add(time.Minute)}
	if !blocked.Blocked(now) {
		t.Fatal("zero rolling snapshot should be blocked")
	}
}

func TestSortAccountsByQuota(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	accounts := []Account{{ID: "a"}, {ID: "b"}, {ID: "c"}, {ID: "d"}}
	quota := func(rolling, weekly, monthly int, status QuotaStatus) QuotaSnapshot {
		return QuotaSnapshot{
			FetchedAt: now,
			Quota: &UsageQuota{
				Rolling: QuotaWindow{Status: status, Remaining: rolling},
				Weekly:  QuotaWindow{Status: QuotaOK, Remaining: weekly},
				Monthly: QuotaWindow{Status: QuotaOK, Remaining: monthly},
			},
		}
	}
	quotas := map[string]QuotaSnapshot{
		"a": {FetchedAt: now},
		"b": quota(60, 50, 50, QuotaOK),
		"c": quota(60, 70, 50, QuotaOK),
		"d": quota(0, 99, 99, QuotaRateLimited),
	}
	got := SortAccountsByQuota(accounts, quotas, now)
	order := make([]string, len(got))
	for i, account := range got {
		order[i] = account.ID
	}
	if strings.Join(order, ",") != "c,b,a,d" {
		t.Fatalf("order = %v, want c,b,a,d", order)
	}
}

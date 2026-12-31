package proxy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

const (
	QuotaStaleAfter = 5 * time.Minute
	quotaUsagePath  = "/v1/usage"
)

type QuotaStatus string

const (
	QuotaOK          QuotaStatus = "ok"
	QuotaRateLimited QuotaStatus = "rate-limited"
)

type QuotaWindow struct {
	Status    QuotaStatus
	Remaining int
	ResetsAt  time.Time
}

type UsageQuota struct {
	Rolling QuotaWindow
	Weekly  QuotaWindow
	Monthly QuotaWindow
}

type QuotaSnapshot struct {
	Quota     *UsageQuota
	FetchedAt time.Time
	Err       string
}

func (s QuotaSnapshot) Fresh(now time.Time) bool {
	if s.Quota == nil || s.Err != "" || s.FetchedAt.IsZero() {
		return false
	}
	age := now.Sub(s.FetchedAt)
	if age < 0 {
		age = 0
	}
	return age <= QuotaStaleAfter
}

func (s QuotaSnapshot) Blocked(now time.Time) bool {
	if !s.Fresh(now) {
		return false
	}
	return s.Quota.Rolling.Status == QuotaRateLimited || s.Quota.Rolling.Remaining <= 0
}

type quotaPayload struct {
	Usage quotaUsagePayload `json:"usage"`
}

type quotaUsagePayload struct {
	Rolling quotaMeterPayload `json:"rolling"`
	Weekly  quotaMeterPayload `json:"weekly"`
	Monthly quotaMeterPayload `json:"monthly"`
}

type quotaMeterPayload struct {
	Status   string   `json:"status"`
	Percent  *float64 `json:"percent"`
	ResetsAt string   `json:"resetsAt"`
}

func parseQuotaMeter(raw quotaMeterPayload) (QuotaWindow, error) {
	var status QuotaStatus
	switch QuotaStatus(raw.Status) {
	case QuotaOK, QuotaRateLimited:
		status = QuotaStatus(raw.Status)
	default:
		return QuotaWindow{}, fmt.Errorf("未知额度状态 %q", raw.Status)
	}
	if raw.Percent == nil {
		return QuotaWindow{}, errors.New("缺少 percent")
	}
	used := *raw.Percent
	if used < 0 {
		used = 0
	}
	if used > 100 {
		used = 100
	}
	resetsAt, err := time.Parse(time.RFC3339, strings.TrimSpace(raw.ResetsAt))
	if err != nil {
		return QuotaWindow{}, fmt.Errorf("无效 reset 时间 %q", raw.ResetsAt)
	}
	return QuotaWindow{
		Status:    status,
		Remaining: int(100 - used + 0.5),
		ResetsAt:  resetsAt,
	}, nil
}

func ParseQuota(data []byte) (UsageQuota, error) {
	var payload quotaPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return UsageQuota{}, fmt.Errorf("解析额度失败：%w", err)
	}
	rolling, err := parseQuotaMeter(payload.Usage.Rolling)
	if err != nil {
		return UsageQuota{}, fmt.Errorf("rolling: %w", err)
	}
	weekly, err := parseQuotaMeter(payload.Usage.Weekly)
	if err != nil {
		return UsageQuota{}, fmt.Errorf("weekly: %w", err)
	}
	monthly, err := parseQuotaMeter(payload.Usage.Monthly)
	if err != nil {
		return UsageQuota{}, fmt.Errorf("monthly: %w", err)
	}
	return UsageQuota{Rolling: rolling, Weekly: weekly, Monthly: monthly}, nil
}

func FetchQuota(ctx context.Context, baseURL, key string, client *http.Client) (UsageQuota, error) {
	key = NormalizeAPIKey(key)
	if key == "" {
		return UsageQuota{}, ErrInvalidKey
	}
	base, err := url.Parse(baseURL)
	if err != nil || base.Scheme == "" || base.Host == "" {
		return UsageQuota{}, fmt.Errorf("无效的上游地址：%q", baseURL)
	}
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	usagePath := joinURLPath(base.Path, quotaUsagePath)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, base.Scheme+"://"+base.Host+usagePath, nil)
	if err != nil {
		return UsageQuota{}, err
	}
	request.Header.Set("Authorization", "Bearer "+key)
	request.Header.Set("Accept", "application/json")
	request.Header.Set("User-Agent", DefaultUserAgent)
	response, err := client.Do(request)
	if err != nil {
		return UsageQuota{}, fmt.Errorf("请求额度失败：%w", err)
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusForbidden {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 64<<10))
		return UsageQuota{}, ErrNotEntitled
	}
	if response.StatusCode == http.StatusUnauthorized {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 64<<10))
		return UsageQuota{}, ErrInvalidKey
	}
	if response.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 64<<10))
		return UsageQuota{}, fmt.Errorf("额度接口返回 %d", response.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, 512<<10))
	if err != nil {
		return UsageQuota{}, fmt.Errorf("读取额度失败：%w", err)
	}
	return ParseQuota(data)
}

func quotaSortClass(snapshot QuotaSnapshot, now time.Time) int {
	if snapshot.Fresh(now) {
		if snapshot.Blocked(now) {
			return 2
		}
		return 0
	}
	return 1
}

func SortAccountsByQuota(accounts []Account, quotas map[string]QuotaSnapshot, now time.Time) []Account {
	out := append([]Account(nil), accounts...)
	sort.SliceStable(out, func(i, j int) bool {
		si, sj := quotas[out[i].ID], quotas[out[j].ID]
		ci, cj := quotaSortClass(si, now), quotaSortClass(sj, now)
		if ci != cj {
			return ci < cj
		}
		if ci != 0 {
			return false
		}
		if si.Quota.Rolling.Remaining != sj.Quota.Rolling.Remaining {
			return si.Quota.Rolling.Remaining > sj.Quota.Rolling.Remaining
		}
		if si.Quota.Weekly.Remaining != sj.Quota.Weekly.Remaining {
			return si.Quota.Weekly.Remaining > sj.Quota.Weekly.Remaining
		}
		return si.Quota.Monthly.Remaining > sj.Quota.Monthly.Remaining
	})
	return out
}

package main

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/bofengqiye/ocgo-relay/internal/proxy"
)

const (
	quotaRefreshInterval = 60 * time.Second
	quotaFetchTimeout    = 15 * time.Second
)

type quotaSet struct {
	snapshots   map[string]proxy.QuotaSnapshot
	refreshing  bool
	lastRefresh time.Time
}

type quotaView struct {
	hasQuota  bool
	fresh     bool
	quota     proxy.UsageQuota
	err       string
	fetchedAt time.Time
}

type quotaLevel int

const (
	quotaLevelNormal quotaLevel = iota
	quotaLevelLow
	quotaLevelDanger
	quotaLevelBlocked
	quotaLevelStale
	quotaLevelUnknown
)

func lookupQuota(set quotaSet, accountID string, now time.Time) quotaView {
	snapshot := set.snapshots[accountID]
	if snapshot.Quota == nil {
		return quotaView{err: snapshot.Err}
	}
	return quotaView{
		hasQuota:  true,
		fresh:     snapshot.Fresh(now),
		quota:     *snapshot.Quota,
		err:       snapshot.Err,
		fetchedAt: snapshot.FetchedAt,
	}
}

func quotaLevelOf(view quotaView) (quotaLevel, string) {
	if !view.hasQuota {
		return quotaLevelUnknown, "额度未知"
	}
	if !view.fresh {
		return quotaLevelStale, "已过期"
	}
	rolling := view.quota.Rolling
	switch {
	case rolling.Status == proxy.QuotaRateLimited:
		return quotaLevelBlocked, "已限流"
	case rolling.Remaining <= 0:
		return quotaLevelBlocked, "额度耗尽"
	case rolling.Remaining < 20:
		return quotaLevelDanger, "告急"
	case rolling.Remaining < 40:
		return quotaLevelLow, "额度偏低"
	default:
		return quotaLevelNormal, "正常"
	}
}

func formatQuotaReset(reset, now time.Time) string {
	if reset.IsZero() {
		return "—"
	}
	d := reset.Sub(now)
	if d <= 0 {
		return "即将重置"
	}
	if d < time.Minute {
		return "不到 1m 后重置"
	}
	if d >= 24*time.Hour {
		days := int(d / (24 * time.Hour))
		hours := int((d % (24 * time.Hour)) / time.Hour)
		return fmt.Sprintf("%d 天 %d 时后重置", days, hours)
	}
	hours := int(d / time.Hour)
	minutes := int((d % time.Hour) / time.Minute)
	if hours > 0 {
		return fmt.Sprintf("%dh %02dm 后重置", hours, minutes)
	}
	return fmt.Sprintf("%dm 后重置", minutes)
}

func formatQuotaClock(t time.Time) string {
	if t.IsZero() {
		return "—"
	}
	return t.Local().Format("15:04")
}

func quotaErrorText(err error) string {
	switch {
	case errors.Is(err, proxy.ErrNotEntitled):
		return "未订阅或额度不可用"
	case errors.Is(err, proxy.ErrInvalidKey):
		return "密钥无效"
	default:
		return err.Error()
	}
}

func cloneQuotaSnapshots(src map[string]proxy.QuotaSnapshot) map[string]proxy.QuotaSnapshot {
	out := make(map[string]proxy.QuotaSnapshot, len(src))
	for id, snapshot := range src {
		out[id] = snapshot
	}
	return out
}

func (c *Controller) quotaLoop() {
	ticker := time.NewTicker(quotaRefreshInterval)
	defer ticker.Stop()
	for {
		select {
		case <-c.baseCtx.Done():
			return
		case <-ticker.C:
			c.post(c.refreshQuotas)
		}
	}
}

type quotaFetchResult struct {
	accountID string
	quota     proxy.UsageQuota
	err       error
	fetchedAt time.Time
}

func (c *Controller) refreshQuotas() {
	if c.cfg.FetchQuota == nil {
		return
	}
	if !c.quotaRefreshing.CompareAndSwap(false, true) {
		c.quotaPending.Store(true)
		return
	}
	accounts := append([]proxy.Account(nil), c.keySnapshot().accounts...)
	if len(accounts) == 0 {
		c.quotaRefreshing.Store(false)
		return
	}
	prev := c.quotas.Get()
	c.quotas.Set(quotaSet{
		snapshots:   cloneQuotaSnapshots(prev.snapshots),
		refreshing:  true,
		lastRefresh: prev.lastRefresh,
	})
	go func() {
		ctx, cancel := context.WithTimeout(c.baseCtx, quotaFetchTimeout)
		defer cancel()
		results := make(chan quotaFetchResult, len(accounts))
		var wg sync.WaitGroup
		for _, account := range accounts {
			wg.Add(1)
			go func(account proxy.Account) {
				defer wg.Done()
				quota, err := c.cfg.FetchQuota(ctx, account.APIKey)
				results <- quotaFetchResult{
					accountID: account.ID,
					quota:     quota,
					err:       err,
					fetchedAt: time.Now(),
				}
			}(account)
		}
		wg.Wait()
		close(results)
		if c.baseCtx.Err() != nil {
			c.quotaRefreshing.Store(false)
			return
		}
		byID := make(map[string]quotaFetchResult, len(accounts))
		for result := range results {
			byID[result.accountID] = result
		}
		c.post(func() {
			c.quotaRefreshing.Store(false)
			current := c.keySnapshot().accounts
			previous := c.quotas.Get().snapshots
			next := make(map[string]proxy.QuotaSnapshot, len(current))
			for _, account := range current {
				snapshot, ok := previous[account.ID]
				if !ok {
					snapshot = proxy.QuotaSnapshot{}
				}
				if result, found := byID[account.ID]; found {
					if result.err != nil {
						snapshot.Err = quotaErrorText(result.err)
					} else {
						quota := result.quota
						snapshot = proxy.QuotaSnapshot{Quota: &quota, FetchedAt: result.fetchedAt}
					}
				}
				next[account.ID] = snapshot
			}
			now := time.Now()
			c.quotas.Set(quotaSet{snapshots: next, refreshing: false, lastRefresh: now})
			if c.proxy != nil {
				c.proxy.SetQuotas(next)
			}
			if c.quotaPending.Swap(false) {
				c.refreshQuotas()
			}
		})
	}()
}

func (c *Controller) pruneQuotas() {
	previous := c.quotas.Get()
	current := c.keySnapshot().accounts
	next := make(map[string]proxy.QuotaSnapshot, len(current))
	for _, account := range current {
		if snapshot, ok := previous.snapshots[account.ID]; ok {
			next[account.ID] = snapshot
		}
	}
	c.quotas.Set(quotaSet{
		snapshots:   next,
		refreshing:  previous.refreshing,
		lastRefresh: previous.lastRefresh,
	})
	if c.proxy != nil {
		c.proxy.SetQuotas(next)
	}
}

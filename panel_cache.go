package main

import (
	"fmt"
	"strconv"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"

	"github.com/bofengqiye/ocgo-relay/internal/proxy"
)

const cacheHistoryLimit = 8

type cacheHistory struct {
	events []proxy.PromptCacheUsage
}

func cacheHistoryEqual(a, b cacheHistory) bool {
	if len(a.events) != len(b.events) {
		return false
	}
	for i := range a.events {
		if a.events[i] != b.events[i] {
			return false
		}
	}
	return true
}

func appendCacheEvent(events []proxy.PromptCacheUsage, event proxy.PromptCacheUsage) []proxy.PromptCacheUsage {
	keep := cacheHistoryLimit - 1
	if len(events) > keep {
		events = events[len(events)-keep:]
	}
	next := make([]proxy.PromptCacheUsage, 0, len(events)+1)
	next = append(next, events...)
	return append(next, event)
}

func clampPercent(percent int) int {
	if percent < 0 {
		return 0
	}
	if percent > 100 {
		return 100
	}
	return percent
}

func cacheBarHeight(percent int) float32 {
	return 2 + float32(clampPercent(percent))*16/100
}

func formatCompactTokens(count int) string {
	if count <= 0 {
		return "0"
	}
	if count < 1_000 {
		return strconv.Itoa(count)
	}
	k := roundedTenths(count, 1_000)
	if k < 10_000 {
		return formatTenths(k, "k")
	}
	return formatTenths(roundedTenths(count, 1_000_000), "m")
}

func roundedTenths(count, unit int) int {
	return count/unit*10 + (count%unit*10+unit/2)/unit
}

func formatTenths(tenths int, suffix string) string {
	whole := tenths / 10
	fraction := tenths % 10
	if fraction == 0 {
		return fmt.Sprintf("%d%s", whole, suffix)
	}
	return fmt.Sprintf("%d.%d%s", whole, fraction, suffix)
}

type cacheBarModel struct {
	percent int
	height  float32
	zero    bool
	last    bool
}

type cacheCardModel struct {
	percent    int
	hasPrev    bool
	delta      int
	deltaText  string
	positive   bool
	negative   bool
	tokensText string
	sourceText string
	bars       []cacheBarModel
	footLeft   string
	footRight  string
	footWarn   bool
}

func buildCacheCard(events []proxy.PromptCacheUsage) cacheCardModel {
	model := cacheCardModel{}
	if len(events) == 0 {
		return model
	}
	latest := events[len(events)-1]
	model.percent = latest.HitPercent()
	model.tokensText = fmt.Sprintf("%s / %s", formatCompactTokens(latest.CachedTokens), formatCompactTokens(latest.InputTokens))
	model.sourceText = fmt.Sprintf("OpenCode Go 响应 · 最近 %d 次", len(events))
	if len(events) > 1 {
		prev := events[len(events)-2]
		model.hasPrev = true
		model.delta = model.percent - prev.HitPercent()
		switch {
		case model.delta > 0:
			model.deltaText = fmt.Sprintf("↑ %d%%", model.delta)
			model.positive = true
		case model.delta < 0:
			model.deltaText = fmt.Sprintf("↓ %d%%", -model.delta)
			model.negative = true
		default:
			model.deltaText = "持平"
		}
		model.footLeft = fmt.Sprintf("上次 %d%% → 本次 %d%%", prev.HitPercent(), model.percent)
	} else {
		model.footLeft = fmt.Sprintf("首次请求 · 缓存读取 %s tokens", formatCompactTokens(latest.CachedTokens))
	}
	model.bars = make([]cacheBarModel, len(events))
	for i, event := range events {
		percent := event.HitPercent()
		model.bars[i] = cacheBarModel{
			percent: percent,
			height:  cacheBarHeight(percent),
			zero:    percent == 0,
			last:    i == len(events)-1,
		}
	}
	const (
		rebuildNone = iota
		rebuildSameKey
		rebuildKeySwitch
	)
	keySwitch, rebuild, lastRebuildIndex, lastRebuildKind := 0, 0, 0, rebuildNone
	for i := 1; i < len(events); i++ {
		prev, current := events[i-1], events[i]
		if prev.CachedTokens <= 0 || current.CachedTokens != 0 {
			continue
		}
		if prev.AccountID == current.AccountID && current.CacheWriteReported && current.CacheWriteTokens <= 0 {
			continue
		}
		lastRebuildIndex = i
		if prev.AccountID != current.AccountID {
			keySwitch++
			lastRebuildKind = rebuildKeySwitch
		} else {
			rebuild++
			lastRebuildKind = rebuildSameKey
		}
	}
	switch {
	case lastRebuildIndex == len(events)-1 && lastRebuildKind == rebuildKeySwitch:
		model.footRight = "本次换 Key 后重建"
		model.footWarn = true
	case lastRebuildIndex == len(events)-1 && lastRebuildKind == rebuildSameKey:
		model.footRight = "本次缓存重建"
		model.footWarn = true
	case keySwitch > 0 && rebuild == 0:
		model.footRight = fmt.Sprintf("换 Key 后重建 %d 次", keySwitch)
		model.footWarn = true
	case rebuild > 0 && keySwitch == 0:
		model.footRight = fmt.Sprintf("缓存重建 %d 次", rebuild)
		model.footWarn = true
	case keySwitch+rebuild > 0:
		model.footRight = fmt.Sprintf("缓存重建 %d 次", keySwitch+rebuild)
		model.footWarn = true
	default:
		model.footRight = fmt.Sprintf("最近 %d 次", len(events))
	}
	return model
}

var (
	colCacheCard       = core.RGBA(0x7EAAD4, 0.07)
	colCacheBorder     = core.RGB(0x355065)
	colCacheSpark      = core.RGB(0x3E5668)
	colCacheZero       = core.RGB(0x6B4E4E)
	colCacheDeltaUp    = core.RGBA(0x63C98A, 0.12)
	colCacheDeltaDown  = core.RGBA(0xDB8F8F, 0.12)
	colCacheDeltaEqual = core.RGBA(0xFFFFFF, 0.05)
)

func (c *Controller) recordCacheUsage(usage proxy.PromptCacheUsage) {
	c.post(func() {
		current := c.cacheUsage.Get()
		c.cacheUsage.Set(cacheHistory{events: appendCacheEvent(current.events, usage)})
	})
}

func (c *Controller) cacheSection() core.Node {
	history := c.cacheUsage.Get()
	if len(history.events) == 0 {
		return core.View{}
	}
	model := buildCacheCard(history.events)

	header := core.View{
		Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 5},
		Children: []core.Node{
			core.Icon{SVG: lucide.Database(), Style: core.Style{Width: core.Pt(10), Height: core.Pt(10), Color: colGo}},
			core.Text{Content: "提示词缓存", Style: core.Style{FontSize: 10.5, LineHeight: 14, FontWeight: core.FontWeightSemibold, Color: colInk}},
			core.View{Style: core.Style{FlexGrow: 1}},
			core.Text{TestID: "cache-source", Content: model.sourceText, Style: core.Style{FontFamily: core.FontMonospace, FontSize: 7.5, LineHeight: 10, Color: colFaint}},
		},
	}

	left := core.View{
		Style: core.Style{Direction: core.Row, AlignItems: core.AlignBaseline, Gap: 5},
		Children: []core.Node{
			core.Text{TestID: "cache-pct", Content: fmt.Sprintf("%d%%", model.percent), Style: core.Style{FontSize: 23, LineHeight: 24, FontWeight: core.FontWeightSemibold, Color: colInk}},
		},
	}
	if model.hasPrev {
		deltaColor, deltaBackground := colMuted, colCacheDeltaEqual
		switch {
		case model.positive:
			deltaColor, deltaBackground = colOk, colCacheDeltaUp
		case model.negative:
			deltaColor, deltaBackground = colDanger, colCacheDeltaDown
		}
		left.Children = append(left.Children, core.Text{
			TestID:  "cache-delta",
			Content: model.deltaText,
			Style:   core.Style{FontFamily: core.FontMonospace, FontSize: 8.5, LineHeight: 11, Color: deltaColor, Background: deltaBackground, CornerRadius: 10, Padding: core.Symmetric(2, 5)},
		})
	}
	left.Children = append(left.Children, core.Text{Content: "缓存命中率", Style: core.Style{FontSize: 8.5, LineHeight: 11, Color: colMuted}})

	right := core.View{
		Style: core.Style{Direction: core.Column, AlignItems: core.AlignEnd, Gap: 1},
		Children: []core.Node{
			core.Text{TestID: "cache-tokens", Content: model.tokensText, Style: core.Style{FontFamily: core.FontMonospace, FontSize: 10, LineHeight: 12, Color: colInk}},
			core.Text{Content: "缓存读取 / 输入 tokens", Style: core.Style{FontSize: 7, LineHeight: 9, Color: colFaint}},
		},
	}

	main := core.View{
		Style:    core.Style{Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifySpaceBetween, Margin: core.Edges{Top: 6}},
		Children: []core.Node{left, right},
	}

	bars := make([]core.Node, 0, len(model.bars))
	for _, bar := range model.bars {
		color := colCacheSpark
		switch {
		case bar.zero:
			color = colCacheZero
		case bar.last:
			color = colGo
		}
		bars = append(bars, core.View{
			Style: core.Style{Width: core.Pt(33), Height: core.Pt(core.Points(bar.height)), CornerRadius: 2, Background: color},
		})
	}
	spark := core.View{
		TestID:   "cache-spark",
		Style:    core.Style{Direction: core.Row, AlignItems: core.AlignEnd, Gap: 3, Height: core.Pt(19), Margin: core.Edges{Top: 7}},
		Children: bars,
	}

	footColor := colFaint
	if model.footWarn {
		footColor = colGold
	}
	foot := core.View{
		Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifySpaceBetween, Margin: core.Edges{Top: 6}},
		Children: []core.Node{
			core.Text{TestID: "cache-foot-left", Content: model.footLeft, Style: core.Style{FontFamily: core.FontMonospace, FontSize: 7.5, LineHeight: 10, Color: colFaint}},
			core.Text{TestID: "cache-foot-right", Content: model.footRight, Style: core.Style{FontFamily: core.FontMonospace, FontSize: 7.5, LineHeight: 10, Color: footColor}},
		},
	}

	return core.View{
		TestID: "cache-section",
		Style: core.Style{
			Direction:    core.Column,
			Margin:       core.Edges{Top: 9},
			Padding:      core.Edges{Top: 8, Right: 9, Bottom: 7, Left: 9},
			Background:   colCacheCard,
			BorderWidth:  1,
			BorderColor:  colCacheBorder,
			CornerRadius: 9,
		},
		Children: []core.Node{header, main, spark, foot},
	}
}

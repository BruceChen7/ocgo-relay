package main

import (
	"fmt"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"

	"github.com/bofengqiye/ocgo-relay/internal/proxy"
)

var (
	colBarTrack      = core.RGB(0x2D3633)
	colSubFill       = core.RGBA(0x7EAAD4, 0.72)
	colGoldTint      = core.RGBA(0xCDAA79, 0.12)
	colGoldBorder    = core.RGBA(0xCDAA79, 0.42)
	colDangerTint    = core.RGBA(0xDB8F8F, 0.10)
	colDangerBorder  = core.RGBA(0xDB8F8F, 0.45)
	colDangerTrack   = core.RGBA(0xDB8F8F, 0.22)
	colNeutralBorder = core.RGBA(0xFFFFFF, 0.10)
)

func quotaTextColor(level quotaLevel) core.Color {
	switch level {
	case quotaLevelLow:
		return colGold
	case quotaLevelDanger, quotaLevelBlocked:
		return colDanger
	case quotaLevelStale:
		return colOffText
	case quotaLevelUnknown:
		return colFaint
	default:
		return colInk
	}
}

func quotaFillColor(level quotaLevel, selected bool) core.Color {
	if !selected {
		return colOffRemove
	}
	switch level {
	case quotaLevelLow:
		return colGold
	case quotaLevelDanger, quotaLevelBlocked:
		return colDanger
	case quotaLevelStale, quotaLevelUnknown:
		return colOffRemove
	default:
		return colGo
	}
}

func quotaPill(text string, level quotaLevel, neutral bool) core.Node {
	style := core.Style{
		FontSize:     8,
		LineHeight:   10,
		Padding:      core.Symmetric(2, 5),
		CornerRadius: 10,
		Background:   core.RGBA(0xFFFFFF, 0.04),
		BorderWidth:  1,
		BorderColor:  colInsetBorder,
	}
	switch {
	case neutral:
		style.Color = colMuted
		style.Background = core.RGBA(0xFFFFFF, 0.05)
	case level == quotaLevelLow:
		style.Color = colGold
		style.Background = colGoldTint
		style.BorderColor = colGoldBorder
	case level == quotaLevelDanger || level == quotaLevelBlocked:
		style.Color = colDangerText
		style.Background = core.RGBA(0xDB8F8F, 0.14)
		style.BorderColor = colDangerBorder
	default:
		style.Color = colFaint
	}
	return core.Text{Content: text, Style: style}
}

func quotaRankPill(text string, primary bool) core.Node {
	style := core.Style{
		FontFamily:   core.FontMonospace,
		FontSize:     8,
		LineHeight:   10,
		Padding:      core.Symmetric(2, 5),
		CornerRadius: 10,
		Color:        colMuted,
		Background:   core.RGBA(0xFFFFFF, 0.05),
		BorderWidth:  1,
		BorderColor:  colInsetBorder,
	}
	if primary {
		style.Color = colGo
		style.Background = core.RGBA(0x7EAAD4, 0.14)
		style.BorderColor = colGoBorder
	}
	return core.Text{Content: text, Style: style}
}

func quotaBar(height core.Points, percent int, fill, track core.Color) core.Node {
	if percent < 0 {
		percent = 0
	}
	if percent > 100 {
		percent = 100
	}
	children := []core.Node{}
	if percent > 0 {
		children = append(children, core.View{
			Style: core.Style{
				Height:       core.Pt(height),
				Width:        core.Pct(float32(percent)),
				Background:   fill,
				CornerRadius: height / 2,
			},
		})
	}
	return core.View{
		Style: core.Style{
			Height:       core.Pt(height),
			Width:        core.Pct(100),
			Background:   track,
			CornerRadius: height / 2,
			Overflow:     core.Hidden,
		},
		Children: children,
	}
}

func quotaCheck() core.Node {
	return core.View{
		Style: core.Style{
			Width:          core.Pt(16),
			Height:         core.Pt(16),
			CornerRadius:   8,
			Background:     colGo,
			AlignItems:     core.AlignCenter,
			JustifyContent: core.JustifyCenter,
			FlexShrink:     core.NoShrink,
		},
		Children: []core.Node{
			core.Icon{SVG: lucide.Check(), Style: core.Style{Width: core.Pt(10), Height: core.Pt(10), Color: colAccentText}},
		},
	}
}

func quotaUpdatedText(view quotaView, now time.Time) string {
	if view.hasQuota && view.fresh {
		age := now.Sub(view.fetchedAt)
		if age < time.Minute {
			return "刚刚更新"
		}
		if age < time.Hour {
			return fmt.Sprintf("%d 分钟前更新", int(age/time.Minute))
		}
		return formatQuotaClock(view.fetchedAt) + " 更新"
	}
	if view.hasQuota {
		return "已过期"
	}
	if view.err != "" {
		return "读取失败"
	}
	return "等待刷新"
}

func quotaRefreshMeta(set quotaSet) string {
	if set.refreshing {
		return "正在刷新…"
	}
	if set.lastRefresh.IsZero() {
		return "自动每 60 秒"
	}
	return fmt.Sprintf("自动每 60 秒 · %s 更新", formatQuotaClock(set.lastRefresh))
}

func (c *Controller) quotaRefreshRow(testID, label string) core.Node {
	return core.View{
		Style: core.Style{
			Direction:      core.Row,
			AlignItems:     core.AlignCenter,
			JustifyContent: core.JustifySpaceBetween,
			Margin:         core.Edges{Top: 7},
		},
		Children: []core.Node{
			base.Button{
				TestID:    testID,
				LabelFunc: func() string { return c.quotaRefreshLabel(label) },
				Disabled:  func() bool { return c.quotas.Get().refreshing },
				OnPress:   func(core.PressEvent) { c.refreshQuotas() },
				StyleFunc: func() core.Style {
					style := core.Style{
						Direction:    core.Row,
						AlignItems:   core.AlignCenter,
						Gap:          4,
						Height:       core.Pt(22),
						Padding:      core.Symmetric(0, 8),
						CornerRadius: 6,
						Background:   colControl,
						BorderWidth:  1,
						BorderColor:  colControlBorder,
						Hover:        &core.Style{Background: colControlHover},
					}
					if c.quotas.Get().refreshing {
						style.Opacity = core.Alpha(0.6)
					}
					return style
				},
				Children: []core.Node{
					core.Icon{SVG: lucide.RefreshCw(), Style: core.Style{Width: core.Pt(9), Height: core.Pt(9), Color: colMuted}},
					core.Text{
						ContentFunc: func() string { return c.quotaRefreshLabel(label) },
						Style:       core.Style{FontSize: 8.5, LineHeight: 11, Color: colMuted},
					},
				},
			},
			core.Text{
				TestID:      testID + "-meta",
				ContentFunc: func() string { return quotaRefreshMeta(c.quotas.Get()) },
				Style:       core.Style{FontFamily: core.FontMonospace, FontSize: 7.5, LineHeight: 10, Color: colFaint},
			},
		},
	}
}

func (c *Controller) quotaRefreshLabel(fallback string) string {
	if c.quotas.Get().refreshing {
		return "正在刷新…"
	}
	return fallback
}

func (c *Controller) quotaSection() core.Node {
	now := time.Now()
	set := c.quotas.Get()
	state := c.keys.Get()
	selected := selectedAccounts(state.accounts, state.selected)
	ordered := proxy.SortAccountsByQuota(selected, set.snapshots, now)
	rows := make([]core.Node, 0, len(ordered)+2)
	rank := 0
	for i, account := range ordered {
		view := lookupQuota(set, account.ID, now)
		level, label := quotaLevelOf(view)
		rowRank := 0
		if level != quotaLevelBlocked {
			rank++
			rowRank = rank
		}
		if i < 2 {
			rows = append(rows, c.quotaHomeRow(account, view, level, label, rowRank, i == 0, now))
		} else {
			rows = append(rows, c.quotaCompactRow(account, view, level, label, now))
		}
	}
	children := []core.Node{
		core.View{
			Style: core.Style{
				Direction:      core.Row,
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifySpaceBetween,
				Margin:         core.Edges{Top: 11},
				Padding:        core.Edges{Left: 2, Right: 2},
			},
			Children: []core.Node{
				core.Text{Content: "密钥余额", Style: core.Style{FontSize: 11, LineHeight: 14, FontWeight: core.FontWeightSemibold, Color: colInk}},
				core.Text{Content: "按 5 小时剩余排序", Style: core.Style{FontFamily: core.FontMonospace, FontSize: 8.5, LineHeight: 11, Color: colGo}},
			},
		},
	}
	children = append(children, rows...)
	children = append(children,
		c.quotaRefreshRow("quota-refresh-home", "刷新额度"),
		core.Text{
			TestID:  "quota-rule-note",
			Content: "选路规则：新会话选 5 小时剩余最高的 Key；同分比周 / 月，再轮询。",
			Style:   core.Style{FontSize: 8.5, LineHeight: 12, Color: colFaint, Margin: core.Edges{Top: 6}, Padding: core.Edges{Left: 2, Right: 2}},
		},
	)
	return core.View{TestID: "quota-section", Children: children}
}

func (c *Controller) quotaHomeRow(account proxy.Account, view quotaView, level quotaLevel, label string, rank int, first bool, now time.Time) core.Node {
	rowStyle := core.Style{
		Direction:    core.Column,
		Margin:       core.Edges{Top: 6},
		Padding:      core.Edges{Top: 8, Right: 9, Bottom: 7, Left: 9},
		Background:   colInset,
		BorderWidth:  1,
		BorderColor:  colInsetBorder,
		CornerRadius: 9,
	}
	if first {
		rowStyle.Background = colGoTint
		rowStyle.BorderColor = colGoBorder
	}
	topChildren := []core.Node{
		quotaCheck(),
		core.Text{Content: maskKey(account.APIKey), Style: core.Style{FontFamily: core.FontMonospace, FontSize: 10.5, LineHeight: 14, Color: colInk}},
		core.View{Style: core.Style{FlexGrow: 1}},
	}
	if level != quotaLevelNormal && rank > 0 {
		topChildren = append(topChildren, quotaPill(label, level, false))
	}
	if rank > 0 {
		topChildren = append(topChildren, quotaRankPill(fmt.Sprintf("优先 #%d", rank), rank == 1))
	} else if level == quotaLevelBlocked {
		topChildren = append(topChildren, quotaRankPill("暂停路由", false))
	}

	big := "—"
	if view.hasQuota {
		big = fmt.Sprintf("%d%%", view.quota.Rolling.Remaining)
	}
	reset := "—"
	windowLabel := "5 小时窗口"
	if view.hasQuota {
		reset = formatQuotaReset(view.quota.Rolling.ResetsAt, now)
	} else if view.err != "" {
		windowLabel = "额度未知"
	} else {
		windowLabel = "等待刷新"
	}
	if view.hasQuota && !view.fresh {
		windowLabel = "5 小时窗口 · 已过期"
	}
	main := core.View{
		Style: core.Style{
			Direction:      core.Row,
			AlignItems:     core.AlignEnd,
			JustifyContent: core.JustifySpaceBetween,
			Margin:         core.Edges{Top: 7},
		},
		Children: []core.Node{
			core.View{
				Style: core.Style{Direction: core.Row, AlignItems: core.AlignBaseline, Gap: 5},
				Children: []core.Node{
					core.Text{TestID: "home-remaining-" + account.ID, Content: big, Style: core.Style{FontSize: 22, LineHeight: 24, FontWeight: core.FontWeightSemibold, Color: quotaTextColor(level)}},
					core.Text{Content: "5 小时剩余", Style: core.Style{FontSize: 9, LineHeight: 12, Color: colMuted}},
				},
			},
			core.View{
				Style: core.Style{Direction: core.Column, AlignItems: core.AlignEnd, Gap: 1},
				Children: []core.Node{
					core.Text{Content: windowLabel, Style: core.Style{FontSize: 9, LineHeight: 12, Color: colMuted}},
					core.Text{
						TestID:  "home-reset-" + account.ID,
						Content: reset,
						Style: core.Style{
							FontFamily: core.FontMonospace,
							FontSize:   8.5,
							LineHeight: 11,
							Color: func() core.Color {
								if level == quotaLevelBlocked || level == quotaLevelDanger {
									return colDangerText
								}
								if level == quotaLevelStale || level == quotaLevelUnknown {
									return colFaint
								}
								return colInk
							}(),
						},
					},
				},
			},
		},
	}

	track := colBarTrack
	if level == quotaLevelBlocked || level == quotaLevelDanger {
		track = colDangerTrack
	}
	percent := 0
	if view.hasQuota {
		percent = view.quota.Rolling.Remaining
	}
	fill := quotaFillColor(level, true)
	bar := quotaBar(5, percent, fill, track)

	weekly, monthly := "—", "—"
	if view.hasQuota {
		weekly = fmt.Sprintf("%d%%", view.quota.Weekly.Remaining)
		monthly = fmt.Sprintf("%d%%", view.quota.Monthly.Remaining)
	}
	subColor := colMuted
	if level == quotaLevelStale || level == quotaLevelUnknown {
		subColor = colFaint
	}
	sub := core.View{
		Style: core.Style{
			Direction:      core.Row,
			AlignItems:     core.AlignCenter,
			JustifyContent: core.JustifySpaceBetween,
			Margin:         core.Edges{Top: 6},
		},
		Children: []core.Node{
			core.View{
				Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 9},
				Children: []core.Node{
					core.Text{Content: "周剩余 " + weekly, Style: core.Style{FontFamily: core.FontMonospace, FontSize: 8, LineHeight: 11, Color: colFaint}},
					core.Text{Content: "月剩余 " + monthly, Style: core.Style{FontFamily: core.FontMonospace, FontSize: 8, LineHeight: 11, Color: colFaint}},
				},
			},
			core.Text{Content: quotaUpdatedText(view, now), Style: core.Style{FontFamily: core.FontMonospace, FontSize: 7.5, LineHeight: 10, Color: subColor}},
		},
	}

	return core.View{
		TestID: "quota-row-" + account.ID,
		Style:  rowStyle,
		Children: []core.Node{
			core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6, Height: core.Pt(16)}, Children: topChildren},
			main,
			core.View{Style: core.Style{Margin: core.Edges{Top: 7}}, Children: []core.Node{bar}},
			sub,
		},
	}
}

func (c *Controller) quotaCompactRow(account proxy.Account, view quotaView, level quotaLevel, label string, now time.Time) core.Node {
	style := core.Style{
		Direction:    core.Row,
		AlignItems:   core.AlignCenter,
		Gap:          6,
		Height:       core.Pt(28),
		Margin:       core.Edges{Top: 5},
		Padding:      core.Edges{Left: 8, Right: 7},
		CornerRadius: 7,
		Background:   colInset,
		BorderWidth:  1,
		BorderColor:  colInsetBorder,
		Hover:        &core.Style{Background: colHover},
	}
	if level == quotaLevelBlocked || level == quotaLevelDanger {
		style.Background = core.RGBA(0xDB8F8F, 0.055)
		style.BorderColor = colDangerBorder
	}
	value := "—"
	if view.hasQuota {
		value = fmt.Sprintf("5 小时剩余 %d%%", view.quota.Rolling.Remaining)
	}
	valueColor := colDanger
	if level != quotaLevelBlocked && level != quotaLevelDanger {
		valueColor = quotaTextColor(level)
	}
	reset := "—"
	if view.hasQuota {
		reset = formatQuotaReset(view.quota.Rolling.ResetsAt, now)
	}
	return base.Button{
		TestID:  "quota-more-" + account.ID,
		Label:   "查看 " + maskKey(account.APIKey) + " 的额度详情",
		OnPress: func(core.PressEvent) { c.openKeyForm() },
		Style:   style,
		Children: []core.Node{
			core.Text{Content: maskKey(account.APIKey), Style: core.Style{FontFamily: core.FontMonospace, FontSize: 9.5, LineHeight: 13, Color: colInk}},
			quotaPill(label, level, false),
			core.Text{TestID: "quota-more-value-" + account.ID, Content: value, Style: core.Style{FontFamily: core.FontMonospace, FontSize: 8.5, LineHeight: 11, Color: valueColor}},
			core.Text{Content: reset, Style: core.Style{FontFamily: core.FontMonospace, FontSize: 7.5, LineHeight: 10, Color: colFaint}},
			core.View{Style: core.Style{FlexGrow: 1}},
			core.Icon{SVG: lucide.ChevronRight(), Style: core.Style{Width: core.Pt(9), Height: core.Pt(9), Color: colMuted}},
		},
	}
}

func (c *Controller) accountList() core.Node {
	now := time.Now()
	set := c.quotas.Get()
	state := c.keys.Get()
	accounts := state.accounts
	selected := state.selected
	active := selectedCount(accounts, selected)
	selectedPool := selectedAccounts(accounts, selected)
	ordered := proxy.SortAccountsByQuota(selectedPool, set.snapshots, now)
	for _, account := range accounts {
		if !selected[account.ID] {
			ordered = append(ordered, account)
		}
	}
	rows := make([]core.Node, 0, len(ordered))
	rank := 0
	for _, account := range ordered {
		on := selected[account.ID]
		view := lookupQuota(set, account.ID, now)
		level, label := quotaLevelOf(view)
		rowRank := 0
		if on && level != quotaLevelBlocked {
			rank++
			rowRank = rank
		}
		rows = append(rows, c.quotaAccountRow(account, on, active, view, level, label, rowRank, now))
	}
	return core.View{TestID: "account-list", Style: core.Style{Margin: core.Edges{Top: 6}}, Children: rows}
}

func (c *Controller) quotaAccountRow(account proxy.Account, on bool, active int, view quotaView, level quotaLevel, label string, rank int, now time.Time) core.Node {
	rowStyle := core.Style{
		Direction:    core.Column,
		Margin:       core.Edges{Bottom: 6},
		Padding:      core.Edges{Top: 7, Right: 8, Bottom: 7, Left: 8},
		Background:   colGoTint,
		BorderWidth:  1,
		BorderColor:  colGoBorder,
		CornerRadius: 9,
	}
	if !on {
		rowStyle.Background = colInset
		rowStyle.BorderColor = colInsetBorder
	} else if level == quotaLevelBlocked || level == quotaLevelDanger {
		rowStyle.Background = core.RGBA(0xDB8F8F, 0.055)
		rowStyle.BorderColor = colDangerBorder
	} else if rank == 1 {
		rowStyle.Background = colGoTintHover
	}
	keyColor := colInk
	if !on {
		keyColor = colOffText
	}
	topChildren := []core.Node{
		c.accountSelectButton(account.ID, on, active),
		core.Text{TestID: "account-key-" + account.ID, Content: maskKey(account.APIKey), Style: core.Style{FontFamily: core.FontMonospace, FontSize: 10.5, LineHeight: 14, Color: keyColor}},
		core.View{Style: core.Style{FlexGrow: 1}},
	}
	if !on {
		topChildren = append(topChildren, quotaPill("未参与路由", quotaLevelUnknown, true))
	} else {
		if level != quotaLevelNormal {
			topChildren = append(topChildren, quotaPill(label, level, false))
		}
		if rank > 0 {
			topChildren = append(topChildren, quotaRankPill(fmt.Sprintf("路由 #%d", rank), rank == 1))
		} else if level == quotaLevelBlocked {
			topChildren = append(topChildren, quotaRankPill("暂停路由", false))
		}
	}
	if len(c.keys.Get().accounts) > 1 {
		removeColor := colMuted
		if !on {
			removeColor = colOffRemove
		}
		topChildren = append(topChildren, base.Button{
			TestID:  "account-remove-" + account.ID,
			Label:   "移除 Key",
			OnPress: func(core.PressEvent) { c.removeAccount(account.ID) },
			Style: core.Style{
				Width:          core.Pt(20),
				Height:         core.Pt(20),
				CornerRadius:   6,
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifyCenter,
				Hover:          &core.Style{Background: colHover},
			},
			Children: []core.Node{
				core.Icon{SVG: lucide.X(), Style: core.Style{Width: core.Pt(11), Height: core.Pt(11), Color: removeColor}},
			},
		})
	} else {
		topChildren = append(topChildren, core.Text{Content: "已保存", Style: core.Style{FontSize: 8.5, LineHeight: 11, Color: colFaint}})
	}

	big := "—"
	if view.hasQuota {
		big = fmt.Sprintf("%d%%", view.quota.Rolling.Remaining)
	}
	bigColor := quotaTextColor(level)
	if !on {
		bigColor = colOffText
	}
	windowLabel := "5 小时剩余"
	if on && level == quotaLevelNormal {
		windowLabel = "5 小时剩余 · 正常"
	} else if on && level == quotaLevelBlocked {
		windowLabel = "5 小时剩余 · 本轮剔除"
	} else if !on {
		windowLabel = "5 小时剩余"
	}
	reset := "—"
	exact := "—"
	if view.hasQuota {
		reset = formatQuotaReset(view.quota.Rolling.ResetsAt, now)
		exact = formatQuotaClock(view.quota.Rolling.ResetsAt) + " 重置"
	}
	if !on {
		reset = "—"
		exact = "未参与选路"
	} else if !view.hasQuota {
		exact = "等待刷新"
	} else if !view.fresh {
		reset = "已过期"
		exact = quotaUpdatedText(view, now)
	}
	resetColor := colInk
	switch {
	case !on || level == quotaLevelUnknown || level == quotaLevelStale:
		resetColor = colOffText
	case on && (level == quotaLevelDanger || level == quotaLevelBlocked):
		resetColor = colDangerText
	}
	primary := core.View{
		Style: core.Style{
			Direction:      core.Row,
			AlignItems:     core.AlignEnd,
			JustifyContent: core.JustifySpaceBetween,
			Margin:         core.Edges{Top: 6},
		},
		Children: []core.Node{
			core.View{
				Style: core.Style{Direction: core.Row, AlignItems: core.AlignBaseline, Gap: 5},
				Children: []core.Node{
					core.Text{TestID: "account-remaining-" + account.ID, Content: big, Style: core.Style{FontSize: 20, LineHeight: 22, FontWeight: core.FontWeightSemibold, Color: bigColor}},
					core.Text{Content: windowLabel, Style: core.Style{FontSize: 8.5, LineHeight: 12, Color: colMuted}},
				},
			},
			core.View{
				Style: core.Style{Direction: core.Column, AlignItems: core.AlignEnd, Gap: 1},
				Children: []core.Node{
					core.Text{TestID: "account-reset-" + account.ID, Content: reset, Style: core.Style{FontFamily: core.FontMonospace, FontSize: 9, LineHeight: 12, Color: resetColor}},
					core.Text{Content: exact, Style: core.Style{FontFamily: core.FontMonospace, FontSize: 7.5, LineHeight: 10, Color: colFaint}},
				},
			},
		},
	}

	track := colBarTrack
	if on && (level == quotaLevelBlocked || level == quotaLevelDanger) {
		track = colDangerTrack
	}
	percent := 0
	if view.hasQuota {
		percent = view.quota.Rolling.Remaining
	}
	bar := quotaBar(5, percent, quotaFillColor(level, on), track)

	weeklyVal, monthlyVal := "—", "—"
	weeklyPct, monthlyPct := 0, 0
	if view.hasQuota {
		weeklyPct = view.quota.Weekly.Remaining
		monthlyPct = view.quota.Monthly.Remaining
		weeklyVal = fmt.Sprintf("%d%%", weeklyPct)
		monthlyVal = fmt.Sprintf("%d%%", monthlyPct)
	}
	sub := core.View{
		Style: core.Style{
			Direction:  core.Row,
			AlignItems: core.AlignCenter,
			Gap:        8,
			Margin:     core.Edges{Top: 7},
		},
		Children: []core.Node{
			c.quotaSubMeter("周剩余", weeklyVal, weeklyPct, on, view.hasQuota),
			c.quotaSubMeter("月剩余", monthlyVal, monthlyPct, on, view.hasQuota),
		},
	}

	return core.View{
		TestID: "account-row-" + account.ID,
		Style:  rowStyle,
		Children: []core.Node{
			core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6}, Children: topChildren},
			primary,
			core.View{Style: core.Style{Margin: core.Edges{Top: 6}}, Children: []core.Node{bar}},
			sub,
		},
	}
}

func (c *Controller) quotaSubMeter(label, value string, percent int, on bool, hasQuota bool) core.Node {
	labelColor := colFaint
	valueColor := colMuted
	fill := colSubFill
	if !on {
		labelColor = colOffRemove
		valueColor = colOffText
		fill = colOffRemove
	}
	if !hasQuota {
		percent = 0
	}
	return core.View{
		Style: core.Style{Direction: core.Column, Gap: 3, FlexGrow: 1},
		Children: []core.Node{
			core.View{
				Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifySpaceBetween},
				Children: []core.Node{
					core.Text{Content: label, Style: core.Style{FontFamily: core.FontMonospace, FontSize: 8, LineHeight: 11, Color: labelColor}},
					core.Text{Content: value, Style: core.Style{FontFamily: core.FontMonospace, FontSize: 8, LineHeight: 11, Color: valueColor}},
				},
			},
			quotaBar(3, percent, fill, colBarTrack),
		},
	}
}

func (c *Controller) quotaRulesCallout() core.Node {
	return core.View{
		TestID: "quota-rules",
		Style: core.Style{
			Direction:    core.Row,
			Gap:          7,
			Margin:       core.Edges{Top: 8},
			Padding:      core.Edges{Top: 8, Right: 9, Bottom: 8, Left: 9},
			Background:   colInset,
			BorderWidth:  1,
			BorderColor:  colInsetBorder,
			CornerRadius: 8,
		},
		Children: []core.Node{
			core.View{Style: core.Style{Width: core.Pt(2), Background: colGo, CornerRadius: 1, FlexShrink: core.NoShrink}},
			core.View{
				Style: core.Style{Direction: core.Column, FlexGrow: 1},
				Children: []core.Node{
					core.Text{Content: "排序规则", Style: core.Style{FontSize: 9.5, LineHeight: 13, FontWeight: core.FontWeightSemibold, Color: colInk}},
					core.Text{
						TestID:  "quota-rules-text",
						Content: "候选：已选中且 5 小时未限流的 Key。排序：5 小时剩余 % → 周剩余 % → 月剩余 % → 轮询。绑定：同一会话沿用绑定 Key 保留缓存；绑定 Key 限流或取消选中时重新选择。",
						Style:   core.Style{FontSize: 8.5, LineHeight: 12, Color: colMuted, Margin: core.Edges{Top: 3}},
					},
				},
			},
		},
	}
}

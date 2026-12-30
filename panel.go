package main

import (
	"fmt"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/bofengqiye/ocgo-relay/internal/proxy"
)

var (
	colInk           = core.RGB(0xF2F5EF)
	colMuted         = core.RGB(0xA3ADA6)
	colFaint         = core.RGB(0x7E8A84)
	colGo            = core.RGB(0x7EAAD4)
	colGoHover       = core.RGB(0x93BBE0)
	colGoBorder      = core.RGB(0x4E6E89)
	colGoTint        = core.RGBA(0x7EAAD4, 0.08)
	colGoTintHover   = core.RGBA(0x7EAAD4, 0.14)
	colOffText       = core.RGB(0x8C9791)
	colOffRemove     = core.RGB(0x6B7671)
	colCheckOff      = core.RGB(0x4C5752)
	colOk            = core.RGB(0x63C98A)
	colGold          = core.RGB(0xCDAA79)
	colDanger        = core.RGB(0xDB8F8F)
	colDangerText    = core.RGB(0xE7B7B7)
	colCard          = core.RGB(0x1E2322)
	colCardBorder    = core.RGB(0x3A4340)
	colInset         = core.RGB(0x141918)
	colInsetBorder   = core.RGB(0x2D3633)
	colDivider       = core.RGBA(0xFFFFFF, 0.085)
	colControl       = core.RGB(0x222927)
	colControlBorder = core.RGB(0x343D3A)
	colControlHover  = core.RGB(0x2A322F)
	colHover         = core.RGBA(0xFFFFFF, 0.07)
	colHoverActive   = core.RGBA(0xFFFFFF, 0.11)
	colAccentText    = core.RGB(0x0E1413)
)

func labelOf(s string) func() string {
	return func() string { return s }
}

func (c *Controller) panelView(cx *core.Scope) core.Node {
	cx.OnKey("mod+q", c.quit)
	cx.OnKey("mod+l", c.openLog)
	cx.OnKey("mod+,", c.openKeyForm)
	return core.View{
		TestID: "panel-root",
		Style:  core.Style{Width: core.Pt(panelWidth), Padding: core.All(22)},
		Children: []core.Node{
			core.View{
				TestID: "panel-card",
				Style: core.Style{
					Direction:    core.Column,
					Width:        core.Pt(336),
					Padding:      core.Edges{Top: 13, Right: 13, Bottom: 9, Left: 13},
					Background:   colCard,
					BorderWidth:  1,
					BorderColor:  colCardBorder,
					CornerRadius: 14,
					Shadows: []core.BoxShadow{
						{Offset: core.Point{Y: 6}, Blur: 18, Spread: -5, Color: core.RGBA(0x000000, 0.45)},
					},
				},
				Children: []core.Node{
					core.Show{
						When: func() bool { return c.view.Get() == ViewKeyForm },
						Then: func(*core.Scope) core.Node { return c.keyFormView() },
						Else: func(*core.Scope) core.Node { return c.homeView() },
					},
				},
			},
		},
	}
}

func (c *Controller) homeView() core.Node {
	return core.View{
		TestID: "home-view",
		Children: []core.Node{
			c.header(false),
			c.statusRow(),
			divider(),
			core.Show{
				When: func() bool { return c.phase.Get() == PhaseNoKey },
				Then: func(*core.Scope) core.Node { return c.noKeySection() },
				Else: func(*core.Scope) core.Node {
					return core.Show{
						When: func() bool { return c.phase.Get() == PhaseLoading },
						Then: func(*core.Scope) core.Node { return c.loadingSection() },
						Else: func(*core.Scope) core.Node { return c.endpointSection() },
					}
				},
			},
			core.Show{
				When: func() bool { return c.notice.Get() != "" },
				Then: func(*core.Scope) core.Node { return c.noticeBox() },
			},
			divider(),
			c.menuRow("menu-key", "OpenCode Go 密钥…", "⌘,", c.openKeyForm, c.menuKeyCount()),
			c.menuRow("menu-login", "登录时启动", "", c.toggleLaunchAtLogin, c.loginCheck()),
			c.menuRow("menu-logs", "打开日志…", "⌘L", c.openLog, nil),
			core.View{Style: core.Style{Height: core.Pt(1), Background: colDivider, Margin: core.Edges{Top: 4, Bottom: 4}}},
			c.menuRow("menu-quit", "退出 OCGo Relay", "⌘Q", c.quit, nil),
		},
	}
}

func (c *Controller) keyFormView() core.Node {
	return core.View{
		TestID: "key-view",
		Children: []core.Node{
			c.header(true),
			core.View{
				Style: core.Style{
					Direction:      core.Row,
					AlignItems:     core.AlignCenter,
					JustifyContent: core.JustifySpaceBetween,
					Margin:         core.Edges{Top: 12},
				},
				Children: []core.Node{
					core.Text{
						TestID: "key-title",
						ContentFunc: func() string {
							if len(c.keys.Get().accounts) > 0 {
								return "OpenCode Go 密钥"
							}
							return "添加 OpenCode Go 密钥"
						},
						Style: core.Style{FontSize: 12.5, LineHeight: 16, FontWeight: core.FontWeightSemibold, Color: colInk},
					},
					base.Button{
						TestID:  "key-open-console",
						Label:   "打开 OpenCode Console",
						OnPress: func(core.PressEvent) { c.openConsole() },
						Style: core.Style{
							Direction:    core.Row,
							AlignItems:   core.AlignCenter,
							Gap:          3,
							Padding:      core.Edges{Top: 2, Bottom: 2, Left: 2, Right: 2},
							CornerRadius: 6,
						},
						Children: []core.Node{
							core.Text{Content: "打开 Console", Style: core.Style{FontSize: 9, LineHeight: 12, FontWeight: core.FontWeightMedium, Color: colGo}},
							core.Icon{SVG: lucide.ArrowUpRight(), Style: core.Style{Width: core.Pt(11), Height: core.Pt(11), Color: colGo}},
						},
					},
				},
			},
			core.Text{
				ContentFunc: func() string {
					if len(c.keys.Get().accounts) > 0 {
						return "选中的密钥参与路由；同一会话（含子代理）固定使用一个 Key。新会话在选中的密钥间轮询。"
					}
					return "在 OpenCode Console → API keys 创建个人密钥，以 oc_sk_ 开头。"
				},
				Style: core.Style{FontSize: 10.5, LineHeight: 15, Color: colMuted, Margin: core.Edges{Top: 5}},
			},
			core.Show{
				When: func() bool { return c.notice.Get() != "" },
				Then: func(*core.Scope) core.Node { return c.noticeBox() },
			},
			core.Show{
				When: func() bool { return len(c.keys.Get().accounts) > 0 },
				Then: func(*core.Scope) core.Node {
					return core.View{
						TestID: "account-section",
						Children: []core.Node{
							c.selectionHeader(),
							core.Dynamic(func(*core.Scope) core.Node { return c.accountList() }),
							core.Text{
								TestID:  "account-hint",
								Content: "未选中的密钥仍保留在本机，但不参与路由。",
								Style:   core.Style{FontSize: 8.5, LineHeight: 12, Color: colFaint, Margin: core.Edges{Top: 6}, Padding: core.Edges{Left: 2, Right: 2}},
							},
							divider(),
						},
					}
				},
			},
			core.View{
				Style: core.Style{
					Direction:      core.Row,
					AlignItems:     core.AlignCenter,
					JustifyContent: core.JustifySpaceBetween,
					Margin:         core.Edges{Top: 11},
					Padding:        core.Edges{Left: 2, Right: 2},
				},
				Children: []core.Node{
					core.Text{Content: "GO API 密钥", Style: core.Style{FontSize: 8.5, LineHeight: 11, FontFamily: core.FontMonospace, Color: colFaint}},
					core.Text{Content: "⌘V 粘贴", Style: core.Style{FontSize: 8.5, LineHeight: 11, FontFamily: core.FontMonospace, Color: colFaint}},
				},
			},
			core.View{
				Style: core.Style{
					Direction:  core.Row,
					AlignItems: core.AlignCenter,
					Gap:        7,
					Margin:     core.Edges{Top: 6},
				},
				Children: []core.Node{
					ui.Input{
						TestID:         "key-input",
						Value:          func() string { return c.keyDraft.Get() },
						OnChange:       c.onKeyDraftChange,
						Placeholder:    "oc_sk_...",
						MaskedFunc:     func() bool { return !c.keyVisible.Get() },
						Disabled:       func() bool { return c.validation.Get().Phase == ValidationChecking },
						AutoFocus:      true,
						NoAutoCorrect:  true,
						AutoCapitalize: core.AutoCapitalizeNone,
						OnFocus:        func() { c.keyFocused.Set(true) },
						OnBlur:         func() { c.keyFocused.Set(false) },
						OnSubmit:       func(string) { c.submitKey() },
						StyleFunc: func() core.Style {
							border := colControlBorder
							if c.keyFocused.Get() {
								border = colGo
							}
							return core.Style{
								FlexGrow:         1,
								Height:           core.Pt(38),
								Padding:          core.Symmetric(0, 10),
								FontSize:         12,
								FontFamily:       core.FontMonospace,
								Background:       colInset,
								Color:            colInk,
								PlaceholderColor: colFaint,
								BorderWidth:      1,
								BorderColor:      border,
								CornerRadius:     9,
							}
						},
					},
					c.showKeyButton(),
				},
			},
			c.validationRow(),
			c.saveKeyButton(),
			noteLine(lucide.Lock(), "仅保存在本机钥匙串；不会写入日志", core.Edges{Top: 9}),
		},
	}
}

func (c *Controller) selectionHeader() core.Node {
	return core.View{
		Style: core.Style{
			Direction:      core.Row,
			AlignItems:     core.AlignCenter,
			JustifyContent: core.JustifySpaceBetween,
			Margin:         core.Edges{Top: 9},
			Padding:        core.Edges{Left: 2, Right: 2},
		},
		Children: []core.Node{
			core.Text{
				Content: "参与路由",
				Style:   core.Style{FontSize: 8.5, LineHeight: 11, FontFamily: core.FontMonospace, Color: colFaint},
			},
			core.Text{
				TestID: "account-selected-count",
				ContentFunc: func() string {
					state := c.keys.Get()
					return fmt.Sprintf("已选 %d / %d", selectedCount(state.accounts, state.selected), len(state.accounts))
				},
				Style: core.Style{FontSize: 8.5, LineHeight: 11, FontFamily: core.FontMonospace, Color: colGo},
			},
		},
	}
}

func (c *Controller) accountSelectButton(accountID string, on bool, active int) core.Node {
	style := core.Style{
		Width:          core.Pt(16),
		Height:         core.Pt(16),
		CornerRadius:   8,
		AlignItems:     core.AlignCenter,
		JustifyContent: core.JustifyCenter,
	}
	children := []core.Node{}
	if on {
		style.Background = colGo
		children = append(children, core.Icon{
			SVG:   lucide.Check(),
			Style: core.Style{Width: core.Pt(10), Height: core.Pt(10), Color: colAccentText},
		})
	} else {
		style.BorderWidth = 1
		style.BorderColor = colCheckOff
	}
	return base.Button{
		TestID: "account-select-" + accountID,
		LabelFunc: func() string {
			if on {
				return "取消该密钥参与路由"
			}
			return "让该密钥参与路由"
		},
		Role:    core.RoleCheckbox,
		Checked: func() bool { return on },
		Disabled: func() bool {
			if c.validation.Get().Phase == ValidationChecking {
				return true
			}
			return on && active <= 1
		},
		HitSlop:  core.All(4),
		OnPress:  func(core.PressEvent) { c.toggleAccount(accountID) },
		Style:    style,
		Children: children,
	}
}

func (c *Controller) accountList() core.Node {
	state := c.keys.Get()
	accounts := state.accounts
	selected := state.selected
	active := selectedCount(accounts, selected)
	rows := make([]core.Node, 0, len(accounts))
	for _, account := range accounts {
		account := account
		on := selected[account.ID]
		keyColor := colInk
		if !on {
			keyColor = colOffText
		}
		rowChildren := []core.Node{
			c.accountSelectButton(account.ID, on, active),
			core.Text{
				TestID:  "account-key-" + account.ID,
				Content: maskKey(account.APIKey),
				Style:   core.Style{FontFamily: core.FontMonospace, FontSize: 10.5, LineHeight: 14, Color: keyColor},
			},
			core.View{Style: core.Style{FlexGrow: 1}},
		}
		if len(accounts) > 1 {
			removeColor := colMuted
			if !on {
				removeColor = colOffRemove
			}
			rowChildren = append(rowChildren, base.Button{
				TestID:  "account-remove-" + account.ID,
				Label:   "移除 Key",
				OnPress: func(core.PressEvent) { c.removeAccount(account.ID) },
				Style: core.Style{
					Width:          core.Pt(24),
					Height:         core.Pt(24),
					CornerRadius:   6,
					AlignItems:     core.AlignCenter,
					JustifyContent: core.JustifyCenter,
					Hover:          &core.Style{Background: colHover},
				},
				Children: []core.Node{
					core.Icon{SVG: lucide.X(), Style: core.Style{Width: core.Pt(12), Height: core.Pt(12), Color: removeColor}},
				},
			})
		} else {
			rowChildren = append(rowChildren, core.Text{Content: "已保存", Style: core.Style{FontSize: 8.5, LineHeight: 11, Color: colFaint}})
		}
		rowStyle := core.Style{
			Direction:    core.Row,
			AlignItems:   core.AlignCenter,
			Gap:          8,
			Height:       core.Pt(34),
			Padding:      core.Edges{Left: 9, Right: 5},
			Background:   colInset,
			BorderWidth:  1,
			BorderColor:  colInsetBorder,
			CornerRadius: 8,
			Margin:       core.Edges{Bottom: 5},
		}
		if on {
			rowStyle.Background = colGoTint
			rowStyle.BorderColor = colGoBorder
		}
		rows = append(rows, core.View{Style: rowStyle, Children: rowChildren})
	}
	return core.View{TestID: "account-list", Style: core.Style{Margin: core.Edges{Top: 6}}, Children: rows}
}

func (c *Controller) header(keyForm bool) core.Node {
	children := []core.Node{
		brandMark(),
		core.View{
			Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6},
			Children: []core.Node{
				core.Text{Content: appTitle, Style: core.Style{FontSize: 13, LineHeight: 16, FontWeight: core.FontWeightSemibold, Color: colInk}},
				core.Text{Content: "v" + appVersion, Style: core.Style{FontSize: 9, LineHeight: 11, Color: colFaint, Margin: core.Edges{Top: 3}}},
			},
		},
		core.View{Style: core.Style{FlexGrow: 1}},
	}
	if keyForm {
		children = append(children, c.iconButton("key-close", "关闭", lucide.X(), 24, c.closeKeyForm))
	} else {
		children = append(children, ui.Switch{
			TestID:  "proxy-switch",
			Label:   "启动代理",
			Checked: func() bool { phase := c.phase.Get(); return phase == PhaseRunning || phase == PhaseStarting },
			Disabled: func() bool {
				phase := c.phase.Get()
				return phase == PhaseNoKey || phase == PhaseLoading || phase == PhaseStarting || phase == PhaseStopping
			},
			OnChange: func(on bool) { c.onSwitch(on) },
		})
	}
	return core.View{
		Style:    core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 9},
		Children: children,
	}
}

func brandMark() core.Node {
	return core.View{
		Style: core.Style{
			Width:          core.Pt(24),
			Height:         core.Pt(24),
			CornerRadius:   7,
			BorderWidth:    1.4,
			BorderColor:    colInk,
			AlignItems:     core.AlignCenter,
			JustifyContent: core.JustifyCenter,
			FlexShrink:     core.NoShrink,
		},
		Children: []core.Node{
			core.Icon{SVG: lucide.ArrowRight(), Style: core.Style{Width: core.Pt(14), Height: core.Pt(14), Color: colGo}},
		},
	}
}

func (c *Controller) statusRow() core.Node {
	return core.View{
		Style: core.Style{
			Direction:  core.Row,
			AlignItems: core.AlignCenter,
			Gap:        7,
			Margin:     core.Edges{Top: 9},
			Padding:    core.Edges{Left: 2, Right: 2},
		},
		Children: []core.Node{
			core.View{
				StyleFunc: func() core.Style {
					return core.Style{
						Width:        core.Pt(6),
						Height:       core.Pt(6),
						CornerRadius: 3,
						FlexShrink:   core.NoShrink,
						Background:   statusDotColor(c.phase.Get()),
					}
				},
			},
			core.Text{
				TestID:      "proxy-status",
				ContentFunc: func() string { return phaseStatusText(c.phase.Get()) },
				StyleFunc: func() core.Style {
					color := colMuted
					if phase := c.phase.Get(); phase == PhaseRunning || phase == PhaseNoKey {
						color = colInk
					}
					return core.Style{FontSize: 12, LineHeight: 16, FontWeight: core.FontWeightMedium, Color: color}
				},
			},
			core.View{Style: core.Style{FlexGrow: 1}},
			core.Text{
				TestID:      "proxy-meta",
				ContentFunc: c.statusMeta,
				Style:       core.Style{FontSize: 9, LineHeight: 12, FontFamily: core.FontMonospace, Color: colFaint},
			},
		},
	}
}

func (c *Controller) statusMeta() string {
	switch c.phase.Get() {
	case PhaseRunning:
		if up := c.uptime.Get(); up != "" {
			return "已运行 " + up
		}
		return "已运行"
	case PhaseNoKey:
		return "添加后即可启动"
	case PhaseStopped:
		return "未监听端口"
	default:
		return ""
	}
}

func (c *Controller) loadingSection() core.Node {
	return core.View{
		TestID: "loading-section",
		Children: []core.Node{
			core.Text{
				Content: "正在读取本机钥匙串…",
				Style:   core.Style{FontSize: 11, LineHeight: 16, Color: colMuted, Margin: core.Edges{Top: 8, Bottom: 8}},
			},
		},
	}
}

func (c *Controller) noKeySection() core.Node {
	return core.View{
		TestID: "no-key-section",
		Children: []core.Node{
			labelRow("开始使用", "仅保存在本机", true),
			core.Text{
				Content: "还没有 OpenCode Go 密钥",
				Style:   core.Style{FontSize: 12.5, LineHeight: 16, FontWeight: core.FontWeightSemibold, Color: colInk, Margin: core.Edges{Top: 8}},
			},
			core.Text{
				Content: "在 Console → API keys 创建个人密钥（oc_sk_…），粘贴到网关后即可启动代理。",
				Style:   core.Style{FontSize: 10.5, LineHeight: 15, Color: colMuted, Margin: core.Edges{Top: 5}},
			},
			c.primaryButton("add-key", labelOf("添加 OpenCode Go 密钥…"), lucide.Key(), c.openKeyForm, nil, core.Edges{Top: 11}),
			noteLine(lucide.Lock(), "存入本机钥匙串，不会写入日志", core.Edges{Top: 9}),
		},
	}
}

func (c *Controller) endpointSection() core.Node {
	return core.View{
		TestID: "endpoint-section",
		Children: []core.Node{
			labelRow("本地端点", "仅本机", true),
			core.View{
				Style: core.Style{
					Direction:    core.Row,
					AlignItems:   core.AlignCenter,
					Gap:          8,
					Height:       core.Pt(38),
					Margin:       core.Edges{Top: 6},
					Padding:      core.Edges{Left: 10, Right: 6},
					Background:   colInset,
					BorderWidth:  1,
					BorderColor:  colInsetBorder,
					CornerRadius: 9,
				},
				Children: []core.Node{
					core.Text{
						TestID:  "endpoint-url",
						Content: c.endpoint,
						Style:   core.Style{FlexGrow: 1, FontFamily: core.FontMonospace, FontSize: 11.5, LineHeight: 14, Color: colInk},
					},
					c.copyButton(),
				},
			},
			core.View{
				Style: core.Style{
					Direction:      core.Row,
					AlignItems:     core.AlignCenter,
					JustifyContent: core.JustifySpaceBetween,
					Margin:         core.Edges{Top: 7},
					Padding:        core.Edges{Left: 2, Right: 2},
				},
				Children: []core.Node{
					core.Text{
						Content: "OpenAI /v1 · Anthropic /messages",
						Style:   core.Style{FontSize: 8.5, LineHeight: 11, FontFamily: core.FontMonospace, Color: colFaint},
					},
					core.View{
						Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 5},
						Children: []core.Node{
							core.View{
								StyleFunc: func() core.Style {
									return core.Style{
										Width:        core.Pt(4),
										Height:       core.Pt(4),
										CornerRadius: 2,
										Background:   statusDotColor(c.phase.Get()),
									}
								},
							},
							core.Text{
								Content: "opencode.ai",
								Style:   core.Style{FontSize: 8.5, LineHeight: 11, FontFamily: core.FontMonospace, Color: colFaint},
							},
						},
					},
				},
			},
			c.routingSection(),
		},
	}
}

func (c *Controller) routingSection() core.Node {
	return core.View{
		TestID: "route-section",
		Style:  core.Style{Margin: core.Edges{Top: 11}},
		Children: []core.Node{
			core.View{
				Style: core.Style{
					Direction:      core.Row,
					AlignItems:     core.AlignCenter,
					JustifyContent: core.JustifySpaceBetween,
					Padding:        core.Edges{Left: 2, Right: 2},
				},
				Children: []core.Node{
					core.Text{Content: "路由密钥", Style: core.Style{FontSize: 8.5, LineHeight: 11, Color: colFaint}},
					core.Text{
						TestID: "route-count",
						ContentFunc: func() string {
							state := c.keys.Get()
							return fmt.Sprintf("%d / %d 参与路由", selectedCount(state.accounts, state.selected), len(state.accounts))
						},
						Style: core.Style{FontSize: 8.5, LineHeight: 11, FontFamily: core.FontMonospace, Color: colGo},
					},
				},
			},
			core.Dynamic(func(*core.Scope) core.Node { return c.routingChips() }),
			core.Text{
				TestID: "route-note",
				ContentFunc: func() string {
					state := c.keys.Get()
					count := selectedCount(state.accounts, state.selected)
					if count > 2 {
						return fmt.Sprintf("新会话在选中的 %d 个密钥间轮询；点 +%d 查看全部。", count, count-2)
					}
					return "新会话在选中的密钥间轮询；同一会话固定使用同一个 Key。"
				},
				Style: core.Style{FontSize: 8.5, LineHeight: 12, Color: colFaint, Margin: core.Edges{Top: 5}, Padding: core.Edges{Left: 2, Right: 2}},
			},
		},
	}
}

func (c *Controller) routingChips() core.Node {
	state := c.keys.Get()
	active := selectedAccounts(state.accounts, state.selected)
	shown := active
	if len(shown) > 2 {
		shown = shown[:2]
	}
	children := make([]core.Node, 0, len(shown)+1)
	for _, account := range shown {
		children = append(children, c.routeChip(account))
	}
	if len(active) > 2 {
		children = append(children, c.routeMoreButton(len(active)-2))
	}
	return core.View{
		TestID:   "route-chips",
		Style:    core.Style{Direction: core.Row, Gap: 6, Margin: core.Edges{Top: 6}},
		Children: children,
	}
}

func (c *Controller) routeChip(account proxy.Account) core.Node {
	return core.View{
		TestID: "route-chip-" + account.ID,
		Style: core.Style{
			FlexGrow:     1,
			Height:       core.Pt(30),
			Padding:      core.Edges{Left: 8, Right: 8},
			Direction:    core.Row,
			AlignItems:   core.AlignCenter,
			Gap:          5,
			Background:   colGoTint,
			BorderWidth:  1,
			BorderColor:  colGoBorder,
			CornerRadius: 8,
		},
		Children: []core.Node{
			core.Icon{SVG: lucide.Check(), Style: core.Style{Width: core.Pt(10), Height: core.Pt(10), Color: colGo}},
			core.Text{Content: maskKey(account.APIKey), Style: core.Style{FontFamily: core.FontMonospace, FontSize: 9.5, LineHeight: 13, Color: colInk}},
		},
	}
}

func (c *Controller) routeMoreButton(count int) core.Node {
	return base.Button{
		TestID:  "route-more",
		Label:   fmt.Sprintf("查看其余 %d 个参与路由的密钥", count),
		OnPress: func(core.PressEvent) { c.openKeyForm() },
		Style: core.Style{
			Width:          core.Pt(44),
			Height:         core.Pt(30),
			CornerRadius:   8,
			Background:     colGoTint,
			BorderWidth:    1,
			BorderColor:    colGoBorder,
			Direction:      core.Row,
			AlignItems:     core.AlignCenter,
			JustifyContent: core.JustifyCenter,
			Gap:            1,
			FlexShrink:     core.NoShrink,
			Hover:          &core.Style{Background: colGoTintHover},
		},
		Children: []core.Node{
			core.Text{Content: fmt.Sprintf("+%d", count), Style: core.Style{FontFamily: core.FontMonospace, FontSize: 9.5, LineHeight: 13, Color: colGo}},
			core.Icon{SVG: lucide.ChevronRight(), Style: core.Style{Width: core.Pt(8), Height: core.Pt(8), Color: colGo}},
		},
	}
}

func (c *Controller) menuKeyCount() core.Node {
	return core.Show{
		When: func() bool { return len(c.keys.Get().accounts) > 0 },
		Then: func(*core.Scope) core.Node {
			return core.Text{
				TestID: "menu-key-count",
				ContentFunc: func() string {
					state := c.keys.Get()
					return fmt.Sprintf("%d / %d", selectedCount(state.accounts, state.selected), len(state.accounts))
				},
				Style: core.Style{FontSize: 9.5, LineHeight: 12, FontFamily: core.FontMonospace, Color: colMuted},
			}
		},
	}
}

func (c *Controller) noticeBox() core.Node {
	return core.View{
		TestID: "notice",
		Style: core.Style{
			Margin:       core.Edges{Top: 10},
			Padding:      core.Edges{Top: 8, Bottom: 8, Left: 10, Right: 10},
			Background:   core.RGBA(0xDB8F8F, 0.10),
			BorderWidth:  1,
			BorderColor:  core.RGBA(0xDB8F8F, 0.30),
			CornerRadius: 8,
		},
		Children: []core.Node{
			core.Text{
				TestID:      "notice-text",
				ContentFunc: c.notice.Get,
				Style:       core.Style{FontSize: 10.5, LineHeight: 15, Color: colDangerText},
			},
		},
	}
}

func (c *Controller) menuRow(testID, label, shortcut string, onPress func(), right core.Node) core.Node {
	children := []core.Node{
		core.Text{Content: label, Style: core.Style{FontSize: 12, LineHeight: 15, Color: colInk}},
		core.View{Style: core.Style{FlexGrow: 1}},
	}
	if right != nil {
		children = append(children, right)
	}
	if shortcut != "" {
		children = append(children, core.Text{
			Content: shortcut,
			Style:   core.Style{FontSize: 9.5, LineHeight: 12, FontFamily: core.FontMonospace, Color: colFaint},
		})
	}
	return base.Button{
		TestID:  testID,
		Label:   label,
		OnPress: func(core.PressEvent) { onPress() },
		Style: core.Style{
			Direction:    core.Row,
			AlignItems:   core.AlignCenter,
			Gap:          8,
			Height:       core.Pt(30),
			Padding:      core.Edges{Left: 4, Right: 4},
			CornerRadius: 6,
			Hover:        &core.Style{Background: colHover},
			Active:       &core.Style{Background: colHoverActive},
		},
		Children: children,
	}
}

func (c *Controller) loginCheck() core.Node {
	return core.Show{
		When: func() bool { return c.launchAtLogin.Get() },
		Then: func(*core.Scope) core.Node {
			return core.Icon{SVG: lucide.Check(), Style: core.Style{Width: core.Pt(13), Height: core.Pt(13), Color: colGo}}
		},
	}
}

func (c *Controller) copyButton() core.Node {
	return base.Button{
		TestID:  "copy-endpoint",
		Label:   "复制本地端点",
		OnPress: func(core.PressEvent) { c.copyEndpoint() },
		Style: core.Style{
			Width:          core.Pt(26),
			Height:         core.Pt(26),
			CornerRadius:   6,
			Background:     colControl,
			BorderWidth:    1,
			BorderColor:    colControlBorder,
			AlignItems:     core.AlignCenter,
			JustifyContent: core.JustifyCenter,
			Hover:          &core.Style{Background: colControlHover},
		},
		Children: []core.Node{
			core.Show{
				When: func() bool { return c.copied.Get() },
				Then: func(*core.Scope) core.Node {
					return core.Icon{SVG: lucide.Check(), Style: core.Style{Width: core.Pt(13), Height: core.Pt(13), Color: colOk}}
				},
				Else: func(*core.Scope) core.Node {
					return core.Icon{SVG: lucide.Copy(), Style: core.Style{Width: core.Pt(13), Height: core.Pt(13), Color: colMuted}}
				},
			},
		},
	}
}

func (c *Controller) showKeyButton() core.Node {
	return base.Button{
		TestID:  "key-show",
		Label:   "显示或隐藏密钥",
		OnPress: func(core.PressEvent) { c.keyVisible.Set(!c.keyVisible.Get()) },
		Style: core.Style{
			Width:          core.Pt(48),
			Height:         core.Pt(38),
			CornerRadius:   9,
			Background:     colControl,
			BorderWidth:    1,
			BorderColor:    colControlBorder,
			AlignItems:     core.AlignCenter,
			JustifyContent: core.JustifyCenter,
			Hover:          &core.Style{Background: colControlHover},
		},
		Children: []core.Node{
			core.Text{
				ContentFunc: func() string {
					if c.keyVisible.Get() {
						return "隐藏"
					}
					return "显示"
				},
				Style: core.Style{FontSize: 9.5, LineHeight: 12, Color: colMuted},
			},
		},
	}
}

func (c *Controller) validationRow() core.Node {
	return core.Show{
		When: func() bool { return c.validation.Get().Phase != ValidationIdle },
		Then: func(*core.Scope) core.Node {
			return core.View{
				TestID: "key-validation",
				Style: core.Style{
					Direction:  core.Row,
					AlignItems: core.AlignCenter,
					Gap:        6,
					Margin:     core.Edges{Top: 8},
					Padding:    core.Edges{Left: 2, Right: 2},
				},
				Children: []core.Node{
					core.View{
						StyleFunc: func() core.Style {
							return core.Style{
								Width:        core.Pt(5),
								Height:       core.Pt(5),
								CornerRadius: 3,
								FlexShrink:   core.NoShrink,
								Background:   validationDotColor(c.validation.Get().Phase),
							}
						},
					},
					core.Text{
						TestID:      "key-validation-text",
						ContentFunc: func() string { return c.validation.Get().Message },
						StyleFunc: func() core.Style {
							return core.Style{FlexGrow: 1, FontSize: 9.5, LineHeight: 13, Color: validationTextColor(c.validation.Get().Phase)}
						},
					},
				},
			}
		},
	}
}

func (c *Controller) saveKeyButton() core.Node {
	disabled := func() bool { return c.validation.Get().Phase == ValidationChecking }
	label := func() string {
		if disabled() {
			return "正在验证…"
		}
		if len(c.keys.Get().accounts) > 0 {
			return "验证并添加"
		}
		return "验证并保存"
	}
	return c.primaryButton("key-save", label, lucide.Power(), c.submitKey, disabled, core.Edges{Top: 11})
}

func (c *Controller) primaryButton(testID string, label func() string, icon *core.SVG, onPress func(), disabled func() bool, margin core.Edges) core.Node {
	children := []core.Node{}
	if icon != nil {
		children = append(children, core.Icon{SVG: icon, Style: core.Style{Width: core.Pt(14), Height: core.Pt(14), Color: colAccentText}})
	}
	children = append(children, core.Text{
		ContentFunc: label,
		Style:       core.Style{FontSize: 11.5, LineHeight: 14, FontWeight: core.FontWeightSemibold, Color: colAccentText},
	})
	return base.Button{
		TestID:    testID,
		LabelFunc: label,
		OnPress:   func(core.PressEvent) { onPress() },
		Disabled:  disabled,
		StyleFunc: func() core.Style {
			style := core.Style{
				Direction:      core.Row,
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifyCenter,
				Gap:            7,
				Height:         core.Pt(36),
				Margin:         margin,
				CornerRadius:   9,
				Background:     colGo,
				Color:          colAccentText,
				Hover:          &core.Style{Background: colGoHover},
				Active:         &core.Style{Background: core.RGB(0x6B97BF)},
			}
			if disabled != nil && disabled() {
				style.Opacity = core.Alpha(0.5)
			}
			return style
		},
		Children: children,
	}
}

func (c *Controller) iconButton(testID, label string, icon *core.SVG, size core.Points, onPress func()) core.Node {
	return base.Button{
		TestID:  testID,
		Label:   label,
		OnPress: func(core.PressEvent) { onPress() },
		Style: core.Style{
			Width:          core.Pt(size),
			Height:         core.Pt(size),
			CornerRadius:   6,
			Background:     colHover,
			AlignItems:     core.AlignCenter,
			JustifyContent: core.JustifyCenter,
			Hover:          &core.Style{Background: colHoverActive},
		},
		Children: []core.Node{
			core.Icon{SVG: icon, Style: core.Style{Width: core.Pt(14), Height: core.Pt(14), Color: colMuted}},
		},
	}
}

func divider() core.Node {
	return core.View{Style: core.Style{Height: core.Pt(1), Background: colDivider, Margin: core.Edges{Top: 10, Bottom: 10}}}
}

func labelRow(left, right string, lock bool) core.Node {
	rightChildren := []core.Node{}
	if lock {
		rightChildren = append(rightChildren, core.Icon{SVG: lucide.Lock(), Style: core.Style{Width: core.Pt(10), Height: core.Pt(10), Color: colFaint}})
	}
	rightChildren = append(rightChildren, core.Text{Content: right, Style: core.Style{FontSize: 8.5, LineHeight: 11, Color: colFaint}})
	return core.View{
		Style: core.Style{
			Direction:      core.Row,
			AlignItems:     core.AlignCenter,
			JustifyContent: core.JustifySpaceBetween,
			Padding:        core.Edges{Left: 2, Right: 2},
		},
		Children: []core.Node{
			core.Text{Content: left, Style: core.Style{FontSize: 9, LineHeight: 11, Color: colFaint}},
			core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 5}, Children: rightChildren},
		},
	}
}

func noteLine(icon *core.SVG, text string, margin core.Edges) core.Node {
	return core.View{
		Style: core.Style{
			Direction:  core.Row,
			AlignItems: core.AlignCenter,
			Gap:        5,
			Margin:     margin,
			Padding:    core.Edges{Left: 2, Right: 2},
		},
		Children: []core.Node{
			core.Icon{SVG: icon, Style: core.Style{Width: core.Pt(10), Height: core.Pt(10), Color: colFaint}},
			core.Text{Content: text, Style: core.Style{FontSize: 8.5, LineHeight: 11, Color: colFaint}},
		},
	}
}

func phaseStatusText(phase ProxyPhase) string {
	switch phase {
	case PhaseLoading:
		return "正在读取密钥…"
	case PhaseNoKey:
		return "尚未配置密钥"
	case PhaseStopped:
		return "代理已停止"
	case PhaseStarting:
		return "正在启动…"
	case PhaseRunning:
		return "代理运行中"
	case PhaseStopping:
		return "正在停止…"
	default:
		return ""
	}
}

func statusDotColor(phase ProxyPhase) core.Color {
	switch phase {
	case PhaseRunning:
		return colOk
	case PhaseNoKey:
		return colGold
	case PhaseStarting, PhaseStopping:
		return colGo
	default:
		return colFaint
	}
}

func trayDotColor(phase ProxyPhase) core.Color {
	switch phase {
	case PhaseRunning:
		return colOk
	case PhaseNoKey:
		return colGold
	case PhaseStarting, PhaseStopping:
		return colGo
	default:
		return colFaint
	}
}

func validationDotColor(phase ValidationPhase) core.Color {
	switch phase {
	case ValidationOK:
		return colOk
	case ValidationFailed:
		return colDanger
	case ValidationChecking:
		return colGo
	default:
		return colFaint
	}
}

func validationTextColor(phase ValidationPhase) core.Color {
	switch phase {
	case ValidationOK:
		return colOk
	case ValidationFailed:
		return colDangerText
	default:
		return colMuted
	}
}

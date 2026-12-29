package main

import (
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

func (c *Controller) trayView(cx *core.Scope) core.Node {
	return core.View{
		Class: "flex-row items-center justify-center gap-1 h-full",
		Children: []core.Node{
			core.Icon{SVG: lucide.ArrowRightLeft(), Class: "size-4 text-black dark:text-white"},
			core.View{
				StyleFunc: func() core.Style {
					return core.Style{
						Width:        core.Pt(6),
						Height:       core.Pt(6),
						CornerRadius: 3,
						Background:   trayDotColor(c.phase.Get()),
					}
				},
			},
		},
	}
}

func (c *Controller) trayMenu() []desktop.MenuItem {
	phase := c.phase.Get()
	toggleLabel := "启动代理"
	if phase == PhaseRunning {
		toggleLabel = "停止代理"
	}
	toggleDisabled := phase == PhaseNoKey || phase == PhaseLoading || phase == PhaseStarting || phase == PhaseStopping
	return []desktop.MenuItem{
		{Label: toggleLabel, OnSelect: c.toggleProxy, Disabled: toggleDisabled},
		{Label: "复制本地端点", OnSelect: c.copyEndpoint, Disabled: phase == PhaseNoKey || phase == PhaseLoading},
		{Label: "OpenCode Go 密钥…", Shortcut: "mod+,", OnSelect: c.showKeyForm},
		{Label: "登录时启动", Checked: c.launchAtLogin.Get(), OnSelect: c.toggleLaunchAtLogin},
		{Label: "打开日志…", Shortcut: "mod+l", OnSelect: c.openLog},
		{Separator: true},
		{Label: "退出 OCGo Relay", Role: desktop.MenuQuit},
	}
}

func (c *Controller) ensurePanel() *desktop.Window {
	if c.panel == nil {
		c.panel = desktop.OpenPanel(c.app, desktop.PanelOptions{
			Width:       panelWidth,
			Height:      680,
			FitContent:  true,
			Transparent: true,
			HideOnBlur:  true,
			Key:         "ocgo-panel",
		}, c.panelView)
	}
	return c.panel
}

func (c *Controller) togglePanel() {
	if c.panel == nil {
		c.showPanel()
		return
	}
	if c.panel.Visible() {
		c.panel.Hide()
		return
	}
	c.showPanel()
}

func (c *Controller) showPanel() {
	panel := c.ensurePanel()
	if panel == nil {
		return
	}
	c.refreshUptime()
	if c.tray != nil {
		if bounds, ok := c.tray.ClickBounds(); ok {
			if err := panel.ShowAt(bounds, core.PlaceBottom, core.AlignCenter); err == nil {
				return
			}
		}
	}
	panel.Show()
}

func (c *Controller) showKeyForm() {
	c.openKeyForm()
	c.showPanel()
}

// Command ocgo-relay is a menu bar proxy for OpenCode Go.
package main

import (
	"context"
	"log"
	"os"
	"path/filepath"

	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/bofengqiye/ocgo-relay/internal/proxy"
)

func main() { nsgo.Run(App, nsgo.HideDock()) }

func App(app *core.Scope) {
	desktop.SetShutdownMode(app, desktop.ShutdownOnExplicit)
	runApp(app, defaultControllerConfig(app))
}

func runApp(app *core.Scope, cfg controllerConfig) *Controller {
	c := NewController(app, cfg)
	c.tray = desktop.NewTray(app, desktop.TrayOptions{
		Tooltip: "OCGo Relay",
		Width:   32,
		View:    c.trayView,
		OnClick: c.togglePanel,
		Menu:    c.trayMenu,
	})
	c.Start()
	return c
}

func migrateLegacyDataDir(newDir string) {
	legacyDir := filepath.Join(filepath.Dir(newDir), legacyAppID)
	if legacyDir == newDir {
		return
	}
	for _, name := range []string{"selection.json", "bindings.json"} {
		newPath := filepath.Join(newDir, name)
		if _, err := os.Stat(newPath); err == nil {
			continue
		}
		data, err := os.ReadFile(filepath.Join(legacyDir, name))
		if err != nil {
			continue
		}
		if err := os.MkdirAll(newDir, 0o700); err != nil {
			continue
		}
		_ = os.WriteFile(newPath, data, 0o600)
	}
}

func defaultControllerConfig(app *core.Scope) controllerConfig {
	dataDir := app.DataDir()
	migrateLegacyDataDir(dataDir)
	logPath := filepath.Join(app.LogsDir(), "ocgo-relay.log")
	logf := func(string, ...any) {}
	if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err == nil {
		if file, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
			logger := log.New(file, "", log.LstdFlags)
			logf = logger.Printf
			app.Cleanup(func() { _ = file.Close() })
		}
	}
	return controllerConfig{
		ListenAddr:      proxy.DefaultListenAddr,
		UpstreamBaseURL: proxy.DefaultUpstreamBaseURL,
		Store: secretKeyStore{
			secrets:       app.Secrets(),
			selectionPath: filepath.Join(dataDir, "selection.json"),
		},
		Bindings: proxy.FileBindingStore{Path: filepath.Join(dataDir, "bindings.json")},
		Validate: func(ctx context.Context, key string) (proxy.KeyInfo, error) {
			return proxy.ValidateKey(ctx, proxy.DefaultUpstreamBaseURL, key, nil)
		},
		FetchQuota: func(ctx context.Context, key string) (proxy.UsageQuota, error) {
			return proxy.FetchQuota(ctx, proxy.DefaultUpstreamBaseURL, key, nil)
		},
		LogPath: logPath,
		Logf:    logf,
	}
}

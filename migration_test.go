package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestSecretKeyStoreMigratesLegacyService(t *testing.T) {
	var secrets core.Secrets
	var ctl *Controller
	selectionPath := filepath.Join(t.TempDir(), "selection.json")
	const saved = `["oc_sk_old_key"]`
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		secrets = cx.Secrets()
		legacy := secrets
		legacy.Service = legacyAppID
		if err := legacy.Set(secretAccount, saved); err != nil {
			panic(err)
		}
		cfg := testControllerConfig(secretKeyStore{secrets: secrets, selectionPath: selectionPath}, (&fakeValidator{}).Validate)
		ctl = NewController(cx, cfg)
		ctl.Start()
		return ctl.panelView(cx)
	}, nsgotest.Size(420, 760))
	app.WaitUntil(3*time.Second, func() bool {
		raw, ok, err := secrets.Get(secretAccount)
		return err == nil && ok && raw == saved &&
			app.Exists("id:proxy-status") && app.Find("id:proxy-status").Text == "代理运行中"
	})
	if ctl == nil || ctl.proxy == nil || !ctl.proxy.Running() {
		t.Fatal("migrated key should start the proxy")
	}
}

func TestMigrateLegacyDataDir(t *testing.T) {
	root := t.TempDir()
	legacyDir := filepath.Join(root, legacyAppID)
	newDir := filepath.Join(root, "dev.richman.ocgorelay")
	if err := os.MkdirAll(legacyDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacyDir, "selection.json"), []byte(`["acct_a"]`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacyDir, "bindings.json"), []byte(`{"s":"acct_a"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	migrateLegacyDataDir(newDir)
	for name, want := range map[string]string{
		"selection.json": `["acct_a"]`,
		"bindings.json":  `{"s":"acct_a"}`,
	} {
		got, err := os.ReadFile(filepath.Join(newDir, name))
		if err != nil || string(got) != want {
			t.Fatalf("%s = %q err=%v, want %q", name, got, err, want)
		}
	}
	if err := os.WriteFile(filepath.Join(newDir, "selection.json"), []byte(`["acct_new"]`), 0o600); err != nil {
		t.Fatal(err)
	}
	migrateLegacyDataDir(newDir)
	got, err := os.ReadFile(filepath.Join(newDir, "selection.json"))
	if err != nil || string(got) != `["acct_new"]` {
		t.Fatalf("existing new file should not be overwritten: %q err=%v", got, err)
	}
}

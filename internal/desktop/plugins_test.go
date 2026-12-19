package desktop

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/huangzheng2016/pvm/internal/apps"
)

func TestAppPluginBindings(t *testing.T) {
	f := newFixture(t)
	f.daemon.set("/v1/apps/sources", `[{"name":"official","url":"https://example.com/index.json","public_key":"ecdsa-sha2-nistp384 AAAA","fingerprint":"SHA256:abc","builtin":true,"synced_at":"2026-01-01T00:00:00Z","app_count":3,"last_error":""}]`)
	f.daemon.set("/v1/apps/plugins", `[{"id":"claude-desktop","name":"Claude Desktop","description":"Anthropic desktop app","homepage":"https://example.com/cd","source":"official","origin":"source:official","version":"1.0.0","installed":false,"overridden":"","window":true,"start":"claude-desktop","icon":"","distros":["ubuntu","debian"],"arches":["amd64"],"recommended":{"keyring":"host"}}]`)
	f.daemon.set("/v1/vms/dev1/apps/installed", `[{"id":"claude-code","name":"Claude Code","origin":"source:official","plugin_version":"1.0.0","app_version":"1.0.0","window":false,"start":"claude","needs_migration":true,"can_upgrade":true}]`)

	sources, err := f.app.AppSources()
	if err != nil || len(sources) != 1 || sources[0].Name != "official" {
		t.Fatalf("AppSources = %+v, %v", sources, err)
	}
	plugins, err := f.app.AppPlugins()
	if err != nil || len(plugins) != 1 || plugins[0].Recommended.Keyring != "host" {
		t.Fatalf("AppPlugins = %+v, %v", plugins, err)
	}
	installed, err := f.app.VMInstalledApps("dev1")
	if err != nil || len(installed) != 1 || !installed[0].NeedsMigration || !installed[0].CanUpgrade {
		t.Fatalf("VMInstalledApps = %+v, %v", installed, err)
	}

	_, pub, _, err := apps.GenerateSigningKey("test@example.com")
	if err != nil {
		t.Fatal(err)
	}
	pubStr := strings.TrimSpace(string(pub))

	if tk, err := f.app.AddAppSource("custom", "https://example.com/index.json", pubStr); err != nil || !tk.OK {
		t.Fatalf("AddAppSource: %+v, %v", tk, err)
	}
	if tk, err := f.app.SyncAppSources("custom"); err != nil || !tk.OK {
		t.Fatalf("SyncAppSources: %+v, %v", tk, err)
	}
	if tk, err := f.app.InstallAppPlugin("claude-code", "", false, true); err != nil || !tk.OK {
		t.Fatalf("InstallAppPlugin: %+v, %v", tk, err)
	}
	if tk, err := f.app.UpgradeApps("dev1", []string{"claude-code"}, false, false); err != nil || !tk.OK {
		t.Fatalf("UpgradeApps: %+v, %v", tk, err)
	}
	if tk, err := f.app.UpgradeApps("dev1", nil, true, false); err != nil || !tk.OK {
		t.Fatalf("UpgradeApps --all: %+v, %v", tk, err)
	}
	if tk, err := f.app.RemoveAppPlugin("claude-code", true); err != nil || !tk.OK {
		t.Fatalf("RemoveAppPlugin: %+v, %v", tk, err)
	}
	if tk, err := f.app.RemoveAppSource("custom", true); err != nil || !tk.OK {
		t.Fatalf("RemoveAppSource: %+v, %v", tk, err)
	}

	want := []string{
		"app source add custom https://example.com/index.json --key " + pubStr,
		"app source sync custom",
		"app plugin install claude-code --override",
		"app upgrade dev1 claude-code -y",
		"app upgrade dev1 --all -y",
		"app plugin rm claude-code",
		"app source rm custom",
	}
	if got := f.runner.argvs(); !slices.Equal(got, want) {
		t.Fatalf("argvs =\n%q\nwant\n%q", got, want)
	}

	// Rejections
	if _, err := f.app.RemoveAppPlugin("claude-code", false); err == nil {
		t.Fatal("expected unconfirmed RemoveAppPlugin to fail")
	}
	if _, err := f.app.RemoveAppSource("custom", false); err == nil {
		t.Fatal("expected unconfirmed RemoveAppSource to fail")
	}
	if _, err := f.app.InstallAppPlugin("--evil", "", true, false); err == nil {
		t.Fatal("expected flag-like target to fail")
	}
	if _, err := f.app.AddAppSource("bad", "http://example.com/index.json", pubStr); err == nil {
		t.Fatal("expected non-https URL to fail")
	}
}

func TestViaBindingsAndCancellableStopTask(t *testing.T) {
	f := newFixture(t)
	if tk, err := f.app.InstallQEMUVia("", "my-exit"); err != nil || !tk.OK {
		t.Fatalf("InstallQEMUVia(default): %+v, %v", tk, err)
	}
	if tk, err := f.app.InstallQEMUVia("11.1.3-pvm1", "us-pool"); err != nil || !tk.OK {
		t.Fatalf("InstallQEMUVia(tag): %+v, %v", tk, err)
	}
	if tk, err := f.app.SyncAppSourcesVia("official", "work-split"); err != nil || !tk.OK {
		t.Fatalf("SyncAppSourcesVia: %+v, %v", tk, err)
	}
	if tk, err := f.app.InstallAppPluginVia("claude-desktop", "", false, false, "my-exit"); err != nil || !tk.OK {
		t.Fatalf("InstallAppPluginVia: %+v, %v", tk, err)
	}
	want := []string{
		"qemu install --use --via my-exit -y",
		"qemu install 11.1.3-pvm1 --via us-pool -y",
		"app source sync official --via work-split",
		"app plugin install claude-desktop --via my-exit",
	}
	if got := f.runner.argvs(); !slices.Equal(got, want) {
		t.Fatalf("argvs =\n%q\nwant\n%q", got, want)
	}

	if _, err := f.app.InstallQEMUVia("", "--bad"); err == nil {
		t.Fatal("expected bad via to fail in InstallQEMUVia")
	}
	if _, err := f.app.SyncAppSourcesVia("", "--bad"); err == nil {
		t.Fatal("expected bad via to fail in SyncAppSourcesVia")
	}
	if _, err := f.app.InstallAppPluginVia("claude-code", "", false, false, "--bad"); err == nil {
		t.Fatal("expected bad via to fail in InstallAppPluginVia")
	}

	// Verify StopTask immediately cancels the context of a cancellable step.
	started := make(chan struct{})
	cancelled := make(chan struct{})
	f.runner.during = func(c command, _ func(string)) {
		if c.ctx == nil {
			t.Error("expected cancellable step to carry a non-nil context")
			return
		}
		close(started)
		<-c.ctx.Done()
		close(cancelled)
	}
	done := make(chan Task, 1)
	go func() {
		tk, err := f.app.InstallAppPluginVia("claude-code", "", false, false, "my-exit")
		if err != nil {
			t.Errorf("InstallAppPluginVia error: %v", err)
		}
		done <- tk
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("cancellable step did not start")
	}
	f.app.runningMu.Lock()
	var runningID int64
	for id := range f.app.running {
		runningID = id
	}
	f.app.runningMu.Unlock()
	if runningID == 0 {
		t.Fatal("no running task found")
	}
	if err := f.app.StopTask(runningID); err != nil {
		t.Fatalf("StopTask(%d): %v", runningID, err)
	}
	select {
	case <-cancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("StopTask did not cancel the active cancellable step context")
	}
	tk := <-done
	if tk.OK || !strings.Contains(tk.Error, "cancelled") {
		t.Fatalf("task = %+v, want cancelled failure", tk)
	}
}

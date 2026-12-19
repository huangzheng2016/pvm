package desktop

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"unicode"

	"github.com/huangzheng2016/pvm/internal/apps"
	"github.com/huangzheng2016/pvm/internal/exit"
)

// AppRecommended holds optional VM app settings recommended by a plugin.
type AppRecommended struct {
	Clipboard     string `json:"clipboard"`
	Drop          string `json:"drop"`
	Notifications string `json:"notifications"`
	Audio         string `json:"audio"`
	Keyring       string `json:"keyring"`
	Passkeys      string `json:"passkeys"`
	GPU           string `json:"gpu"`
}

// AppSource is one subscribed remote plugin index source.
type AppSource struct {
	Name        string `json:"name"`
	URL         string `json:"url"`
	PublicKey   string `json:"public_key"`
	Fingerprint string `json:"fingerprint"`
	Builtin     bool   `json:"builtin"`
	SyncedAt    string `json:"synced_at"`
	AppCount    int    `json:"app_count"`
	LastError   string `json:"last_error"`
}

// AppPlugin is the rich catalog view of a built-in app, installed plugin, or
// available plugin from a synced remote source.
type AppPlugin struct {
	ID          string         `json:"id"`
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Homepage    string         `json:"homepage"`
	Source      string         `json:"source"`
	Origin      string         `json:"origin"`
	Version     string         `json:"version"`
	Installed   bool           `json:"installed"`
	Overridden  string         `json:"overridden"`
	Window      bool           `json:"window"`
	Start       string         `json:"start"`
	Icon        string         `json:"icon"`
	Distros     []string       `json:"distros"`
	Arches      []string       `json:"arches"`
	Recommended AppRecommended `json:"recommended"`
}

// VMAppStatus is one app installed in a VM, including recipe migration and
// upgrade status.
type VMAppStatus struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Origin         string `json:"origin"`
	PluginVersion  string `json:"plugin_version"`
	AppVersion     string `json:"app_version"`
	Window         bool   `json:"window"`
	Start          string `json:"start"`
	NeedsMigration bool   `json:"needs_migration"`
	CanUpgrade     bool   `json:"can_upgrade"`
}

func validatePluginArg(label, val string) (string, error) {
	val = strings.TrimSpace(val)
	if val == "" {
		return "", fmt.Errorf("%s is required", label)
	}
	if strings.HasPrefix(val, "-") {
		return "", fmt.Errorf("invalid %s %q", label, val)
	}
	for _, r := range val {
		if unicode.IsControl(r) {
			return "", fmt.Errorf("invalid %s: control characters are not allowed", label)
		}
	}
	return val, nil
}

func validatePluginURL(raw string) (string, error) {
	raw, err := validatePluginArg("URL", raw)
	if err != nil {
		return "", err
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("invalid URL %q", raw)
	}
	if u.Scheme == "https" {
		return raw, nil
	}
	if u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost") {
		return raw, nil
	}
	return "", fmt.Errorf("URL %q must use https://", raw)
}

// AppSources returns the configured app plugin index sources.
func (a *App) AppSources() ([]AppSource, error) {
	if err := a.native(); err != nil {
		return nil, err
	}
	list := []AppSource{}
	if err := a.daemon.Get("/v1/apps/sources", &list); err != nil {
		return nil, err
	}
	return list, nil
}

// AddAppSource subscribes to a signed remote app plugin index source.
func (a *App) AddAppSource(name, indexURL, publicKey string) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if !apps.ValidSourceName(name) {
		return Task{}, fmt.Errorf("invalid source name %q", name)
	}
	cleanURL, err := validatePluginURL(indexURL)
	if err != nil {
		return Task{}, err
	}
	cleanKey := strings.TrimSpace(publicKey)
	if _, _, err := apps.ParseTrustedPublicKey([]byte(cleanKey)); err != nil {
		return Task{}, err
	}
	return a.runTask("Add app source "+name, one("app", "source", "add", name, cleanURL, "--key", cleanKey)), nil
}

// RemoveAppSource unsubscribes from a plugin index source and clears its cache.
func (a *App) RemoveAppSource(name string, confirmed bool) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if !apps.ValidSourceName(name) {
		return Task{}, fmt.Errorf("invalid source name %q", name)
	}
	if !confirmed {
		return Task{}, fmt.Errorf("removing source %s was not confirmed", name)
	}
	return a.runTask("Remove app source "+name, one("app", "source", "rm", name)), nil
}

// SyncAppSources fetches and verifies index.json + index.json.sig for one
// source (or all sources when name is empty).
func (a *App) SyncAppSources(name string) (Task, error) {
	return a.SyncAppSourcesVia(name, "")
}

// SyncAppSourcesVia is SyncAppSources routed through via (an exit, exit group,
// split-rule group, "direct", or empty for default).
func (a *App) SyncAppSourcesVia(name, via string) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	argv := []string{"app", "source", "sync"}
	title := "Sync app sources"
	if name != "" {
		if !apps.ValidSourceName(name) {
			return Task{}, fmt.Errorf("invalid source name %q", name)
		}
		argv = append(argv, name)
		title = "Sync app source " + name
	}
	via = strings.TrimSpace(via)
	if via != "" {
		if !exit.ValidName(via) {
			return Task{}, fmt.Errorf("invalid exit name %q", via)
		}
		argv = append(argv, "--via", via)
	}
	return a.runTask(title, oneCancellable(argv...)), nil
}

// AppPlugins returns the rich catalog of built-in apps, host-installed
// plugins, and available plugins from synced sources.
func (a *App) AppPlugins() ([]AppPlugin, error) {
	if err := a.native(); err != nil {
		return nil, err
	}
	list := []AppPlugin{}
	if err := a.daemon.Get("/v1/apps/plugins", &list); err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].Distros == nil {
			list[i].Distros = []string{}
		}
		if list[i].Arches == nil {
			list[i].Arches = []string{}
		}
	}
	return list, nil
}

// PickPluginPackage opens a file dialog for a local .pvmapp archive.
func (a *App) PickPluginPackage() (string, error) {
	if err := a.native(); err != nil {
		return "", err
	}
	if a.pickFile == nil {
		return "", errors.New("this window cannot open files")
	}
	return a.pickFile("Choose a PVM app plugin archive", "*.pvmapp")
}

// InstallAppPlugin installs a plugin from a synced source ID, local .pvmapp
// file, or https:// .pvmapp URL.
func (a *App) InstallAppPlugin(target, publicKey string, allowUnsigned, override bool) (Task, error) {
	return a.InstallAppPluginVia(target, publicKey, allowUnsigned, override, "")
}

// InstallAppPluginVia is InstallAppPlugin with remote downloads routed through
// via (an exit, exit group, split-rule group, "direct", or empty for default).
func (a *App) InstallAppPluginVia(target, publicKey string, allowUnsigned, override bool, via string) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	cleanTarget, err := validatePluginArg("plugin target", target)
	if err != nil {
		return Task{}, err
	}
	argv := []string{"app", "plugin", "install", cleanTarget}
	cleanKey := strings.TrimSpace(publicKey)
	if cleanKey != "" {
		if _, _, err := apps.ParseTrustedPublicKey([]byte(cleanKey)); err != nil {
			return Task{}, err
		}
		argv = append(argv, "--key", cleanKey)
	}
	if allowUnsigned {
		argv = append(argv, "--allow-unsigned")
	}
	if override {
		argv = append(argv, "--override")
	}
	via = strings.TrimSpace(via)
	if via != "" {
		if !exit.ValidName(via) {
			return Task{}, fmt.Errorf("invalid exit name %q", via)
		}
		argv = append(argv, "--via", via)
	}
	return a.runTask("Install app plugin "+cleanTarget, oneCancellable(argv...)), nil
}

// RemoveAppPlugin removes a host-installed plugin without modifying existing VMs.
func (a *App) RemoveAppPlugin(id string, confirmed bool) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if !apps.ValidID(id) {
		return Task{}, fmt.Errorf("invalid app id %q", id)
	}
	if !confirmed {
		return Task{}, fmt.Errorf("removing plugin %s was not confirmed", id)
	}
	return a.runTask("Remove app plugin "+id, one("app", "plugin", "rm", id)), nil
}

// VMInstalledApps returns per-VM installed app receipts, migration notices,
// and upgrade availability.
func (a *App) VMInstalledApps(vmName string) ([]VMAppStatus, error) {
	if err := a.native(); err != nil {
		return nil, err
	}
	if err := checkVM(vmName); err != nil {
		return nil, err
	}
	list := []VMAppStatus{}
	if err := a.daemon.Get("/v1/vms/"+url.PathEscape(vmName)+"/apps/installed", &list); err != nil {
		return nil, err
	}
	return list, nil
}

// UpgradeApps upgrades one or more installed apps (or all when all=true) inside
// a VM over the VM's exit tunnel, starting the VM first when start=true.
func (a *App) UpgradeApps(vmName string, ids []string, all, start bool) (Task, error) {
	if err := a.native(); err != nil {
		return Task{}, err
	}
	if err := checkVMNot(vmName, "app", appWords); err != nil {
		return Task{}, err
	}
	var argv []string
	var title string
	if all {
		argv = []string{"app", "upgrade", vmName, "--all", "-y"}
		title = "Upgrade all apps in " + vmName
	} else {
		if len(ids) == 0 {
			return Task{}, errors.New("choose at least one app to upgrade")
		}
		if _, err := a.catalogApp(vmName); err == nil {
			return Task{}, fmt.Errorf("`pvm app upgrade` reads %q as a program, so nothing can be upgraded in a vm of that name from here", vmName)
		}
		seen := map[string]bool{}
		argv = []string{"app", "upgrade", vmName}
		for _, id := range ids {
			if !apps.ValidID(id) {
				return Task{}, fmt.Errorf("invalid app id %q", id)
			}
			if seen[id] {
				return Task{}, fmt.Errorf("app %q is listed twice", id)
			}
			seen[id] = true
			argv = append(argv, id)
		}
		argv = append(argv, "-y")
		title = "Upgrade apps in " + vmName
	}
	steps, err := a.upSteps(vmName, start)
	if err != nil {
		return Task{}, err
	}
	steps = append(steps, step{argv: argv, display: commandLine(argv...), json: true})
	return a.runTask(title, steps), nil
}

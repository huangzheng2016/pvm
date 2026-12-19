// Package apps manages built-in and pluginized catalog programs that
// `pvm app install` and `pvm app upgrade` run inside a VM.
package apps

import (
	"bytes"
	"embed"
	"fmt"
	"io/fs"
	"regexp"
	"strings"
	"sync"

	"github.com/huangzheng2016/pvm/internal/progress"
	"gopkg.in/yaml.v3"
)

//go:embed prologue.sh */app.yaml */install.sh */uninstall.sh */upgrade.sh
var files embed.FS

// idRe is the daemon's app id rule.
var idRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

const (
	OriginBuiltin = "builtin"
	OriginLocal   = "local"
)

// RecommendedConfig declares optional VM app settings recommended by a plugin.
type RecommendedConfig struct {
	Clipboard     string `yaml:"clipboard,omitempty" json:"clipboard,omitempty"`
	Drop          string `yaml:"drop,omitempty" json:"drop,omitempty"`
	Notifications string `yaml:"notifications,omitempty" json:"notifications,omitempty"`
	Audio         string `yaml:"audio,omitempty" json:"audio,omitempty"`
	Keyring       string `yaml:"keyring,omitempty" json:"keyring,omitempty"`
	Passkeys      string `yaml:"passkeys,omitempty" json:"passkeys,omitempty"`
	GPU           string `yaml:"gpu,omitempty" json:"gpu,omitempty"`
}

// StepDef declares one named install step matching `[pvm:step] <id>`.
type StepDef struct {
	ID    string `yaml:"id" json:"id"`
	Label string `yaml:"label" json:"label"`
}

// CatalogEntry is the stable 7-field catalog view served by GET /v1/apps/catalog.
type CatalogEntry struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Homepage    string `json:"homepage"`
	Source      string `json:"source"`
	Window      bool   `json:"window"`
	Start       string `json:"start"`
}

// App is one catalog entry (built-in, host-installed plugin, or available from a
// synced remote source index).
type App struct {
	ID          string `yaml:"-" json:"id"`
	Name        string `yaml:"name" json:"name"`
	Description string `yaml:"description" json:"description"`
	// Homepage is the vendor's download or documentation page.
	Homepage string `yaml:"homepage" json:"homepage"`
	// Source is official for the vendor's own build, else community.
	Source string `yaml:"source" json:"source"`
	// Window is true for an app that shows a window through Xpra.
	Window bool `yaml:"window" json:"window"`
	// Start is the command line that starts the app.
	Start string `yaml:"start" json:"start"`

	// Extended plugin metadata (excluded from the 7-field CatalogEntry JSON).
	Version      string            `yaml:"-" json:"-"`
	Origin       string            `yaml:"-" json:"-"` // builtin, local, or source:<name>
	Installed    bool              `yaml:"-" json:"-"` // true for builtin or host-installed plugin
	Overridden   string            `yaml:"-" json:"-"` // origin replaced via --override, or ""
	Distros      []string          `yaml:"-" json:"-"`
	Arches       []string          `yaml:"-" json:"-"`
	CheckCmd     string            `yaml:"-" json:"-"`
	VersionCmd   string            `yaml:"-" json:"-"`
	MigrateBelow string            `yaml:"-" json:"-"`
	Recommended  RecommendedConfig `yaml:"-" json:"-"`
	StepDefs     []StepDef         `yaml:"-" json:"-"`
	IconDataURL  string            `yaml:"-" json:"-"`

	// Script installs the app. It runs as root under bash in the VM, with
	// PVM_USER set to the VM user, and leaves an installed app as it is.
	Script string `yaml:"-" json:"-"`
	// UninstallScript removes the app's system packages/binaries without
	// deleting the VM user's personal data under ~.
	UninstallScript string `yaml:"-" json:"-"`
	// UpgradeScript upgrades the app inside the VM over the VM's exit tunnel.
	UpgradeScript string `yaml:"-" json:"-"`
	// FilesDir is an optional host directory of static files uploaded to
	// $PVM_PLUGIN_FILES during install/upgrade.
	FilesDir string `yaml:"-" json:"-"`
}

// CatalogEntry returns the stable 7-field catalog view for a.
func (a App) CatalogEntry() CatalogEntry {
	return CatalogEntry{
		ID:          a.ID,
		Name:        a.Name,
		Description: a.Description,
		Homepage:    a.Homepage,
		Source:      a.Source,
		Window:      a.Window,
		Start:       a.Start,
	}
}

// ProgressSteps returns the ordered progress steps for a.
func (a App) ProgressSteps() []progress.StepSpec {
	p := "app_install:" + a.ID + ":"
	if len(a.StepDefs) > 0 {
		out := make([]progress.StepSpec, len(a.StepDefs))
		for i, s := range a.StepDefs {
			out[i] = progress.StepSpec{ID: s.ID, Label: s.Label, HistoryKey: p + s.ID}
		}
		return out
	}
	return Steps(a.ID)
}

var prologueText = sync.OnceValue(func() string {
	b, err := fs.ReadFile(files, "prologue.sh")
	if err != nil {
		panic("apps: " + err.Error())
	}
	return strings.ReplaceAll(string(b), "\r", "")
})

// Prologue returns the shared bash helper header prepended to install,
// uninstall, and upgrade scripts.
func Prologue() string { return prologueText() }

var catalog = sync.OnceValue(func() []App {
	list, err := load(files)
	if err != nil {
		panic("apps: " + err.Error())
	}
	return list
})

// ValidID reports whether id has the shape of an app id.
func ValidID(id string) bool { return idRe.MatchString(id) }

// List returns the built-in catalog, sorted by id.
func List() []App { return catalog() }

// Get looks up an app in the built-in catalog.
func Get(id string) (App, bool) {
	for _, a := range catalog() {
		if a.ID == id {
			return a, true
		}
	}
	return App{}, false
}

// Steps returns the ordered install steps of built-in app id (or a single
// fallback step for plugins that do not declare custom steps).
func Steps(id string) []progress.StepSpec {
	p := "app_install:" + id + ":"
	switch id {
	case "firefox":
		return []progress.StepSpec{
			{ID: "repository", Label: "Package repository", HistoryKey: p + "repository"},
			{ID: "download", Label: "Download Firefox", HistoryKey: p + "download"},
			{ID: "install", Label: "Install and connect plugs", HistoryKey: p + "install"},
		}
	case "gedit":
		return []progress.StepSpec{
			{ID: "download", Label: "Download gedit", HistoryKey: p + "download"},
			{ID: "install", Label: "Install gedit", HistoryKey: p + "install"},
		}
	case "thunar":
		return []progress.StepSpec{
			{ID: "download", Label: "Download Thunar", HistoryKey: p + "download"},
			{ID: "install", Label: "Install Thunar", HistoryKey: p + "install"},
		}
	default:
		return []progress.StepSpec{
			{ID: "install", Label: "Install " + id, HistoryKey: p + "install"},
		}
	}
}

// load reads every app folder of fsys; prologue.sh goes before each script.
func load(fsys fs.FS) ([]App, error) {
	prologue, err := fs.ReadFile(fsys, "prologue.sh")
	if err != nil {
		return nil, err
	}
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, err
	}
	var list []App
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		a := App{
			ID:        e.Name(),
			Origin:    OriginBuiltin,
			Version:   "builtin",
			Installed: true,
		}
		if !idRe.MatchString(a.ID) {
			return nil, fmt.Errorf("invalid app id %q: lowercase letters, digits and -, at most 32", a.ID)
		}
		raw, err := fs.ReadFile(fsys, a.ID+"/app.yaml")
		if err != nil {
			return nil, err
		}
		dec := yaml.NewDecoder(bytes.NewReader(raw))
		dec.KnownFields(true)
		if err := dec.Decode(&a); err != nil {
			return nil, fmt.Errorf("%s/app.yaml: %w", a.ID, err)
		}
		for _, f := range []struct{ key, val string }{{"name", a.Name}, {"description", a.Description}, {"homepage", a.Homepage}, {"start", a.Start}} {
			if strings.TrimSpace(f.val) == "" {
				return nil, fmt.Errorf("%s/app.yaml: %s is empty", a.ID, f.key)
			}
		}
		if !strings.HasPrefix(a.Homepage, "https://") {
			return nil, fmt.Errorf("%s/app.yaml: homepage %q is not an https URL", a.ID, a.Homepage)
		}
		if a.Source != "official" && a.Source != "community" {
			return nil, fmt.Errorf("%s/app.yaml: source %q is not official or community", a.ID, a.Source)
		}
		script, err := fs.ReadFile(fsys, a.ID+"/install.sh")
		if err != nil {
			return nil, err
		}
		if len(bytes.TrimSpace(script)) == 0 {
			return nil, fmt.Errorf("%s/install.sh is empty", a.ID)
		}
		// a checkout that converts line endings must not reach bash
		a.Script = strings.ReplaceAll(string(prologue)+string(script), "\r", "")
		unscript, err := fs.ReadFile(fsys, a.ID+"/uninstall.sh")
		if err != nil {
			return nil, err
		}
		if len(bytes.TrimSpace(unscript)) == 0 {
			return nil, fmt.Errorf("%s/uninstall.sh is empty", a.ID)
		}
		a.UninstallScript = strings.ReplaceAll(string(prologue)+string(unscript), "\r", "")
		if upscript, uerr := fs.ReadFile(fsys, a.ID+"/upgrade.sh"); uerr == nil && len(bytes.TrimSpace(upscript)) > 0 {
			a.UpgradeScript = strings.ReplaceAll(string(prologue)+string(upscript), "\r", "")
		}
		list = append(list, a)
	}
	return list, nil
}

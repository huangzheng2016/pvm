package apps

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/huangzheng2016/pvm/internal/fsutil"
	"github.com/huangzheng2016/pvm/internal/paths"
)

var sourceNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// ValidSourceName reports whether name is a valid plugin source identifier.
func ValidSourceName(name string) bool { return sourceNameRe.MatchString(name) }

// Source is a subscribed remote plugin index.
type Source struct {
	Name        string `json:"name"`
	URL         string `json:"url"`
	PublicKey   string `json:"public_key"`
	Fingerprint string `json:"fingerprint"`
	Builtin     bool   `json:"builtin"`
	SyncedAt    string `json:"synced_at"`
	AppCount    int    `json:"app_count"`
	LastError   string `json:"last_error"`
}

type sourcesFile struct {
	Sources         []Source `json:"sources"`
	RemovedOfficial bool     `json:"removed_official,omitempty"`
}

// IndexPackage is one signed plugin entry inside a remote index.json.
type IndexPackage struct {
	Manifest
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size,omitempty"`
}

// Index is a remote source's signed index.json payload.
type Index struct {
	Schema      int            `json:"schema"`
	GeneratedAt string         `json:"generated_at,omitempty"`
	Packages    []IndexPackage `json:"packages"`
}

type installedMeta struct {
	Origin      string `json:"origin"`
	Version     string `json:"version"`
	SHA256      string `json:"sha256,omitempty"`
	Overridden  string `json:"overridden,omitempty"`
	InstalledAt string `json:"installed_at"`
}

// PluginInfo is the rich host-side catalog view of a built-in app, installed
// plugin, or available plugin from a synced remote source.
type PluginInfo struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Homepage    string            `json:"homepage"`
	Source      string            `json:"source"`
	Origin      string            `json:"origin"`
	Version     string            `json:"version"`
	Installed   bool              `json:"installed"`
	Overridden  string            `json:"overridden"`
	Window      bool              `json:"window"`
	Start       string            `json:"start"`
	Icon        string            `json:"icon"`
	Distros     []string          `json:"distros"`
	Arches      []string          `json:"arches"`
	Recommended RecommendedConfig `json:"recommended"`
}

// VMReceipt records how an app was installed into a specific VM, stored at
// ~/.pvm/vms/<vm>/apps/<id>/receipt.json alongside cached uninstall/upgrade scripts.
type VMReceipt struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Origin        string `json:"origin"`
	PluginVersion string `json:"plugin_version"`
	AppVersion    string `json:"app_version"`
	Window        bool   `json:"window"`
	Start         string `json:"start"`
	CheckCmd      string `json:"check_cmd,omitempty"`
	VersionCmd    string `json:"version_cmd,omitempty"`
	InstalledAt   string `json:"installed_at"`
	UpgradedAt    string `json:"upgraded_at,omitempty"`
}

// VMAppInfo is the combined view of an app installed in one VM.
type VMAppInfo struct {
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

// Store manages ~/.pvm/apps/ sources, caches, installed plugins, and per-VM receipts.
type Store struct {
	P    *paths.Paths
	HTTP *http.Client
}

// NewStore returns a plugin store rooted at p.
func NewStore(p *paths.Paths) *Store {
	return &Store{
		P:    p,
		HTTP: &http.Client{Timeout: 2 * time.Minute},
	}
}

func (s *Store) client() *http.Client {
	if s.HTTP != nil {
		return s.HTTP
	}
	return &http.Client{Timeout: 2 * time.Minute}
}

func (s *Store) loadSourcesFile() (sourcesFile, error) {
	if s.P == nil {
		return sourcesFile{}, nil
	}
	b, err := os.ReadFile(s.P.AppSourcesFile())
	if errors.Is(err, os.ErrNotExist) {
		return sourcesFile{}, nil
	}
	if err != nil {
		return sourcesFile{}, err
	}
	var sf sourcesFile
	if err := json.Unmarshal(b, &sf); err != nil {
		return sourcesFile{}, fmt.Errorf("read %s: %w", s.P.AppSourcesFile(), err)
	}
	return sf, nil
}

func (s *Store) saveSourcesFile(sf sourcesFile) error {
	if err := os.MkdirAll(s.P.AppsDir(), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(sf, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.AtomicWrite(s.P.AppSourcesFile(), b, 0o600)
}

func defaultOfficialSource() (Source, bool) {
	if strings.TrimSpace(OfficialPublicKey) == "" {
		return Source{}, false
	}
	_, fp, err := ParseTrustedPublicKey([]byte(OfficialPublicKey))
	if err != nil {
		return Source{}, false
	}
	return Source{
		Name:        OfficialSourceName,
		URL:         OfficialSourceURL,
		PublicKey:   strings.TrimSpace(OfficialPublicKey),
		Fingerprint: fp,
		Builtin:     true,
	}, true
}

// Sources returns all configured plugin sources, including the built-in official
// source unless the user explicitly removed it.
func (s *Store) Sources() ([]Source, error) {
	sf, err := s.loadSourcesFile()
	if err != nil {
		return nil, err
	}
	byName := map[string]Source{}
	if !sf.RemovedOfficial {
		if off, ok := defaultOfficialSource(); ok {
			byName[off.Name] = off
		}
	}
	for _, src := range sf.Sources {
		if src.Name == OfficialSourceName && !sf.RemovedOfficial {
			if off, ok := defaultOfficialSource(); ok {
				// Keep cached sync stats while pinning the embedded official URL/key.
				off.SyncedAt = src.SyncedAt
				off.AppCount = src.AppCount
				off.LastError = src.LastError
				byName[off.Name] = off
				continue
			}
		}
		byName[src.Name] = src
	}
	out := make([]Source, 0, len(byName))
	for _, src := range byName {
		out = append(out, src)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Builtin != out[j].Builtin {
			return out[i].Builtin
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

func validateSourceURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return fmt.Errorf("invalid source URL %q", raw)
	}
	if u.Scheme == "https" {
		return nil
	}
	if u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost") {
		return nil
	}
	return fmt.Errorf("source URL %q must use https://", raw)
}

// AddSource registers a new signed remote plugin index source.
func (s *Store) AddSource(name, indexURL, pubKey string) (Source, error) {
	if !ValidSourceName(name) {
		return Source{}, fmt.Errorf("invalid source name %q (lowercase letters, digits and -, max 32)", name)
	}
	if err := validateSourceURL(indexURL); err != nil {
		return Source{}, err
	}
	_, fp, err := ParseTrustedPublicKey([]byte(pubKey))
	if err != nil {
		return Source{}, err
	}
	sf, err := s.loadSourcesFile()
	if err != nil {
		return Source{}, err
	}
	if name == OfficialSourceName && !sf.RemovedOfficial {
		if _, ok := defaultOfficialSource(); ok {
			return Source{}, fmt.Errorf("source %q already exists (built-in official source)", name)
		}
	}
	for _, existing := range sf.Sources {
		if existing.Name == name {
			return Source{}, fmt.Errorf("source %q already exists", name)
		}
	}
	src := Source{
		Name:        name,
		URL:         strings.TrimSpace(indexURL),
		PublicKey:   strings.TrimSpace(pubKey),
		Fingerprint: fp,
	}
	sf.Sources = append(sf.Sources, src)
	if err := s.saveSourcesFile(sf); err != nil {
		return Source{}, err
	}
	return src, nil
}

// RemoveSource removes a subscribed plugin source and its local index cache.
func (s *Store) RemoveSource(name string) error {
	if !ValidSourceName(name) {
		return fmt.Errorf("invalid source name %q", name)
	}
	sf, err := s.loadSourcesFile()
	if err != nil {
		return err
	}
	found := false
	next := make([]Source, 0, len(sf.Sources))
	for _, src := range sf.Sources {
		if src.Name == name {
			found = true
			continue
		}
		next = append(next, src)
	}
	if name == OfficialSourceName && !sf.RemovedOfficial {
		sf.RemovedOfficial = true
		found = true
	}
	if !found {
		return fmt.Errorf("source %q not found", name)
	}
	sf.Sources = next
	if err := s.saveSourcesFile(sf); err != nil {
		return err
	}
	_ = os.RemoveAll(s.P.AppSourceCacheDir(name))
	return nil
}

func (s *Store) fetchBytes(ctx context.Context, rawURL string, maxBytes int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := s.client().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("GET %s: %s", rawURL, resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("response from %s exceeds %d bytes", rawURL, maxBytes)
	}
	return data, nil
}

// SyncSource fetches and verifies index.json + index.json.sig for one source
// (or all sources when name == ""), caches the verified index, and silently
// updates already-installed host recipes from that source when a newer version
// is available.
func (s *Store) SyncSource(ctx context.Context, name string) ([]Source, error) {
	sources, err := s.Sources()
	if err != nil {
		return nil, err
	}
	var targets []Source
	for _, src := range sources {
		if name == "" || src.Name == name {
			targets = append(targets, src)
		}
	}
	if len(targets) == 0 {
		if name != "" {
			return nil, fmt.Errorf("source %q not found", name)
		}
		return []Source{}, nil
	}

	var errs []error
	updated := make([]Source, 0, len(targets))
	for _, src := range targets {
		syncErr := s.syncOneSource(ctx, &src)
		if syncErr != nil {
			src.LastError = syncErr.Error()
			errs = append(errs, fmt.Errorf("sync %s: %w", src.Name, syncErr))
		} else {
			src.LastError = ""
		}
		s.updateSourceMetadata(src)
		updated = append(updated, src)
	}
	return updated, errors.Join(errs...)
}

func (s *Store) updateSourceMetadata(src Source) {
	sf, err := s.loadSourcesFile()
	if err != nil {
		return
	}
	replaced := false
	for i := range sf.Sources {
		if sf.Sources[i].Name == src.Name {
			sf.Sources[i] = src
			replaced = true
			break
		}
	}
	if !replaced {
		sf.Sources = append(sf.Sources, src)
	}
	_ = s.saveSourcesFile(sf)
}

func (s *Store) syncOneSource(ctx context.Context, src *Source) error {
	const maxIndexBytes = 8 * 1024 * 1024
	idxBytes, err := s.fetchBytes(ctx, src.URL, maxIndexBytes)
	if err != nil {
		return err
	}
	sigBytes, err := s.fetchBytes(ctx, src.URL+".sig", 64*1024)
	if err != nil {
		return fmt.Errorf("fetch signature: %w", err)
	}
	if err := VerifySSHSIG([]byte(src.PublicKey), NamespaceIndex, idxBytes, sigBytes); err != nil {
		return fmt.Errorf("verify index signature: %w", err)
	}
	var idx Index
	if err := json.Unmarshal(idxBytes, &idx); err != nil {
		return fmt.Errorf("parse index.json: %w", err)
	}
	if idx.Schema != SchemaV1 {
		return fmt.Errorf("unsupported index schema %d (want %d)", idx.Schema, SchemaV1)
	}
	for i := range idx.Packages {
		if err := ValidateManifest(&idx.Packages[i].Manifest); err != nil {
			return fmt.Errorf("index entry %q: %w", idx.Packages[i].ID, err)
		}
		if err := validateSourceURL(idx.Packages[i].URL); err != nil {
			return fmt.Errorf("index entry %q: %w", idx.Packages[i].ID, err)
		}
		if len(idx.Packages[i].SHA256) != 64 {
			return fmt.Errorf("index entry %q: invalid sha256", idx.Packages[i].ID)
		}
	}

	cacheDir := s.P.AppSourceCacheDir(src.Name)
	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		return err
	}
	if err := fsutil.AtomicWrite(filepath.Join(cacheDir, "index.json"), idxBytes, 0o600); err != nil {
		return err
	}
	if err := fsutil.AtomicWrite(filepath.Join(cacheDir, "index.json.sig"), sigBytes, 0o600); err != nil {
		return err
	}
	src.SyncedAt = time.Now().UTC().Format(time.RFC3339)
	src.AppCount = len(idx.Packages)

	// Silently replace host recipes for plugins already installed from this source
	// when the synced index publishes a newer recipe version.
	origin := "source:" + src.Name
	for _, pkg := range idx.Packages {
		meta, err := s.loadInstalledMeta(pkg.ID)
		if err != nil || meta.Origin != origin {
			continue
		}
		if CompareSemver(pkg.Version, meta.Version) > 0 {
			_, _ = s.installFromIndexPackage(ctx, src.Name, pkg, true)
		}
	}
	return nil
}

func (s *Store) loadSourceIndex(sourceName string) (Index, error) {
	b, err := os.ReadFile(filepath.Join(s.P.AppSourceCacheDir(sourceName), "index.json"))
	if err != nil {
		return Index{}, err
	}
	var idx Index
	if err := json.Unmarshal(b, &idx); err != nil {
		return Index{}, err
	}
	return idx, nil
}

func (s *Store) loadInstalledMeta(id string) (installedMeta, error) {
	b, err := os.ReadFile(filepath.Join(s.P.InstalledPluginDir(id), "meta.json"))
	if err != nil {
		return installedMeta{}, err
	}
	var m installedMeta
	if err := json.Unmarshal(b, &m); err != nil {
		return installedMeta{}, err
	}
	return m, nil
}

func (s *Store) loadInstalledApp(id string) (App, bool) {
	dir := s.P.InstalledPluginDir(id)
	manBytes, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return App{}, false
	}
	var man Manifest
	if err := json.Unmarshal(manBytes, &man); err != nil || ValidateManifest(&man) != nil {
		return App{}, false
	}
	instBytes, err := os.ReadFile(filepath.Join(dir, "install.sh"))
	if err != nil {
		return App{}, false
	}
	unBytes, err := os.ReadFile(filepath.Join(dir, "uninstall.sh"))
	if err != nil {
		return App{}, false
	}
	meta, _ := s.loadInstalledMeta(id)
	origin := meta.Origin
	if origin == "" {
		origin = OriginLocal
	}
	a := appFromManifest(man, origin, true, meta.Overridden)
	a.Script = Prologue() + strings.ReplaceAll(string(instBytes), "\r", "")
	a.UninstallScript = Prologue() + strings.ReplaceAll(string(unBytes), "\r", "")
	if upBytes, uerr := os.ReadFile(filepath.Join(dir, "upgrade.sh")); uerr == nil && len(strings.TrimSpace(string(upBytes))) > 0 {
		a.UpgradeScript = Prologue() + strings.ReplaceAll(string(upBytes), "\r", "")
	}
	a.IconDataURL = iconDataURLFromDir(dir)
	filesDir := filepath.Join(dir, "files")
	if fi, serr := os.Stat(filesDir); serr == nil && fi.IsDir() {
		a.FilesDir = filesDir
	}
	return a, true
}

func appFromManifest(m Manifest, origin string, installed bool, overridden string) App {
	return App{
		ID:           m.ID,
		Name:         m.Name,
		Description:  m.Description,
		Homepage:     m.Homepage,
		Source:       m.Source,
		Window:       m.Window,
		Start:        m.Start,
		Version:      m.Version,
		Origin:       origin,
		Installed:    installed,
		Overridden:   overridden,
		Distros:      append([]string(nil), m.Distros...),
		Arches:       append([]string(nil), m.Arches...),
		CheckCmd:     m.CheckCmd,
		VersionCmd:   m.VersionCmd,
		MigrateBelow: m.MigrateBelow,
		Recommended:  m.Recommended,
		StepDefs:     append([]StepDef(nil), m.Steps...),
	}
}

// Catalog merges built-in apps, host-installed plugins, and available apps from
// synced remote source indexes (sorted by ID).
func (s *Store) Catalog() []App {
	byID := map[string]App{}
	for _, a := range List() {
		byID[a.ID] = a
	}
	if s.P != nil {
		// Available entries from synced remote indexes (do not shadow builtins unless installed with --override).
		if sources, err := s.Sources(); err == nil {
			for _, src := range sources {
				idx, err := s.loadSourceIndex(src.Name)
				if err != nil {
					continue
				}
				for _, pkg := range idx.Packages {
					if _, exists := byID[pkg.ID]; !exists {
						byID[pkg.ID] = appFromManifest(pkg.Manifest, "source:"+src.Name, false, "")
					}
				}
			}
		}
		// Host-installed plugins take precedence (override already validated at install time).
		if entries, err := os.ReadDir(s.P.InstalledPluginsDir()); err == nil {
			for _, e := range entries {
				if !e.IsDir() || !ValidID(e.Name()) {
					continue
				}
				if a, ok := s.loadInstalledApp(e.Name()); ok {
					byID[a.ID] = a
				}
			}
		}
	}
	out := make([]App, 0, len(byID))
	for _, a := range byID {
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Get looks up id in the merged catalog.
func (s *Store) Get(id string) (App, bool) {
	if s.P != nil {
		if a, ok := s.loadInstalledApp(id); ok {
			return a, true
		}
	}
	for _, a := range s.Catalog() {
		if a.ID == id {
			return a, true
		}
	}
	return App{}, false
}

// Plugins returns the rich PluginInfo list for all built-in, installed, and
// synced-source apps.
func (s *Store) Plugins() []PluginInfo {
	cat := s.Catalog()
	out := make([]PluginInfo, 0, len(cat))
	for _, a := range cat {
		distros := a.Distros
		if distros == nil {
			distros = []string{}
		}
		arches := a.Arches
		if arches == nil {
			arches = []string{}
		}
		out = append(out, PluginInfo{
			ID:          a.ID,
			Name:        a.Name,
			Description: a.Description,
			Homepage:    a.Homepage,
			Source:      a.Source,
			Origin:      a.Origin,
			Version:     a.Version,
			Installed:   a.Installed,
			Overridden:  a.Overridden,
			Window:      a.Window,
			Start:       a.Start,
			Icon:        a.IconDataURL,
			Distros:     distros,
			Arches:      arches,
			Recommended: a.Recommended,
		})
	}
	return out
}

// EnsureInstalled returns the runnable App for id; if id is currently only
// listed in a synced remote source index, it downloads, SHA256-verifies, and
// installs the .pvmapp archive into ~/.pvm/apps/installed/<id>/.
func (s *Store) EnsureInstalled(ctx context.Context, id string) (App, error) {
	if a, ok := s.Get(id); ok && a.Installed {
		return a, nil
	}
	srcName, pkg, ok := s.findIndexPackage(id)
	if !ok {
		return App{}, fmt.Errorf("unknown app %q; see `pvm app catalog` or sync sources with `pvm app source sync`", id)
	}
	if _, err := s.installFromIndexPackage(ctx, srcName, pkg, false); err != nil {
		return App{}, err
	}
	a, ok := s.loadInstalledApp(id)
	if !ok {
		return App{}, fmt.Errorf("plugin %q installed but failed to load", id)
	}
	return a, nil
}

func (s *Store) findIndexPackage(id string) (string, IndexPackage, bool) {
	sources, err := s.Sources()
	if err != nil {
		return "", IndexPackage{}, false
	}
	for _, src := range sources {
		idx, err := s.loadSourceIndex(src.Name)
		if err != nil {
			continue
		}
		for _, pkg := range idx.Packages {
			if pkg.ID == id {
				return src.Name, pkg, true
			}
		}
	}
	return "", IndexPackage{}, false
}

func (s *Store) installFromIndexPackage(ctx context.Context, sourceName string, pkg IndexPackage, override bool) (PluginInfo, error) {
	raw, err := s.fetchBytes(ctx, pkg.URL, maxPluginTotalBytes)
	if err != nil {
		return PluginInfo{}, fmt.Errorf("download %s: %w", pkg.ID, err)
	}
	tmp, err := os.CreateTemp("", "pvmapp-*.pvmapp")
	if err != nil {
		return PluginInfo{}, err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		return PluginInfo{}, err
	}
	if err := tmp.Close(); err != nil {
		return PluginInfo{}, err
	}
	gotSum, err := fileSHA256Hex(tmpPath)
	if err != nil {
		return PluginInfo{}, err
	}
	if !strings.EqualFold(gotSum, pkg.SHA256) {
		return PluginInfo{}, fmt.Errorf("sha256 mismatch for %s: got %s, want %s", pkg.ID, gotSum, pkg.SHA256)
	}
	return s.commitArchive(tmpPath, "source:"+sourceName, gotSum, pkg.ID, pkg.Version, override)
}

// InstallPlugin installs a plugin from a synced remote source ID, a local
// .pvmapp file, or an https:// .pvmapp URL. Replacing a built-in app or an
// already-installed plugin from a different origin requires override=true.
func (s *Store) InstallPlugin(ctx context.Context, target, pubKey string, allowUnsigned, override bool) (PluginInfo, error) {
	target = strings.TrimSpace(target)
	if target == "" {
		return PluginInfo{}, errors.New("plugin id, file path, or URL is required")
	}
	// Case 1: bare app ID from a synced remote source.
	if ValidID(target) && !strings.ContainsAny(target, `/\`) {
		if _, err := os.Stat(target); errors.Is(err, os.ErrNotExist) {
			srcName, pkg, ok := s.findIndexPackage(target)
			if !ok {
				return PluginInfo{}, fmt.Errorf("plugin %q not found in synced sources; run `pvm app source sync` first", target)
			}
			return s.installFromIndexPackage(ctx, srcName, pkg, override)
		}
	}

	var archivePath string
	var sigBytes []byte
	var origin string
	if strings.HasPrefix(target, "https://") || strings.HasPrefix(target, "http://127.0.0.1") || strings.HasPrefix(target, "http://localhost") {
		if err := validateSourceURL(target); err != nil {
			return PluginInfo{}, err
		}
		raw, err := s.fetchBytes(ctx, target, maxPluginTotalBytes)
		if err != nil {
			return PluginInfo{}, err
		}
		tmp, err := os.CreateTemp("", "pvmapp-*.pvmapp")
		if err != nil {
			return PluginInfo{}, err
		}
		archivePath = tmp.Name()
		defer os.Remove(archivePath)
		if _, err := tmp.Write(raw); err != nil {
			tmp.Close()
			return PluginInfo{}, err
		}
		_ = tmp.Close()
		if !allowUnsigned {
			sigBytes, err = s.fetchBytes(ctx, target+".sig", 64*1024)
			if err != nil {
				return PluginInfo{}, fmt.Errorf("fetch package signature %s.sig: %w", target, err)
			}
		}
		origin = OriginLocal
	} else {
		archivePath = target
		origin = OriginLocal
		if b, err := os.ReadFile(target + ".sig"); err == nil {
			sigBytes = b
		} else if !allowUnsigned {
			return PluginInfo{}, fmt.Errorf("missing signature file %s.sig (provide --key with .sig, or pass --allow-unsigned for local testing)", target)
		}
	}

	if !allowUnsigned {
		if strings.TrimSpace(pubKey) == "" {
			return PluginInfo{}, errors.New("signing public key (--key) is required to verify .pvmapp signature (or pass --allow-unsigned for local testing)")
		}
		raw, err := os.ReadFile(archivePath)
		if err != nil {
			return PluginInfo{}, err
		}
		if err := VerifySSHSIG([]byte(pubKey), NamespacePackage, raw, sigBytes); err != nil {
			return PluginInfo{}, fmt.Errorf("verify package signature: %w", err)
		}
	}
	sum, err := fileSHA256Hex(archivePath)
	if err != nil {
		return PluginInfo{}, err
	}
	return s.commitArchive(archivePath, origin, sum, "", "", override)
}

func (s *Store) commitArchive(archivePath, origin, shaHex, expectID, expectVer string, override bool) (PluginInfo, error) {
	if err := os.MkdirAll(s.P.InstalledPluginsDir(), 0o700); err != nil {
		return PluginInfo{}, err
	}
	stageDir, err := os.MkdirTemp(s.P.InstalledPluginsDir(), ".stage-*")
	if err != nil {
		return PluginInfo{}, err
	}
	defer os.RemoveAll(stageDir)

	man, err := UnpackArchive(archivePath, stageDir)
	if err != nil {
		return PluginInfo{}, err
	}
	if expectID != "" && man.ID != expectID {
		return PluginInfo{}, fmt.Errorf("archive manifest id %q does not match index id %q", man.ID, expectID)
	}
	if expectVer != "" && man.Version != expectVer {
		return PluginInfo{}, fmt.Errorf("archive manifest version %q does not match index version %q", man.Version, expectVer)
	}

	overridden := ""
	if _, isBuiltin := Get(man.ID); isBuiltin {
		if !override {
			return PluginInfo{}, fmt.Errorf("app %q is built-in; pass --override to replace it with a plugin", man.ID)
		}
		overridden = OriginBuiltin
	}
	if existingMeta, err := s.loadInstalledMeta(man.ID); err == nil {
		if existingMeta.Origin != origin && !override {
			return PluginInfo{}, fmt.Errorf("app %q is already installed from %s; pass --override to replace it", man.ID, existingMeta.Origin)
		}
		if overridden == "" && existingMeta.Origin != origin {
			overridden = existingMeta.Origin
		} else if existingMeta.Overridden != "" {
			overridden = existingMeta.Overridden
		}
	}

	meta := installedMeta{
		Origin:      origin,
		Version:     man.Version,
		SHA256:      shaHex,
		Overridden:  overridden,
		InstalledAt: time.Now().UTC().Format(time.RFC3339),
	}
	metaBytes, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return PluginInfo{}, err
	}
	if err := fsutil.AtomicWrite(filepath.Join(stageDir, "meta.json"), metaBytes, 0o600); err != nil {
		return PluginInfo{}, err
	}

	dst := s.P.InstalledPluginDir(man.ID)
	backup := dst + ".old"
	_ = os.RemoveAll(backup)
	hadOld := false
	if _, err := os.Stat(dst); err == nil {
		if err := os.Rename(dst, backup); err != nil {
			return PluginInfo{}, err
		}
		hadOld = true
	}
	if err := os.Rename(stageDir, dst); err != nil {
		if hadOld {
			_ = os.Rename(backup, dst)
		}
		return PluginInfo{}, err
	}
	if hadOld {
		_ = os.RemoveAll(backup)
	}

	a, ok := s.loadInstalledApp(man.ID)
	if !ok {
		return PluginInfo{}, fmt.Errorf("installed plugin %q could not be reloaded", man.ID)
	}
	distros := a.Distros
	if distros == nil {
		distros = []string{}
	}
	arches := a.Arches
	if arches == nil {
		arches = []string{}
	}
	return PluginInfo{
		ID:          a.ID,
		Name:        a.Name,
		Description: a.Description,
		Homepage:    a.Homepage,
		Source:      a.Source,
		Origin:      a.Origin,
		Version:     a.Version,
		Installed:   true,
		Overridden:  a.Overridden,
		Window:      a.Window,
		Start:       a.Start,
		Icon:        a.IconDataURL,
		Distros:     distros,
		Arches:      arches,
		Recommended: a.Recommended,
	}, nil
}

// RemovePlugin deletes a host-installed plugin from ~/.pvm/apps/installed/<id>/.
func (s *Store) RemovePlugin(id string) error {
	if !ValidID(id) {
		return fmt.Errorf("invalid plugin id %q", id)
	}
	dir := s.P.InstalledPluginDir(id)
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		if _, isBuiltin := Get(id); isBuiltin {
			return fmt.Errorf("app %q is built-in and cannot be removed", id)
		}
		return fmt.Errorf("plugin %q is not installed", id)
	}
	return os.RemoveAll(dir)
}

// SaveVMReceipt persists an app's installation receipt and uninstall/upgrade
// scripts under ~/.pvm/vms/<vm>/apps/<id>/.
func (s *Store) SaveVMReceipt(vmName string, a App, appVersion string) error {
	if s.P == nil {
		return nil
	}
	dir := s.P.VMAppReceiptDir(vmName, a.ID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	rec := VMReceipt{
		ID:            a.ID,
		Name:          a.Name,
		Origin:        a.Origin,
		PluginVersion: a.Version,
		AppVersion:    strings.TrimSpace(appVersion),
		Window:        a.Window,
		Start:         a.Start,
		CheckCmd:      a.CheckCmd,
		VersionCmd:    a.VersionCmd,
		InstalledAt:   now,
	}
	if prev, err := s.LoadVMReceipt(vmName, a.ID); err == nil {
		if prev.InstalledAt != "" {
			rec.InstalledAt = prev.InstalledAt
		}
		rec.UpgradedAt = now
	}
	b, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	if err := fsutil.AtomicWrite(filepath.Join(dir, "receipt.json"), b, 0o600); err != nil {
		return err
	}
	if a.UninstallScript != "" {
		if err := fsutil.AtomicWrite(filepath.Join(dir, "uninstall.sh"), []byte(a.UninstallScript), 0o700); err != nil {
			return err
		}
	}
	if a.UpgradeScript != "" {
		if err := fsutil.AtomicWrite(filepath.Join(dir, "upgrade.sh"), []byte(a.UpgradeScript), 0o700); err != nil {
			return err
		}
	}
	return nil
}

// LoadVMReceipt loads one VM app receipt.
func (s *Store) LoadVMReceipt(vmName, id string) (VMReceipt, error) {
	b, err := os.ReadFile(filepath.Join(s.P.VMAppReceiptDir(vmName, id), "receipt.json"))
	if err != nil {
		return VMReceipt{}, err
	}
	var rec VMReceipt
	if err := json.Unmarshal(b, &rec); err != nil {
		return VMReceipt{}, err
	}
	return rec, nil
}

// LoadVMReceiptScript reads the cached uninstall.sh or upgrade.sh from a VM receipt.
func (s *Store) LoadVMReceiptScript(vmName, id, scriptName string) (string, bool) {
	if s.P == nil {
		return "", false
	}
	b, err := os.ReadFile(filepath.Join(s.P.VMAppReceiptDir(vmName, id), scriptName))
	if err != nil || len(strings.TrimSpace(string(b))) == 0 {
		return "", false
	}
	return string(b), true
}

// LoadVMReceipts loads all receipts recorded for vmName.
func (s *Store) LoadVMReceipts(vmName string) map[string]VMReceipt {
	out := map[string]VMReceipt{}
	if s.P == nil {
		return out
	}
	entries, err := os.ReadDir(s.P.VMAppReceiptsDir(vmName))
	if err != nil {
		return out
	}
	for _, e := range entries {
		if !e.IsDir() || !ValidID(e.Name()) {
			continue
		}
		if rec, err := s.LoadVMReceipt(vmName, e.Name()); err == nil {
			out[rec.ID] = rec
		}
	}
	return out
}

// RemoveVMReceipt removes the receipt directory for id in vmName.
func (s *Store) RemoveVMReceipt(vmName, id string) error {
	if s.P == nil {
		return nil
	}
	return os.RemoveAll(s.P.VMAppReceiptDir(vmName, id))
}

// VMInstalledStatus merges recorded installed IDs, per-VM receipts, and current
// host catalog recipes to compute migration notices and upgrade availability.
func (s *Store) VMInstalledStatus(vmName string, recordedIDs []string) []VMAppInfo {
	receipts := s.LoadVMReceipts(vmName)
	seen := map[string]bool{}
	for _, id := range recordedIDs {
		seen[id] = true
	}
	for id := range receipts {
		seen[id] = true
	}
	out := make([]VMAppInfo, 0, len(seen))
	for id := range seen {
		rec, hasRec := receipts[id]
		cur, hasCur := s.Get(id)
		info := VMAppInfo{ID: id, Name: id}
		if hasCur {
			info.Name = cur.Name
			info.Origin = cur.Origin
			info.PluginVersion = cur.Version
			info.Window = cur.Window
			info.Start = cur.Start
			info.CanUpgrade = cur.UpgradeScript != "" || cur.Script != ""
		}
		if hasRec {
			if rec.Name != "" {
				info.Name = rec.Name
			}
			if rec.Origin != "" {
				info.Origin = rec.Origin
			}
			info.PluginVersion = rec.PluginVersion
			info.AppVersion = rec.AppVersion
			info.Window = rec.Window
			info.Start = rec.Start
			if !info.CanUpgrade {
				_, ok := s.LoadVMReceiptScript(vmName, id, "upgrade.sh")
				info.CanUpgrade = ok
			}
			if hasCur {
				info.NeedsMigration = NeedsMigration(rec.PluginVersion, cur.MigrateBelow)
			}
		}
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

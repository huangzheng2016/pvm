package apps

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const (
	SchemaV1 = 1

	maxPluginIconBytes  = 256 * 1024
	maxPluginTotalBytes = 64 * 1024 * 1024
	maxPluginFiles      = 2048
)

var (
	semverRe = regexp.MustCompile(`^([0-9]+)\.([0-9]+)\.([0-9]+)(?:-([0-9A-Za-z.-]+))?$`)
	pngMagic = []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}
)

// Manifest is the manifest.json schema (v1) embedded in a .pvmapp archive.
type Manifest struct {
	Schema       int               `json:"schema"`
	ID           string            `json:"id"`
	Version      string            `json:"version"`
	Name         string            `json:"name"`
	Description  string            `json:"description"`
	Homepage     string            `json:"homepage"`
	Source       string            `json:"source"`
	Window       bool              `json:"window"`
	Start        string            `json:"start"`
	Distros      []string          `json:"distros,omitempty"`
	Arches       []string          `json:"arches,omitempty"`
	CheckCmd     string            `json:"check_cmd,omitempty"`
	VersionCmd   string            `json:"version_cmd,omitempty"`
	MigrateBelow string            `json:"migrate_below,omitempty"`
	Recommended  RecommendedConfig `json:"recommended,omitempty"`
	Steps        []StepDef         `json:"steps,omitempty"`
}

// ValidateManifest checks all schema v1 invariants on m.
func ValidateManifest(m *Manifest) error {
	if m.Schema != SchemaV1 {
		return fmt.Errorf("unsupported plugin manifest schema %d (want %d)", m.Schema, SchemaV1)
	}
	if !ValidID(m.ID) {
		return fmt.Errorf("invalid plugin id %q", m.ID)
	}
	if !semverRe.MatchString(m.Version) {
		return fmt.Errorf("invalid plugin version %q (want semver e.g. 1.0.0)", m.Version)
	}
	if m.MigrateBelow != "" && !semverRe.MatchString(m.MigrateBelow) {
		return fmt.Errorf("invalid migrate_below %q (want semver)", m.MigrateBelow)
	}
	for _, f := range []struct{ k, v string }{
		{"name", m.Name}, {"description", m.Description}, {"homepage", m.Homepage}, {"start", m.Start},
	} {
		if strings.TrimSpace(f.v) == "" {
			return fmt.Errorf("manifest %s is empty", f.k)
		}
	}
	if !strings.HasPrefix(m.Homepage, "https://") {
		return fmt.Errorf("manifest homepage %q must be an https URL", m.Homepage)
	}
	if m.Source != "official" && m.Source != "community" {
		return fmt.Errorf("manifest source %q must be official or community", m.Source)
	}
	for _, d := range m.Distros {
		if d != "ubuntu" && d != "debian" {
			return fmt.Errorf("manifest distro %q is not supported (want ubuntu or debian)", d)
		}
	}
	for _, arch := range m.Arches {
		if arch != "amd64" && arch != "arm64" {
			return fmt.Errorf("manifest arch %q is not supported (want amd64 or arm64)", arch)
		}
	}
	for _, s := range m.Steps {
		if strings.TrimSpace(s.ID) == "" || strings.TrimSpace(s.Label) == "" {
			return fmt.Errorf("manifest step must have non-empty id and label")
		}
	}
	return validateRecommended(m.Recommended)
}

func validateRecommended(r RecommendedConfig) error {
	for _, c := range []struct {
		name, val string
		allowed   []string
	}{
		{"clipboard", r.Clipboard, []string{"off", "to-guest", "to-host", "both"}},
		{"drop", r.Drop, []string{"off", "on"}},
		{"notifications", r.Notifications, []string{"off", "on"}},
		{"audio", r.Audio, []string{"off", "out", "both"}},
		{"keyring", r.Keyring, []string{"off", "host"}},
		{"passkeys", r.Passkeys, []string{"off", "host"}},
		{"gpu", r.GPU, []string{"off", "gl"}},
	} {
		if c.val != "" && !slices.Contains(c.allowed, c.val) {
			return fmt.Errorf("manifest recommended.%s = %q (want one of %s)", c.name, c.val, strings.Join(c.allowed, ", "))
		}
	}
	return nil
}

// CompareSemver compares two MAJOR.MINOR.PATCH[-pre] strings.
func CompareSemver(a, b string) int {
	ma, mb := semverRe.FindStringSubmatch(a), semverRe.FindStringSubmatch(b)
	if len(ma) < 4 || len(mb) < 4 {
		return strings.Compare(a, b)
	}
	for i := 1; i <= 3; i++ {
		na, _ := strconv.Atoi(ma[i])
		nb, _ := strconv.Atoi(mb[i])
		if na != nb {
			if na < nb {
				return -1
			}
			return 1
		}
	}
	pa, pb := ma[4], mb[4]
	switch {
	case pa == "" && pb == "":
		return 0
	case pa == "":
		return 1
	case pb == "":
		return -1
	default:
		return strings.Compare(pa, pb)
	}
}

// NeedsMigration reports whether an installed VM receipt version is strictly
// below the host recipe's migrate_below threshold.
func NeedsMigration(receiptPluginVer, migrateBelow string) bool {
	if migrateBelow == "" || receiptPluginVer == "" || receiptPluginVer == "builtin" {
		return false
	}
	return CompareSemver(receiptPluginVer, migrateBelow) < 0
}

// PackDir validates a plugin source directory and writes a deterministic
// .pvmapp (.tar.gz) archive to outPath, returning the manifest and hex SHA-256.
func PackDir(srcDir, outPath string) (Manifest, string, error) {
	manBytes, err := os.ReadFile(filepath.Join(srcDir, "manifest.json"))
	if err != nil {
		return Manifest{}, "", fmt.Errorf("read manifest.json: %w", err)
	}
	var man Manifest
	if err := json.Unmarshal(manBytes, &man); err != nil {
		return Manifest{}, "", fmt.Errorf("parse manifest.json: %w", err)
	}
	if err := ValidateManifest(&man); err != nil {
		return Manifest{}, "", err
	}

	type entry struct {
		rel  string
		data []byte
		mode int64
	}
	var items []entry
	addFile := func(rel string, required bool, stripCR bool, mode int64) error {
		full := filepath.Join(srcDir, filepath.FromSlash(rel))
		info, err := os.Lstat(full)
		if errors.Is(err, os.ErrNotExist) {
			if required {
				return fmt.Errorf("missing required file %s", rel)
			}
			return nil
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%s must be a regular file", rel)
		}
		data, err := os.ReadFile(full)
		if err != nil {
			return err
		}
		if stripCR {
			data = bytes.ReplaceAll(data, []byte("\r"), nil)
			if len(bytes.TrimSpace(data)) == 0 {
				return fmt.Errorf("%s is empty", rel)
			}
		}
		if rel == "icon.png" {
			if len(data) > maxPluginIconBytes {
				return fmt.Errorf("icon.png exceeds %d bytes", maxPluginIconBytes)
			}
			if !bytes.HasPrefix(data, pngMagic) {
				return errors.New("icon.png is not a valid PNG file")
			}
		}
		items = append(items, entry{rel: rel, data: data, mode: mode})
		return nil
	}

	if err := addFile("manifest.json", true, false, 0o644); err != nil {
		return Manifest{}, "", err
	}
	if err := addFile("install.sh", true, true, 0o755); err != nil {
		return Manifest{}, "", err
	}
	if err := addFile("uninstall.sh", true, true, 0o755); err != nil {
		return Manifest{}, "", err
	}
	if err := addFile("upgrade.sh", false, true, 0o755); err != nil {
		return Manifest{}, "", err
	}
	if err := addFile("icon.png", false, false, 0o644); err != nil {
		return Manifest{}, "", err
	}

	filesRoot := filepath.Join(srcDir, "files")
	if fi, err := os.Lstat(filesRoot); err == nil {
		if !fi.IsDir() {
			return Manifest{}, "", errors.New("files must be a directory")
		}
		var total int64
		err := filepath.WalkDir(filesRoot, func(p string, d fs.DirEntry, werr error) error {
			if werr != nil {
				return werr
			}
			if p == filesRoot {
				return nil
			}
			if d.Type()&os.ModeSymlink != 0 {
				return fmt.Errorf("symlinks are not allowed in files/: %s", p)
			}
			if d.IsDir() {
				return nil
			}
			if !d.Type().IsRegular() {
				return fmt.Errorf("non-regular file in files/: %s", p)
			}
			rel, err := filepath.Rel(srcDir, p)
			if err != nil {
				return err
			}
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			total += int64(len(data))
			if total > maxPluginTotalBytes {
				return fmt.Errorf("files/ payload exceeds %d bytes", maxPluginTotalBytes)
			}
			mode := int64(0o644)
			if info, ierr := d.Info(); ierr == nil && info.Mode()&0o111 != 0 {
				mode = 0o755
			}
			items = append(items, entry{rel: filepath.ToSlash(rel), data: data, mode: mode})
			return nil
		})
		if err != nil {
			return Manifest{}, "", err
		}
	}

	slices.SortFunc(items, func(a, b entry) int { return strings.Compare(a.rel, b.rel) })
	var outBuf bytes.Buffer
	gz := gzip.NewWriter(&outBuf)
	tw := tar.NewWriter(gz)
	for _, it := range items {
		hdr := &tar.Header{
			Name:     it.rel,
			Mode:     it.mode,
			Size:     int64(len(it.data)),
			Typeflag: tar.TypeReg,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return Manifest{}, "", err
		}
		if _, err := tw.Write(it.data); err != nil {
			return Manifest{}, "", err
		}
	}
	if err := tw.Close(); err != nil {
		return Manifest{}, "", err
	}
	if err := gz.Close(); err != nil {
		return Manifest{}, "", err
	}
	raw := outBuf.Bytes()
	sum := sha256.Sum256(raw)
	if outPath != "" {
		if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
			return Manifest{}, "", err
		}
		if err := os.WriteFile(outPath, raw, 0o644); err != nil {
			return Manifest{}, "", err
		}
	}
	return man, hex.EncodeToString(sum[:]), nil
}

// UnpackArchive safely extracts a .pvmapp (.tar.gz) archive into dstDir,
// validating every entry path, file type, size cap, and manifest.json.
func UnpackArchive(archivePath, dstDir string) (Manifest, error) {
	f, err := os.Open(archivePath)
	if err != nil {
		return Manifest{}, err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return Manifest{}, fmt.Errorf("open .pvmapp gzip: %w", err)
	}
	defer gz.Close()

	if err := os.MkdirAll(dstDir, 0o700); err != nil {
		return Manifest{}, err
	}
	tr := tar.NewReader(gz)
	var total int64
	count := 0
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return Manifest{}, fmt.Errorf("read .pvmapp tar: %w", err)
		}
		count++
		if count > maxPluginFiles {
			return Manifest{}, fmt.Errorf("archive exceeds %d entries", maxPluginFiles)
		}
		clean := path.Clean(strings.TrimPrefix(hdr.Name, "./"))
		if clean == "." || clean == "" || strings.HasPrefix(clean, "/") || strings.HasPrefix(clean, "..") || strings.Contains(clean, "/../") || strings.ContainsRune(clean, '\\') {
			return Manifest{}, fmt.Errorf("invalid archive path %q", hdr.Name)
		}
		if hdr.Typeflag == tar.TypeDir {
			continue
		}
		if hdr.Typeflag != tar.TypeReg {
			return Manifest{}, fmt.Errorf("disallowed archive entry type %q for %s", hdr.Typeflag, clean)
		}
		allowed := clean == "manifest.json" || clean == "install.sh" || clean == "uninstall.sh" || clean == "upgrade.sh" || clean == "icon.png" || strings.HasPrefix(clean, "files/")
		if !allowed {
			return Manifest{}, fmt.Errorf("unexpected file %q in .pvmapp archive", clean)
		}
		if hdr.Size < 0 || total+hdr.Size > maxPluginTotalBytes {
			return Manifest{}, fmt.Errorf("archive exceeds %d bytes limit", maxPluginTotalBytes)
		}
		data, err := io.ReadAll(io.LimitReader(tr, maxPluginTotalBytes-total+1))
		if err != nil {
			return Manifest{}, err
		}
		total += int64(len(data))
		if total > maxPluginTotalBytes {
			return Manifest{}, fmt.Errorf("archive exceeds %d bytes limit", maxPluginTotalBytes)
		}
		if strings.HasSuffix(clean, ".sh") && !strings.HasPrefix(clean, "files/") {
			data = bytes.ReplaceAll(data, []byte("\r"), nil)
		}
		if clean == "icon.png" {
			if len(data) > maxPluginIconBytes || !bytes.HasPrefix(data, pngMagic) {
				return Manifest{}, errors.New("invalid icon.png in .pvmapp archive")
			}
		}
		target := filepath.Join(dstDir, filepath.FromSlash(clean))
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return Manifest{}, err
		}
		mode := os.FileMode(0o600)
		if strings.HasSuffix(clean, ".sh") {
			mode = 0o700
		}
		if err := os.WriteFile(target, data, mode); err != nil {
			return Manifest{}, err
		}
	}

	manBytes, err := os.ReadFile(filepath.Join(dstDir, "manifest.json"))
	if err != nil {
		return Manifest{}, fmt.Errorf("archive missing manifest.json: %w", err)
	}
	var man Manifest
	if err := json.Unmarshal(manBytes, &man); err != nil {
		return Manifest{}, fmt.Errorf("parse manifest.json: %w", err)
	}
	if err := ValidateManifest(&man); err != nil {
		return Manifest{}, err
	}
	for _, req := range []string{"install.sh", "uninstall.sh"} {
		b, err := os.ReadFile(filepath.Join(dstDir, req))
		if err != nil || len(bytes.TrimSpace(b)) == 0 {
			return Manifest{}, fmt.Errorf("archive missing or empty %s", req)
		}
	}
	return man, nil
}

func iconDataURLFromDir(dir string) string {
	b, err := os.ReadFile(filepath.Join(dir, "icon.png"))
	if err != nil || len(b) == 0 || len(b) > maxPluginIconBytes || !bytes.HasPrefix(b, pngMagic) {
		return ""
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(b)
}

func fileSHA256Hex(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

package image

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/huangzheng2016/pvm/internal/fsutil"
	"github.com/huangzheng2016/pvm/internal/qemu"
)

// CurrentRecipeVersion is bumped when the golden image baking recipe changes
// in a way that existing golden images would benefit from rebaking.
const CurrentRecipeVersion = 2

// Golden images are immutable assets: old versions are never modified in place.
type GoldenEntry struct {
	Version      int       `json:"version"`
	Distro       string    `json:"distro"`
	ImageVersion string    `json:"image_version"`
	File         string    `json:"file"` // relative to the golden dir
	BaseDigest   string    `json:"base_digest"`
	BuiltAt      time.Time `json:"built_at"`
	Packages     []string  `json:"packages"`
	// KernelArgs were in the build VM's grub when it was sealed, so clones
	// boot with them from the first boot.
	KernelArgs string `json:"kernel_args,omitempty"`
	// QEMUBuild is the build that baked the image, for diagnostics.
	QEMUBuild string `json:"qemu_build,omitempty"`
	// RecipeVersion records the golden recipe that produced this image.
	RecipeVersion int `json:"recipe_version,omitempty"`
}

// Outdated reports whether g was baked with an older recipe than CurrentRecipeVersion.
func (g *GoldenEntry) Outdated() bool {
	return g.RecipeVersion < CurrentRecipeVersion
}

// BootsWith reports whether clones of g boot with exactly the guest kernel
// args of want that pvm manages: every one of them, and no other.
func (g *GoldenEntry) BootsWith(want string) bool {
	have, w := strings.Fields(g.KernelArgs), strings.Fields(want)
	for _, a := range qemu.ManagedKernelArgs {
		if slices.Contains(have, a) != slices.Contains(w, a) {
			return false
		}
	}
	return true
}

func GoldenDir(imagesDir string) string { return filepath.Join(imagesDir, "golden") }

func goldenCatalogPath(imagesDir string) string {
	return filepath.Join(GoldenDir(imagesDir), "golden.json")
}

func goldenFileName(distro, imageVersion string, v int) string {
	return fmt.Sprintf("%s-%s-v%d.qcow2", distro, imageVersion, v)
}

type goldenCatalog struct {
	Entries []GoldenEntry `json:"entries"`
}

func loadGoldenCatalog(imagesDir string) (*goldenCatalog, error) {
	data, err := os.ReadFile(goldenCatalogPath(imagesDir))
	if os.IsNotExist(err) {
		return &goldenCatalog{}, nil
	}
	if err != nil {
		return nil, err
	}
	var c goldenCatalog
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("golden catalog: %w", err)
	}
	return &c, nil
}

func (c *goldenCatalog) save(imagesDir string) error {
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(GoldenDir(imagesDir), 0o755); err != nil {
		return err
	}
	return fsutil.AtomicWrite(goldenCatalogPath(imagesDir), data, 0o644)
}

func (c *goldenCatalog) match(distro, imageVersion string) []GoldenEntry {
	var out []GoldenEntry
	for _, e := range c.Entries {
		if e.Distro == distro && e.ImageVersion == imageVersion {
			out = append(out, e)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Version > out[j].Version })
	return out
}

func LatestGolden(imagesDir, distro, imageVersion string) (*GoldenEntry, error) {
	cat, err := loadGoldenCatalog(imagesDir)
	if err != nil {
		return nil, err
	}
	for _, e := range cat.match(distro, imageVersion) {
		if _, err := os.Stat(filepath.Join(GoldenDir(imagesDir), e.File)); err == nil {
			e := e
			return &e, nil
		} else if !os.IsNotExist(err) {
			return nil, fmt.Errorf("inspect golden image %s: %w", e.File, err)
		}
	}
	return nil, nil
}

func ListGolden(imagesDir string) ([]GoldenEntry, error) {
	cat, err := loadGoldenCatalog(imagesDir)
	if err != nil {
		return nil, err
	}
	out := cat.Entries
	sort.Slice(out, func(i, j int) bool {
		if out[i].Distro != out[j].Distro {
			return out[i].Distro < out[j].Distro
		}
		if out[i].ImageVersion != out[j].ImageVersion {
			return out[i].ImageVersion > out[j].ImageVersion
		}
		return out[i].Version > out[j].Version
	})
	return out, nil
}

// RemoveGolden deletes matching golden image entries (version == 0 matches all
// versions of distro:imageVersion) from disk and updates golden.json atomically.
func RemoveGolden(imagesDir, distro, imageVersion string, version int) ([]GoldenEntry, int64, error) {
	cat, err := loadGoldenCatalog(imagesDir)
	if err != nil {
		return nil, 0, err
	}
	var kept, removed []GoldenEntry
	for _, e := range cat.Entries {
		match := e.Distro == distro && e.ImageVersion == imageVersion && (version == 0 || e.Version == version)
		if match {
			removed = append(removed, e)
		} else {
			kept = append(kept, e)
		}
	}
	if len(removed) == 0 {
		return nil, 0, os.ErrNotExist
	}
	var reclaimed int64
	for _, e := range removed {
		p := filepath.Join(GoldenDir(imagesDir), e.File)
		if fi, err := os.Stat(p); err == nil {
			reclaimed += fi.Size()
		}
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			return nil, 0, fmt.Errorf("remove %s: %w", e.File, err)
		}
	}
	cat.Entries = kept
	if err := cat.save(imagesDir); err != nil {
		return nil, 0, err
	}
	return removed, reclaimed, nil
}

// RemoveBaseImage removes the cached base image for spec (distro:version) and
// any partial download sidecar.
func RemoveBaseImage(imagesDir, spec string) (string, int64, error) {
	ref, err := Resolve(spec)
	if err != nil {
		return "", 0, err
	}
	name := ref.FileName()
	p := filepath.Join(imagesDir, name)
	fi, err := os.Stat(p)
	if err != nil {
		return "", 0, err
	}
	size := fi.Size()
	if err := os.Remove(p); err != nil {
		return "", 0, err
	}
	_ = os.Remove(p + ".part")
	return name, size, nil
}

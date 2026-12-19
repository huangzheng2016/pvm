package image

import (
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
)

const (
	qcow2Magic          = "QFI\xfb"
	maxBackingFileBytes = 4096
)

// ReadQCOW2BackingFile parses a qcow2 v2+ header in pure Go and returns its
// backing file path, or "" if the file is not qcow2 or has no backing file.
func ReadQCOW2BackingFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	var hdr [24]byte
	if _, err := io.ReadFull(f, hdr[:]); err != nil {
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			return "", nil
		}
		return "", err
	}
	if string(hdr[0:4]) != qcow2Magic {
		return "", nil
	}
	ver := binary.BigEndian.Uint32(hdr[4:8])
	if ver < 2 {
		return "", nil
	}
	offset := binary.BigEndian.Uint64(hdr[8:16])
	size := binary.BigEndian.Uint32(hdr[16:20])
	if offset == 0 || size == 0 {
		return "", nil
	}
	if size > maxBackingFileBytes {
		size = maxBackingFileBytes
	}
	buf := make([]byte, size)
	if _, err := f.ReadAt(buf, int64(offset)); err != nil {
		return "", err
	}
	return strings.TrimRight(string(buf), "\x00"), nil
}

func normImagePath(p string) string {
	c := filepath.Clean(p)
	if abs, err := filepath.Abs(c); err == nil {
		c = abs
	}
	if runtime.GOOS == "windows" {
		return strings.ToLower(c)
	}
	return c
}

// FindImageUsers scans every *.qcow2 under vmsDir/<vmName>/ and walks each
// qcow2 backing chain to build a map of normalized backing file path -> sorted
// list of dependent VM names (including gateway VMs).
func FindImageUsers(vmsDir string) (map[string][]string, error) {
	users := map[string][]string{}
	entries, err := os.ReadDir(vmsDir)
	if os.IsNotExist(err) {
		return users, nil
	}
	if err != nil {
		return nil, err
	}
	addUser := func(imgPath, vmName string) {
		k := normImagePath(imgPath)
		if !slices.Contains(users[k], vmName) {
			users[k] = append(users[k], vmName)
		}
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		vmName := e.Name()
		vmDir := filepath.Join(vmsDir, vmName)
		files, err := os.ReadDir(vmDir)
		if err != nil {
			continue
		}
		for _, fe := range files {
			if fe.IsDir() || !strings.HasSuffix(strings.ToLower(fe.Name()), ".qcow2") {
				continue
			}
			cur := filepath.Join(vmDir, fe.Name())
			for depth := 0; depth < 8; depth++ {
				backing, err := ReadQCOW2BackingFile(cur)
				if err != nil || backing == "" {
					break
				}
				if !filepath.IsAbs(backing) {
					backing = filepath.Join(filepath.Dir(cur), backing)
				}
				addUser(backing, vmName)
				cur = backing
			}
		}
	}
	for k := range users {
		sort.Strings(users[k])
	}
	return users, nil
}

// ImageUsersForPath returns the sorted VM names referencing imgPath.
func ImageUsersForPath(users map[string][]string, imgPath string) []string {
	if len(users) == 0 {
		return nil
	}
	return users[normImagePath(imgPath)]
}

// PruneOrphans finds (and removes unless dryRun) unreferenced orphan files in
// the golden directory (*.qcow2 not in golden.json and not referenced by any VM,
// plus *.tmp files) and stale *.part/*.tmp files in imagesDir.
func PruneOrphans(imagesDir string, users map[string][]string, dryRun bool) ([]string, int64, error) {
	cat, err := loadGoldenCatalog(imagesDir)
	if err != nil {
		return nil, 0, err
	}
	known := map[string]bool{}
	for _, e := range cat.Entries {
		known[e.File] = true
	}
	var removed []string
	var bytes int64

	gdir := GoldenDir(imagesDir)
	if entries, err := os.ReadDir(gdir); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			name := e.Name()
			if name == "golden.json" {
				continue
			}
			full := filepath.Join(gdir, name)
			isTmp := strings.HasSuffix(name, ".tmp")
			isOrphanQcow := strings.HasSuffix(name, ".qcow2") && !known[name] && len(ImageUsersForPath(users, full)) == 0
			if !isTmp && !isOrphanQcow {
				continue
			}
			if fi, err := e.Info(); err == nil {
				bytes += fi.Size()
			}
			if !dryRun {
				if err := os.Remove(full); err != nil && !os.IsNotExist(err) {
					return removed, bytes, err
				}
			}
			removed = append(removed, filepath.Join("golden", name))
		}
	}
	if entries, err := os.ReadDir(imagesDir); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			name := e.Name()
			if !strings.HasSuffix(name, ".tmp") && !strings.HasSuffix(name, ".part") {
				continue
			}
			full := filepath.Join(imagesDir, name)
			if fi, err := e.Info(); err == nil {
				bytes += fi.Size()
			}
			if !dryRun {
				if err := os.Remove(full); err != nil && !os.IsNotExist(err) {
					return removed, bytes, err
				}
			}
			removed = append(removed, name)
		}
	}
	sort.Strings(removed)
	return removed, bytes, nil
}

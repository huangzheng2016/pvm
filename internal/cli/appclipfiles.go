package cli

import (
	"archive/tar"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"
)

// Files copied through the clipboard, either way, go as a tar of folders
// and regular files, bounded like the agent's maxClipFiles.
const (
	maxClipFiles   = 256 << 20
	maxClipEntries = 20000
)

// winReserved are names Windows does not allow for files.
var winReserved = map[string]bool{"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true, "COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true, "LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true}

// clipFileName checks a name from the VM's tar and returns it cleaned, or
// "" when it could leave the folder or is not a valid name on this host.
func clipFileName(name string) string {
	return clipFileNameFor(runtime.GOOS, name)
}

func clipFileNameFor(goos, name string) string {
	if goos == "windows" && strings.ContainsAny(name, `\:`) {
		return ""
	}
	p := path.Clean(strings.TrimPrefix(name, "./"))
	if p == "." || p == ".." || path.IsAbs(p) || strings.HasPrefix(p, "../") {
		return ""
	}
	for _, c := range strings.Split(p, "/") {
		if c == "" || c == "." || c == ".." {
			return ""
		}
		for _, r := range c {
			if unicode.IsControl(r) {
				return ""
			}
		}
		if goos == "windows" {
			if strings.ContainsAny(c, `<>"|?*`) || strings.HasSuffix(c, ".") || strings.HasSuffix(c, " ") {
				return ""
			}
			stem, _, _ := strings.Cut(c, ".")
			if winReserved[strings.ToUpper(stem)] {
				return ""
			}
		}
	}
	return p
}

// extractClipFiles unpacks the VM's tar into dir and returns its top
// level entries. It keeps only folders and regular files with valid
// names, reports the names it skips to skipped, and fails past
// maxClipFiles bytes or maxClipEntries entries.
func extractClipFiles(r io.Reader, dir string, skipped io.Writer) ([]string, error) {
	tr := tar.NewReader(r)
	var tops []string
	seen := map[string]bool{}
	var total int64
	for n := 0; ; n++ {
		hdr, err := tr.Next()
		if err == io.EOF {
			return tops, nil
		}
		if err != nil {
			return nil, err
		}
		if n >= maxClipEntries {
			return nil, fmt.Errorf("more than %d files", maxClipEntries)
		}
		if hdr.Typeflag != tar.TypeDir && hdr.Typeflag != tar.TypeReg {
			continue
		}
		name := clipFileName(hdr.Name)
		if name == "" {
			fmt.Fprintf(skipped, "skipped %q: not a valid file name on this host\n", hdr.Name)
			continue
		}
		dst := filepath.Join(dir, filepath.FromSlash(name))
		if hdr.Typeflag == tar.TypeDir {
			if err := os.MkdirAll(dst, 0o700); err != nil {
				return nil, err
			}
		} else {
			if total += hdr.Size; total > maxClipFiles {
				return nil, fmt.Errorf("the files are larger than %d MB; use a workspace", maxClipFiles>>20)
			}
			if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
				return nil, err
			}
			if _, serr := os.Lstat(dst); serr == nil {
				// Avoid failing the whole multi-file paste if a tar contains a duplicate entry.
				dirPart, basePart := filepath.Split(dst)
				stem, ext := splitFileStemExt(basePart)
				for k := 2; ; k++ {
					cand := filepath.Join(dirPart, fmt.Sprintf("%s (%d)%s", stem, k, ext))
					if _, err := os.Lstat(cand); os.IsNotExist(err) {
						dst = cand
						break
					}
				}
			}
			f, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
			if err != nil {
				return nil, err
			}
			_, err = io.CopyN(f, tr, hdr.Size)
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return nil, err
			}
			os.Chtimes(dst, hdr.ModTime, hdr.ModTime)
		}
		top, _, _ := strings.Cut(name, "/")
		if !seen[top] {
			seen[top] = true
			tops = append(tops, filepath.Join(dir, top))
		}
	}
}

func splitFileStemExt(name string) (string, string) {
	ext := path.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	if stem == "" {
		return name, ""
	}
	return stem, ext
}

// uniqueClipTopName returns a top-level archive name that does not collide
// case-insensitively with any earlier top-level entry in the same copy.
func uniqueClipTopName(base string, used map[string]bool) string {
	key := strings.ToLower(base)
	if !used[key] {
		used[key] = true
		return base
	}
	stem, ext := splitFileStemExt(base)
	for n := 2; ; n++ {
		cand := fmt.Sprintf("%s (%d)%s", stem, n, ext)
		ckey := strings.ToLower(cand)
		if !used[ckey] {
			used[ckey] = true
			return cand
		}
	}
}

// walkClipFiles calls fn for every folder and regular file under paths,
// with its name in the tar; links and other special files are left out.
func walkClipFiles(paths []string, fn func(name, p string, d fs.DirEntry) error) error {
	used := map[string]bool{}
	for _, top := range paths {
		base := uniqueClipTopName(filepath.Base(top), used)
		err := filepath.WalkDir(top, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !d.IsDir() && !d.Type().IsRegular() {
				return nil
			}
			rel, err := filepath.Rel(top, p)
			if err != nil {
				return err
			}
			name := base
			if rel != "." {
				name = base + "/" + filepath.ToSlash(rel)
			}
			return fn(name, p, d)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// checkClipFiles fails when paths hold more than the clipboard carries.
func checkClipFiles(paths []string) error {
	var total int64
	n := 0
	return walkClipFiles(paths, func(_, _ string, d fs.DirEntry) error {
		if n++; n > maxClipEntries {
			return fmt.Errorf("more than %d files", maxClipEntries)
		}
		if d.IsDir() {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		if total += fi.Size(); total > maxClipFiles {
			return fmt.Errorf("the copied files are larger than %d MB; use a workspace", maxClipFiles>>20)
		}
		return nil
	})
}

// writeClipFiles writes paths to w as a tar, as the agent's
// clipFilesScript unpacks it.
func writeClipFiles(w io.Writer, paths []string) error {
	tw := tar.NewWriter(w)
	err := walkClipFiles(paths, func(name, p string, d fs.DirEntry) error {
		fi, err := d.Info()
		if err != nil {
			return err
		}
		hdr := &tar.Header{Name: name, ModTime: fi.ModTime(), Mode: 0o644, Typeflag: tar.TypeReg, Size: fi.Size()}
		if d.IsDir() {
			hdr.Name, hdr.Mode, hdr.Typeflag, hdr.Size = name+"/", 0o755, tar.TypeDir, 0
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		// a file that grew since the header would break the tar
		_, err = io.CopyN(tw, f, fi.Size())
		return err
	})
	if err != nil {
		return err
	}
	return tw.Close()
}

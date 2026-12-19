//go:build !windows

package agent

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// maxClipFiles and maxClipEntries bound the files of one clipboard copy or
// window drop, either way.
const (
	maxClipFiles   = 256 << 20
	maxClipEntries = 20000
)

// clipFilesPy owns the clipboard with a list of files; see the file.
//
//go:embed clip_files.py
var clipFilesPy string

// clipFilesScript runs as the VM user with a tar of the host's copied
// files on stdin. It unpacks them under the user's cache, replacing the
// previous copy, and puts them on the clipboard.
const clipFilesScript = `set -e
base="$HOME/.cache/pvm/clipboard"
mkdir -p "$base"
find "$base" -mindepth 1 -maxdepth 1 -exec rm -rf {} +
d=$(mktemp -d "$base/XXXXXX")
tar -x -C "$d" --no-same-owner
set --
for f in "$d"/* "$d"/.[!.]* "$d"/..?*; do
  [ -e "$f" ] && set -- "$@" "$f"
done
[ $# -gt 0 ] || { echo "no files arrived" >&2; exit 1; }
exec python3 -c "$PVM_CLIP_FILES_PY" "$@"
`

// clipFilesTarPy writes a tar archive of sys.argv[1:] (files and folders) to
// stdout, skipping symlinks/special files, deduplicating colliding top-level
// basenames, and enforcing the size and entry count caps.
const clipFilesTarPy = `
import os, sys, tarfile

MAX_BYTES = 256 * 1024 * 1024
MAX_ENTRIES = 20000

def unique_name(name, used):
    key = name.lower()
    if key not in used:
        used.add(key)
        return name
    stem, ext = os.path.splitext(name)
    if stem == "" or name.startswith(".") and name.count(".") == 1:
        stem, ext = name, ""
    n = 2
    while True:
        cand = f"{stem} ({n}){ext}"
        if cand.lower() not in used:
            used.add(cand.lower())
            return cand
        n += 1

used = set()
entries = 0
total = 0

with tarfile.open(fileobj=sys.stdout.buffer, mode="w|") as tf:
    for top in sys.argv[1:]:
        if os.path.islink(top):
            continue
        base = unique_name(os.path.basename(top.rstrip("/")), used)
        if os.path.isdir(top):
            for root, dirs, files in os.walk(top):
                dirs[:] = sorted(d for d in dirs if not os.path.islink(os.path.join(root, d)))
                rel_root = os.path.relpath(root, top)
                arc_dir = base if rel_root == "." else base + "/" + rel_root.replace(os.sep, "/")
                entries += 1
                if entries > MAX_ENTRIES:
                    sys.exit("too many files")
                info = tf.gettarinfo(root, arcname=arc_dir)
                tf.addfile(info)
                for fn in sorted(files):
                    full = os.path.join(root, fn)
                    if os.path.islink(full) or not os.path.isfile(full):
                        continue
                    entries += 1
                    if entries > MAX_ENTRIES:
                        sys.exit("too many files")
                    st = os.stat(full)
                    total += st.st_size
                    if total > MAX_BYTES:
                        sys.exit("files too large")
                    arc = arc_dir + "/" + fn
                    info = tf.gettarinfo(full, arcname=arc)
                    with open(full, "rb") as f:
                        tf.addfile(info, f)
        elif os.path.isfile(top):
            entries += 1
            if entries > MAX_ENTRIES:
                sys.exit("too many files")
            st = os.stat(top)
            total += st.st_size
            if total > MAX_BYTES:
                sys.exit("files too large")
            info = tf.gettarinfo(top, arcname=base)
            with open(top, "rb") as f:
                tf.addfile(info, f)
`

// dropFilesExtractPy unpacks a tar stream of dropped files and folders into
// $HOME/Downloads without overwriting existing top-level entries, skipping
// symlinks, special files, and unsafe paths.
const dropFilesExtractPy = `
import os, posixpath, shutil, sys, tarfile

MAX_BYTES = 256 * 1024 * 1024
MAX_ENTRIES = 20000

def clean_rel(name):
    if "\x00" in name:
        return ""
    p = posixpath.normpath(name.lstrip("./") if name.startswith("./") else name)
    if p in ("", ".", "..") or p.startswith("/") or p.startswith("../"):
        return ""
    parts = p.split("/")
    if any(c in ("", ".", "..") for c in parts):
        return ""
    return p

def unique_dest(downloads, name):
    if not os.path.exists(os.path.join(downloads, name)):
        return name
    stem, ext = os.path.splitext(name)
    if stem == "" or (name.startswith(".") and name.count(".") == 1):
        stem, ext = name, ""
    n = 2
    while True:
        cand = f"{stem} ({n}){ext}"
        if not os.path.exists(os.path.join(downloads, cand)):
            return cand
        n += 1

downloads = os.path.join(os.path.expanduser("~"), "Downloads")
os.makedirs(downloads, exist_ok=True)
top_map = {}
entries = 0
total = 0

with tarfile.open(fileobj=sys.stdin.buffer, mode="r|") as tf:
    for m in tf:
        entries += 1
        if entries > MAX_ENTRIES:
            sys.exit("too many dropped files")
        if not (m.isdir() or m.isreg()):
            continue
        rel = clean_rel(m.name)
        if not rel:
            continue
        top, sep, rest = rel.partition("/")
        if top not in top_map:
            top_map[top] = unique_dest(downloads, top)
        mapped = top_map[top] + (sep + rest if sep else "")
        dst = os.path.join(downloads, mapped)
        if m.isdir():
            os.makedirs(dst, mode=0o755, exist_ok=True)
        else:
            total += m.size
            if total > MAX_BYTES:
                sys.exit("dropped files exceed 256 MB")
            os.makedirs(os.path.dirname(dst), mode=0o755, exist_ok=True)
            src = tf.extractfile(m)
            if src is None:
                continue
            with src, open(dst, "wb") as out:
                shutil.copyfileobj(src, out)
            try:
                os.utime(dst, (m.mtime, m.mtime))
            except OSError:
                pass
`

// clipFilesFingerprint hashes the selected paths and (for directories) their
// nested regular files and subfolders so edits inside a copied folder change
// the fingerprint.
func clipFilesFingerprint(paths []string) string {
	h := sha256.New()
	entries := 0
	for _, top := range paths {
		fmt.Fprintf(h, "%s\x00", top)
		fi, err := os.Lstat(top)
		if err != nil {
			continue
		}
		if !fi.IsDir() {
			fmt.Fprintf(h, "f %d %d\x00", fi.Size(), fi.ModTime().UnixNano())
			continue
		}
		_ = filepath.WalkDir(top, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if entries++; entries > maxClipEntries {
				return fs.SkipAll
			}
			if !d.IsDir() && !d.Type().IsRegular() {
				return nil
			}
			rel, rerr := filepath.Rel(top, p)
			if rerr != nil {
				return nil
			}
			if info, ierr := d.Info(); ierr == nil {
				fmt.Fprintf(h, "%s %v %d %d\x00", rel, d.IsDir(), info.Size(), info.ModTime().UnixNano())
			}
			return nil
		})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// clipFilesSource sends the files on uid's clipboard to the host. It
// first writes a line with a fingerprint of the files, empty when the
// clipboard holds none, then waits for one byte from the host: 'y' asks
// for the files as a tar, anything else ends the stream, so the host
// skips files it already holds. Files that came from the host are not
// offered back.
func clipFilesSource(uid int, display string) (io.ReadWriteCloser, error) {
	u, err := clipUser(uid)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := asUser(ctx, u, display, nil, "sh", "-c", "xclip -selection clipboard -o -t x-special/gnome-copied-files 2>/dev/null || xclip -selection clipboard -o -t text/uri-list 2>/dev/null || true").Output()
	if err != nil {
		return nil, fmt.Errorf("read clipboard: %w", err)
	}
	paths := clipFilePaths(string(out), filepath.Join(u.HomeDir, ".cache", "pvm", "clipboard"))
	key := ""
	if len(paths) > 0 {
		key = clipFilesFingerprint(paths)
	}
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	go func() {
		defer inR.Close()
		if _, err := io.WriteString(outW, key+"\n"); err != nil || key == "" {
			outW.Close()
			return
		}
		var b [1]byte
		if _, err := io.ReadFull(inR, b[:]); err != nil || b[0] != 'y' {
			outW.Close()
			return
		}
		go io.Copy(io.Discard, inR)
		args := append([]string{"python3", "-c", clipFilesTarPy}, paths...)
		cmd := asUser(context.Background(), u, display, nil, args...)
		cmd.Stdout = outW
		outW.CloseWithError(cmd.Run())
	}()
	return &echoConn{r: outR, w: inW}, nil
}

// dropFilesSink unpacks a tar stream of host-dropped files and folders into
// uid's ~/Downloads directory without overwriting existing entries.
func dropFilesSink(uid int) (io.ReadWriteCloser, error) {
	u, err := clipUser(uid)
	if err != nil {
		return nil, err
	}
	cmd := asUser(context.Background(), u, appDisplay, nil, "python3", "-c", dropFilesExtractPy)
	r, w := io.Pipe()
	cmd.Stdin = io.LimitReader(r, maxClipFiles)
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start drop extractor: %w", err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait(); r.Close() }()
	return &clipConn{w: w, done: done, closed: make(chan struct{})}, nil
}

// clipFilePaths returns the local files of a gnome-copied-files or
// uri-list selection, leaving out those under skip.
func clipFilePaths(sel, skip string) []string {
	var paths []string
	for _, line := range strings.Split(sel, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "file://") {
			continue
		}
		u, err := url.Parse(line)
		if err != nil || (u.Host != "" && u.Host != "localhost") {
			continue
		}
		p := path.Clean(u.Path)
		if !path.IsAbs(p) || p == "/" || p == skip || strings.HasPrefix(p, skip+"/") {
			continue
		}
		paths = append(paths, p)
	}
	return paths
}

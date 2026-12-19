package cli

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"

	"github.com/huangzheng2016/pvm/internal/daemon"
	"github.com/huangzheng2016/pvm/internal/paths"
	"github.com/huangzheng2016/pvm/internal/workspace"
)

// resolveVM fills in the VM name a command was given without. The cwd's
// workspace wins: the folder a person stands in already says which VM
// they mean, and one dir can only be inside one checkout at a time.
// The default VM (`pvm default`) follows, then the only user VM.
//
// It returns ws and rel when the cwd lies inside a workspace, so callers
// that land the user in a shell (`pvm ssh`) can start there.
func resolveVM(c *daemon.Client, p *paths.Paths, explicit string) (name string, ws *workspace.Workspace, rel string, err error) {
	if explicit != "" {
		if ws, rel = cwdWorkspace(p); ws != nil {
			if ws.VM != explicit {
				ws, rel = nil, ""
			}
		}
		return explicit, ws, rel, nil
	}
	if ws, rel = cwdWorkspace(p); ws != nil {
		if ws.VM != "" {
			if err := checkVMMatch(c, ws); err != nil {
				return "", nil, "", err
			}
			fmt.Fprintf(os.Stderr, "pvm: using vm %s (workspace %s)\n", ws.VM, ws.ID)
			return ws.VM, ws, rel, nil
		}
	}
	var infos []vmInfoView
	if err := c.Get("/v1/vms", &infos); err != nil {
		return "", nil, "", err
	}
	var names []string
	for _, in := range infos {
		if in.Spec.Role != "gateway" && !strings.HasPrefix(in.Spec.Name, "bake-") {
			names = append(names, in.Spec.Name)
		}
	}
	sort.Strings(names)
	defVM, err := effectiveDefaultVM(p)
	if err != nil {
		return "", nil, "", err
	}
	if defVM != "" {
		// Falling back to another VM would run the command on a machine
		// the user did not choose.
		if !slices.Contains(names, defVM) {
			return "", nil, "", fmt.Errorf("default vm %s does not exist; choose another with `pvm default <vm>` or clear it with `pvm default --clear`", defVM)
		}
		fmt.Fprintf(os.Stderr, "pvm: using the default vm, %s\n", defVM)
		return defVM, ws, rel, nil
	}
	switch len(names) {
	case 1:
		fmt.Fprintf(os.Stderr, "pvm: using the only vm, %s\n", names[0])
		return names[0], ws, rel, nil
	case 0:
		return "", nil, "", fmt.Errorf("no vm yet; create one with `pvm create dev1`")
	}
	hint := "several vms and no workspace here; name one: " + strings.Join(names, ", ")
	if ws != nil {
		hint = fmt.Sprintf("workspace %s has no vm recorded; name one: %s", ws.ID, strings.Join(names, ", "))
	}
	return "", nil, "", fmt.Errorf("%s", hint)
}

// cwdWorkspace returns the innermost workspace containing the current
// directory and the path relative to it, slash-separated.
func cwdWorkspace(p *paths.Paths) (*workspace.Workspace, string) {
	cwd, err := os.Getwd()
	if err != nil {
		return nil, ""
	}
	all, err := workspace.NewStore(p).List()
	if err != nil {
		return nil, ""
	}
	if best, rel := bestWorkspace(all, cwd, func(s string) string { return s }); best != nil {
		return best, rel
	}
	// Symlinked directories (such as /tmp on macOS) differ lexically from
	// their real paths; resolve both sides when the fast path missed.
	realCwd, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return nil, ""
	}
	return bestWorkspace(all, realCwd, func(s string) string {
		real, err := filepath.EvalSymlinks(s)
		if err != nil {
			return ""
		}
		return real
	})
}

// bestWorkspace runs the exact-case pass before the case-folding pass so
// case-sensitive filesystems never confuse Web with web; Windows and
// default macOS volumes also accept case-insensitive paths when nothing
// matches exactly.
func bestWorkspace(all []*workspace.Workspace, cwd string, rootOf func(string) string) (*workspace.Workspace, string) {
	var best *workspace.Workspace
	bestRel := ""
	bestLen := -1
	for _, fold := range []bool{false, runtime.GOOS != "linux"} {
		for _, ws := range all {
			root := rootOf(ws.HostPath)
			if root == "" {
				continue
			}
			rel, ok := relInside(root, cwd, fold)
			if !ok {
				continue
			}
			if len(root) > bestLen {
				best, bestRel, bestLen = ws, rel, len(root)
			}
		}
		if best != nil || !fold {
			break
		}
	}
	return best, bestRel
}

// relInside reports whether p is root or below it and returns the
// relative path using p's own spelling. With fold, a case-insensitive
// match keeps the directory names the user typed. The root itself is "".
func relInside(root, p string, fold bool) (string, bool) {
	root = filepath.Clean(root)
	p = filepath.Clean(p)
	if root == p {
		return "", true
	}
	if p == string(filepath.Separator) || len(p) <= len(root) {
		return "", false
	}
	prefix := p[:len(root)]
	if fold {
		if !strings.EqualFold(prefix, root) {
			return "", false
		}
	} else if prefix != root {
		return "", false
	}
	sep := p[len(root)]
	if sep != filepath.Separator {
		return "", false
	}
	return filepath.ToSlash(p[len(root)+1:]), true
}

// checkVMMatch reports a workspace whose VM no longer exists instead of
// quietly using another VM: the folder says which machine holds that
// tree, and guessing would point the command at the wrong one.
func checkVMMatch(c *daemon.Client, ws *workspace.Workspace) error {
	var info vmInfoView
	if err := c.Get("/v1/vms/"+url.PathEscape(ws.VM), &info); err != nil {
		return fmt.Errorf("workspace %s belongs to vm %s, which the daemon does not know: %v\nrecreate it or remove the workspace (`pvm workspace rm %s -y`)", ws.ID, ws.VM, err, ws.ID)
	}
	return nil
}

// guestDir is the directory a command should start in: the workspace's
// guest path plus the cwd's offset. ok is false outside a workspace.
func guestDir(ws *workspace.Workspace, rel string) (string, bool) {
	if ws == nil || ws.GuestPath == "" {
		return "", false
	}
	if rel == "" {
		return ws.GuestPath, true
	}
	return ws.GuestPath + "/" + rel, true
}

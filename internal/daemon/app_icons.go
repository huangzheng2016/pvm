package daemon

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/huangzheng2016/pvm/internal/fsutil"
	"github.com/huangzheng2016/pvm/internal/vm"
)

// appIconsPy finds the icons of programs in the guest; see the file.
//
//go:embed app_icons.py
var appIconsPy string

// appIconLimit is the largest icon file taken from a guest.
const appIconLimit = 256 * 1024

// appIconMax is how many programs one request may ask about.
const appIconMax = 64

// appIconProgram is a program name an icon may be asked for: the first
// word of a command, without a path.
var appIconProgram = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$`)

// appIcon is an icon read from a guest.
type appIcon struct {
	Type string `json:"type"` // image/png or image/svg+xml
	Data []byte `json:"data"`
}

// appIcons maps a program to its icon; nil records that the guest had
// none, so a stopped VM answers without asking again.
type appIcons map[string]*appIcon

func (s *Server) appIconsFile(name string) string {
	return filepath.Join(s.appDir(name), "icons.json")
}

func (s *Server) loadAppIcons(name string) (appIcons, error) {
	raw, err := os.ReadFile(s.appIconsFile(name))
	if errors.Is(err, os.ErrNotExist) {
		return appIcons{}, nil
	}
	if err != nil {
		return nil, err
	}
	icons := appIcons{}
	if err := json.Unmarshal(raw, &icons); err != nil {
		return nil, fmt.Errorf("app icons of %s: %w", name, err)
	}
	return icons, nil
}

func (s *Server) saveAppIcons(name string, icons appIcons) error {
	if err := os.MkdirAll(s.appDir(name), 0o700); err != nil {
		return err
	}
	raw, err := json.Marshal(icons)
	if err != nil {
		return err
	}
	return fsutil.AtomicWrite(s.appIconsFile(name), raw, 0o600)
}

// validIcon reports whether data is what its type says: the guest is not
// trusted to say so. The page shows icons only as images, where an SVG
// runs no script and loads nothing.
func validIcon(typ string, data []byte) bool {
	if len(data) == 0 || len(data) > appIconLimit {
		return false
	}
	switch typ {
	case "image/png":
		return bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n"))
	case "image/svg+xml":
		head := data[:min(len(data), 4096)]
		return bytes.Contains(head, []byte("<svg"))
	}
	return false
}

// parseAppIcons reads the output of app_icons.py for the programs asked
// about; anything else in it is dropped.
func parseAppIcons(out string, asked []string) appIcons {
	icons := appIcons{}
	for _, l := range strings.Split(out, "\n") {
		f := strings.Fields(l)
		if len(f) != 3 || !slices.Contains(asked, f[0]) {
			continue
		}
		data, err := base64.StdEncoding.DecodeString(f[2])
		if err != nil || !validIcon(f[1], data) {
			continue
		}
		icons[f[0]] = &appIcon{Type: f[1], Data: data}
	}
	return icons
}

// readAppIcons answers with the icons of the programs asked about. A
// running VM is asked again, as programs come and go; a stopped one, or
// one whose guest does not answer, gives what was last seen.
func (s *Server) readAppIcons(ctx context.Context, spec *vm.Spec, programs []string) (appIcons, error) {
	lock := s.appLock(spec.Name)
	lock.Lock()
	defer lock.Unlock()
	icons, err := s.loadAppIcons(spec.Name)
	if err != nil {
		return nil, err
	}
	run, err := s.instance(spec).Running()
	if err == nil && run != nil {
		cmd := "python3 - " + strings.Join(programs, " ")
		out, err := s.guestRunInputCtx(ctx, spec, cmd, appIconsPy)
		if err != nil {
			log.Printf("app icons of %s: %v", spec.Name, err)
		} else {
			found := parseAppIcons(out, programs)
			changed := false
			for _, p := range programs {
				was, seen := icons[p]
				if !seen || !sameIcon(was, found[p]) {
					icons[p], changed = found[p], true
				}
			}
			if changed {
				if err := s.saveAppIcons(spec.Name, icons); err != nil {
					return nil, err
				}
			}
		}
	}
	out := appIcons{}
	for _, p := range programs {
		if icons[p] != nil {
			out[p] = icons[p]
		}
	}
	return out, nil
}

func sameIcon(a, b *appIcon) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Type == b.Type && bytes.Equal(a.Data, b.Data)
}

func (s *Server) handleAppIcons(w http.ResponseWriter, r *http.Request) {
	spec, err := s.getSpec(r.PathValue("name"))
	if err != nil {
		writeErr(w, 404, err)
		return
	}
	programs := r.URL.Query()["program"]
	if len(programs) == 0 || len(programs) > appIconMax {
		writeErr(w, 400, fmt.Errorf("ask for 1 to %d programs", appIconMax))
		return
	}
	for _, p := range programs {
		if !appIconProgram.MatchString(p) {
			writeErr(w, 400, fmt.Errorf("invalid program name %q", p))
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	icons, err := s.readAppIcons(ctx, spec, programs)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, icons)
}

//go:build desktop && windows

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	ole "github.com/go-ole/go-ole"
	"github.com/go-ole/go-ole/oleutil"
	syswin "golang.org/x/sys/windows"

	"github.com/huangzheng2016/pvm/internal/desktop"
)

// links makes and reads shortcut files with the shell's own WScript.Shell
// object, which writes them as Explorer does.
type links struct{}

var _ desktop.LinkSystem = links{}

func (links) Folder(place string) (string, error) {
	switch place {
	case desktop.PlaceDesktop:
		return syswin.KnownFolderPath(syswin.FOLDERID_Desktop, 0)
	case desktop.PlaceStart:
		dir, err := syswin.KnownFolderPath(syswin.FOLDERID_Programs, 0)
		if err != nil {
			return "", err
		}
		return filepath.Join(dir, "PVM apps"), nil
	}
	return "", fmt.Errorf("invalid place %q", place)
}

func (links) FileName(_, base, _ string) string { return base + ".lnk" }

func (links) IconExt() string { return ".ico" }

func (links) Executable() (string, error) { return os.Executable() }

func (links) Owns(_ string, l desktop.Link, args string) bool {
	return strings.EqualFold(filepath.Base(l.Target), "pvm-desktop.exe") && l.Args == args
}

func (links) Remove(path string) error { return os.Remove(path) }

func (links) Write(path string, l desktop.Link) error {
	return withShortcut(path, func(sc *ole.IDispatch) error {
		for _, p := range []struct{ name, value string }{
			{"TargetPath", l.Target},
			{"Arguments", l.Args},
			{"IconLocation", l.Icon + ",0"},
			{"WorkingDirectory", l.WorkDir},
			{"Description", l.Description},
		} {
			if _, err := oleutil.PutProperty(sc, p.name, p.value); err != nil {
				return fmt.Errorf("%s: %w", p.name, err)
			}
		}
		_, err := oleutil.CallMethod(sc, "Save")
		return err
	})
}

func (links) Read(path string) (desktop.Link, error) {
	// CreateShortcut opens an empty one for a missing file
	if _, err := os.Stat(path); err != nil {
		return desktop.Link{}, err
	}
	var l desktop.Link
	err := withShortcut(path, func(sc *ole.IDispatch) error {
		for _, p := range []struct {
			name string
			to   *string
		}{{"TargetPath", &l.Target}, {"Arguments", &l.Args}} {
			v, err := oleutil.GetProperty(sc, p.name)
			if err != nil {
				return fmt.Errorf("%s: %w", p.name, err)
			}
			*p.to = v.ToString()
			v.Clear()
		}
		return nil
	})
	return l, err
}

// withShortcut runs f on the WScript.Shell shortcut object of path, on a
// thread of its own that COM is set up for.
func withShortcut(path string, f func(*ole.IDispatch) error) error {
	done := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		if err := ole.CoInitializeEx(0, ole.COINIT_APARTMENTTHREADED); err != nil {
			var oe *ole.OleError
			// S_FALSE: already set up on this thread
			if !errors.As(err, &oe) || oe.Code() != 1 {
				done <- fmt.Errorf("COM: %w", err)
				return
			}
		}
		defer ole.CoUninitialize()
		unknown, err := oleutil.CreateObject("WScript.Shell")
		if err != nil {
			done <- fmt.Errorf("WScript.Shell: %w", err)
			return
		}
		defer unknown.Release()
		shell, err := unknown.QueryInterface(ole.IID_IDispatch)
		if err != nil {
			done <- err
			return
		}
		defer shell.Release()
		v, err := oleutil.CallMethod(shell, "CreateShortcut", path)
		if err != nil {
			done <- fmt.Errorf("CreateShortcut: %w", err)
			return
		}
		sc := v.ToIDispatch()
		defer sc.Release()
		done <- f(sc)
	}()
	return <-done
}

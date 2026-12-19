//go:build desktop

// pvm-desktop is the graphical app: a native webview window over
// internal/desktop.
package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync/atomic"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/logger"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/huangzheng2016/pvm/internal/desktop"
	"github.com/huangzheng2016/pvm/internal/paths"
	"github.com/huangzheng2016/pvm/internal/shellenv"
)

// quiet drops the toolkit's log. On a failed call Wails logs the whole
// call message, and the arguments of "add exit" hold the token.
type quiet struct{}

func (quiet) Print(string)   {}
func (quiet) Trace(string)   {}
func (quiet) Debug(string)   {}
func (quiet) Info(string)    {}
func (quiet) Warning(string) {}
func (quiet) Error(string)   {}
func (quiet) Fatal(string)   { os.Exit(1) }

var _ logger.Logger = quiet{}

// the window's context exists only once it has started
var window atomic.Pointer[context.Context]

// the window's smallest size, which a launch card goes below
const (
	minWidth  = 500
	minHeight = 540
)

func main() {
	if err := run(); err != nil {
		fatal(err)
	}
}

func run() error {
	platformInit()
	shellenv.Warm()
	p, err := paths.Default()
	if err == nil {
		err = p.Ensure()
	}
	if err != nil {
		return fmt.Errorf("pvm data folder: %w", err)
	}

	app := desktop.New(p, desktop.Options{
		Emit: func(event string, data any) {
			if ctx := window.Load(); ctx != nil {
				runtime.EventsEmit(*ctx, event, data)
			}
		},
		PickFolder: func() (string, error) {
			ctx := window.Load()
			if ctx == nil {
				return "", nil
			}
			return runtime.OpenDirectoryDialog(*ctx, runtime.OpenDialogOptions{Title: "Choose a folder"})
		},
		PickFile: func(title, pattern string) (string, error) {
			ctx := window.Load()
			if ctx == nil {
				return "", nil
			}
			return runtime.OpenFileDialog(*ctx, runtime.OpenDialogOptions{Title: title, Filters: []runtime.FileFilter{{DisplayName: pattern, Pattern: pattern}}})
		},
		SaveFile: func(name string) (string, error) {
			ctx := window.Load()
			if ctx == nil {
				return "", nil
			}
			return runtime.SaveFileDialog(*ctx, runtime.SaveDialogOptions{DefaultFilename: name})
		},
		Links: newLinks(),
		Card:  newCard(),
		Quit: func() {
			if ctx := window.Load(); ctx != nil {
				runtime.Quit(*ctx)
			}
		},
	})
	// a shortcut that started the app opens its program; the window
	// stays out of the way unless there is something to ask
	launch := false
	if key, ok := desktop.LaunchArg(os.Args[1:]); ok {
		desktop.QueueLaunch(app, key)
		launch = true
	}
	if dir, ok := desktop.WorkspaceArg(os.Args[1:]); ok {
		desktop.QueueWorkspace(app, dir)
	}

	opts := &options.App{
		Title:       "PVM Desktop",
		Width:       1100,
		Height:      720,
		MinWidth:    minWidth,
		MinHeight:   minHeight,
		AssetServer: &assetserver.Options{Assets: assets},
		Logger:      quiet{},
		// the single-instance lock is held by now, so no other app is
		// in the middle of `pvm exit add`
		OnStartup: func(ctx context.Context) {
			window.Store(&ctx)
			desktop.RemoveTokenFiles(p)
			if exe, err := os.Executable(); err == nil {
				platformOnStartup(exe)
			}
			go desktop.WatchDaemon(ctx, app)
		},
		// Closing ends the app with the command of the current step still
		// running and the steps after it never run, so the user decides.
		OnBeforeClose: func(ctx context.Context) bool {
			tasks := desktop.RunningTasks(app)
			if len(tasks) == 0 {
				return false
			}
			answer, err := runtime.MessageDialog(ctx, runtime.MessageDialogOptions{
				Type:  runtime.QuestionDialog,
				Title: "PVM Desktop is still working",
				Message: "Still running: " + strings.Join(tasks, ", ") + ".\n\n" +
					"If you close now, the pvm command that is running finishes on its own, the steps after it are not run, and nothing reports the result.\n\nClose anyway?",
				DefaultButton: "No",
			})
			return err == nil && answer != "Yes"
		},
		OnShutdown: func(context.Context) { desktop.CleanupTokenFiles(app) },
		Bind:       []any{app},
		SingleInstanceLock: &options.SingleInstanceLock{
			UniqueId: "com.huangzheng2016.pvm.desktop",
			OnSecondInstanceLaunch: func(second options.SecondInstanceData) {
				if key, ok := desktop.LaunchArg(second.Args); ok {
					desktop.QueueLaunch(app, key)
					return
				}
				if dir, ok := desktop.WorkspaceArg(second.Args); ok {
					desktop.QueueWorkspace(app, dir)
				}
				if ctx := window.Load(); ctx != nil {
					runtime.WindowUnminimise(*ctx)
					runtime.WindowShow(*ctx)
				}
			},
		},
	}
	configureWindow(opts, launch, p)
	return wails.Run(opts)
}

//go:build desktop && darwin

package main

import (
	"fmt"
	"os"

	"github.com/wailsapp/wails/v2/pkg/menu"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/mac"
	"github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/huangzheng2016/pvm/internal/desktop"
	"github.com/huangzheng2016/pvm/internal/paths"
)

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "pvm-desktop:", err)
	if ctx := window.Load(); ctx != nil {
		_, _ = runtime.MessageDialog(*ctx, runtime.MessageDialogOptions{
			Type:    runtime.ErrorDialog,
			Title:   "PVM Desktop",
			Message: err.Error(),
		})
	}
	os.Exit(1)
}

func platformInit()            {}
func platformOnStartup(string) {}

func newLinks() desktop.LinkSystem { return links{} }

func newCard() desktop.CardWindow {
	return &wailsCard{minWidth: minWidth, minHeight: minHeight}
}

func configureWindow(opts *options.App, launch bool, _ *paths.Paths) {
	// Wails v2 does not implement options.Minimised on macOS.
	if launch {
		opts.StartHidden = true
	}
	opts.Frameless = false
	opts.Mac = &mac.Options{TitleBar: mac.TitleBarHiddenInset()}
	opts.Menu = menu.NewMenuFromItems(menu.AppMenu(), menu.EditMenu())
}

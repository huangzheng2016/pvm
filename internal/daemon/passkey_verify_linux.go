//go:build linux

package daemon

import (
	"context"
	"errors"
	"os"
	"os/exec"

	"github.com/huangzheng2016/pvm/internal/fido2"
)

func hostVerifyPasskey(ctx context.Context, req fido2.VerifyRequest) (bool, error) {
	if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		return false, errors.New("no graphical session available for host passkey verification")
	}
	title, msg := formatPasskeyPrompt(req)
	if bin, err := exec.LookPath("zenity"); err == nil {
		cmd := exec.CommandContext(ctx, bin, "--question", "--default-cancel", "--no-markup", "--title", title, "--text", msg)
		if err := cmd.Run(); err != nil {
			return false, nil
		}
		return true, nil
	}
	if bin, err := exec.LookPath("kdialog"); err == nil {
		cmd := exec.CommandContext(ctx, bin, "--title", title, "--warningyesno", msg)
		if err := cmd.Run(); err != nil {
			return false, nil
		}
		return true, nil
	}
	return false, errors.New("neither zenity nor kdialog is installed for host passkey verification")
}

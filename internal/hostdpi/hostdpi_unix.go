//go:build !windows

package hostdpi

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// DisplayScale returns the host display scale factor on Unix hosts.
// macOS Quartz/Retina manages HiDPI backing stores at 96-DPI logical coordinates.
func DisplayScale() float64 {
	if runtime.GOOS == "darwin" {
		return 1
	}
	for _, key := range []string{"GDK_DPI_SCALE", "GDK_SCALE", "QT_SCALE_FACTOR"} {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			if f, err := strconv.ParseFloat(v, 64); err == nil {
				return NormalizeScale(f)
			}
		}
	}
	if os.Getenv("DISPLAY") == "" {
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "xrdb", "-query").Output()
	if err != nil {
		return 1
	}
	return parseXrdbDPI(string(out))
}

func parseXrdbDPI(out string) float64 {
	for _, line := range strings.Split(out, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok || strings.TrimSpace(k) != "Xft.dpi" {
			continue
		}
		if dpi, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil && dpi > 0 {
			return NormalizeScale(dpi / 96.0)
		}
	}
	return 1
}

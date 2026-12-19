//go:build !windows

package cli

import "os"

func enableVT(f *os.File) bool { return f != nil && isTTY(f) }

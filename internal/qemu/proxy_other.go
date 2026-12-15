//go:build !windows && !darwin

package qemu

func systemProxy() (string, bool) { return "", false }

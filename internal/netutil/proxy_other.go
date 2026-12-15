//go:build !darwin && !windows

package netutil

func loadSystemProxy() SystemProxy { return SystemProxy{} }

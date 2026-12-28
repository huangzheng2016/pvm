//go:build !windows

package qemu

// HostGPUSupported reports whether pvm sets Windows DirectX GPU preferences.
func HostGPUSupported() bool { return false }

// SyncExeHostGPU is a no-op off Windows.
func SyncExeHostGPU(exePath, mode string) error { return nil }

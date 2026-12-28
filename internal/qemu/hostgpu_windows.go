//go:build windows

package qemu

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows/registry"
)

const directXUserGPUPrefsKey = `Software\Microsoft\DirectX\UserGpuPreferences`

// HostGPUSupported reports whether pvm sets Windows DirectX GPU preferences.
func HostGPUSupported() bool { return true }

// SyncExeHostGPU writes or clears the DXGI GpuPreference entry for exePath
// under HKCU\Software\Microsoft\DirectX\UserGpuPreferences.
func SyncExeHostGPU(exePath, mode string) error {
	if exePath == "" || mode == "" {
		return nil
	}
	clean := filepath.Clean(exePath)
	targets := []string{clean}
	if real, err := filepath.EvalSymlinks(clean); err == nil {
		realClean := filepath.Clean(real)
		if !strings.EqualFold(realClean, clean) {
			targets = append(targets, realClean)
		}
	}
	for _, target := range targets {
		existing, existed, err := readUserGPUPref(target)
		if err != nil {
			return fmt.Errorf("read GPU preference for %s: %w", target, err)
		}
		next, keep := updateUserGPUPreferenceValue(existing, mode)
		if !keep {
			if !existed {
				continue
			}
			k, err := registry.OpenKey(registry.CURRENT_USER, directXUserGPUPrefsKey, registry.SET_VALUE)
			if err != nil {
				if errors.Is(err, registry.ErrNotExist) {
					continue
				}
				return fmt.Errorf("open GPU preferences key: %w", err)
			}
			delErr := k.DeleteValue(target)
			_ = k.Close()
			if delErr != nil && !errors.Is(delErr, registry.ErrNotExist) {
				return fmt.Errorf("delete GPU preference for %s: %w", target, delErr)
			}
			continue
		}
		if existed && existing == next {
			continue
		}
		k, _, err := registry.CreateKey(registry.CURRENT_USER, directXUserGPUPrefsKey, registry.QUERY_VALUE|registry.SET_VALUE)
		if err != nil {
			return fmt.Errorf("create GPU preferences key: %w", err)
		}
		setErr := k.SetStringValue(target, next)
		_ = k.Close()
		if setErr != nil {
			return fmt.Errorf("write GPU preference for %s: %w", target, setErr)
		}
	}
	return nil
}

func readUserGPUPref(target string) (val string, exists bool, err error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, directXUserGPUPrefsKey, registry.QUERY_VALUE)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return "", false, nil
		}
		return "", false, err
	}
	defer k.Close()
	val, _, err = k.GetStringValue(target)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return "", false, nil
		}
		return "", false, err
	}
	return val, true, nil
}

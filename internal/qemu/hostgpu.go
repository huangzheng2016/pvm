package qemu

import "strings"

const (
	HostGPUIGPU   = "igpu"
	HostGPUDGPU   = "dgpu"
	HostGPUSystem = "system"
)

// updateUserGPUPreferenceValue updates the semicolon-delimited Windows
// DirectX UserGpuPreferences string for mode while preserving unrelated
// entries. keep is false when mode is system and no other entries remain.
func updateUserGPUPreferenceValue(existing, mode string) (next string, keep bool) {
	var parts []string
	for _, raw := range strings.Split(existing, ";") {
		seg := strings.TrimSpace(raw)
		if seg == "" {
			continue
		}
		if strings.HasPrefix(strings.ToLower(seg), "gpupreference=") {
			continue
		}
		parts = append(parts, seg)
	}
	switch mode {
	case "", HostGPUIGPU:
		parts = append(parts, "GpuPreference=1")
	case HostGPUDGPU:
		parts = append(parts, "GpuPreference=2")
	case HostGPUSystem:
		if len(parts) == 0 {
			return "", false
		}
	default:
		parts = append(parts, "GpuPreference=1")
	}
	return strings.Join(parts, ";") + ";", true
}

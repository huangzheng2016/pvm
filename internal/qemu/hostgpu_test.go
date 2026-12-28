package qemu

import "testing"

func TestUpdateUserGPUPreferenceValue(t *testing.T) {
	for _, tc := range []struct {
		name, existing, mode, want string
		wantKeep                   bool
	}{
		{"empty igpu", "", HostGPUIGPU, "GpuPreference=1;", true},
		{"empty default", "", "", "GpuPreference=1;", true},
		{"empty dgpu", "", HostGPUDGPU, "GpuPreference=2;", true},
		{"empty system", "", HostGPUSystem, "", false},
		{"replace dgpu with igpu", "GpuPreference=2;", HostGPUIGPU, "GpuPreference=1;", true},
		{"preserve other keys igpu", "AutoHDREnable=2097;GpuPreference=2;", HostGPUIGPU, "AutoHDREnable=2097;GpuPreference=1;", true},
		{"preserve other keys system", "AutoHDREnable=2097;GpuPreference=1;", HostGPUSystem, "AutoHDREnable=2097;", true},
		{"system removes sole pref", "GpuPreference=1;", HostGPUSystem, "", false},
		{"case insensitive pref", "AutoHDREnable=2097;gpupreference=0;", HostGPUDGPU, "AutoHDREnable=2097;GpuPreference=2;", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, keep := updateUserGPUPreferenceValue(tc.existing, tc.mode)
			if got != tc.want || keep != tc.wantKeep {
				t.Fatalf("updateUserGPUPreferenceValue(%q, %q) = (%q, %v), want (%q, %v)", tc.existing, tc.mode, got, keep, tc.want, tc.wantKeep)
			}
		})
	}
}

package daemon

import (
	"github.com/huangzheng2016/pvm/internal/qemu"
	"github.com/huangzheng2016/pvm/internal/vm"
)

// Motion is whether apps in a VM animate: system follows the host's own
// setting (Windows: Animation effects; macOS: Reduce motion), reduce and
// full set it. Unset, a VM on the compatible CPU of WHPX, which runs
// slower, reduces, and every other VM follows the host; default picks
// that again.
var motionModes = []string{"default", "system", "reduce", "full"}

// motionView is the motion part of the app config: the setting
// (default when none was chosen) and what it is for this VM now.
func (s *Server) motionView(spec *vm.Spec, st *appState) map[string]any {
	set := st.Motion
	if set == "" {
		set = "default"
	}
	return map[string]any{"motion": set, "motion_mode": s.motionMode(spec, st)}
}

// motionMode is the VM's motion setting, or its default.
func (s *Server) motionMode(spec *vm.Spec, st *appState) string {
	if st.Motion != "" {
		return st.Motion
	}
	if s.compatCPU(spec) {
		return "reduce"
	}
	return "system"
}

// reducedMotion reports whether apps started in the VM now reduce motion.
func (s *Server) reducedMotion(spec *vm.Spec, st *appState) bool {
	switch s.motionMode(spec, st) {
	case "reduce":
		return true
	case "full":
		return false
	}
	return hostReducedMotion()
}

// compatCPU reports whether the VM runs, or will run, the compatible CPU
// of WHPX rather than PerfVM.
func (s *Server) compatCPU(spec *vm.Spec) bool {
	tc, accel, err := s.qemuFor(spec)
	if err != nil || accel != qemu.AccelWHPX {
		return false
	}
	prof, err := s.cpuProfile(spec, tc, accel)
	return err == nil && !prof.PerfVM
}

// appMotion is the launch script's part for motion: GTK reads
// gtk-enable-animations from the user's settings.ini on the app display,
// whose settings manager (Xpra) does not send that key, and GTK, Firefox,
// Chromium and Electron derive prefers-reduced-motion from it. Chromium
// also takes --force-prefers-reduced-motion, as an Electron app may not
// read GTK's settings. Only that one key of settings.ini changes. The
// VM's own desktops keep theirs: xfsettingsd sends it there.
func appMotion(reduced bool) string {
	value, flag := "true", ""
	if reduced {
		value, flag = "false", "--force-prefers-reduced-motion"
	}
	return `motion=
[ -n "$chromium" ] && motion=` + shellQuote(flag) + `
for v in 3.0 4.0; do
  f="$HOME/.config/gtk-$v/settings.ini"
  mkdir -p "${f%/*}"
  touch "$f"
  # the key right under [Settings], any old one dropped; a section when
  # there is none; written aside and renamed, so a failure leaves the file
  awk -v line="gtk-enable-animations=` + value + `" '
    /^gtk-enable-animations=/ { next }
    { print }
    /^\[Settings\]/ && !done { print line; done = 1 }
    END { if (!done) { print "[Settings]"; print line } }
  ' "$f" > "$f.pvm"
  mv -f "$f.pvm" "$f"
done
`
}

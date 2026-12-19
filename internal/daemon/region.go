package daemon

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/huangzheng2016/pvm/internal/exit"
	"github.com/huangzheng2016/pvm/internal/tunnel"
	"github.com/huangzheng2016/pvm/internal/vm"
)

// Preserve the create-time baseline so a later --via direct can restore it.
func (s *Server) applyRegionProfile(spec *vm.Spec, via string) string {
	dir := filepath.Join(s.P.Home, "exits")
	entry, err := exit.LoadEntry(dir, via)
	if err != nil {
		return ""
	}
	// Manual tz wins; then the zone of the exit's public IP, sampled
	// through the exit; then the cached zone; then the exit host's own
	// zone from a throwaway enroll, revoked immediately. A learned zone
	// is cached back into the entry for next time.
	tz, locale := entry.TZ, entry.Locale
	if tz == "" {
		if geo := s.exitGeoTZ(via); geo != "" {
			tz = geo
			if entry.AutoTZ != geo {
				entry.AutoTZ = geo
				if err := exit.SaveEntry(dir, entry); err != nil {
					return fmt.Sprintf("learned auto tz %s but entry save failed: %v", tz, err)
				}
			}
		}
	}
	if tz == "" {
		tz = entry.AutoTZ
	}
	if tz == "" {
		tz = s.probeSuggestedTZ(entry)
		if tz != "" {
			entry.AutoTZ = tz
			if err := exit.SaveEntry(dir, entry); err != nil {
				return fmt.Sprintf("learned auto tz %s but entry save failed: %v", tz, err)
			}
		}
	}
	if tz == "" && locale == "" {
		return ""
	}
	if tz == "" {
		tz = "UTC"
	}
	if locale == "" {
		locale = "en_US.UTF-8"
	}
	if spec.PrevTZ == "" {
		// First route into a region: remember what the guest had.
		// timedated caches the pre-cloud-init zone for the whole boot,
		// so read /etc/localtime instead of timedatectl, with an
		// /etc/timezone fallback.
		curTZ, err1 := s.regionSSH(spec, `z=$(readlink /etc/localtime 2>/dev/null); z=${z##*/zoneinfo/}; if [ -z "$z" ] && [ -f /etc/timezone ]; then z=$(cat /etc/timezone); fi; echo "$z"`)
		curLocale, err2 := s.regionSSH(spec, `grep -E '^(export )?LANG=' /etc/default/locale /etc/profile.d/pvm-locale.sh 2>/dev/null | tail -1 | sed 's/^export //' | cut -d= -f2`)
		if err := errors.Join(err1, err2); err != nil {
			return fmt.Sprintf("region profile for %q pending (vm unreachable via ssh: %v): tz=%s locale=%s", via, err, tz, locale)
		}
		tz0 := strings.TrimSpace(curTZ)
		if tz0 == "" {
			tz0 = "UTC"
		}
		loc0 := strings.TrimSpace(curLocale)
		if loc0 == "" {
			loc0 = "en_US.UTF-8"
		}
		if tz0 != tz || loc0 != locale {
			spec.PrevTZ = tz0
			spec.PrevLocale = loc0
			if err := spec.Save(s.P); err != nil {
				return fmt.Sprintf("region profile applied in guest but spec save failed: %v", err)
			}
		}
	}
	return s.setGuestRegion(spec, tz, locale)
}

// applyPendingRegion sets the timezone/locale that belong to the VM's own
// exit once the guest answers ssh, for a route switched while the VM was
// stopped. The mark stays on failure, so the next start tries again.
func (s *Server) applyPendingRegion(spec *vm.Spec) error {
	via := ""
	if cl := s.Clusters.Get(spec.ClusterID); cl != nil {
		via = cl.VMExits[spec.Name]
	}
	var note string
	if regionVia := s.regionExit(via); regionVia == "" {
		note = s.restoreRegion(spec)
	} else {
		note = s.applyRegionProfile(spec, regionVia)
	}
	if note != "" && !strings.HasPrefix(note, "region applied") {
		return fmt.Errorf("timezone/locale for route %s not set: %s", routeExitLabel(via), note)
	}
	spec.RegionPending = false
	if err := spec.Save(s.P); err != nil {
		spec.RegionPending = true
		return fmt.Errorf("save %s spec: %w", spec.Name, err)
	}
	s.cacheSpec(spec)
	return nil
}

func (s *Server) restoreRegion(spec *vm.Spec) string {
	if spec.PrevTZ == "" && spec.PrevLocale == "" {
		return ""
	}
	tz, locale := spec.PrevTZ, spec.PrevLocale
	if tz == "" {
		tz = spec.TZ
	}
	if tz == "" {
		tz = "UTC"
	}
	if locale == "" {
		locale = spec.Locale
	}
	if locale == "" {
		locale = "en_US.UTF-8"
	}
	note := s.setGuestRegion(spec, tz, locale)
	if strings.HasPrefix(note, "region applied") {
		// Only drop the rollback baseline once the restore really took;
		// a failed restore keeps PrevTZ/PrevLocale so a later --via direct
		// can retry instead of losing the pre-route values.
		spec.PrevTZ, spec.PrevLocale = "", ""
	}
	if err := spec.Save(s.P); err != nil && !strings.HasPrefix(note, "region apply failed") {
		note = fmt.Sprintf("region restored in guest but spec save failed: %v", err)
	}
	return note
}

// exitGeoTZ is the timezone of the exit's public IP, sampled from the
// gateway through the exit, so it matches what sites see; empty when the
// probe fails or the zone is unusable.
func (s *Server) exitGeoTZ(name string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	res, err := s.probeExitEgress(ctx, name)
	if err != nil || res.Geo == nil || vm.ValidateTZ(res.Geo.Timezone) != nil {
		return ""
	}
	return res.Geo.Timezone
}

func (s *Server) probeSuggestedTZ(entry *exit.Entry) string {
	if entry.IsWARP() {
		return ""
	}
	priv, err := tunnel.GenerateKey()
	if err != nil {
		return ""
	}
	pub, err := tunnel.PublicKey(priv)
	if err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cl := exit.NewClient(entry.Server, entry.Token, entry.Fingerprint)
	resp, err := cl.Enroll(ctx, pub, "pvm-tzprobe", entry.Transport)
	if err != nil {
		return ""
	}
	if resp.TunnelIP != "" {
		_ = cl.DeletePeer(ctx, resp.TunnelIP)
	}
	return resp.SuggestedTZ
}

func (s *Server) setGuestRegion(spec *vm.Spec, tz, locale string) string {
	if err := vm.ValidateTZ(tz); err != nil {
		return fmt.Sprintf("skip region apply: %v", err)
	}
	if _, err := vm.NormalizeLocale(locale); err != nil {
		return fmt.Sprintf("skip region apply: %v", err)
	}
	cmds := []string{
		fmt.Sprintf("sudo timedatectl set-timezone %s", tz),
		fmt.Sprintf("sudo locale-gen %s", locale),
		fmt.Sprintf("sudo update-locale LANG=%s", locale),
		// /etc/environment covers sessions that skip PAM locale.
		fmt.Sprintf("grep -q '^LANG=' /etc/environment && sudo sed -i 's/^LANG=.*/LANG=%s/' /etc/environment || echo 'LANG=%s' | sudo tee -a /etc/environment", locale, locale),
	}
	for _, c := range cmds {
		if out, err := s.regionSSH(spec, c); err != nil {
			return fmt.Sprintf("region apply failed at %q: %v (%s)", c, err, strings.TrimSpace(out))
		}
	}
	return fmt.Sprintf("region applied: tz=%s locale=%s", tz, locale)
}

// regionSSHTimeout bounds each region command including its retries.
var regionSSHTimeout = 2 * time.Minute

// regionSSH retries transient ssh failures: a route switch applies the
// region right after the restart, while cloud-init and the agent install
// can still bounce sshd.
func (s *Server) regionSSH(spec *vm.Spec, cmd string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), regionSSHTimeout)
	defer cancel()
	var out string
	err := retryTransientSSH(ctx, func() error {
		var err error
		out, err = s.sshRunCtx(ctx, spec, cmd)
		return err
	})
	return out, err
}

// regionRetryable reports a region note left by an ssh failure, which a
// later start can still fix; invalid values would fail the same way again.
func regionRetryable(note string) bool {
	return strings.HasPrefix(note, "region profile for ") || strings.HasPrefix(note, "region apply failed")
}

// Guest-provided timezone strings must be validated before embedding them in shell commands.
func sanitizeTZ(out string) string {
	tz := ""
	for line := range strings.Lines(out) {
		tz = strings.TrimSpace(line)
		if tz != "" {
			break
		}
	}
	if err := vm.ValidateTZ(tz); err != nil {
		return "UTC"
	}
	return tz
}

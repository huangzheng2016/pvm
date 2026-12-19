package vm

import (
	"fmt"
	"runtime"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	MountProfileCoherent  = "coherent"
	MountProfileReadahead = "readahead"
)

type GuestMount struct {
	Tag      string
	Host     string
	Guest    string
	Profile  string `json:"profile,omitempty"`
	ReadOnly bool   `json:"read_only,omitempty"`
}

func GuestMountOptions(profile string) (string, error) {
	profile, err := NormalizeMountProfile(profile)
	if err != nil {
		return "", err
	}
	options := "trans=virtio,version=9p2000.L,access=any"
	switch profile {
	case MountProfileCoherent:
		return options + ",cache=none,msize=262144", nil
	case MountProfileReadahead:
		return options + ",cache=readahead,msize=1048576", nil
	default:
		panic("unreachable mount profile")
	}
}

func userData(spec *Spec, sshPub string, mounts []GuestMount) ([]byte, error) {
	if err := ValidateSpec(spec, mounts); err != nil {
		return nil, err
	}
	locale := spec.Locale
	if locale == "" {
		locale = "en_US.UTF-8"
	}
	if _, err := NormalizeLocale(locale); err != nil {
		return nil, err
	}
	tz := spec.TZ
	if tz != "" {
		if err := ValidateTZ(tz); err != nil {
			return nil, err
		}
	}
	shareOptions, err := GuestMountOptions(MountProfileCoherent)
	if err != nil {
		return nil, err
	}
	var fstab []string
	var runcmd []string
	if spec.ShareMode != ShareNone && spec.Role != "gateway" {
		fstab = []string{
			fmt.Sprintf("pvmshare /share 9p %s,rw,_netdev,nofail 0 0", shareOptions),
		}
		runcmd = []string{
			"mkdir -p /share",
			fmt.Sprintf("mountpoint -q /share || mount -t 9p -o %s pvmshare /share", shareOptions),
		}
	}
	for _, m := range mounts {
		options, err := GuestMountOptions(m.Profile)
		if err != nil {
			return nil, err
		}
		access := "rw"
		if m.ReadOnly {
			access = "ro"
		}
		options += "," + access
		fstab = append(fstab, fmt.Sprintf("%s %s 9p %s,_netdev,nofail 0 0", m.Tag, m.Guest, options))
		runcmd = append(runcmd,
			"mkdir -p "+m.Guest,
			fmt.Sprintf("mountpoint -q %s || mount -t 9p -o %s %s %s", m.Guest, options, m.Tag, m.Guest),
		)
	}

	doc := map[string]any{
		"hostname":   spec.Name,
		"fqdn":       spec.Name + ".pvm.internal",
		"ssh_pwauth": false,
		// Neutral default: a plain US-English Ubuntu, not the C.UTF-8
		// cloud-image fallback.
		"locale": "en_US.UTF-8",
	}
	loc := locale
	if loc == "" {
		loc = "en_US.UTF-8"
	}
	if strings.HasPrefix(spec.Image, "debian") {
		// debian's locale-gen ignores locale-name arguments: uncomment in
		// locale.gen first, otherwise the locale module fails the boot.
		doc["bootcmd"] = []string{fmt.Sprintf("sed -i 's/^# *%s UTF-8/%s UTF-8/' /etc/locale.gen && locale-gen", loc, loc)}
	} else if locale != "" {
		doc["bootcmd"] = []string{fmt.Sprintf("locale-gen %s || true", locale)}
	}
	if locale != "" {
		doc["locale"] = locale
	}
	if tz != "" {
		doc["timezone"] = tz
	}
	// The daemon uploads pvm's agent from its embedded asset, so neither base
	// nor golden VMs need an apt transaction before they can become ready.
	doc["package_update"] = false
	if spec.Golden > 0 {
		runcmd = append(runcmd, "systemctl enable --now docker")
	}
	runcmd = append(runcmd, reloadSSHDCmd)
	doc["runcmd"] = runcmd
	groups := []string{"sudo"}
	if spec.Golden > 0 {
		groups = append(groups, "docker")
	}
	user := map[string]any{
		"name":                spec.User,
		"groups":              groups,
		"shell":               "/bin/bash",
		"sudo":                "ALL=(ALL) NOPASSWD:ALL",
		"lock_passwd":         true,
		"uid":                 spec.GuestUID,
		"ssh_authorized_keys": []string{strings.TrimSpace(sshPub)},
	}
	doc["users"] = []map[string]any{user}
	writeFiles := []map[string]any{{
		"path":    "/etc/fstab",
		"append":  true,
		"content": strings.Join(fstab, "\n") + "\n",
	}, sshdMaxStartupsFile()}
	// Git identity is written only when explicitly requested at create
	// time; the host's ~/.gitconfig is never consulted or propagated
	// (it leaks into Claude Code's gitStatus session context). Written as
	// a file, never via shell.
	if spec.GitEmail != "" {
		content := fmt.Sprintf("[user]\n\temail = %s\n", spec.GitEmail)
		if spec.GitName != "" {
			content += fmt.Sprintf("\tname = %s\n", spec.GitName)
		}
		writeFiles = append(writeFiles, map[string]any{
			"path":        "/home/" + spec.User + "/.gitconfig",
			"owner":       spec.User + ":" + spec.User,
			"permissions": "0644",
			"content":     content,
		})
	}
	if f := grubKernelArgsFile(spec); f != nil {
		writeFiles = append(writeFiles, f)
		rc, _ := doc["runcmd"].([]string)
		doc["runcmd"] = append([]string{"update-grub"}, rc...)
	}
	doc["write_files"] = writeFiles
	out, err := yaml.Marshal(doc)
	if err != nil {
		return nil, err
	}
	return append([]byte("#cloud-config\n"), out...), nil
}

func metaData(spec *Spec) []byte {
	return []byte(fmt.Sprintf("instance-id: pvm-%s\nlocal-hostname: %s\n", spec.Name, spec.Name))
}

const reloadSSHDCmd = "systemctl reload ssh.service || systemctl reload sshd.service || true"

func sshdMaxStartupsFile() map[string]any {
	return map[string]any{
		"path":        "/etc/ssh/sshd_config.d/10-pvm-max-startups.conf",
		"permissions": "0644",
		"content":     "MaxStartups 64:30:128\n",
	}
}

// GrubKernelArgsPath is the grub drop-in that carries a guest's kernel args.
const GrubKernelArgsPath = "/etc/default/grub.d/99-pvm-kernel-args.cfg"

// GrubKernelArgsContent is the drop-in's content for args.
func GrubKernelArgsContent(args string) string {
	return fmt.Sprintf("GRUB_CMDLINE_LINUX_DEFAULT=\"$GRUB_CMDLINE_LINUX_DEFAULT %s\"\n", args)
}

// grubKernelArgsFile is the grub drop-in carrying spec.KernelArgs; nil
// when the accelerator needs none.
func grubKernelArgsFile(spec *Spec) map[string]any {
	if spec.KernelArgs == "" {
		return nil
	}
	return map[string]any{
		"path":        GrubKernelArgsPath,
		"permissions": "0644",
		"content":     GrubKernelArgsContent(spec.KernelArgs),
	}
}

const (
	// GatewayCloudInitNetCfgPath disables cloud-init netplan regeneration so
	// PCI slot shifts cannot leave a stale set-name rule renaming the live
	// SLIRP uplink mid-boot.
	GatewayCloudInitNetCfgPath    = "/etc/cloud/cloud.cfg.d/99-pvm-network.cfg"
	GatewayCloudInitNetCfgContent = "network: {config: disabled}\n"

	// GatewayUplinkNetworkPath configures the gateway's SLIRP uplink by its
	// fixed QEMU default MAC regardless of PCI slot name.
	GatewayUplinkNetworkPath    = "/etc/systemd/network/05-pvm-uplink.network"
	GatewayUplinkNetworkContent = "[Match]\nMACAddress=52:54:00:12:34:56\n\n[Network]\nDHCP=ipv4\nIPv6AcceptRA=no\n\n[DHCPv4]\nRouteMetric=100\n"

	// GatewayClusterLinksNetworkPath keeps hot-plugged VM NICs unmanaged by
	// systemd-networkd so dracut's catch-all DHCP rule does not run on them or
	// stall systemd-networkd-wait-online.
	GatewayClusterLinksNetworkPath    = "/etc/systemd/network/20-pvm-cluster-links.network"
	GatewayClusterLinksNetworkContent = "[Match]\nType=ether\nKind=!*\n\n[Link]\nUnmanaged=yes\nRequiredForOnline=no\n"

	GatewayServiceUnitPath    = "/etc/systemd/system/pvm-gateway.service"
	GatewayServiceUnitContent = `[Unit]
Description=pvm gateway agent
After=network.target

[Service]
ExecStart=/usr/local/bin/pvm-gateway -config /etc/pvm/gateway.json
Restart=always
RestartSec=3

[Install]
WantedBy=multi-user.target
`

	GatewayNetplanCleanupCmd = "rm -f /etc/netplan/50-cloud-init.yaml /run/systemd/network/10-netplan-*.link /run/systemd/network/10-netplan-*.network /run/systemd/generator.late/systemd-networkd-wait-online.service.d/10-netplan.conf"
)

func gatewayUserData(spec *Spec, sshPub string) ([]byte, error) {
	if err := ValidateKernelArgs(spec.KernelArgs); err != nil {
		return nil, err
	}
	doc := map[string]any{
		"hostname":       spec.Name,
		"ssh_pwauth":     false,
		"package_update": false,
		"runcmd": []string{
			"install -d -m 0700 /etc/pvm",
			"printf 'net.ipv4.ip_forward=1\\nnet.ipv4.conf.all.rp_filter=2\\nnet.ipv4.conf.default.rp_filter=2\\nnet.ipv6.conf.all.disable_ipv6=1\\n' > /etc/sysctl.d/99-pvm.conf",
			"sysctl --system",
			GatewayNetplanCleanupCmd,
			"networkctl reload || true",
			"systemctl daemon-reload",
			"systemctl enable pvm-gateway.service",
			reloadSSHDCmd,
		},
		"users": []map[string]any{{
			"name":                spec.User,
			"groups":              []string{"sudo"},
			"shell":               "/bin/bash",
			"sudo":                "ALL=(ALL) NOPASSWD:ALL",
			"lock_passwd":         true,
			"uid":                 spec.GuestUID,
			"ssh_authorized_keys": []string{strings.TrimSpace(sshPub)},
		}},
		"write_files": []map[string]any{
			{
				"path":        GatewayServiceUnitPath,
				"content":     GatewayServiceUnitContent,
				"permissions": "0644",
			},
			sshdMaxStartupsFile(),
			{
				"path":        GatewayCloudInitNetCfgPath,
				"content":     GatewayCloudInitNetCfgContent,
				"permissions": "0644",
			},
			{
				"path":        GatewayUplinkNetworkPath,
				"content":     GatewayUplinkNetworkContent,
				"permissions": "0644",
			},
			{
				"path":        GatewayClusterLinksNetworkPath,
				"content":     GatewayClusterLinksNetworkContent,
				"permissions": "0644",
			},
		},
	}
	if runtime.GOOS == "windows" {
		doc["write_files"] = append(doc["write_files"].([]map[string]any), map[string]any{
			"path":        "/etc/systemd/resolved.conf.d/pvm-upstream.conf",
			"content":     fmt.Sprintf("[Resolve]\nDNS=100.99.%d.1\n", spec.ClusterID),
			"permissions": "0644",
		})
	}
	if f := grubKernelArgsFile(spec); f != nil {
		doc["write_files"] = append(doc["write_files"].([]map[string]any), f)
		rc, _ := doc["runcmd"].([]string)
		doc["runcmd"] = append([]string{"update-grub"}, rc...)
	}
	out, err := yaml.Marshal(doc)
	if err != nil {
		return nil, err
	}
	return append([]byte("#cloud-config\n"), out...), nil
}

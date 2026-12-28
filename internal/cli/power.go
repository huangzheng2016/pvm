package cli

import (
	"fmt"
	"net/url"
	"os"
	"runtime"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/huangzheng2016/pvm/internal/config"
	"github.com/huangzheng2016/pvm/internal/daemon"
	"github.com/huangzheng2016/pvm/internal/paths"
	"github.com/huangzheng2016/pvm/internal/qemu"
)

// CmdAutostart lists or sets which VMs start when the daemon starts at
// login: pvm autostart [<vm> on|off].
func CmdAutostart(args []string) int {
	if len(args) != 0 && len(args) != 2 || len(args) == 2 && args[1] != "on" && args[1] != "off" {
		return fatalf("usage: pvm autostart [<vm> on|off]")
	}
	p, err := mustPaths()
	if err != nil {
		return fatalf("%v", err)
	}
	c, err := ensureDaemon(p)
	if err != nil {
		return fatalf("%v", err)
	}
	if len(args) == 2 {
		var out struct {
			Autostart bool `json:"autostart"`
		}
		if err := c.Post("/v1/vms/"+url.PathEscape(args[0])+"/autostart", map[string]any{"on": args[1] == "on"}, &out); err != nil {
			return fatalf("%v", err)
		}
		if !out.Autostart {
			fmt.Printf("%s no longer starts at login\n", args[0])
			return 0
		}
		msg := fmt.Sprintf("%s starts when the daemon starts at login", args[0])
		if qemu.PowerSupported() {
			msg += ", in eco until it is ready"
		}
		fmt.Println(msg)
		warnLoginService(p)
		return 0
	}
	var infos []vmInfoView
	if err := c.Get("/v1/vms", &infos); err != nil {
		return fatalf("%v", err)
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "VM\tAUTOSTART")
	any := false
	for _, in := range infos {
		if in.Spec.Role == "gateway" {
			continue
		}
		state := "off"
		if in.Spec.Autostart {
			state, any = "on", true
		}
		fmt.Fprintf(tw, "%s\t%s\n", in.Spec.Name, state)
	}
	tw.Flush()
	if any {
		warnLoginService(p)
	}
	return 0
}

// warnLoginService says when the login service will not start the
// autostart VMs.
func warnLoginService(p *paths.Paths) {
	st, err := daemon.ServiceAtLogin(p)
	if err != nil {
		return
	}
	switch st {
	case daemon.ServiceNone:
		fmt.Fprintln(os.Stderr, "pvm: the daemon does not start at login, so nothing starts then; turn it on with `pvm daemon install`")
	case daemon.ServiceOld:
		fmt.Fprintln(os.Stderr, "pvm: the login service predates autostart and starts no VMs; update it with `pvm daemon install`")
	}
}

// CmdPower shows or sets how pvm schedules VMs by load: pvm power
// [auto|off].
func CmdPower(args []string) int {
	if len(args) > 1 || len(args) == 1 && args[0] != "auto" && args[0] != "off" {
		return fatalf("usage: pvm power [auto|off]")
	}
	p, err := mustPaths()
	if err != nil {
		return fatalf("%v", err)
	}
	if len(args) == 1 {
		if !qemu.PowerSupported() {
			fmt.Println("power: only native Windows schedules VMs by load; this host always runs VMs at full speed (config.yaml unchanged)")
			return 0
		}
		mode := args[0]
		if mode == "auto" {
			// auto is the default: drop the key
			mode = ""
		}
		if err := config.SetPower(p.ConfigFile(), mode); err != nil {
			return fatalf("%v", err)
		}
	}
	cfg, err := config.Load(p.ConfigFile())
	if err != nil {
		return fatalf("%v", err)
	}
	switch {
	case !qemu.PowerSupported():
		fmt.Printf("power: %s; this host does not schedule VMs by load (only Windows does)\n", powerSetting(cfg))
	case cfg.PowerAuto():
		fmt.Println("power: auto; idle VMs and gateways run in eco, busy ones in perf (pvm ls shows which)")
		if cores, err := qemu.HostCPUs(); err == nil && cores.Hybrid() {
			fmt.Printf("  %d performance and %d efficiency logical processors\n", len(cores.Perf), len(cores.Eff))
		}
	default:
		fmt.Println("power: off; every VM runs at full speed")
	}
	if len(args) == 1 && runtime.GOOS == "windows" {
		fmt.Println("the daemon applies it within a few seconds")
	}
	return 0
}

// CmdHostGPU shows or sets the Windows DirectX GPU preference for QEMU and
// Xpra: pvm host-gpu [igpu|dgpu|system].
func CmdHostGPU(args []string) int {
	if len(args) > 1 || (len(args) == 1 && args[0] != qemu.HostGPUIGPU && args[0] != qemu.HostGPUDGPU && args[0] != qemu.HostGPUSystem) {
		return fatalf("usage: pvm host-gpu [igpu|dgpu|system]")
	}
	p, err := mustPaths()
	if err != nil {
		return fatalf("%v", err)
	}
	if len(args) == 1 {
		if !qemu.HostGPUSupported() {
			fmt.Println("host-gpu: only native Windows sets DirectX GPU preferences (config.yaml unchanged)")
			return 0
		}
		mode := args[0]
		if err := config.SetHostGPU(p.ConfigFile(), mode); err != nil {
			return fatalf("%v", err)
		}
		syncHostGPUBinaries(p, mode)
	}
	cfg, err := config.Load(p.ConfigFile())
	if err != nil {
		return fatalf("%v", err)
	}
	mode := cfg.EffectiveHostGPU()
	switch {
	case !qemu.HostGPUSupported():
		fmt.Printf("host-gpu: %s; this host does not set DirectX GPU preferences (only Windows does)\n", mode)
	case mode == qemu.HostGPUIGPU:
		fmt.Println("host-gpu: igpu; qemu and xpra prefer the power-saving GPU (integrated GPU) on Windows")
	case mode == qemu.HostGPUDGPU:
		fmt.Println("host-gpu: dgpu; qemu and xpra prefer the high-performance GPU (discrete GPU) on Windows")
	default:
		fmt.Println("host-gpu: system; qemu and xpra leave GPU selection to Windows")
	}
	if len(args) == 1 && qemu.HostGPUSupported() {
		if vms := runningVirglVMs(p); len(vms) > 0 {
			fmt.Printf("running with virgl (stop and start to use the new host GPU): %s\n", strings.Join(vms, ", "))
		}
	}
	return 0
}

func syncHostGPUBinaries(p *paths.Paths, mode string) {
	if st, err := qemu.LoadState(p); err == nil {
		for _, b := range st.Builds {
			if b.System != "" {
				if err := qemu.SyncExeHostGPU(b.System, mode); err != nil {
					fmt.Fprintf(os.Stderr, "pvm: set host GPU preference for %s: %v\n", b.System, err)
				}
			}
		}
	}
	if client, err := locateXpraClient(); err == nil {
		if err := qemu.SyncExeHostGPU(client, mode); err != nil {
			fmt.Fprintf(os.Stderr, "pvm: set host GPU preference for %s: %v\n", client, err)
		}
	}
}

func runningVirglVMs(p *paths.Paths) []string {
	c := daemon.NewClient(p)
	if !c.Healthy() {
		return nil
	}
	var infos []vmInfoView
	if err := c.Get("/v1/vms", &infos); err != nil {
		return nil
	}
	var out []string
	for _, in := range infos {
		if in.Running && in.Spec.Virgl {
			out = append(out, in.Spec.Name)
		}
	}
	sort.Strings(out)
	return out
}

func powerSetting(cfg *config.Config) string {
	if cfg.PowerAuto() {
		return "auto"
	}
	return "off"
}

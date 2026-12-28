package main

import (
	"fmt"
	"os"

	"github.com/huangzheng2016/pvm/internal/buildinfo"
	"github.com/huangzheng2016/pvm/internal/cli"
)

const usage = `pvm %s - Personal Virtual Machine (PVM): isolated Linux QEMU VMs as native desktop windows, with fail-closed exit routing

usage: pvm <command> [args]

vm:
  create        create (and start) a vm (--detach | --list | --attach <vm> | --resume <vm> | --cancel <vm> [--delete])
  clone         clone a stopped vm: pvm clone dev1 dev2 [--inherit-ports] [--no-start] [--no-wait]
  list|ls       list vms; STATUS is stopped, starting (<stage>), ready or failed (gateways: running)
  start|stop    start/stop a vm (start waits for provisioning; --no-wait returns early; stop needs the name)
  rm            stop and delete a vm (asks for confirmation; -y|--force to skip)
  resize        change a stopped vm's disk, vcpus or memory: pvm resize dev1 [40] [--cpus N] [--mem MB]
                (disk in gb, grow-only; vcpus and memory cannot change while a ram snapshot waits to be restored)
  compact       reclaim unused host disk space (vm must be stopped): pvm compact dev1
  mount         dynamic host mounts: pvm mount [dev1] [--profile coherent|readahead] [--read-only] [--allow-sensitive] /host:/guest | ls [dev1] | rm [dev1] /guest
  ssh           ssh into a vm: pvm ssh [-t|-T] [--yes] [dev1] [cmd...]; inside a workspace it starts in the matching directory
  snapshot      ram snapshots: create <name> | ls [name] | rm <name>
                (create needs a running vm; rm needs the vm stopped)
  exec          run a command via the guest agent (no network needed): pvm exec [--yes] [dev1] cmd...
  logs          stream a vm console: pvm logs [dev1] [--follow] [--tail N]
  desktop       open the vm's xfce desktop: pvm desktop [dev1] [--legacy|--modern] [--open] [--stop] [--size WxH] [--public] [--yes]
                (default / --modern: an xpra window with the vm's app settings; --legacy: a noVNC page in a browser)
  app           show one vm app as a host window (xpra): pvm app [dev1] -- gedit | pvm app [dev1] https://example.com
                [--name ID] [--kiosk] [--no-attach] [--yes]; pvm app ls [vm] | stop [dev1] <id>|--all | attach [dev1]
                pvm app config [dev1] [--clipboard off|to-guest|to-host|both] [--drop on|off] [--notifications on|off] [--audio off|out|both] [--motion default|system|reduce|full]
                [--gpu off|gl] [--scale 1|1.25|1.5|2] [--keyring off|host] [--passkeys off|host] [--audio-silence skip|send] [--render-cpus N]
                inside a workspace a command starts in the matching directory
                pvm app catalog | install | upgrade | uninstall | source | plugin: manage built-in and pluginized catalog apps
  default       show or set the default vm: pvm default [<vm>|--clear]; pvm image default [<distro:version>|--clear]
  autostart     vms that start when the daemon starts at login: pvm autostart [<vm> on|off]
  power         schedule vms by load (windows): pvm power [auto|off]; idle vms run in eco on efficiency
                cores, busy ones in perf on performance cores (POWER in pvm ls)
  host-gpu      host GPU preference for qemu and xpra (windows): pvm host-gpu [igpu|dgpu|system] (default: igpu)
  doctor        diagnose local state consistency and permissions (read-only, redacted)
  audit         read-only health audit: pvm audit [dev1] | pvm audit dev1 --privacy (vm, route, tcp/udp/icmp probes, dns, ipv6, timezone, locale)
  diag          export a redacted diagnostic zip: pvm diag [output.zip] [--offline]
  check         run active isolation & two-path egress checks: pvm check <vm> [--json]
  ssh-config    print an OpenSSH config entry (print-only): pvm ssh-config <vm>
  dashboard     open the read-only web status page: pvm dashboard [--open]
  job           inspect async operations: pvm job <id> [--wait [duration]] | pvm job ls [--vm NAME]
  capabilities  print the machine-readable agent contract (offline, --json)

default vm:
  commands shown with [dev1] may leave the vm out. pvm then uses the vm of the
  workspace that contains the current directory, else the one set with
  pvm default, else the only user vm, and prints which one on stderr. a
  default vm that was deleted is an error until it is changed or cleared;
  pvm rm clears it. stop, rm, compact, resize, snapshot, clone and route
  always need the name. at a terminal pvm asks before starting the
  daemon or a stopped vm, and --yes starts the vm without asking. without a
  terminal the daemon still starts on its own, but a stopped vm is an error.

workspace:
  workspace create  bind a host folder to a vm at /workspace/<id>:
                    pvm workspace create web [dev1] --mode mount|sync|copy [--path DIR] [--read-only] [-y]
                    mount: one shared copy (9p; reverse sshfs on native windows)
                    sync: a copy on each side, moved by push/pull; copy: upload once, clone back
  workspace ls      list workspaces
  workspace status|push|pull  sync mode: pvm workspace push web [--prefer host|vm | --keep-both]
  workspace clone   download the vm copy into a new folder: pvm workspace clone web ./web-result
  workspace ssh     ssh into the workspace directory: pvm workspace ssh web [cmd...]
  workspace rm      forget a workspace (host files kept): pvm workspace rm web [--delete-guest] [-y]

network:
  map           map ports: pvm map [dev1] 8080:80 [--udp] | ls | rm <port> [--udp]
  route         vm default route: pvm route dev1 --via my-exit|exit-group|rule-group|direct|noexit|default (noexit: no external egress; default: follow the cluster default)
                split-rule groups: pvm route group create <g> | add <g> direct|proxy|internal ... | move <g> <from> <to> | remove-rule <g> <i> | rm <g>
                inspect: pvm route ls | pvm route explain dev1 example.com | pvm route legacy clear -y
  dns           inspect fake-ip mappings: pvm dns ls
  exit          manage exit nodes: add (--transport auto=probe&pick fastest) | add-warp | set | ls | rm | test [--only P,...] [--speed]
                exit groups (ordered failover): pvm exit group ls | set <group> <exit1> <exit2>... | rm <group>
                add cloudflare warp: pvm exit add-warp my-warp
                set up a vps over ssh and add it: pvm exit deploy my-exit --ssh root@vps.example.com [--user-mode]
                join an exit with an invite: pvm exit add my-exit --invite <pvmx1:...|->
                make an invite for another host on the exit's vps: pvm exit invite my-exit laptop [--ssh root@vps.example.com] [--ttl 15m]
                export a standard wireguard client: pvm exit client-config my-exit [-o phone.conf]

image:
  image fetch   download a base image (ubuntu:26.04, debian:13)
  image build   bake a golden image (docker + firefox + xfce desktop preinstalled; ubuntu/debian only)
                flags: --keep-vm --fresh --cpus N --mem MB --disk GB
  image list    list base and golden images with size, recipe state and dependent VMs
  image rm      remove golden or base images not used by any VM: <distro:version> [vN] [--base] [-y]
  image prune   reclaim unreferenced old golden versions and orphan image files [--dry-run] [-y]
  image default show, set or clear the image pvm create uses without --image: [<distro:version>|--clear]

qemu:
  qemu ls       the QEMU builds pvm can run, the default, and leftovers: pvm qemu [ls] [--json]
                on windows (whpx), vms on a build with PERFVM yes get the host's cpu features, avx among them
  qemu install  install a pvm-qemu project build: pvm qemu install [<tag>] [--file <archive>] [--use] [--unpinned] [-y]
  qemu use      pick the default: pvm qemu use <tag>|official (official: Homebrew, your distribution, or MSYS2 UCRT64)
                or pin a stopped vm: pvm qemu use [<tag>|official|default] --vm <vm> [--virgl|--no-virgl]
  qemu check    check a build: pvm qemu check [<tag>|official|--default] [--read-only] (exit 0 ok, 3 not set up, 1 failing)
  qemu rm|gc    remove a build or leftover folders: pvm qemu rm <tag>|official [-y] | pvm qemu gc [-y]

daemon:
  daemon start|stop|status|restart
  daemon run                foreground (used by launchd/systemd)
  daemon install|uninstall  register as a login service, which also starts the autostart vms

other:
  version       print version
  skill         print the embedded pvm skill doc (install into agent skills)
  security      print the embedded security boundaries and verification guide
  upgrade       self-upgrade and restart the daemon: pvm upgrade [--check] [--to <tag>] [--no-restart] [--no-backup] [-y] | pvm upgrade --desktop [--installer exe|msi|dmg|deb|tar.gz] [--to <tag>] [--check] [-y] | pvm upgrade --rollback [-y]

common choices:
  images        ubuntu:26.04 | ubuntu:24.04 | debian:13 | debian:12
  transports    udp (default, wireguard) | tcp (wireguard over tcp; pvm exits only)
  providers     pvm-exit | cloudflare warp (udp only)
  nat backends  auto | nft | iptables | userspace (no root; icmp via ping socket)
  route via     direct | noexit | <exit-name> | <exit-group> | <rule-group>  (for example: my-exit)
  backend       auto | native | wsl (windows only; PVM_BACKEND or config.yaml backend)

create options:
  --image IMG   ubuntu:26.04 | ubuntu:24.04 | debian:13 | debian:12
  --distro D --version V  same as --image D:V (conflict with --image errors)
  --name NAME   vm name (required)
  --user USER   guest login user (required for non-interactive use)
  --cpus N      vcpus (default: quarter of host logical cpus, rounded up)
  --mem MB      memory in mb (default: quarter of host ram; idle pages return via balloon)
  --disk GB     disk size in gb (default 20)
  --tz TZ       iana timezone, e.g. America/Los_Angeles
  --locale LOC  guest locale (default en_US.UTF-8)
  --git-email E optional neutral git identity (never inherited from host)
  --git-name N  optional neutral git name (requires --git-email)
  --smbios-spoof  spoof dmi as a dell optiplex desktop
  --share MODE  private (default), global, or none
  --qemu BUILD  pin the vm to a QEMU build: a pvm-qemu tag or official (default: follow the default build)
  --clipboard M app clipboard sharing: off, to-guest, to-host, or both
  --drop M      app file drag-and-drop into ~/Downloads: off or on
  --notifications M app desktop notifications forwarded to host: on or off
  --audio M     app audio: out (speakers), both (speakers + mic), or off
  --keyring M   app login keyring: off or host (auto-unlocked from host password)
  --passkeys M  app virtual FIDO2 passkey device: off or host (host-verified vault)
  -y, --yes     skip interactive functional settings prompts and accept defaults
  --exit VIA    route the VM and creation downloads through an exit, exit group, rule group, direct, or noexit
  --app ID      catalog app or plugin id to install once the VM is ready (repeatable or comma-separated)
  --base        create from the plain base image (skip golden, no auto-bake)
  --detach      start creation in the daemon background pipeline and return immediately
  --no-start    create disk and metadata without starting the vm
  --no-wait     return before cloud-init finishes

examples:
  pvm create --image ubuntu:24.04 --name dev1 --user dev
  pvm route dev1 --via my-exit
  pvm ssh dev1 'curl -s ipinfo.io'
  pvm desktop dev1
  pvm map dev1 8080:80
  pvm snapshot create dev1 && pvm start dev1
`

func helpRequested(args []string) bool {
	for _, arg := range args {
		if arg == "--" {
			return false
		}
		if arg == "--help" || arg == "-h" {
			return true
		}
	}
	return false
}

func main() {
	if len(os.Args) < 2 {
		fmt.Printf(usage, buildinfo.Version)
		os.Exit(2)
	}
	args := os.Args[2:]
	if os.Args[1] == "help" || os.Args[1] == "--help" || os.Args[1] == "-h" || helpRequested(args) {
		fmt.Printf(usage, buildinfo.Version)
		return
	}
	if delegate, err := cli.ShouldDelegateToWSL(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "pvm: %v\n", err)
		os.Exit(1)
	} else if delegate {
		os.Exit(cli.DelegateToWSL(os.Args[1:]))
	}
	switch os.Args[1] {
	case "audit", "capabilities", "diag", "doctor", "route", "upgrade", "version", "--version", "-v", "skill", "security", "exit-agent", "agent", "gateway", "qemu", "__snapshot-pipe-out", "__snapshot-pipe-in", "__probe-rtt":
	default:
		cli.MaybeNotifyOldDesktop()
		cli.MaybeNotifyOldSnapshots()
		cli.MaybeNotifyUpgrade()
	}
	var code int
	switch os.Args[1] {
	case "daemon":
		code = cli.CmdDaemon(args)
	case "image":
		code = cli.CmdImage(args)
	case "create":
		code = cli.CmdCreate(args)
	case "list", "ls":
		code = cli.CmdList(args)
	case "start":
		code = cli.CmdStart(args)
	case "stop":
		code = cli.CmdStop(args)
	case "rm":
		code = cli.CmdRm(args)
	case "resize":
		code = cli.CmdResize(args)
	case "compact":
		code = cli.CmdCompact(args)
	case "workspace":
		code = cli.CmdWorkspace(args)
	case "mount":
		code = cli.CmdMount(args)
	case "clone":
		code = cli.CmdClone(args)
	case "ssh":
		code = cli.CmdSSH(args)
	case "logs":
		code = cli.CmdLogs(args)
	case "map":
		code = cli.CmdMap(args)
	case "route":
		code = cli.CmdRoute(args)
	case "dns":
		code = cli.CmdDNS(args)
	case "exit":
		code = cli.CmdExit(args)
	case "exit-agent":
		code = cli.CmdExitAgent(args)
	case "snapshot":
		code = cli.CmdSnapshot(args)
	case "qemu":
		code = cli.CmdQEMU(args)
	case "__snapshot-pipe-out":
		code = cli.CmdSnapshotPipeOut(args)
	case "__snapshot-pipe-in":
		code = cli.CmdSnapshotPipeIn(args)
	case "__ssh-stream":
		code = cli.CmdSSHStream(args)
	case "__probe-rtt":
		code = cli.CmdProbeRTT(args)
	case "exec":
		code = cli.CmdExec(args)
	case "agent":
		code = cli.CmdAgent(args)
	case "version", "--version", "-v":
		fmt.Println(buildinfo.Version)
	case "skill":
		code = cli.CmdSkill(args)
	case "security":
		code = cli.CmdSecurity(args)
	case "upgrade":
		code = cli.CmdUpgrade(args)
	case "desktop":
		code = cli.CmdDesktop(args)
	case "app":
		code = cli.CmdApp(args)
	case "audit":
		code = cli.CmdAudit(args)
	case "autostart":
		code = cli.CmdAutostart(args)
	case "power":
		code = cli.CmdPower(args)
	case "host-gpu":
		code = cli.CmdHostGPU(args)
	case "default", "default-vm":
		code = cli.CmdDefault(args)
	case "doctor":
		code = cli.CmdDoctor(args)
	case "diag":
		code = cli.CmdDiag(args)
	case "check":
		code = cli.CmdCheck(args)
	case "ssh-config":
		code = cli.CmdSSHConfig(args)
	case "dashboard", "web":
		code = cli.CmdDashboard(args)
	case "job":
		code = cli.CmdJob(args)
	case "capabilities":
		code = cli.CmdCapabilities(args)
	case "gateway":
		fmt.Println("gateway is managed automatically by the pvm daemon; no manual action is required")
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n", os.Args[1])
		fmt.Printf(usage, buildinfo.Version)
		os.Exit(2)
	}
	os.Exit(code)
}

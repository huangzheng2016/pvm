// A made-up backend for `npm run dev`: the page in a browser, without a
// Wails window, pvm or Windows. main.ts loads it only under the dev
// server; a build leaves it out. It keeps its state in memory and plays
// each action as a task with steps and output, the way internal/desktop
// does, so every screen can be seen at work.
//
// ?mock=<scene> in the address opens another state: loading, error, wsl,
// stopped, down (the daemon is started once by itself), empty, orphan
// (the default exit was removed), noqemu (no QEMU set up yet), installing
// (as noqemu, with a slow download), blocked (the default build failed
// its check), kept (a node of my-sub's chain left the subscription),
// failover (dev1 runs on the exit group my-failover, which has failed
// over to its fallback), groupdown (no member of it is up), jobs (the
// daemon keeps an interrupted create of dev3, a failed one of lab and a
// running one of web1, which the app follows again), cancelfail (as jobs,
// where deleting the VM with a cancel fails after the cancel went
// through), legacy (an older pvm left global rules, which name my-sub and
// my-failover and block a domain) and official (VMs run on the official
// QEMU, which makes no PerfVM, the recommended build was never downloaded
// and the official app source never synced).
// &planned=off greys out what pvm has no command for yet, as the app does.
//
// The long commands report their steps as pvm does: a create that has to
// prepare its image first (ubuntu:24.04 is not prepared), a start, an
// install of programs or of QEMU. The mock's clock runs eight times as
// fast as a real one, so the times it reports pass that much faster.
// Three names go wrong on purpose. broken never gets past provisioning.
// A VM whose name starts with retry prepares its image again, whichever
// it is, and fails there the first time, before the VM exists. One whose
// name starts with stuck is created and then fails its first start in a
// way a restart does not repair, as the VM named stuck has; it works
// once it is deleted and created again.

import {
  connect,
  type AppConfig,
  type AppPlugin,
  type AppRecommended,
  type AppSource,
  type Backend,
  type CatalogApp,
  type CreateJob,
  type CreateRequest,
  type Exit,
  type ExitTestRequest,
  type Image,
  type ImageRecord,
  type MihomoSource,
  type NodeHealth,
  type Mount,
  type Planned,
  type PortMap,
  type ProgressStep,
  type RouteRule,
  type Snapshot,
  type Subscription,
  type QEMUBuild,
  type Resources,
  type Settings,
  type State,
  type Task,
  type TaskOutput,
  type VM,
  type Workspace,
} from "./api";

const scene = new URLSearchParams(location.search).get("mock") ?? "";
const empty = scene === "empty";

const sleep = (ms: number): Promise<void> => new Promise((done) => window.setTimeout(done, ms));
// a ?launch shortcut is taken once, as the app takes it
let launchTaken = false;
const never = <T>(): Promise<T> => new Promise<T>(() => {});

interface Machine {
  name: string;
  image: string;
  cpus: number;
  mem_mb: number;
  disk_gb: number;
  state: VM["state"];
  stage: string;
  hint: string;
  // route is the VM's own exit; "" follows the default
  route: string;
  qemu?: string;
  user?: string;
  // started is when a running VM started
  started?: number;
  autostart?: boolean;
  // fix is what the daemon says fits after a start that failed
  fix?: "restart" | "recreate";
}

// The app settings of each VM; one without an entry has pvm's defaults,
// as bareConfig gives them.
const bareConfig = (): AppConfig => ({
  clipboard: "off",
  drop: "off",
  notifications: "off",
  audio: "out",
  audio_silence: "skip",
  render_cpus: "2",
  scale: "1",
  keyring: "off",
  passkeys: "off",
  gpu: "off",
  motion: "default",
  touch: "scroll",
  motion_mode: "system",
  virgl: false,
  virgl_next: false,
  virgl_off_next: false,
  virgl_ok: true,
  running_apps: 0,
});
const appSettings: Record<string, AppConfig> = {
  apptest: { ...bareConfig(), clipboard: "both", notifications: "on", keyring: "host", passkeys: "host" },
  stuck: { ...bareConfig(), clipboard: "to-guest", drop: "on", scale: "1.25" },
};

const brokenHint = "provisioning stopped: the vm could not reach its exit my-warp; test the exit, then start broken again";
// what the daemon says of a VM whose cloud-init failed
const stuckHint = (name: string): string =>
  "agent installation failed: cloud-init finished with status: error\nrebooting will not rerun failed cloud-init steps; inspect with `pvm ssh " + name + "` (see /var/log/cloud-init-output.log) or recreate the VM";

// The names whose first try went wrong: the second works.
const failedOnce = new Set<string>(["stuck"]);
// The images whose build VM a failed bake left: the next bake resumes it.
const keptBuilds = new Set<string>();
// The programs each create asked for. A VM that failed before they were
// installed still has them to create it again with.
const wanted: Record<string, string[]> = { stuck: ["claude-code", "firefox"] };

let machines: Machine[] = empty
  ? []
  : [
      { name: "dev1", image: "ubuntu:26.04", cpus: 4, mem_mb: 4096, disk_gb: 20, state: "ready", stage: "", hint: "", route: "", user: "dev", started: Date.now() - 8040_000 },
      { name: "dev2", image: "debian:13", cpus: 2, mem_mb: 2048, disk_gb: 20, state: "stopped", stage: "", hint: "", route: "my-warp", qemu: "11.1.3-pvm1" },
      { name: "apptest", image: "ubuntu:24.04", cpus: 4, mem_mb: 8192, disk_gb: 40, state: "starting", stage: "ssh", hint: "", route: "my-failover" },
      { name: "broken", image: "debian:12", cpus: 2, mem_mb: 4096, disk_gb: 20, state: "failed", stage: "", hint: brokenHint, route: "my-warp", qemu: "11.0.2-pvm1", fix: "restart" },
      { name: "stuck", image: "ubuntu:26.04", cpus: 2, mem_mb: 4096, disk_gb: 30, state: "failed", stage: "", hint: stuckHint("stuck"), route: "my-exit", user: "dev", fix: "recreate" },
    ];

interface ExitNode {
  name: string;
  kind: Exit["kind"];
  endpoint: string;
  tz: string; // "" for automatic
  tz_auto?: string;
  locale: string; // "" for automatic
  transport?: string;
  ip_mode?: string;
  ip_scope?: string;
  anchor?: string;
  chain?: string[];
  file?: string;
  sub?: Subscription;
  // the nodes of a mihomo exit
  pool?: string[];
  // where an agent exit's VPS is reached over ssh
  ssh?: string;
}

const pool = ["HK 01", "HK 02", "JP 01", "JP 02", "SG 01", "TW 01", "US 01", "US 02"];
const hoursAgo = (hours: number): string => new Date(Date.now() - hours * 3600_000).toISOString();

let nodes: ExitNode[] = empty
  ? []
  : [
      { name: "my-exit", kind: "agent", endpoint: "203.0.113.10:51820", tz: "", tz_auto: "Asia/Tokyo", locale: "ja_JP.UTF-8", transport: "tcp", ip_mode: "dynamic", ip_scope: "country", anchor: "Tokyo, JP", ssh: "root@vps.example.com" },
      { name: "my-warp", kind: "warp", endpoint: "203.0.113.20:2408", tz: "", tz_auto: "America/Los_Angeles", locale: "" },
      {
        name: "my-sub",
        kind: "mihomo",
        endpoint: "",
        tz: "Asia/Hong_Kong",
        locale: "zh_HK.UTF-8",
        chain: ["HK 01", "JP 01"],
        pool: [...pool],
        sub: { host: "sub.example.com", every: "24h", updated_at: hoursAgo(3), error: "", added: ["TW 01"], removed: [], kept: [], next_update: new Date(Date.now() + 21 * 3600e3).toISOString() },
      },
    ];
if (scene === "orphan") {
  nodes = nodes.filter((n) => n.name !== "my-exit");
}
if (scene === "kept" && nodes[2]?.sub) {
  Object.assign(nodes[2].sub, { added: [], removed: ["HK 01"], kept: ["HK 01"] });
}
let defaultExit = empty ? "direct" : "my-exit";

// The exit groups and the rule groups.
let exitGroups: { name: string; members: string[] }[] = empty ? [] : [{ name: "my-failover", members: ["my-exit", "my-warp"] }];
let ruleGroups: { name: string; rules: RouteRule[] }[] = empty
  ? []
  : [
      {
        name: "my-split",
        rules: [
          { type: "domain-suffix", pattern: "example.com", action: "proxy", exit: "my-failover", dns: "" },
          { type: "cidr", pattern: "203.0.113.0/24", action: "direct", exit: "", dns: "" },
          { type: "domain-keyword", pattern: "docs", action: "proxy", exit: "my-sub", dns: "" },
        ],
      },
    ];
if (scene === "failover" || scene === "groupdown") {
  machines.find((m) => m.name === "dev1")!.route = "my-failover";
}

// routeOf is where a VM's traffic goes; anchorOf the exit whose time zone
// and locale it takes, the primary of an exit group.
const routeOf = (m: { route: string }): string => (m.route === "" ? defaultExit : m.route);
const anchorOf = (route: string): string => exitGroups.find((g) => g.name === route)?.members[0] ?? route;
const exitNode = (name: string): ExitNode | undefined => nodes.find((n) => n.name === anchorOf(name));
const exitTZ = (n: ExitNode | undefined): string => n?.tz || n?.tz_auto || "";
const routeTaken = (name: string): string =>
  nodes.some((n) => n.name === name) ? "an exit" : exitGroups.some((g) => g.name === name) ? "an exit group" : ruleGroups.some((g) => g.name === name) ? "a split-rule group" : "";
const groupRuleLines = (name: string): string[] =>
  ruleGroups.flatMap((g) => g.rules.filter((r) => r.action === "proxy" && r.exit === name).map((r) => g.name + ": " + r.type + " " + r.pattern));
const moveRules = (list: RouteRule[], name: string, to: string): RouteRule[] =>
  list.map((r) => (r.action === "proxy" && r.exit === name ? (to === "direct" ? { ...r, action: "direct", exit: "" } : { ...r, exit: to }) : r));

interface Detail {
  snapshot: Snapshot | null;
  ports: PortMap[];
  mounts: Mount[];
}
const details: Record<string, Detail> = empty
  ? {}
  : {
      dev1: {
        snapshot: null,
        ports: [
          { host_port: 8080, guest_port: 80, proto: "tcp" },
          { host_port: 5353, guest_port: 53, proto: "udp" },
        ],
        mounts: [{ host: "C:\\Users\\me\\data", guest: "/mnt/data", read_only: true }],
      },
      dev2: {
        snapshot: { exists: true, cpus: 2, mem_mb: 2048, created_at: new Date(Date.now() - 26 * 3600000).toISOString(), consumed: false, build: "11.1.3-pvm1" },
        ports: [],
        mounts: [],
      },
    };
const detail = (name: string): Detail => (details[name] ??= { snapshot: null, ports: [], mounts: [] });
const noSnapshot: Snapshot = { exists: false, cpus: 0, mem_mb: 0, created_at: "", consumed: false, build: "" };

// The global rules an older pvm made, in the scene legacy. They apply to
// the VMs not on a rule group until they are cleared, all at once.
let legacyRules: RouteRule[] =
  scene === "legacy"
    ? [
        { type: "domain-suffix", pattern: "example.com", action: "proxy", exit: "my-sub", dns: "" },
        { type: "domain-keyword", pattern: "ads", action: "proxy", exit: "noexit", dns: "" },
        { type: "domain-suffix", pattern: "example.org", action: "proxy", exit: "my-failover", dns: "" },
        { type: "cidr", pattern: "203.0.113.0/24", action: "direct", exit: "", dns: "" },
        { type: "domain-suffix", pattern: "corp.example.com", action: "internal", exit: "", dns: "" },
      ]
    : [];
// legacyRefs are the legacy rules that send traffic to name; an old rule
// may name no action, which proxies.
const legacyRefs = (name: string): RouteRule[] => legacyRules.filter((r) => r.action !== "direct" && r.action !== "internal" && r.exit === name);

let workspaces: Workspace[] = empty
  ? []
  : [
      { id: "my-project", vm: "dev1", mode: "mount", host_path: "C:\\Users\\me\\projects\\my-project", guest_path: "/workspace/my-project", read_only: false, last_transfer: "" },
      { id: "notes", vm: "dev2", mode: "sync", host_path: "C:\\Users\\me\\notes", guest_path: "/workspace/notes", read_only: false, last_transfer: new Date(Date.now() - 12 * 60000).toISOString() },
      { id: "site", vm: "apptest", mode: "copy", host_path: "C:\\Users\\me\\site", guest_path: "/workspace/site", read_only: false, last_transfer: new Date(Date.now() - 26 * 3600000).toISOString() },
    ];

const settings: Settings = { default_vm: empty ? "" : "dev1", daemon_at_login: true, daemon_at_login_old: false, app_at_login: false, power: "auto", host_gpu: "igpu", explorer_menu: true };

const noQEMU = scene === "noqemu" || scene === "installing";
const tag = "11.1.3-pvm1";

const projectBuild = (): QEMUBuild => ({
  id: tag,
  label: tag + " (project build, QEMU 11.1.3)",
  source: "project",
  version: "11.1.3",
  path: "C:\\Users\\me\\.pvm\\runtime\\qemu\\builds\\" + tag + "\\x86_64\\bin\\qemu-system-x86_64.exe",
  default: true,
  virtio_9p: false,
  withdrawn: "",
  perfvm: true,
  virgl: true,
  size_mb: 148,
  installed_at: new Date(Date.now() - 15 * 86400e3).toISOString(),
});

// another build this pvm pins, beside the recommended one
const pinnedBuild = (id: string): QEMUBuild => ({
  ...projectBuild(),
  id,
  label: id + " (project build, QEMU " + id.split("-")[0] + ")",
  version: id.split("-")[0],
  default: false,
  virgl: false,
  installed_at: new Date().toISOString(),
  size_mb: 141,
});

// ?mock=official runs on the official QEMU, which makes no PerfVM, before
// the recommended build was ever downloaded.
const officialBuild = (): QEMUBuild => ({
  id: "official",
  label: "QEMU from MSYS2 UCRT64, QEMU 11.1.0",
  source: "official",
  version: "11.1.0",
  path: "C:\\msys64\\ucrt64\\bin\\qemu-system-x86_64.exe",
  default: true,
  virtio_9p: false,
  withdrawn: "",
  perfvm: false,
  virgl: false,
  size_mb: 0,
  installed_at: "",
});
let qemuBuilds: QEMUBuild[] = noQEMU ? [] : scene === "official" ? [officialBuild()] : [projectBuild()];
let leftovers = true;

const checkFailed = tag + " failed its check: bin/qemu-system-x86_64.exe differs from SHA256SUMS; reinstall: pvm qemu rm " + tag + " -y && pvm qemu install " + tag + " --use";

// ?platform=darwin or linux previews that host's shell in the browser.
const mockPlatform = new URLSearchParams(location.search).get("platform");

const state: State = {
  backend: scene === "wsl" ? "wsl" : "native",
  daemon_healthy: scene !== "stopped" && scene !== "down",
  daemon_stopped: scene === "stopped",
  app_version: "v1.5.11",
  daemon_version: "v1.5.12",
  accel: mockPlatform === "darwin" ? "hvf" : mockPlatform === "linux" ? "kvm" : "whpx",
  tcg_fallback: 1,
  data_dir: mockPlatform === "darwin" ? "/Users/me/.pvm" : mockPlatform === "linux" ? "/home/me/.pvm" : "C:\\Users\\me\\.pvm",
  host_cpus: 12,
  host_mem_mb: 32768,
  qemu: {
    ready: !noQEMU,
    default: qemuBuilds[0]?.id ?? "",
    default_label: qemuBuilds[0]?.label ?? "",
    problem: scene === "blocked" ? checkFailed : "",
    blocked: scene === "blocked" ? ["cluster 1: " + checkFailed] : [],
    recommended: { id: tag, size_mb: 72, installed: qemuBuilds.some((b) => b.id === tag) },
    official: noQEMU
      ? { found: false, label: "", version: "", path: "", problem: "QEMU from MSYS2 UCRT64 is not installed in C:\\msys64", registered: false }
      : { found: true, label: "QEMU from MSYS2 UCRT64", version: "11.1.0-1", path: "C:\\msys64\\ucrt64\\bin\\qemu-system-x86_64.exe", problem: "", registered: scene === "official" },
  },
  perfvm_off: false,
  marker: "pvm-desktop:qemu-builds/1",
  platform: mockPlatform === "darwin" || mockPlatform === "linux" ? mockPlatform : "windows",
  native_titlebar: mockPlatform === "darwin" ? "inset" : mockPlatform === "linux" ? "system" : "",
  power_scheduling: mockPlatform !== "darwin" && mockPlatform !== "linux",
  app_menu_label: mockPlatform === "darwin" ? "Applications" : mockPlatform === "linux" ? "Applications menu" : "Start menu",
  cli_path: "pvm",
  bundled_cli: true,
  xpra_available: scene !== "noxpra",
  explorer_menu_supported: mockPlatform !== "darwin" && mockPlatform !== "linux",
};

// setDefault makes a build the default, as pvm qemu use does.
function setDefault(b: QEMUBuild): void {
  qemuBuilds = [...qemuBuilds.filter((x) => x.id !== b.id).map((x) => ({ ...x, default: false })), { ...b, default: true }];
  state.qemu = { ...state.qemu, ready: true, default: b.id, default_label: b.label, problem: "", blocked: [] };
  state.qemu.recommended.installed = qemuBuilds.some((x) => x.id === tag);
  state.qemu.official.registered = qemuBuilds.some((x) => x.id === "official");
}

// installQEMU reports as pvm qemu install does. This host has set up no
// QEMU before, so only the download, by its rate, has a time left. id
// names a pinned build to add beside the default; without it the
// recommended build is installed and made the default.
function installQEMU(command: string, download: boolean, id = ""): Promise<Task> {
  const which = id || tag;
  const asset = "pvm-qemu-" + which + "-windows-amd64.tar.gz";
  return runTask(id ? "Install QEMU " + id : "Install QEMU", [
    {
      command: "PVM_BACKEND=native " + command,
      async play(say, report, alive) {
        const p = track([
          { id: "download", label: "Download" },
          { id: "verify", label: "Attestation and checksum checks" },
          { id: "unpack", label: "Unpacking" },
          { id: "probe", label: "Capability probe and test start" },
        ]);
        if (download) {
          say("downloading " + asset);
          await transfer(p, report, "download", 72 * MiB, scene === "installing" ? [0, 0, 0.42, 0.55, 0.61, 0.48, 0.52] : [0, 5.8, 7.4, 8.1, 6.6], () => asset);
          p.done("download", asset);
        } else {
          p.skip("download", asset);
        }
        say("verifying " + asset);
        await spend(p, report, "verify", 6);
        await transfer(p, report, "unpack", 148 * MiB, [0, 14.5, 17.2, 15.8], () => asset);
        p.done("unpack", "verifying file checksums");
        say("checking " + which);
        await spend(p, report, "probe", 9);
        if (!alive()) {
          return;
        }
        if (id) {
          say("installed " + id);
          qemuBuilds = [...qemuBuilds.filter((b) => b.id !== id), pinnedBuild(id)];
        } else {
          say("installed " + tag + " (QEMU 11.1.3) and made it the default");
          setDefault(projectBuild());
        }
        report(p);
      },
    },
  ]);
}

const images: Image[] = [
  { spec: "ubuntu:26.04", golden: true },
  { spec: "ubuntu:24.04", golden: false },
  { spec: "debian:13", golden: true },
  { spec: "debian:12", golden: true },
];

// The images on disk, as pvm image ls shows them. The VMs on each are the
// ones whose disks are overlays on it; a golden image has no backing file.
const recipe = 3;
const imageRecord = (spec: string, kind: "golden" | "base", version: number, more: Partial<ImageRecord>): ImageRecord => {
  const [distro, ver] = spec.split(":");
  return {
    spec,
    distro,
    image_version: ver,
    kind,
    version,
    file: kind === "golden" ? distro + "-" + ver + "-v" + version + ".qcow2" : distro + "-" + ver + "-cloudimg.qcow2",
    size_bytes: kind === "golden" ? 3_100_000_000 : 620 << 20,
    built_at: "",
    qemu_build: "",
    recipe_version: kind === "golden" ? recipe : 0,
    outdated: false,
    latest: kind === "golden",
    default: false,
    used_by: [],
    ...more,
  };
};
let imageRecords: ImageRecord[] = empty
  ? []
  : [
      imageRecord("ubuntu:26.04", "golden", 3, { built_at: hoursAgo(6 * 24), qemu_build: "11.1.3-pvm1", default: true, used_by: ["dev1", "stuck", "gateway-default"] }),
      imageRecord("ubuntu:26.04", "golden", 2, { built_at: hoursAgo(41 * 24), qemu_build: "11.0.2-pvm1", size_bytes: 2_900_000_000, recipe_version: 2, outdated: true, latest: false, default: true }),
      imageRecord("ubuntu:26.04", "base", 0, { default: true }),
      imageRecord("ubuntu:24.04", "base", 0, { size_bytes: 590 << 20 }),
      imageRecord("debian:13", "golden", 1, { built_at: hoursAgo(93 * 24), qemu_build: "11.0.2-pvm1", size_bytes: 2_400_000_000, recipe_version: 2, outdated: true, used_by: ["dev2"] }),
      imageRecord("debian:12", "golden", 1, { built_at: hoursAgo(120 * 24), qemu_build: "11.0.2-pvm1", size_bytes: 2_200_000_000, used_by: ["broken"] }),
    ];

// goldenMade adds the version a bake made, the newest from now on.
function goldenMade(spec: string): void {
  const made = images.find((i) => i.spec === spec);
  if (made) {
    made.golden = true;
  }
  const versions = imageRecords.filter((r) => r.spec === spec && r.kind === "golden");
  versions.forEach((r) => (r.latest = false));
  const version = Math.max(0, ...versions.map((r) => r.version)) + 1;
  const isDefault = imageRecords.some((r) => r.spec === spec && r.default);
  imageRecords.push(imageRecord(spec, "golden", version, { built_at: new Date().toISOString(), qemu_build: tag, default: isDefault }));
}

// imageGone removes a record; the newest version left of its spec is the
// latest, and an image with no golden version left is not prepared.
function imageGone(r: ImageRecord): void {
  imageRecords = imageRecords.filter((x) => x !== r);
  const left = imageRecords.filter((x) => x.spec === r.spec && x.kind === "golden").sort((a, b) => b.version - a.version);
  left.forEach((x, i) => (x.latest = i === 0));
  const made = images.find((i) => i.spec === r.spec);
  if (made) {
    made.golden = left.length > 0;
  }
}

// The plugin sources and the apps of the catalog: built into pvm, from a
// synced source (downloaded on first use) or installed on this host.
// official is pvm's own source; team failed its last sync.
const noRec = (): AppRecommended => ({ clipboard: "", drop: "", notifications: "", audio: "", keyring: "", passkeys: "", gpu: "" });
const plugin = (id: string, name: string, description: string, origin: string, version: string, more: Partial<AppPlugin> = {}): AppPlugin => ({
  id,
  name,
  description,
  homepage: "https://example.com/apps/" + id,
  source: "official",
  origin,
  version,
  // an app of a source is downloaded on first use
  installed: !origin.startsWith("source:"),
  overridden: "",
  window: true,
  start: id,
  icon: "",
  distros: ["ubuntu", "debian"],
  arches: ["amd64", "arm64"],
  recommended: noRec(),
  ...more,
});
let plugins: AppPlugin[] = [
  plugin("claude-code", "Claude Code", "Anthropic's coding agent for the terminal", "source:official", "1.2.0", { installed: true, window: false, start: "claude" }),
  plugin("claude-desktop", "Claude Desktop", "Anthropic's desktop app (Linux beta)", "source:official", "1.1.0", { installed: true, recommended: { ...noRec(), clipboard: "both", keyring: "host" } }),
  plugin("codex", "Codex CLI", "OpenAI's coding agent for the terminal", "source:official", "1.0.0", { window: false }),
  plugin("firefox", "Firefox", "Mozilla's web browser", "builtin", "builtin"),
  plugin("gedit", "gedit", "GNOME text editor, from a package installed on this host", "local", "1.0.1", { overridden: "builtin" }),
  plugin("team-notes", "Team Notes", "A shared notes app of the team source", "source:team", "0.3.0", { source: "community", recommended: { ...noRec(), clipboard: "both", notifications: "on" } }),
  plugin("thunar", "Thunar", "Xfce file manager", "builtin", "builtin"),
];
const catalog = (): CatalogApp[] => plugins.map(({ id, name, description, homepage, source, window, start }) => ({ id, name, description, homepage, source, window, start }));
const fakeKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIExampleOnlyNotARealKeyExampleOnlyNotARealKey00";
let appSources: AppSource[] = [
  { name: "official", url: "https://apps.example.com/official/index.json", public_key: fakeKey + " official", fingerprint: "SHA256:ExampleOnlyNotARealFingerprint0000000000000000", builtin: true, synced_at: scene === "official" ? "" : hoursAgo(2), app_count: 3, last_error: "" },
  {
    name: "team",
    url: "https://apps.example.com/team/index.json",
    public_key: fakeKey + " team",
    fingerprint: "SHA256:ExampleOnlyNotARealFingerprintTeam000000000000",
    builtin: false,
    synced_at: hoursAgo(30),
    app_count: 1,
    last_error: "fetch https://apps.example.com/team/index.json.sig: 404 Not Found",
  },
];

const installed: Record<string, string[]> = { dev1: ["claude-code", "claude-desktop", "firefox"], apptest: ["claude-desktop"], dev2: ["firefox"] };
// the apps an upgrade reached, by vm/app
const upgraded = new Set<string>();
let shortcuts: { key: string; place: "desktop" | "start" }[] = [{ key: "dev1/claude-desktop", place: "start" }];

const taskListeners: ((task: Task) => void)[] = [];
const outputListeners: ((output: TaskOutput) => void)[] = [];
let ids = 0;

type Say = (line: string) => void;
// Report passes on what a command says of its steps, as a progress
// event of pvm does.
type Report = (progress: Progress) => void;

// A step plays its output and its effect; throwing fails it. alive is
// false once the task was cancelled, and an effect does not take place.
interface Step {
  command: string;
  play(say: Say, report: Report, alive: () => boolean): Promise<void>;
}

// Failure is a failed command that names the step it failed in.
class Failure extends Error {
  constructor(
    message: string,
    readonly step: string,
  ) {
    super(message);
  }
}

// The mock's clock: SPEED seconds of pvm's work pass in one.
const SPEED = 8;
const TICK = 400;
const MiB = 1 << 20;

interface Spec {
  id: string;
  label: string;
  // usual is what the step took on this host before, in seconds
  usual?: number;
  parts?: Spec[];
}

interface Tracked {
  step: ProgressStep;
  usual: number | null;
  began: number;
  parts: Tracked[];
}

// What a command says of its steps while it runs. A step is named by its
// path: the ids from the top, joined by "/".
interface Progress {
  start(path: string, detail?: string): void;
  detail(path: string, text: string): void;
  bytes(path: string, done: number, total: number, rate: number, detail?: string): void;
  count(path: string, unit: "packages" | "percent", done: number, total: number, detail: string): void;
  done(path: string, detail?: string): void;
  skip(path: string, detail: string): void;
  fail(path: string, message: string): void;
  // at is the step at work
  at(): string;
  read(): { steps: ProgressStep[]; eta: number | null };
}

const sub = (id: string, label: string, state: ProgressStep["state"], more: Partial<ProgressStep> = {}): ProgressStep => ({ id, label, state, detail: "", done: 0, total: 0, unit: "", rate_bps: 0, eta_sec: null, elapsed_ms: 0, steps: [], ...more });

// track follows the steps of one command by the rules of pvm's tracker.
// The time left of a step comes from a measured byte rate, or from what
// the step took on this host before, and is unknown without either. A
// step with steps of its own adds theirs up, and has none while one of
// them has none.
function track(specs: Spec[]): Progress {
  const all = new Map<string, Tracked>();
  const above = new Map<Tracked, Tracked>();
  const build = (s: Spec, prefix: string): Tracked => {
    const node: Tracked = { step: sub(s.id, s.label, "pending"), usual: s.usual ?? null, began: 0, parts: (s.parts ?? []).map((p) => build(p, prefix + s.id + "/")) };
    node.parts.forEach((p) => above.set(p, node));
    all.set(prefix + s.id, node);
    return node;
  };
  const top = specs.map((s) => build(s, ""));
  let at = "";
  const get = (path: string): Tracked => {
    const node = all.get(path);
    if (!node) {
      throw new Error("the mock has no step " + path);
    }
    return node;
  };
  const elapsed = (n: Tracked): number => Math.round((performance.now() - n.began) * SPEED);
  const end = (n: Tracked, state: "done" | "failed"): void => {
    if (n.step.state === "running") {
      n.step.elapsed_ms = elapsed(n);
    }
    n.step.state = state;
  };
  // sum is the time the steps still take; null when one of them has none
  const sum = (nodes: Tracked[]): { eta: number | null; some: boolean } => {
    let total = 0;
    let known = true;
    let some = false;
    for (const n of nodes) {
      const s = n.step;
      if (s.state === "running") {
        s.elapsed_ms = elapsed(n);
      }
      let remains = s.state === "running" || s.state === "pending";
      if (n.parts.length > 0) {
        const inner = sum(n.parts);
        s.eta_sec = inner.eta;
        remains = inner.some;
      } else if (!remains) {
        s.eta_sec = null;
      } else if (s.state === "running" && s.unit === "bytes" && s.total > 0) {
        s.eta_sec = s.rate_bps > 0 ? Math.ceil(Math.max(0, s.total - s.done) / s.rate_bps) : null;
      } else if (n.usual === null) {
        s.eta_sec = null;
      } else {
        s.eta_sec = s.state === "running" ? Math.max(0, Math.ceil(n.usual - s.elapsed_ms / 1000)) : n.usual;
      }
      if (remains) {
        some = true;
        known &&= s.eta_sec !== null;
        total += s.eta_sec ?? 0;
      }
    }
    return { eta: some && known ? total : null, some };
  };
  const shape = (n: Tracked): ProgressStep => ({ ...n.step, steps: n.parts.map(shape) });
  return {
    start(path, detail = "") {
      const n = get(path);
      const parent = above.get(n);
      if (parent && parent.step.state === "pending") {
        parent.step.state = "running";
        parent.began = performance.now();
      }
      n.step.state = "running";
      n.began = performance.now();
      n.step.detail = detail || n.step.detail;
      at = path;
    },
    detail: (path, text) => void (get(path).step.detail = text),
    bytes(path, done, total, rate, detail) {
      Object.assign(get(path).step, { unit: "bytes", done, total, rate_bps: Math.round(rate) }, detail === undefined ? {} : { detail });
    },
    count(path, unit, done, total, detail) {
      Object.assign(get(path).step, { unit, done, total, detail });
    },
    done(path, detail = "") {
      const n = get(path);
      end(n, "done");
      n.step.detail = detail || n.step.detail;
      if (n.step.unit === "percent") {
        n.step.done = n.step.total;
      }
    },
    skip(path, detail) {
      Object.assign(get(path).step, { state: "skipped", detail });
    },
    fail(path, message) {
      const n = get(path);
      end(n, "failed");
      n.step.detail = message;
      const parent = above.get(n);
      if (parent) {
        end(parent, "failed");
      }
    },
    at: () => at,
    read: () => ({ eta: sum(top).eta, steps: top.map(shape) }),
  };
}

// spend runs a step for so many of the mock's seconds, reporting as it
// goes.
async function spend(p: Progress, report: Report, path: string, seconds: number, detail = ""): Promise<void> {
  p.start(path, detail);
  for (let left = (seconds * 1000) / SPEED; left > 0; left -= TICK) {
    report(p);
    await sleep(Math.min(TICK, left));
  }
  p.done(path);
}

// transfer moves bytes at the given rates, in MiB a second, one for each
// tick; the last holds to the end. A rate of 0 is the moment before one
// is measured. A total of 0 is a transfer whose size the sender does not
// say: it ends when the rates do.
async function transfer(p: Progress, report: Report, path: string, total: number, rates: number[], detail?: (done: number) => string): Promise<void> {
  p.start(path);
  let done = 0;
  for (let i = 0; total > 0 ? done < total : i < rates.length; i++) {
    const rate = rates[Math.min(i, rates.length - 1)] * MiB;
    p.bytes(path, done, total, rate, detail?.(done));
    report(p);
    await sleep(TICK);
    done += (Math.max(rate, MiB) * TICK * SPEED) / 1000;
    done = Math.round(total > 0 ? Math.min(total, done) : done);
  }
  p.bytes(path, done, total, rates[rates.length - 1] * MiB, detail?.(done));
}

const publish = (task: Task): void => taskListeners.forEach((f) => f(structuredClone(task)));

// The daemon's /v1/events: it tells of a change once a request that changes
// something has run, a little later, many in a row as one. The stages of a
// VM that starts are not told.
const stateListeners: (() => void)[] = [];
let telling = 0;
function tellState(): void {
  window.clearTimeout(telling);
  telling = window.setTimeout(() => stateListeners.forEach((f) => f()), 150);
}

// runTask runs the steps in order and stops at the first that fails, as
// runTask in internal/desktop does. create is the name of the VM a create
// makes: such a task says whether the VM exists once it failed.
// The tasks asked to stop after the step at work.
const stopping = new Set<number>();
const runningIds = new Set<number>();
// A test, a download or a sync stops at once, as its subprocess is
// cancelled: StopTask calls its cancel.
const cancels = new Map<number, () => void>();
const cancelled = new Set<number>();
const cancellable = (title: string): boolean => /^(Test exit |Install QEMU|Sync app source|Install app plugin |Fetch base image |Bake image )/.test(title);

async function runTask(title: string, steps: Step[], create = ""): Promise<Task> {
  const task: Task = {
    id: ++ids,
    title,
    steps: steps.map((s) => ({ command: s.command, state: "pending", step_id: "", failed_step: "", eta_sec: null, elapsed_ms: 0, substeps: [] })),
    done: false,
    ok: false,
    error: "",
    failed_step: "",
    eta_sec: null,
    vm_created: false,
    can_retry_create: false,
    remaining: [],
  };
  runningIds.add(task.id);
  try {
    return await playTask(task, steps, create);
  } finally {
    runningIds.delete(task.id);
    stopping.delete(task.id);
    cancels.delete(task.id);
    cancelled.delete(task.id);
  }
}

async function playTask(task: Task, steps: Step[], create: string): Promise<Task> {
  for (const [i, step] of steps.entries()) {
    if (stopping.has(task.id)) {
      task.done = true;
      task.error = create !== "" ? "creation cancelled" : "stopped before this step; the steps from here on did not run";
      task.eta_sec = null;
      task.vm_created ||= create !== "" && i > 0;
      task.remaining = steps.slice(i).map((s) => s.command);
      publish(task);
      return structuredClone(task);
    }
    const now = task.steps[i];
    now.state = "running";
    publish(task);
    tellState();
    const began = performance.now();
    const alive = (): boolean => !cancelled.has(task.id);
    const stop = new Promise<never>((_, reject) => {
      if (cancellable(task.title)) {
        cancels.set(task.id, () => reject(new Error("cancelled")));
      }
    });
    try {
      await Promise.race([
        step.play(
          (line) => alive() && outputListeners.forEach((f) => f({ id: task.id, step: i, line })),
          (progress) => {
            if (!alive()) {
              return;
            }
            const said = progress.read();
            now.substeps = said.steps;
            now.step_id = progress.at() || now.step_id;
            now.elapsed_ms = Math.round((performance.now() - began) * SPEED);
            now.eta_sec = task.eta_sec = said.eta;
            publish(task);
          },
          alive,
        ),
        stop,
      ]);
    } catch (e) {
      now.state = "failed";
      now.eta_sec = task.eta_sec = null;
      task.done = true;
      task.error = e instanceof Error ? e.message : String(e);
      if (e instanceof Failure) {
        now.failed_step = task.failed_step = e.step;
      }
      if (create !== "") {
        // past its first command the VM exists
        task.vm_created = i > 0 || machines.some((m) => m.name === create);
        task.can_retry_create = !task.vm_created;
      }
      task.remaining = steps.slice(i + 1).map((s) => s.command);
      publish(task);
      return structuredClone(task);
    }
    now.state = "done";
    now.eta_sec = null;
    task.vm_created ||= create !== "" && i === 0;
  }
  task.done = task.ok = true;
  task.eta_sec = null;
  publish(task);
  tellState();
  return structuredClone(task);
}

// said is a step that prints its lines over a while, then takes effect.
// failing is a step that fails with pvm's words.
const failing = (command: string, error: string): Step => ({
  command,
  async play(say) {
    await sleep(400);
    say("error: " + error);
    throw new Error(error);
  },
});

function said(command: string, lines: string[], effect: () => void = () => {}, ms = 500): Step {
  return {
    command,
    async play(say, _report, alive) {
      for (const line of lines) {
        await sleep(ms);
        say(line);
      }
      await sleep(ms);
      if (alive()) {
        effect();
      }
    },
  };
}

const machine = (name: string): Machine => {
  const m = machines.find((x) => x.name === name);
  if (!m) {
    throw new Error("vm " + name + " does not exist");
  }
  return m;
};

// The steps of a start, and what each took on this host before.
const startSpecs = (): Spec[] => [
  { id: "gateway", label: "Gateway and route", usual: 3 },
  { id: "boot", label: "Boot and cloud-init", usual: 34 },
  { id: "agent", label: "Guest agent", usual: 9 },
  { id: "ready", label: "Ready", usual: 1 },
];
// What the daemon says of each stage.
const stageSays: Record<string, string> = { boot: "qemu pid up (1.4s)", provision: "waiting for ssh (cloud-init running)", ssh: "SSH and cloud-init ready", agent: "installing the guest agent" };
const stageStep = (stage: string): string => (stage === "agent" ? "agent" : "boot");

// startStep starts a VM and follows its stages, as the app's own wait
// does. broken never gets past provisioning. Neither does a VM whose
// cloud-init failed: a restart does not run it again.
function startStep(name: string, pace = 1300): Step {
  return {
    command: "pvm start " + name,
    async play(say, report) {
      const m = machine(name);
      const fix = name === "broken" ? "restart" : m.fix === "recreate" || (name.startsWith("stuck") && !failedOnce.has(name)) ? "recreate" : undefined;
      m.hint = "";
      m.fix = undefined;
      const p = track(startSpecs());
      m.state = "starting";
      m.stage = "boot";
      await spend(p, report, "gateway", 2);
      for (const stage of ["boot", "provision", "ssh", "agent"]) {
        m.state = "starting";
        m.stage = stage;
        if (stage === "agent") {
          p.done("boot");
        }
        if (stage === "boot" || stage === "agent") {
          p.start(stageStep(stage), stageSays[stage]);
        } else {
          p.detail("boot", stageSays[stage]);
        }
        say(name + ": starting (" + stage + ")");
        for (let left = pace; left > 0; left -= TICK) {
          report(p);
          await sleep(Math.min(TICK, left));
        }
        // the wait ends without one more word of the steps, as the app's does
        if (machine(name).state !== "starting") {
          throw new Failure(name + " stopped before it was ready; see `pvm logs " + name + "`", "boot");
        }
        if (fix && stage === "provision") {
          failedOnce.add(name);
          m.state = "failed";
          m.stage = "";
          m.fix = fix;
          m.hint = fix === "recreate" ? stuckHint(name) : brokenHint;
          p.fail("boot", m.hint);
          report(p);
          throw new Failure(name + " failed: " + m.hint, "boot");
        }
      }
      p.done("agent");
      p.start("ready");
      p.done("ready");
      m.state = "ready";
      m.started = Date.now();
      m.stage = "";
      say(name + ": ready");
      report(p);
    },
  };
}

// waitStep follows a VM that is starting already, as the step that only
// waits does in internal/desktop. It knows the stages and no times.
function waitStep(name: string): Step {
  return {
    command: "pvm start " + name,
    async play(say, report) {
      const p = track(startSpecs().map(({ id, label }) => ({ id, label })));
      p.start("gateway");
      p.done("gateway");
      let shown = "";
      for (;;) {
        const m = machine(name);
        if (m.state === "ready") {
          ["boot", "agent", "ready"].forEach((id) => p.done(id));
          say(name + ": ready");
          report(p);
          return;
        }
        if (m.state === "failed") {
          p.fail(p.at() || "boot", m.hint);
          report(p);
          throw new Failure(name + " failed: " + m.hint, "boot");
        }
        if (m.state === "stopped") {
          throw new Failure(name + " stopped before it was ready; see `pvm logs " + name + "`", "boot");
        }
        if (m.stage !== "" && m.stage !== shown) {
          shown = m.stage;
          if (m.stage === "agent") {
            p.done("boot");
          }
          p.start(stageStep(m.stage), stageSays[m.stage]);
          say(name + ": starting (" + m.stage + ")");
          report(p);
        }
        await sleep(300);
      }
    },
  };
}

// startFirst is what a task given start runs before `pvm app`: a start
// for a stopped VM, a wait for a starting one, nothing for the rest.
function startFirst(name: string, start: boolean): Step[] {
  const m = machines.find((x) => x.name === name);
  if (!start || !m) {
    return [];
  }
  return m.state === "stopped" ? [startStep(name)] : m.state === "starting" ? [waitStep(name)] : [];
}

// appStep is `pvm app`, which refuses a VM that is not running or failed.
function appStep(name: string, args: string): Step {
  return {
    command: "pvm app " + name + args,
    async play() {
      await sleep(500);
      if (machine(name).state === "stopped") {
        throw new Error("vm " + name + " is not running; pvm start " + name);
      }
      if (machine(name).state === "failed") {
        throw new Error("vm " + name + " failed to start; see pvm logs " + name);
      }
    },
  };
}

const appArgs = (target: string): string => (/^https?:\/\/\S+$/.test(target.trim()) ? " " : " -- ") + target.trim();

// configFlags passes the flags in the order the backend does.
function configFlags(c: AppConfig): string[] {
  const order: [keyof AppConfig, string][] = [
    ["clipboard", "--clipboard"],
    ["drop", "--drop"],
    ["notifications", "--notifications"],
    ["audio", "--audio"],
    ["audio_silence", "--audio-silence"],
    ["scale", "--scale"],
    ["keyring", "--keyring"],
    ["passkeys", "--passkeys"],
    ["gpu", "--gpu"],
    ["motion", "--motion"],
    ["touch", "--touch"],
    ["render_cpus", "--render-cpus"],
  ];
  return order.filter(([key]) => c[key] !== "").map(([key, flag]) => flag + " " + c[key]);
}

const configure = (name: string, c: AppConfig): Step =>
  said("pvm app config " + name + " " + configFlags(c).join(" "), ["app settings saved"], () => {
    const now = (appSettings[name] ??= bareConfig());
    appSettings[name] = {
      clipboard: c.clipboard || now.clipboard,
      drop: c.drop || now.drop,
      notifications: c.notifications || now.notifications,
      audio: c.audio || now.audio,
      audio_silence: c.audio_silence || now.audio_silence,
      render_cpus: c.render_cpus || now.render_cpus,
      scale: c.scale || now.scale,
      keyring: c.keyring || now.keyring,
      passkeys: c.passkeys || now.passkeys,
      gpu: c.gpu || now.gpu,
      motion: c.motion || now.motion,
      touch: c.touch || now.touch,
      motion_mode: now.motion_mode,
      virgl: now.virgl,
      virgl_next: now.virgl_next,
      virgl_off_next: now.virgl_off_next,
      virgl_ok: now.virgl_ok,
      running_apps: now.running_apps,
    };
  });

// resizeSteps passes `pvm resize` only what differs, around a stop and a
// start when the VM runs, as ResizeVM in internal/desktop does.
function resizeSteps(m: Machine, r: Resources): Step[] {
  const flags = [r.disk_gb !== m.disk_gb && String(r.disk_gb), r.cpus !== m.cpus && "--cpus " + r.cpus, r.mem_mb !== m.mem_mb && "--mem " + r.mem_mb].filter(
    (f): f is string => f !== false,
  );
  const lines = [
    r.cpus !== m.cpus && m.name + ": cpus set to " + r.cpus,
    r.mem_mb !== m.mem_mb && m.name + ": memory set to " + r.mem_mb + " MB",
    r.disk_gb !== m.disk_gb && m.name + ": disk resized to " + r.disk_gb + "G",
  ].filter((l): l is string => l !== false);
  const resize = said("pvm resize " + m.name + " " + flags.join(" "), lines, () => Object.assign(m, r));
  if (m.state === "stopped") {
    return [resize];
  }
  const stop = said("pvm stop " + m.name, ["stopped " + m.name], () => {
    m.state = "stopped";
    m.stage = m.hint = "";
  });
  return [stop, resize, startStep(m.name)];
}

// The steps of each program's install, and what they took on this host
// before. Codex was never installed here, so its steps have no time to
// expect.
const appSteps: Record<string, Spec[]> = {
  "claude-code": [
    { id: "repository", label: "APT repository", usual: 4 },
    { id: "download", label: "Download packages", usual: 12 },
    { id: "install", label: "Install Claude Code", usual: 9 },
  ],
  "claude-desktop": [
    { id: "repository", label: "APT repository", usual: 4 },
    { id: "download", label: "Download packages", usual: 21 },
    { id: "install", label: "Install Claude Desktop", usual: 14 },
  ],
  codex: [
    { id: "download", label: "Download installer" },
    { id: "install", label: "Install Codex CLI" },
  ],
  firefox: [
    { id: "repository", label: "Package repository", usual: 5 },
    { id: "download", label: "Download Firefox", usual: 18 },
    { id: "install", label: "Install and connect plugs", usual: 16 },
  ],
};

function installStep(name: string, apps: string[]): Step {
  return {
    command: "pvm app install " + name + " " + apps.join(" "),
    async play(say, report) {
      const chosen = catalog().filter((a) => apps.includes(a.id));
      const has = (id: string): boolean => (installed[name] ?? []).includes(id);
      const windows = chosen.some((a) => a.window);
      const p = track([...(windows ? [{ id: "xpra", label: "Xpra app support", usual: 14 }] : []), ...chosen.map((a) => ({ id: a.id, label: a.name, parts: appSteps[a.id] ?? [] }))]);
      if (windows && catalog().some((a) => a.window && has(a.id))) {
        p.skip("xpra", "already installed");
      } else if (windows) {
        await spend(p, report, "xpra", 14);
      }
      for (const a of chosen) {
        for (const s of appSteps[a.id] ?? []) {
          if (has(a.id)) {
            p.skip(a.id + "/" + s.id, "already installed");
            continue;
          }
          say(a.id + ": " + s.label);
          await spend(p, report, a.id + "/" + s.id, s.usual ?? 13);
        }
        p.done(a.id);
        say("installed " + a.id);
        report(p);
      }
      installed[name] = [...new Set([...(installed[name] ?? []), ...apps])];
    },
  };
}

// bake plays the preparing of an image inside a create. A build VM that
// an earlier failure left is resumed: its base image is on disk and its
// packages are fetched.
async function bake(image: string, p: Progress, say: Say, report: Report, fails: boolean): Promise<void> {
  const [distro, version] = image.split(":");
  const file = distro === "ubuntu" ? "ubuntu-" + version + "-server-cloudimg-amd64.img" : "debian-" + version + "-genericcloud-amd64.qcow2";
  const at = (id: string): string => "bake/bake." + id;
  if (keptBuilds.has(image)) {
    say("resuming the build vm of " + image + " (reusing cached packages)");
    p.start(at("download"));
    p.done(at("download"), "cached (620 MiB)");
    p.skip(at("prefetch"), "fetched by the build VM that was kept");
  } else {
    say("downloading " + file);
    await transfer(p, report, at("download"), 620 * MiB, [0, 0, 0, 14.2, 18.4, 21.7, 19.3, 16.8, 22.4, 20.6], () => file);
    p.done(at("download"), file);
    say("fetching 340 packages");
    await transfer(p, report, at("prefetch"), 412 * MiB, [0, 7.2, 9.6, 8.1, 10.4, 6.9, 9.2], (done) => Math.round((done / (412 * MiB)) * 340) + " / 340 packages");
    p.done(at("prefetch"));
  }
  say("upgrading and installing 615 packages");
  p.start(at("packages"));
  const most = fails ? 412 : 615;
  for (let done = 0, i = 0; ; done = Math.min(most, done + 17 + ((i++ * 7) % 11))) {
    p.count(at("packages"), "packages", done, 615, done + " / 615 packages");
    report(p);
    if (done === most) {
      break;
    }
    await sleep(TICK);
  }
  if (fails) {
    keptBuilds.add(image);
    const why = "provision: apt-get install exited with status 100: unable to fetch some archives";
    say("E: Unable to fetch some archives, maybe run apt-get update or try with --fix-missing?");
    say("build vm kept for resume; rerun to continue with cached packages, or pass --fresh to start over");
    p.fail(at("packages"), why);
    report(p);
    throw new Failure(why, "bake.packages");
  }
  p.done(at("packages"));
  say("installing the Firefox snap");
  // the snap store does not say how much there is to come
  await transfer(p, report, at("firefox"), 0, [0, 3.8, 5.2, 4.4, 6.1, 5.6, 4.9, 5.8, 5.1], () => "firefox and its content snaps");
  p.done(at("firefox"));
  say("flattening the disk");
  p.start(at("flatten"), "converting disk image");
  for (let percent = 0; percent < 100; percent += 9) {
    p.count(at("flatten"), "percent", percent, 100, percent + "%");
    report(p);
    await sleep(TICK);
  }
  p.done(at("flatten"), "100%");
  p.done("bake");
  keptBuilds.delete(image);
  goldenMade(image);
  say("prepared " + image);
}

// What the steps of a bake took when this host prepared an image before.
// The download has no such time: its rate tells.
const bakeSteps = (): Spec[] => [
  { id: "bake.download", label: "Download base image" },
  { id: "bake.prefetch", label: "Prefetch packages", usual: 44 },
  { id: "bake.packages", label: "Upgrade and install packages", usual: 92 },
  { id: "bake.firefox", label: "Install Firefox snap", usual: 26 },
  { id: "bake.flatten", label: "Flatten image", usual: 38 },
];

function createSteps(r: CreateRequest): Step[] {
  const flags = configFlags(r.app_config);
  const again = r.name.startsWith("retry");
  return [
    {
      command: "pvm create --name " + r.name + " --image " + r.image + " --user " + r.user + " --cpus " + r.cpus + " --mem " + r.mem_mb + " --disk " + r.disk_gb + " --no-start" + (r.qemu === "" ? "" : " --qemu " + r.qemu),
      async play(say, report) {
        const bakes = again || !(images.find((i) => i.spec === r.image)?.golden ?? true);
        const p = track([
          { id: "bake", label: "Prepare golden image", parts: bakes ? bakeSteps() : [] },
          { id: "disk", label: "Create disk", usual: 3 },
        ]);
        if (bakes) {
          const fails = again && !failedOnce.has(r.name);
          if (fails) {
            failedOnce.add(r.name);
          }
          await bake(r.image, p, say, report, fails);
        } else {
          p.skip("bake", r.image + " is prepared");
        }
        await spend(p, report, "disk", 3, r.disk_gb + " GB");
        machines.push({ name: r.name, image: r.image, cpus: r.cpus, mem_mb: r.mem_mb, disk_gb: r.disk_gb, state: "stopped", stage: "", hint: "", route: "", qemu: r.qemu || undefined, user: r.user });
        say("created " + r.name);
        report(p);
      },
    },
    ...(r.exit === "" || r.exit === "default" ? [] : [said("pvm route " + r.name + " --via " + r.exit, [r.name + " -> " + r.exit], () => (machine(r.name).route = r.exit))]),
    ...(flags.length === 0 ? [] : [configure(r.name, r.app_config)]),
    startStep(r.name),
    ...(r.apps.length === 0 ? [] : [installStep(r.name, r.apps)]),
  ];
}

const one = (title: string, command: string, lines: string[] = [], effect?: () => void): Promise<Task> => runTask(title, [said(command, lines, effect)]);

// The creates the daemon keeps, as it plans their steps: createSteps
// plays them in phases, each the steps of one command.
let createJobs: CreateJob[] = [];
// the tasks that play a kept create, to cancel it, and the creates
// cancelled while they ran, which the daemon forgets
const jobTasks = new Map<string, number>();
const jobPromises = new Map<string, Promise<Task>>();
const cancelledJobs = new Set<string>();
const phaseIds = (r: CreateRequest): string[][] => [
  ["image", "disk"],
  ...(r.exit === "" || r.exit === "default" ? [] : [["route"]]),
  ...(configFlags(r.app_config).length === 0 ? [] : [["app_config"]]),
  ["gateway", "boot", "agent", "ready"],
  ...(r.apps.length === 0 ? [] : [["apps"]]),
];
// from is the first phase a job has not done
const firstUndone = (job: CreateJob): number => Math.max(0, phaseIds(job.request).findIndex((ids) => !ids.every((id) => job.completed_steps.includes(id))));
const jobRecord = (r: CreateRequest, status: CreateJob["status"], more: Partial<CreateJob> = {}): CreateJob => {
  const completed = more.completed_steps ?? [];
  const phases = phaseIds(r);
  const rawSteps = createSteps(r).map((s, i) => {
    const done = phases[i].every((id) => completed.includes(id));
    return {
      command: s.command,
      state: (done ? "done" : status === "running" && i === phases.findIndex((p) => !p.every((id) => completed.includes(id))) ? "running" : i === phases.findIndex((p) => !p.every((id) => completed.includes(id))) ? "failed" : "pending") as Task["steps"][number]["state"],
      step_id: phases[i][0] ?? "",
      failed_step: !done && status !== "running" ? (more.failed_step ?? more.current_step ?? "") : "",
      eta_sec: null,
      elapsed_ms: 0,
      substeps: [] as ProgressStep[],
    };
  });
  return {
    name: r.name,
    job_id: status === "running" ? "job-" + r.name : "",
    status,
    current_step: "image",
    completed_steps: [],
    failed_step: "",
    error: "",
    vm_created: machines.some((m) => m.name === r.name),
    updated_at: new Date().toISOString(),
    steps: rawSteps,
    logs: [],
    request: structuredClone(r),
    ...more,
  };
};

// playJob plays a create from its phase from on, as a running job. One
// that fails stays to resume; one that ends or is cancelled is dropped.
function playJob(r: CreateRequest, from: number): Promise<Task> {
  const phases = phaseIds(r);
  const done = phases.slice(0, from).flat();
  createJobs = [...createJobs.filter((j) => j.name !== r.name), jobRecord(r, "running", { completed_steps: done, current_step: phases[from]?.[0] ?? "" })];
  // runTask numbers the task next
  jobTasks.set(r.name, ids + 1);
  const promise = runTask("Create " + r.name, createSteps(r).slice(from), r.name).then((task) => {
    jobTasks.delete(r.name);
    jobPromises.delete(r.name);
    createJobs = createJobs.filter((j) => j.name !== r.name);
    if (task.ok || cancelledJobs.delete(r.name)) {
      return task;
    }
    const at = from + Math.max(0, task.steps.findIndex((st) => st.state !== "done"));
    const failed = at === 0 ? (machines.some((m) => m.name === r.name) ? "disk" : "image") : phases[at][0] === "gateway" ? "boot" : phases[at][0];
    createJobs.push(jobRecord(r, "failed", { completed_steps: phases.slice(0, at).flat(), current_step: failed, failed_step: failed, error: task.error, steps: task.steps }));
    return task;
  });
  jobPromises.set(r.name, promise);
  return promise;
}

if (scene === "jobs" || scene === "cancelfail") {
  const request = (name: string, image: string, exit: string, apps: string[]): CreateRequest => ({
    name,
    image,
    user: "dev",
    cpus: 2,
    mem_mb: 4096,
    disk_gb: 20,
    exit,
    app_config: { ...bareConfig(), clipboard: "", drop: "", notifications: "", audio: "", audio_silence: "", render_cpus: "", scale: "", keyring: "", passkeys: "", gpu: "", motion: "" },
    apps,
    qemu: "",
    virgl: false,
  });
  machines.push(
    { name: "dev3", image: "debian:13", cpus: 2, mem_mb: 4096, disk_gb: 20, state: "stopped", stage: "", hint: "", route: "my-warp", user: "dev" },
    { name: "web1", image: "ubuntu:26.04", cpus: 2, mem_mb: 4096, disk_gb: 20, state: "stopped", stage: "", hint: "", route: "my-exit", user: "dev" },
  );
  createJobs = [
    jobRecord(request("dev3", "debian:13", "my-warp", ["claude-code"]), "interrupted", {
      completed_steps: ["image", "disk", "route"],
      current_step: "boot",
      error: "interrupted by daemon or host restart; resume to continue",
      updated_at: hoursAgo(5),
    }),
    jobRecord(request("lab", "ubuntu:24.04", "default", []), "failed", {
      current_step: "image",
      failed_step: "image/download",
      error: "bake: installing packages failed: temporary failure resolving the package mirror (exit status 100)",
      updated_at: hoursAgo(0.4),
      logs: [{ id: 0, step: 0, line: "downloading ubuntu-24.04-server-cloudimg-amd64.img" }],
      steps: [
        {
          command: "pvm create --name lab --image ubuntu:24.04 --user dev --cpus 2 --mem 4096 --disk 20 --no-start",
          state: "failed",
          step_id: "image/download",
          failed_step: "image/download",
          eta_sec: null,
          elapsed_ms: 0,
          substeps: [
            sub("image", "Prepare golden image", "failed", {
              steps: [
                sub("download", "Base image download", "failed", {
                  unit: "bytes",
                  done: 316 * MiB,
                  total: 620 * MiB,
                }),
              ],
            }),
            sub("disk", "Create disk", "pending"),
          ],
        },
        { command: "pvm start lab", state: "pending", step_id: "boot", failed_step: "", eta_sec: null, elapsed_ms: 0, substeps: [] },
      ],
    }),
    jobRecord(request("web1", "ubuntu:26.04", "my-exit", ["firefox"]), "running", { completed_steps: ["image", "disk", "route"], current_step: "boot" }),
  ];
}

// When each Mihomo exit's nodes were last tested, and which were measured.
const mihomoTested = new Map<string, string>();
const mihomoSpeed = new Map<string, Set<string>>();
function nodeHealth(exit: string, i: number): NodeHealth {
  const n = exitNode(exit);
  const reachable = i % 5 !== 4;
  const udp = reachable && i % 3 !== 2;
  const measured = reachable && (i % 2 === 0 || (mihomoSpeed.get(exit)?.has(n?.pool?.[i] ?? "") ?? false));
  return {
    reachable,
    latency_ms: reachable ? 90 + ((i * 137) % 900) : 0,
    udp,
    udp_error: reachable && !udp ? "udp associate: general SOCKS server failure" : "",
    error: reachable ? "" : "dial tcp: i/o timeout",
    mbps: measured ? 20 + ((i * 31) % 180) : 0,
    speed_at: measured ? (mihomoTested.get(exit) ?? hoursAgo(2)) : "",
  };
}

// A route the scene has down: the first exit of my-failover in failover,
// both of them in groupdown.
const exitDown = (name: string): boolean => (scene === "groupdown" && (name === "my-exit" || name === "my-warp")) || (scene === "failover" && name === "my-exit");
const rttOf = (name: string): number => 18 + ([...name].reduce((n, c) => n + c.charCodeAt(0), 0) % 70);

// testRoute plays pvm exit test of anything a VM can be routed through:
// an exit, an exit group, a split-rule group, direct or the default. A
// group answers when one of its members or targets does.
function testRoute(name: string, speed: boolean): Promise<Task> {
  const title = "Test exit " + name;
  const command = "pvm exit test " + name + (speed ? " --speed" : "");
  const target = name === "default" ? defaultExit || "direct" : name;
  const play = (lines: string[], error = ""): Promise<Task> =>
    runTask(title, [
      error === ""
        ? said(command, lines, () => {}, 450)
        : {
            command,
            async play(say) {
              for (const line of lines) {
                await sleep(450);
                say(line);
              }
              await sleep(300);
              say("error: " + error);
              throw new Error(error);
            },
          },
    ]);
  const probe = (to: string): string => {
    const g = exitGroups.find((x) => x.name === to);
    const up = g ? g.members.some((m) => !exitDown(m)) : to === "direct" || !exitDown(to);
    return "  " + to + ": " + (up ? "ok (" + rttOf(to) + "ms)" : "failed (dial tcp " + (exitNode(to)?.endpoint ?? to) + ": i/o timeout)");
  };
  const answered = (lines: string[]): number => lines.filter((l) => l.includes(": ok (")).length;
  if (target === "noexit") {
    return play([], "noexit blocks all network access and cannot be tested for internet reachability");
  }
  if (target === "direct") {
    return play(["direct internet reachability: ok (" + rttOf("direct") + "ms)"]);
  }
  const group = exitGroups.find((g) => g.name === target);
  if (group) {
    const lines = group.members.map(probe);
    const n = answered(lines);
    return play(
      ["testing exit group " + target + " (" + group.members.join(", ") + ")...", ...lines, ...(n > 0 ? ["exit group " + target + ": " + n + " of " + lines.length + " member(s) reachable"] : [])],
      n > 0 ? "" : "exit group " + JSON.stringify(target) + " has no reachable members",
    );
  }
  const rg = ruleGroups.find((g) => g.name === target);
  if (rg) {
    const proxied = [...new Set(rg.rules.filter((r) => r.action === "proxy" && r.exit !== "" && r.exit !== "noexit").map((r) => r.exit))];
    const targets = proxied.length > 0 ? proxied : rg.rules.some((r) => r.action === "direct") ? ["direct"] : [];
    if (targets.length === 0) {
      return play([], "split-rule group " + JSON.stringify(target) + " has no reachable internet target (only noexit/internal rules)");
    }
    const lines = targets.map(probe);
    const n = answered(lines);
    return play(
      ["testing split-rule group " + target + " (" + targets.join(", ") + ")...", ...lines, ...(n > 0 ? ["split-rule group " + target + ": " + n + " of " + lines.length + " target(s) reachable"] : [])],
      n > 0 ? "" : "split-rule group " + JSON.stringify(target) + " has no reachable targets",
    );
  }
  const n = exitNode(target);
  if (!n) {
    return refuse("exit, exit group, or split-rule group " + JSON.stringify(name) + " not found");
  }
  if (exitDown(target)) {
    return play(["dialing " + target + " (" + n.endpoint + ")..."], "wireguard handshake with " + target + " failed: dial tcp " + n.endpoint + ": i/o timeout");
  }
  return n.kind === "mihomo"
    ? play(["probing " + target + " through a Mihomo core on this host...", "egress=ok: public exit ip=203.0.113.30 via cloudflare country=JP tz=Asia/Tokyo"])
    : play(["wireguard handshake: ok", "tcp probe: ok (22 ms)", "udp probe: ok (24 ms)", "icmp probe: ok (21 ms)", ...(speed ? ["avg: 18.2 MB/s, rtt 22ms"] : []), "egress=ok: public exit ip=" + n.endpoint.replace(/:\d+$/, "") + " via ipinfo country=JP tz=Asia/Tokyo"]);
}

// exitTest plays pvm exit test: reachability through the tunnel or the
// proxy, and the speed when asked.
function exitTest(name: string, req: ExitTestRequest): Promise<Task> {
  const n = exitNode(name);
  if (!n) {
    return refuse("exit " + name + " does not exist");
  }
  const flags = [
    req.speed ? "--speed" : "",
    req.transport ? "--transport " + req.transport : "",
    req.node ? "--node " + JSON.stringify(req.node) : "",
    req.chain_only ? "--chain-only" : "",
    req.concurrency > 0 ? "--concurrency " + req.concurrency : "",
  ].filter(Boolean);
  const command = ["pvm exit test", name, ...flags].join(" ");
  if (n.kind === "mihomo") {
    const all = n.pool ?? [];
    const picked = req.node ? req.node.split(",") : req.chain_only ? (n.chain ?? []) : all;
    const what = "reachability (TCP + UDP) and latency" + (req.speed ? ", then bandwidth one node at a time (up to about 15 s each)" : "");
    const desc = req.chain_only ? "the active chain of " + name : req.node ? picked.length + " selected node(s) of " + name : "the " + all.length + " nodes of " + name;
    const health = picked.map((x) => ({ x, h: nodeHealth(name, all.indexOf(x)) }));
    const lines = [
      "testing " + desc + " through a test core on the gateway: " + what + "...",
      ...health.map(({ x, h }) =>
        h.reachable ? "  " + x.padEnd(6) + " ok  " + h.latency_ms + " ms  udp=" + (h.udp ? "ok" : "fail (" + h.udp_error + ")") + (req.speed && h.reachable ? "  " + (20 + ((all.indexOf(x) * 31) % 180)).toFixed(1) + " Mbit/s" : "") : "  " + x.padEnd(6) + " fail  " + h.error,
      ),
      health.filter(({ h }) => h.reachable).length + " of " + health.length + " nodes reachable (UDP: " + health.filter(({ h }) => h.udp).length + "/" + health.length + ")",
      "icmp: not supported by proxy protocol",
    ];
    return runTask("Test exit " + name, [
      said(command, lines, () => {
        mihomoTested.set(name, new Date().toISOString());
        if (req.speed) {
          mihomoSpeed.set(name, new Set([...(mihomoSpeed.get(name) ?? []), ...picked]));
        }
      }, req.speed ? 500 : 250),
    ]);
  }
  const own = n.kind === "agent" ? n.transport || "udp" : "udp";
  const over = req.transport === "both" ? ["udp", "tcp"] : req.transport !== "" && req.transport !== "configured" && req.transport !== own ? [req.transport] : [];
  const speedOf = (tr: string) => (tr === "tcp" ? "  speed=11.6 MB/s (rtt 35ms)" : "  speed=18.2 MB/s (rtt 22ms)");
  const lines =
    over.length > 0
      ? ["testing " + name + " over " + over.join(" and ") + " in parallel...", ...over.map((tr) => "  " + tr.padEnd(4) + (tr === "tcp" ? " handshake=31ms  tcp=35ms  udp=37ms  icmp=34ms" : " handshake=18ms  tcp=22ms  udp=24ms  icmp=21ms") + (req.speed ? speedOf(tr) : ""))]
      : [
          "dialing " + name + " (" + own + " " + n.endpoint + ")...",
          "wireguard handshake: ok (18 ms)",
          "tcp /ping: ok (22 ms)",
          "udp probe: ok (24 ms)",
          "icmp probe: ok (21 ms)",
          ...(req.speed ? ["avg: 18.2 MB/s, rtt 22ms"] : []),
          "egress=ok: public exit ip=" + n.endpoint.replace(/:\d+$/, "") + " via ipinfo country=JP tz=Asia/Tokyo",
        ];
  return runTask("Test exit " + name, [said(command, lines, () => {}, req.speed ? 700 : 350)]);
}

// The update of this app: ?mock=upgrade has a newer release in pvm's update
// cache, as Upgrade says, and ?installer=dmg (or deb, tar.gz) is a Mac's or
// Linux's installer.
const installerKind = new URLSearchParams(location.search).get("installer") ?? "exe";
const installerAsset: Record<string, string> = {
  exe: "pvm_windows_amd64_setup.exe",
  msi: "pvm_windows_amd64_setup.msi",
  dmg: "pvm_desktop_darwin_arm64.dmg",
  deb: "pvm_desktop_linux_amd64.deb",
  "tar.gz": "pvm_desktop_linux_amd64.tar.gz",
};
let desktopLatest = scene === "upgrade" ? "v1.5.12" : "";
let desktopDownloaded = false;
const cliVersion = scene === "upgrade" ? "v1.5.12" : "v1.5.11";

// A folder Windows Explorer sent: ?workspace=C:\Users\me\notes as the
// app opens, or window.pvmMock.sendWorkspace(dir) while it runs.
let pendingWorkspace = new URLSearchParams(location.search).get("workspace") ?? "";
const workspaceListeners: ((dir: string) => void)[] = [];
function sendWorkspace(dir: string): void {
  pendingWorkspace = dir;
  workspaceListeners.forEach((f) => f(dir));
}

const refuse = (text: string): Promise<never> => Promise.reject(text);
// the flag a download routed through an exit or a group gets
const viaFlag = (via: string): string => (via ? " --via " + via : "");

// linkHost is the host of an https link, or "".
function linkHost(link: string): string {
  try {
    const u = new URL(link.trim());
    return u.protocol === "https:" ? u.hostname : "";
  } catch {
    return "";
  }
}

// What pvm has no command for yet: tried here, greyed out in the app.
const planned: Planned = {
  SetExitTransport: (name, transport) =>
    one("Change the transport of " + name, "pvm exit set " + name + " --transport " + transport, ["saved"], () => {
      const n = exitNode(name);
      if (n) {
        n.transport = transport;
      }
    }),
  UninstallApp: (vm, id) =>
    one("Uninstall " + id + " from " + vm, "pvm app uninstall " + vm + " " + id, ["removing " + id, "uninstalled " + id], () => {
      installed[vm] = (installed[vm] ?? []).filter((x) => x !== id);
    }),
};

// As the daemon reports it: when the VM took its power mode, the same at
// every read.
const poweredSince = new Date(Date.now() - 95_000).toISOString();

// forget deletes VM name: a VM created under its name later starts from
// nothing.
function forget(name: string): void {
  machines = machines.filter((m) => m.name !== name);
  createJobs = createJobs.filter((j) => j.name !== name || j.status === "running");
  [installed, appSettings, wanted, details].forEach((kept) => delete kept[name]);
}

// groupSteps turns the rules of rule group g into want as the backend
// does when a route goes: the rules from the first change on are removed,
// last first, and added back.
function groupSteps(g: { name: string; rules: RouteRule[] }, want: RouteRule[]): Step[] {
  let first = 0;
  while (first < g.rules.length && JSON.stringify(g.rules[first]) === JSON.stringify(want[first])) {
    first++;
  }
  const steps: Step[] = [];
  for (let i = g.rules.length - 1; i >= first; i--) {
    steps.push(said("pvm route group remove-rule " + g.name + " " + i, ["removed rule " + i + " of " + g.name]));
  }
  want.slice(first).forEach((r, i) =>
    steps.push(
      said(
        "pvm route group add " + g.name + " " + r.action + (r.type === "any" ? " --any" : " --" + r.type + " " + r.pattern) + (r.action === "proxy" ? " --via " + r.exit : ""),
        ["added rule " + (first + i) + " to " + g.name],
        // the group has its new rules once the last one is added
        first + i === want.length - 1 ? () => (g.rules = want) : undefined,
      ),
    ),
  );
  return steps;
}

// moveAway moves what routes through name, an exit or an exit group, to
// moveTo, then runs last: the backend checks everything first and
// refuses before it changes anything.
function moveAway(what: string, name: string, moveTo: string, confirmed: boolean, last: Step): Promise<Task> {
  const users: string[] = [];
  const steps: Step[] = [];
  if (defaultExit === name) {
    users.push("the default exit");
    steps.push(said("pvm route default --via " + moveTo, ["default -> " + moveTo], () => (defaultExit = moveTo)));
  }
  for (const m of machines.filter((x) => x.route === name).sort((a, b) => a.name.localeCompare(b.name))) {
    users.push("vm " + m.name);
    steps.push(said("pvm route " + m.name + " --via " + moveTo, [m.name + " -> " + moveTo], () => (m.route = moveTo)));
  }
  const ruled = ruleGroups.filter((g) => g.rules.some((r) => r.action === "proxy" && r.exit === name)).sort((a, b) => a.name.localeCompare(b.name));
  for (const g of ruled) {
    users.push("rule group " + g.name);
    steps.push(...groupSteps(g, moveRules(g.rules, name, moveTo)));
  }
  if (users.length > 0) {
    if (moveTo === "") {
      return refuse(what + " " + name + " is still used by: " + users.join(", ") + "; choose where they go");
    }
    if (moveTo === name) {
      return refuse("the users of " + name + " cannot move to " + name + " itself");
    }
    if (moveTo === "default") {
      return refuse("the default exit cannot follow itself; choose an exit, direct or noexit");
    }
    if (ruled.length > 0 && ruleGroups.some((g) => g.name === moveTo)) {
      return refuse("rule group " + JSON.stringify(moveTo) + " cannot be nested inside another rule group");
    }
    if (moveTo !== "direct" && moveTo !== "noexit" && routeTaken(moveTo) === "") {
      return refuse("exit " + JSON.stringify(moveTo) + " is not registered");
    }
  }
  if (!confirmed) {
    return refuse("removing " + what + " " + name + " was not confirmed" + (users.length > 0 ? "; it is still used by: " + users.join(", ") : ""));
  }
  return runTask("Remove " + what + " " + name, [...steps, last]);
}

const backend: Backend = {
  State: () => (scene === "loading" ? never() : scene === "error" ? refuse("pvm.exe is not next to PVM Desktop (C:\\Users\\me\\pvm); run the pvm installer again") : Promise.resolve({ ...state })),
  VMs: async () =>
    machines
      .map((m) => ({
        name: m.name,
        image: m.image,
        state: m.state,
        stage: m.stage,
        hint: m.hint,
        cpus: m.cpus,
        mem_mb: m.mem_mb,
        disk_gb: m.disk_gb,
        exit: m.route === "" ? defaultExit : m.route,
        exit_own: m.route !== "",
        default: m.name === settings.default_vm,
        qemu: m.qemu ?? "",
        qemu_missing: m.qemu !== undefined && !qemuBuilds.some((b) => b.id === m.qemu),
        qemu_running: m.state === "stopped" ? "" : m.qemu || (qemuBuilds.find((b) => b.default)?.id ?? ""),
        perfvm: (m.qemu === undefined || m.qemu === "" ? qemuBuilds.find((b) => b.default) : qemuBuilds.find((b) => b.id === m.qemu))?.perfvm ?? false,
        virgl: appSettings[m.name]?.virgl ?? false,
        virgl_next: appSettings[m.name]?.virgl_next ?? false,
        virgl_off_next: appSettings[m.name]?.virgl_off_next ?? false,
        virgl_ok: appSettings[m.name]?.virgl_ok ?? false,
        user: m.user ?? "pvm",
        ip: "100.99.1." + (11 + machines.indexOf(m)),
        uptime_s: m.state === "ready" ? Math.round((Date.now() - (m.started ?? Date.now())) / 1000) : 0,
        tz: exitTZ(exitNode(m.route === "" ? defaultExit : m.route)),
        locale: exitNode(m.route === "" ? defaultExit : m.route)?.locale || (exitTZ(exitNode(m.route === "" ? defaultExit : m.route)) ? "en_US.UTF-8" : ""),
        autostart: m.autostart ?? false,
        power: m.state === "stopped" ? ("" as const) : settings.power === "off" ? ("full" as const) : m.name === "dev1" ? ("perf" as const) : ("eco" as const),
        power_reason: settings.power === "off" ? "off" : m.name === "dev1" ? "app" : "idle",
        power_since: poweredSince,
        // as the daemon: a stopped VM is started, unless only a new one helps
        recovery: m.fix === undefined ? ("" as const) : m.state === "failed" ? m.fix : m.state !== "stopped" ? ("" as const) : m.fix === "recreate" ? ("recreate" as const) : ("start" as const),
      }))
      .sort((a, b) => a.name.localeCompare(b.name)),
  InstalledApps: async (vm) => {
    await sleep(400);
    return catalog().filter((app) => (installed[vm] ?? []).includes(app.id));
  },
  // no made-up icons: the tiles show their letters
  AppIcons: async () => {
    await sleep(200);
    return {};
  },
  Shortcuts: async () => shortcuts.map((s) => ({ ...s, missing: false })),
  AddShortcut: async (key, _name, place) => {
    await sleep(300);
    if (!shortcuts.some((s) => s.key === key && s.place === place)) {
      shortcuts.push({ key, place: place as "desktop" | "start" });
    }
  },
  RemoveShortcut: async (key, place) => {
    await sleep(200);
    shortcuts = shortcuts.filter((s) => s.key !== key || s.place !== place);
  },
  // ?launch=<vm>/<program> is a shortcut that asked for a program
  TakeLaunches: async () => {
    const key = new URLSearchParams(location.search).get("launch");
    if (key === null || launchTaken) {
      return [];
    }
    launchTaken = true;
    return [{ key, error: "" }];
  },
  LaunchCard: async () => undefined,
  EndLaunchCard: async () => undefined,
  AppSettings: async (vm) => {
    await sleep(250);
    machine(vm);
    return { ...(appSettings[vm] ?? bareConfig()) };
  },
  Catalog: async () => catalog(),
  Exits: async () =>
    nodes.map((n) => ({
      name: n.name,
      kind: n.kind,
      endpoint: n.endpoint,
      server: n.kind === "agent" ? "vps.example.com:18443" : "",
      transport: n.kind === "agent" ? (n.transport ?? "udp") : "",
      tz: n.tz,
      tz_auto: n.tz_auto ?? "",
      locale: n.locale,
      default: defaultExit === n.name,
      ip_mode: n.ip_mode ?? "off",
      ip_scope: n.ip_scope ?? "",
      anchor: n.anchor ?? "",
      anchor_ip: n.anchor ? "203.0.113.10" : "",
      node: n.chain?.at(-1) ?? "",
      chain: [...(n.chain ?? [])],
      file: n.file ?? "",
      subscription: n.sub ? structuredClone(n.sub) : null,
      vms: machines.filter((m) => (m.route === "" ? defaultExit : m.route) === n.name).map((m) => m.name).sort(),
      rules: [...legacyRules.filter((r) => r.exit === n.name).map((r) => r.type + " " + r.pattern), ...groupRuleLines(n.name)],
      ssh: n.ssh ?? "",
    })),
  DefaultExit: async () => defaultExit,
  Workspaces: async () => structuredClone(workspaces),
  Settings: async () => ({ ...settings }),
  Images: async () => images,
  ImageRecords: async () => structuredClone(imageRecords),
  BakeImage: (spec, fresh) =>
    runTask("Bake image " + spec, [
      said(
        "pvm image build " + spec + (fresh ? " --fresh" : ""),
        [
          ...(fresh ? ["--fresh: discarding the build VM kept for " + spec] : []),
          "downloading the base image of " + spec,
          "upgrading and installing 615 packages",
          "installing the Firefox snap",
          "flattening disk",
          "built golden " + spec + " v" + (Math.max(0, ...imageRecords.filter((r) => r.spec === spec && r.kind === "golden").map((r) => r.version)) + 1),
        ],
        () => goldenMade(spec),
        700,
      ),
    ]),
  FetchImage: (spec) =>
    one("Fetch base image " + spec, "pvm image fetch " + spec, ["downloading " + spec, "verified the checksum", "downloaded " + spec], () => {
      if (!imageRecords.some((r) => r.spec === spec && r.kind === "base")) {
        imageRecords.push(imageRecord(spec, "base", 0, { default: imageRecords.some((r) => r.spec === spec && r.default) }));
      }
    }),
  SetDefaultImage: (spec) =>
    one(spec ? "Set default image to " + spec : "Clear default image", spec ? "pvm image default " + spec : "pvm image default --clear", [spec ? "default image set to " + spec : "cleared default image"], () =>
      imageRecords.forEach((r) => (r.default = spec !== "" && r.spec === spec)),
    ),
  RemoveImage: (spec, version, base, confirmed) => {
    if (!confirmed) {
      return refuse("removing image " + spec + " was not confirmed");
    }
    const r = imageRecords.find((x) => x.spec === spec && (base ? x.kind === "base" : x.kind === "golden" && x.version === version));
    if (!r) {
      return refuse("no such image: " + spec + (base ? " (base)" : " v" + version));
    }
    const cmd = ["pvm image rm", spec, base ? "--base" : "v" + version, "-y"].join(" ");
    if (r.used_by.length > 0) {
      return runTask("Remove image " + spec, [failing(cmd, "image " + r.file + " is used by " + r.used_by.join(", ") + "; delete those VMs first")]);
    }
    return one("Remove image " + spec, cmd, ["removed " + r.file], () => imageGone(r));
  },
  PruneImages: (confirmed) => {
    if (!confirmed) {
      return refuse("pruning images was not confirmed");
    }
    const gone = imageRecords.filter((r) => r.kind === "golden" && !r.latest && r.used_by.length === 0);
    const freed = gone.reduce((sum, r) => sum + r.size_bytes, 0);
    return one("Prune unused images", "pvm image prune -y", [...gone.map((r) => "removed " + r.file), "pruned " + gone.length + " file(s) (" + (freed / 1e9).toFixed(1) + " GB reclaimed)"], () => gone.forEach(imageGone));
  },
  CreateDefaults: async () => ({ user: "pvm", cpus: 4, mem_mb: 4096, disk_gb: 20, exit: defaultExit }),
  PickFolder: async () => "C:\\Users\\me\\projects\\my-project",
  QEMUBuilds: async () => structuredClone(qemuBuilds),
  QEMUPinned: async () => [
    { id: tag, size_mb: 72, recommended: true, installed: qemuBuilds.some((b) => b.id === tag), withdrawn: "" },
    { id: "11.0.2-pvm1", size_mb: 70, recommended: false, installed: qemuBuilds.some((b) => b.id === "11.0.2-pvm1"), withdrawn: "" },
  ],
  QEMULeftovers: async () => (leftovers ? [{ path: "C:\\Users\\me\\.pvm\\runtime\\qemu\\x86_64", reason: "used by pvm before v1.5", size_mb: 131 }] : []),
  InstallQEMUBuild: (id) =>
    qemuBuilds.some((b) => b.id === id)
      ? refuse("QEMU build " + id + " is already installed")
      : one("Install QEMU " + id, "PVM_BACKEND=native pvm qemu install " + id + " -y", ["downloading pvm-qemu-" + id + "-windows-amd64.tar.gz", "checking " + id, "installed " + id], () => {
          qemuBuilds = [...qemuBuilds, pinnedBuild(id)];
        }),
  CleanQEMU: (confirmed) =>
    !confirmed
      ? refuse("removing the QEMU leftovers was not confirmed")
      : one("Remove QEMU leftovers", "PVM_BACKEND=native pvm qemu gc -y", leftovers ? ["   131 MB  C:\\Users\\me\\.pvm\\runtime\\qemu\\x86_64  (used by pvm before v1.5)"] : ["nothing to remove"], () => (leftovers = false)),
  PickQEMUArchive: async () => "C:\\Users\\me\\Downloads\\pvm-qemu-" + tag + "-windows-amd64.tar.gz",
  CheckQEMUAgain: async () => {
    await sleep(300);
  },
  InstallQEMU: () => installQEMU("pvm qemu install --use -y", true),
  InstallQEMUVia: (id, via) =>
    id !== "" && qemuBuilds.some((b) => b.id === id)
      ? refuse("QEMU build " + id + " is already installed")
      : installQEMU("pvm qemu install " + (id || "--use") + viaFlag(via) + " -y", true, id),
  InstallQEMUFromFile: (path) => installQEMU("pvm qemu install --file " + path + " --use -y", false),
  UseOfficialQEMU: () => {
    const o = state.qemu.official;
    if (!o.found) {
      return refuse(o.problem);
    }
    const b: QEMUBuild = { id: "official", label: "QEMU from MSYS2 UCRT64, QEMU 11.1.0", source: "official", version: "11.1.0", path: o.path, default: true, virtio_9p: false, withdrawn: "", perfvm: false, virgl: false, size_mb: 0, installed_at: "" };
    return one("Use the official QEMU", "PVM_BACKEND=native pvm qemu use official", ["using " + b.label + " (" + o.path + ")"], () => setDefault(b));
  },
  UseQEMU: (id) => {
    const b = qemuBuilds.find((x) => x.id === id);
    return b ? one("Use QEMU " + id, "PVM_BACKEND=native pvm qemu use " + id, ["using " + id], () => setDefault(b)) : refuse("QEMU build " + id + " is not installed");
  },
  RemoveQEMU: (id, confirmed) => {
    if (!confirmed) {
      return refuse("removing QEMU build " + id + " was not confirmed");
    }
    if (state.qemu.default === id) {
      return refuse(id + " is the default; pick another first: pvm qemu use <build>|official");
    }
    const pinned = machines.filter((m) => m.qemu === id).map((m) => m.name);
    if (pinned.length > 0) {
      return refuse(id + " is pinned by " + pinned.join(", ") + "; move them first: pvm qemu use default --vm " + pinned[0]);
    }
    return one("Remove QEMU " + id, "PVM_BACKEND=native pvm qemu rm " + id + " -y", ["removed " + id], () => {
      qemuBuilds = qemuBuilds.filter((x) => x.id !== id);
      state.qemu.recommended.installed = qemuBuilds.some((x) => x.id === tag);
      state.qemu.official.registered = qemuBuilds.some((x) => x.id === "official");
    });
  },

  StartDaemon: () =>
    one("Start the daemon", "pvm daemon start", ["daemon started"], () => {
      state.daemon_healthy = true;
      state.daemon_stopped = false;
    }),
  StopDaemon: () =>
    one("Stop the daemon", "pvm daemon stop", ["daemon stopped"], () => {
      state.daemon_healthy = false;
      state.daemon_stopped = true;
    }),
  StartVM: (name) => runTask("Start " + name, [startStep(name)]),
  RestartVM: (name) => {
    const m = machine(name);
    if (m.state === "stopped") {
      return runTask("Start " + name, [startStep(name)]);
    }
    return runTask("Restart " + name, [
      said("pvm stop " + name, ["stopped " + name], () => {
        m.state = "stopped";
        m.stage = m.hint = "";
      }),
      startStep(name),
    ]);
  },
  CreateTemplate: async (name) => {
    const m = machine(name);
    const config: AppConfig = { ...(appSettings[name] ?? bareConfig()) };
    return {
      name: m.name,
      image: m.image,
      user: m.user ?? "pvm",
      cpus: m.cpus,
      mem_mb: m.mem_mb,
      disk_gb: m.disk_gb,
      exit: m.route || "default",
      app_config: config,
      apps: [...(wanted[name] ?? installed[name] ?? [])],
      qemu: m.qemu ?? "",
      virgl: config.virgl || config.virgl_next,
    };
  },
  StopVM: (name) =>
    one("Stop " + name, "pvm stop " + name, ["stopped " + name], () => {
      const m = machine(name);
      m.state = "stopped";
      m.stage = m.hint = "";
    }),
  DeleteVM: (name, confirmed) =>
    confirmed ? one("Delete " + name, "pvm rm " + name + " -y", ["deleted " + name], () => forget(name)) : refuse("deleting " + name + " was not confirmed"),
  RunApp: (name, target, start) => runTask("Open an app in " + name, [...startFirst(name, start), appStep(name, appArgs(target))]),
  RunCatalogApp: (name, id, start) => {
    const app = catalog().find((a) => a.id === id);
    if (!app) {
      return refuse('unknown app "' + id + '"');
    }
    return app.window
      ? runTask("Open " + app.name + " in " + name, [...startFirst(name, start), appStep(name, " -- " + app.start)])
      : refuse(app.name + " runs in a terminal");
  },
  OpenFiles: (name, start) => runTask("Open files in " + name, [...startFirst(name, start), appStep(name, " -- thunar")]),
  ConfigureApps: (name, config) => (configFlags(config).length === 0 ? refuse("nothing to change") : runTask("App settings of " + name, [configure(name, config)])),
  InstallApps: (name, apps) => runTask("Install programs in " + name, [installStep(name, apps)]),
  SetDefaultVM: (name) => one("Default vm: " + name, "pvm default " + name, [], () => (settings.default_vm = name)),
  ClearDefaultVM: () => one("Clear the default vm", "pvm default --clear", [], () => (settings.default_vm = "")),
  ResizeVM: (name, r, restart) => {
    const m = machines.find((x) => x.name === name);
    if (!m) {
      return refuse("vm " + name + " does not exist");
    }
    if (r.disk_gb < m.disk_gb) {
      return refuse("the disk of " + name + " is " + m.disk_gb + " GB and can only grow");
    }
    if (r.cpus === m.cpus && r.mem_mb === m.mem_mb && r.disk_gb === m.disk_gb) {
      return refuse("nothing to change");
    }
    return m.state === "stopped" || restart ? runTask("Resize " + name, resizeSteps(m, r)) : refuse(name + " is running, and restarting it to resize was not confirmed");
  },
  SetVMExit: (name, via, confirmed) =>
    via === ""
      ? refuse("no exit given; choose an exit, direct, noexit or default")
      : confirmed
        ? one("Exit of " + name + ": " + via, "pvm route " + name + " --via " + via, [name + " -> " + via], () => (machine(name).route = via === "default" ? "" : via))
        : refuse("changing the exit of " + name + " was not confirmed; a running vm restarts"),
  SetVMQEMU: (name, build, restart) => {
    const m = machines.find((x) => x.name === name);
    if (!m) {
      return refuse("vm " + name + " does not exist");
    }
    if (build !== "default" && !qemuBuilds.some((b) => b.id === build)) {
      return refuse("QEMU build " + build + " is not registered; see pvm qemu ls");
    }
    if (m.state !== "stopped" && !restart) {
      return refuse(name + " is running, and restarting it to change its QEMU was not confirmed");
    }
    const pin = build === "default" ? "" : build;
    const use = said("pvm qemu use " + build + " --vm " + name, [name + ": QEMU " + (pin || "the default build")], () => {
      m.qemu = pin;
    });
    if (m.state === "stopped") {
      return runTask("QEMU of " + name + ": " + build, [use]);
    }
    const stop = said("pvm stop " + name, ["stopped " + name], () => {
      m.state = "stopped";
      m.stage = m.hint = "";
    });
    return runTask("QEMU of " + name + ": " + build, [stop, use, startStep(name)]);
  },
  SetDefaultExit: (via) =>
    via === "" || via === "default"
      ? refuse("the default exit cannot follow itself; choose an exit, direct or noexit")
      : one("Default exit: " + via, "pvm route default --via " + via, ["default -> " + via], () => (defaultExit = via)),
  CreateVM: (r) => {
    if (machines.some((m) => m.name === r.name)) {
      return refuse("vm " + r.name + " already exists");
    }
    wanted[r.name] = [...r.apps];
    return playJob(r, 0);
  },
  AddExit: (r) => {
    const tr = r.transport === "" || r.transport === "auto" ? "" : " --transport " + r.transport;
    const added = (): number => nodes.push({ name: r.name, kind: "agent", endpoint: "203.0.113.40:51820", tz: "", tz_auto: "Asia/Tokyo", locale: "", transport: tr ? r.transport : "udp", ip_mode: "static", ip_scope: "country", anchor: "Osaka, JP" });
    return r.invite
      ? one("Add exit " + r.name, "pvm exit add " + r.name + " --invite <invite>" + tr, ["invite redeemed", "handshake ok", "added " + r.name], added)
      : one("Add exit " + r.name, "pvm exit add " + r.name + " --server " + r.server + " --token-file <token file>" + tr, ["probing " + r.server, "handshake ok", "added " + r.name], added);
  },
  DeployExit: (name, ssh, transport) =>
    one(
      "Deploy exit " + name,
      "pvm exit deploy " + name + " --ssh " + ssh + " --ssh-opt=-o --ssh-opt=BatchMode=yes" + (transport === "" || transport === "auto" ? "" : " --transport " + transport),
      ["signed in to " + ssh, "installed pvm-exit", "pvm-exit is running", "added this host as a client", "added " + name],
      () => nodes.push({ name, kind: "agent", endpoint: "203.0.113.40:51820", tz: "", tz_auto: "Asia/Tokyo", locale: "", transport: "udp", ip_mode: "static", ip_scope: "country", anchor: "Osaka, JP" }),
    ),
  AddWarpExit: (name) =>
    one("Add exit " + name, "pvm exit add-warp " + name, ["registering a WARP device", "added " + name], () =>
      nodes.push({ name, kind: "warp", endpoint: "203.0.113.20:2408", tz: "", locale: "" }),
    ),
  TestExit: (name, speed) => testRoute(name, speed),
  TestExitWith: (name, req) => exitTest(name, req),
  SetExitTransport: (name, transport) =>
    one("Change transport of " + name + " to " + transport, "pvm exit set " + name + " --transport " + transport, ["exit " + JSON.stringify(name) + " transport: " + (transport === "auto" ? "udp" : transport)], () => {
      const n = exitNode(name);
      if (n && n.kind === "agent") {
        n.transport = transport === "auto" ? "udp" : transport;
      }
    }),
  RemoveExit: (name, moveTo, confirmed) => {
    if (!nodes.some((n) => n.name === name)) {
      return refuse("exit " + JSON.stringify(name) + " is not registered");
    }
    const groups = exitGroups
      .filter((g) => g.members.includes(name))
      .map((g) => g.name)
      .sort();
    if (groups.length > 0) {
      return refuse("exit " + name + " is still a member of exit group(s) " + groups.join(", ") + "; update or remove the group first with `pvm exit group set|rm`");
    }
    const legacy = legacyRefs(name);
    if (legacy.length > 0) {
      return refuse("exit " + name + " is still referenced by legacy global rules (" + legacy.map((r) => r.type + " " + r.pattern).join(", ") + "); clear legacy global rules first with `pvm route legacy clear -y`");
    }
    return moveAway("exit", name, moveTo, confirmed, said("pvm exit rm " + name, ["exit " + JSON.stringify(name) + " removed"], () => (nodes = nodes.filter((n) => n.name !== name))));
  },
  RunWorkspaceApp: (id, target, start) => {
    const ws = workspaces.find((w) => w.id === id);
    if (!ws) {
      return refuse("workspace " + id + " does not exist");
    }
    return runTask("Open an app in workspace " + id, [...startFirst(ws.vm, start), appStep(ws.vm, appArgs(target))]);
  },
  OpenWorkspaceFiles: (id, start) => {
    const ws = workspaces.find((w) => w.id === id);
    if (!ws) {
      return refuse("workspace " + id + " does not exist");
    }
    return runTask("Open files in workspace " + id, [...startFirst(ws.vm, start), appStep(ws.vm, " -- thunar " + ws.guest_path)]);
  },
  SyncWorkspace: (id, direction) =>
    one("Workspace " + id + ": " + direction, "pvm workspace " + direction + " " + id, [direction + ": 14 files"], () => {
      const ws = workspaces.find((w) => w.id === id);
      if (ws) {
        ws.last_transfer = new Date().toISOString();
      }
    }),
  CloneWorkspace: (id, dest) => one("Workspace " + id + ": clone", "pvm workspace clone " + id + " " + dest, ["cloned 14 files into " + dest]),
  CreateWorkspace: (r) =>
    runTask("Create workspace " + r.id, [
      ...startFirst(r.vm, r.start),
      said(
        "pvm workspace create " + r.id + " " + r.vm + " --mode " + r.mode + " --path " + r.host_path + (r.read_only ? " --read-only" : "") + (r.confirmed ? " -y" : ""),
        ["created " + r.id],
        () =>
          workspaces.push({
            id: r.id,
            vm: r.vm,
            mode: r.mode as Workspace["mode"],
            host_path: r.host_path,
            guest_path: "/workspace/" + r.id,
            read_only: r.read_only,
            last_transfer: r.mode === "mount" ? "" : new Date().toISOString(),
          }),
      ),
    ]),
  RemoveWorkspace: (id, confirmed) =>
    confirmed ? one("Remove workspace " + id, "pvm workspace rm " + id + " -y", ["removed " + id], () => (workspaces = workspaces.filter((w) => w.id !== id))) : refuse("removing workspace " + id + " was not confirmed"),
  EnableVirgl: (name) =>
    one("Give " + name + " the virgl GPU", "pvm qemu use --vm " + name + " --virgl", [name + ": it runs, so it gets the virgl GPU at its next cold start"], () => {
      const c = appSettings[name];
      if (c) {
        if (c.virgl) {
          c.virgl_off_next = false;
        } else {
          c.virgl_next = true;
        }
      }
    }),
  DisableVirgl: (name) =>
    one("Turn off " + name + "'s virgl GPU", "pvm qemu use --vm " + name + " --no-virgl", [name + ": it runs, so the virgl GPU turns off at its next cold start"], () => {
      const c = appSettings[name];
      if (c) {
        if (c.virgl) {
          c.virgl_off_next = true;
        } else {
          c.virgl_next = false;
        }
      }
    }),
  SetVMAutostart: (name, on) =>
    one(on ? "Start " + name + " at sign-in" : "Do not start " + name + " at sign-in", "pvm autostart " + name + (on ? " on" : " off"), [], () => {
      const m = machines.find((x) => x.name === name);
      if (m) {
        m.autostart = on;
      }
    }),
  SetPower: (mode) => one("Power: " + mode, "pvm power " + mode, [], () => (settings.power = mode === "off" ? "off" : "auto")),
  SetHostGPU: (mode) => one("Host GPU: " + mode, "pvm host-gpu " + mode, [], () => (settings.host_gpu = mode === "dgpu" || mode === "system" ? mode : "igpu")),
  SetDaemonAtLogin: (on) =>
    on
      ? one("Start the daemon at login", "pvm daemon install", [], () => (settings.daemon_at_login = true))
      : one("Do not start the daemon at login", "pvm daemon uninstall", [], () => (settings.daemon_at_login = false)),

  StopTask: async (id) => {
    if (!runningIds.has(id)) {
      return refuse("task " + id + " is not running");
    }
    stopping.add(id);
    const cancel = cancels.get(id);
    if (cancel) {
      cancelled.add(id);
      cancel();
    }
  },
  OpenTerminal: async () => {},
  OpenWorkspaceTerminal: async () => {},
  OpenWorkspaceFolder: async () => {},
  OpenDataFolder: async () => {},
  SetAppAtLogin: async (on) => void (settings.app_at_login = on),

  Snapshot: async (vm) => {
    await sleep(200);
    machine(vm);
    return { ...(detail(vm).snapshot ?? noSnapshot) };
  },
  Disk: async (vm) => {
    await sleep(300);
    const m = machine(vm);
    if (m.state !== "ready") {
      return refuse("vm " + vm + " is not running");
    }
    return { used_mb: Math.round(m.disk_gb * 1024 * 0.44), total_mb: m.disk_gb * 1024 - 512 };
  },
  Ports: async (vm) => structuredClone(detail(machine(vm).name).ports),
  Mounts: async (vm) => structuredClone(detail(machine(vm).name).mounts),
  RouteRules: async () => structuredClone(legacyRules),
  // the rules as pvm keeps them: a rule group's may match everything
  RouteGroups: async () =>
    ruleGroups.map((g) => ({
      name: g.name,
      rules: structuredClone(g.rules) as RouteRule[],
      default: defaultExit === g.name,
      vms: machines.filter((m) => routeOf(m) === g.name).map((m) => m.name).sort(),
    })),
  // the gateway follows a group while a VM on it runs, and knows then
  // which member is up
  ExitGroups: async () =>
    exitGroups.map((g) => {
      const vms = machines.filter((m) => routeOf(m) === g.name);
      const followed = vms.some((m) => m.state === "ready" || m.state === "starting");
      return {
        name: g.name,
        members: [...g.members],
        active: !followed || scene === "groupdown" ? "" : scene === "failover" ? (g.members[1] ?? "") : g.members[0],
        default: defaultExit === g.name,
        vms: vms.map((m) => m.name).sort(),
        rules: groupRuleLines(g.name),
      };
    }),
  PickMihomoFile: async () => "C:\\Users\\me\\Downloads\\sub.yaml",
  PickSaveFile: async (name) => "C:\\Users\\me\\Downloads\\" + name,
  Upgrade: async () => (scene === "upgrade" ? "v1.5.12" : ""),
  SaveSnapshot: (vm, confirmed) => {
    if (!confirmed) {
      return refuse("saving a snapshot of " + vm + " was not confirmed");
    }
    const m = machine(vm);
    return one("Snapshot " + vm, "pvm snapshot create " + vm, ["saving RAM and disk", "stopped " + vm], () => {
      detail(vm).snapshot = { exists: true, cpus: m.cpus, mem_mb: m.mem_mb, created_at: new Date().toISOString(), consumed: false, build: m.qemu ?? tag };
      m.state = "stopped";
    });
  },
  RemoveSnapshot: (vm, confirmed) =>
    confirmed ? one("Remove the snapshot of " + vm, "pvm snapshot rm " + vm, ["removed"], () => (detail(vm).snapshot = null)) : refuse("removing the snapshot was not confirmed"),
  MapPort: (vm, host, guest, udp) => {
    const all = Object.values(details).flatMap((d) => d.ports);
    if (all.some((p) => p.host_port === host && p.proto === (udp ? "udp" : "tcp"))) {
      return refuse("host port " + host + " is already mapped");
    }
    return one("Map port " + host + " to " + vm, "pvm map " + vm + " " + host + ":" + guest + (udp ? " --udp" : ""), ["127.0.0.1:" + host + " -> " + vm + ":" + guest], () =>
      detail(vm).ports.push({ host_port: host, guest_port: guest, proto: udp ? "udp" : "tcp" }),
    );
  },
  UnmapPort: (host, udp) =>
    one("Remove the map of port " + host, "pvm map rm " + host + (udp ? " --udp" : ""), ["removed"], () => {
      for (const d of Object.values(details)) {
        d.ports = d.ports.filter((p) => !(p.host_port === host && p.proto === (udp ? "udp" : "tcp")));
      }
    }),
  AddMount: (vm, host, guest, readOnly) =>
    one("Mount a folder in " + vm, "pvm mount " + vm + (readOnly ? " --read-only " : " ") + host + ":" + guest, ["mounted " + guest], () => detail(vm).mounts.push({ host, guest, read_only: readOnly })),
  RemoveMount: (vm, guest) => one("Unmount " + guest, "pvm mount rm " + vm + " " + guest, ["unmounted"], () => (detail(vm).mounts = detail(vm).mounts.filter((m) => m.guest !== guest))),
  ClearLegacyRouteRules: (confirmed) =>
    confirmed
      ? one("Clear legacy routing rules", "pvm route legacy clear -y", ["cleared " + legacyRules.length + " legacy global rule(s)"], () => (legacyRules = []))
      : refuse("clearing legacy routing rules was not confirmed"),
  CreateRouteGroup: (name) =>
    routeTaken(name) !== ""
      ? refuse("name " + JSON.stringify(name) + " is already used by " + routeTaken(name))
      : one("Create rule group " + name, "pvm route group create " + name, ["created rule group " + name], () => ruleGroups.push({ name, rules: [] })),
  SaveRouteGroup: (name, was, want) => {
    const g = ruleGroups.find((x) => x.name === name);
    if (!g) {
      return refuse("rule group " + JSON.stringify(name) + " does not exist");
    }
    if (JSON.stringify(g.rules) !== JSON.stringify(was)) {
      return refuse("the rule group changed since this page read it; look at it again before saving");
    }
    return runTask("Save rule group " + name, [said("pvm route group ...", ["saved " + want.length + " rules"], () => (g.rules = structuredClone(want)))]);
  },
  RemoveRouteGroup: (name, moveTo, confirmed) => {
    if (!confirmed) {
      return refuse("removing rule group was not confirmed");
    }
    const own = machines.filter((m) => m.route === name);
    if ((defaultExit === name || own.length > 0) && moveTo === "") {
      return refuse("rule group " + name + " is still used; choose where they go");
    }
    const steps: Step[] = [];
    if (defaultExit === name) {
      steps.push(said("pvm route default --via " + moveTo, ["default -> " + moveTo], () => (defaultExit = moveTo)));
    }
    own.forEach((m) => steps.push(said("pvm route " + m.name + " --via " + moveTo, [m.name + " -> " + moveTo], () => (m.route = moveTo))));
    steps.push(said("pvm route group rm " + name, ["removed rule group " + name], () => (ruleGroups = ruleGroups.filter((g) => g.name !== name))));
    return runTask("Remove rule group " + name, steps);
  },
  SetExitGroup: (name, members) => {
    const taken = routeTaken(name);
    if (taken !== "" && taken !== "an exit group") {
      return refuse("name " + JSON.stringify(name) + " is already used by " + taken);
    }
    if (members.length === 0) {
      return refuse("choose at least one member exit");
    }
    const unknown = members.find((m) => !nodes.some((n) => n.name === m));
    if (unknown !== undefined) {
      return refuse("exit " + JSON.stringify(unknown) + " is not registered");
    }
    return one("Save exit group " + name, "pvm exit group set " + name + " " + members.join(" "), ["exit group " + name + " -> " + members.join(" -> ")], () => {
      const g = exitGroups.find((x) => x.name === name);
      if (g) {
        g.members = [...members];
      } else {
        exitGroups.push({ name, members: [...members] });
      }
    });
  },
  RemoveExitGroup: (name, moveTo, confirmed) => {
    if (!exitGroups.some((g) => g.name === name)) {
      return refuse("exit group " + JSON.stringify(name) + " does not exist");
    }
    const legacy = legacyRefs(name);
    if (legacy.length > 0) {
      return refuse(
        "exit group " + name + " is still referenced by legacy global rules (" + legacy.map((r) => r.type + " " + r.pattern).join(", ") + "); clear legacy global rules first with `pvm route legacy clear -y`",
      );
    }
    return moveAway("exit group", name, moveTo, confirmed, said("pvm exit group rm " + name, ["removed exit group " + name], () => (exitGroups = exitGroups.filter((g) => g.name !== name))));
  },
  CreateJobs: async () => structuredClone(createJobs).sort((a, b) => a.name.localeCompare(b.name)),
  // the app follows a running create again from its next phase
  WatchCreateVM: (name) => {
    const job = createJobs.find((j) => j.name === name);
    if (!job || job.status !== "running") {
      return refuse("create job " + JSON.stringify(name) + " is " + (job?.status ?? "missing") + ", not running");
    }
    const existing = jobPromises.get(name);
    if (existing) {
      return existing;
    }
    return playJob(job.request, firstUndone(job));
  },
  ResumeCreateVM: (name) => {
    const job = createJobs.find((j) => j.name === name);
    if (!job) {
      return refuse("create job " + JSON.stringify(name) + " not found");
    }
    return job.status === "running" ? refuse("creation of " + JSON.stringify(name) + " is already running") : playJob(job.request, firstUndone(job));
  },
  // The daemon waits for a running create to stop before it forgets it,
  // and deletes what the create made when asked to.
  CancelCreateVM: (name, deleteVM) => {
    const command = "pvm create --cancel " + name + (deleteVM ? " --delete" : "");
    if (!createJobs.some((j) => j.name === name)) {
      return runTask("Cancel create " + name, [failing(command, "create job " + JSON.stringify(name) + " not found")]);
    }
    const made = machines.some((m) => m.name === name);
    return runTask("Cancel create " + name, [
      {
        command,
        async play(say) {
          const id = jobTasks.get(name);
          if (id !== undefined) {
            cancelledJobs.add(name);
            stopping.add(id);
          }
          await sleep(600);
          createJobs = createJobs.filter((j) => j.name !== name);
          if (deleteVM && made && scene === "cancelfail") {
            const error =
              "create job " + JSON.stringify(name) + " was cancelled, but deleting VM " + JSON.stringify(name) + " failed (the disk is in use by another process); remove it with `pvm rm " + name + " -y`";
            say("error: " + error);
            throw new Error(error);
          }
          if (deleteVM && made) {
            forget(name);
          }
          say("cancelled create job " + name + (deleteVM && made ? " and deleted VM" : ""));
        },
      },
    ]);
  },
  // a VM on a rule group meets only its rules, the others the legacy
  // rules; the CIDR match is rough, as a mock may be
  ExplainRoute: (vm, target) => {
    const route = routeOf(machine(vm));
    const group = ruleGroups.find((g) => g.name === route);
    const list: RouteRule[] = group ? group.rules : legacyRules;
    const at = list.findIndex(
      (r) =>
        r.type === "any" ||
        (r.type === "domain-suffix" && (target === r.pattern || target.endsWith("." + r.pattern))) ||
        (r.type === "domain-prefix" && target.startsWith(r.pattern)) ||
        (r.type === "domain-keyword" && target.includes(r.pattern)) ||
        (r.type === "cidr" && target.startsWith(r.pattern.split(".").slice(0, 3).join(".") + ".")),
    );
    const where = group ? "rule group " + group.name + " " : "";
    const r = list[at];
    const result =
      at < 0
        ? group
          ? "no rule of rule group " + group.name + " matches: noexit"
          : "no rule matches; the route of " + vm + ": " + route
        : where + "rule " + (at + 1) + ": " + (r.action === "proxy" ? "proxy via " + r.exit : r.action);
    return one("Where " + vm + " sends " + target, "pvm route explain " + vm + " " + target, [target + " -> " + result]);
  },
  SetExitOptions: (name, o) =>
    one("Change exit " + name, "pvm exit set " + name + (o.tz ? " --tz " + o.tz : "") + (o.locale ? " --locale " + o.locale : "") + (o.ip_mode ? " --ip-mode " + o.ip_mode : "") + (o.ip_scope ? " --ip-scope " + o.ip_scope : "") + (o.rebind ? " --rebind" : ""), ["saved"], () => {
      const n = exitNode(name);
      if (n) {
        n.tz = o.tz === "auto" ? "" : o.tz || n.tz;
        n.locale = o.locale === "auto" ? "" : o.locale || n.locale;
        n.ip_mode = o.ip_mode || n.ip_mode;
        n.ip_scope = o.ip_scope || n.ip_scope;
        if (n.ip_mode !== "off" && !n.anchor) {
          n.anchor = "Tokyo, JP";
        }
      }
    }),
  ExportClientConfig: (name, path) => one("Export a WireGuard config of " + name, "pvm exit client-config " + name + " --output " + path, ["wrote " + path]),
  ImportMihomoExit: (name, path, node) =>
    one("Add exit " + name, "pvm exit import " + name + " --file " + path + " --select " + JSON.stringify(node), [pool.length + " nodes", "selected " + node, "Mihomo is running on the gateway", "added " + name], () =>
      nodes.push({ name, kind: "mihomo", endpoint: "", tz: "", locale: "", chain: [node], file: path, pool: [...pool] }),
    ),
  ImportMihomoSubscription: (name, link, node) => {
    const host = linkHost(link);
    return host === ""
      ? refuse("the subscription link must start with https://")
      : one("Add exit " + name, "pvm exit import " + name + " --subscription - --select " + JSON.stringify(node), ["downloaded " + pool.length + " nodes from " + host, "selected " + node, "Mihomo is running on the gateway", "added " + name], () =>
          nodes.push({ name, kind: "mihomo", endpoint: "", tz: "", locale: "", chain: [node], pool: [...pool], sub: { host, every: "24h", updated_at: new Date().toISOString(), error: "", added: [], removed: [], kept: [], next_update: new Date(Date.now() + 24 * 3600e3).toISOString() } }),
        );
  },
  ReadMihomoNodes: async (src: MihomoSource) => {
    if (src.link !== "" && linkHost(src.link) === "") {
      return refuse("the subscription link must start with https://");
    }
    await sleep(src.link !== "" ? 1200 : 600);
    return [...pool];
  },
  MihomoNodes: async (name) => {
    const n = exitNode(name);
    return n?.kind === "mihomo" ? [...(n.pool ?? [])] : refuse("exit " + name + " is not a Mihomo exit");
  },
  CreateExitInvite: async (name, client, ssh) => {
    await sleep(600);
    const n = exitNode(name);
    if (!n) {
      return refuse("exit " + name + " does not exist");
    }
    if ((n.ssh ?? "") === "" && ssh === "") {
      return refuse("pvm does not know how to reach " + name + " over ssh; pass it once: pvm exit invite " + name + " " + client + " --ssh root@vps.example.com");
    }
    if (ssh !== "") {
      n.ssh = ssh;
    }
    return "pvmx1:EXAMPLE-INVITE-0000";
  },
  MihomoNodeHealth: async (name) => {
    const n = exitNode(name);
    if (n?.kind !== "mihomo") {
      return refuse("exit " + name + " is not a Mihomo exit");
    }
    const nodes: Record<string, NodeHealth> = {};
    (n.pool ?? []).forEach((x, i) => (nodes[x] = nodeHealth(name, i)));
    const chain = (n.chain?.length ?? 0) > 1 ? { reachable: true, latency_ms: 420, udp: true, udp_error: "", error: "", mbps: 0, speed_at: "" } : null;
    return { tested_at: mihomoTested.get(name) ?? hoursAgo(0.2), nodes, chain };
  },
  UpdateMihomoExit: (name) => {
    const n = exitNode(name);
    if (!n?.sub || !n.pool) {
      return refuse("exit " + name + " has no subscription");
    }
    const fresh = n.pool.includes("US 03") ? [] : ["US 03"];
    return one("Update the subscription of " + name, "pvm exit update " + name, ["downloaded " + (n.pool.length + fresh.length) + " nodes from " + n.sub.host, ...(fresh.length > 0 ? fresh.map((x) => "+ " + x) : ["no node changes"])], () => {
      n.pool?.push(...fresh);
      Object.assign(n.sub ?? {}, { updated_at: new Date().toISOString(), error: "", added: fresh, removed: [] });
    });
  },
  SetMihomoChain: (name, chain) =>
    one("Change the chain of " + name, "pvm exit set " + name + " --chain " + JSON.stringify(chain.join(",")), ["chain: " + chain.join(" -> ")], () => {
      const n = exitNode(name);
      if (n) {
        n.chain = [...chain];
        if (n.sub) {
          n.sub.kept = n.sub.kept.filter((k) => chain.includes(k));
          n.pool = n.pool?.filter((p) => !n.sub?.removed.includes(p) || chain.includes(p));
        }
      }
    }),
  SetMihomoUpdateEvery: (name, every) =>
    one(every === "off" ? "Stop updating the subscription of " + name : "Update the subscription of " + name + " every " + every, "pvm exit set " + name + " --update-every " + every, ["saved"], () => {
      const n = exitNode(name);
      if (n?.sub) {
        n.sub.every = every;
      }
    }),
  Doctor: () => one("Check this computer", "pvm doctor", ["accelerator: WHPX ok", "qemu: " + tag + " ok", "daemon: running", "state files: ok"]),
  CheckVM: (vm) => one("Check " + vm, "pvm check " + vm, ["isolation: ok", "egress via exit: ok", "kill switch: ok"]),
  AuditVM: (vm) => one("Audit " + vm, "pvm audit " + vm + " --privacy", ["ports: 2 maps on 127.0.0.1", "clipboard: off", "tz: Asia/Tokyo matches the exit"]),
  ExportDiag: (path, offline) => one("Export diagnostics", "pvm diag " + path + (offline ? " --offline" : ""), ["wrote " + path]),
  CheckForUpgrade: () => one("Check for updates", "pvm upgrade --check", ["current: " + cliVersion + ", target: " + cliVersion, "already up to date"]),
  DesktopUpgrade: async () => ({
    current: state.app_version,
    latest: desktopLatest,
    available: desktopLatest !== "",
    installer_kind: installerKind,
    asset_name: installerAsset[installerKind] ?? installerAsset.exe,
    downloaded_path: desktopDownloaded && desktopLatest !== "" ? "C:\\Users\\me\\.pvm\\downloads\\" + desktopLatest + "\\" + (installerAsset[installerKind] ?? "") : "",
    can_auto_apply: installerKind === "exe" || installerKind === "msi",
  }),
  UpgradeCLI: () =>
    one("Upgrade pvm CLI", "pvm upgrade -y", ["current: " + cliVersion + ", target: " + cliVersion, "already up to date"]),
  DownloadDesktopUpgrade: () =>
    desktopLatest === ""
      ? refuse("no newer release is known; check for updates first")
      : one("Download PVM Desktop update", "pvm upgrade --desktop -y", ["downloading " + installerAsset[installerKind] + "...", "verified and saved ~/.pvm/downloads/" + desktopLatest + "/" + installerAsset[installerKind]], () => (desktopDownloaded = true)),
  ApplyDesktopUpgrade: async () => {
    if (!desktopDownloaded) {
      return refuse("no verified Desktop update is downloaded yet; download it first");
    }
  },
  UninstallApp: (vm, id, start, confirmed) => {
    if (!confirmed) {
      return refuse("uninstalling " + id + " from " + vm + " was not confirmed");
    }
    return runTask("Uninstall " + id + " from " + vm, [
      ...startFirst(vm, start),
      said("pvm app uninstall " + vm + " " + id + " -y", ["removing the packages of " + id, "kept the files under ~", "uninstalled " + id + " from " + vm], () => {
        installed[vm] = (installed[vm] ?? []).filter((x) => x !== id);
      }),
    ]);
  },
  AppSources: async () => structuredClone(appSources),
  AddAppSource: (name, indexURL, publicKey) => {
    if (!/^[a-z0-9][a-z0-9-]{0,31}$/.test(name)) {
      return refuse("invalid source name " + JSON.stringify(name) + " (lowercase letters, digits and -, max 32)");
    }
    if (!indexURL.startsWith("https://")) {
      return refuse("URL " + JSON.stringify(indexURL) + " must use https://");
    }
    if (!/^(ecdsa-sha2-nistp384|ecdsa-sha2-nistp521|ssh-ed25519) \S+/.test(publicKey.trim())) {
      return refuse("unsupported signing key type (allowed: ecdsa-sha2-nistp384, ecdsa-sha2-nistp521, ssh-ed25519)");
    }
    if (appSources.some((x) => x.name === name)) {
      return refuse("source " + JSON.stringify(name) + " already exists");
    }
    return one("Add app source " + name, "pvm app source add " + name + " " + indexURL + " --key " + JSON.stringify(publicKey.trim()), ["added source " + name], () =>
      appSources.push({ name, url: indexURL, public_key: publicKey.trim(), fingerprint: "SHA256:ExampleOnlyNotARealFingerprintNew0000000000000", builtin: false, synced_at: "", app_count: 0, last_error: "" }),
    );
  },
  RemoveAppSource: (name, confirmed) =>
    !confirmed
      ? refuse("removing source " + name + " was not confirmed")
      : !appSources.some((x) => x.name === name)
        ? refuse("source " + JSON.stringify(name) + " not found")
        : one("Remove app source " + name, "pvm app source rm " + name, ["removed source " + name], () => {
            appSources = appSources.filter((x) => x.name !== name);
            // the apps it listed and nothing installed go with it
            plugins = plugins.filter((p) => p.origin !== "source:" + name || p.installed);
          }),
  SyncAppSources: (name) => backend.SyncAppSourcesVia(name, ""),
  SyncAppSourcesVia: (name, via) => {
    const which = appSources.filter((x) => name === "" || x.name === name);
    if (which.length === 0) {
      return refuse("source " + JSON.stringify(name) + " not found");
    }
    return runTask(
      name ? "Sync app source " + name : "Sync app sources",
      which.map((x) =>
        said("pvm app source sync " + x.name + viaFlag(via), ["fetched index.json and index.json.sig", "signature ok (" + x.fingerprint + ")", x.name + ": " + Math.max(1, x.app_count) + " apps"], () => {
          x.synced_at = new Date().toISOString();
          x.last_error = "";
          x.app_count = Math.max(1, x.app_count);
        }),
      ),
    );
  },
  AppPlugins: async () => structuredClone(plugins),
  PickPluginPackage: async () => "C:\\Users\\me\\Downloads\\demo_1.0.0.pvmapp",
  // a package names its app demo; one of an id the catalog has needs
  // --override, as a built-in app or one from another origin does
  InstallAppPlugin: (target, publicKey, allowUnsigned, override) => backend.InstallAppPluginVia(target, publicKey, allowUnsigned, override, ""),
  InstallAppPluginVia: (target, publicKey, allowUnsigned, override, via) => {
    const flags = [publicKey.trim() ? "--key " + JSON.stringify(publicKey.trim()) : "", allowUnsigned ? "--allow-unsigned" : "", override ? "--override" : ""].filter(Boolean).join(" ");
    const command = "pvm app plugin install " + target + (flags ? " " + flags : "") + viaFlag(via);
    const listed = plugins.find((p) => p.id === target);
    if (listed) {
      return one("Install app plugin " + target, command, ["downloaded " + target + " " + listed.version, "sha256 ok", "installed plugin " + target], () => (listed.installed = true));
    }
    const id = target.endsWith("demo_1.0.0.pvmapp") ? "demo" : (target.split(/[\\/]/).pop() ?? "demo").replace(/[_.].*$/, "").toLowerCase();
    const was = plugins.find((p) => p.id === id);
    if (!allowUnsigned && publicKey.trim() === "") {
      return runTask("Install app plugin " + target, [failing(command, "plugin package " + JSON.stringify(id) + " is unsigned; pass --key or --allow-unsigned")]);
    }
    if (was && was.origin !== "local" && !override) {
      return runTask("Install app plugin " + target, [failing(command, was.origin === "builtin" ? "app " + JSON.stringify(id) + " is built-in; pass --override to replace it with a plugin" : "app " + JSON.stringify(id) + " is already installed from " + was.origin + "; pass --override to replace it")]);
    }
    return one("Install app plugin " + target, command, ["read " + id + " 1.0.0", "installed plugin " + id], () => {
      plugins = [...plugins.filter((p) => p.id !== id), plugin(id, was?.name ?? "Demo", "An app from a local package", "local", "1.0.0", { overridden: was ? was.origin : "" })].sort((a, b) => a.id.localeCompare(b.id));
    });
  },
  RemoveAppPlugin: (id, confirmed) => {
    const p = plugins.find((x) => x.id === id);
    if (!confirmed) {
      return refuse("removing plugin " + id + " was not confirmed");
    }
    if (!p || !p.installed || p.origin === "builtin") {
      return refuse(p?.origin === "builtin" ? "app " + JSON.stringify(id) + " is built-in and cannot be removed" : "plugin " + JSON.stringify(id) + " is not installed");
    }
    return one("Remove app plugin " + id, "pvm app plugin rm " + id, ["removed plugin " + id], () => {
      if (p.overridden === "builtin") {
        // the built-in app takes its place again
        Object.assign(p, { origin: "builtin", version: "builtin", overridden: "", description: p.description.replace(/, from a package installed on this host$/, "") });
      } else if (p.origin.startsWith("source:")) {
        p.installed = false;
      } else {
        plugins = plugins.filter((x) => x !== p);
      }
    });
  },
  VMInstalledApps: async (vm) =>
    (installed[vm] ?? []).map((id) => {
      const p = plugins.find((x) => x.id === id);
      return {
        id,
        name: p?.name ?? id,
        origin: p?.origin ?? "local",
        // dev1 keeps Claude Desktop from a plugin older than the one here
        plugin_version: vm === "dev1" && id === "claude-desktop" && !upgraded.has(vm + "/" + id) ? "0.9.0" : (p?.version ?? ""),
        app_version: upgraded.has(vm + "/" + id) ? "1.1.0" : "1.0.0",
        window: p?.window ?? false,
        start: p?.start ?? id,
        needs_migration: vm === "dev1" && id === "claude-desktop" && !upgraded.has(vm + "/" + id),
        can_upgrade: true,
      };
    }),
  UpgradeApps: (vm, ids, all, start) => {
    const list = all ? (installed[vm] ?? []) : ids;
    if (list.length === 0) {
      return refuse("no installed apps to upgrade in " + vm);
    }
    const target = all ? "--all" : ids.join(" ");
    return runTask(all ? "Upgrade all apps in " + vm : "Upgrade apps in " + vm, [
      ...startFirst(vm, start),
      said("pvm app upgrade " + vm + " " + target + " -y", [...list.map((id) => "upgrading " + id), "upgraded " + list.join(", ")], () => list.forEach((id) => upgraded.add(vm + "/" + id))),
    ]);
  },
  SetExplorerMenu: async (on) => {
    settings.explorer_menu = on;
  },
  PendingWorkspace: async () => {
    const dir = pendingWorkspace;
    pendingWorkspace = "";
    return dir;
  },
};

interface Past {
  command: string;
  state: "done" | "failed" | "pending";
  lines?: string[];
  substeps?: ProgressStep[];
  // took is how long the command ran, in milliseconds
  took?: number;
}

// past shows a task that ended before the page opened. created says a
// failed create left its VM, and failedStep where its command failed.
function past(title: string, steps: Past[], error = "", failedStep = "", created = false): void {
  const id = ++ids;
  const failed = steps.findIndex((s) => s.state === "failed");
  publish({
    id,
    title,
    steps: steps.map((s) => ({ command: s.command, state: s.state, step_id: "", failed_step: s.state === "failed" ? failedStep : "", eta_sec: null, elapsed_ms: s.took ?? 0, substeps: s.substeps ?? [] })),
    done: true,
    ok: failed < 0,
    error,
    failed_step: failedStep,
    eta_sec: null,
    vm_created: created,
    can_retry_create: false,
    remaining: failed < 0 ? [] : steps.slice(failed + 1).map((s) => s.command),
  });
  steps.forEach((s, step) => (s.lines ?? []).forEach((line) => outputListeners.forEach((f) => f({ id, step, line }))));
}

// seed is what the page finds when it opens: a failed task, a finished
// one, and the create of apptest still waiting for the VM.
function seed(): void {
  if (empty || !state.daemon_healthy || state.backend !== "native" || scene === "loading" || scene === "error") {
    return;
  }
  const [gateway, boot, agent, ready] = startSpecs();
  past(
    "Create broken",
    [
      {
        command: "pvm create --name broken --image debian:12 --user pvm --cpus 2 --mem 4096 --disk 20 --no-start",
        state: "done",
        lines: ["created broken"],
        took: 2600,
        substeps: [sub("bake", "Prepare golden image", "skipped", { detail: "debian:12 is prepared" }), sub("disk", "Create disk", "done", { detail: "20 GB", elapsed_ms: 2600 })],
      },
      { command: "pvm route broken --via my-warp", state: "done", lines: ["broken -> my-warp"] },
      {
        command: "pvm start broken",
        state: "failed",
        lines: ["broken: starting (boot)", "broken: starting (provision)"],
        took: 21400,
        substeps: [
          sub(gateway.id, gateway.label, "done", { elapsed_ms: 2400 }),
          sub(boot.id, boot.label, "failed", { detail: brokenHint, elapsed_ms: 19000 }),
          sub(agent.id, agent.label, "pending", { eta_sec: agent.usual }),
          sub(ready.id, ready.label, "pending", { eta_sec: ready.usual }),
        ],
      },
      { command: "pvm app install broken claude-code codex", state: "pending" },
    ],
    "broken failed: " + brokenHint,
    "boot",
    true,
  );
  past("Start dev1", [
    {
      command: "pvm start dev1",
      state: "done",
      lines: ["dev1: starting (boot)", "dev1: starting (provision)", "dev1: starting (ssh)", "dev1: starting (agent)", "dev1: ready"],
      took: 42300,
      substeps: [
        sub(gateway.id, gateway.label, "done", { elapsed_ms: 2100 }),
        sub(boot.id, boot.label, "done", { detail: stageSays.ssh, elapsed_ms: 31400 }),
        sub(agent.id, agent.label, "done", { detail: "guest agent installed", elapsed_ms: 8400 }),
        sub(ready.id, ready.label, "done", { elapsed_ms: 400 }),
      ],
    },
  ]);
  void runTask(
    "Create apptest",
    [
      said("pvm create --name apptest --image ubuntu:24.04 --user pvm --cpus 4 --mem 8192 --disk 40 --no-start", ["created apptest"], undefined, 0),
      said("pvm route apptest --via my-exit", ["apptest -> my-exit"], undefined, 0),
      said("pvm app config apptest --clipboard both --audio out", ["app settings saved"], undefined, 0),
      {
        command: "pvm start apptest",
        async play(say, report) {
          ["apptest: starting (boot)", "apptest: starting (provision)", "apptest: starting (ssh)"].forEach(say);
          const m = machine("apptest");
          // the app found it starting and follows its stages, which have no times
          const p = track(startSpecs().map(({ id, label }) => ({ id, label })));
          p.start("gateway");
          p.done("gateway");
          p.start("boot", stageSays.ssh);
          report(p);
          // long enough to look at the page while it waits
          await sleep(45000);
          if (m.state !== "starting") {
            throw new Failure("apptest stopped before it was ready; see `pvm logs apptest`", "boot");
          }
          m.stage = "agent";
          say("apptest: starting (agent)");
          p.done("boot");
          p.start("agent", stageSays.agent);
          report(p);
          await sleep(4000);
          ["agent", "ready"].forEach((id) => p.done(id));
          m.state = "ready";
          m.started = Date.now();
          m.stage = "";
          say("apptest: ready");
          report(p);
        },
      },
      installStep("apptest", ["claude-code"]),
    ],
    "apptest",
  );
}

export function install(): void {
  (window as unknown as { pvmMock: unknown }).pvmMock = { sendWorkspace };
  connect({
    backend: () => backend,
    onTask: (callback) => {
      taskListeners.push(callback);
      if (taskListeners.length === 1) {
        // once the page listens for output too
        window.setTimeout(seed);
      }
    },
    onTaskOutput: (callback) => void outputListeners.push(callback),
    windowIsMinimised: async () => document.hidden,
    onLaunch: () => undefined,
    onState: (callback) => void stateListeners.push(callback),
    onWorkspace: (callback) => void workspaceListeners.push(callback),
    showWindow: () => undefined,
    minimiseWindow: () => undefined,
    toggleMaximised: () => undefined,
    windowIsMaximised: async () => false,
    closeWindow: () => undefined,
    copyText: (text) => navigator.clipboard.writeText(text).then(() => true),
    openURL: (url) => void window.open(url, "_blank", "noopener"),
    // ?planned=off shows them greyed out, as the app does
    planned: new URLSearchParams(location.search).get("planned") === "off" ? undefined : planned,
  });
}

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
// its check) and kept (a node of my-sub's chain left the subscription).
// &planned=off greys out what pvm has no command for yet, as the app does.

import {
  connect,
  type AppConfig,
  type Backend,
  type CatalogApp,
  type CreateRequest,
  type Exit,
  type Image,
  type MihomoSource,
  type NodeHealth,
  type Mount,
  type Planned,
  type PortMap,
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
}

// The app settings of each VM; one without an entry has pvm's defaults.
const appSettings: Record<string, AppConfig> = { apptest: { clipboard: "both", drop: "off", audio: "out", audio_silence: "skip", render_cpus: "2", scale: "1", keyring: "host", gpu: "off", motion: "default", motion_mode: "system", virgl: false, virgl_next: false, virgl_ok: true } };

const brokenHint = "provisioning stopped: the vm could not reach its exit my-warp; test the exit, then start broken again";

let machines: Machine[] = empty
  ? []
  : [
      { name: "dev1", image: "ubuntu:26.04", cpus: 4, mem_mb: 4096, disk_gb: 20, state: "ready", stage: "", hint: "", route: "", user: "dev", started: Date.now() - 8040_000 },
      { name: "dev2", image: "debian:13", cpus: 2, mem_mb: 2048, disk_gb: 20, state: "stopped", stage: "", hint: "", route: "my-warp", qemu: "11.1.3-pvm1" },
      { name: "apptest", image: "ubuntu:24.04", cpus: 4, mem_mb: 8192, disk_gb: 40, state: "starting", stage: "ssh", hint: "", route: "my-exit" },
      { name: "broken", image: "debian:12", cpus: 2, mem_mb: 4096, disk_gb: 20, state: "failed", stage: "", hint: brokenHint, route: "my-warp", qemu: "11.0.2-pvm1" },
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
const exitNode = (name: string): ExitNode | undefined => nodes.find((n) => n.name === name);
const exitTZ = (n: ExitNode | undefined): string => n?.tz || n?.tz_auto || "";
let defaultExit = empty ? "direct" : "my-exit";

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

let routeRules: RouteRule[] = empty
  ? []
  : [
      { type: "domain-suffix", pattern: "example.com", action: "proxy", exit: "my-exit", dns: "" },
      { type: "cidr", pattern: "10.0.0.0/8", action: "direct", exit: "", dns: "" },
      { type: "domain-suffix", pattern: "corp.example.com", action: "internal", exit: "", dns: "" },
    ];

let workspaces: Workspace[] = empty
  ? []
  : [
      { id: "my-project", vm: "dev1", mode: "mount", host_path: "C:\\Users\\me\\projects\\my-project", guest_path: "/workspace/my-project", read_only: false, last_transfer: "" },
      { id: "notes", vm: "dev2", mode: "sync", host_path: "C:\\Users\\me\\notes", guest_path: "/workspace/notes", read_only: false, last_transfer: new Date(Date.now() - 12 * 60000).toISOString() },
      { id: "site", vm: "apptest", mode: "copy", host_path: "C:\\Users\\me\\site", guest_path: "/workspace/site", read_only: false, last_transfer: new Date(Date.now() - 26 * 3600000).toISOString() },
    ];

const settings: Settings = { default_vm: empty ? "" : "dev1", daemon_at_login: true, daemon_at_login_old: false, app_at_login: false, power: "auto" };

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

let qemuBuilds: QEMUBuild[] = noQEMU ? [] : [projectBuild()];
let leftovers = true;

const checkFailed = tag + " failed its check: bin/qemu-system-x86_64.exe differs from SHA256SUMS; reinstall: pvm qemu rm " + tag + " -y && pvm qemu install " + tag + " --use";

// ?platform=darwin or linux previews that host's shell in the browser.
const mockPlatform = new URLSearchParams(location.search).get("platform");

const state: State = {
  backend: scene === "wsl" ? "wsl" : "native",
  daemon_healthy: scene !== "stopped" && scene !== "down",
  daemon_stopped: scene === "stopped",
  app_version: "v1.4.0",
  daemon_version: "v1.4.1",
  accel: mockPlatform === "darwin" ? "hvf" : mockPlatform === "linux" ? "kvm" : "whpx",
  tcg_fallback: 1,
  data_dir: mockPlatform === "darwin" ? "/Users/me/.pvm" : mockPlatform === "linux" ? "/home/me/.pvm" : "C:\\Users\\me\\.pvm",
  host_cpus: 12,
  host_mem_mb: 32768,
  qemu: {
    ready: !noQEMU,
    default: qemuBuilds.length > 0 ? tag : "",
    default_label: qemuBuilds.length > 0 ? qemuBuilds[0].label : "",
    problem: scene === "blocked" ? checkFailed : "",
    blocked: scene === "blocked" ? ["cluster 1: " + checkFailed] : [],
    recommended: { id: tag, size_mb: 72, installed: qemuBuilds.length > 0 },
    official: noQEMU
      ? { found: false, label: "", version: "", path: "", problem: "QEMU from MSYS2 UCRT64 is not installed in C:\\msys64", registered: false }
      : { found: true, label: "QEMU from MSYS2 UCRT64", version: "11.1.0-1", path: "C:\\msys64\\ucrt64\\bin\\qemu-system-x86_64.exe", problem: "", registered: false },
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
};

// setDefault makes a build the default, as pvm qemu use does.
function setDefault(b: QEMUBuild): void {
  qemuBuilds = [...qemuBuilds.filter((x) => x.id !== b.id).map((x) => ({ ...x, default: false })), { ...b, default: true }];
  state.qemu = { ...state.qemu, ready: true, default: b.id, default_label: b.label, problem: "", blocked: [] };
  state.qemu.recommended.installed = qemuBuilds.some((x) => x.id === tag);
  state.qemu.official.registered = qemuBuilds.some((x) => x.id === "official");
}

function installQEMU(command: string, download: boolean): Promise<Task> {
  const lines = [
    ...(download ? ["downloading pvm-qemu-" + tag + "-windows-amd64.tar.gz", ...[10, 30, 50, 70, 90, 100].map((p) => "  " + p + "%")] : []),
    "verifying pvm-qemu-" + tag + "-windows-amd64.tar.gz",
    "checking " + tag,
    "installed " + tag + " (QEMU 11.1.3) and made it the default",
  ];
  return runTask("Install QEMU", [said("PVM_BACKEND=native " + command, lines, () => setDefault(projectBuild()), scene === "installing" ? 2500 : 400)]);
}

const images: Image[] = [
  { spec: "ubuntu:26.04", golden: true },
  { spec: "ubuntu:24.04", golden: false },
  { spec: "debian:13", golden: true },
  { spec: "debian:12", golden: true },
];

const catalog: CatalogApp[] = [
  { id: "claude-code", name: "Claude Code", description: "Anthropic's coding agent for the terminal", homepage: "", source: "official", window: false, start: "claude" },
  { id: "claude-desktop", name: "Claude Desktop", description: "Anthropic's desktop app (Linux beta)", homepage: "", source: "official", window: true, start: "claude-desktop" },
  { id: "codex", name: "Codex CLI", description: "OpenAI's coding agent for the terminal", homepage: "", source: "official", window: false, start: "codex" },
  { id: "firefox", name: "Firefox", description: "Mozilla's web browser", homepage: "", source: "official", window: true, start: "firefox" },
];

const installed: Record<string, string[]> = { dev1: ["claude-code", "claude-desktop", "firefox"], apptest: ["claude-desktop"], dev2: ["firefox"] };
let shortcuts: { key: string; place: "desktop" | "start" }[] = [{ key: "dev1/claude-desktop", place: "start" }];

const taskListeners: ((task: Task) => void)[] = [];
const outputListeners: ((output: TaskOutput) => void)[] = [];
let ids = 0;

type Say = (line: string) => void;

// A step plays its output and its effect; throwing fails it.
interface Step {
  command: string;
  play(say: Say): Promise<void>;
}

const publish = (task: Task): void => taskListeners.forEach((f) => f(structuredClone(task)));

// runTask runs the steps in order and stops at the first that fails, as
// runTask in internal/desktop does.
// The tasks asked to stop after the step at work.
const stopping = new Set<number>();
const runningIds = new Set<number>();

async function runTask(title: string, steps: Step[]): Promise<Task> {
  const task: Task = { id: ++ids, title, steps: steps.map((s) => ({ command: s.command, state: "pending" })), done: false, ok: false, error: "", remaining: [] };
  runningIds.add(task.id);
  try {
    return await playTask(task, steps);
  } finally {
    runningIds.delete(task.id);
    stopping.delete(task.id);
  }
}

async function playTask(task: Task, steps: Step[]): Promise<Task> {
  for (const [i, step] of steps.entries()) {
    if (stopping.has(task.id)) {
      task.done = true;
      task.error = "stopped before this step; the steps from here on did not run";
      task.remaining = steps.slice(i).map((s) => s.command);
      publish(task);
      return structuredClone(task);
    }
    task.steps[i].state = "running";
    publish(task);
    try {
      await step.play((line) => outputListeners.forEach((f) => f({ id: task.id, step: i, line })));
    } catch (e) {
      task.steps[i].state = "failed";
      task.done = true;
      task.error = e instanceof Error ? e.message : String(e);
      task.remaining = steps.slice(i + 1).map((s) => s.command);
      publish(task);
      return structuredClone(task);
    }
    task.steps[i].state = "done";
  }
  task.done = task.ok = true;
  publish(task);
  return structuredClone(task);
}

// said is a step that prints its lines over a while, then takes effect.
function said(command: string, lines: string[], effect: () => void = () => {}, ms = 500): Step {
  return {
    command,
    async play(say) {
      for (const line of lines) {
        await sleep(ms);
        say(line);
      }
      await sleep(ms);
      effect();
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

// startStep starts a VM and follows its stages, as the app's own wait
// does. broken never gets past provisioning.
function startStep(name: string, pace = 1300): Step {
  return {
    command: "pvm start " + name,
    async play(say) {
      const m = machine(name);
      m.hint = "";
      for (const stage of ["boot", "provision", "ssh", "agent"]) {
        m.state = "starting";
        m.stage = stage;
        say(name + ": starting (" + stage + ")");
        await sleep(pace);
        if (machine(name).state !== "starting") {
          throw new Error(name + " stopped before it was ready; see `pvm logs " + name + "`");
        }
        if (name === "broken" && stage === "provision") {
          m.state = "failed";
          m.stage = "";
          m.hint = brokenHint;
          throw new Error(name + " failed: " + brokenHint);
        }
      }
      m.state = "ready";
      m.started = Date.now();
      m.stage = "";
      say(name + ": ready");
    },
  };
}

// waitStep follows a VM that is starting already, as the step that only
// waits does in internal/desktop.
function waitStep(name: string): Step {
  return {
    command: "pvm start " + name,
    async play(say) {
      let shown = "";
      for (;;) {
        const m = machine(name);
        if (m.state === "ready") {
          say(name + ": ready");
          return;
        }
        if (m.state === "failed") {
          throw new Error(name + " failed: " + m.hint);
        }
        if (m.state === "stopped") {
          throw new Error(name + " stopped before it was ready; see `pvm logs " + name + "`");
        }
        if (m.stage !== "" && m.stage !== shown) {
          shown = m.stage;
          say(name + ": starting (" + m.stage + ")");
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

function configFlags(c: AppConfig): string[] {
  return [c.clipboard && "--clipboard " + c.clipboard, c.drop && "--drop " + c.drop, c.audio && "--audio " + c.audio, c.audio_silence && "--audio-silence " + c.audio_silence, c.render_cpus && "--render-cpus " + c.render_cpus, c.scale && "--scale " + c.scale, c.keyring && "--keyring " + c.keyring, c.gpu && "--gpu " + c.gpu].filter((f): f is string => f !== "");
}

const configure = (name: string, c: AppConfig): Step =>
  said("pvm app config " + name + " " + configFlags(c).join(" "), ["app settings saved"], () => {
    const now = (appSettings[name] ??= { clipboard: "off", drop: "off", audio: "out", audio_silence: "skip", render_cpus: "2", scale: "1", keyring: "off", gpu: "off", motion: "default", motion_mode: "system", virgl: false, virgl_next: false, virgl_ok: true });
    appSettings[name] = { clipboard: c.clipboard || now.clipboard, drop: c.drop || now.drop, audio: c.audio || now.audio, audio_silence: c.audio_silence || now.audio_silence, render_cpus: c.render_cpus || now.render_cpus, scale: c.scale || now.scale, keyring: c.keyring || now.keyring, gpu: c.gpu || now.gpu, motion: c.motion || now.motion, motion_mode: now.motion_mode, virgl: now.virgl, virgl_next: now.virgl_next, virgl_ok: now.virgl_ok };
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

function installStep(name: string, apps: string[]): Step {
  const lines = apps.flatMap((id) => [id + ": downloading", id + ": installing", "installed " + id]);
  return said("pvm app install " + name + " " + apps.join(" "), lines, () => (installed[name] = [...new Set([...(installed[name] ?? []), ...apps])]), 600);
}

function createSteps(r: CreateRequest): Step[] {
  const golden = images.find((i) => i.spec === r.image)?.golden ?? true;
  const flags = configFlags(r.app_config);
  return [
    said(
      "pvm create --name " + r.name + " --image " + r.image + " --user " + r.user + " --cpus " + r.cpus + " --mem " + r.mem_mb + " --disk " + r.disk_gb + " --no-start" + (r.qemu === "" ? "" : " --qemu " + r.qemu),
      [...(golden ? [] : ["no prepared image for " + r.image + " yet", "downloading the base image", "baking the prepared image", "prepared " + r.image]), "created " + r.name],
      () => machines.push({ name: r.name, image: r.image, cpus: r.cpus, mem_mb: r.mem_mb, disk_gb: r.disk_gb, state: "stopped", stage: "", hint: "", route: "", qemu: r.qemu }),
      golden ? 500 : 900,
    ),
    ...(r.exit === "" || r.exit === "default" ? [] : [said("pvm route " + r.name + " --via " + r.exit, [r.name + " -> " + r.exit], () => (machine(r.name).route = r.exit))]),
    ...(flags.length === 0 ? [] : [configure(r.name, r.app_config)]),
    startStep(r.name),
    ...(r.apps.length === 0 ? [] : [installStep(r.name, r.apps)]),
  ];
}

const one = (title: string, command: string, lines: string[] = [], effect?: () => void): Promise<Task> => runTask(title, [said(command, lines, effect)]);

const refuse = (text: string): Promise<never> => Promise.reject(text);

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
        user: m.user ?? "pvm",
        ip: "100.99.1." + (11 + machines.indexOf(m)),
        uptime_s: m.state === "ready" ? Math.round((Date.now() - (m.started ?? Date.now())) / 1000) : 0,
        tz: exitTZ(exitNode(m.route === "" ? defaultExit : m.route)),
        locale: exitNode(m.route === "" ? defaultExit : m.route)?.locale || (exitTZ(exitNode(m.route === "" ? defaultExit : m.route)) ? "en_US.UTF-8" : ""),
        autostart: m.autostart ?? false,
        power: m.state === "stopped" ? ("" as const) : settings.power === "off" ? ("full" as const) : m.name === "dev1" ? ("perf" as const) : ("eco" as const),
        power_reason: settings.power === "off" ? "off" : m.name === "dev1" ? "app" : "idle",
        power_since: new Date(Date.now() - 95_000).toISOString(),
      }))
      .sort((a, b) => a.name.localeCompare(b.name)),
  InstalledApps: async (vm) => {
    await sleep(400);
    return catalog.filter((app) => (installed[vm] ?? []).includes(app.id));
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
    return { ...(appSettings[vm] ?? { clipboard: "off", drop: "off", audio: "out", audio_silence: "skip", render_cpus: "2", scale: "1", keyring: "off", gpu: "off", motion: "default", motion_mode: "system", virgl: false, virgl_next: false, virgl_ok: true }) };
  },
  Catalog: async () => catalog,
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
      rules: routeRules.filter((r) => r.action === "proxy" && r.exit === n.name).map((r) => r.type + " " + r.pattern),
      ssh: n.ssh ?? "",
    })),
  DefaultExit: async () => defaultExit,
  Workspaces: async () => structuredClone(workspaces),
  Settings: async () => ({ ...settings }),
  Images: async () => images,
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
          qemuBuilds = [...qemuBuilds, { ...projectBuild(), id, label: id + " (project build, QEMU " + id.split("-")[0] + ")", version: id.split("-")[0], default: false, installed_at: new Date().toISOString(), size_mb: 141 }];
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
  StopVM: (name) =>
    one("Stop " + name, "pvm stop " + name, ["stopped " + name], () => {
      const m = machine(name);
      m.state = "stopped";
      m.stage = m.hint = "";
    }),
  DeleteVM: (name, confirmed) =>
    confirmed ? one("Delete " + name, "pvm rm " + name + " -y", ["deleted " + name], () => (machines = machines.filter((m) => m.name !== name))) : refuse("deleting " + name + " was not confirmed"),
  RunApp: (name, target, start) => runTask("Open an app in " + name, [...startFirst(name, start), appStep(name, appArgs(target))]),
  RunCatalogApp: (name, id, start) => {
    const app = catalog.find((a) => a.id === id);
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
      ? refuse("the default exit must be an exit, direct or noexit")
      : one("Default exit: " + via, "pvm route default --via " + via, ["default -> " + via], () => (defaultExit = via)),
  CreateVM: (r) => (machines.some((m) => m.name === r.name) ? refuse("vm " + r.name + " already exists") : runTask("Create " + r.name, createSteps(r))),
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
  TestExit: (name, speed) =>
    exitNode(name)?.kind === "mihomo"
      ? one("Test exit " + name, "pvm exit test " + name, ["probing " + name + " through its Mihomo core on the gateway...", "egress=ok: public exit ip=203.0.113.30 via cloudflare country=JP tz=Asia/Tokyo"])
      : one("Test exit " + name, "pvm exit test " + name + (speed ? " --speed" : ""), ["handshake: ok", "dns: ok", ...(speed ? ["down 182 Mbit/s, up 41 Mbit/s"] : []), name + ": ok"]),
  RemoveExit: (name, moveTo, confirmed) => {
    const own = machines.filter((m) => m.route === name);
    const first = routeRules.findIndex((r) => r.action === "proxy" && r.exit === name);
    const used = defaultExit === name || own.length > 0 || first >= 0;
    if (used && moveTo === "") {
      return refuse("exit " + name + " is still used; choose where they go");
    }
    if (!confirmed) {
      return refuse("removing exit " + name + " was not confirmed");
    }
    const moved = routeRules.map((r) => (r.action === "proxy" && r.exit === name ? (moveTo === "direct" ? { ...r, action: "direct" as const, exit: "" } : { ...r, exit: moveTo }) : r));
    const steps: Step[] = [];
    if (defaultExit === name) {
      steps.push(said("pvm route default --via " + moveTo, ["default -> " + moveTo], () => (defaultExit = moveTo)));
    }
    own.forEach((m) => steps.push(said("pvm route " + m.name + " --via " + moveTo, [m.name + " -> " + moveTo], () => (m.route = moveTo))));
    if (first >= 0) {
      for (let i = routeRules.length - 1; i >= first; i--) {
        steps.push(said("pvm route rm " + i, ["removed rule " + i]));
      }
      moved.slice(first).forEach((r) => steps.push(said("pvm route add " + r.action + " --" + r.type + " " + r.pattern + (r.action === "proxy" ? " --via " + r.exit : ""), ["added"])));
    }
    steps.push(said("pvm exit rm " + name, ["exit " + JSON.stringify(name) + " removed"], () => {
      routeRules = moved;
      nodes = nodes.filter((n) => n.name !== name);
    }));
    return runTask("Remove exit " + name, steps);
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
        c.virgl_next = true;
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
  SetDaemonAtLogin: (on) =>
    on
      ? one("Start the daemon at login", "pvm daemon install", [], () => (settings.daemon_at_login = true))
      : one("Do not start the daemon at login", "pvm daemon uninstall", [], () => (settings.daemon_at_login = false)),

  StopTask: async (id) => {
    if (!runningIds.has(id)) {
      return refuse("task " + id + " is not running");
    }
    stopping.add(id);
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
  RouteRules: async () => structuredClone(routeRules),
  PickMihomoFile: async () => "C:\\Users\\me\\Downloads\\sub.yaml",
  PickSaveFile: async (name) => "C:\\Users\\me\\Downloads\\" + name,
  Upgrade: async () => (scene === "upgrade" ? "v1.6.0" : ""),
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
  SaveRouteRules: (_was, want) => runTask("Save the routing rules", [said("pvm route ...", ["saved " + want.length + " rules"], () => (routeRules = structuredClone(want)))]),
  ExplainRoute: (vm, target) =>
    one("Where " + vm + " sends " + target, "pvm route explain " + vm + " " + target, [
      target + " -> " + (target.endsWith("example.com") ? "rule 1: proxy via my-exit" : "no rule matches; the route of " + vm + ": " + defaultExit),
    ]),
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
    (n.pool ?? []).forEach((x, i) => {
      const reachable = i % 5 !== 4;
      nodes[x] = { reachable, latency_ms: reachable ? 90 + ((i * 137) % 900) : 0, error: reachable ? "" : "timed out", mbps: reachable && i % 2 === 0 ? 20 + ((i * 31) % 180) : 0, speed_at: reachable && i % 2 === 0 ? hoursAgo(2) : "" };
    });
    const chain = (n.chain?.length ?? 0) > 1 ? { reachable: true, latency_ms: 420, error: "", mbps: 0, speed_at: "" } : null;
    return { tested_at: hoursAgo(0.2), nodes, chain };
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
  CheckForUpgrade: () => one("Check for updates", "pvm upgrade --check", ["pvm is up to date"]),
};

// past shows a task that ended before the page opened.
function past(title: string, steps: { command: string; state: "done" | "failed" | "pending"; lines?: string[] }[], error = ""): void {
  const id = ++ids;
  const failed = steps.findIndex((s) => s.state === "failed");
  publish({
    id,
    title,
    steps: steps.map((s) => ({ command: s.command, state: s.state })),
    done: true,
    ok: failed < 0,
    error,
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
  past(
    "Create broken",
    [
      { command: "pvm create --name broken --image debian:12 --user pvm --cpus 2 --mem 4096 --disk 20 --no-start", state: "done", lines: ["created broken"] },
      { command: "pvm route broken --via my-warp", state: "done", lines: ["broken -> my-warp"] },
      { command: "pvm start broken", state: "failed", lines: ["broken: starting (boot)", "broken: starting (provision)"] },
      { command: "pvm app install broken claude-code codex", state: "pending" },
    ],
    "broken failed: " + brokenHint,
  );
  past("Start dev1", [{ command: "pvm start dev1", state: "done", lines: ["dev1: starting (boot)", "dev1: starting (provision)", "dev1: starting (ssh)", "dev1: starting (agent)", "dev1: ready"] }]);
  void runTask("Create apptest", [
    said("pvm create --name apptest --image ubuntu:24.04 --user pvm --cpus 4 --mem 8192 --disk 40 --no-start", ["created apptest"], undefined, 0),
    said("pvm route apptest --via my-exit", ["apptest -> my-exit"], undefined, 0),
    said("pvm app config apptest --clipboard both --audio out", ["app settings saved"], undefined, 0),
    {
      command: "pvm start apptest",
      async play(say) {
        ["apptest: starting (boot)", "apptest: starting (provision)", "apptest: starting (ssh)"].forEach(say);
        const m = machine("apptest");
        // long enough to look at the page while it waits
        await sleep(45000);
        if (m.state !== "starting") {
          throw new Error("apptest stopped before it was ready; see `pvm logs apptest`");
        }
        m.stage = "agent";
        say("apptest: starting (agent)");
        await sleep(4000);
        m.state = "ready";
        m.started = Date.now();
        m.stage = "";
        say("apptest: ready");
      },
    },
    installStep("apptest", ["claude-code"]),
  ]);
}

export function install(): void {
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

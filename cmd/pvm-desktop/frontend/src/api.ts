// The typed edge to the Go backend. Field names are the json tags of
// internal/desktop; the Backend interface is checked against the Go
// methods by TestFrontendAPI.

export interface State {
  backend: string; // native or wsl
  daemon_healthy: boolean;
  daemon_stopped: boolean;
  app_version: string;
  daemon_version: string;
  accel: string;
  tcg_fallback: number;
  data_dir: string;
  host_cpus: number; // the host's logical processors
  host_mem_mb: number;
  qemu: QEMUState;
  perfvm_off: boolean; // config.yaml sets perfvm: off
  marker: string;
  platform: string; // darwin, linux or windows
  native_titlebar: string; // "" on windows, "inset" on darwin, "system" on linux
  power_scheduling: boolean;
  app_menu_label: string; // "Start menu" / "Applications" / "Applications menu"
  cli_path: string;
  bundled_cli: boolean;
  xpra_available: boolean;
  explorer_menu_supported: boolean;
}

// QEMUState is read without the daemon. ready is false until a default
// build is set; the app then shows its QEMU page.
export interface QEMUState {
  ready: boolean;
  default: string;
  default_label: string;
  problem: string; // why VMs cannot start now, or ""
  blocked: string[];
  recommended: QEMURecommended;
  official: QEMUOfficial;
}

export interface QEMURecommended {
  id: string; // "" when this pvm pins no build for the host
  size_mb: number;
  installed: boolean;
}

export interface QEMUOfficial {
  found: boolean;
  label: string;
  version: string;
  path: string;
  problem: string; // how to install it, when not found
  registered: boolean;
}

export interface QEMUBuild {
  id: string;
  label: string;
  source: "project" | "official";
  version: string;
  path: string;
  default: boolean;
  virtio_9p: boolean;
  withdrawn: string;
  perfvm: boolean; // validated for PerfVM under WHPX
  virgl: boolean; // a VM on it can have a virgl GPU
  size_mb: number; // project builds only
  installed_at: string; // RFC 3339, project builds only
}

// QEMUPinned is a build this pvm pins for the host.
export interface QEMUPinned {
  id: string;
  size_mb: number;
  recommended: boolean;
  installed: boolean;
  withdrawn: string;
}

export interface QEMULeftover {
  path: string;
  reason: string;
  size_mb: number;
}

export interface VM {
  name: string;
  image: string;
  state: "stopped" | "starting" | "ready" | "failed";
  stage: string;
  hint: string;
  cpus: number;
  mem_mb: number;
  disk_gb: number;
  exit: string;
  exit_own: boolean;
  default: boolean;
  qemu: string; // the build the VM is pinned to; "" follows the default
  qemu_running: string; // the build a running VM was started with; "" when stopped
  qemu_missing: boolean; // the pinned build is not installed
  perfvm: boolean; // under WHPX: a PerfVM from its next start
  virgl: boolean;
  virgl_next: boolean;
  virgl_off_next: boolean;
  virgl_ok: boolean;
  user: string;
  ip: string; // "" before it has one
  uptime_s: number; // how long a running VM has run
  tz: string; // the region its exit gave it
  locale: string;
  autostart: boolean; // starts when the daemon starts at sign-in
  // how a running VM is scheduled: perf, eco or full (power: off); "" when
  // stopped or not known yet
  power: "" | "perf" | "eco" | "full";
  power_reason: string; // idle, busy, app, exec, input, start, login, off
  power_since: string; // RFC 3339
  recovery: "" | "start" | "restart" | "recreate";
}

export interface CatalogApp {
  id: string;
  name: string;
  description: string;
  homepage: string;
  source: string; // official or community
  window: boolean;
  start: string;
}

// Shortcut is a Windows shortcut PVM Desktop made for a program.
export interface Shortcut {
  key: string; // the program, as AppEntry.key
  place: "desktop" | "start";
  missing: boolean; // the file is gone
}

// Launch is what a shortcut asked for: a program key, or why it was refused.
export interface Launch {
  key: string;
  error: string;
}

export interface Exit {
  name: string;
  kind: "agent" | "warp" | "mihomo";
  endpoint: string;
  server: string; // the control plane, agent exits only
  transport: string; // udp or tcp, agent exits only
  tz: string; // "" for automatic
  tz_auto: string; // the zone found from the exit's address, "" before
  locale: string; // "" for automatic: en_US.UTF-8
  default: boolean;
  ip_mode: string; // static, dynamic or off
  ip_scope: string;
  anchor: string; // where the address was first seen
  anchor_ip: string;
  node: string; // mihomo only
  chain: string[]; // the nodes traffic passes, the exit node last
  file: string; // the config file a mihomo exit came from
  subscription: Subscription | null;
  vms: string[];
  rules: string[];
  // ssh reaches an agent exit's VPS to make invites; "" when unknown
  ssh: string;
}

// The link of a subscription holds the provider's token and never
// reaches the page; host names where it is.
export interface Subscription {
  host: string;
  every: string; // off, 6h, 12h, 24h or 7d
  updated_at: string; // RFC 3339, "" before the first update
  error: string; // why the last update failed
  added: string[];
  removed: string[];
  kept: string[]; // nodes of the chain gone from the subscription
  next_update: string; // RFC 3339; "" when updated only by hand
}

// The last test of a mihomo node, or of an exit's chain.
export interface NodeHealth {
  reachable: boolean;
  latency_ms: number;
  udp: boolean;
  udp_error: string;
  error: string;
  mbps: number; // measured at speed_at
  speed_at: string; // RFC 3339; "" when bandwidth was never measured
}

// Options for TestExitWith (protocol/transport selection, Mihomo subset, concurrency).
export interface ExitTestRequest {
  speed: boolean;
  transport: string;
  node: string;
  chain_only: boolean;
  concurrency: number;
}

// The last test of a mihomo exit's nodes; tested_at is "" before the first.
export interface MihomoHealth {
  tested_at: string;
  nodes: Record<string, NodeHealth>;
  chain: NodeHealth | null;
}

// Where a mihomo exit's nodes come from: a file or a subscription link.
export interface MihomoSource {
  name: string;
  file: string;
  link: string;
}

export interface Workspace {
  id: string;
  vm: string;
  mode: "mount" | "sync" | "copy";
  host_path: string;
  guest_path: string;
  read_only: boolean;
  last_transfer: string; // RFC 3339, or empty
}

export interface Settings {
  default_vm: string;
  daemon_at_login: boolean;
  daemon_at_login_old: boolean; // the login task predates autostart
  app_at_login: boolean;
  power: "auto" | "off";
  host_gpu: "igpu" | "dgpu" | "system";
  explorer_menu: boolean;
}

export interface DesktopUpgradeInfo {
  current: string;
  latest: string;
  available: boolean;
  installer_kind: string;
  asset_name: string;
  downloaded_path: string;
  can_auto_apply: boolean;
}

export interface Image {
  spec: string;
  golden: boolean;
}

export interface ImageRecord {
  spec: string;
  distro: string;
  image_version: string;
  kind: "golden" | "base";
  version: number;
  file: string;
  size_bytes: number;
  built_at: string;
  qemu_build: string;
  recipe_version: number;
  outdated: boolean;
  latest: boolean;
  default: boolean;
  used_by: string[];
}

export interface CreateDefaults {
  user: string;
  cpus: number;
  mem_mb: number;
  disk_gb: number;
  exit: string;
}

// Sent, an empty field leaves that setting as it is; read, every field
// is named.
export interface AppConfig {
  clipboard: string; // off, to-guest, to-host or both
  drop: string; // on or off
  notifications: string; // on or off
  audio: string; // off, out or both
  audio_silence: string; // skip or send
  render_cpus: string; // vCPUs for Chromium renderers, 0 no limit
  scale: string; // 1, 1.25, 1.5 or 2: how much the host enlarges the windows
  keyring: string; // off or host
  passkeys: string; // off or host
  gpu: string; // off or gl: how Chromium and Electron apps draw
  motion: string; // default, system, reduce or full: whether apps animate
  touch: string; // scroll, mouse or off: how touchscreen input works on Windows
  motion_mode: string; // what default is for this VM; read only
  // read only: whether the VM has the virgl GPU gpu gl draws on, schedules
  // it on/off at its next start, whether its build+image support one, and
  // how many apps are recorded on the running VM
  virgl: boolean;
  virgl_next: boolean;
  virgl_off_next: boolean;
  virgl_ok: boolean;
  running_apps: number;
}

export interface CreateRequest {
  name: string;
  image: string;
  user: string;
  cpus: number;
  mem_mb: number;
  disk_gb: number;
  exit: string;
  app_config: AppConfig;
  apps: string[];
  qemu: string;
  virgl: boolean; // a virgl GPU, which GPU drawing on the VM's GPU needs
}

export interface Resources {
  cpus: number;
  mem_mb: number;
  disk_gb: number;
}

export interface AddExitRequest {
  name: string;
  invite: string;
  server: string;
  token: string;
  transport: string; // auto, udp or tcp
}

export interface CreateWorkspaceRequest {
  id: string;
  vm: string;
  mode: string;
  host_path: string;
  read_only: boolean;
  confirmed: boolean;
  start: boolean;
}

// Disk is how much of its disk a running VM's guest uses, in MiB.
export interface Disk {
  used_mb: number;
  total_mb: number;
}

export interface Snapshot {
  exists: boolean;
  cpus: number;
  mem_mb: number;
  created_at: string; // RFC 3339
  consumed: boolean;
  build: string;
}

export interface PortMap {
  host_port: number;
  guest_port: number;
  proto: "tcp" | "udp";
}

export interface Mount {
  host: string;
  guest: string;
  read_only: boolean;
}

export interface RouteRule {
  type: "domain-suffix" | "domain-prefix" | "domain-keyword" | "cidr" | "any"; // "any" is for rule groups only
  pattern: string;
  action: "direct" | "proxy" | "internal";
  exit: string; // proxy: an exit, exit group or noexit
  dns: string; // internal: a resolver, "" for the host's
}

// Sent, an empty field leaves that setting as it is.
export interface ExitOptions {
  tz: string;
  locale: string;
  ip_mode: string;
  ip_scope: string;
  rebind: boolean;
}

export interface ProgressStep {
  id: string;
  label: string;
  state: "pending" | "running" | "done" | "skipped" | "failed";
  detail: string;
  done: number;
  total: number;
  unit: "" | "bytes" | "packages" | "percent";
  rate_bps: number;
  eta_sec: number | null;
  elapsed_ms: number;
  steps: ProgressStep[];
}

export interface Step {
  command: string;
  state: "pending" | "running" | "done" | "failed";
  step_id: string;
  failed_step: string;
  eta_sec: number | null;
  elapsed_ms: number;
  substeps: ProgressStep[];
}

export interface Task {
  id: number;
  title: string;
  steps: Step[];
  done: boolean;
  ok: boolean;
  error: string;
  failed_step: string;
  eta_sec: number | null;
  vm_created: boolean;
  can_retry_create: boolean;
  remaining: string[];
}

export interface ExitGroup {
  name: string;
  members: string[];
  active: string;
  default: boolean;
  vms: string[];
  rules: string[];
}

export interface RouteGroup {
  name: string;
  rules: RouteRule[];
  default: boolean;
  vms: string[];
}

export interface CreateJob {
  name: string;
  job_id: string;
  status: "running" | "interrupted" | "failed";
  current_step: string;
  completed_steps: string[];
  failed_step: string;
  error: string;
  vm_created: boolean;
  updated_at: string; // RFC 3339
  steps: Step[];
  logs: TaskOutput[];
  request: CreateRequest;
}

export interface AppRecommended {
  clipboard: string;
  drop: string;
  notifications: string;
  audio: string;
  keyring: string;
  passkeys: string;
  gpu: string;
}

export interface AppSource {
  name: string;
  url: string;
  public_key: string;
  fingerprint: string;
  builtin: boolean;
  synced_at: string;
  app_count: number;
  last_error: string;
}

export interface AppPlugin {
  id: string;
  name: string;
  description: string;
  homepage: string;
  source: string;
  origin: string;
  version: string;
  installed: boolean;
  overridden: string;
  window: boolean;
  start: string;
  icon: string;
  distros: string[];
  arches: string[];
  recommended: AppRecommended;
}

export interface VMAppStatus {
  id: string;
  name: string;
  origin: string;
  plugin_version: string;
  app_version: string;
  window: boolean;
  start: string;
  needs_migration: boolean;
  can_upgrade: boolean;
}

export interface TaskOutput {
  id: number;
  step: number;
  line: string;
}

// A read, or an action the backend refused, rejects with an error
// string. An action that ran resolves with its Task; ok says how it went.
// start, where a method takes it, says the user agreed to start a stopped
// VM: the task starts it, or waits for one that is starting, before `pvm app`.
export interface Backend {
  State(): Promise<State>;
  VMs(): Promise<VM[]>;
  InstalledApps(vm: string): Promise<CatalogApp[]>;
  // AppIcons maps programs to data URLs of their icons in the VM.
  AppIcons(vm: string, programs: string[]): Promise<Record<string, string>>;
  Shortcuts(): Promise<Shortcut[]>;
  // icon is a PNG of at most 256 pixels, in base64
  AddShortcut(key: string, name: string, place: string, icon: string): Promise<void>;
  RemoveShortcut(key: string, place: string): Promise<void>;
  TakeLaunches(): Promise<Launch[]>;
  // LaunchCard shows the window as a shortcut's launch card of width by
  // height pixels at the bottom right of the screen; EndLaunchCard puts it
  // back, or shows it
  LaunchCard(width: number, height: number): Promise<void>;
  EndLaunchCard(show: boolean): Promise<void>;
  AppSettings(vm: string): Promise<AppConfig>;
  Catalog(): Promise<CatalogApp[]>;
  Exits(): Promise<Exit[]>;
  DefaultExit(): Promise<string>;
  Workspaces(): Promise<Workspace[]>;
  Settings(): Promise<Settings>;
  Images(): Promise<Image[]>;
  ImageRecords(): Promise<ImageRecord[]>;
  BakeImage(spec: string, fresh: boolean): Promise<Task>;
  FetchImage(spec: string): Promise<Task>;
  SetDefaultImage(spec: string): Promise<Task>;
  RemoveImage(spec: string, version: number, base: boolean, confirmed: boolean): Promise<Task>;
  PruneImages(confirmed: boolean): Promise<Task>;
  CreateDefaults(): Promise<CreateDefaults>;
  PickFolder(): Promise<string>;
  QEMUBuilds(): Promise<QEMUBuild[]>;
  QEMUPinned(): Promise<QEMUPinned[]>;
  QEMULeftovers(): Promise<QEMULeftover[]>;
  InstallQEMUBuild(tag: string): Promise<Task>;
  CleanQEMU(confirmed: boolean): Promise<Task>;
  PickQEMUArchive(): Promise<string>;
  CheckQEMUAgain(): Promise<void>;
  Snapshot(vm: string): Promise<Snapshot>;
  Disk(vm: string): Promise<Disk>;
  Ports(vm: string): Promise<PortMap[]>;
  Mounts(vm: string): Promise<Mount[]>;
  RouteRules(): Promise<RouteRule[]>;
  RouteGroups(): Promise<RouteGroup[]>;
  ExitGroups(): Promise<ExitGroup[]>;
  PickMihomoFile(): Promise<string>;
  // name is the file name the dialog suggests; "" when cancelled
  PickSaveFile(name: string): Promise<string>;
  // the release the CLI's last update check found, when newer, or ""
  Upgrade(): Promise<string>;

  StartDaemon(): Promise<Task>;
  StopDaemon(confirmed: boolean): Promise<Task>;
  StartVM(name: string): Promise<Task>;
  RestartVM(name: string): Promise<Task>;
  CreateTemplate(name: string): Promise<CreateRequest>;
  StopVM(name: string): Promise<Task>;
  DeleteVM(name: string, confirmed: boolean): Promise<Task>;
  RunApp(name: string, target: string, start: boolean): Promise<Task>;
  RunCatalogApp(name: string, id: string, start: boolean): Promise<Task>;
  OpenFiles(name: string, start: boolean): Promise<Task>;
  ConfigureApps(name: string, config: AppConfig): Promise<Task>;
  InstallApps(name: string, ids: string[]): Promise<Task>;
  SetDefaultVM(name: string): Promise<Task>;
  ClearDefaultVM(): Promise<Task>;
  ResizeVM(name: string, resources: Resources, restart: boolean): Promise<Task>;
  SetVMExit(name: string, via: string, confirmed: boolean): Promise<Task>;
  // build is a pvm-qemu tag, official, or default
  SetVMQEMU(name: string, build: string, restart: boolean): Promise<Task>;
  SetDefaultExit(via: string): Promise<Task>;
  CreateVM(request: CreateRequest): Promise<Task>;
  CreateJobs(): Promise<CreateJob[]>;
  WatchCreateVM(name: string): Promise<Task>;
  ResumeCreateVM(name: string): Promise<Task>;
  CancelCreateVM(name: string, deleteVM: boolean): Promise<Task>;
  AddExit(request: AddExitRequest): Promise<Task>;
  AddWarpExit(name: string): Promise<Task>;
  TestExit(name: string, speed: boolean): Promise<Task>;
  TestExitWith(name: string, request: ExitTestRequest): Promise<Task>;
  SetExitTransport(name: string, transport: string): Promise<Task>;
  // moveTo is where the default route, VMs and rules using it go first
  RemoveExit(name: string, moveTo: string, confirmed: boolean): Promise<Task>;
  DeployExit(name: string, ssh: string, transport: string): Promise<Task>;
  RunWorkspaceApp(id: string, target: string, start: boolean): Promise<Task>;
  OpenWorkspaceFiles(id: string, start: boolean): Promise<Task>;
  SyncWorkspace(id: string, direction: "push" | "pull"): Promise<Task>;
  CloneWorkspace(id: string, dest: string): Promise<Task>;
  CreateWorkspace(request: CreateWorkspaceRequest): Promise<Task>;
  RemoveWorkspace(id: string, confirmed: boolean): Promise<Task>;
  SetDaemonAtLogin(on: boolean): Promise<Task>;
  SetVMAutostart(name: string, on: boolean): Promise<Task>;
  SetPower(mode: string): Promise<Task>;
  SetHostGPU(mode: string): Promise<Task>;
  EnableVirgl(name: string): Promise<Task>;
  DisableVirgl(name: string): Promise<Task>;
  InstallQEMU(): Promise<Task>;
  InstallQEMUVia(tag: string, via: string): Promise<Task>;
  InstallQEMUFromFile(path: string): Promise<Task>;
  UseOfficialQEMU(): Promise<Task>;
  UseQEMU(id: string): Promise<Task>;
  RemoveQEMU(id: string, confirmed: boolean): Promise<Task>;
  SaveSnapshot(vm: string, confirmed: boolean): Promise<Task>;
  RemoveSnapshot(vm: string, confirmed: boolean): Promise<Task>;
  MapPort(vm: string, hostPort: number, guestPort: number, udp: boolean): Promise<Task>;
  UnmapPort(hostPort: number, udp: boolean): Promise<Task>;
  AddMount(vm: string, host: string, guest: string, readOnly: boolean): Promise<Task>;
  RemoveMount(vm: string, guest: string): Promise<Task>;
  // removes all deprecated legacy global rules at once
  ClearLegacyRouteRules(confirmed: boolean): Promise<Task>;
  CreateRouteGroup(name: string): Promise<Task>;
  SaveRouteGroup(name: string, was: RouteRule[], want: RouteRule[]): Promise<Task>;
  RemoveRouteGroup(name: string, moveTo: string, confirmed: boolean): Promise<Task>;
  SetExitGroup(name: string, members: string[]): Promise<Task>;
  RemoveExitGroup(name: string, moveTo: string, confirmed: boolean): Promise<Task>;
  ExplainRoute(vm: string, target: string): Promise<Task>;
  SetExitOptions(name: string, options: ExitOptions): Promise<Task>;
  ExportClientConfig(name: string, path: string): Promise<Task>;
  ImportMihomoExit(name: string, path: string, node: string): Promise<Task>;
  ImportMihomoSubscription(name: string, link: string, node: string): Promise<Task>;
  // the nodes a source holds, before an exit is added from it
  ReadMihomoNodes(source: MihomoSource): Promise<string[]>;
  // the nodes of a mihomo exit
  MihomoNodes(name: string): Promise<string[]>;
  // the last test of each node: reachability, latency and bandwidth
  MihomoNodeHealth(name: string): Promise<MihomoHealth>;
  // the invite, pvmx1:..., made on the VPS over ssh; ssh is needed once
  CreateExitInvite(name: string, client: string, ssh: string): Promise<string>;
  UpdateMihomoExit(name: string): Promise<Task>;
  // chain runs from the first relay to the exit node
  SetMihomoChain(name: string, chain: string[]): Promise<Task>;
  SetMihomoUpdateEvery(name: string, every: string): Promise<Task>;
  Doctor(): Promise<Task>;
  CheckVM(vm: string): Promise<Task>;
  AuditVM(vm: string): Promise<Task>;
  ExportDiag(path: string, offline: boolean): Promise<Task>;
  CheckForUpgrade(): Promise<Task>;
  DesktopUpgrade(): Promise<DesktopUpgradeInfo>;
  UpgradeCLI(): Promise<Task>;
  DownloadDesktopUpgrade(): Promise<Task>;
  ApplyDesktopUpgrade(): Promise<void>;
  UninstallApp(vm: string, id: string, start: boolean, confirmed: boolean): Promise<Task>;
  AppSources(): Promise<AppSource[]>;
  AddAppSource(name: string, indexURL: string, publicKey: string): Promise<Task>;
  RemoveAppSource(name: string, confirmed: boolean): Promise<Task>;
  SyncAppSources(name: string): Promise<Task>;
  SyncAppSourcesVia(name: string, via: string): Promise<Task>;
  AppPlugins(): Promise<AppPlugin[]>;
  PickPluginPackage(): Promise<string>;
  InstallAppPlugin(target: string, publicKey: string, allowUnsigned: boolean, override: boolean): Promise<Task>;
  InstallAppPluginVia(target: string, publicKey: string, allowUnsigned: boolean, override: boolean, via: string): Promise<Task>;
  RemoveAppPlugin(id: string, confirmed: boolean): Promise<Task>;
  VMInstalledApps(vm: string): Promise<VMAppStatus[]>;
  UpgradeApps(vm: string, ids: string[], all: boolean, start: boolean): Promise<Task>;
  SetExplorerMenu(on: boolean): Promise<void>;
  PendingWorkspace(): Promise<string>;

  // StopTask lets the running step end and skips the steps after it
  StopTask(id: number): Promise<void>;
  OpenTerminal(name: string): Promise<void>;
  OpenWorkspaceTerminal(id: string): Promise<void>;
  OpenWorkspaceFolder(id: string): Promise<void>;
  OpenDataFolder(): Promise<void>;
  SetAppAtLogin(on: boolean): Promise<void>;
}

interface Runtime {
  EventsOn(name: string, callback: (data: never) => void): () => void;
  WindowIsMinimised(): Promise<boolean>;
  WindowUnminimise(): void;
  WindowShow(): void;
  WindowMinimise(): void;
  WindowToggleMaximise(): void;
  WindowIsMaximised(): Promise<boolean>;
  Quit(): void;
  ClipboardSetText(text: string): Promise<boolean>;
  BrowserOpenURL(url: string): void;
}

declare global {
  interface Window {
    go: { desktop: { App: Backend } };
    runtime: Runtime;
  }
}

// Bridge is all the page needs from its host: the bound methods, the two
// events and two services of the window.
export interface Bridge {
  backend(): Backend;
  onTask(callback: (task: Task) => void): void;
  onTaskOutput(callback: (output: TaskOutput) => void): void;
  windowIsMinimised(): Promise<boolean>;
  // onLaunch hears that a shortcut asked for a program
  onLaunch(callback: () => void): void;
  // onState hears that daemon state changed (from GET /v1/events)
  onState(callback: () => void): void;
  // onWorkspace hears that Windows Explorer invoked --workspace <dir>
  onWorkspace(callback: (dir: string) => void): void;
  // showWindow brings a minimised window back, as when a shortcut needs
  // to ask or failed
  showWindow(): void;
  // the window has no frame: the page draws its buttons
  minimiseWindow(): void;
  toggleMaximised(): void;
  windowIsMaximised(): Promise<boolean>;
  // closeWindow ends the app, after asking if tasks are running
  closeWindow(): void;
  copyText(text: string): Promise<boolean>;
  openURL(url: string): void;
  // planned is set where the commands pvm does not have yet can be tried
  planned?: Planned;
}

// Planned is what the design shows that pvm has no command for yet. The
// browser mock carries it, so the design can be tried; the real app
// shows it greyed out.
export interface Planned {
  SetExitTransport(name: string, transport: string): Promise<Task>;
  UninstallApp(vm: string, id: string): Promise<Task>;
}

let bridge: Bridge = {
  backend: () => window.go.desktop.App,
  onTask: (callback) => void window.runtime.EventsOn("task", callback),
  onTaskOutput: (callback) => void window.runtime.EventsOn("task-output", callback),
  windowIsMinimised: () => window.runtime.WindowIsMinimised(),
  onLaunch: (callback) => void window.runtime.EventsOn("launch", callback),
  onState: (callback) => void window.runtime.EventsOn("state", callback),
  onWorkspace: (callback) => void window.runtime.EventsOn("workspace", callback),
  showWindow: () => {
    window.runtime.WindowUnminimise();
    window.runtime.WindowShow();
  },
  minimiseWindow: () => window.runtime.WindowMinimise(),
  toggleMaximised: () => window.runtime.WindowToggleMaximise(),
  windowIsMaximised: () => window.runtime.WindowIsMaximised(),
  // Quit runs OnBeforeClose, which asks while tasks run
  closeWindow: () => window.runtime.Quit(),
  copyText: (text) => window.runtime.ClipboardSetText(text),
  openURL: (url) => window.runtime.BrowserOpenURL(url),
};

// bound is false where no Wails window carries the page, as under
// `npm run dev` in a browser.
export const bound = (): boolean => "go" in window;

// connect puts another host in place of the Wails bindings: mock.ts.
export function connect(other: Bridge): void {
  bridge = other;
}

export const backend = (): Backend => bridge.backend();
export const planned = (): Planned | undefined => bridge.planned;
export const onLaunch = (callback: () => void): void => bridge.onLaunch(callback);
export const onState = (callback: () => void): void => bridge.onState(callback);
export const onWorkspace = (callback: (dir: string) => void): void => bridge.onWorkspace(callback);
export const showWindow = (): void => bridge.showWindow();
export const minimiseWindow = (): void => bridge.minimiseWindow();
export const toggleMaximised = (): void => bridge.toggleMaximised();
export const windowIsMaximised = (): Promise<boolean> => bridge.windowIsMaximised();
export const closeWindow = (): void => bridge.closeWindow();

export const onTask = (callback: (task: Task) => void): void => bridge.onTask(callback);

export const onTaskOutput = (callback: (output: TaskOutput) => void): void => bridge.onTaskOutput(callback);

export const windowIsMinimised = (): Promise<boolean> => bridge.windowIsMinimised();

export const copyText = (text: string): Promise<boolean> => bridge.copyText(text);

export const openURL = (url: string): void => bridge.openURL(url);

// errorText reads a rejected call: the backend rejects with a string.
export function errorText(e: unknown): string {
  return e instanceof Error ? e.message : String(e);
}

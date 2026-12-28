// One VM's page: its state at a glance and, in tabs, its snapshot, port
// maps, mounts, programs and the settings that need a stop.

import { backend, errorText, type AppConfig, type CatalogApp, type Disk, type Mount, type PortMap, type QEMUBuild, type Snapshot, type Task, type VM, type VMAppStatus } from "./api";
import {
  badge,
  banner,
  button,
  callout,
  checkbox,
  command,
  contextMenu,
  dialog,
  dot,
  field,
  h,
  input,
  loading,
  mono,
  moreButton,
  place,
  select,
  setFieldError,
  since,
  tag,
  type Child,
} from "./dom";
import { t } from "./i18n";
import { icon, type IconName } from "./icons";
import { appIcon, appMenu, entryOf, launch, readIcons, iconsOf, uninstallDialog } from "./apps";
import { originName } from "./plugins";
import { act, actStart, appSettingsVersion, busy, data, memory, nav } from "./store";
import {
  appSettingsForm,
  compatMark,
  configFlags,
  cpuNote,
  deleteDialog,
  exitDialog,
  installDialog,
  openFiles,
  openTerminal,
  perfMark,
  powerMark,
  qemuName,
  recoveryOf,
  readiness,
  recreateDialog,
  resizeDialog,
  saveAppSettings,
  settingRows,
  stageBars,
  startAgain,
  stateKind,
  status,
  strong,
  type AppSettingsForm,
  vmBuild,
  vmMenu,
} from "./vms";

type Tab = "overview" | "snapshot" | "ports" | "mounts" | "apps" | "advanced";
const tabs: { id: Tab }[] = [{ id: "overview" }, { id: "snapshot" }, { id: "ports" }, { id: "mounts" }, { id: "apps" }, { id: "advanced" }];
let tab: Tab = "overview";

// What the tabs read for the VM shown, beyond its row in the VM list.
interface Detail {
  vm: string;
  snapshot?: Snapshot;
  ports?: PortMap[];
  mounts?: Mount[];
  apps?: CatalogApp[];
  // statuses say how each app was installed and whether it can upgrade
  statuses?: VMAppStatus[];
  builds?: QEMUBuild[];
  // disk is read from the guest, so only while the VM runs
  disk?: Disk;
  errors: Partial<Record<"snapshot" | "ports" | "mounts" | "apps" | "statuses" | "builds" | "disk", string>>;
}
let detail: Detail = { vm: "", errors: {} };

async function load(name: string): Promise<void> {
  const d: Detail = { vm: name, errors: {} };
  const read = <T>(key: keyof Detail["errors"], call: () => Promise<T>, put: (v: T) => void): Promise<void> =>
    call().then(put, (e) => void (d.errors[key] = errorText(e)));
  await Promise.all([
    read("snapshot", () => backend().Snapshot(name), (v) => (d.snapshot = v)),
    read("ports", () => backend().Ports(name), (v) => (d.ports = v)),
    read("mounts", () => backend().Mounts(name), (v) => (d.mounts = v)),
    read("apps", () => backend().InstalledApps(name), (v) => (d.apps = v)),
    read("statuses", () => backend().VMInstalledApps(name), (v) => (d.statuses = v)),
    read("builds", () => backend().QEMUBuilds(), (v) => (d.builds = v)),
  ]);
  if (nav.vm === name) {
    detail = d;
    diskRead = "";
    redrawn = "";
    draw();
  }
}

// readDisk reads how full the disk is once the VM runs, and again after
// each start.
let diskRead = "";
function readDisk(vm: VM): void {
  const at = vm.name + " " + vm.state + " " + Math.floor((Date.now() / 1000 - vm.uptime_s) / 10);
  if (vm.state !== "ready" || diskRead.startsWith(vm.name + " ready")) {
    if (vm.state !== "ready") {
      diskRead = "";
    }
    return;
  }
  diskRead = at;
  backend()
    .Disk(vm.name)
    .then(
      (d) => {
        detail.disk = d;
        delete detail.errors.disk;
      },
      (e) => void (detail.errors.disk = errorText(e)),
    )
    .finally(() => {
      if (nav.vm === vm.name) {
        redrawn = "";
        draw();
      }
    });
}

// reload reads the tabs again after an action on the VM.
const reload = (): void => void load(nav.vm);

// run is act for the actions of this page: they re-read what it shows.
function run(keys: string[], call: () => Promise<Task>): void {
  void act(keys, call).then(reload);
}

export function enter(): void {
  if (detail.vm !== nav.vm) {
    detail = { vm: nav.vm, errors: {} };
    tab = "overview";
  }
  // a VM page opened again reads its App settings again: the CLI may
  // have changed them
  if (appSet?.vm === nav.vm) {
    appSet.version = -1;
  }
  if (tabs.some((x) => x.id === nav.tab)) {
    tab = nav.tab as Tab;
  }
  reload();
}

const current = (): VM | undefined => data.vms?.find((vm) => vm.name === nav.vm);

// The way back goes beside the name when the header has room between the
// name and the buttons, else on a line of its own above them. Whether it
// fits depends on the name, its badges and the window, so it is tried.
const beside = new ResizeObserver((seen) => seen.forEach((s) => placeBack(s.target as HTMLElement)));
let besideHead: HTMLElement | null = null;

function placeBack(el: HTMLElement): void {
  el.setAttribute("data-back-beside", "");
  if (el.scrollWidth > el.clientWidth + 1) {
    el.removeAttribute("data-back-beside");
  }
}

function head(vm: VM): HTMLElement {
  const { working, waiting } = status(vm);
  const locked = working && !waiting;
  const k = (a: string) => "vmpage:" + a;
  const starting = vm.state === "starting";
  const el = h(
    "header",
    { class: "page-head page-head--vm" },
    h(
      "button",
      { type: "button", class: "back", "data-key": k("back"), onclick: () => nav.go("vms") },
      icon("arrowLeft"),
      t.nav.vms,
    ),
    h(
      "div",
      { class: "vm-title" },
      h(
        "h1",
        { class: "page-title" },
        h("span", { lang: "en" }, vm.name),
        badge(starting && vm.stage !== "" ? t.vms.startingAt(vm.stage) : t.vms.state[vm.state], stateKind[vm.state], dot(starting)),
        vm.default && badge(t.common.isDefault, "accent"),
      ),
      h("p", { class: "page-sub", lang: "en" }, vm.image, vm.user !== "" && h("span", null, " · " + t.vm.user + " " + vm.user)),
    ),
    h(
      "div",
      { class: "page-actions" },
      vm.state === "stopped"
        ? button(t.vms.start, () => void actStart(vm.name, () => backend().StartVM(vm.name)).then(reload), {
            size: "sm",
            icon: "play",
            disabled: locked,
            key: k("power"),
          })
        : button(t.vms.stop, () => run(["vm:" + vm.name], () => backend().StopVM(vm.name)), { size: "sm", icon: "stop", disabled: locked, key: k("power") }),
      button(
        t.common.terminal,
        () => openTerminal(vm, vm.name, () => t.vms.startTerminal(strong(vm.name)), () => backend().OpenTerminal(vm.name)),
        { size: "sm", icon: "terminal", disabled: locked, key: k("terminal") },
      ),
      button(t.common.files, () => openFiles(vm), { size: "sm", icon: "files", disabled: working, key: k("files") }),
      moreButton(t.common.moreFor(vm.name), vmMenu(vm, "page"), { disabled: locked, key: k("more") }),
    ),
    starting && h("div", { class: "vm-stages" }, stageBars(vm.stage, true)),
  );
  if (besideHead) {
    beside.unobserve(besideHead);
  }
  besideHead = el;
  beside.observe(el);
  return el;
}

// recovery is the notice of a VM that did not finish starting: what the
// daemon said of it, and what fits by its recovery. A VM that runs is
// started again or created again; one that cannot be repaired by a
// start is only created again, and keeps its ordinary Start and Delete.
function recovery(vm: VM): HTMLElement | null {
  const fix = recoveryOf(vm);
  const failed = vm.state === "failed";
  if (fix === "" && !(failed && vm.hint !== "")) {
    return null;
  }
  const { working, waiting } = status(vm);
  const locked = working && !waiting;
  // only a VM to stop and start is said to run
  const words =
    fix === "recreate" ? t.vms.recoverRecreate(strong(vm.name)) : failed && vm.recovery !== "start" ? t.vms.recoverRestart(strong(vm.name)) : t.vms.recoverStart(strong(vm.name));
  return callout(
    failed ? "danger" : "warn",
    failed ? "alert" : "note",
    h(
      "div",
      { class: "note-stack" },
      failed && vm.hint !== "" && h("p", { lang: "en" }, vm.hint),
      fix !== "" && h("p", null, ...words),
      fix !== "" &&
        h(
          "div",
          { class: "row-gap" },
          fix === "again" &&
            button(t.vms.startAgain, () => void startAgain(vm).then(reload), { kind: "primary", size: "sm", icon: "refresh", disabled: locked, key: "vmpage:again" }),
          button(t.vms.recreate, () => recreateDialog(vm), { kind: fix === "recreate" ? "primary" : undefined, size: "sm", disabled: locked, key: "vmpage:recreate" }),
        ),
    ),
  );
}

function tabList(vm: VM): HTMLElement {
  const buttons = tabs.map(({ id }) =>
    h(
      "button",
      {
        type: "button",
        role: "tab",
        id: "vmtab-" + id,
        "aria-controls": "vm-panel",
        "aria-selected": String(tab === id),
        tabindex: tab === id ? 0 : -1,
        "data-key": "vmtab:" + id,
        onclick: () => {
          tab = id;
          draw();
        },
      },
      t.vm.tabs[id],
    ),
  );
  const el = h("div", { class: "tabs", role: "tablist", "aria-label": vm.name }, ...buttons);
  el.addEventListener("keydown", (e) => {
    const i = tabs.findIndex((x) => x.id === tab);
    const step = e.key === "ArrowRight" ? 1 : e.key === "ArrowLeft" ? -1 : 0;
    if (step !== 0) {
      e.preventDefault();
      tab = tabs[(i + step + tabs.length) % tabs.length].id;
      draw();
      (document.querySelector(`[data-key="vmtab:${tab}"]`) as HTMLElement | null)?.focus();
    }
  });
  return el;
}

const stat = (name: IconName, label: string, ...value: Child[]): HTMLElement =>
  h("div", { class: "stat" }, h("div", { class: "stat-k" }, icon(name, "sm"), label), h("div", { class: "stat-v" }, ...value));

const unit = (text: string): HTMLElement => h("small", null, text);

// size splits a size in MiB into a number and its unit.
function size(mb: number): [string, string] {
  return mb >= 1024 ? [String(Number((mb / 1024).toFixed(1))), "GB"] : [String(mb), "MB"];
}

// exitAddress is where a VM's traffic leaves, as far as the app knows it.
function exitAddress(vm: VM): string {
  if (vm.exit === "direct") {
    return t.vm.hostNetwork;
  }
  if (vm.exit === "noexit") {
    return t.vm.noNetwork;
  }
  const exit = data.exits?.find((e) => e.name === vm.exit);
  return exit && exit.anchor_ip !== "" ? [exit.anchor_ip, exit.anchor].filter(Boolean).join(" · ") : "";
}

// meterFill is the filled part of a meter. The page's security policy
// drops style attributes, so the width is set as a property.
function meterFill(percent: number): HTMLElement {
  const fill = h("i");
  fill.style.width = Math.min(100, Math.max(0, percent)) + "%";
  return fill;
}

function overview(vm: VM): Child[] {
  const exit = data.exits?.find((e) => e.name === vm.exit);
  const running = vm.state === "ready";
  const disk = running ? detail.disk : undefined;
  const used = disk ? Math.round((disk.used_mb / Math.max(1, disk.total_mb)) * 100) : 0;
  const [mem, memUnit] = size(vm.mem_mb);
  const address = exitAddress(vm);
  const tz = vm.tz || exit?.tz || exit?.tz_auto || "";
  const locale = vm.locale || exit?.locale || "";
  const { now: build, next } = vmBuild(vm);
  return [
    h(
      "div",
      { class: "stat-grid" },
      stat("power", t.vm.state, t.vms.state[vm.state]),
      stat("clock", t.vm.uptime, running && vm.uptime_s > 0 ? since(Date.now() - vm.uptime_s * 1000, (sec) => t.common.uptime(sec)) : "-"),
      stat("cpu", t.vm.cpuMemory, String(vm.cpus), unit("CPU"), " · ", mem, unit(memUnit)),
      h(
        "div",
        { class: "stat" },
        h("div", { class: "stat-k" }, icon("drive", "sm"), t.vm.disk),
        h("div", { class: "stat-v" }, disk ? size(disk.used_mb)[0] : "-", unit("/ " + vm.disk_gb + " GB")),
        disk &&
          h(
            "div",
            { class: "meter", role: "meter", "aria-label": t.vm.diskUsed, "aria-valuenow": used, "aria-valuemin": 0, "aria-valuemax": 100, "data-level": used >= 90 ? "high" : undefined },
            meterFill(used),
          ),
        running && detail.errors.disk && h("p", { class: "hint", lang: "en", "data-tip": detail.errors.disk }, t.vm.diskUnread),
      ),
    ),
    h(
      "section",
      { class: "panel" },
      h(
        "dl",
        { class: "kv kv--wide" },
        h("dt", null, t.vm.exit),
        h(
          "dd",
          null,
          h("span", { lang: vm.exit === "direct" || vm.exit === "noexit" ? undefined : "en" }, t.common.exitName(vm.exit)),
          !vm.exit_own && badge(t.vm.followsDefault),
          button(t.vm.change, () => exitDialog(vm), { size: "sm", kind: "ghost", key: "vmpage:exit" }),
        ),
        address !== "" && h("dt", null, t.vm.exitIP),
        address !== "" && h("dd", { lang: "en" }, address),
        vm.ip !== "" && h("dt", null, t.vm.vmIP),
        vm.ip !== "" && h("dd", null, h("code", null, vm.ip)),
        vm.power !== "" && h("dt", null, t.vm.powerTitle),
        vm.power !== "" && h("dd", null, powerMark(vm) ?? t.vm.powerFull, " ", h("span", { class: "hint" }, t.vms.powerWhy[vm.power_reason as keyof typeof t.vms.powerWhy] ?? "")),
        h("dt", null, t.vm.tzLocale),
        h("dd", { lang: "en" }, [tz, locale].filter(Boolean).join(" · ") || "-"),
        h("dt", { lang: "en" }, "QEMU"),
        h(
          "dd",
          null,
          h("span", { lang: "en" }, build || "-"),
          badge(vm.qemu === "" ? t.vm.followsBuild : t.vm.pinned),
          vm.qemu_missing && badge(t.vms.qemuMissing, "danger"),
          data.state?.accel === "whpx" && (vm.perfvm ? perfMark() : compatMark()),
          next !== "" && h("span", { class: "hint--warn" }, t.vm.nextBuild(next)),
          h("button", { type: "button", class: "linkbtn", "data-key": "vmpage:to-adv", onclick: () => ((tab = "advanced"), draw()) }, t.vm.changeUnder),
        ),
      ),
    ),
  ];
}

function snapshotTab(vm: VM): Child[] {
  const s = detail.snapshot;
  // QEMU cannot migrate a WHPX VM, so `pvm snapshot create` refuses there
  const whpx = data.state?.accel === "whpx";
  const working = busy.has("vm:" + vm.name);
  const save = (): void =>
    void dialog({
      title: [t.vm.saveTitle(vm.name)],
      content: [h("p", null, t.vm.saveText), s?.exists && callout("warn", "note", t.vm.saveReplaces)],
      submit: t.vm.saveSubmit,
      submitIcon: "camera",
      narrow: true,
      onSubmit: () => run(["vm:" + vm.name], () => backend().SaveSnapshot(vm.name, true)),
    });
  const remove = (): void =>
    void dialog({
      title: [t.vm.removeSnapTitle(vm.name)],
      content: [h("p", null, t.vm.removeSnapText)],
      submit: t.vm.removeSnap,
      submitIcon: "trash",
      danger: true,
      narrow: true,
      onSubmit: () => run(["vm:" + vm.name], () => backend().RemoveSnapshot(vm.name, true)),
    });
  return [
    h(
      "div",
      { class: "block-head" },
      h("p", { class: "hint" }, t.vm.snapText),
      button(t.vm.saveSnap, save, { kind: "primary", size: "sm", icon: "camera", disabled: working || vm.state !== "ready" || whpx, key: "vmpage:snap" }),
    ),
    whpx && callout("info", "note", t.vm.snapWHPX),
    !whpx && vm.state !== "ready" && h("p", { class: "hint" }, t.vm.snapNeedsRunning),
    detail.errors.snapshot && banner(t.vm.readError, detail.errors.snapshot),
    !s && !detail.errors.snapshot && loading(),
    s &&
      (s.exists
        ? h(
            "div",
            { class: "list" },
            h(
              "div",
              { class: "li" },
              icon("camera"),
              h(
                "div",
                { class: "grow" },
                h("div", { class: "li-name" }, t.vm.snapName, badge(s.consumed ? t.vm.snapUsed : t.vm.snapReady, s.consumed ? "" : "ok")),
                h("div", { class: "li-sub" }, t.vm.snapMeta(new Date(s.created_at).toLocaleString(), t.vms.cpus(s.cpus), memory(s.mem_mb), s.build)),
                s.build !== "" && vm.qemu !== "" && s.build !== vm.qemu && h("div", { class: "li-sub li-sub--warn" }, t.vm.snapOtherBuild(s.build)),
              ),
              button(t.vm.removeSnap, remove, { size: "sm", kind: "ghost", icon: "trash", disabled: working, key: "vmpage:snaprm" }),
            ),
          )
        : h("div", { class: "empty-inline" }, icon("camera", "lg"), h("p", null, t.vm.snapEmpty))),
  ];
}

// The add form keeps what is typed across redraws.
const hostPort = input({ class: "input input--mono", inputmode: "numeric", placeholder: "8080", id: "vm-port-host", "data-key": "vmpage:port-host" });
const guestPort = input({ class: "input input--mono", inputmode: "numeric", placeholder: "80", id: "vm-port-guest", "data-key": "vmpage:port-guest" });
const udp = checkbox(["UDP"], false, { "data-key": "vmpage:port-udp" });

function portNumber(el: HTMLInputElement): number | null {
  const n = Number(el.value.trim());
  if (!/^\d+$/.test(el.value.trim()) || n < 1 || n > 65535) {
    setFieldError(el, t.vm.portRange);
    return null;
  }
  setFieldError(el, "");
  return n;
}

function portsTab(vm: VM): Child[] {
  const working = busy.has("vm:" + vm.name);
  const add = (): void => {
    const hp = portNumber(hostPort);
    const gp = portNumber(guestPort);
    if (hp === null || gp === null) {
      return;
    }
    const isUdp = udp.box.checked;
    run(["vm:" + vm.name], () => backend().MapPort(vm.name, hp, gp, isUdp));
    hostPort.value = guestPort.value = "";
  };
  const ports = detail.ports;
  return [
    h("p", { class: "hint" }, t.vm.portsText, " ", mono("pvm map " + vm.name + " 8080:80")),
    detail.errors.ports && banner(t.vm.readError, detail.errors.ports),
    !ports && !detail.errors.ports && loading(),
    ports &&
      (ports.length > 0
        ? h(
            "div",
            { class: "list" },
            ...ports.map((p) =>
              h(
                "div",
                { class: "li" },
                icon("ports"),
                h(
                  "div",
                  { class: "grow" },
                  h("div", { class: "li-name" }, mono("127.0.0.1:" + p.host_port), " → ", mono(vm.name + ":" + p.guest_port)),
                  h("div", { class: "li-sub" }, p.proto.toUpperCase()),
                ),
                button(t.vm.remove, () => run(["vm:" + vm.name], () => backend().UnmapPort(p.host_port, p.proto === "udp")), {
                  size: "sm",
                  kind: "ghost",
                  disabled: working,
                  label: t.vm.removePort(p.host_port),
                  key: "vmpage:unmap:" + p.host_port + p.proto,
                }),
              ),
            ),
          )
        : h("p", { class: "hint" }, t.vm.noPorts)),
    h(
      "section",
      { class: "panel panel--pad" },
      h("h3", { class: "block-title" }, t.vm.addPort),
      h(
        "div",
        { class: "inline-form" },
        field(t.vm.hostPort, hostPort),
        h("span", { class: "inline-arrow", "aria-hidden": "true" }, "→"),
        field(t.vm.guestPort, guestPort),
        udp.el,
        button(t.vm.add, add, { kind: "primary", disabled: working, key: "vmpage:map" }),
      ),
    ),
  ];
}

function mountDialog(vm: VM): void {
  const host = input({ class: "input input--mono", readonly: true, placeholder: t.vm.noFolder });
  const guest = input({ class: "input input--mono", placeholder: "/mnt/work", value: "/mnt/work" });
  const ro = checkbox([t.vm.readOnly], false);
  dialog({
    title: [t.vm.mountTitle(vm.name)],
    text: [t.vm.mountText],
    content: [
      field(
        t.vm.hostFolder,
        h(
          "div",
          { class: "input-row" },
          host,
          button(t.vm.choose, () => void backend().PickFolder().then((p) => p !== "" && (host.value = p)), { size: "sm" }),
        ),
      ),
      field(t.vm.guestPath, guest),
      ro.el,
    ],
    submit: t.vm.mount,
    submitIcon: "folder",
    validate: () => {
      if (host.value === "") {
        setFieldError(host, t.vm.noFolder);
        return false;
      }
      if (!guest.value.startsWith("/")) {
        setFieldError(guest, t.vm.absolute);
        return false;
      }
      return true;
    },
    onSubmit: () => run(["vm:" + vm.name], () => backend().AddMount(vm.name, host.value, guest.value.trim(), ro.box.checked)),
  });
}

function mountsTab(vm: VM): Child[] {
  const working = busy.has("vm:" + vm.name);
  const mounts = detail.mounts;
  const spaces = (data.workspaces ?? []).filter((w) => w.vm === vm.name);
  // `pvm mount` needs virtio-9p, which no QEMU for Windows has
  const running = vmBuild(vm).now;
  const build = data.qemuBuilds?.find((b) => b.id === running);
  const no9p = build !== undefined && !build.virtio_9p;
  return [
    h("div", { class: "block-head" }, h("p", { class: "hint" }, t.vm.mountsText), button(t.vm.mountFolder, () => mountDialog(vm), { size: "sm", icon: "plus", disabled: working || no9p, key: "vmpage:mount" })),
    no9p && callout("info", "note", t.vm.no9p),
    detail.errors.mounts && banner(t.vm.readError, detail.errors.mounts),
    !mounts && !detail.errors.mounts && loading(),
    mounts &&
      (mounts.length > 0
        ? h(
            "div",
            { class: "list" },
            ...mounts.map((m) =>
              h(
                "div",
                { class: "li" },
                icon("link"),
                h(
                  "div",
                  { class: "grow" },
                  h("div", { class: "li-name" }, mono(m.host), " → ", mono(m.guest)),
                  h("div", { class: "li-sub" }, m.read_only ? t.vm.readOnly : t.vm.readWrite),
                ),
                button(t.vm.unmount, () => run(["vm:" + vm.name], () => backend().RemoveMount(vm.name, m.guest)), {
                  size: "sm",
                  kind: "ghost",
                  disabled: working,
                  label: t.vm.unmountNamed(m.guest),
                  key: "vmpage:unmount:" + m.guest,
                }),
              ),
            ),
          )
        : h("p", { class: "hint" }, t.vm.noMounts)),
    h("h3", { class: "block-title" }, t.vm.workspaces),
    spaces.length > 0
      ? h(
          "div",
          { class: "list" },
          ...spaces.map((w) =>
            h(
              "div",
              { class: "li" },
              icon("folder"),
              h("div", { class: "grow" }, h("div", { class: "li-name", lang: "en" }, w.id, " ", badge(w.mode, "outline")), h("div", { class: "li-sub" }, mono(w.host_path), " → ", mono(w.guest_path))),
            ),
          ),
          h("div", { class: "li li--foot" }, button(t.vm.toWorkspaces, () => nav.go("workspaces"), { size: "sm", kind: "ghost", key: "vmpage:ws" })),
        )
      : h("p", { class: "hint" }, t.vm.noWorkspaces),
  ];
}

// The App settings of the VM shown, kept across redraws so that what the
// user changes stays until it is saved.
interface AppSet {
  vm: string;
  form: AppSettingsForm;
  box: HTMLElement;
  fields: HTMLElement;
  preview: HTMLElement;
  save: HTMLButtonElement;
  loaded: boolean;
  lang: string;
  // version is appSettingsVersion when the form was read
  version: number;
  // config is what was read
  config: AppConfig | null;
}
let appSet: AppSet | null = null;

function loadAppSet(s: AppSet): void {
  s.version = appSettingsVersion(s.vm);
  backend()
    .AppSettings(s.vm)
    .then(
      (config) => {
        s.form.load(config);
        s.config = config;
        s.loaded = true;
        s.fields.replaceChildren(settingRows(s.form, "vmset"));
        syncAppSet(s);
      },
      (e) => s.fields.replaceChildren(banner(t.vms.settingsError, errorText(e))),
    );
}

function syncAppSet(s: AppSet): void {
  const flags = s.loaded ? configFlags(s.form.change()) : [];
  s.save.disabled = !s.loaded || (flags.length === 0 && !s.form.render.bad()) || busy.has("vm:" + s.vm);
  s.preview.replaceChildren(...(flags.length > 0 ? [command("pvm app config " + s.vm + " " + flags.join(" "))] : []));
}

function appSettings(vm: VM): HTMLElement {
  if (appSet?.vm !== vm.name) {
    const form = appSettingsForm("vmset", { live: true, vm: vm.name });
    const fields = h("div", { class: "slot" }, loading());
    const preview = h("div", { class: "slot" });
    const s: AppSet = {
      vm: vm.name,
      form,
      fields,
      preview,
      loaded: false,
      version: 0,
      config: null,
      lang: t.vm.tabs.overview,
      save: button(
        t.vm.saveSettings,
        () => {
          const bad = form.render.bad();
          setFieldError(form.render.num, bad ? t.appConfig.renderCpusRange(vm.cpus) : "");
          if (!bad) {
            void saveAppSettings(vm.name, s.config, form.change()).then(() => loadAppSet(s));
          }
        },
        { kind: "primary", key: "vmpage:appset-save" },
      ),
      box: h("div"),
    };
    s.box.replaceChildren(fields, preview, h("div", { class: "row-gap" }, s.save, h("span", { class: "hint" }, t.vm.settingsHint)));
    s.box.addEventListener("input", () => syncAppSet(s));
    appSet = s;
    loadAppSet(s);
  }
  // saved elsewhere (the VM list's dialog), or the page was opened again:
  // read them again, unless the user is changing them here
  if (appSet.loaded && appSet.version !== appSettingsVersion(vm.name) && appSet.form.changes() === 0) {
    loadAppSet(appSet);
  }
  // the renderer slider ends at the VM's vCPUs, which a resize changes
  appSet.form.render.setMost(vm.cpus);
  if (appSet.lang !== t.vm.tabs.overview) {
    appSet.lang = t.vm.tabs.overview;
    appSet.form.label();
  }
  syncAppSet(appSet);
  return appSet.box;
}

// upgrade upgrades ids in vm, or all its apps. A stopped VM starts first
// once the user agrees; one that starts is waited for.
function upgrade(vm: VM, ids: string[], all: boolean, name: string): void {
  const go = (start: boolean): void =>
    void (start ? actStart(vm.name, () => backend().UpgradeApps(vm.name, ids, all, true)) : act(["vm:" + vm.name], () => backend().UpgradeApps(vm.name, ids, all, false))).then(reload);
  const need = readiness(vm);
  if (need !== "start") {
    go(need === "wait");
    return;
  }
  dialog({
    title: t.vms.startTitle(mono(vm.name)),
    content: [h("p", null, ...(all ? t.vm.upgradeStartAll(strong(vm.name)) : t.vm.upgradeStart(strong(vm.name), name))), h("p", { class: "hint" }, t.vm.upgradeStartNote)],
    submit: t.vm.upgradeStartSubmit,
    submitIcon: "play",
    narrow: true,
    onSubmit: () => go(true),
  });
}

function appsTab(vm: VM): Child[] {
  const apps = detail.apps;
  const working = busy.has("vm:" + vm.name);
  // graphical programs first, as the Apps page shows only those
  const list = (apps ?? []).map((app) => ({ app, entry: entryOf(vm.name, app) })).sort((a, b) => Number(b.app.window) - Number(a.app.window));
  readIcons(list.map((x) => x.entry));
  const statusOf = (id: string): VMAppStatus | undefined => detail.statuses?.find((s) => s.id === id);
  const upgradable = list.some(({ app }) => statusOf(app.id)?.can_upgrade);
  return [
    h(
      "div",
      { class: "block-head" },
      h("h2", { class: "h2" }, t.vm.installed),
      h(
        "div",
        { class: "row-gap" },
        upgradable &&
          button(t.vm.upgradeAll, () => upgrade(vm, [], true, ""), { size: "sm", icon: "refresh", disabled: working, label: t.vm.upgradeAllOf(vm.name), key: "vmpage:upgrade-all" }),
        button(t.vms.install, () => installDialog(vm), { size: "sm", icon: "download", disabled: vm.state !== "ready", key: "vmpage:install" }),
      ),
    ),
    detail.errors.apps && banner(t.vm.readError, detail.errors.apps),
    !apps && !detail.errors.apps && loading(),
    apps &&
      (list.length > 0
        ? h(
            "div",
            { class: "list" },
            ...list.map(({ app, entry }) => {
              const st = statusOf(app.id);
              const versions = st ? t.vm.versions(st.app_version, st.plugin_version) : "";
              const el = h(
                "div",
                { class: "li" },
                appIcon(entry, "sm"),
                h(
                  "div",
                  { class: "grow" },
                  h("div", { class: "li-name" }, h("span", { lang: "en" }, app.name), st && st.origin !== "" && tag(originName(st.origin))),
                  h("div", { class: "li-sub" }, app.window ? t.vm.graphical : t.vm.commandLine, versions !== "" && " · " + versions),
                  st?.needs_migration && h("div", { class: "li-sub li-sub--warn" }, icon("warning", "sm"), " ", t.vm.migrate(app.name)),
                ),
                h(
                  "div",
                  { class: "row-gap" },
                  st?.can_upgrade &&
                    button(t.vm.upgrade, () => upgrade(vm, [app.id], false, app.name), {
                      size: "sm",
                      kind: st.needs_migration ? "primary" : undefined,
                      disabled: working,
                      label: t.vm.upgradeOf(app.name),
                      key: "vmpage:upgrade:" + app.id,
                    }),
                  app.window && button(t.vm.open, () => launch(entry), { size: "sm", disabled: working, key: "vmpage:open:" + app.id }),
                  app.window && moreButton(t.common.moreFor(app.name), appMenu(entry, "vm"), { key: "vmpage:app-more:" + app.id }),
                  !app.window &&
                    button(
                      t.vm.openInTerminal,
                      () => openTerminal(vm, vm.name, () => t.vms.startTerminal(strong(vm.name)), () => backend().OpenTerminal(vm.name)),
                      { size: "sm", disabled: working, key: "vmpage:term:" + app.id },
                    ),
                  !app.window &&
                    moreButton(t.common.moreFor(app.name), [{ label: t.apps.uninstallFrom(vm.name), icon: "trash", action: () => uninstallDialog(entry, reload), danger: true }], {
                      disabled: working,
                      key: "vmpage:app-more:" + app.id,
                    }),
                ),
              );
              if (app.window) {
                el.addEventListener("contextmenu", (e) => contextMenu(e, t.common.moreFor(app.name), appMenu(entry, "vm")));
              }
              return el;
            }),
          )
        : h("p", { class: "hint" }, t.vm.noneInstalled)),
    h("section", { class: "section section--gap" }, h("h2", { class: "h2" }, t.vm.appSettings), appSettings(vm)),
  ];
}

function qemuOptions(vm: VM): { value: string; label: string }[] {
  const builds = detail.builds ?? [];
  const def = builds.find((b) => b.default);
  const options = [{ value: "default", label: t.vm.qemuFollow(def ? def.id : (data.state?.qemu.default ?? "")) }, ...builds.map((b) => ({ value: b.id, label: qemuName(b) }))];
  // a pin to a build that is gone still shows, so the page says so
  if (vm.qemu !== "" && !builds.some((b) => b.id === vm.qemu)) {
    options.push({ value: vm.qemu, label: t.vm.notInstalled(vm.qemu) });
  }
  return options;
}

function advancedTab(vm: VM): Child[] {
  const { waiting } = status(vm);
  const working = busy.has("vm:" + vm.name);
  // a failed VM still runs: only a stop frees its build
  const stopped = vm.state === "stopped";
  const row = (title: Child, hint: Child[], control: Child): HTMLElement =>
    h("div", { class: "setting" }, h("div", { class: "setting-main" }, h("span", { class: "setting-title" }, title), ...hint.map((x) => x && h("p", { class: "hint" }, x))), control);
  const now = vm.qemu === "" ? "default" : vm.qemu;
  const chosen = (value: string) => (detail.builds ?? []).find((b) => (value === "default" ? b.default : b.id === value));
  const build = select(qemuOptions(vm), now, { "aria-label": t.vm.qemuTitle, "data-key": "vmpage:qemu", disabled: !stopped || working || !detail.builds });
  const [cpuMark, cpuText] = cpuNote(chosen(now));
  build.addEventListener("change", () => run(["vm:" + vm.name], () => backend().SetVMQEMU(vm.name, build.value, false)));
  return [
    h(
      "section",
      { class: "panel" },
      row(t.vm.qemuTitle, [t.vm.qemuHint, !stopped && h("span", { class: "hint--warn" }, t.vm.stopFirst(vm.name)), detail.errors.builds && h("span", { lang: "en" }, detail.errors.builds)], build),
      data.state?.accel === "whpx" && row(t.vms.cpuTitle, [cpuText], cpuMark),
      (vm.virgl || vm.virgl_next || vm.virgl_off_next || (detail.builds ?? []).some((b) => b.virgl)) &&
        row(
          t.vm.virglTitle,
          [
            vm.virgl_off_next
              ? t.vm.virglOffNextHint
              : vm.virgl_next
                ? t.vm.virglOnNextHint
                : vm.virgl
                  ? t.vm.virglOnHint
                  : vm.virgl_ok
                    ? t.vm.virglOffHint
                    : t.vm.virglUnavailableHint,
          ],
          virglSwitch(vm, working),
        ),
      row(
        t.vm.defaultTitle,
        [t.vm.defaultHint],
        vm.default
          ? h(
              "div",
              { class: "row-gap" },
              badge(t.vm.isDefault, "accent"),
              button(t.vm.clearDefault, () => run(["vm:" + vm.name], () => backend().ClearDefaultVM()), { size: "sm", kind: "ghost", disabled: working, key: "vmpage:undefault" }),
            )
          : button(t.vms.setDefault, () => run(["vm:" + vm.name], () => backend().SetDefaultVM(vm.name)), { size: "sm", disabled: working, key: "vmpage:default" }),
      ),
      row(
        t.vm.autostartTitle,
        [
          t.vm.autostartHint,
          vm.autostart && data.settings && !data.settings.daemon_at_login && h("span", { class: "hint--warn" }, t.vm.autostartNoDaemon),
          vm.autostart && data.settings?.daemon_at_login_old && h("span", { class: "hint--warn" }, t.vm.autostartOldTask),
        ],
        autostartSwitch(vm, working),
      ),
      row(t.vm.resourcesTitle, [t.vms.specs(vm.cpus, memory(vm.mem_mb), vm.disk_gb)], button(t.vm.resizeButton, () => resizeDialog(vm), { size: "sm", disabled: waiting, key: "vmpage:resize" })),
      row(
        h("span", { class: "danger-text" }, t.vm.deleteTitle),
        [t.vm.deleteHint],
        button(t.vms.remove(vm.name), () => deleteDialog(vm), { size: "sm", kind: "danger-text", disabled: vm.state === "starting" && !waiting, key: "vmpage:delete" }),
      ),
    ),
  ];
}

function virglSwitch(vm: VM, working: boolean): HTMLElement {
  const effective = (vm.virgl && !vm.virgl_off_next) || vm.virgl_next;
  const box = h("input", {
    type: "checkbox",
    class: "switch",
    role: "switch",
    "aria-label": t.vm.virglTitle,
    disabled: working || (!effective && !vm.virgl_ok),
    "data-key": "vmpage:virgl",
    onchange: () => run(["vm:" + vm.name], () => (box.checked ? backend().EnableVirgl(vm.name) : backend().DisableVirgl(vm.name))),
  });
  box.checked = effective;
  return box;
}

function autostartSwitch(vm: VM, working: boolean): HTMLElement {
  const box = h("input", {
    type: "checkbox",
    class: "switch",
    role: "switch",
    "aria-label": t.vm.autostartTitle,
    disabled: working,
    "data-key": "vmpage:autostart",
    onchange: () => run(["vm:" + vm.name], () => backend().SetVMAutostart(vm.name, box.checked)),
  });
  box.checked = vm.autostart;
  return box;
}

const panels: Record<Tab, (vm: VM) => Child[]> = {
  overview,
  snapshot: snapshotTab,
  ports: portsTab,
  mounts: mountsTab,
  apps: appsTab,
  advanced: advancedTab,
};

const page = h("div", { class: "page page--vm" });
const panel = h("div", { class: "page-body", id: "vm-panel", role: "tabpanel" });
let redrawn = "";

function draw(): void {
  const vm = current();
  if (!vm) {
    return;
  }
  readDisk(vm);
  // a redraw keeps the form fields of the ports tab; the uptime counts on
  // by itself
  const signature = JSON.stringify([
    t.vm.tabs.overview,
    { ...vm, uptime_s: vm.uptime_s > 0 },
    tab,
    detail,
    data.exits,
    data.workspaces,
    busy.entries(),
    data.state?.qemu.default_label,
    data.state?.accel,
    iconsOf(vm.name),
  ]);
  if (signature === redrawn && page.isConnected) {
    return;
  }
  redrawn = signature;
  panel.setAttribute("aria-labelledby", "vmtab-" + tab);
  const top = h("div", { class: "vm-top" }, head(vm), tabList(vm));
  panel.replaceChildren(...([recovery(vm), ...panels[tab](vm)].filter(Boolean) as (Node | string)[]));
  // the panel stays in the page, so it keeps where it is scrolled to while
  // the same tab of the same VM is drawn again, as when an action
  // elsewhere starts or ends
  place(page, [top, panel]);
  const at = vm.name + "/" + tab;
  if (panel.dataset.at !== at) {
    panel.dataset.at = at;
    panel.scrollTop = 0;
  }
}

export function render(): HTMLElement {
  const vm = current();
  if (!vm) {
    if (data.vms !== null) {
      // the VM was deleted, here or elsewhere
      redrawn = "";
      return h(
        "div",
        { class: "page" },
        h(
          "div",
          { class: "page-body" },
          h("p", { class: "hint" }, t.vm.gone(nav.vm)),
          button(t.nav.vms, () => nav.go("vms"), { icon: "arrowLeft", key: "vmpage:gone" }),
        ),
      );
    }
    return h("div", { class: "page" }, h("div", { class: "page-body" }, data.errors.vms ? banner(t.vms.readError, data.errors.vms) : loading()));
  }
  draw();
  return page;
}

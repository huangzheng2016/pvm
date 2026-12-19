import { backend, bound, closeWindow, errorText, minimiseWindow, onLaunch, onState, onWorkspace, toggleMaximised, windowIsMaximised, windowIsMinimised } from "./api";
import * as apps from "./apps";
import * as create from "./create";
import * as diag from "./diag";
import * as launches from "./launch";
import { button, callout, clearFocusWanted, command, dialog, dropTip, fadeEdges, focusKey, h, held, iconButton, mono, refocus, spinner, tickClocks } from "./dom";
import * as exits from "./exits";
import { language, onLanguage, t } from "./i18n";
import { icon, type IconName } from "./icons";
import * as images from "./images";
import * as plugins from "./plugins";
import * as prefs from "./prefs";
import * as qemu from "./qemu";
import * as settings from "./settings";
import { applyShell, titlebar } from "./shell";
import { act, busy, changed, data, following, nav, onChange, readVMs, ready, refresh, revision, toastArea } from "./store";
import * as tasks from "./tasks";
import * as vmPage from "./vm";
import * as vms from "./vms";
import * as workspaces from "./workspaces";

// How often the page reads the state unasked. The daemon tells of what
// changes (onState) and tasks report themselves (onTask), so an idle page
// reads seldom. The stages of a VM that starts are not told: while one
// starts, or the daemon is not up yet, the page reads often.
const movingInterval = 2000;
const idleInterval = 15000;
const minimisedInterval = 30000;

interface Screen {
  icon: IconName;
  label(): string;
  render(): HTMLElement;
  enter?(): void;
}

const screens: Record<string, Screen> = {
  apps: { icon: "grid", label: () => t.nav.apps, render: apps.render, enter: apps.enter },
  vms: { icon: "server", label: () => t.nav.vms, render: vms.render, enter: vms.enter },
  create: { icon: "plusCircle", label: () => t.nav.create, render: create.render, enter: create.enter },
  exits: { icon: "globe", label: () => t.nav.exits, render: exits.render, enter: exits.enter },
  workspaces: { icon: "folder", label: () => t.nav.workspaces, render: workspaces.render, enter: workspaces.enter },
  images: { icon: "drive", label: () => t.nav.images, render: images.render, enter: images.enter },
  plugins: { icon: "plug", label: () => t.nav.plugins, render: plugins.render, enter: plugins.enter },
  qemu: { icon: "cpu", label: () => t.nav.qemu, render: qemu.screen },
  diag: { icon: "pulse", label: () => t.nav.diag, render: diag.render, enter: diag.enter },
  settings: { icon: "gear", label: () => t.nav.settings, render: settings.render, enter: settings.enter },
  // one VM's page, reached from the VM list; the list stays marked
  vm: { icon: "server", label: () => t.nav.vms, render: vmPage.render, enter: vmPage.enter },
};
// The two groups of the sidebar, apart by a line.
const groups = [
  ["apps", "vms", "create", "exits", "workspaces"],
  ["images", "plugins", "qemu", "diag", "settings"],
];
const marked = (id: string): string => (id === "vm" ? "vms" : id);

const view = h("main", { class: "view", tabindex: -1 });
const links = groups.flat().map((id) =>
  h(
    "button",
    { type: "button", class: "nav-item", "data-screen": id, "data-tip-rail": true, onclick: () => nav.go(id) },
    icon(screens[id].icon, "lg"),
    h("span", { class: "nav-label" }),
    h("span", { class: "nav-badge", hidden: true }, icon("alert", "sm")),
  ),
);
// The bar that marks the current screen; it slides to the marked link.
const indicator = h("span", { class: "nav-indicator", "aria-hidden": "true" });
const daemonText = h("span", { class: "daemon-text" });
const daemonStatus = h("div", { class: "daemon", role: "status", "data-tip-rail": true }, h("span", { class: "daemon-dot", "aria-hidden": "true" }), daemonText);
const daemonStop = iconButton("power", "", stopDaemonDialog, { small: true, key: "daemon:stop" });
daemonStop.classList.add("daemon-stop");
const version = h("span", { class: "nav-version" });
const collapse = iconButton("sidebar", "", () => setCollapsed(side.dataset.collapsed !== "true"), { small: true });
collapse.classList.add("nav-toggle");
const updateTitle = h("span", { class: "update-title" });
const updateText = h("small");
// update names a newer pvm the CLI's update check found; it leads to About.
const update = h(
  "button",
  { type: "button", class: "update-hint", hidden: true, "data-tip-rail": true, onclick: () => nav.go("settings") },
  icon("sparkle"),
  h("span", { class: "update-words" }, updateTitle, updateText),
);
const side = h(
  "nav",
  { class: "nav" },
  h("div", { class: "nav-top" }, h("span", { class: "nav-mark", "aria-hidden": "true" }, icon("box")), h("span", { class: "nav-name", lang: "en" }, "PVM Desktop"), collapse),
  h(
    "div",
    { class: "nav-list" },
    indicator,
    ...groups.flatMap((ids, i) => [i > 0 && h("div", { class: "nav-sep", role: "separator" }), ...links.filter((l) => ids.includes(l.dataset.screen!))]),
  ),
  h("div", { class: "nav-foot" }, update, h("div", { class: "daemon-row" }, daemonStatus, daemonStop), version),
);

// The top bar over the screens: the app's mark and name while the
// sidebar is collapsed, which then keeps only its button to expand, and
// the task drawer.
const topBrand = h(
  "div",
  { class: "top-brand" },
  h("span", { class: "nav-mark top-mark", "aria-hidden": "true" }, icon("box")),
  h("span", { class: "top-name", lang: "en" }, "PVM Desktop"),
);
const tasksLabel = h("span", { class: "topbar-label" });
const tasksCount = h("span", { class: "count count--idle" }, "0");
const tasksButton = h(
  "button",
  { type: "button", class: "topbar-btn", "aria-expanded": "false", "data-key": "top:tasks", onclick: () => tasks.toggle() },
  icon("list"),
  tasksLabel,
  tasksCount,
);
// The window has no frame: this bar is its title bar. Its empty parts
// move the window (--wails-draggable in style.css); a double click there
// maximises it.
const winMin = iconButton("minus", "", minimiseWindow, { key: "top:min" });
const winMax = iconButton("square", "", toggleMaximised, { key: "top:max" });
const winClose = iconButton("cross", "", closeWindow, { key: "top:close" });
winClose.classList.add("win-close");
const topbar = h(
  "header",
  { class: "topbar" },
  topBrand,
  h("span", { class: "topbar-space" }),
  tasksButton,
  h("div", { class: "win-buttons" }, winMin, winMax, winClose),
);
topbar.addEventListener("dblclick", (e) => {
  // A system title bar (Linux) owns maximising; our bar is below it.
  if (titlebar() === "system") {
    return;
  }
  if (e.target instanceof Element && !e.target.closest("button")) {
    toggleMaximised();
  }
});
let maximised = false;
// labelWindow shows maximise or restore, as the window is
async function labelWindow(): Promise<void> {
  maximised = await windowIsMaximised();
  winMax.replaceChildren(icon(maximised ? "restore" : "square"));
  const label = maximised ? t.top.restore : t.top.maximise;
  winMax.setAttribute("aria-label", label);
  winMax.dataset.tip = label;
}
window.addEventListener("resize", () => void labelWindow());
tasks.onSummary((running, open) => {
  tasksCount.textContent = String(running);
  tasksCount.classList.toggle("count--idle", running === 0);
  tasksButton.setAttribute("aria-expanded", String(open));
  tasksButton.setAttribute("aria-label", t.top.tasks(running));
});

// The sidebar narrows to its icons; a window below 860px does that by
// itself, in style.css.
function setCollapsed(collapsed: boolean): void {
  side.dataset.collapsed = topbar.dataset.collapsed = String(collapsed);
  prefs.save("sidebar", collapsed ? "collapsed" : null);
  labelShell();
}

// labelShell writes the words of the parts that are built once.
function labelShell(): void {
  side.setAttribute("aria-label", t.nav.label);
  for (const link of links) {
    const label = screens[link.dataset.screen!].label();
    link.querySelector(".nav-label")!.textContent = label;
    // the name is hidden in the narrow rail
    link.setAttribute("aria-label", label);
    link.dataset.tip = label;
  }
  const toggle = side.dataset.collapsed === "true" ? t.nav.expand : t.nav.collapse;
  collapse.setAttribute("aria-label", toggle);
  collapse.dataset.tip = toggle;
  daemonStop.setAttribute("aria-label", t.nav.daemonStop);
  daemonStop.dataset.tip = t.nav.daemonStop;
  tasksLabel.textContent = t.top.tasksLabel;
  for (const [button, label] of [
    [winMin, t.top.minimise],
    [winClose, t.top.close],
  ] as const) {
    button.setAttribute("aria-label", label);
    button.dataset.tip = label;
  }
  void labelWindow();
  updateText.textContent = t.nav.updateMore;
}

nav.go = (id, vm, tab) => {
  if (vm !== undefined) {
    nav.vm = vm;
  }
  nav.tab = tab ?? "";
  apps.toggleLauncher(false);
  nav.current = id;
  screens[id].enter?.();
  // the focus does not follow a control of the screen that is left
  clearFocusWanted();
  render(true, true);
  view.querySelector(".page-body")?.scrollTo(0, 0);
  void refresh();
};

let stateFailures = 0;

async function readState(): Promise<void> {
  try {
    data.state = await backend().State();
    data.stateError = "";
    stateFailures = 0;
  } catch (e) {
    stateFailures++;
    if (data.state === null || stateFailures >= 3) {
      data.state = null;
      data.stateError = errorText(e);
    }
  }
  applyShell(data.state);
}

// The state is read again before the button comes back, so it does not
// say "stopped" about a daemon that has just started.
function startDaemon(): void {
  void act(["daemon"], async () => {
    const task = await backend().StartDaemon();
    await readState();
    return task;
  });
}

// The stop is asked about first: the daemon shuts its VMs down as it goes,
// a failed one too, as its QEMU still runs.
function stopDaemonDialog(): void {
  const running = (data.vms ?? []).filter((vm) => vm.state !== "stopped").length;
  dialog({
    title: [t.nav.daemonStopTitle],
    content: [running > 0 && callout("warn", "note", t.nav.daemonStopVMs(running)), h("p", null, t.nav.daemonStopText)],
    submit: t.nav.daemonStop,
    submitIcon: "power",
    danger: true,
    narrow: true,
    onSubmit: () =>
      void act(["daemon", "daemon:stop"], async () => {
        const task = await backend().StopDaemon(true);
        await readState();
        return task;
      }),
  });
}

const art = (name: IconName, kind = ""): HTMLElement =>
  h("div", { class: "state-art" + (kind === "" ? "" : " state-art--" + kind), "aria-hidden": "true" }, icon(name, "xl"));

// setUpNative is true while the WSL2 page shows the QEMU page instead:
// setting up QEMU there moves the app to the native backend.
let setUpNative = false;

// gate is the page shown in place of the screens when they cannot work.
function gate(): HTMLElement {
  const st = data.state;
  if (!st && data.stateError === "") {
    return h(
      "div",
      { class: "state", role: "status" },
      h("div", { class: "loader", "aria-hidden": "true" }, h("i"), h("i"), h("i")),
      h("p", { class: "state-text" }, t.common.loading),
    );
  }
  if (!st) {
    const reason = callout("danger", "alert", h("span", { class: "mono", lang: "en" }, data.stateError));
    reason.classList.add("state-block");
    return h(
      "div",
      { class: "state" },
      art("warning", "danger"),
      h("h1", { class: "state-title" }, t.gate.cannotStart),
      h("p", { class: "state-text" }, t.gate.reason),
      reason,
    );
  }
  if (st.backend !== "native" && setUpNative) {
    return qemu.page(true, () => {
      setUpNative = false;
      render(true);
    });
  }
  if (st.backend === "native" && !st.qemu.ready) {
    return qemu.page(false);
  }
  if (st.backend !== "native") {
    return h(
      "div",
      { class: "state" },
      art("terminal"),
      h("h1", { class: "state-title" }, t.gate.wslTitle),
      h("p", { class: "state-text" }, t.gate.wslText),
      h(
        "div",
        { class: "state-block" },
        h("p", { class: "hint" }, t.gate.wslLead),
        h("div", { class: "cmd-list" }, command("pvm ls"), command("pvm ssh"), command("pvm --help")),
      ),
      button(t.gate.setUpQemu, () => {
        setUpNative = true;
        render(true);
      }, { icon: "cpu", key: "gate:qemu" }),
    );
  }
  const working = busy.has("daemon");
  return h(
    "div",
    { class: "state", role: "status" },
    working ? h("div", { class: "state-art state-art--accent", "aria-hidden": "true" }, spinner()) : art("power"),
    h("h1", { class: "state-title" }, busy.has("daemon:stop") ? t.gate.stoppingTitle : working ? t.gate.startingTitle : st.daemon_stopped ? t.gate.stoppedTitle : t.gate.missingTitle),
    h("p", { class: "state-text" }, ...(st.daemon_stopped ? t.gate.stoppedText(mono("pvm daemon stop")) : [t.gate.missingText])),
    !working && button(t.gate.start, startDaemon, { kind: "primary", size: "lg", icon: "power", key: "daemon:start" }),
  );
}

// navBadges says which screens need the user, and why.
function navBadges(): Record<string, string> {
  const out: Record<string, string> = {};
  const stoppedJobs = (data.createJobs ?? []).some((j) => j.status !== "running");
  if ((data.vms ?? []).some((vm) => vm.state === "failed")) {
    out.vms = t.nav.badgeVMs;
  } else if (stoppedJobs) {
    out.vms = t.nav.badgeJobs;
  }
  if (stoppedJobs) {
    out.create = t.nav.badgeJobs;
  }
  const st = data.state;
  if (st && (st.qemu.problem !== "" || st.qemu.blocked.length > 0)) {
    out.qemu = t.nav.badgeQemu;
  }
  return out;
}

let shown = "";
let waiting = false;

// typing is true while the user is in a field of the view: replacing
// the view then would take the field away under their hands.
function typing(): boolean {
  const at = document.activeElement;
  return at !== null && view.contains(at) && at.matches("input:not([type=checkbox]), select, textarea");
}

// shownUptime is a VM's uptime as far as a screen shows it: whether the
// VM runs, and for how many minutes. Every poll adds two seconds to the
// number itself, which would draw the screen again for nothing.
const shownUptime = (seconds: number): number => (seconds > 0 ? 1 + Math.floor(seconds / 60) : 0);

// render draws the shell and, when what it shows changed, the screen.
// entered is for the screen that has just opened: the control that had
// the focus belongs to the one before.
function render(force = false, entered = false): void {
  const st = data.state;
  const gated = !ready();
  // the bar stays: it holds the window buttons
  side.hidden = topBrand.hidden = tasksButton.hidden = st !== null && st.backend !== "native";
  if (side.hidden) {
    tasks.setOpen(false);
  }
  const badges = navBadges();
  let current: HTMLElement | undefined;
  for (const link of links) {
    const id = link.dataset.screen!;
    link.disabled = gated;
    if (!gated && id === marked(nav.current)) {
      link.setAttribute("aria-current", "page");
      current = link;
    } else {
      link.removeAttribute("aria-current");
    }
    const why = badges[id];
    const badgeEl = link.querySelector<HTMLElement>(".nav-badge")!;
    badgeEl.hidden = !why;
    if (why) {
      badgeEl.setAttribute("aria-label", why);
      badgeEl.setAttribute("role", "img");
    }
  }
  indicator.hidden = gated || !current;
  if (current) {
    indicator.style.setProperty("--y", current.offsetTop + "px");
  }
  update.hidden = !data.upgrade;
  updateTitle.textContent = data.upgrade ? t.nav.update(data.upgrade) : "";
  update.dataset.tip = updateTitle.textContent;
  const daemon = st === null ? "unknown" : ready() ? "running" : "stopped";
  daemonStatus.dataset.state = daemon;
  daemonStatus.dataset.tip = daemonText.textContent = daemon === "running" ? t.nav.daemonUp : daemon === "stopped" ? t.nav.daemonDown : t.nav.daemonUnknown;
  daemonStop.hidden = daemon !== "running";
  daemonStop.setAttribute("aria-disabled", String(busy.has("daemon")));
  version.textContent = st?.app_version ?? "";

  const vms = data.vms?.map((vm) => ({ ...vm, uptime_s: shownUptime(vm.uptime_s) })) ?? null;
  const signature = JSON.stringify([language(), nav.current, nav.vm, { ...data, vms }, busy.entries(), following.entries(), revision()]);
  if (!force && signature === shown) {
    return;
  }
  if (!force && (held.count > 0 || typing())) {
    waiting = true;
    return;
  }
  shown = signature;
  waiting = false;
  const focused = !entered && document.activeElement instanceof HTMLElement && view.contains(document.activeElement) ? document.activeElement.dataset.key : undefined;
  // a screen keeps its page and changes it in place; a gate is drawn anew
  const node = gated ? gate() : screens[nav.current].render();
  if (view.firstElementChild !== node) {
    view.replaceChildren(node);
    // a screen shown again may have been away for a while
    tickClocks();
  }
  apps.redrawLauncher();
  dropTip();
  if (focused !== undefined) {
    focusKey(focused);
  } else {
    refocus();
  }
}

function renderWaiting(): void {
  if (waiting) {
    render();
  }
}

let startTried = false;
let wasReady = false;

// poll reads the state. all reads every list again, as after the daemon
// told of a change; otherwise the VMs are enough.
async function poll(all = false): Promise<void> {
  await readState();
  const st = data.state;
  if (st?.backend === "native" && !st.daemon_healthy && !st.daemon_stopped && !startTried) {
    // once per run of the app: a daemon that keeps dying is the user's to look at
    startTried = true;
    startDaemon();
  }
  if (ready() && (!wasReady || all)) {
    await refresh();
  } else if (ready()) {
    await readVMs();
  }
  wasReady = ready();
  changed();
  handOver();
}

// moving is true while something changes that nothing tells of: a VM
// starts, an action follows one, or the daemon is not up yet.
const moving = (): boolean => !ready() || following.entries().length > 0 || (data.vms ?? []).some((vm) => vm.state === "starting");

// One poll at a time: the next is scheduled when this one has answered.
let timer = 0;
let due = 0;
function schedule(ms: number): void {
  window.clearTimeout(timer);
  due = Date.now() + ms;
  timer = window.setTimeout(() => void loop(), ms);
}
async function loop(): Promise<void> {
  due = Infinity;
  await poll();
  const minimised = await windowIsMinimised().catch(() => false);
  schedule(minimised ? minimisedInterval : moving() ? movingInterval : idleInterval);
}
// hurry brings the next poll near once something starts to move.
function hurry(): void {
  if (moving() && due !== Infinity && due - Date.now() > movingInterval) {
    schedule(movingInterval);
  }
}

// A change the daemon told of is read once, however many come together.
let told = 0;
function onTold(): void {
  if (told === 0) {
    told = window.setTimeout(() => {
      told = 0;
      void poll(true);
    }, 150);
  }
}

// A folder sent by Windows Explorer's "Create PVM workspace" opens the
// Workspaces screen with the form filled in, once the screens can work.
let handOff = "";
function handOver(): void {
  if (handOff !== "" && ready() && data.vms !== null) {
    const dir = handOff;
    handOff = "";
    nav.go("workspaces");
    workspaces.createFor(dir);
  }
}
function takeWorkspace(sent = ""): void {
  // the folder is taken, so that it does not open again with the next window
  void backend()
    .PendingWorkspace()
    .then(
      (dir) => dir || sent,
      () => sent,
    )
    .then((dir) => {
      if (dir !== "") {
        handOff = dir;
        handOver();
      }
    });
}

async function boot(): Promise<void> {
  if (import.meta.env.DEV && !bound()) {
    // `npm run dev` in a browser: no Wails window, so a made-up backend
    (await import("./mock")).install();
    // ?screen=exits or ?screen=vm&vm=dev1 opens that screen
    const ask = new URLSearchParams(location.search);
    const screen = ask.get("screen");
    if (screen) {
      nav.go(screen, ask.get("vm") ?? undefined);
    }
    // ?click=a,b clicks the controls of those data-key values, in turn
    const clicks = (ask.get("click") ?? "").split(",").filter(Boolean);
    clicks.forEach((key, i) => setTimeout(() => document.querySelector<HTMLElement>('[data-key="' + key + '"]')?.click(), 900 + i * 500));
  }
  side.dataset.collapsed = topbar.dataset.collapsed = String(prefs.load("sidebar") === "collapsed");
  labelShell();
  document.getElementById("app")!.append(side, h("div", { class: "app-main" }, topbar, h("div", { class: "app-stage" }, view, apps.launcher, tasks.panel, toastArea)), launches.cardBox);
  fadeEdges();
  onChange(() => {
    render();
    hurry();
  });
  onLanguage(() => {
    labelShell();
    render(true);
  });
  held.onRelease = renderWaiting;
  view.addEventListener("focusout", () => setTimeout(renderWaiting));
  window.addEventListener("focus", () => void refresh());
  tasks.listen();
  launches.listen();
  // a shortcut asks while the app runs, or asked before the page loaded
  onLaunch(() => void apps.takeLaunches());
  void apps.takeLaunches();
  onState(onTold);
  onWorkspace((dir) => takeWorkspace(dir));
  takeWorkspace();
  render();
  void loop();
}

void boot();

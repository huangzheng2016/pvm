// The Apps page and the app menu of the top bar: the graphical programs of
// every VM in one place. A program is a catalog app installed in the VM,
// the VM's file manager, or a command the user opened before. Favorites,
// the recent list and the order are the window's own, kept by prefs.

import { backend, errorText, showWindow, type CatalogApp, type Launch, type Shortcut, type Task, type VM } from "./api";
import { banner, button, checkbox, command, contextMenu, dialog, empty, field, h, input, loading, menuButton, mono, moreButton, redraw, type Child, type MenuItem } from "./dom";
import { t } from "./i18n";
import { icon, iconSVG } from "./icons";
import * as launches from "./launch";
import * as prefs from "./prefs";
import { desktopCommand, menuPlace } from "./shell";
import { act, actStart, data, nav, ready, toast, touched } from "./store";
import { whenStopped } from "./theme";
import { appDialog, installDialog, openTerminal, readiness, runIn, settingsDialog, startDialog, strong } from "./vms";

export interface AppEntry {
  // key is <vm>/<id> for a catalog app, <vm>/files, or <vm>/cmd:<command>.
  key: string;
  vm: string;
  kind: "catalog" | "files" | "command";
  id: string; // the catalog id, or the command
  name: string;
  // program is what the entry runs, for its icon: thunar, a catalog
  // app's command, or the first word of a command, without a path
  program: string;
}

// programOf is the name a command runs, as the daemon takes it.
export function programOf(command: string): string {
  const word = command.trim().split(/\s+/)[0] ?? "";
  return word.slice(word.lastIndexOf("/") + 1);
}
const programName = /^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$/;

// The icons of the VMs' programs, from their desktop entries in the
// guest, as data URLs. asked keeps what each VM was last asked in which
// state: one that comes up is asked again, as a stopped VM answers with
// what its guest showed last.
const icons = new Map<string, Record<string, string>>();
const asked = new Map<string, string>();
// how many times icons were read: the tiles are drawn again for new ones,
// without the pictures themselves being compared
let iconsRead = 0;

// iconsOf is what readIcons found for a VM, by program.
export const iconsOf = (vm: string): Record<string, string> | undefined => icons.get(vm);

export function readIcons(all: AppEntry[]): void {
  for (const vm of data.vms ?? []) {
    const programs = [...new Set(all.filter((e) => e.vm === vm.name).map((e) => e.program))].filter((p) => programName.test(p)).sort();
    const key = vm.state + " " + programs.join(",");
    if (programs.length === 0 || asked.get(vm.name) === key) {
      continue;
    }
    asked.set(vm.name, key);
    backend()
      .AppIcons(vm.name, programs)
      .then(
        (found) => {
          icons.set(vm.name, found);
          iconsRead++;
          touched();
        },
        // an icon is decoration: the tile keeps its letter
        (e) => console.warn("icons of " + vm.name + ": " + errorText(e)),
      );
  }
}

// What the VMs have installed, read from the daemon, which keeps the list
// of a stopped VM too.
const installed = new Map<string, CatalogApp[]>();
const installedErrors = new Map<string, string>();
let reading: Promise<void> | null = null;

// The VMs the last read covered: a VM that came since is read too.
let readNames = "";

async function readInstalled(): Promise<void> {
  const names = (data.vms ?? []).map((vm) => vm.name);
  readNames = names.join(",");
  await Promise.all([
    readShortcuts(),
    ...names.map((name) =>
      backend()
        .InstalledApps(name)
        .then(
          (list) => {
            installed.set(name, list.filter((app) => app.window));
            installedErrors.delete(name);
          },
          (e) => installedErrors.set(name, errorText(e)),
        ),
    ),
  ]);
  for (const name of [...installed.keys()]) {
    if (!names.includes(name)) {
      installed.delete(name);
    }
  }
}

// The shortcuts PVM Desktop made, for the menus to offer to add or remove.
let shortcuts: Shortcut[] = [];

async function readShortcuts(): Promise<void> {
  try {
    shortcuts = await backend().Shortcuts();
  } catch (e) {
    // the menus then offer to add; adding says what is wrong
    console.warn("shortcuts: " + errorText(e));
  }
}

const hasShortcut = (e: AppEntry, place: "desktop" | "start"): boolean => shortcuts.some((s) => s.key === e.key && s.place === place && !s.missing);

// shortcutName names a shortcut after the program and its VM.
const shortcutName = (e: AppEntry): string => e.name + " (" + e.vm + ")";

// shortcutDialog adds a shortcut to the desktop, the host's app menu or
// both, under a name, with the program's icon and a pvm badge.
function shortcutDialog(e: AppEntry, place: "desktop" | "start"): void {
  const name = input({ value: shortcutName(e) });
  const shown = h("span", { class: "sc-name" }, name.value);
  const art = h("img", { class: "sc-icon", alt: "" });
  void drawIcon(e)
    .then((png) => (art.src = "data:image/png;base64," + png))
    .catch(() => art.replaceWith(appIcon(e)));
  name.addEventListener("input", () => (shown.textContent = name.value));
  const places = (["desktop", "start"] as const).map((p) => {
    const has = hasShortcut(e, p);
    const { box: control, el: box } = checkbox([p === "desktop" ? t.apps.scDesktop : t.apps.scStart(menuPlace()), has && h("span", { class: "hint" }, t.common.gap + t.apps.scHas)], p === place || has);
    control.disabled = has;
    return { p, has, control, box };
  });
  const none = h("p", { class: "field-error", role: "alert" });
  const chosen = () => places.filter((x) => x.control.checked && !x.has).map((x) => x.p);
  dialog({
    title: [t.apps.scTitle],
    content: [
      h("div", { class: "sc-preview", "aria-hidden": "true" }, h("div", { class: "sc-tile" }, art, shown), h("p", { class: "hint" }, t.apps.scBadge)),
      field(t.apps.scName, name),
      h("fieldset", { class: "sc-places" }, h("legend", { class: "label" }, t.apps.scPlaces), ...places.map((x) => x.box), none),
      h("div", { class: "field" }, h("span", { class: "label" }, t.apps.scTarget), command(desktopCommand() + " --launch " + e.key), h("p", { class: "hint" }, t.apps.scTargetHint)),
    ],
    submit: t.apps.scSubmit,
    submitState: () => ({ disabled: name.value.trim() === "" || chosen().length === 0 }),
    validate: () => {
      none.replaceChildren(chosen().length === 0 ? t.apps.scNone : "");
      return chosen().length > 0;
    },
    onSubmit: async () => {
      const label = name.value.trim();
      try {
        const png = await drawIcon(e);
        for (const p of chosen()) {
          await backend().AddShortcut(e.key, label, p, png);
        }
      } catch (err) {
        return errorText(err);
      }
      const where = chosen();
      toast(where.length === 2 ? t.apps.scAddedBoth(label, menuPlace()) : where[0] === "desktop" ? t.apps.scAddedDesktop(label) : t.apps.scAddedStart(label, menuPlace()));
      await readShortcuts();
      touched();
      return "";
    },
  });
}

// uninstallDialog removes a catalog program from its VM: its program files
// and packages go, the user's files under ~ in the VM stay. A VM that is
// not running starts first, as for opening a program; asking here is the
// consent. after runs once the program is gone, as for the VM's page.
export function uninstallDialog(e: AppEntry, after?: () => void): void {
  const need = readiness(data.vms?.find((v) => v.name === e.vm));
  dialog({
    title: t.apps.uninstallTitle(mono(e.name)),
    content: [
      h("p", null, t.apps.uninstallText(e.name, e.vm)),
      h("p", { class: "hint" }, t.apps.uninstallKeeps),
      need !== "now" && h("p", { class: "hint" }, ...(need === "start" ? t.apps.uninstallStarts(strong(e.vm)) : t.apps.uninstallWaits(strong(e.vm)))),
      command("pvm app uninstall " + e.vm + " " + e.id + " -y"),
    ],
    submit: need === "start" ? t.apps.uninstallStartSubmit(e.vm) : t.apps.uninstallSubmit,
    submitIcon: "trash",
    danger: true,
    narrow: true,
    onSubmit: () => {
      const call = (start: boolean) => backend().UninstallApp(e.vm, e.id, start, true);
      void (need === "now" ? act(["vm:" + e.vm], () => call(false)) : actStart(e.vm, () => call(true))).then(async (o) => {
        if (o.task?.ok) {
          forget(e);
          const there = (["desktop", "start"] as const).filter((place) => hasShortcut(e, place));
          if (there.length > 0) {
            await removeShortcuts(e.key, [...there]);
          }
          await reload();
          after?.();
        }
      });
    },
  });
}

async function removeShortcuts(key: string, places: ("desktop" | "start")[]): Promise<void> {
  await act([], async () => {
    for (const place of places) {
      await backend().RemoveShortcut(key, place);
    }
  });
  await readShortcuts();
  touched();
}

const loadImage = async (src: string): Promise<HTMLImageElement> => {
  const img = new Image();
  img.src = src;
  await img.decode();
  return img;
};

// drawIcon draws a program's tile for its shortcut: the VM's own icon, or
// the letter or glyph on the tile's colour, as a 256-pixel PNG in base64.
async function drawIcon(e: AppEntry): Promise<string> {
  const size = 256;
  const canvas = document.createElement("canvas");
  canvas.width = canvas.height = size;
  const g = canvas.getContext("2d")!;
  // the program sits up and left and the pvm badge at the bottom right:
  // Windows draws the shortcut arrow over the bottom left corner
  const art = 216;
  const at = { x: 0, y: 0 };
  const src = icons.get(e.vm)?.[e.program];
  let drawn = false;
  if (src) {
    try {
      const img = await loadImage(src);
      const w = img.naturalWidth || size;
      const h = img.naturalHeight || size;
      const scale = art / Math.max(w, h);
      g.drawImage(img, at.x + (art - w * scale) / 2, at.y + (art - h * scale) / 2, w * scale, h * scale);
      drawn = true;
    } catch {
      // an SVG without intrinsic dimensions cannot be decoded: fall back to the tile
    }
  }
  if (!drawn) {
    g.fillStyle = colourOf(e);
    g.beginPath();
    g.roundRect(at.x + 8, at.y + 8, art - 16, art - 16, 48);
    g.fill();
    if (e.kind === "catalog") {
      g.fillStyle = "#fff";
      g.font = '600 112px "Segoe UI", -apple-system, sans-serif';
      g.textAlign = "center";
      g.textBaseline = "middle";
      g.fillText(e.name.slice(0, 1).toUpperCase(), at.x + art / 2, at.y + art / 2 + 8);
    } else {
      const glyph = await loadImage("data:image/svg+xml;charset=utf-8," + encodeURIComponent(iconSVG(e.kind === "files" ? "folder" : "terminal", "#fff")));
      g.drawImage(glyph, at.x + 52, at.y + 52, 112, 112);
    }
  }
  // the pvm badge: a white tile with the clay p
  const badge = 104;
  g.shadowColor = "rgba(0, 0, 0, 0.3)";
  g.shadowBlur = 8;
  g.shadowOffsetY = 2;
  g.fillStyle = "#fff";
  g.beginPath();
  g.roundRect(size - badge - 6, size - badge - 6, badge, badge, 28);
  g.fill();
  g.shadowColor = "transparent";
  g.fillStyle = "#B85533";
  g.font = '600 80px Georgia, "Times New Roman", serif';
  g.textAlign = "center";
  g.textBaseline = "middle";
  g.fillText("p", size - 6 - badge / 2, size - 6 - badge / 2 - 6);
  return canvas.toDataURL("image/png").slice("data:image/png;base64,".length);
}

// takeLaunches opens what shortcuts asked for, once the lists are read.
// The window stays as it is unless something needs the user.
export async function takeLaunches(): Promise<void> {
  let list: Launch[];
  try {
    list = await backend().TakeLaunches();
  } catch (e) {
    console.warn("launches: " + errorText(e));
    return;
  }
  if (list.length === 0) {
    return;
  }
  for (let i = 0; i < 150 && data.vms === null; i++) {
    await new Promise((done) => setTimeout(done, 200));
  }
  if (data.vms === null) {
    // the page says why it has no VMs
    showWindow();
    return;
  }
  await reload();
  for (const l of list) {
    openShortcut(l);
  }
}

function openShortcut(l: Launch): void {
  if (l.error !== "") {
    showWindow();
    toast(t.apps.shortcutBad, l.error);
    return;
  }
  const e = entries().find((x) => x.key === l.key) ?? commandEntry(l.key);
  if (e) {
    launch(e, true);
    return;
  }
  showWindow();
  const places = shortcuts.filter((s) => s.key === l.key).map((s) => s.place);
  dialog({
    title: [t.apps.goneTitle],
    content: [h("p", null, ...t.apps.goneText(h("span", { class: "mono", lang: "en" }, l.key)))],
    submit: t.apps.goneRemove,
    submitIcon: "trash",
    danger: true,
    narrow: true,
    submitState: () => ({ disabled: places.length === 0 }),
    onSubmit: () => void removeShortcuts(l.key, places),
  });
}

// commandEntry is the program of a command shortcut whose command is no
// longer in the list of this window, as when it was made in another one.
function commandEntry(key: string): AppEntry | undefined {
  const at = key.indexOf("/cmd:");
  const vm = key.slice(0, at);
  if (at < 0 || !(data.vms ?? []).some((v) => v.name === vm)) {
    return undefined;
  }
  const command = key.slice(at + 5);
  return { key, vm, kind: "command", id: command, name: command.split(/\s+/)[0], program: programOf(command) };
}

// reload reads the installed programs again, once at a time.
export function reload(): Promise<void> {
  reading ??= readInstalled().finally(() => {
    reading = null;
    loaded = true;
    touched();
  });
  return reading;
}
let loaded = false;

// The lists kept by prefs, as JSON arrays of keys.
function list(name: string): string[] {
  try {
    const v: unknown = JSON.parse(prefs.load(name) ?? "[]");
    return Array.isArray(v) ? v.filter((x): x is string => typeof x === "string") : [];
  } catch {
    return [];
  }
}
const keep = (name: string, keys: string[]): void => prefs.save(name, keys.length === 0 ? null : JSON.stringify(keys));

const favorites = (): string[] => list("apps.favorites");
const recent = (): string[] => list("apps.recent");
const commands = (): string[] => list("apps.commands");
const recentKept = 8;

const commandKey = (vm: string, command: string): string => vm + "/cmd:" + command;

// entryOf is the entry of a catalog app installed in vm.
export const entryOf = (vm: string, app: CatalogApp): AppEntry => ({ key: vm + "/" + app.id, vm, kind: "catalog", id: app.id, name: app.name, program: programOf(app.start) });

// entries lists every program of every VM, in the order the user gave.
export function entries(): AppEntry[] {
  const all: AppEntry[] = [];
  for (const vm of data.vms ?? []) {
    for (const app of installed.get(vm.name) ?? []) {
      all.push(entryOf(vm.name, app));
    }
    all.push({ key: vm.name + "/files", vm: vm.name, kind: "files", id: "files", name: t.apps.files, program: "thunar" });
  }
  for (const key of commands()) {
    const [vm, command] = [key.slice(0, key.indexOf("/")), key.slice(key.indexOf("/cmd:") + 5)];
    if ((data.vms ?? []).some((v) => v.name === vm)) {
      all.push({ key, vm, kind: "command", id: command, name: command.split(/\s+/)[0], program: programOf(command) });
    }
  }
  const order = list("apps.order");
  const rank = (e: AppEntry): number => {
    const i = order.indexOf(e.key);
    return i < 0 ? order.length : i;
  };
  return all.map((e, i) => ({ e, i })).sort((a, b) => rank(a.e) - rank(b.e) || a.i - b.i).map(({ e }) => e);
}

function bumpRecent(key: string): void {
  keep("apps.recent", [key, ...recent().filter((k) => k !== key)].slice(0, recentKept));
}

function toggleFavorite(e: AppEntry): void {
  const now = favorites();
  keep("apps.favorites", now.includes(e.key) ? now.filter((k) => k !== e.key) : [...now, e.key]);
  touched();
}

function forget(e: AppEntry): void {
  keep("apps.commands", commands().filter((k) => k !== e.key));
  keep("apps.favorites", favorites().filter((k) => k !== e.key));
  keep("apps.recent", recent().filter((k) => k !== e.key));
  touched();
}

// move puts key before or after target in the named list ("order" or
// "favorites"); for the order, every program is ranked from what shows.
function move(name: "apps.order" | "apps.favorites", key: string, target: string, after: boolean): void {
  const keys = name === "apps.favorites" ? favorites() : entries().map((e) => e.key);
  const from = keys.indexOf(key);
  if (from < 0 || key === target) {
    return;
  }
  keys.splice(from, 1);
  const to = keys.indexOf(target);
  keys.splice(to < 0 ? keys.length : to + (after ? 1 : 0), 0, key);
  keep(name, keys);
  touched();
}

// titleOf is the title of the task that opens a program, as the backend
// names it: the launch finds its task by it.
const titleOf = (e: AppEntry): string => (e.kind === "catalog" ? "Open " + e.name + " in " + e.vm : e.kind === "files" ? "Open files in " + e.vm : "Open an app in " + e.vm);

function call(e: AppEntry, start: boolean): Promise<Task> {
  switch (e.kind) {
    case "catalog":
      return backend().RunCatalogApp(e.vm, e.id, start);
    case "files":
      return backend().OpenFiles(e.vm, start);
  }
  return backend().RunApp(e.vm, e.id, start);
}

// launch opens a program. A stopped VM starts first, or, as Settings may
// say, after the user agrees.
// A shortcut's launch shows a card, as launch.ts does, which asks in the
// place of the dialog and shows what went wrong.
export function launch(e: AppEntry, fromShortcut = false): void {
  toggleLauncher(false);
  if (!launches.ensureXpra()) {
    return;
  }
  const go = (): void => {
    bumpRecent(e.key);
    // asked again: a retry finds the VM as it is now
    const need = readiness(data.vms?.find((v) => v.name === e.vm));
    const l = launches.begin(spec, need !== "now");
    runIn(e.vm, ["vm:" + e.vm], need, (start) => {
      const run = call(e, start);
      launches.follow(l, run);
      return run;
    });
  };
  const spec = { key: e.key, vm: e.vm, name: e.name, title: titleOf(e), art: () => appIcon(e), card: fromShortcut, go };
  if (fromShortcut) {
    void launches.fromShortcut();
  }
  if (readiness(data.vms?.find((v) => v.name === e.vm)) === "start" && whenStopped() === "ask") {
    if (fromShortcut) {
      launches.ask(spec);
      return;
    }
    startDialog(e.vm, t.apps.startFirst(strong(e.vm), e.name), go);
  } else {
    go();
  }
}

// openCommand asks for a command line or a URL to open in a VM, and keeps
// a command as a program of that VM.
function openCommand(vm: VM): void {
  const need = readiness(vm);
  appDialog({
    title: t.vms.runTitle(h("span", { class: "mono", lang: "en" }, vm.name)),
    need,
    vm: vm.name,
    run: (target) => {
      const line = target.trim().replace(/\s+/g, " ");
      if (!/^https?:\/\//i.test(line)) {
        const key = commandKey(vm.name, line);
        keep("apps.commands", [...commands().filter((k) => k !== key), key]);
        bumpRecent(key);
      }
      runIn(vm.name, ["vm:" + vm.name], need, (start) => backend().RunApp(vm.name, target, start));
      touched();
    },
  });
}

// Each program has a colour of its own, from its name: tiles tell apart
// at a glance, and the same program looks the same on every VM.
const hues = ["#C6613F", "#3B6FB6", "#7A4FB5", "#3F7D4E", "#8A6A3B", "#B0476A", "#2F7F86", "#6B6A64"];
const colourOf = (e: AppEntry): string => (e.kind === "files" ? "#8A6A3B" : e.kind === "command" ? "#5E5D59" : hue(e.id));

function hue(name: string): string {
  let n = 0;
  for (const c of name) {
    n = (n * 31 + c.charCodeAt(0)) >>> 0;
  }
  return hues[n % hues.length];
}

export function appIcon(e: AppEntry, size = ""): HTMLElement {
  const src = icons.get(e.vm)?.[e.program];
  if (src) {
    return h("span", { class: "appicon appicon--image" + (size ? " appicon--" + size : ""), "aria-hidden": "true" }, h("img", { src, alt: "", draggable: "false" }));
  }
  const el = h(
    "span",
    { class: "appicon" + (size ? " appicon--" + size : ""), "aria-hidden": "true" },
    e.kind === "files" ? icon("folder", "lg") : e.kind === "command" ? icon("terminal", "lg") : e.name.slice(0, 1).toUpperCase(),
  );
  el.style.setProperty("--c", colourOf(e));
  return el;
}

function state(e: AppEntry): { line: Child; say: string; busy: boolean } {
  const vm = data.vms?.find((v) => v.name === e.vm);
  // how far it is, as a bar, as the design has it
  const l = launches.active(e.key);
  if (l) {
    return { line: h("span", { class: "tile-state" }, launches.bar(l)), say: l.phase === "start" ? t.launch.tileStarting(e.vm) : t.launch.tileOpening, busy: true };
  }
  switch (vm?.state) {
    case "failed":
      return { line: h("span", { class: "tile-state tile-state--danger" }, icon("alert", "sm"), t.apps.failed), say: t.apps.failed, busy: false };
    case "starting":
      // the VM starts, not this program: a quiet mark, as for stopped;
      // a bar is for a program that opens (launches.active above)
      return { line: h("span", { class: "tile-state" }, h("span", { class: "dot dot--info dot--pulse" }), t.apps.vmStarting), say: t.apps.vmStartingSay, busy: false };
    case "stopped":
      return { line: h("span", { class: "tile-state" }, h("span", { class: "dot" }), t.apps.stopped), say: t.apps.stoppedSay, busy: false };
  }
  return { line: h("span", { class: "tile-state" }), say: "", busy: false };
}

// appMenu is the menu of a program, on its tile or in its VM's page.
export function appMenu(e: AppEntry, from: "tile" | "vm" = "tile"): MenuItem[] {
  const fav = favorites().includes(e.key);
  const vm = (data.vms ?? []).find((v) => v.name === e.vm);
  const items: (MenuItem | false | undefined)[] = [
    { label: t.apps.openApp(e.name), icon: "play", action: () => launch(e), strong: true },
    { label: fav ? t.apps.unpin : t.apps.pin, icon: "star", action: () => toggleFavorite(e), divided: true },
    hasShortcut(e, "desktop")
      ? { label: t.apps.unshortcutDesktop, icon: "monitor", action: () => void removeShortcuts(e.key, ["desktop"]) }
      : { label: t.apps.shortcutDesktop, icon: "monitor", action: () => shortcutDialog(e, "desktop") },
    hasShortcut(e, "start")
      ? { label: t.apps.unshortcutStart(menuPlace()), icon: "grid", action: () => void removeShortcuts(e.key, ["start"]) }
      : { label: t.apps.shortcutStart(menuPlace()), icon: "grid", action: () => shortcutDialog(e, "start") },
    vm && { label: t.apps.settingsOf(e.vm), icon: "sliders", action: () => settingsDialog(vm), divided: true },
    vm && {
      label: t.apps.terminalOf(e.vm),
      icon: "terminal",
      action: () => openTerminal(vm, vm.name, () => t.vms.startTerminal(strong(vm.name)), () => backend().OpenTerminal(vm.name)),
    },
    from === "tile" && { label: t.apps.toVM(e.vm), icon: "server", action: () => nav.go("vm", e.vm) },
    e.kind === "catalog" && { label: t.apps.uninstallFrom(e.vm), icon: "trash", action: () => uninstallDialog(e), danger: true, divided: true },
    e.kind === "command" && { label: t.apps.forget, icon: "trash", action: () => forget(e), divided: true },
  ];
  return items.filter(Boolean) as MenuItem[];
}

// tile draws one program. where names the list it sits in, so a key is
// unique on the page and a drag stays inside its list.
function tile(e: AppEntry, where: string, drag?: "apps.order" | "apps.favorites"): HTMLElement {
  const st = state(e);
  const key = where + ":" + e.key;
  const fav = favorites().includes(e.key) && where !== "favorites";
  const open = h(
    "button",
    {
      type: "button",
      class: "tile-btn",
      "data-key": "tile:" + key,
      "aria-label": t.apps.openNamed(e.name, e.vm) + (st.say ? ", " + st.say : ""),
      onclick: () => launch(e),
      onkeydown: (ev: Event) => {
        const k = ev as KeyboardEvent;
        if (drag && k.altKey && (k.key === "ArrowLeft" || k.key === "ArrowRight")) {
          k.preventDefault();
          const keys = drag === "apps.favorites" ? favorites() : entries().map((x) => x.key);
          const i = keys.indexOf(e.key);
          const j = i + (k.key === "ArrowLeft" ? -1 : 1);
          if (i >= 0 && j >= 0 && j < keys.length) {
            move(drag, e.key, keys[j], k.key === "ArrowRight");
          }
        }
      },
    },
  );
  const el = h(
    "li",
    { class: "tile" + (st.busy ? " tile--busy" : ""), draggable: drag ? "true" : undefined, "data-app": e.key },
    open,
    fav && h("span", { class: "tile-fav", "aria-hidden": "true" }, icon("star", "sm")),
    // the tag keeps the first letters of the VM; the label says all of it
    h("span", { class: "tile-icon" }, appIcon(e), h("span", { class: "vmtag", lang: "en", title: e.vm }, e.vm)),
    h("span", { class: "tile-name", lang: e.kind === "files" ? undefined : "en" }, e.name),
    st.line,
    moreButton(t.apps.moreFor(e.name, e.vm), appMenu(e), { key: "more:" + key }),
  );
  el.addEventListener("contextmenu", (ev) => contextMenu(ev, t.apps.moreFor(e.name, e.vm), appMenu(e)));
  if (drag) {
    el.addEventListener("dragstart", (ev) => {
      ev.dataTransfer?.setData("text/plain", e.key);
      dragging = { key: e.key, list: drag };
      el.classList.add("tile--dragging");
    });
    el.addEventListener("dragend", () => {
      dragging = null;
      el.classList.remove("tile--dragging");
      document.querySelectorAll(".tile--before, .tile--after").forEach((x) => x.classList.remove("tile--before", "tile--after"));
    });
    el.addEventListener("dragover", (ev) => {
      if (dragging?.list !== drag || dragging.key === e.key) {
        return;
      }
      ev.preventDefault();
      const box = el.getBoundingClientRect();
      const after = ev.clientX > box.left + box.width / 2;
      el.classList.toggle("tile--before", !after);
      el.classList.toggle("tile--after", after);
    });
    el.addEventListener("dragleave", () => el.classList.remove("tile--before", "tile--after"));
    el.addEventListener("drop", (ev) => {
      if (dragging?.list !== drag) {
        return;
      }
      ev.preventDefault();
      const after = el.classList.contains("tile--after");
      move(drag, dragging.key, e.key, after);
    });
  }
  return el;
}
let dragging: { key: string; list: string } | null = null;

const grid = (...tiles: HTMLElement[]): HTMLElement => h("ul", { class: "app-grid" }, ...tiles);
const groupHead = (title: Child[], ...rest: Child[]): HTMLElement => h("div", { class: "group-head" }, h("h2", null, ...title), ...rest);

const matches = (e: AppEntry, q: string): boolean => q === "" || e.name.toLowerCase().includes(q) || e.vm.toLowerCase().includes(q) || e.id.toLowerCase().includes(q);

// The page keeps its search field across redraws; only the results are
// built again.
let query = "";
let vmFilter = "all";
let grouped = prefs.load("apps.grouped") === "true";

function results(all: AppEntry[]): Child[] {
  const q = query.trim().toLowerCase();
  if (q !== "" || vmFilter !== "all") {
    const hits = all.filter((e) => (vmFilter === "all" || e.vm === vmFilter) && matches(e, q));
    return [
      groupHead([q !== "" ? t.apps.results(query.trim()) : t.apps.onVM(vmFilter)], h("span", { class: "hint" }, t.apps.count(hits.length))),
      hits.length > 0 ? grid(...hits.map((e) => tile(e, "search"))) : h("p", { class: "hint" }, t.apps.nothing),
    ];
  }
  const byKey = new Map(all.map((e) => [e.key, e]));
  const favs = favorites().flatMap((k) => byKey.get(k) ?? []);
  const recents = recent().flatMap((k) => byKey.get(k) ?? []).slice(0, 6);
  const out: Child[] = [
    h(
      "section",
      { class: "section", "aria-labelledby": "apps-favorites" },
      groupHead([icon("star", "sm"), h("span", { id: "apps-favorites" }, t.apps.favorites)], favs.length > 1 && h("span", { class: "hint" }, t.apps.reorder)),
      favs.length > 0 ? grid(...favs.map((e) => tile(e, "favorites", "apps.favorites"))) : h("p", { class: "hint" }, t.apps.noFavorites),
    ),
  ];
  if (recents.length > 0) {
    out.push(
      h(
        "section",
        { class: "section", "aria-labelledby": "apps-recent" },
        groupHead([icon("clock", "sm"), h("span", { id: "apps-recent" }, t.apps.recent)]),
        h("ul", { class: "recent-row" }, ...recents.map((e) => tile(e, "recent"))),
      ),
    );
  }
  if (grouped) {
    for (const vm of data.vms ?? []) {
      const mine = all.filter((e) => e.vm === vm.name);
      out.push(
        h(
          "section",
          { class: "section", "aria-labelledby": "apps-vm-" + vm.name },
          groupHead([icon("server", "sm"), h("span", { id: "apps-vm-" + vm.name, lang: "en" }, vm.name)], vmChip(vm), installedErrors.has(vm.name) && h("span", { class: "hint" }, t.apps.readError)),
          grid(...mine.map((e) => tile(e, "vm"))),
        ),
      );
    }
  } else {
    out.push(
      h(
        "section",
        { class: "section", "aria-labelledby": "apps-all" },
        groupHead([icon("grid", "sm"), h("span", { id: "apps-all" }, t.apps.all)], h("span", { class: "hint" }, t.apps.dragHint)),
        grid(...all.map((e) => tile(e, "all", "apps.order"))),
      ),
    );
  }
  const failed = [...installedErrors.keys()];
  if (failed.length > 0 && !grouped) {
    out.push(h("p", { class: "hint" }, t.apps.readErrors(failed.join(", "))));
  }
  return out;
}

export function vmChip(vm: VM): HTMLElement {
  const kind = { stopped: "", starting: "info", ready: "ok", failed: "danger" }[vm.state];
  return h("span", { class: "badge" + (kind ? " badge--" + kind : "") }, t.vms.state[vm.state]);
}

const search = h("input", {
  class: "input",
  type: "search",
  "data-key": "apps:search",
  oninput: () => {
    query = search.value;
    drawResults();
  },
});
const filter = h("select", {
  class: "select",
  "data-key": "apps:vm",
  onchange: () => {
    vmFilter = filter.value;
    // at once: the screen is not drawn again while the choice has the focus
    drawResults();
  },
});
const flat = h("button", { type: "button", "data-key": "apps:flat", onclick: () => setGrouped(false) });
const byVM = h("button", { type: "button", "data-key": "apps:grouped", onclick: () => setGrouped(true) });
function setGrouped(on: boolean): void {
  grouped = on;
  prefs.save("apps.grouped", on ? "true" : null);
  touched();
}
const resultsBox = h("div", { class: "app-results" });
const head = h("header", { class: "page-head" });
const toolbar = h("div", { class: "toolbar", role: "search" }, h("label", { class: "search" }, icon("search"), search), filter, h("div", { class: "seg", role: "group" }, flat, byVM));
const body = h("div", { class: "page-body" });
const page = h("div", { class: "page" }, head, body);

export function enter(): void {
  void reload();
}

function installButton(): HTMLElement | false {
  const list = data.vms ?? [];
  if (list.length === 0) {
    return false;
  }
  if (list.length === 1) {
    return button(t.apps.install, () => installDialog(list[0]), { icon: "download", key: "apps:install" });
  }
  return menuButton(
    t.apps.install,
    list.map((vm) => ({ label: vm.name, icon: "server", action: () => installDialog(vm) })),
    { icon: "download", key: "apps:install" },
  );
}

function openButton(): HTMLElement | false {
  const list = data.vms ?? [];
  if (list.length === 0) {
    return false;
  }
  if (list.length === 1) {
    return button(t.apps.command, () => openCommand(list[0]), { icon: "terminal", key: "apps:command" });
  }
  return menuButton(
    t.apps.command,
    list.map((vm) => ({ label: vm.name, icon: "server", action: () => openCommand(vm) })),
    { icon: "terminal", key: "apps:command" },
  );
}

// drawResults draws the tiles again when what they show has changed: the
// programs and their order, the search, the VMs' states, a launch under
// way, the icons, the favorites and the shortcuts the menus name. A
// redraw for anything else leaves them, with the pointer over a tile and
// an open menu.
function drawResults(): void {
  const all = entries();
  readIcons(all);
  const shows = [
    loaded,
    all,
    query.trim().toLowerCase(),
    vmFilter,
    grouped,
    favorites(),
    recent(),
    (data.vms ?? []).map((vm) => [vm.name, vm.state]),
    all.map((e) => launches.active(e.key)?.phase ?? ""),
    iconsRead,
    [...installedErrors.keys()],
    shortcuts.map((sc) => [sc.key, sc.place, sc.missing]),
  ];
  redraw(resultsBox, shows, () => (loaded ? results(all) : [loading()]));
}

export function render(): HTMLElement {
  const vms = data.vms ?? [];
  const names = vms.map((vm) => vm.name);
  if (data.vms !== null && names.join(",") !== readNames) {
    void reload();
  }
  // the buttons list the VMs they can act on
  redraw(head, names, () => [
    h("div", null, h("h1", { class: "page-title" }, t.apps.title), h("p", { class: "page-sub" }, t.apps.text)),
    h("div", { class: "page-actions" }, openButton(), installButton()),
  ]);
  const unread = data.vms === null && data.errors.vms ? data.errors.vms : "";
  const none = data.vms !== null && vms.length === 0;
  redraw(body, [unread, none], () => {
    if (unread !== "") {
      return [banner(t.vms.readError, unread)];
    }
    if (none) {
      return [empty("grid", t.apps.emptyTitle, t.apps.emptyText, button(t.apps.newVM, () => nav.go("create"), { kind: "primary", icon: "plus", key: "apps:create" }))];
    }
    return [toolbar, resultsBox];
  });
  if (unread !== "" || none) {
    return page;
  }
  if (search.placeholder !== t.apps.search) {
    search.placeholder = t.apps.search;
    search.setAttribute("aria-label", t.apps.search);
  }
  if (search.value !== query) {
    search.value = query;
  }
  if (vmFilter !== "all" && !names.includes(vmFilter)) {
    vmFilter = "all";
  }
  // the list of the choice follows the VMs; the choice itself stays
  redraw(filter, names, () => [h("option", { value: "all" }, t.apps.allVMs), ...names.map((name) => h("option", { value: name }, name))]);
  if (filter.value !== vmFilter) {
    filter.value = vmFilter;
  }
  redraw(flat, null, () => [t.apps.flat]);
  redraw(byVM, null, () => [t.apps.grouped]);
  const label = (el: Element, name: string, value: string): void => {
    if (el.getAttribute(name) !== value) {
      el.setAttribute(name, value);
    }
  };
  label(filter, "aria-label", t.apps.filter);
  label(flat, "aria-pressed", String(!grouped));
  label(byVM, "aria-pressed", String(grouped));
  label(toolbar.lastElementChild!, "aria-label", t.apps.layout);
  drawResults();
  return page;
}

// The app menu: the same programs over the current screen, searched as
// they are typed, and closed by Escape or a click outside. Nothing opens
// it now: the top bar's button is gone, and the menu is kept for the
// quick launch of a PVM Desktop that stays running in the background.
const launcherSearch = h("input", {
  class: "input",
  type: "search",
  oninput: () => drawLauncher(),
  onkeydown: (e: Event) => {
    const k = e as KeyboardEvent;
    if (k.key === "Enter") {
      launcher.querySelector<HTMLButtonElement>(".tile-btn")?.click();
    }
  },
});
const launcherResults = h("div", { class: "launcher-results" });
const launcherClose = button("", () => toggleLauncher(false, true), { kind: "ghost", size: "sm" });
const launcherManage = button("", () => nav.go("apps"), { size: "sm", icon: "grid" });
const launcherHint = h("span", { class: "hint" });
export const launcher = h(
  "div",
  { class: "launcher", hidden: true, role: "dialog", "aria-modal": "false" },
  h("div", { class: "launcher-top" }, h("label", { class: "search" }, icon("search"), launcherSearch), launcherClose),
  launcherResults,
  h("div", { class: "launcher-foot" }, launcherManage, launcherHint),
);
launcher.addEventListener("keydown", (e) => {
  if (e.key === "Escape") {
    e.stopPropagation();
    toggleLauncher(false, true);
  }
});

function drawLauncher(): void {
  const all = entries();
  readIcons(all);
  const q = launcherSearch.value.trim().toLowerCase();
  if (all.length === 0) {
    launcherResults.replaceChildren(h("p", { class: "hint launcher-none" }, loaded ? t.apps.emptyText : t.common.loading));
    return;
  }
  if (q !== "") {
    const hits = all.filter((e) => matches(e, q));
    launcherResults.replaceChildren(hits.length > 0 ? grid(...hits.map((e) => tile(e, "lq"))) : h("p", { class: "hint launcher-none" }, t.apps.nothing));
    return;
  }
  const byKey = new Map(all.map((e) => [e.key, e]));
  const favs = favorites().flatMap((k) => byKey.get(k) ?? []);
  const recents = recent().flatMap((k) => byKey.get(k) ?? []).slice(0, 6);
  launcherResults.replaceChildren(
    ...([
      favs.length > 0 && groupHead([t.apps.favorites]),
      favs.length > 0 && grid(...favs.map((e) => tile(e, "lf"))),
      recents.length > 0 && groupHead([t.apps.recent]),
      recents.length > 0 && grid(...recents.map((e) => tile(e, "lr"))),
      groupHead([t.apps.allShort]),
      grid(...all.map((e) => tile(e, "la"))),
    ].filter(Boolean) as Node[]),
  );
}

const launcherListeners: ((open: boolean) => void)[] = [];
export const onLauncher = (f: (open: boolean) => void): void => void launcherListeners.push(f);
let launcherOpener: HTMLElement | null = null;

// toggleLauncher opens or closes the app menu; byUser returns the focus.
export function toggleLauncher(open: boolean = launcher.hidden === true, byUser = false): void {
  if (open === !launcher.hidden || (open && !ready())) {
    return;
  }
  if (open) {
    launcherOpener = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    launcher.setAttribute("aria-label", t.apps.menu);
    launcherSearch.placeholder = t.apps.search;
    launcherSearch.setAttribute("aria-label", t.apps.search);
    launcherClose.replaceChildren(t.apps.close, h("kbd", { class: "kbd" }, "Esc"));
    launcherManage.lastChild!.textContent = t.apps.manage;
    launcherHint.textContent = t.apps.rightClick;
    launcherSearch.value = "";
    launcher.hidden = false;
    drawLauncher();
    launcherSearch.focus();
    void reload();
  } else {
    launcher.hidden = true;
    if (byUser) {
      launcherOpener?.focus();
    }
  }
  launcherListeners.forEach((f) => f(open));
}

// redrawLauncher draws an open menu again, as states change.
export function redrawLauncher(): void {
  if (!launcher.hidden) {
    drawLauncher();
  }
}

document.addEventListener("pointerdown", (e) => {
  if (!launcher.hidden && e.target instanceof Node && !launcher.contains(e.target) && !(e.target instanceof Element && e.target.closest(".topbar-btn, .menu"))) {
    toggleLauncher(false);
  }
});

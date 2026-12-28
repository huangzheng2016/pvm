import { backend, errorText, type DesktopUpgradeInfo, type Settings } from "./api";
import { badge, banner, button, callout, dialog, fold, h, loading, mono, part, redraw, select, tag, type Child } from "./dom";
import { choice, choose, t, type Choice } from "./i18n";
import { icon } from "./icons";
import { powerScheduling } from "./shell";
import { act, busy, data, nav, toast, touched } from "./store";
import { chooseMotion, chooseTheme, chooseWhenStopped, motion, theme, whenStopped, type Motion, type Theme, type WhenStopped } from "./theme";

// A section is a titled group of rows, as on the VM's Advanced tab. These
// are what it holds: the section itself stays on the page.
const section = (title: string, ...rows: Child[]): Child[] => [h("h2", { class: "h2" }, title), h("div", { class: "panel" }, ...rows)];

// row is a setting with its words on the left and its control on the
// right.
function row(label: string, hint: string, control: HTMLElement, said?: Child): HTMLElement {
  return h(
    "div",
    { class: "setting" },
    h(
      "div",
      { class: "setting-main" },
      h("div", { class: "setting-head" }, h("label", { class: "setting-title", for: control.id }, label), said),
      hint !== "" && h("p", { class: "hint" }, hint),
    ),
    control,
  );
}

function defaultVM(s: Settings): HTMLElement[] {
  const working = busy.has("settings");
  const names = (data.vms ?? []).map((vm) => vm.name);
  const options = [{ value: "", label: t.settings.none }, ...names.map((n) => ({ value: n, label: n }))];
  const missing = s.default_vm !== "" && !names.includes(s.default_vm);
  if (missing) {
    options.push({ value: s.default_vm, label: t.settings.deleted(s.default_vm) });
  }
  // The screen is not redrawn under a focused field, so the change is
  // acknowledged here, next to it.
  const saved = badge(t.settings.saved, "ok", icon("check"));
  saved.setAttribute("role", "status");
  saved.hidden = true;
  let chosen = s.default_vm;
  const vm = select(options, s.default_vm, {
    id: "settings-default-vm",
    disabled: working,
    "aria-invalid": missing ? "true" : undefined,
    "data-key": "settings:default-vm",
    onchange: () => {
      // The field itself refuses a second change while one runs.
      // Disabling it would drop the keyboard focus.
      if (busy.has("settings")) {
        vm.value = chosen;
        return;
      }
      chosen = vm.value;
      saved.hidden = true;
      void act(["settings"], () => (chosen === "" ? backend().ClearDefaultVM() : backend().SetDefaultVM(chosen))).then((o) => {
        // a failed change redraws nothing: the state is what it was
        if (o.error !== undefined || o.task?.ok === false) {
          vm.value = chosen = data.settings?.default_vm ?? "";
          return;
        }
        saved.hidden = false;
        window.setTimeout(() => (saved.hidden = true), 1600);
      });
    },
  });
  return [row(t.settings.defaultVm, t.settings.defaultVmHint, vm, saved), ...(missing ? [h("div", { class: "panel-notes" }, callout("warn", "alert", t.settings.defaultVmGone(s.default_vm)))] : [])];
}

function toggle(id: string, label: string, hint: string, on: boolean, change: (on: boolean) => void): HTMLElement {
  const box = h("input", {
    type: "checkbox",
    class: "switch",
    role: "switch",
    id,
    disabled: busy.has("settings"),
    "data-key": id,
    onchange: () => change(box.checked),
  });
  box.checked = on;
  return row(label, hint, box);
}

function signIn(s: Settings): Child[] {
  return section(
    t.settings.signIn,
    toggle("settings-daemon-login", t.settings.daemonAtLogin, t.settings.daemonAtLoginHint, s.daemon_at_login, (on) => void act(["settings"], () => backend().SetDaemonAtLogin(on))),
    toggle("settings-app-login", t.settings.appAtLogin, t.settings.appAtLoginHint, s.app_at_login, (on) => void act(["settings"], () => backend().SetAppAtLogin(on))),
    ...(s.daemon_at_login_old ? [h("div", { class: "panel-notes" }, callout("info", "note", t.settings.daemonTaskOld))] : []),
    ...(powerScheduling() ? [toggle("settings-power", t.settings.power, t.settings.powerHint, s.power === "auto", (on) => void act(["settings"], () => backend().SetPower(on ? "auto" : "off")))] : []),
  );
}

// explorer is the entry Windows Explorer shows on a folder's right-click
// menu. It writes the current user's registry only, as the start at
// sign-in does.
function explorer(s: Settings): Child[] {
  const hostGpu = select(
    [
      { value: "igpu", label: t.settings.hostGpuIgpu },
      { value: "dgpu", label: t.settings.hostGpuDgpu },
      { value: "system", label: t.settings.hostGpuSystem },
    ],
    s.host_gpu || "igpu",
    {
      id: "settings-host-gpu",
      disabled: busy.has("settings"),
      "data-key": "settings:host-gpu",
      onchange: () => void act(["settings"], () => backend().SetHostGPU(hostGpu.value)),
    },
  );
  const virglRunning = (data.vms ?? []).filter((vm) => vm.state === "ready" && vm.virgl).map((vm) => vm.name);
  return section(
    t.settings.windows,
    toggle("settings-explorer", t.settings.explorerMenu, t.settings.explorerMenuHint, s.explorer_menu, (on) => void act(["settings"], () => backend().SetExplorerMenu(on))),
    row(t.settings.hostGpu, t.settings.hostGpuHint, hostGpu),
    ...(virglRunning.length > 0 ? [h("div", { class: "panel-notes" }, callout("info", "note", t.settings.hostGpuRestart(virglRunning.join(", "))))] : []),
  );
}

// The update of pvm and of this app. The check is the CLI's own: it finds
// the newest release, which both come from, and the app reads what it
// found and whether the installer for this computer is downloaded already.
let upgrade: DesktopUpgradeInfo | null = null;
let upgradeError = "";
let upgradeRead = false;
function readUpgrade(): void {
  upgradeRead = true;
  backend()
    .DesktopUpgrade()
    .then(
      (info) => {
        upgrade = info;
        upgradeError = "";
      },
      (e) => void (upgradeError = errorText(e)),
    )
    .finally(touched);
}

export function enter(): void {
  readUpgrade();
}

const updateAct = (call: () => Promise<unknown>): void => void act(["settings:upgrade"], call as () => Promise<void>).then(readUpgrade);

// installDialog asks before the installer runs: the app closes for it.
function installDialog(info: DesktopUpgradeInfo): void {
  dialog({
    title: [t.settings.installTitle(info.latest)],
    content: [h("p", null, t.settings.installText), h("p", { class: "hint" }, t.settings.installVMs)],
    submit: t.settings.installRestart,
    submitIcon: "download",
    narrow: true,
    onSubmit: () => updateAct(() => backend().ApplyDesktopUpgrade()),
  });
}

function updates(): Child[] {
  const st = data.state!;
  const info = upgrade;
  const working = busy.has("settings:upgrade");
  const latest = info && info.available;
  const downloaded = info !== null && info.downloaded_path !== "";
  const actions: Child[] = [
    button(t.settings.checkUpgrade, () => updateAct(() => backend().CheckForUpgrade()), { size: "sm", kind: "ghost", icon: "refresh", disabled: working, key: "settings:upgrade" }),
    latest && !downloaded && button(t.settings.downloadDesktop, () => updateAct(() => backend().DownloadDesktopUpgrade()), { size: "sm", kind: "primary", icon: "download", disabled: working, key: "settings:download" }),
    latest &&
      downloaded &&
      (info.can_auto_apply
        ? button(t.settings.installRestart, () => installDialog(info), { size: "sm", kind: "primary", icon: "download", disabled: working, key: "settings:install" })
        : button(t.settings.showInFolder, () => updateAct(() => backend().ApplyDesktopUpgrade()), { size: "sm", kind: "primary", icon: "folder", disabled: working, key: "settings:install" })),
    // DownloadDesktopUpgrade passes --to <tag>, so upgrading pvm first no longer blocks it
    latest && button(t.settings.upgradeCli, () => updateAct(() => backend().UpgradeCLI()), { size: "sm", disabled: working, key: "settings:upgrade-cli" }),
  ];
  return [
    h("h2", { class: "h2" }, t.settings.updates),
    h(
      "div",
      { class: "panel panel--pad" },
      upgradeError !== "" && banner(t.settings.upgradeError, upgradeError),
      h(
        "dl",
        { class: "kv" },
        h("dt", { lang: "en" }, "PVM Desktop"),
        h("dd", null, mono(info?.current || st.app_version)),
        h("dt", null, t.settings.latest),
        h(
          "dd",
          null,
          latest ? mono(info.latest) : h("span", { class: "muted" }, info ? t.settings.noNewer : t.settings.unknown),
          latest && badge(downloaded ? t.settings.downloaded : t.settings.available, downloaded ? "ok" : "accent", icon(downloaded ? "check" : "sparkle")),
        ),
        info && info.asset_name !== "" && h("dt", null, t.settings.installer),
        info && info.asset_name !== "" && h("dd", null, mono(info.asset_name), info.installer_kind !== "" && tag(info.installer_kind)),
      ),
      h("div", { class: "row-gap update-actions" }, ...actions),
      h(
        "p",
        { class: "hint" },
        !latest ? t.settings.updatesHint : downloaded ? (info.can_auto_apply ? t.settings.readyWindows : t.settings.readyOther) : info.can_auto_apply ? t.settings.availableWindows : t.settings.availableHint,
      ),
    ),
  ];
}

// The language and the look are the window's own settings: they are not
// in pvm's config, and choosing them runs no command.
function general(): Child[] {
  const lang = select(
    [
      { value: "system", label: t.settings.followSystem },
      { value: "en", label: "English" },
      { value: "zh-CN", label: "简体中文" },
    ],
    choice(),
    { id: "settings-language", "data-key": "settings:language", onchange: () => choose(lang.value as Choice) },
  );
  const look = select(
    [
      { value: "system", label: t.settings.followSystem },
      { value: "light", label: t.settings.light },
      { value: "dark", label: t.settings.dark },
    ],
    theme(),
    { id: "settings-theme", "data-key": "settings:theme", onchange: () => chooseTheme(look.value as Theme) },
  );
  const anim = select(
    [
      { value: "system", label: t.settings.followSystem },
      { value: "reduce", label: t.settings.motionReduce },
      { value: "full", label: t.settings.motionFull },
    ],
    motion(),
    { id: "settings-motion", "data-key": "settings:motion", onchange: () => chooseMotion(anim.value as Motion) },
  );
  return section(t.settings.general, row(t.settings.language, t.settings.languageHint, lang), row(t.settings.themeLabel, "", look), row(t.settings.motion, t.settings.motionHint, anim));
}

function appsPanel(): Child[] {
  const when = select(
    [
      { value: "start", label: t.settings.whenStart },
      { value: "ask", label: t.settings.whenAsk },
    ],
    whenStopped(),
    { id: "settings-when-stopped", "data-key": "settings:when-stopped", onchange: () => chooseWhenStopped(when.value as WhenStopped) },
  );
  return section(t.settings.apps, row(t.settings.whenLabel, t.settings.whenHint, when));
}

function about(): Child[] {
  const st = data.state!;
  const mismatch = st.daemon_version !== "" && st.app_version !== st.daemon_version;
  const value = (text: string): HTMLElement => (text === "" ? h("span", { class: "muted" }, t.settings.unknown) : mono(text));
  const accelerators: Record<string, string> = { whpx: t.settings.whpx, hvf: t.settings.hvf, kvm: t.settings.kvm, tcg: t.settings.tcg };
  const accelerator = accelerators[st.accel] ?? "";
  return [
    h("h2", { class: "h2" }, t.settings.about),
    mismatch && callout("warn", "alert", ...t.settings.versions(st.app_version, st.daemon_version, mono("pvm upgrade"))),
    st.tcg_fallback > 0 && callout("warn", "alert", t.settings.fallback(st.tcg_fallback)),
    h(
      "div",
      { class: "panel panel--pad" },
      h(
        "dl",
        { class: "kv" },
        h("dt", { lang: "en" }, "PVM Desktop"),
        h(
          "dd",
          null,
          value(st.app_version),
          data.upgrade !== "" && badge(t.settings.newer(data.upgrade), "accent", icon("sparkle")),
        ),
        h("dt", null, t.settings.daemon),
        h("dd", null, value(st.daemon_version), mismatch && badge(t.settings.differs, "warn")),
        h("dt", { lang: "en" }, t.qemu.label),
        h(
          "dd",
          null,
          st.qemu.default === "" ? h("span", { class: "muted" }, t.qemu.none) : mono(st.qemu.default),
          h("button", { type: "button", class: "linkbtn", "data-key": "settings:qemu", onclick: () => nav.go("qemu") }, t.settings.toQemu),
        ),
        h("dt", null, t.settings.accelerator),
        h("dd", null, st.accel === "" ? value("") : tag(st.accel), accelerator !== "" && h("span", { class: "muted" }, accelerator), st.accel === "tcg" && badge(t.settings.slow, "warn")),
        h("dt", null, t.settings.dataFolder),
        h(
          "dd",
          null,
          value(st.data_dir),
          st.data_dir !== "" && button(t.settings.open, () => void backend().OpenDataFolder().catch((e) => toast(t.settings.openFailed, errorText(e))), { size: "sm", kind: "ghost", key: "settings:folder" }),
        ),
      ),
    ),
  ];
}

// The page and its sections stay; each section is drawn again only when
// what it shows changes, so the page keeps where it is scrolled to and a
// control that did not change keeps the focus.
const head = h("header", { class: "page-head" });
const notice = h("div");
const generalBox = h("section", { class: "section" });
const signInBox = h("section", { class: "section" });
const appsBox = h("section", { class: "section" });
const explorerBox = h("section", { class: "section" });
const advancedBox = h("section", { class: "section" });
const updatesBox = h("section", { class: "section" });
const aboutBox = h("section", { class: "section" });
const page = h("div", { class: "page page--measure" }, head, h("div", { class: "page-body" }, notice, generalBox, signInBox, appsBox, explorerBox, advancedBox, updatesBox, aboutBox));

export function render(): HTMLElement {
  const s = data.settings;
  const st = data.state;
  const error = data.errors.settings ?? "";
  const working = busy.has("settings");
  redraw(head, null, () => [h("div", null, h("h1", { class: "page-title" }, t.settings.title))]);
  part(notice, error, () => [error !== "" && banner(t.settings.readError, error)]);
  part(generalBox, [choice(), theme(), motion()], general);
  part(signInBox, [s && [s.daemon_at_login, s.app_at_login, s.daemon_at_login_old, s.power], error !== "", working, powerScheduling()], () => (s ? signIn(s) : [error === "" && loading()]));
  part(appsBox, whenStopped(), appsPanel);
  // only Windows has the Explorer entry
  const explorerShown = s !== null && st?.explorer_menu_supported === true;
  part(explorerBox, [explorerShown, s?.explorer_menu, s?.host_gpu, (data.vms ?? []).filter((vm) => vm.state === "ready" && vm.virgl).map((vm) => vm.name), working], () => (explorerShown ? explorer(s) : []));
  part(advancedBox, [s?.default_vm, (data.vms ?? []).map((vm) => vm.name), working], () => (s ? [fold("settings:advanced", t.settings.advanced, t.settings.defaultVm, [h("div", { class: "panel" }, ...defaultVM(s))])] : []));
  if (!upgradeRead && st) {
    readUpgrade();
  }
  part(updatesBox, st && [st.app_version, upgrade, upgradeError, busy.has("settings:upgrade")], () => (st ? updates() : []));
  part(
    aboutBox,
    st && [st.app_version, st.daemon_version, st.accel, st.tcg_fallback, st.data_dir, st.qemu.default, data.upgrade],
    () => (st ? about() : []),
  );
  return page;
}

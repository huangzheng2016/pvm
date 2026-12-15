import { backend, errorText, type Settings } from "./api";
import { badge, banner, button, callout, command, fold, h, loading, mono, select, tag, type Child } from "./dom";
import { choice, choose, t, type Choice } from "./i18n";
import { icon } from "./icons";
import { powerScheduling } from "./shell";
import { act, busy, data, nav, toast } from "./store";
import { chooseMotion, chooseTheme, chooseWhenStopped, motion, theme, whenStopped, type Motion, type Theme, type WhenStopped } from "./theme";

// A section is a titled group of rows, as on the VM's Advanced tab.
const section = (title: string, ...rows: Child[]): HTMLElement =>
  h("section", { class: "section" }, h("h2", { class: "h2" }, title), h("div", { class: "panel" }, ...rows));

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

function signIn(s: Settings): HTMLElement {
  return section(
    t.settings.signIn,
    toggle("settings-daemon-login", t.settings.daemonAtLogin, t.settings.daemonAtLoginHint, s.daemon_at_login, (on) => void act(["settings"], () => backend().SetDaemonAtLogin(on))),
    toggle("settings-app-login", t.settings.appAtLogin, t.settings.appAtLoginHint, s.app_at_login, (on) => void act(["settings"], () => backend().SetAppAtLogin(on))),
    ...(s.daemon_at_login_old ? [h("div", { class: "panel-notes" }, callout("info", "note", t.settings.daemonTaskOld))] : []),
    ...(powerScheduling() ? [toggle("settings-power", t.settings.power, t.settings.powerHint, s.power === "auto", (on) => void act(["settings"], () => backend().SetPower(on ? "auto" : "off")))] : []),
  );
}

// The language and the look are the window's own settings: they are not
// in pvm's config, and choosing them runs no command.
function general(): HTMLElement {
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

function appsPanel(): HTMLElement {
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

function about(): HTMLElement {
  const st = data.state!;
  const mismatch = st.daemon_version !== "" && st.app_version !== st.daemon_version;
  const value = (text: string): HTMLElement => (text === "" ? h("span", { class: "muted" }, t.settings.unknown) : mono(text));
  const accelerators: Record<string, string> = { whpx: t.settings.whpx, hvf: t.settings.hvf, kvm: t.settings.kvm, tcg: t.settings.tcg };
  const accelerator = accelerators[st.accel] ?? "";
  return h(
    "section",
    { class: "section" },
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
          button(t.settings.checkUpgrade, () => void act(["settings:upgrade"], () => backend().CheckForUpgrade()), {
            size: "sm",
            kind: "ghost",
            icon: "refresh",
            disabled: busy.has("settings:upgrade"),
            key: "settings:upgrade",
          }),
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
      data.upgrade !== "" && h("div", { class: "panel-notes" }, h("div", { class: "upgrade-note" }, h("p", { class: "hint" }, t.settings.upgradeHow), command("pvm upgrade"))),
    ),
  );
}

export function render(): HTMLElement {
  const s = data.settings;
  const error = data.errors.settings ?? "";
  return h(
    "div",
    { class: "page page--measure" },
    h("header", { class: "page-head" }, h("div", null, h("h1", { class: "page-title" }, t.settings.title))),
    h(
      "div",
      { class: "page-body" },
      error !== "" && banner(t.settings.readError, error),
      general(),
      s ? signIn(s) : error === "" && loading(),
      appsPanel(),
      s && h("section", { class: "section" }, fold("settings:advanced", t.settings.advanced, t.settings.defaultVm, [h("div", { class: "panel" }, ...defaultVM(s))])),
      data.state && about(),
    ),
  );
}

import { backend, errorText, type AppConfig, type AppPlugin, type AppRecommended, type CatalogApp, type CreateRequest, type Exit, type QEMUBuild, type Task, type VM } from "./api";
import {
  badge,
  banner,
  button,
  callout,
  contextMenu,
  dialog,
  empty,
  field,
  fold,
  focusKey,
  groupedSelect,
  h,
  iconButton,
  input,
  keyed,
  loading,
  mono,
  moreButton,
  redraw,
  select,
  setFieldError,
  since,
  stagger,
  tag,
  type Child,
  type MenuItem,
  type OptionGroup,
} from "./dom";
import type { Part } from "./en";
import { t } from "./i18n";
import { icon, type IconName } from "./icons";
import { ensureXpra } from "./launch";
import * as prefs from "./prefs";
import { cpuControl, limits, number, outside, renderControl, scaleControl, type RenderControl } from "./resources";
import { act, actStart, appSettingsSaved, busy, createForm, data, memory, nav, onlyFollowed, toast, type Outcome } from "./store";

export const stateKind = { stopped: "", starting: "info", ready: "ok", failed: "danger" } as const;

// The stages a starting VM goes through, as the daemon names them.
export const stageNames = ["boot", "provision", "ssh", "agent"];

// stageBars draws where a starting VM is: one bar per stage, with the
// names under them where there is room. A stage the list does not know
// draws nothing.
export function stageBars(stage: string, named = false): HTMLElement | null {
  const at = stageNames.indexOf(stage);
  if (at < 0) {
    return null;
  }
  return h(
    "span",
    {
      class: named ? "stages stages--labeled grow" : "stages",
      role: "img",
      "aria-label": t.common.stage(at + 1, stageNames.length, stage),
      "data-tip": named ? undefined : stageNames.join(", "),
    },
    ...stageNames.map((name, i) => h("span", { class: "stage", "data-state": i < at ? "done" : i === at ? "active" : "todo" }, named && name)),
  );
}

// routeChoices are where a route can go, in groups: the exits, the exit
// groups, the rule groups and the routes pvm has by itself. follow adds
// "follow the default exit", for a VM. ruleGroups false leaves the rule
// groups out, as for a rule, which never names one. skip leaves out one
// name, such as the one being removed.
export function routeChoices(opts: { follow?: boolean; ruleGroups?: boolean; skip?: string } = {}): OptionGroup[] {
  const keep = (name: string): boolean => name !== opts.skip;
  return [
    { label: t.routes.exits, options: (data.exits ?? []).filter((e) => keep(e.name)).map((e) => ({ value: e.name, label: e.name + " · " + kindName(e) })) },
    { label: t.routes.exitGroups, options: (data.exitGroups ?? []).filter((g) => keep(g.name)).map((g) => ({ value: g.name, label: g.name + " · " + g.members.join(" → ") })) },
    ...(opts.ruleGroups === false
      ? []
      : [{ label: t.routes.ruleGroups, options: (data.routeGroups ?? []).filter((g) => keep(g.name)).map((g) => ({ value: g.name, label: g.name + " · " + t.routes.ruleCount(g.rules.length) })) }]),
    {
      label: t.routes.builtin,
      options: [
        ...(opts.follow ? [{ value: "default", label: t.common.followDefault(t.common.exitName(data.defaultExit ?? "")) }] : []),
        { value: "direct", label: t.common.exitName("direct") },
        { value: "noexit", label: t.common.exitName("noexit") },
      ],
    },
  ];
}

// choicesIn lists the choices of groups, to look a value up among them.
export const choicesIn = (groups: OptionGroup[]): { value: string; label: string }[] => groups.flatMap((g) => g.options);

// qemuName is a build as the lists name it: a project build by its tag.
export function qemuName(b: QEMUBuild): string {
  return b.source === "project" ? "QEMU " + b.id : b.label;
}

export function kindName(exit: Exit): string {
  return exit.kind === "warp" ? t.exits.warp : exit.kind === "mihomo" ? t.exits.mihomo : t.exits.agent;
}

export function exitDialog(vm: { name: string; exit: string; exit_own: boolean }): void {
  const name = vm.name;
  const current = vm.exit_own ? vm.exit : "default";
  const choices = routeChoices({ follow: true });
  const gone = !choicesIn(choices).some((c) => c.value === current);
  const via = groupedSelect(choices, gone ? "default" : current);
  dialog({
    title: t.vms.exitTitle(mono(name)),
    text: t.vms.exitNow(gone ? h("span", null, t.vms.exitRemoved(current)) : mono(vm.exit_own ? vm.exit : t.common.followDefault(vm.exit))),
    content: [
      gone && callout("danger", "alert", t.vms.exitGone(current, name)),
      field(t.vms.exitLabel, via, t.vms.exitHint),
      callout("warn", "note", t.vms.exitRestart(name)),
    ],
    submit: t.vms.exitSubmit,
    submitState: () => ({ disabled: via.value === current }),
    onSubmit: () => void act(["vm:" + name], () => backend().SetVMExit(name, via.value, true)),
  });
}

// perfMark and compatMark name a VM's CPU profile under WHPX: PerfVM, in
// magenta and never translated, or the compatible CPU.
export const perfMark = (): HTMLElement => h("span", { class: "badge badge--perf", lang: "en", title: t.vms.perfTip }, "PerfVM");
// powerMark shows how a running VM is scheduled: performance or
// efficiency, with why on hover; nothing when it runs at full speed.
export function powerMark(vm: VM): HTMLElement | null {
  if (vm.power !== "perf" && vm.power !== "eco") {
    return null;
  }
  const why = t.vms.powerWhy[vm.power_reason as keyof typeof t.vms.powerWhy] ?? vm.power_reason;
  const el = badge(vm.power === "perf" ? t.vms.powerPerf : t.vms.powerEco, vm.power === "perf" ? "accent" : "ok");
  el.title = why;
  return el;
}

export const compatMark = (): HTMLElement => h("span", { class: "badge", title: t.vms.perfNo }, t.vms.compat);

// cpuNote says what build gives a VM under WHPX: PerfVM on a build this
// pvm validated for it, unless config.yaml sets perfvm: off.
export function cpuNote(build: QEMUBuild | undefined): [HTMLElement, string] {
  if (build?.perfvm && !data.state?.perfvm_off) {
    return [perfMark(), t.vms.perfYes];
  }
  return [compatMark(), build?.perfvm ? t.vms.perfOff : t.vms.perfNo];
}

// QEMUControls pick the build a VM runs on, in the Change QEMU dialog and
// on the Create page. "default" follows the default build. Under WHPX a
// note says whether the chosen build makes the VM a PerfVM; elsewhere a VM
// already has the host's CPU.
export interface QEMUControls {
  build: HTMLSelectElement;
  el: HTMLElement;
  load(builds: QEMUBuild[], build: string): void;
  label(): void;
  perfvm(): boolean;
}

export function qemuControls(): QEMUControls {
  const build = select([], "default");
  const cpuTitle = h("span", { class: "label" });
  const cpuText = h("div", { class: "hint" });
  const cpuField = h("div", { class: "field" }, cpuTitle, cpuText);
  const el = h("div", { class: "slot" });
  let builds: QEMUBuild[] = [];
  const chosen = () => (build.value === "default" ? builds.find((b) => b.default) : builds.find((b) => b.id === build.value));
  const whpx = () => data.state?.accel === "whpx";
  const sync = () => {
    cpuField.hidden = !whpx();
    const [mark, text] = cpuNote(chosen());
    cpuText.replaceChildren(mark, " ", text);
  };
  build.addEventListener("input", sync);
  const options = () => {
    const def = builds.find((b) => b.default);
    return [{ value: "default", label: t.vms.qemuDefault(def?.id ?? "") }, ...builds.map((b) => ({ value: b.id, label: qemuName(b) }))];
  };
  const c: QEMUControls = {
    build,
    el,
    load(list, id) {
      builds = list;
      build.replaceChildren(...options().map((o) => h("option", { value: o.value }, o.label)));
      // a pin to a build that is gone still shows, so the dialog says so
      if (id !== "default" && !list.some((b) => b.id === id)) {
        build.append(h("option", { value: id }, id));
      }
      build.value = id;
      sync();
    },
    label() {
      const now = build.value;
      build.replaceChildren(...options().map((o) => h("option", { value: o.value }, o.label)));
      build.value = now;
      cpuTitle.textContent = t.vms.cpuTitle;
      el.replaceChildren(field(t.vms.qemuBuild, build), cpuField);
      sync();
    },
    perfvm: () => whpx() && !data.state?.perfvm_off && (chosen()?.perfvm ?? false),
  };
  c.label();
  return c;
}

// qemuDialog reads the registered builds first; a running VM restarts to
// take the change, as it does for a resize.
export function qemuDialog(vm: VM): void {
  const running = vm.state !== "stopped";
  const q = qemuControls();
  const slot = h("div", { class: "slot" }, loading());
  let loaded = false;
  const now = vm.qemu === "" ? "default" : vm.qemu;
  const d = dialog({
    title: t.vms.qemuTitle(mono(vm.name)),
    text: [t.vms.qemuText],
    content: [running && callout("warn", "note", t.vms.qemuRestart(vm.name)), slot],
    submit: running ? t.vms.qemuRestartSubmit : t.vms.qemuSubmit,
    submitState: () => ({ disabled: !loaded || q.build.value === now }),
    onSubmit: () => void act(["vm:" + vm.name], () => backend().SetVMQEMU(vm.name, q.build.value, running)),
  });
  backend()
    .QEMUBuilds()
    .then(
      (builds) => {
        q.load(builds, now);
        loaded = true;
        slot.replaceChildren(q.el);
        q.build.dispatchEvent(new Event("input", { bubbles: true }));
      },
      (e) => {
        slot.replaceChildren();
        d.fail(t.vms.qemuError + errorText(e));
      },
    );
}

// The settings chosen from a list; render_cpus is a number and scale a
// slider of its own.
export type ChoiceSetting = Exclude<keyof AppConfig, "render_cpus" | "scale" | ReadOnly>;
// what AppSettings reports but `pvm app config` does not set
type ReadOnly = "motion_mode" | "virgl" | "virgl_next" | "virgl_off_next" | "virgl_ok" | "running_apps";

// appConfigChoices are the values `pvm app config` takes.
export function appConfigChoices(): Record<ChoiceSetting, { value: string; label: string }[]> {
  const c = t.appConfig;
  return {
    clipboard: [{ value: "off", label: c.off }, { value: "to-guest", label: c.toGuest }, { value: "to-host", label: c.toHost }, { value: "both", label: c.both }],
    drop: [{ value: "off", label: c.off }, { value: "on", label: c.dropOn }],
    notifications: [{ value: "off", label: c.off }, { value: "on", label: c.notificationsOn }],
    audio: [{ value: "out", label: c.audioOut }, { value: "both", label: c.audioBoth }, { value: "off", label: c.off }],
    audio_silence: [{ value: "skip", label: c.silenceSkip }, { value: "send", label: c.silenceSend }],
    keyring: [{ value: "off", label: c.keyringOff }, { value: "host", label: c.keyringHost }],
    passkeys: [{ value: "off", label: c.off }, { value: "host", label: c.passkeysHost }],
    gpu: [{ value: "off", label: c.gpuOff }, { value: "gl", label: c.gpuGl }],
    motion: [
      { value: "default", label: c.motionDefault },
      { value: "system", label: c.motionSystem },
      { value: "reduce", label: c.motionReduce },
      { value: "full", label: c.motionFull },
    ],
    touch: [
      { value: "scroll", label: c.touchScroll },
      { value: "mouse", label: c.touchMouse },
      { value: "off", label: c.off },
    ],
  };
}

// The app settings of a VM that `pvm app config` has not been run for:
// the Create form sends only what differs from them.
export const newAppConfig: AppConfig = {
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
  motion_mode: "",
  virgl: false,
  virgl_next: false,
  virgl_off_next: false,
  virgl_ok: false,
  running_apps: 0,
};

export type Setting = Exclude<keyof AppConfig, ReadOnly>;

// When a change takes effect: at once, for programs started afterwards,
// or at the next start of an app.
type When = "now" | "later" | "next";

// The groups of App settings in the order they show, each with its
// settings in order. A new setting of `pvm app config` takes a place here,
// a line in settingSpecs, a control in appSettingsForm and its words in
// en.ts and zh.ts.
export type SettingGroup = "interaction" | "performance" | "security";
const settingGroups: [SettingGroup, Setting[]][] = [
  ["interaction", ["clipboard", "drop", "notifications", "audio", "touch"]],
  ["performance", ["scale", "gpu", "motion", "render_cpus", "audio_silence"]],
  ["security", ["keyring", "passkeys"]],
];

interface SettingSpec {
  name: () => string;
  // hint is the long explanation, shown on request.
  hint?: () => string;
  when: When;
  // effect says, once the setting is changed, when that applies.
  effect: () => string;
}

const settingSpecs: Record<Setting, SettingSpec> = {
  clipboard: { name: () => t.appConfig.clipboard, when: "now", effect: () => t.appConfig.effectReconnect },
  drop: { name: () => t.appConfig.drop, when: "now", effect: () => t.appConfig.effectNow },
  // open windows reconnect to start or stop the bridge to this computer's
  // notifications
  notifications: { name: () => t.appConfig.notifications, hint: () => t.appConfig.notificationsHint, when: "now", effect: () => t.appConfig.effectReconnect },
  audio: { name: () => t.appConfig.audio, when: "now", effect: () => t.appConfig.effectNow },
  scale: { name: () => t.appConfig.scale, hint: () => t.appConfig.scaleHint, when: "now", effect: () => t.appConfig.effectScale },
  render_cpus: { name: () => t.appConfig.renderCpus, hint: () => t.appConfig.renderCpusHint, when: "later", effect: () => t.appConfig.effectLater },
  audio_silence: { name: () => t.appConfig.audioSilence, hint: () => t.appConfig.audioSilenceHint, when: "now", effect: () => t.appConfig.effectReconnect },
  keyring: { name: () => t.appConfig.keyring, hint: () => t.appConfig.keyringHint, when: "next", effect: () => t.appConfig.effectNext },
  // the daemon plugs the virtual security key in or out of the running VM
  passkeys: { name: () => t.appConfig.passkeys, hint: () => t.appConfig.passkeysHint, when: "now", effect: () => t.appConfig.effectNow },
  gpu: { name: () => t.appConfig.gpu, hint: () => t.appConfig.gpuHint, when: "later", effect: () => t.appConfig.effectLater },
  motion: { name: () => t.appConfig.motion, hint: () => t.appConfig.motionHint, when: "later", effect: () => t.appConfig.effectLater },
  touch: { name: () => t.appConfig.touch, hint: () => t.appConfig.touchHint, when: "now", effect: () => t.appConfig.effectReconnect },
};

const whenText = (when: When): string => (when === "now" ? t.appConfig.whenNow : when === "later" ? t.appConfig.whenLater : t.appConfig.whenNext);
const groupName = (group: SettingGroup): string => t.appConfig[group];

// A control of one setting, whatever its kind.
interface SettingControl {
  // id is the control a label is for.
  id: string;
  // body is the control as it shows, with what is drawn with it.
  body: HTMLElement;
  value(): string;
  load(value: string): void;
  // sends is what Apply sends against what the VM has: "" leaves it.
  sends(now: string): string;
  // said puts a value into the words the control shows it with.
  said(value: string): string;
  label(): void;
}

function choiceControl(prefix: string, key: ChoiceSetting): SettingControl {
  const el = select([], newAppConfig[key], { id: prefix + "-" + key, "data-key": prefix + ":" + key });
  const choices = () => appConfigChoices()[key];
  // the words change with the language; the choice stays
  const fill = () => {
    const chosen = el.options.length === 0 ? newAppConfig[key] : el.value;
    el.replaceChildren(...choices().map((o) => h("option", { value: o.value }, o.label)));
    el.value = chosen;
  };
  fill();
  return {
    id: el.id,
    body: el,
    value: () => el.value,
    load: (value) => (el.value = value),
    sends: (now) => (el.value === now ? "" : el.value),
    said: (value) => choices().find((o) => o.value === value)?.label ?? value,
    label: fill,
  };
}

export interface AppSettingsForm {
  // groups are laid out by the caller, as its room allows.
  groups: Record<SettingGroup, HTMLElement>;
  // rows are the settings one by one, for settingRows.
  rows: Record<Setting, HTMLElement>;
  // render is the renderer slider, which ends at the VM's vCPUs.
  render: RenderControl;
  // load shows the settings of a VM, or the ones a new VM gets.
  load(config: AppConfig): void;
  value(key: Setting): string;
  // set puts one setting to a value, as a choice made elsewhere on the
  // page does.
  set(key: Setting, value: string): void;
  // change holds what differs from what was loaded, "" for the rest: the
  // renderer CPUs only once moved or typed, as a stored number above the
  // VM's vCPUs shows at the end of the slider.
  change(): AppConfig;
  changes(): number;
  label(): void;
  focus(): void;
}

// appSettingsForm builds the App settings in their groups. live is for a
// VM that exists: each setting says when a change applies, and a changed
// one what it was and what the change does.
export function appSettingsForm(prefix: string, opts: { live: boolean; vm?: string }): AppSettingsForm {
  const render = renderControl(prefix + ":render");
  const scale = scaleControl(prefix + ":scale");
  const controls: Record<Setting, SettingControl> = {
    clipboard: choiceControl(prefix, "clipboard"),
    drop: choiceControl(prefix, "drop"),
    notifications: choiceControl(prefix, "notifications"),
    audio: choiceControl(prefix, "audio"),
    audio_silence: choiceControl(prefix, "audio_silence"),
    keyring: choiceControl(prefix, "keyring"),
    passkeys: choiceControl(prefix, "passkeys"),
    gpu: choiceControl(prefix, "gpu"),
    motion: choiceControl(prefix, "motion"),
    touch: choiceControl(prefix, "touch"),
    render_cpus: {
      id: render.id,
      body: render.body,
      value: render.value,
      load: render.load,
      sends: (now) => (!render.touched() || render.bad() || render.value() === now ? "" : render.value()),
      said: (value) => (Number(value) === 0 ? t.appConfig.renderCpusAll : t.appConfig.renderCpusCount(Number(value))),
      label: render.label,
    },
    scale: {
      id: scale.id,
      body: scale.body,
      value: scale.value,
      load: scale.load,
      sends: (now) => (scale.value() === now ? "" : scale.value()),
      said: (value) => t.appConfig.scaleOf(value),
      label: scale.label,
    },
  };
  let now: AppConfig | null = null;

  const rows = settingGroups.flatMap(([, keys]) => keys).map((key) => {
    const spec = settingSpecs[key];
    const control = controls[key];
    const id = control.id;
    const name = h("label", { class: "label", for: id });
    const hint = spec.hint && h("p", { class: "hint opt-hint", id: id + "-hint", hidden: true });
    // the long explanation opens on request, under the control
    let help: HTMLButtonElement | undefined;
    if (hint) {
      const button = iconButton(
        "info",
        "",
        () => {
          hint.hidden = !hint.hidden;
          button.setAttribute("aria-expanded", String(!hint.hidden));
        },
        { small: true, key: prefix + ":" + key + ":help" },
      );
      button.classList.add("opt-help");
      button.setAttribute("aria-expanded", "false");
      button.setAttribute("aria-controls", hint.id);
      help = button;
    }
    const when = opts.live && h("span", { class: "opt-when", id: id + "-when" }, icon("clock", "sm"), h("span"));
    const note = h("div", { class: "opt-note", id: id + "-note", "aria-live": "polite" });
    const el = h(
      "div",
      { class: "field opt", "data-setting": key },
      h("div", { class: "opt-head" }, name, help, when),
      control.body,
      h("p", { class: "field-error", role: "alert", id: id + "-error" }),
      hint,
      note,
    );
    // every control of the setting is described by its hint, when it
    // applies and what a change does
    const described = [id + "-error", hint && hint.id, when && when.id, note.id].filter(Boolean).join(" ");
    for (const c of control.body.matches("input, select") ? [control.body] : control.body.querySelectorAll("input, select")) {
      c.setAttribute("aria-describedby", described);
    }

    function draw(): void {
      const sends = now && opts.live ? control.sends(now[key]) : "";
      el.toggleAttribute("data-changed", sends !== "");
      if (when) {
        when.toggleAttribute("data-changed", sends !== "");
      }
      const was = now && sends !== "" ? t.appConfig.was(control.said(now[key])) : "";
      // leaving the kept keyring password signs apps out at the VM's next
      // start: the one change here that loses something
      const leaving = key === "keyring" && sends === "off";
      redraw(note, [sends, was], () => {
        if (sends === "") {
          return [];
        }
        if (leaving) {
          return [callout("warn", "note", was + t.common.gap + spec.effect() + t.common.gap + t.appConfig.keyringLeave(opts.vm ?? ""))];
        }
        // turned off, passkeys stay saved on this computer, unlike the
        // keyring's password, which apps then lose
        const more = key === "keyring" ? t.appConfig.keyringKeep : key === "passkeys" && sends === "off" ? t.appConfig.passkeysKept : "";
        return [h("p", null, was + t.common.gap + spec.effect() + (more !== "" ? t.common.gap + more : ""))];
      });
    }

    function label(): void {
      name.textContent = spec.name();
      if (hint && help) {
        hint.textContent = spec.hint?.() ?? "";
        help.setAttribute("aria-label", t.appConfig.about(spec.name()));
        help.dataset.tip = t.appConfig.about(spec.name());
      }
      if (when) {
        when.lastElementChild!.textContent = whenText(spec.when);
      }
      control.label();
      // the note is written in the language of the page
      delete note.dataset.shows;
      draw();
    }

    control.body.addEventListener("input", () => {
      const before = note.childElementCount;
      draw();
      // what a change does shows as it is made, also at the foot of a
      // body that scrolls
      if (note.childElementCount > before) {
        note.scrollIntoView({ block: "nearest" });
      }
    });
    label();
    return { key, el, draw, label };
  });

  const groups = Object.fromEntries(
    settingGroups.map(([group, keys]) => {
      const title = h("h3", { class: "opt-group-title", id: prefix + "-group-" + group });
      const el = h("section", { class: "opt-group", "aria-labelledby": title.id }, title, ...rows.filter((r) => keys.includes(r.key)).map((r) => r.el));
      return [group, el];
    }),
  ) as Record<SettingGroup, HTMLElement>;

  const form: AppSettingsForm = {
    groups,
    rows: Object.fromEntries(rows.map((r) => [r.key, r.el])) as unknown as Record<Setting, HTMLElement>,
    render,
    load(config) {
      now = config;
      for (const r of rows) {
        controls[r.key].load(config[r.key]);
        r.draw();
      }
    },
    value: (key) => controls[key].value(),
    set(key, value) {
      controls[key].load(value);
      rows.find((r) => r.key === key)?.draw();
    },
    change: () => Object.fromEntries(rows.map((r) => [r.key, now ? controls[r.key].sends(now[r.key]) : controls[r.key].value()])) as unknown as AppConfig,
    changes: () => rows.filter((r) => now !== null && controls[r.key].sends(now[r.key]) !== "").length,
    label() {
      for (const [group] of settingGroups) {
        groups[group].firstElementChild!.textContent = groupName(group);
      }
      rows.forEach((r) => r.label());
    },
    focus: () => controls.clipboard.body.focus(),
  };
  form.label();
  return form;
}

// configFlags are the flags `pvm app config` gets for a change, in the
// order the backend passes them.
export function configFlags(c: AppConfig): string[] {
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

// The settings a plugin may recommend, in the order App settings shows
// them.
const recommendable = ["clipboard", "drop", "notifications", "audio", "gpu", "keyring", "passkeys"] as const satisfies (keyof AppRecommended & Setting)[];
export interface Recommendation {
  setting: (typeof recommendable)[number];
  value: string;
  // apps are the names of the apps whose plugins recommend it
  apps: string[];
}

// recommendations gathers what the plugins of apps recommend: each setting
// once, at the value the first app that names it asks for.
export function recommendations(apps: Pick<AppPlugin, "name" | "recommended">[]): Recommendation[] {
  const out: Recommendation[] = [];
  for (const setting of recommendable) {
    for (const app of apps) {
      const value = app.recommended[setting];
      const had = out.find((r) => r.setting === setting);
      if (value === "" || (had && had.value !== value)) {
        continue;
      }
      if (had) {
        had.apps.push(app.name);
      } else {
        out.push({ setting, value, apps: [app.name] });
      }
    }
  }
  return out;
}

// recommendedChange is the change of App settings that takes recs and
// leaves the rest as it is.
export function recommendedChange(recs: Recommendation[]): AppConfig {
  const unchanged = Object.fromEntries(settingGroups.flatMap(([, keys]) => keys).map((k) => [k, ""]));
  return { ...newAppConfig, ...unchanged, ...Object.fromEntries(recs.map((r) => [r.setting, r.value])) };
}

// settingSaid is a setting of the choices and its value in words, as
// "Clipboard: Both ways".
export function settingSaid(setting: ChoiceSetting, value: string): string {
  return settingSpecs[setting].name() + ": " + (appConfigChoices()[setting].find((o) => o.value === value)?.label ?? value);
}

// recommendList says recs one by one: the setting, its value and, when
// several apps recommend, which.
export function recommendList(recs: Recommendation[]): HTMLElement {
  const several = new Set(recs.flatMap((r) => r.apps)).size > 1;
  return h(
    "ul",
    { class: "recommend-list" },
    ...recs.map((r) =>
      h(
        "li",
        null,
        h("span", null, settingSaid(r.setting, r.value)),
        several && h("span", { class: "hint", lang: "en" }, t.recommend.by(r.apps.join(t.exits.listSep))),
      ),
    ),
  );
}

// settingRows lays the App settings out as the prototype does: the common
// ones in rows, the rest folded under Advanced.
const common: Setting[] = ["clipboard", "drop", "notifications", "audio", "touch", "scale"];
const folded: Setting[] = ["gpu", "motion", "render_cpus", "audio_silence", "keyring", "passkeys"];
export function settingRows(form: AppSettingsForm, key: string): HTMLElement {
  return h(
    "div",
    { class: "setting-rows" },
    h("div", { class: "setrows" }, ...common.map((k) => form.rows[k])),
    fold(key + ":advanced", t.appConfig.advanced, t.appConfig.advancedHint, [h("div", { class: "setrows" }, ...folded.map((k) => form.rows[k]))], { flat: true }),
  );
}

// programCard is a catalog program to tick. The name and the description
// come from the catalog as they are.
export function programCard(app: CatalogApp, checked: boolean): { box: HTMLInputElement; el: HTMLElement } {
  const box = h("input", { type: "checkbox", value: app.id });
  box.checked = checked;
  const source = app.source === "official" ? t.catalog.official : app.source === "community" ? t.catalog.community : app.source;
  const el = h(
    "label",
    { class: "pick" },
    box,
    h(
      "span",
      { class: "pick-head" },
      h("span", { class: "pick-title", lang: "en" }, app.name),
      tag(app.window ? t.catalog.window : t.catalog.terminal),
      tag(source, app.source !== "official"),
    ),
    h("span", { class: "pick-desc", lang: "en" }, app.description),
  );
  return { box, el };
}

// How a VM takes an action that needs it running: at once, once the start
// it is in has ended, or after a start the user agrees to.
export type Readiness = "now" | "wait" | "start";

export const readiness = (vm: VM | undefined): Readiness => (vm?.state === "stopped" ? "start" : vm?.state === "starting" ? "wait" : "now");

export const strong = (name: string): HTMLElement => h("strong", { lang: "en" }, name);

// runIn runs an action that needs the VM running. A task that starts the
// VM first, or waits for it, is followed as a start is: the VM's row shows
// the stages, and Stop there ends the wait and with it the action.
export function runIn(vm: string, keys: string[], need: Readiness, call: (start: boolean) => Promise<Task>): void {
  if (!ensureXpra()) {
    return;
  }
  void (need === "now" ? act(keys, () => call(false)) : actStart(vm, () => call(true)));
}

// startDialog asks before a stopped VM starts for what was clicked. text
// names the VM and what opens once it is ready.
export function startDialog(vm: string, text: Part[], run: () => void): void {
  dialog({
    title: t.vms.startTitle(mono(vm)),
    content: [h("p", null, ...text), h("p", { class: "hint" }, t.vms.startNote)],
    submit: t.vms.startSubmit,
    submitIcon: "play",
    narrow: true,
    onSubmit: run,
  });
}

// openTerminal opens a terminal, and starts a stopped VM first once the
// user agrees; pvm ssh would ask in the console instead. The terminal
// opens only when the start ended with the VM ready.
export function openTerminal(vm: VM | undefined, name: string, text: () => Part[], open: () => Promise<void>): void {
  if (readiness(vm) !== "start") {
    void act([], open);
    return;
  }
  startDialog(name, text(), () =>
    void actStart(name, () => backend().StartVM(name)).then(({ task }) => {
      if (task?.ok) {
        void act([], open);
      }
    }),
  );
}

export interface AppDialogOptions {
  title: Child[];
  // text is a line under the title.
  text?: Child[];
  // need says whether the VM is started first, or is starting.
  need: Readiness;
  vm: string;
  run: (target: string) => void;
  // programs, when given, loads the one-click entries under the field.
  programs?: (list: HTMLElement, close: () => void) => void;
}

// appDialog asks for a command line or a URL. On a stopped VM it says that
// the VM starts first, so the one choice the user makes here is also the
// consent to start it: no second dialog asks again.
export function appDialog(o: AppDialogOptions): void {
  const target = input({ class: "input input--mono", placeholder: t.vms.runPlaceholder });
  const list = h("div");
  const d = dialog({
    title: o.title,
    text: o.text,
    content: [
      o.need === "start" && callout("info", "note", ...t.vms.startApp(strong(o.vm))),
      o.need === "wait" && callout("info", "note", ...t.vms.waitApp(strong(o.vm))),
      field(t.vms.runLabel, target, t.vms.runHint),
      o.programs && h("div", { class: "field" }, h("span", { class: "label", id: "installed-programs" }, t.vms.installed), list),
    ],
    submit: o.need === "start" ? t.vms.startSubmit : t.vms.open,
    submitIcon: o.need === "start" ? "play" : undefined,
    validate: () => {
      if (target.value.trim() !== "") {
        return true;
      }
      setFieldError(target, t.vms.runEmpty);
      return false;
    },
    onSubmit: () => o.run(target.value),
  });
  o.programs?.(list, d.close);
}

export function vmAppDialog(vm: VM): void {
  const need = readiness(vm);
  const run = (call: (start: boolean) => Promise<Task>) => runIn(vm.name, ["vm:" + vm.name], need, call);
  appDialog({
    title: t.vms.runTitle(mono(vm.name)),
    need,
    vm: vm.name,
    run: (target) => run((start) => backend().RunApp(vm.name, target, start)),
    // the list is the one kept by the daemon, so a stopped VM has it too
    programs: (list, close) => {
      list.replaceChildren(loading());
      backend()
        .InstalledApps(vm.name)
        .then(
          (apps) => {
            if (apps.length === 0) {
              list.replaceChildren(h("p", { class: "hint" }, t.vms.noneInstalled));
              return;
            }
            // a terminal program is listed, not started: it would start in
            // ~, and a workspace terminal starts in the folder it works on
            const entries = apps.map((app) =>
              !app.window
                ? h(
                    "div",
                    { class: "menu-item menu-item--static" },
                    icon("terminal"),
                    h("span", null, h("span", { lang: "en" }, app.name), h("small", null, t.vms.inTerminal)),
                  )
                : h(
                    "button",
                    {
                      type: "button",
                      class: "menu-item",
                      "data-tip": app.description,
                      onclick: () => {
                        close();
                        run((start) => backend().RunCatalogApp(vm.name, app.id, start));
                      },
                    },
                    icon("window"),
                    h("span", { lang: "en" }, app.name),
                  ),
            );
            list.replaceChildren(h("div", { class: "dialog-list", role: "group", "aria-labelledby": "installed-programs" }, ...entries));
          },
          (e) => list.replaceChildren(h("p", { class: "field-error", role: "alert" }, t.vms.installedError, h("span", { lang: "en" }, errorText(e)))),
        );
    },
  });
}

export function openFiles(vm: VM): void {
  const need = readiness(vm);
  const run = () => runIn(vm.name, ["vm:" + vm.name], need, (start) => backend().OpenFiles(vm.name, start));
  if (need === "start") {
    startDialog(vm.name, t.vms.startFiles(strong(vm.name)), run);
  } else {
    run();
  }
}

export function installDialog(vm: VM): void {
  const list = h("div", { class: "pick-grid pick-grid--stack", role: "group", "aria-labelledby": "dialog-title" }, loading());
  let boxes: HTMLInputElement[] = [];
  const chosen = () => boxes.filter((b) => b.checked).map((b) => b.value);
  // What the plugins of the apps ticked recommend that the VM's App
  // settings do not have yet. Taking it changes the settings at once,
  // whether or not the apps are installed then.
  const hint = h("div", { class: "slot", "aria-live": "polite" });
  let plugins: AppPlugin[] = [];
  let config: AppConfig | null = null;
  let applying = false;
  const showHint = (): void => {
    const recs = config ? recommendations(plugins.filter((p) => chosen().includes(p.id))).filter((r) => config?.[r.setting] !== r.value) : [];
    redraw(hint, [recs, applying], () =>
      recs.length === 0
        ? []
        : [
            callout(
              "info",
              "note",
              h("p", null, t.recommend.lead([...new Set(recs.flatMap((r) => r.apps))].join(t.exits.listSep))),
              recommendList(recs),
              button(
                t.recommend.apply,
                () => {
                  applying = true;
                  showHint();
                  void saveAppSettings(vm.name, config, recommendedChange(recs))
                    .then(() => backend().AppSettings(vm.name))
                    .then((c) => (config = c), () => {})
                    .finally(() => {
                      applying = false;
                      showHint();
                    });
                },
                { size: "sm", disabled: applying, key: "install:recommend" },
              ),
            ),
          ],
    );
  };
  list.addEventListener("change", showHint);
  void Promise.all([backend().AppPlugins(), backend().AppSettings(vm.name)]).then(
    ([p, c]) => {
      plugins = p;
      config = c;
      showHint();
    },
    // without them the dialog only installs
    () => {},
  );
  const d = dialog({
    title: t.vms.installTitle(mono(vm.name)),
    text: [t.vms.installText],
    content: [list, hint],
    submit: t.vms.installSubmit(0),
    submitState: () => ({ disabled: chosen().length === 0, label: t.vms.installSubmit(chosen().length) }),
    onSubmit: () => {
      const ids = chosen();
      void act(["vm:" + vm.name], () => backend().InstallApps(vm.name, ids));
    },
  });
  backend()
    .Catalog()
    .then(
      (catalog) => {
        const cards = catalog.map((app) => programCard(app, false));
        boxes = cards.map((c) => c.box);
        list.replaceChildren(...cards.map((c) => c.el));
        if (catalog.length === 0) {
          list.replaceChildren(h("p", { class: "hint" }, t.vms.catalogEmpty));
        }
      },
      (e) => {
        list.replaceChildren();
        d.fail(t.vms.catalogError + errorText(e));
      },
    );
}

// The settings are per VM and kept by the daemon, so the dialog reads
// them first and shows what is set now. The groups stand in two columns,
// so that every setting shows at once in the smallest window.
export function settingsDialog(vm: VM): void {
  const form = appSettingsForm("settings", { live: true, vm: vm.name });
  // the renderer slider ends at the VM's vCPUs
  form.render.setMost(vm.cpus);
  const fields = h("div", { class: "slot" }, loading());
  let loaded = false;
  let current: AppConfig | null = null;
  const d = dialog({
    title: t.vms.settingsTitle(mono(vm.name)),
    text: [t.vms.settingsText],
    content: [fields],
    submit: t.vms.apply,
    wide: true,
    // a number out of range counts as a change, so that submitting says why
    submitState: () => {
      const n = form.changes();
      return { disabled: !loaded || (n === 0 && !form.render.bad()), label: n > 0 ? t.vms.applyChanges(n) : t.vms.apply };
    },
    validate: () => {
      const bad = form.render.bad();
      setFieldError(form.render.num, bad ? t.appConfig.renderCpusRange(vm.cpus) : "");
      return !bad;
    },
    onSubmit: () => void saveAppSettings(vm.name, current, form.change()),
  });
  backend()
    .AppSettings(vm.name)
    .then(
      (config) => {
        form.load(config);
        current = config;
        loaded = true;
        fields.replaceChildren(settingRows(form, "settings"));
        form.focus();
      },
      (e) => {
        fields.replaceChildren();
        d.fail(t.vms.settingsError + errorText(e));
      },
    );
}

export function resizeDialog(vm: VM): void {
  const running = vm.state !== "stopped";
  const cpus = cpuControl("resize:cpus");
  cpus.set(vm.cpus);
  const mem = number({ min: limits.mem[0], max: limits.mem[1], value: vm.mem_mb });
  // the disk only grows
  const disk = number({ min: vm.disk_gb, max: limits.disk[1], value: vm.disk_gb });
  // memory and disk sit in one row and share the line under it
  const sizeError = h("p", { class: "field-error", role: "alert" });
  const wanted = () => ({ cpus: cpus.value(), mem_mb: Number(mem.value), disk_gb: Number(disk.value) });
  // the dialog has said that a running VM restarts
  const call = () => backend().ResizeVM(vm.name, wanted(), running);
  dialog({
    title: t.vms.resizeTitle(mono(vm.name)),
    text: [t.vms.resizeText],
    content: [
      running && callout("warn", "note", t.vms.resizeRestart(vm.name)),
      cpus.field,
      h(
        "div",
        { class: "form-grid form-grid--2" },
        field(t.resources.memory, mem),
        field(t.resources.disk, disk),
        h("div", { class: "field field--span field--tight" }, sizeError, h("p", { class: "hint" }, t.vms.diskGrows(vm.disk_gb))),
      ),
    ],
    submit: running ? t.vms.resizeRestartSubmit : t.vms.apply,
    submitState: () => {
      const w = wanted();
      return { disabled: w.cpus === vm.cpus && w.mem_mb === vm.mem_mb && w.disk_gb === vm.disk_gb };
    },
    validate: () => {
      const complaints: [HTMLInputElement, string][] = [
        [mem, outside(mem, ...limits.mem) ? t.resources.memoryRange(...limits.mem) : ""],
        [
          disk,
          !outside(disk, vm.disk_gb, limits.disk[1])
            ? ""
            : Number(disk.value) < vm.disk_gb && !outside(disk, ...limits.disk)
              ? t.vms.diskShrink(vm.disk_gb)
              : t.resources.diskRange(vm.disk_gb, limits.disk[1]),
        ],
      ];
      // the shared line says the first complaint, so that one is written last
      const bad = complaints.filter(([, text]) => text !== "");
      complaints.filter(([, text]) => text === "").forEach(([el]) => setFieldError(el, "", sizeError));
      bad.reverse().forEach(([el, text]) => setFieldError(el, text, sizeError));
      return bad.length === 0;
    },
    // a running VM is started again, and that wait can be ended from its row
    onSubmit: () => void (running ? actStart(vm.name, call) : act(["vm:" + vm.name], call)),
  });
}

export function deleteDialog(vm: VM): void {
  dialog({
    title: t.vms.deleteTitle(mono(vm.name)),
    content: [h("p", null, ...t.vms.deleteText(h("strong", { lang: "en" }, vm.name)))],
    submit: t.vms.deleteSubmit(vm.name),
    submitIcon: "trash",
    danger: true,
    narrow: true,
    onSubmit: () => void act(["vm:" + vm.name], () => backend().DeleteVM(vm.name, true)),
  });
}

// recoveryOf is what fits a VM that did not finish starting, as the
// daemon says: starting it again, or deleting it and creating it again.
// It is "" for a VM that needs neither, and while one starts.
export function recoveryOf(vm: VM): "" | "again" | "recreate" {
  if (vm.state !== "failed" && vm.state !== "stopped") {
    return "";
  }
  return vm.recovery === "recreate" ? "recreate" : vm.recovery === "" ? "" : "again";
}

// startAgain starts a VM that did not finish starting: a stopped one is
// started, one that still runs is stopped first.
export function startAgain(vm: VM): Promise<Outcome> {
  const b = backend();
  return actStart(vm.name, () => (vm.state === "stopped" || vm.recovery === "start" ? b.StartVM(vm.name) : b.RestartVM(vm.name)));
}

// recreateDialog deletes a VM and opens Create filled in with its
// settings. They are read before it asks: once the VM is gone, nothing
// holds them.
export function recreateDialog(vm: VM): void {
  const key = ["vm:" + vm.name];
  let request: CreateRequest | undefined;
  void act(key, async () => {
    request = await backend().CreateTemplate(vm.name);
  }).then(() => {
    const kept = request;
    if (!kept) {
      return;
    }
    dialog({
      title: t.vms.recreateTitle(mono(vm.name)),
      content: [
        h("p", null, ...t.vms.recreateText(strong(vm.name))),
        h("p", { class: "hint" }, t.vms.recreateKeeps(kept.image + " · " + t.vms.specs(kept.cpus, memory(kept.mem_mb), kept.disk_gb))),
      ],
      submit: t.vms.deleteSubmit(vm.name),
      submitIcon: "trash",
      danger: true,
      narrow: true,
      // the dialog stays until the VM is gone, and says why it is not
      onSubmit: async () => {
        const { task, error } = await act(key, () => backend().DeleteVM(vm.name, true), true);
        if (!task?.ok) {
          return error || task?.error || t.common.notRun;
        }
        createForm.prefill(kept);
        nav.go("create");
        return "";
      },
    });
  });
}

// status is what decides how a VM's row looks, besides the VM itself.
export function status(vm: VM): { working: boolean; waiting: boolean } {
  const working = busy.has("vm:" + vm.name);
  // a VM that is only being waited for can be stopped, looked at and
  // deleted, which ends the wait
  return { working, waiting: working && onlyFollowed(vm.name) && vm.state === "starting" };
}

// vmMenu is the menu of a VM, in its row, on its page and on a right click.
export function vmMenu(vm: VM, from: "list" | "page"): MenuItem[] {
  const key = ["vm:" + vm.name];
  const { working, waiting } = status(vm);
  const items: (MenuItem | false)[] = [
    from === "list" && { label: t.vms.detailsItem, icon: "server", action: () => nav.go("vm", vm.name) },
    { label: t.vms.runItem, icon: "window", action: () => vmAppDialog(vm), disabled: working },
    { label: t.vms.appSettings, icon: "sliders", action: () => settingsDialog(vm), disabled: waiting, divided: true },
    { label: t.vms.install, icon: "download", action: () => installDialog(vm), disabled: vm.state !== "ready" },
    { label: t.vms.resize, icon: "cpu", action: () => resizeDialog(vm), disabled: waiting },
    { label: t.vms.changeExit, icon: "globe", action: () => exitDialog(vm), disabled: waiting },
    { label: t.vms.snapshots, icon: "camera", action: () => nav.go("vm", vm.name, "snapshot") },
    { label: t.vms.changeQEMU, icon: "bolt", action: () => qemuDialog(vm), disabled: waiting },
    !vm.default && { label: t.vms.setDefault, icon: "star", action: () => void act(key, () => backend().SetDefaultVM(vm.name)), disabled: waiting },
    { label: t.vms.remove(vm.name), icon: "trash", action: () => deleteDialog(vm), danger: true, divided: true, disabled: vm.state === "starting" && !waiting },
  ];
  return items.filter((item): item is MenuItem => item !== false);
}

// vmStatus is the state of a VM in words, with how long it has run.
export function vmStatus(vm: VM): HTMLElement {
  switch (vm.state) {
    case "ready":
      return h(
        "span",
        { class: "vm-status" },
        h("span", { class: "vm-dot", "data-state": "ready", "aria-hidden": "true" }),
        t.vms.state.ready,
        vm.uptime_s > 0 && " · ",
        vm.uptime_s > 0 && since(Date.now() - vm.uptime_s * 1000, (s) => t.vms.up(t.common.uptime(s))),
      );
    case "starting":
      return h(
        "span",
        { class: "vm-status" },
        h("span", { class: "vm-dot", "data-state": "starting", "aria-hidden": "true" }),
        vm.stage !== "" ? t.vms.startingAt(vm.stage) : t.vms.state.starting,
        stageBars(vm.stage),
      );
    case "failed":
      return h("span", { class: "vm-status", "data-state": "failed" }, icon("alert", "sm"), t.vms.state.failed);
  }
  return h("span", { class: "vm-status" }, h("span", { class: "vm-dot", "aria-hidden": "true" }), t.vms.state.stopped);
}

// vmBuild is the build a VM runs on now: the one it was started with while
// it runs, else its pinned build or the default; next is the one it gets
// at its next start, "" when that is the same.
export function vmBuild(vm: VM): { now: string; next: string } {
  const next = vm.qemu !== "" ? vm.qemu : (data.state?.qemu.default ?? "");
  const now = vm.qemu_running !== "" ? vm.qemu_running : next;
  return { now, next: next !== now ? next : "" };
}

// vmMeta is a VM's image, size, exit and QEMU build on one wrapping line.
function vmMeta(vm: VM): HTMLElement {
  const { now: build, next } = vmBuild(vm);
  return h(
    "div",
    { class: "vm-meta" },
    h("span", null, icon("box", "sm"), h("span", { lang: "en" }, vm.image)),
    h("span", null, icon("cpu", "sm"), t.vms.specs(vm.cpus, memory(vm.mem_mb), vm.disk_gb)),
    h("span", null, icon("globe", "sm"), h("span", null, t.common.exitName(vm.exit) + (vm.exit_own ? "" : t.vms.defaultMark))),
    h(
      "span",
      null,
      icon("bolt", "sm"),
      h("span", { lang: "en" }, "QEMU " + (build || "-")),
      next !== "" && h("span", { class: "hint", title: t.vms.nextBuildTip }, " → " + next),
      vm.qemu_missing && badge(t.vms.qemuMissing, "danger"),
      data.state?.accel === "whpx" && vm.perfvm && h("span", null, " · ", h("span", { class: "perf-text", lang: "en", title: t.vms.perfTip }, "PerfVM")),
    ),
    powerMark(vm),
  );
}

function row(vm: VM): HTMLElement {
  const key = ["vm:" + vm.name];
  const { working, waiting } = status(vm);
  const locked = working && !waiting;
  const cards = layout === "cards";
  const k = (action: string) => "vm:" + vm.name + ":" + action;
  const title = h(
    "div",
    { class: "vm-title" },
    h(
      "h2",
      { class: "vm-name", lang: "en" },
      h("button", { type: "button", "data-key": k("open"), "aria-label": t.vms.details(vm.name), onclick: () => nav.go("vm", vm.name) }, vm.name),
    ),
    vm.default && badge(t.common.isDefault, "accent"),
    vmStatus(vm),
  );
  const actions = h(
    "div",
    { class: "vm-acts" },
    vm.state === "stopped"
      ? button(t.vms.start, () => void actStart(vm.name, () => backend().StartVM(vm.name)), { size: "sm", icon: "play", disabled: locked, key: k("power") })
      : button(t.vms.stop, () => void act(key, () => backend().StopVM(vm.name)), { size: "sm", icon: "stop", disabled: locked, key: k("power") }),
    // a stopped VM is started first, once the user agrees; a starting
    // one is waited for
    button(t.common.terminal, () => openTerminal(vm, vm.name, () => t.vms.startTerminal(strong(vm.name)), () => backend().OpenTerminal(vm.name)), {
      size: "sm",
      icon: "terminal",
      label: t.vms.terminalIn(vm.name),
      disabled: locked,
      key: k("terminal"),
    }),
    !cards && button(t.common.files, () => openFiles(vm), { size: "sm", icon: "files", label: t.vms.filesOf(vm.name), disabled: working, key: k("files") }),
    moreButton(t.common.moreFor(vm.name), vmMenu(vm, "list"), { disabled: locked, key: k("more") }),
  );
  // What a VM that did not finish starting says, and the one thing to do
  // about it. A stopped one that only needs a start has its Start button.
  const recovery = recoveryOf(vm);
  const fix =
    recovery === "recreate"
      ? button(t.vms.recreate, () => recreateDialog(vm), { size: "sm", disabled: locked, label: t.vms.recreateOf(vm.name), key: k("recover") })
      : recovery === "again" && vm.state === "failed"
        ? button(t.vms.startAgain, () => void startAgain(vm), { size: "sm", icon: "refresh", disabled: locked, label: t.vms.startAgainOf(vm.name), key: k("recover") })
        : null;
  // the first line says what failed; the VM's page has the rest
  const said = vm.state === "failed" ? h("span", { lang: "en" }, vm.hint.split("\n")[0]) : recovery === "recreate" ? h("span", null, t.vms.needsRecreate) : null;
  const note = (fix || (said && said.textContent !== "")) && h("div", { class: "vm-note", role: "status" }, icon("alert", "sm"), said, fix);
  const el = h(
    "article",
    { class: cards ? "vm-card" : "vm-row", "data-busy": locked ? "true" : undefined, "data-state": vm.state },
    locked && h("div", { class: "busybar", role: "progressbar", "aria-label": t.common.workingOn(vm.name) }),
    cards ? title : h("div", { class: "vm-main" }, title, vmMeta(vm)),
    cards && vmMeta(vm),
    cards && note,
    actions,
    !cards && note,
  );
  el.addEventListener("contextmenu", (e) => {
    if (!locked) {
      e.preventDefault();
      contextMenu(e, t.common.moreFor(vm.name), vmMenu(vm, "list"));
    }
  });
  // a click anywhere but on a control opens the details, as the name does;
  // the keyboard has the name's own button
  el.addEventListener("click", (e) => {
    const on = e.target instanceof Element ? e.target : null;
    if (on?.closest("button, a, input, select, textarea, [role=menu]") || (window.getSelection()?.toString() ?? "") !== "") {
      return;
    }
    nav.go("vm", vm.name);
  });
  return el;
}

// The list shows as rows or as cards; the choice is the window's own.
type Layout = "rows" | "cards";
let layout: Layout = prefs.load("vm-layout") === "cards" ? "cards" : "rows";

function layoutSwitch(): HTMLElement {
  const option = (value: Layout, name: IconName, label: string) =>
    h(
      "button",
      {
        type: "button",
        class: "seg-btn",
        "aria-pressed": String(layout === value),
        "aria-label": label,
        "data-tip": label,
        "data-key": "vms:layout:" + value,
        onclick: () => {
          layout = value;
          prefs.save("vm-layout", value === "rows" ? null : value);
          render();
          focusKey("vms:layout:" + value);
        },
      },
      icon(name),
    );
  return h("div", { class: "seg", role: "group", "aria-label": t.vms.layout }, option("rows", "rows", t.vms.rows), option("cards", "cards", t.vms.cards));
}

const head = h("header", { class: "page-head" });
const notice = h("div", { class: "slot" });
// jobsSlot holds the creates that did not finish, which jobs.ts draws.
export const jobsSlot = h("div", { class: "vm-jobs", hidden: true });
const rest = h("div", { class: "slot" });
const list = h("div", { class: "vm-list" });
const page = h("div", { class: "page" }, head, h("div", { class: "page-body" }, notice, jobsSlot, rest, list));

export function enter(): void {
  stagger(list);
}

export function render(): HTMLElement {
  const create = () => nav.go("create");
  const all = data.vms;
  const error = data.errors.vms ?? "";
  redraw(head, [all?.length, all?.filter((vm) => vm.state === "ready").length, layout], () => [
    h(
      "div",
      null,
      h("h1", { class: "page-title" }, t.vms.title),
      all && all.length > 0 && h("p", { class: "page-sub" }, t.vms.summary(all.length, all.filter((vm) => vm.state === "ready").length)),
    ),
    h(
      "div",
      { class: "page-actions" },
      all && all.length > 0 && layoutSwitch(),
      button(t.vms.create, create, { kind: "primary", icon: "plus", key: "vms:new" }),
    ),
  ]);
  redraw(notice, error, () => [error !== "" && banner(t.vms.readError, error)]);
  redraw(rest, [all === null, all?.length === 0, error !== ""], () => {
    if (!all) {
      return [error === "" && loading()];
    }
    return [
      all.length === 0 &&
        empty("server", t.vms.emptyTitle, t.vms.emptyText, button(t.vms.emptyAction, create, { kind: "primary", icon: "plus", key: "vms:first" })),
    ];
  });
  list.hidden = !all || all.length === 0;
  list.dataset.layout = layout;
  // a row is drawn again when what it shows changes, not as the uptime
  // grows: that counts on by itself
  keyed(
    list,
    all ?? [],
    (vm) => vm.name,
    (vm) => [{ ...vm, uptime_s: vm.uptime_s > 0 }, status(vm), layout, data.state?.qemu.default_label],
    row,
  );
  return page;
}

// saveAppSettings saves change for vm. GPU drawing on the VM's GPU needs
// the virgl GPU: without one, it first asks to give the VM one from its
// next start (Chromium apps draw in software until then), or says that
// its build or image lacks it. Switching back to software offers to turn
// off an active/scheduled virgl GPU at the next start.
export function saveAppSettings(vm: string, now: AppConfig | null, change: AppConfig): Promise<void> {
  const effectiveVirgl = now ? (now.virgl && !now.virgl_off_next) || now.virgl_next : false;
  const appLevelChanged = change.gpu !== "" || change.render_cpus !== "" || change.motion !== "";
  const save = (): Promise<void> =>
    act(["vm:" + vm], () => backend().ConfigureApps(vm, change)).then((o) => {
      appSettingsSaved(vm);
      if (o.error === undefined && o.task?.ok !== false && appLevelChanged && (now?.running_apps ?? 0) > 0) {
        toast(t.appConfig.restartAppsTitle, t.appConfig.restartAppsHint(vm));
      }
    });
  if (change.gpu === "off" && now && effectiveVirgl) {
    const turnOff = h("input", { type: "checkbox", id: "virgl-disable-check", checked: true });
    turnOff.checked = true;
    return new Promise((done) => {
      dialog({
        title: [t.appConfig.virglOffTitle(vm)],
        content: [
          h("p", null, t.appConfig.virglOffAsk(vm)),
          h("label", { class: "check", for: "virgl-disable-check" }, turnOff, h("span", null, t.appConfig.virglOffCheck(vm))),
        ],
        submit: t.appConfig.virglOffSave,
        narrow: true,
        onSubmit: () => {
          const first = turnOff.checked ? act(["vm:" + vm], () => backend().DisableVirgl(vm)) : Promise.resolve();
          void first.then(save).then(done);
        },
      });
    });
  }
  if (change.gpu !== "gl" || !now || effectiveVirgl) {
    return save();
  }
  return new Promise((done) => {
    dialog({
      title: [t.appConfig.virglTitle(vm)],
      content: now.virgl_ok ? [h("p", null, t.appConfig.virglAsk(vm))] : [callout("warn", "alert", t.appConfig.virglNone(vm))],
      submit: now.virgl_ok ? t.appConfig.virglYes : t.appConfig.virglSaveAnyway,
      narrow: true,
      onSubmit: () => {
        const first = now.virgl_ok ? act(["vm:" + vm], () => backend().EnableVirgl(vm)) : Promise.resolve();
        void first.then(save).then(done);
      },
    });
  });
}

// The Create page: a wizard of steps from the route to the internet to a
// review, then the create as it runs. The route picked first carries
// every download on the way and the VM itself from its first boot, so it
// has to pass a test before the wizard goes on. A preset of App settings
// goes straight to the review; Custom sets them in two steps of their own.

import { backend, errorText, type AppConfig, type AppPlugin, type AppSource, type CreateJob, type CreateRequest, type Image, type ImageRecord, type QEMUBuild, type QEMUPinned, type Task } from "./api";
import { badge, banner, button, callout, command, field, focusKey, fold, h, input, mono, part, redraw, spinner, tag, type Child } from "./dom";
import { addExitWizard } from "./exits";
import * as groups from "./groups";
import { onLanguage, t } from "./i18n";
import { icon, type IconName } from "./icons";
import * as jobs from "./jobs";
import { glyph, originName } from "./plugins";
import { stepTree, type Tree } from "./progress";
import { cpuControl, sizeControl } from "./resources";
import { act, actStart, busy, createForm, data, nav, onChange, refresh, toast } from "./store";
import * as tasks from "./tasks";
import { configFlags, kindName, newAppConfig, perfMark, qemuName, recommendList, recommendations, settingSaid, stageBars, type ChoiceSetting, type Recommendation } from "./vms";
import { when } from "./workspaces";

// The CLI's rules: vm.ValidateName and the user rule of vm.ValidateSpec.
const nameRule = /^[a-zA-Z][a-zA-Z0-9_-]{0,31}$/;
const userRule = /^[a-z_][a-z0-9_-]{0,31}$/;
// the disk slider ends here; the CLI takes more
const diskMost = 512;
// the memory slider leaves this much to the computer itself
const hostKeepsGB = 2;

type StepId = "exit" | "qemu" | "image" | "basics" | "apps" | "preset" | "function" | "security" | "review";
const allSteps: StepId[] = ["exit", "qemu", "image", "basics", "apps", "preset", "function", "security", "review"];
// the steps of Custom, which a preset skips
const ownSteps: StepId[] = ["function", "security"];

type Preset = "desktop" | "pvm" | "strict" | "custom";
const presetList: { preset: Preset; glyph: IconName }[] = [
  { preset: "desktop", glyph: "monitor" },
  { preset: "pvm", glyph: "shield" },
  { preset: "strict", glyph: "lock" },
  { preset: "custom", glyph: "sliders" },
];
// the settings a preset sets, in the order the cards say them
const presetKeys = ["clipboard", "drop", "notifications", "audio", "keyring", "passkeys", "gpu", "motion"] as const satisfies ChoiceSetting[];

let at: StepId = "exit";
// reached is the furthest step the wizard came to: the steps up to it open
// from the list of steps, as long as the ones before them let them through
let reached = 0;
// which way the last move went, for the step to slide in from that side
let motion: "next" | "back" | "" = "";
let preset: Preset = "pvm";
const flow = (): StepId[] => allSteps.filter((s) => preset === "custom" || !ownSteps.includes(s));

/* ---- the tasks the wizard runs: a test, the downloads and a sync ---- */

// Work is a task the wizard starts and follows. Its id is known once the
// task starts, so that Cancel can stop it at once.
interface Work {
  id: number;
  state: "running" | "done" | "failed" | "stopped";
  stopping: boolean;
  lines: string[];
  error: string;
  task: Task | null;
}

function start(title: string, call: () => Promise<Task>, then?: (w: Work) => void): Work {
  const work: Work = { id: 0, state: "running", stopping: false, lines: [], error: "", task: null };
  let unwatch = (): void => {};
  const found = tasks.whenStarted(title, (id) => {
    work.id = id;
    if (work.stopping) {
      void backend().StopTask(id).catch(() => {});
    }
    unwatch = tasks.watch(id, {
      update(task) {
        work.task = task;
        draw();
      },
      append(_step, line) {
        work.lines.push(line);
        draw();
      },
    });
    draw();
  });
  void act([], call, true).then((o) => {
    found();
    unwatch();
    work.task = o.task ?? work.task;
    work.state = o.task?.ok ? "done" : work.stopping ? "stopped" : "failed";
    work.error = o.error ?? o.task?.error ?? "";
    then?.(work);
    draw();
  });
  draw();
  return work;
}

// stop cancels work: the test or download ends at once.
function stop(work: Work | null | undefined): void {
  if (!work || work.state !== "running" || work.stopping) {
    return;
  }
  work.stopping = true;
  if (work.id !== 0) {
    void backend().StopTask(work.id).catch(() => {});
  }
  draw();
}

const running = (work: Work | null | undefined): boolean => work?.state === "running";

// logBox shows the lines of a task; syncLog adds the new ones.
const logBox = (): HTMLElement => h("div", { class: "term-body wiz-log", role: "log", tabindex: 0, lang: "en" });
function syncLog(el: HTMLElement, lines: string[]): void {
  if (el.childElementCount > lines.length) {
    el.replaceChildren();
  }
  const bottom = el.scrollHeight - el.scrollTop - el.clientHeight < 8;
  for (let i = el.childElementCount; i < lines.length; i++) {
    el.append(tasks.logLine(lines[i]));
  }
  if (bottom) {
    el.scrollTop = el.scrollHeight;
  }
}

// within draws part of a step again around the control that has the focus:
// a control drawn again in its place takes it back.
function within(el: HTMLElement, draw: () => void): void {
  const active = document.activeElement;
  const key = active instanceof HTMLElement && el.contains(active) ? active.dataset.key : undefined;
  draw();
  if (key !== undefined && !el.contains(document.activeElement)) {
    focusKey(key);
  }
}

/* ---- (a) the route to the internet ---- */

let via = "";
let check: { via: string; work: Work } | null = null;
let testShown = false;
const testLog = logBox();

const passed = (): boolean => check !== null && check.via === via && check.work.state === "done";
// resolved is the route via stands for: the default route's for default.
const resolved = (): string => (via === "default" ? (data.defaultExit ?? "") : via);

function pickVia(value: string): void {
  if (value === via) {
    return;
  }
  if (check && check.via !== value) {
    stop(check.work);
    check = null;
  }
  via = value;
  testShown = false;
  draw();
}

function testVia(): void {
  const target = via;
  if (target === "" || (check?.via === target && running(check.work))) {
    return;
  }
  testShown = false;
  testLog.replaceChildren();
  check = { via: target, work: start("Test exit " + target, () => backend().TestExit(target, false)) };
}

// testSummary says how a test that passed went: how many members or
// targets of a group answered, or how fast the route did.
function testSummary(work: Work): string {
  const w = t.create.wizard;
  for (const line of [...work.lines].reverse()) {
    const of = /(\d+) of (\d+) (?:member|target|node)/.exec(line);
    if (of) {
      return w.reachableOf(Number(of[1]), Number(of[2]));
    }
  }
  for (const line of work.lines) {
    const ms = /\bok\b\D*?(\d+)\s?ms/.exec(line) ?? /\btcp=(\d+)ms/.exec(line);
    if (ms) {
      return w.reachableMs(Number(ms[1]));
    }
  }
  return w.reachable;
}

interface Choice {
  value: string;
  name: string;
  sub: string;
  glyph: IconName;
  marks: Child[];
}

const kindGlyph = (kind: string): IconName => (kind === "warp" ? "cloud" : kind === "mihomo" ? "route" : "server");

// viaSections are the routes the VM can take, in groups. noexit is none
// of them: a create downloads.
function viaSections(): { title: string; list: Choice[] }[] {
  const w = t.create.wizard;
  const def = data.defaultExit ?? "";
  const mark = (name: string): Child[] => (name === def ? [badge(w.isDefault, "outline")] : []);
  const follow = def !== "" && def !== "noexit";
  const sections: { title: string; list: Choice[] }[] = [
    {
      title: w.defaultRoute,
      list: follow ? [{ value: "default", name: w.followDefault, sub: w.followDefaultNow(def === "direct" ? t.common.exitName("direct") : def), glyph: "star", marks: [] }] : [],
    },
    { title: t.routes.exits, list: (data.exits ?? []).map((e) => ({ value: e.name, name: e.name, sub: [kindName(e), e.endpoint].filter(Boolean).join(" · "), glyph: kindGlyph(e.kind), marks: mark(e.name) })) },
    {
      title: t.routes.exitGroups,
      list: (data.exitGroups ?? []).map((g) => ({
        value: g.name,
        name: g.name,
        sub: g.members.join(" → ") + (g.active !== "" ? " · " + w.activeNow(g.active) : ""),
        glyph: "layers",
        marks: mark(g.name),
      })),
    },
    { title: t.routes.ruleGroups, list: (data.routeGroups ?? []).map((g) => ({ value: g.name, name: g.name, sub: t.routes.ruleCount(g.rules.length), glyph: "rows", marks: mark(g.name) })) },
    { title: w.withoutExit, list: [{ value: "direct", name: t.common.exitName("direct"), sub: w.directText, glyph: "globe", marks: mark("direct") }] },
  ];
  return sections.filter((s) => s.list.length > 0);
}

// testRow is the test of the route picked, under its card.
function testRow(): HTMLElement {
  const w = t.create.wizard;
  const work = check?.via === via ? check.work : null;
  const state = work?.state ?? "untested";
  const text =
    state === "running"
      ? work?.stopping
        ? w.testStopping
        : w.testing
      : state === "done" && work
        ? testSummary(work)
        : state === "failed"
          ? w.unreachable
          : state === "stopped"
            ? w.testStopped
            : w.untested;
  const sign = state === "running" ? spinner(true) : icon(state === "done" ? "check" : state === "failed" ? "alert" : "info", "sm");
  return h(
    "div",
    { class: "choice-test", "data-state": state },
    h(
      "div",
      { class: "choice-test-line" },
      h("span", { class: "choice-test-sign", "aria-hidden": "true" }, sign),
      h("span", { class: "choice-test-text", role: "status" }, text),
      h(
        "span",
        { class: "row-gap" },
        state === "untested" && button(w.test, testVia, { kind: "primary", size: "sm", icon: "pulse", key: "create:test" }),
        state === "running" && button(t.common.cancel, () => stop(work), { size: "sm", disabled: work?.stopping, label: w.testCancel, key: "create:test-stop" }),
        state === "failed" && button(t.common.retry, testVia, { kind: "primary", size: "sm", icon: "refresh", key: "create:test" }),
        (state === "done" || state === "stopped") && button(w.testAgain, testVia, { kind: "ghost", size: "sm", icon: "refresh", key: "create:test" }),
        state === "failed" &&
          button(testShown ? w.hideOutput : w.showOutput, () => ((testShown = !testShown), draw()), { kind: "ghost", size: "sm", key: "create:test-output" }),
      ),
    ),
    state === "failed" && work?.error !== "" && h("p", { class: "choice-test-error", lang: "en" }, work?.error),
    (state === "running" || (state === "failed" && testShown)) && testLog,
  );
}

function choiceCard(c: Choice, chosen: boolean, name: string, pick: () => void, extra: Child = null, disabled = false): HTMLElement {
  const radio = h("input", { type: "radio", name, value: c.value, "data-key": "create:" + name + ":" + c.value, disabled });
  radio.checked = chosen;
  radio.addEventListener("change", pick);
  return h(
    "div",
    { class: "choice", "data-chosen": String(chosen) },
    h(
      "label",
      { class: "choice-main" },
      radio,
      h("span", { class: "choice-icon", "aria-hidden": "true" }, icon(c.glyph)),
      h("span", { class: "choice-words" }, h("span", { class: "choice-name" }, h("span", { lang: "en" }, c.name), ...c.marks), h("span", { class: "choice-sub" }, c.sub)),
    ),
    extra,
  );
}

// The Page of the exit group dialog: a group made here is the route.
const groupPage: groups.Page = {
  pick: (name) => pickVia(name),
  rules: () => nav.go("exits"),
};

interface StepView {
  el: HTMLElement;
  draw(): void;
}

function exitStep(): StepView {
  const w = t.create.wizard;
  const advice = h("div", { class: "slot" });
  const list = h("div", { class: "choice-groups" });
  const more = h("div", { class: "slot" });
  return {
    el: h("div", { class: "wiz-body" }, h("p", { class: "wiz-lede" }, w.exitText), list, advice, more),
    draw() {
      const sections = viaSections();
      const work = check?.via === via ? check.work : null;
      within(list, () =>
        redraw(list, [sections, via, work?.state, work?.stopping, work?.error, testShown, work && work.state === "done" ? testSummary(work) : ""], () =>
          sections.map((s) =>
            h(
              "section",
              { class: "choice-group", "aria-label": s.title },
              h("h3", { class: "choice-group-title" }, s.title),
              ...s.list.map((c) => choiceCard(c, via === c.value, "via", () => pickVia(c.value), via === c.value && testRow())),
            ),
          ),
        ),
      );
      syncLog(testLog, work?.lines ?? []);
      part(advice, [via === "", resolved() === "direct"], () => [
        via === "" && callout("info", "note", w.exitAdvice),
        via !== "" && resolved() === "direct" && callout("warn", "note", w.directNote),
      ]);
      const offer = (data.exits?.length ?? 0) >= 2 && (data.exitGroups?.length ?? 0) === 0;
      redraw(more, [offer, data.exits?.length], () => [
        offer &&
          h(
            "div",
            { class: "wiz-offer" },
            h("span", { class: "wiz-offer-icon", "aria-hidden": "true" }, icon("layers")),
            h("div", { class: "wiz-offer-words" }, h("strong", null, w.groupOffer), h("span", { class: "hint" }, w.groupOfferText(data.exits?.length ?? 0))),
            button(w.groupOfferMake, () => groups.exitGroupDialog(null, groupPage), { size: "sm", icon: "plus", key: "create:make-group" }),
          ),
        h("div", { class: "row-gap" }, button(w.addExit, () => addExitWizard((name) => pickVia(name)), { size: "sm", kind: "ghost", icon: "plus", key: "create:add-exit" })),
      ]);
    },
  };
}

/* ---- (b) the QEMU core ---- */

let qemuPick = "";
// a pin a filled-in form asks for, taken once the builds are read
let qemuAsked: string | null = null;
let pinned: QEMUPinned[] = [];
let qemuGet: { id: string; work: Work; tree: Tree } | null = null;

const builds = (): QEMUBuild[] => data.qemuBuilds ?? [];
const defaultBuild = (): QEMUBuild | undefined => builds().find((b) => b.default);
const pickedBuild = (): QEMUBuild | undefined => builds().find((b) => b.id === qemuPick);

// perfVM is whether the VM runs at full speed on the build picked: under
// WHPX on a build validated for PerfVM, elsewhere with the host's own
// acceleration rather than TCG alone.
function perfVM(): boolean {
  const s = data.state;
  const b = pickedBuild();
  if (!s || !b) {
    return true;
  }
  return s.platform === "windows" ? s.accel === "whpx" && b.perfvm && !s.perfvm_off : s.accel !== "" && s.accel !== "tcg";
}
export function imageSupportsVirgl(spec: string): boolean {
  const [distro, ver = ""] = spec.trim().split(":");
  if (distro === "ubuntu") {
    const [majS, minS] = ver.split(".");
    const maj = Number(majS);
    const min = Number(minS);
    return Number.isInteger(maj) && Number.isInteger(min) && (maj > 24 || (maj === 24 && min >= 10));
  }
  if (distro === "debian") {
    const maj = Number(ver);
    return Number.isInteger(maj) && maj >= 13;
  }
  return false;
}
const buildVirglOK = (): boolean => pickedBuild()?.virgl === true;
const virglOK = (): boolean => buildVirglOK() && (imagePick === "" || imageSupportsVirgl(imagePick));

// fitQEMU keeps the pick on a build that is there: the default one first.
function fitQEMU(): void {
  if (qemuAsked !== null && builds().some((b) => b.id === qemuAsked)) {
    qemuPick = qemuAsked;
    qemuAsked = null;
  }
  if (!pickedBuild()) {
    qemuPick = defaultBuild()?.id ?? builds()[0]?.id ?? "";
  }
}

function loadPinned(): void {
  backend()
    .QEMUPinned()
    .then(
      (list) => {
        pinned = list;
        draw();
      },
      () => {},
    );
}

// getQEMU downloads a pinned build through the route; the recommended one
// becomes the default build, as pvm qemu install does without a tag.
function getQEMU(p: QEMUPinned): void {
  const tag = p.recommended ? "" : p.id;
  const tree = stepTree();
  qemuGet = {
    id: p.id,
    tree,
    work: start(tag === "" ? "Install QEMU" : "Install QEMU " + tag, () => backend().InstallQEMUVia(tag, via), (work) => {
      if (work.state === "done") {
        qemuPick = p.id;
      }
      loadPinned();
    }),
  };
}

function useOfficial(): void {
  void act(["qemu"], () => backend().UseOfficialQEMU()).then((o) => {
    if (o.task?.ok) {
      qemuPick = "official";
    }
    draw();
  });
}

function qemuStep(): StepView {
  const w = t.create.wizard;
  const list = h("div", { class: "choices" });
  const note = h("div", { class: "slot" });
  const more = h("div", { class: "slot" });
  return {
    el: h("div", { class: "wiz-body" }, h("p", { class: "wiz-lede" }, w.qemuText), list, note, more),
    draw() {
      const s = data.state;
      const whpx = s?.accel === "whpx";
      within(list, () =>
        redraw(list, [builds(), qemuPick, whpx, s?.perfvm_off], () =>
          builds().map((b) =>
            choiceCard(
              {
                value: b.id,
                name: qemuName(b),
                sub: b.source === "project" ? w.projectBuild(b.version) : w.officialSub(b.version),
                glyph: "cpu",
                marks: [
                  b.default && badge(w.isDefault, "outline"),
                  whpx && b.perfvm && !s?.perfvm_off && perfMark(),
                  b.virgl && badge(w.virgl, "info"),
                  b.withdrawn !== "" && badge(w.withdrawn, "danger"),
                ],
              },
              qemuPick === b.id,
              "qemu",
              () => {
                qemuPick = b.id;
                draw();
              },
              b.withdrawn !== "" && h("p", { class: "choice-test-error" }, b.withdrawn),
              b.withdrawn !== "",
            ),
          ),
        ),
      );
      part(note, [perfVM(), s?.platform, qemuPick], () => [!perfVM() && callout("info", "note", s?.platform === "windows" ? w.notPerfVM : w.noAccel)]);
      const missing = pinned.filter((p) => !p.installed && p.withdrawn === "");
      const o = s?.qemu.official;
      const get = qemuGet;
      within(more, () =>
        redraw(more, [missing, o, get?.id, get?.work.state, get?.work.stopping, get?.work.error, busy.has("qemu")], () => [
          (missing.length > 0 || (o && !o.registered)) && h("h3", { class: "choice-group-title" }, w.moreBuilds),
          ...missing.map((p) => {
            const mine = get?.id === p.id ? get : null;
            const state = mine?.work.state;
            return h(
              "div",
              { class: "choice choice--get", "data-state": state ?? "" },
              h(
                "div",
                { class: "choice-main" },
                h("span", { class: "choice-icon", "aria-hidden": "true" }, icon("download")),
                h(
                  "span",
                  { class: "choice-words" },
                  h("span", { class: "choice-name" }, h("span", { lang: "en" }, "QEMU " + p.id), p.recommended && badge(w.recommended, "accent")),
                  h("span", { class: "choice-sub" }, p.recommended ? w.recommendedBuild(p.size_mb) : w.pinnedBuild(p.size_mb)),
                ),
                h(
                  "span",
                  { class: "row-gap" },
                  state === "running"
                    ? button(t.common.cancel, () => stop(mine?.work), { size: "sm", disabled: mine?.work.stopping, label: w.downloadCancel, key: "create:qemu-stop" })
                    : button(state === "failed" || state === "stopped" ? t.common.retry : w.download, () => getQEMU(p), {
                        size: "sm",
                        icon: "download",
                        kind: p.recommended ? "primary" : undefined,
                        disabled: running(get?.work),
                        label: w.downloadOf("QEMU " + p.id),
                        key: "create:qemu-get:" + p.id,
                      }),
                ),
              ),
              state === "running" && h("p", { class: "hint" }, w.downloadingVia(routeName())),
              state === "running" && mine?.tree.el,
              state === "failed" && h("p", { class: "choice-test-error", lang: "en" }, mine?.work.error),
              state === "stopped" && h("p", { class: "hint" }, w.downloadStopped),
            );
          }),
          o &&
            !o.registered &&
            h(
              "div",
              { class: "choice choice--get" },
              h(
                "div",
                { class: "choice-main" },
                h("span", { class: "choice-icon", "aria-hidden": "true" }, icon("box")),
                h(
                  "span",
                  { class: "choice-words" },
                  h("span", { class: "choice-name" }, h("span", { lang: "en" }, o.found ? o.label + " " + o.version : w.officialBuild)),
                  h("span", { class: "choice-sub", lang: o.found ? "en" : undefined }, o.found ? o.path : o.problem),
                ),
                o.found && h("span", { class: "row-gap" }, button(w.useOfficial, useOfficial, { size: "sm", disabled: busy.has("qemu"), key: "create:qemu-official" })),
              ),
            ),
        ]),
      );
      const task = get?.work.task;
      if (get && task?.steps[0]) {
        get.tree.update(task.steps[0], task);
      }
    },
  };
}

/* ---- (c) the operating system ---- */

let images: Image[] | null = null;
let records: ImageRecord[] = [];
let imagePick = "";
let imageTab: "recommended" | "other" = "recommended";

const distroOf = (spec: string): string => spec.split(":")[0];
const versionOf = (spec: string): string => spec.split(":")[1] ?? "";
const imageName = (spec: string): string => distroOf(spec).slice(0, 1).toUpperCase() + distroOf(spec).slice(1) + " " + versionOf(spec);

// newer compares two versions number by number, as 26.04 against 24.04.
function newer(a: string, b: string): number {
  const pa = a.split(".");
  const pb = b.split(".");
  for (let i = 0; i < Math.max(pa.length, pb.length); i++) {
    const d = (Number(pa[i]) || 0) - (Number(pb[i]) || 0);
    if (d !== 0) {
      return d;
    }
  }
  return 0;
}

// sortImages puts the newest version of each system in Recommended and
// the others in Other, newest first.
function sortImages(): { recommended: Image[]; other: Image[] } {
  const best = new Map<string, Image>();
  for (const i of images ?? []) {
    const had = best.get(distroOf(i.spec));
    if (!had || newer(versionOf(i.spec), versionOf(had.spec)) > 0) {
      best.set(distroOf(i.spec), i);
    }
  }
  const recommended = [...best.values()];
  const other = (images ?? [])
    .filter((i) => !recommended.includes(i))
    .sort((a, b) => distroOf(a.spec).localeCompare(distroOf(b.spec)) || newer(versionOf(b.spec), versionOf(a.spec)));
  return { recommended, other };
}

// fitImage picks the default image while it is recommended, else the
// newest Ubuntu, and shows the tab of the image picked.
function fitImage(): void {
  const { recommended, other } = sortImages();
  const all = [...recommended, ...other];
  if (all.length === 0) {
    return;
  }
  if (!all.some((i) => i.spec === imagePick)) {
    const def = records.find((r) => r.default)?.spec;
    imagePick = (recommended.find((i) => i.spec === def) ?? recommended.find((i) => distroOf(i.spec) === "ubuntu") ?? recommended[0]).spec;
    imageTab = "recommended";
  }
}

function imageState(spec: string): { text: string; kind: "ok" | "info" | "" } {
  const w = t.create.wizard;
  if (images?.find((i) => i.spec === spec)?.golden) {
    return { text: w.imageReady, kind: "ok" };
  }
  return records.some((r) => r.spec === spec && r.kind === "base") ? { text: w.imageBase, kind: "info" } : { text: w.imageNone, kind: "" };
}

function imageStep(): StepView {
  const w = t.create.wizard;
  const tabs = h("div", { class: "slot" });
  const list = h("div", { class: "choices" });
  return {
    el: h("div", { class: "wiz-body" }, h("p", { class: "wiz-lede" }, w.imageText), tabs, list),
    draw() {
      const { recommended, other } = sortImages();
      within(tabs, () =>
        redraw(tabs, [imageTab, other.length], () => [
          h(
            "div",
            { class: "seg", role: "group", "aria-label": w.imageTabs },
            ...(["recommended", "other"] as const).map((tab) =>
              h(
                "button",
                {
                  type: "button",
                  "aria-pressed": String(imageTab === tab),
                  "data-key": "create:image-tab:" + tab,
                  disabled: tab === "other" && other.length === 0,
                  onclick: () => {
                    imageTab = tab;
                    draw();
                  },
                },
                tab === "recommended" ? w.recommendedTab : w.otherTab(other.length),
              ),
            ),
          ),
        ]),
      );
      const shown = imageTab === "recommended" ? recommended : other;
      within(list, () =>
        redraw(list, [images, records, imagePick, imageTab], () =>
          images === null
            ? [h("p", { class: "loading", role: "status" }, spinner(true), t.common.loading)]
            : shown.map((i) => {
                const s = imageState(i.spec);
                return choiceCard(
                  { value: i.spec, name: imageName(i.spec), sub: i.spec, glyph: "drive", marks: [badge(s.text, s.kind), records.some((r) => r.spec === i.spec && r.default) && badge(w.isDefault, "outline")] },
                  imagePick === i.spec,
                  "image",
                  () => {
                    imagePick = i.spec;
                    draw();
                  },
                );
              }),
        ),
      );
    },
  };
}

/* ---- (c-1) basics ---- */

const nameInput = input({ class: "input input--mono", maxlength: 32, "data-key": "create:name" });
const userInput = input({ class: "input input--mono", maxlength: 32, "data-key": "create:user" });
// the user name follows the VM's name until it is typed in itself
let userTouched = false;
const cpus = cpuControl("create:cpus", true);
const mem = sizeControl("create:mem", () => t.create.memory, 1, 1);
const disk = sizeControl("create:disk", () => t.create.disk, 10, 1);
// a value the user set is not replaced by a default read later
const typed = new Set<HTMLElement>();
for (const el of [nameInput, cpus.range, mem.range, disk.range]) {
  el.addEventListener("input", () => typed.add(el));
}
nameInput.addEventListener("input", () => {
  if (!userTouched) {
    userInput.value = nameInput.value.toLowerCase();
  }
  draw();
});
userInput.addEventListener("input", () => {
  userTouched = true;
  draw();
});
for (const el of [cpus.range, mem.range, disk.range]) {
  el.addEventListener("input", () => draw());
}

const hostGB = (): number => Math.max(1, Math.floor((data.state?.host_mem_mb ?? 0) / 1024));
const memMost = (): number => (hostGB() > hostKeepsGB * 2 ? hostGB() - hostKeepsGB : hostGB());

// freeName is the first devN no VM and no unfinished create has.
function freeName(): string {
  const taken = (name: string): boolean => (data.vms ?? []).some((vm) => vm.name === name) || (data.createJobs ?? []).some((j) => j.name === name);
  let n = 1;
  while (taken("dev" + n)) {
    n++;
  }
  return "dev" + n;
}

function nameProblem(): string {
  const name = nameInput.value;
  if (!nameRule.test(name)) {
    return t.create.nameBad;
  }
  if ((data.vms ?? []).some((vm) => vm.name === name)) {
    return t.create.nameTaken(name);
  }
  return (data.createJobs ?? []).some((j) => j.name === name) ? t.create.wizard.nameUnfinished(name) : "";
}
const userProblem = (): string => (userRule.test(userInput.value) ? "" : t.create.userBad);

// showErrors marks the fields that are wrong, in the step that shows them.
function showErrors(): void {
  for (const [el, problem] of [
    [nameInput, nameProblem()],
    [userInput, userProblem()],
  ] as const) {
    const slot = el.closest(".field")?.querySelector(".field-error");
    slot?.replaceChildren(...(problem === "" ? [] : [icon("alert", "sm"), h("span", null, problem)]));
    if (problem === "") {
      el.removeAttribute("aria-invalid");
    } else {
      el.setAttribute("aria-invalid", "true");
    }
  }
}

function basicsStep(): StepView {
  const w = t.create.wizard;
  const host = h("p", { class: "hint" });
  const memHint = h("p", { class: "hint" });
  return {
    el: h(
      "div",
      { class: "wiz-body" },
      h("div", { class: "form-grid form-grid--2" }, field(w.vmName, nameInput, t.create.nameHint), field(w.guestUser, userInput, w.guestUserHint)),
      h("section", { class: "wiz-sub" }, h("h3", { class: "wiz-subtitle" }, t.create.resources), host, cpus.field, mem.field, memHint, disk.field),
    ),
    draw() {
      host.textContent = data.state ? t.create.hostHas(data.state.host_cpus, Math.round(data.state.host_mem_mb / 1024)) : "";
      memHint.textContent = memMost() < hostGB() ? w.memMost(memMost(), hostKeepsGB) : "";
      memHint.hidden = memHint.textContent === "";
      showErrors();
    },
  };
}

/* ---- (c-2) apps ---- */

let plugins: AppPlugin[] | null = null;
let sources: AppSource[] | null = null;
let appsError = "";
let syncWork: Work | null = null;
// the official source is synced once, as the step opens, before it ever was
let autoSynced = false;
const downloads = new Map<string, Work>();
let picked = new Set<string>();
// Firefox comes with every VM: it is not one to pick
const builtInApps = new Set(["firefox"]);

function loadApps(): Promise<void> {
  return Promise.all([backend().AppPlugins(), backend().AppSources()]).then(
    ([p, s]) => {
      plugins = p;
      sources = s;
      appsError = "";
      autoSync();
      draw();
    },
    (e) => {
      appsError = errorText(e);
      draw();
    },
  );
}

function syncSources(): void {
  if (running(syncWork)) {
    return;
  }
  syncWork = start("Sync app sources", () => backend().SyncAppSourcesVia("", via), () => void loadApps());
}

// autoSync syncs the official source as the step of apps opens, once, if
// it never was; and downloads the plugins of apps a filled-in form picked.
function autoSync(): void {
  if (at !== "apps") {
    return;
  }
  const official = sources?.find((s) => s.builtin);
  if (!autoSynced && official && official.synced_at === "") {
    autoSynced = true;
    syncSources();
  }
  for (const p of pickedApps()) {
    if (!p.installed && !downloads.has(p.id)) {
      getPlugin(p);
    }
  }
}

// offered are the apps to pick: those for the system picked, graphical first.
const offered = (): AppPlugin[] =>
  (plugins ?? []).filter((p) => !builtInApps.has(p.id)).sort((a, b) => Number(b.window) - Number(a.window) || a.name.localeCompare(b.name));
const fits = (p: AppPlugin): boolean => p.distros.length === 0 || imagePick === "" || p.distros.includes(distroOf(imagePick));
const pickedApps = (): AppPlugin[] => offered().filter((p) => picked.has(p.id) && fits(p));

function getPlugin(p: AppPlugin): void {
  downloads.set(
    p.id,
    start("Install app plugin " + p.id, () => backend().InstallAppPluginVia(p.id, "", false, false, via), (work) => {
      if (work.state !== "done") {
        picked.delete(p.id);
      }
      void loadApps();
    }),
  );
}

function toggleApp(p: AppPlugin, on: boolean): void {
  if (on) {
    picked.add(p.id);
    if (!p.installed && !running(downloads.get(p.id))) {
      getPlugin(p);
    }
  } else {
    picked.delete(p.id);
    stop(downloads.get(p.id));
  }
  draw();
}

function appCard(p: AppPlugin): HTMLElement {
  const w = t.create.wizard;
  const work = downloads.get(p.id);
  const state = work?.state;
  const ok = fits(p);
  const box = h("input", { type: "checkbox", value: p.id, "data-key": "create:app:" + p.id, disabled: !ok });
  box.checked = picked.has(p.id) && ok;
  box.addEventListener("change", () => toggleApp(p, box.checked));
  return h(
    "div",
    { class: "app-pick", "data-state": state ?? "" },
    h(
      "label",
      { class: "pick pick--app" },
      box,
      h("span", { class: "pick-head" }, glyph(p), h("span", { class: "pick-title", lang: "en" }, p.name), tag(p.window ? t.plugins.window : t.plugins.terminal)),
      h("span", { class: "pick-desc", lang: "en" }, p.description),
      h(
        "span",
        { class: "pick-meta" },
        p.version !== "builtin" && h("span", { lang: "en" }, t.plugins.version(p.version)),
        h("span", null, originName(p.origin)),
        !ok ? badge(w.notFor(imageName(imagePick)), "warn") : p.installed ? badge(w.onComputer, "ok") : badge(w.toDownload, "info"),
      ),
    ),
    state === "running" &&
      h(
        "div",
        { class: "app-get" },
        spinner(true),
        h("span", { class: "hint" }, work?.stopping ? w.downloadStopping : w.downloadingVia(routeName())),
        button(t.common.cancel, () => stop(work), { size: "sm", disabled: work?.stopping, label: w.downloadCancel, key: "create:app-stop:" + p.id }),
      ),
    state === "failed" &&
      h(
        "div",
        { class: "app-get" },
        icon("alert", "sm"),
        h("span", { class: "choice-test-error", lang: "en" }, work?.error),
        button(t.common.retry, () => toggleApp(p, true), { size: "sm", key: "create:app-retry:" + p.id }),
      ),
    state === "stopped" && h("div", { class: "app-get" }, h("span", { class: "hint" }, w.downloadStopped)),
  );
}

function appsStep(): StepView {
  const w = t.create.wizard;
  const bar = h("div", { class: "slot" });
  const grid = h("div", { class: "pick-grid" });
  return {
    el: h("div", { class: "wiz-body" }, h("p", { class: "wiz-lede" }, w.appsText), bar, grid, h("p", { class: "hint" }, w.firefox)),
    draw() {
      const official = sources?.find((s) => s.builtin);
      const sw = syncWork;
      within(bar, () =>
        redraw(bar, [official?.synced_at, sw?.state, sw?.stopping, sw?.error, appsError], () => [
          appsError !== "" && banner(t.create.catalogError, appsError),
          h(
            "div",
            { class: "wiz-sync" },
            running(sw) ? spinner(true) : icon(sw?.state === "failed" ? "alert" : "refresh", "sm"),
            h(
              "span",
              { class: "hint", role: "status" },
              running(sw)
                ? sw?.stopping
                  ? w.syncStopping
                  : w.syncing(routeName())
                : sw?.state === "failed"
                  ? w.syncFailed
                  : sw?.state === "stopped"
                    ? w.syncStopped
                    : official && official.synced_at !== ""
                      ? h("span", null, w.syncedAt, when(official.synced_at))
                      : w.notSynced,
            ),
            running(sw)
              ? button(t.common.cancel, () => stop(sw), { size: "sm", disabled: sw?.stopping, label: w.syncCancel, key: "create:sync-stop" })
              : button(w.sync, syncSources, { size: "sm", icon: "refresh", key: "create:sync" }),
          ),
          sw?.state === "failed" && sw.error !== "" && h("p", { class: "choice-test-error", lang: "en" }, sw.error),
        ]),
      );
      const list = offered();
      const states = list.map((p) => {
        const work = downloads.get(p.id);
        return [p.id, p.installed, picked.has(p.id), work?.state, work?.stopping, work?.error];
      });
      within(grid, () =>
        redraw(grid, [list, states, imagePick], () =>
          plugins === null ? [h("p", { class: "loading", role: "status" }, spinner(true), t.common.loading)] : list.length === 0 ? [h("p", { class: "hint" }, t.create.catalogEmpty)] : list.map(appCard),
        ),
      );
    },
  };
}

/* ---- (d) to (f): the App settings ---- */

// custom is what Custom holds, from the preset that showed when it was
// picked; carried are the settings no step asks for, from the VM a
// filled-in form came from.
let custom: AppConfig | null = null;
let carried: Pick<AppConfig, "scale" | "render_cpus" | "audio_silence"> = { scale: newAppConfig.scale, render_cpus: newAppConfig.render_cpus, audio_silence: newAppConfig.audio_silence };

const recs = (): Recommendation[] => recommendations(pickedApps());
const wantsKeyring = (): boolean => pickedApps().some((p) => p.recommended.keyring === "host");

function presetConfig(p: Exclude<Preset, "custom">): AppConfig {
  const base: AppConfig = { ...newAppConfig, ...carried };
  const motion = perfVM() ? "default" : "reduce";
  switch (p) {
    case "desktop":
      return { ...base, clipboard: "both", drop: "on", notifications: "on", audio: "out", keyring: "host", passkeys: "host", gpu: virglOK() ? "gl" : "off", motion };
    case "pvm":
      return { ...base, clipboard: "off", drop: "off", notifications: "on", audio: "out", keyring: wantsKeyring() ? "host" : "off", passkeys: "off", gpu: "off", motion };
    case "strict":
      return { ...base, clipboard: "off", drop: "off", notifications: "off", audio: "off", keyring: "off", passkeys: "off", gpu: "off", motion: "reduce" };
  }
}
const config = (): AppConfig => (preset === "custom" ? (custom ?? presetConfig("pvm")) : presetConfig(preset));

function setCustom(key: keyof AppConfig, value: string): void {
  custom = { ...config(), [key]: value };
  draw();
}

function choosePreset(p: Preset): void {
  if (p === "custom" && custom === null) {
    custom = { ...config() };
  }
  preset = p;
  go(p === "custom" ? "function" : "review");
}

const chip = (text: string): HTMLElement => h("span", { class: "preset-chip" }, text);

function presetStep(): StepView {
  const w = t.create.wizard;
  const grid = h("div", { class: "guide-presets", role: "group", "aria-label": w.steps.preset });
  const note = h("div", { class: "slot" });
  return {
    el: h("div", { class: "wiz-body" }, h("p", { class: "wiz-lede" }, w.presetText), note, grid),
    draw() {
      const list = recs();
      part(note, list, () => [list.length > 0 && callout("info", "note", h("div", null, h("p", null, t.recommend.lead([...new Set(list.flatMap((r) => r.apps))].join(t.exits.listSep))), recommendList(list)))]);
      within(grid, () =>
        redraw(grid, [preset, perfVM(), virglOK(), wantsKeyring(), carried], () =>
          presetList.map(({ preset: p, glyph: g }) =>
            h(
              "button",
              { type: "button", class: "preset", "aria-pressed": String(preset === p), "data-key": "create:preset:" + p, onclick: () => choosePreset(p) },
              h("span", { class: "preset-icon", "aria-hidden": "true" }, icon(g)),
              h(
                "span",
                { class: "preset-words" },
                h("span", { class: "preset-name" }, w.preset[p].name, p === "pvm" && badge(w.recommended, "accent"), h("span", { class: "preset-check", "aria-hidden": "true" }, icon("check", "sm"))),
                h("span", { class: "preset-text" }, w.preset[p].text),
                p !== "custom" && h("span", { class: "preset-chips" }, ...presetKeys.map((k) => chip(settingSaid(k, presetConfig(p)[k])))),
              ),
            ),
          ),
        ),
      );
    },
  };
}

interface Option {
  value: string;
  name: string;
  text: string;
  disabled?: boolean;
}

// feature is one setting of Custom: what it does, and each choice with
// what it means. The choice recommended is marked, by the plugins of the
// apps picked where they say.
function feature(setting: string, glyph: IconName, title: string, text: string, value: string, options: Option[], best: string, set: (v: string) => void, note?: Child): HTMLElement {
  const w = t.create.wizard;
  const id = "create-" + setting;
  const by = recs().find((r) => r.setting === setting);
  const recommended = by?.value ?? best;
  return h(
    "section",
    { class: "feature", role: "radiogroup", "aria-labelledby": id, "aria-describedby": id + "-text" },
    h(
      "div",
      { class: "feature-head" },
      h("span", { class: "feature-icon", "aria-hidden": "true" }, icon(glyph)),
      h("div", null, h("h3", { class: "feature-title", id }, title), h("p", { class: "hint", id: id + "-text" }, text)),
    ),
    h(
      "div",
      { class: "feature-options", "data-count": options.length },
      ...options.map((o) => {
        const radio = h("input", { type: "radio", name: id, value: o.value, "data-key": "create:" + setting + ":" + o.value, disabled: o.disabled === true });
        radio.checked = value === o.value;
        radio.addEventListener("change", () => set(o.value));
        return h(
          "label",
          { class: "radio-card feature-option" },
          radio,
          h(
            "span",
            null,
            h("span", { class: "feature-option-name" }, o.name, o.value === recommended && badge(by ? w.recommendedFor(by.apps.join(t.exits.listSep)) : w.recommended, "accent")),
            h("span", { class: "hint" }, o.text),
          ),
        );
      }),
    ),
    note,
  );
}

function functionStep(): StepView {
  const w = t.create.wizard;
  const box = h("div", { class: "guide-features" });
  return {
    el: h("div", { class: "wiz-body" }, h("p", { class: "wiz-lede" }, w.functionText), box),
    draw() {
      const c = config();
      const a = t.appConfig;
      const g = t.create.guide;
      within(box, () =>
        redraw(box, [c, perfVM(), virglOK(), recs()], () => [
          feature(
            "notifications",
            "bell",
            a.notifications,
            g.notifications.text,
            c.notifications,
            [
              { value: "on", name: a.on, text: g.notifications.on },
              { value: "off", name: a.off, text: g.notifications.off },
            ],
            "on",
            (v) => setCustom("notifications", v),
          ),
          feature(
            "audio",
            "volume",
            w.playback,
            w.playbackText,
            c.audio === "off" ? "off" : "out",
            [
              { value: "out", name: w.playbackOn, text: w.playbackOnText },
              { value: "off", name: a.off, text: w.playbackOffText },
            ],
            "out",
            (v) => setCustom("audio", v === "off" ? "off" : c.audio === "both" ? "both" : "out"),
          ),
          feature(
            "motion",
            "sparkle",
            a.motion,
            perfVM() ? w.motionText : w.motionSlow,
            c.motion,
            [
              { value: "default", name: a.motionDefault, text: w.motionDefault },
              { value: "system", name: a.motionSystem, text: w.motionSystem },
              { value: "reduce", name: a.motionReduce, text: w.motionReduce },
              { value: "full", name: a.motionFull, text: w.motionFull },
            ],
            perfVM() ? "default" : "reduce",
            (v) => setCustom("motion", v),
          ),
          feature(
            "gpu",
            "cpu",
            a.gpu,
            w.gpuText,
            c.gpu === "gl" && !virglOK() ? "off" : c.gpu,
            [
              { value: "off", name: a.gpuOff, text: w.gpuOff },
              { value: "gl", name: a.gpuGl, text: virglOK() ? w.gpuGl : buildVirglOK() ? w.gpuNoVirglImage(imageName(imagePick)) : w.gpuNoVirgl, disabled: !virglOK() },
            ],
            "off",
            (v) => setCustom("gpu", v),
          ),
          feature(
            "touch",
            "window",
            a.touch,
            w.touchText,
            c.touch,
            [
              { value: "scroll", name: a.touchScroll, text: w.touchScroll },
              { value: "mouse", name: a.touchMouse, text: w.touchMouse },
              { value: "off", name: a.off, text: w.touchOff },
            ],
            "scroll",
            (v) => setCustom("touch", v),
          ),
        ]),
      );
    },
  };
}

function securityStep(): StepView {
  const w = t.create.wizard;
  const box = h("div", { class: "guide-features" });
  return {
    el: h("div", { class: "wiz-body" }, h("p", { class: "wiz-lede" }, w.securityText), box),
    draw() {
      const c = config();
      const a = t.appConfig;
      const g = t.create.guide;
      const quiet = c.audio === "off";
      within(box, () =>
        redraw(box, [c, recs(), wantsKeyring()], () => [
          feature(
            "clipboard",
            "copy",
            a.clipboard,
            g.clipboard.text,
            c.clipboard,
            [
              { value: "off", name: a.off, text: g.clipboard.off },
              { value: "to-guest", name: a.toGuest, text: g.clipboard.toGuest },
              { value: "to-host", name: a.toHost, text: g.clipboard.toHost },
              { value: "both", name: a.both, text: g.clipboard.both },
            ],
            "off",
            (v) => setCustom("clipboard", v),
          ),
          feature(
            "drop",
            "upload",
            a.drop,
            g.drop.text,
            c.drop,
            [
              { value: "off", name: a.off, text: g.drop.off },
              { value: "on", name: a.on, text: g.drop.on },
            ],
            "off",
            (v) => setCustom("drop", v),
          ),
          feature(
            "microphone",
            "pulse",
            w.mic,
            w.micText,
            c.audio === "both" ? "on" : "off",
            [
              { value: "off", name: a.off, text: w.micOff, disabled: quiet },
              { value: "on", name: a.on, text: w.micOn, disabled: quiet },
            ],
            "off",
            (v) => setCustom("audio", v === "on" ? "both" : "out"),
            quiet ? h("p", { class: "hint" }, w.micQuiet) : c.audio === "both" ? callout("warn", "note", t.create.guide.audio.bothWarn) : null,
          ),
          feature(
            "keyring",
            "key",
            g.keyring.title,
            g.keyring.text,
            c.keyring,
            [
              { value: "off", name: a.keyringOff, text: g.keyring.off },
              { value: "host", name: a.keyringHost, text: g.keyring.host },
            ],
            wantsKeyring() ? "host" : "off",
            (v) => setCustom("keyring", v),
          ),
          feature(
            "passkeys",
            "fingerprint",
            a.passkeys,
            g.passkeys.text,
            c.passkeys,
            [
              { value: "off", name: a.off, text: g.passkeys.off },
              { value: "host", name: a.passkeysHost, text: g.passkeys.host },
            ],
            "off",
            (v) => setCustom("passkeys", v),
          ),
        ]),
      );
    },
  };
}

/* ---- (g) the review ---- */

// filled is the request the wizard was filled in with, from a VM that was
// deleted to be created again, and fromFilled the last request made of
// it: once that succeeds, also as a retry, the wizard is its own again.
let filled: CreateRequest | null = null;
let fromFilled: CreateRequest | null = null;
// failure is why the backend refused a create, or what could not be read
let failure: { what: "imagesError" | "defaultsError" | ""; detail: string } | null = null;

// routeName is the route a download goes through: for default, the
// route the default is now.
const routeName = (): string => t.common.exitName(resolved());

// viaName is the route in words: the default's target for default.
function viaName(): string {
  if (via === "default") {
    return t.common.followDefault(t.common.exitName(data.defaultExit ?? ""));
  }
  return via === "direct" ? t.common.exitName("direct") : via;
}

function viaKind(): string {
  const w = t.create.wizard;
  const exit = (data.exits ?? []).find((e) => e.name === via);
  if (exit) {
    return kindName(exit);
  }
  if ((data.exitGroups ?? []).some((g) => g.name === via)) {
    return w.kindExitGroup;
  }
  return (data.routeGroups ?? []).some((g) => g.name === via) ? w.kindRuleGroup : "";
}

// unmet are the settings the plugins of the apps picked recommend that the
// settings chosen leave otherwise; GPU drawing only where the build can.
const unmet = (): Recommendation[] => recs().filter((r) => config()[r.setting] !== r.value && (r.setting !== "gpu" || r.value !== "gl" || virglOK()));

function takeRecommended(): void {
  const c: AppConfig = { ...config() };
  for (const r of unmet()) {
    c[r.setting] = r.value;
  }
  custom = c;
  preset = "custom";
  draw();
}

function cli(r: CreateRequest): string {
  return ["pvm create --name", r.name, "--image", r.image, "--user", r.user, "--cpus", r.cpus, "--mem", r.mem_mb, "--disk", r.disk_gb]
    .concat(r.qemu !== "" ? ["--qemu", r.qemu] : [])
    .concat(r.virgl ? ["--virgl"] : [])
    .concat(r.exit !== "" && r.exit !== "default" ? ["--exit", r.exit] : [])
    .concat(configFlags(r.app_config))
    .concat(r.apps.flatMap((id) => ["--app", id]))
    .join(" ");
}

function reviewStep(): StepView {
  const w = t.create.wizard;
  const problem = h("div", { class: "slot" });
  // the name is typed in here too: its field is not drawn again
  const nameField = field(w.vmName, nameInput, h("span", null, w.userFollows));
  const userNote = nameField.querySelector<HTMLElement>(".hint");
  const sheet = h("dl", { class: "review" });
  const recNote = h("div", { class: "slot" });
  const cliSlot = h("div", { class: "slot" });
  return {
    el: h("div", { class: "wiz-body" }, problem, h("div", { class: "review-name" }, nameField), sheet, recNote, cliSlot),
    draw() {
      const r = request();
      // why the backend refused the create; what could not be read shows atop
      const refused = failure?.what === "" ? failure.detail : "";
      part(problem, refused, () => [refused !== "" && banner("", refused)]);
      showErrors();
      userNote?.replaceChildren(userTouched ? w.userOwn(userInput.value) : w.userFollows);
      const b = pickedBuild();
      const work = check?.via === via ? check.work : null;
      const img = imageState(r.image);
      const c = config();
      const row = (step: StepId, label: string, ...value: Child[]): HTMLElement =>
        h(
          "div",
          { class: "review-row" },
          h("dt", null, label),
          h("dd", null, ...value),
          h("dd", { class: "review-edit" }, button(w.change, () => go(step), { size: "sm", kind: "ghost", label: w.changeOf(label), key: "create:edit:" + step })),
        );
      within(sheet, () =>
        redraw(sheet, [r, passed(), work?.lines.length, b, perfVM(), preset, img, viaKind(), data.defaultExit], () => [
          row("exit", w.steps.exit, h("span", { lang: "en" }, viaName()), viaKind() !== "" && h("span", { class: "hint" }, " · " + viaKind()), passed() && work && badge(testSummary(work), "ok", icon("check", "sm"))),
          row(
            "qemu",
            w.steps.qemu,
            h("span", { lang: "en" }, b ? qemuName(b) : r.qemu),
            b?.default && h("span", { class: "hint" }, " · " + w.followsDefaultBuild),
            perfVM() && data.state?.accel === "whpx" && perfMark(),
            r.virgl && badge(w.virgl, "info"),
          ),
          row("image", w.steps.image, imageName(r.image), " ", mono(r.image), badge(img.text, img.kind)),
          row("basics", w.steps.basics, h("span", null, w.userIs, mono(r.user || "-")), h("br"), w.resources(r.cpus, Math.round(r.mem_mb / 1024), r.disk_gb)),
          row("apps", w.steps.apps, pickedApps().length === 0 ? w.noApps : h("span", { lang: "en" }, pickedApps().map((p) => p.name).join(", ")), h("span", { class: "hint" }, " · " + w.plusFirefox)),
          row(
            "preset",
            w.steps.preset,
            h("strong", null, w.preset[preset].name),
            h("span", { class: "preset-chips" }, ...presetKeys.map((k) => chip(settingSaid(k, k === "gpu" && !virglOK() ? "off" : c[k])))),
          ),
        ]),
      );
      const open = unmet();
      part(recNote, open, () => [
        open.length > 0 &&
          callout(
            "info",
            "note",
            h(
              "div",
              null,
              h("p", null, t.recommend.lead([...new Set(open.flatMap((x) => x.apps))].join(t.exits.listSep))),
              recommendList(open),
              h("div", { class: "row-gap" }, button(t.recommend.apply, takeRecommended, { size: "sm", key: "create:recommend" })),
            ),
          ),
      ]);
      const line = cli(r);
      redraw(cliSlot, line, () => [fold("create:cli", w.showCli, w.showCliHint, [command(line)], { flat: true })]);
    },
  };
}

/* ---- the wizard ---- */

const builders: Record<StepId, () => StepView> = {
  exit: exitStep,
  qemu: qemuStep,
  image: imageStep,
  basics: basicsStep,
  apps: appsStep,
  preset: presetStep,
  function: functionStep,
  security: securityStep,
  review: reviewStep,
};

// blocker says why the wizard cannot go on from step, or "".
function blocker(step: StepId): string {
  const w = t.create.wizard;
  switch (step) {
    case "exit":
      return via === "" ? w.needVia : running(check?.work) && check?.via === via ? w.needTestEnd : passed() ? "" : w.needTest;
    case "qemu":
      return running(qemuGet?.work) ? w.needDownload : !pickedBuild() ? w.needBuild : pickedBuild()?.withdrawn ? w.needOtherBuild : "";
    case "image":
      return imagePick === "" ? w.needImage : "";
    case "basics":
      return nameProblem() !== "" || userProblem() !== "" ? w.needFields : "";
    case "apps":
      return running(syncWork) ? w.needSync : [...downloads.values()].some(running) ? w.needDownloads : "";
    default:
      return "";
  }
}

// firstBlocked is the first step of the way that does not let the wizard on.
function firstBlocked(): StepId | null {
  return flow().find((s) => s !== "review" && blocker(s) !== "") ?? null;
}

// openable are the steps the list of steps can open: reached, with the
// steps before them letting the wizard through.
function openable(): Set<StepId> {
  const out = new Set<StepId>();
  for (const s of flow()) {
    if (allSteps.indexOf(s) > reached) {
      break;
    }
    out.add(s);
    if (blocker(s) !== "") {
      break;
    }
  }
  return out;
}

const head = h("header", { class: "page-head" });
const notes = h("div", { class: "slot" });
const stepper = h("nav", { class: "wiz-steps" });
const stage = h("div", { class: "wiz-stage" });
const foot = h("div", { class: "wiz-foot" });
const wizard = h("div", { class: "page-body wiz" }, notes, stepper, stage, foot);
const runJobsSlot = h("div", { class: "slot" });
const runPanelSlot = h("div", { class: "slot" });
const runBody = h("div", { class: "page-body", hidden: true }, runJobsSlot, runPanelSlot);
const page = h("div", { class: "page page--create" }, head, wizard, runBody);
let view: { step: StepId; v: StepView } | null = null;

function openStep(): void {
  const v = builders[at]();
  const panel = h(
    "section",
    { class: "wiz-panel", "data-motion": motion === "" ? undefined : motion, "aria-labelledby": "create-step-title" },
    h("h2", { class: "wiz-title", id: "create-step-title", tabindex: -1 }, t.create.wizard.titles[at]),
    v.el,
  );
  stage.replaceChildren(panel);
  view = { step: at, v };
  v.draw();
}

function go(step: StepId): void {
  if (step === at) {
    return;
  }
  motion = allSteps.indexOf(step) > allSteps.indexOf(at) ? "next" : "back";
  at = step;
  reached = Math.max(reached, allSteps.indexOf(step));
  failure = failure?.what === "" ? null : failure;
  autoSync();
  draw();
  wizard.scrollTo(0, 0);
  // the title of the step takes the focus, so that it is read out
  document.getElementById("create-step-title")?.focus({ preventScroll: true });
}

function next(): void {
  const steps = flow();
  const i = steps.indexOf(at);
  if (blocker(at) === "" && i < steps.length - 1) {
    go(steps[i + 1]);
  }
}

function drawStepper(): void {
  const w = t.create.wizard;
  const steps = flow();
  const here = allSteps.indexOf(at);
  const open = openable();
  stepper.setAttribute("aria-label", w.stepsLabel);
  within(stepper, () =>
    redraw(stepper, [at, preset, reached, [...open]], () => [
      h(
        "ol",
        { class: "wiz-steps-list" },
        ...allSteps.map((s, i) => {
          const skipped = !steps.includes(s);
          const state = s === at ? "current" : skipped ? "skipped" : i < here ? "done" : "todo";
          return h(
            "li",
            { class: "wiz-step", "data-state": state },
            h(
              "button",
              {
                type: "button",
                class: "wiz-step-btn",
                disabled: s !== at && !open.has(s),
                "aria-current": s === at ? "step" : undefined,
                "data-key": "create:step:" + s,
                onclick: () => go(s),
              },
              h("span", { class: "wiz-step-num", "aria-hidden": "true" }, state === "done" ? icon("check", "sm") : skipped ? "–" : String(steps.indexOf(s) + 1)),
              h("span", { class: "wiz-step-name" }, w.steps[s]),
              skipped && h("span", { class: "sr-only" }, " " + w.skipped),
            ),
          );
        }),
      ),
    ]),
  );
}

function drawFoot(): void {
  const w = t.create.wizard;
  const steps = flow();
  const i = steps.indexOf(at);
  const last = at === "review";
  const stuck = last ? firstBlocked() : null;
  const why = last ? (stuck ? w.fixStep(w.steps[stuck]) : "") : blocker(at);
  const name = nameInput.value;
  within(foot, () =>
    redraw(foot, [at, i, why, last && name, busy.has(name)], () => [
      i > 0 ? button(w.previous, () => go(steps[i - 1]), { icon: "arrowLeft", key: "create:prev" }) : h("span"),
      h("span", { class: "wiz-why", role: "status" }, why),
      last && stuck && button(w.toStep(w.steps[stuck]), () => go(stuck), { kind: "ghost", key: "create:fix" }),
      last
        ? button(t.create.submitNamed(nameRule.test(name) ? name : t.create.vm), submit, { kind: "primary", icon: "plus", disabled: why !== "" || busy.has(name), key: "create:submit" })
        : button(w.next, next, { kind: "primary", icon: "chevronRight", disabled: why !== "", key: "create:next" }),
    ]),
  );
}

function drawNotes(): void {
  part(notes, [filled?.name, failure?.what], () => [
    filled && callout("info", "note", ...t.create.filledFrom(h("strong", { lang: "en" }, filled.name))),
    failure && failure.what !== "" && banner(t.create[failure.what], failure.detail),
  ]);
}

function draw(): void {
  // the build and the image picked stay ones that are there, also for a
  // wizard filled in and taken to its review in one go
  fitQEMU();
  fitImage();
  if (view?.step !== at) {
    openStep();
  } else {
    view.v.draw();
  }
  drawStepper();
  drawFoot();
  drawNotes();
}

function request(): CreateRequest {
  const c = config();
  const gpu = c.gpu === "gl" && !virglOK() ? "off" : c.gpu;
  // a new VM has pvm's defaults: only a change is sent
  const changed = (key: ChoiceSetting | "scale", value: string): string => (value === newAppConfig[key] ? "" : value);
  // the renderer CPUs of a filled-in form, at most the VM's vCPUs
  const render = Number(c.render_cpus) > cpus.value() ? String(cpus.value()) : c.render_cpus;
  return {
    name: nameInput.value,
    image: imagePick,
    user: userInput.value,
    cpus: cpus.value(),
    mem_mb: mem.value() * 1024,
    disk_gb: disk.value(),
    exit: via,
    app_config: {
      clipboard: changed("clipboard", c.clipboard),
      drop: changed("drop", c.drop),
      notifications: changed("notifications", c.notifications),
      audio: changed("audio", c.audio),
      audio_silence: changed("audio_silence", c.audio_silence),
      keyring: changed("keyring", c.keyring),
      passkeys: changed("passkeys", c.passkeys),
      gpu: changed("gpu", gpu),
      motion: changed("motion", c.motion),
      touch: changed("touch", c.touch),
      motion_mode: "",
      virgl: false,
      virgl_next: false,
      virgl_off_next: false,
      virgl_ok: false,
      running_apps: 0,
      render_cpus: render === newAppConfig.render_cpus ? "" : render,
      scale: changed("scale", c.scale),
    },
    apps: pickedApps().map((p) => p.id),
    qemu: qemuPick === defaultBuild()?.id ? "" : qemuPick,
    // GPU drawing on the VM's GPU needs the virgl GPU; a form filled in
    // from a VM that had one keeps it, where the build has it
    virgl: (gpu === "gl" || filled?.virgl === true) && virglOK(),
  };
}

function submit(): void {
  const stuck = firstBlocked();
  if (stuck) {
    go(stuck);
    return;
  }
  const r = request();
  fromFilled = filled ? r : null;
  failure = null;
  void create(r);
}

/* ---- opening the page, and filling it in ---- */

function failed(what: "imagesError" | "defaultsError"): (e: unknown) => void {
  return (e) => {
    failure = { what, detail: errorText(e) };
    draw();
  };
}

// enter reads what the steps offer each time the screen opens: exits,
// builds, images and plugins change while the app runs.
export function enter(): void {
  syncCreateJobs();
  if (current) {
    drawPageHead();
    current.toEnd();
    return;
  }
  if (failure?.what !== "") {
    failure = null;
  }
  const b = backend();
  b.Images().then((list) => {
    images = list;
    draw();
  }, failed("imagesError"));
  b.ImageRecords().then(
    (list) => {
      records = list;
      draw();
    },
    () => {},
  );
  Promise.all([b.CreateDefaults(), refresh()]).then(([d]) => {
    if (!typed.has(nameInput)) {
      nameInput.value = freeName();
      if (!userTouched) {
        userInput.value = nameInput.value.toLowerCase();
      }
    }
    cpus.set(typed.has(cpus.range) ? cpus.value() : d.cpus);
    mem.set(typed.has(mem.range) ? mem.value() : Math.max(1, Math.round(d.mem_mb / 1024)), memMost());
    disk.set(typed.has(disk.range) ? disk.value() : d.disk_gb, diskMost);
    // the default route, unless there is none to follow
    const def = data.defaultExit ?? "";
    if (via === "" && def !== "" && def !== "noexit") {
      via = "default";
    }
    draw();
  }, failed("defaultsError"));
  loadPinned();
  void loadApps();
  draw();
}

// reset puts the wizard back to where it starts, for another VM.
function reset(): void {
  typed.delete(nameInput);
  userTouched = false;
  picked = new Set();
  at = "exit";
  reached = 0;
  motion = "";
  enter();
}

// prefill fills the wizard in with the settings of a VM that was deleted
// to be created again; the user goes through the steps and creates it.
function prefill(r: CreateRequest): void {
  if (current) {
    current.stop();
    current = null;
    runBody.replaceChildren();
    showRun(false);
  }
  filled = r;
  fromFilled = null;
  nameInput.value = r.name;
  userInput.value = r.user;
  userTouched = true;
  [nameInput, cpus.range, mem.range, disk.range].forEach((el) => typed.add(el));
  cpus.set(r.cpus);
  mem.set(Math.max(1, Math.round(r.mem_mb / 1024)), memMost());
  disk.set(r.disk_gb, diskMost);
  if (check) {
    stop(check.work);
    check = null;
  }
  via = r.exit === "" ? "default" : r.exit;
  qemuAsked = r.qemu === "" ? null : r.qemu;
  qemuPick = r.qemu === "" ? (defaultBuild()?.id ?? "") : r.qemu;
  imagePick = r.image;
  imageTab = sortImages().other.some((i) => i.spec === r.image) ? "other" : "recommended";
  picked = new Set(r.apps);
  // the VM's settings, with pvm's default where it has none
  const c: AppConfig = { ...newAppConfig };
  for (const key of ["clipboard", "drop", "notifications", "audio", "audio_silence", "render_cpus", "scale", "keyring", "passkeys", "gpu", "motion", "touch"] as const) {
    c[key] = r.app_config[key] || newAppConfig[key];
  }
  carried = { scale: c.scale, render_cpus: c.render_cpus, audio_silence: c.audio_silence };
  const same = (p: Exclude<Preset, "custom">): boolean => presetKeys.every((k) => presetConfig(p)[k] === c[k]);
  preset = (["pvm", "desktop", "strict"] as const).find(same) ?? "custom";
  custom = preset === "custom" ? c : null;
  at = "exit";
  reached = allSteps.length - 1;
  motion = "";
  draw();
}

/* ---- the create as it runs ---- */

// kept holds the last request made under each name until it succeeds or
// the wizard is reset: a failed create whose VM does not exist runs again
// with it. task is the id it ran as, once known.
const kept = new Map<string, { request: CreateRequest; task: number }>();

const two = (n: number): string => String(n).padStart(2, "0");

// stepName says what a step of CreateVM does; its command shows with its
// output.
function stepName(command: string): string {
  const c = t.create;
  const [, verb, sub] = command.split(" ");
  if (verb === "app") {
    return sub === "config" ? c.stepConfig : sub === "install" ? c.stepInstall : command;
  }
  return verb === "create" ? c.stepCreate : verb === "route" ? c.stepRoute : verb === "start" ? c.stepStart : command;
}

type RunMode = "action" | "followed" | "stopped";
type RunPhase = "starting" | "running" | "success" | "failed" | "interrupted";

interface Run {
  readonly name: string;
  readonly mode: RunMode;
  readonly jobSig: string;
  taskId: number;
  hadCheckpoint: boolean;
  observer: tasks.Observer;
  // unwatch ends the watch of the task, once there is one.
  unwatch: () => void;
  phase(): RunPhase;
  bindTask(id: number): void;
  // finish takes the task as the action returned it.
  finish(task: Task | undefined): void;
  // draw brings every part up to date; sync only what follows the VM list.
  draw(): void;
  sync(): void;
  toEnd(): void;
  stop(): void;
}

// listed is true while the VM list has vm, which may have been deleted
// since its create failed. Until the list is read it is taken to be there.
const listed = (vm: string): boolean => data.vms?.some((v) => v.name === vm) ?? true;

// resumable is true while the daemon keeps vm's create, stopped.
const resumable = (vm: string): boolean => (data.createJobs ?? []).some((j) => j.name === vm && j.status !== "running");

const jobOf = (vm: string): CreateJob | undefined => (data.createJobs ?? []).find((j) => j.name === vm);

function jobToTask(job: CreateJob, ended: boolean): Task {
  const steps = job.steps ?? [];
  const failedAt = steps.findIndex((s) => s.state === "failed");
  const remaining = failedAt >= 0 ? steps.slice(failedAt + 1).map((s) => s.command) : [];
  return {
    id: 0,
    title: "Create " + job.name,
    steps,
    done: ended,
    ok: false,
    error: job.error,
    failed_step: job.failed_step || job.current_step,
    eta_sec: null,
    vm_created: job.vm_created,
    can_retry_create: !job.vm_created,
    remaining,
  };
}

// pvm bakes the prepared image in a build VM and keeps it when a step in
// there fails, so the next create goes on from it. Its steps are under
// the image step of `pvm create`; the desktop backend's tests name them
// bake.<step>.
const inBake = (failed: string): boolean => failed.startsWith("image/") || failed.startsWith("bake.");

interface RunOptions {
  firstUse?: boolean;
  mode: RunMode;
  stoppedJob?: CreateJob;
  jobSig?: string;
}

// newRun is the view of one create: the steps, the output of the one in
// view, and how it ended. It follows the task through its observer.
function newRun(r: CreateRequest, opts: RunOptions): Run {
  const firstUse = opts.firstUse === true;
  const started = Date.now();
  let ended = opts.mode === "stopped" ? started : 0;
  let task: Task | null = opts.stoppedJob ? jobToTask(opts.stoppedJob, opts.mode === "stopped") : null;
  // the step whose output shows; null follows the one at work
  let selected: number | null = null;
  const outputs: string[][] = [];
  if (opts.stoppedJob) {
    (task?.steps ?? []).forEach((_, i) => (outputs[i] ??= []));
    for (const o of opts.stoppedJob.logs ?? []) {
      const bucket = (outputs[o.step] ??= []);
      bucket.push(o.line);
      if (bucket.length > tasks.keptLines) {
        bucket.shift();
      }
    }
  }
  let lines: HTMLElement | null = null;
  let scroller: HTMLElement | null = null;
  let placeholder: HTMLElement | null = null;
  let shownStep = -1;

  // the output of the steps shows on request, and when a step fails
  let outputOpen = opts.mode === "stopped" && opts.stoppedJob?.status === "failed";
  const clock = h("span");
  // the time pvm expects is left; empty while it does not say
  const eta = h("span", { class: "run-eta", hidden: true });
  // The state of each step in words and the steps its command reports
  // stay as the list around them is drawn again.
  const states: HTMLElement[] = [];
  const trees: Tree[] = [];
  const headSlot = h("div", { class: "slot" });
  const bar = h("div", { class: "run-bar", role: "progressbar", "aria-valuemin": 0 });
  const away = h("div", { class: "slot" });
  const card = h("div", { class: "run-steps" });
  const stageSlot = h("div", { class: "slot" });
  const actions = h("div", { class: "slot" });
  const termHead = h("div", { class: "term-head" });
  const termBody = h("div", { class: "slot" });
  const term = h("section", { class: "term", lang: "en", hidden: !outputOpen }, termHead, termBody);
  runPanelSlot.replaceChildren(h("section", { class: "panel panel--pad run" }, headSlot, bar, away, card, stageSlot, actions, term));

  const seconds = () => Math.floor(((ended || Date.now()) - started) / 1000);
  const tick = () => (clock.textContent = two(Math.floor(seconds() / 60)) + ":" + two(seconds() % 60));
  const timer = opts.mode === "stopped" ? 0 : window.setInterval(tick, 1000);
  tick();

  const steps = () => task?.steps ?? [];
  // the step at work, else the one that failed, else the last
  function currentStepIdx(): number {
    const all = steps();
    const working = all.findIndex((s) => s.state === "running");
    const failedAt = all.findIndex((s) => s.state === "failed");
    return working >= 0 ? working : failedAt >= 0 ? failedAt : all.length - 1;
  }
  const viewed = () => Math.max(0, Math.min(selected ?? currentStepIdx(), steps().length - 1));
  const phase = (): RunPhase => {
    if (opts.mode === "stopped") {
      return (jobOf(r.name)?.status ?? opts.stoppedJob?.status) === "interrupted" ? "interrupted" : "failed";
    }
    if (ended === 0) {
      return task ? "running" : "starting";
    }
    if (task?.ok) {
      return "success";
    }
    return jobOf(r.name)?.status === "interrupted" ? "interrupted" : "failed";
  };
  // What a failed or interrupted create can do: a create the daemon kept
  // goes on from where it stopped; otherwise one that made no VM runs
  // again, and one that did leads to the VM.
  const after = (): "resume" | "retry" | "exists" | "" => {
    const p = phase();
    if (p !== "failed" && p !== "interrupted") {
      return "";
    }
    return resumable(r.name) ? "resume" : task?.can_retry_create ? "retry" : task?.vm_created && listed(r.name) ? "exists" : "";
  };
  const strong = () => h("strong", { lang: "en" }, r.name);

  const showOutput = (on: boolean) => {
    outputOpen = on;
    term.hidden = !on;
  };

  function drawHead(): void {
    const c = t.create;
    const all = steps();
    const p = phase();
    const updatedAt = jobOf(r.name)?.updated_at ?? opts.stoppedJob?.updated_at ?? "";
    redraw(headSlot, [p, currentStepIdx(), all.length, opts.mode === "stopped" ? updatedAt : ""], () => {
      const route =
        r.exit === "direct" ? c.viaHost : r.exit === "noexit" ? c.viaNone : r.exit === "default" ? c.viaDefault(data.defaultExit ?? "") : c.viaExit(r.exit);
      const working = p === "running" || p === "starting";
      const stopped = p === "failed" || p === "interrupted";
      return [
        h(
          "div",
          { class: "block-head", role: stopped ? "alert" : p === "success" ? "status" : undefined },
          h(
            "h2",
            { class: "block-title" },
            ...(p === "success"
              ? c.ready(mono(r.name))
              : p === "interrupted"
                ? t.jobs.interrupted(mono(r.name))
                : p === "failed"
                  ? c.failed(mono(r.name))
                  : c.creating(mono(r.name))),
          ),
          h(
            "span",
            { class: "hint run-hint" },
            p === "success" ? c.took(Math.floor(seconds() / 60), seconds() % 60, route) : "",
            opts.mode === "stopped" && updatedAt !== "" ? h("span", null, t.jobs.updated, when(updatedAt)) : "",
            working && h("span", { class: "run-clock", role: "timer" }, icon("clock", "sm"), h("span", { class: "sr-only" }, c.elapsed), clock),
            working && eta,
          ),
        ),
        working && firstUse && all.length > 0 && h("p", { class: "hint" }, c.firstUse(r.image)),
      ];
    });
    tasks.showTime(eta, p === "running" || p === "starting" ? task : null);
    const p2 = phase();
    // closing the app leaves the create to the daemon
    part(away, p2 === "running" || p2 === "starting", () => [(p2 === "running" || p2 === "starting") && callout("info", "note", c.leave)]);
    const stopped = p === "failed" || p === "interrupted";
    const where = stopped && task ? tasks.failedStep(task) : "";
    const then = after();
    const rest = task?.remaining ?? [];
    const working = p === "running" || p === "starting";
    const cancelling = busy.has("job:" + r.name);
    const made = task?.vm_created === true && listed(r.name);
    redraw(actions, [p, outputOpen, task?.error, where, then, task?.failed_step, rest, cancelling, made], () => [
      // why it stopped or failed, what that leaves to do, and the commands that did not run
      p === "interrupted" &&
        h(
          "div",
          { class: "run-note" },
          callout(
            "warn",
            "alert",
            h(
              "div",
              { class: "note-stack" },
              where !== "" && h("p", null, ...c.interruptedIn(h("strong", { lang: "en" }, where))),
              h("p", null, t.jobs.interruptedText),
            ),
          ),
          rest.length > 0 && h("p", { class: "hint" }, t.jobs.resumeSteps),
          rest.length > 0 && h("div", { class: "cmd-list" }, ...rest.map(command)),
        ),
      p === "failed" &&
        h(
          "div",
          { class: "run-note" },
          callout(
            "danger",
            "note",
            h(
              "div",
              { class: "note-stack" },
              where !== "" && h("p", null, ...t.progress.failedIn(h("strong", { lang: "en" }, where))),
              h("span", { class: "mono", lang: "en" }, task?.error ?? ""),
            ),
          ),
          then === "resume" && h("p", { class: "hint" }, ...t.jobs.resumeNote(strong())),
          then === "retry" && h("p", { class: "hint" }, ...c.retryNote(strong()), inBake(task?.failed_step ?? "") && t.common.gap + c.retryResumes),
          then === "exists" && h("p", { class: "hint" }, ...c.existsNote(strong())),
          // a create that was stopped before pvm said whether the VM exists
          then === "" && !task?.vm_created && h("p", { class: "hint" }, ...c.notUndone(strong())),
          // a retry runs them, so they are not for the user to run
          rest.length > 0 && h("p", { class: "hint" }, then === "resume" ? t.jobs.resumeSteps : then === "retry" ? c.retrySteps : t.common.notRunSteps),
          rest.length > 0 && h("div", { class: "cmd-list" }, ...rest.map(command)),
        ),
      h(
        "div",
        { class: "row-gap" },
        p === "success" && button(c.openVM(r.name), () => nav.go("vm", r.name), { kind: "primary" }),
        p === "success" && button(c.toApps, () => nav.go("apps")),
        p === "success" && button(c.another, () => back(true), { kind: "ghost" }),
        then === "resume" && button(t.jobs.resume, () => void create(r, false, true), { kind: "primary", icon: "play", disabled: cancelling, label: t.jobs.resumeOf(r.name), key: "create:resume" }),
        then === "resume" && made && button(c.openVM(r.name), () => nav.go("vm", r.name), { icon: "server", key: "create:open" }),
        then === "resume" &&
          button(
            t.jobs.cancel,
            () => {
              const job = jobOf(r.name);
              if (job) {
                jobs.cancel(job);
              }
            },
            { kind: "ghost", disabled: cancelling, label: t.jobs.cancelOf(r.name), key: "create:cancel" },
          ),
        then === "retry" && button(t.common.retry, () => void create(r), { kind: "primary", icon: "refresh", label: c.retryOf(r.name), key: "create:retry" }),
        then === "exists" && button(c.openVM(r.name), () => nav.go("vm", r.name), { kind: "primary", icon: "server", key: "create:open" }),
        p === "failed" && then !== "resume" && button(c.back, () => back(false), { kind: then === "" ? "primary" : undefined, key: "create:back" }),
        working && button(t.jobs.cancel, () => jobs.cancelRunning(r.name), { kind: "ghost", disabled: cancelling, label: t.jobs.cancelOf(r.name), key: "create:cancel" }),
        button(
          outputOpen ? c.hideOutput : c.showOutputs,
          () => {
            showOutput(!outputOpen);
            draw();
            focusKey("create:output");
          },
          { kind: "ghost", key: "create:output" },
        ),
      ),
    ]);
  }

  function drawSteps(): void {
    const c = t.create;
    const all = steps();
    const done = all.filter((s) => s.state === "done").length;
    bar.setAttribute("aria-label", c.progress(r.name, done, all.length));
    bar.setAttribute("aria-valuemax", String(all.length));
    bar.setAttribute("aria-valuenow", String(done));
    redraw(bar, all.map((s) => s.state), () => all.map((s) => h("span", { class: "run-seg", "data-state": s.state })));
    card.setAttribute("aria-label", c.steps);
    all.forEach((_, i) => {
      states[i] ??= h("span", { class: "step-state" });
      trees[i] ??= stepTree();
    });
    // the steps are drawn again around the one that has the focus
    within(card, () =>
      redraw(card, [all.map((s) => [s.command, s.state]), viewed()], () => [
        h(
          "ol",
          { class: "steps" },
          ...all.map((s, i) =>
            h(
              "li",
              { class: "step", "data-state": s.state },
              tasks.stepMark(s.state),
              h(
                "button",
                {
                  type: "button",
                  class: "step-pick",
                  "aria-pressed": String(i === viewed()),
                  "aria-label": c.showOutput(s.command),
                  "data-key": "create:step-output:" + i,
                  onclick: () => {
                    // the step at work is followed again when it is picked
                    selected = i === currentStepIdx() && phase() === "running" ? null : i;
                    showOutput(true);
                    draw();
                  },
                },
                h("span", { class: "step-line" }, h("span", { class: "step-name" }, stepName(s.command)), states[i]),
              ),
              trees[i].el,
            ),
          ),
        ),
      ]),
    );
    all.forEach((s, i) => {
      states[i].textContent = tasks.stepState(s);
      if (task) {
        trees[i].update(s, task);
      }
    });
  }

  function drawTerminal(): void {
    const c = t.create;
    const shown = viewed();
    const step = steps()[shown];
    term.setAttribute("aria-label", c.output);
    const kept = outputs[shown] ?? [];
    const live = step?.state === "running";
    redraw(termHead, [shown, step, live ? 0 : kept.length], () => [
      h("span", { "aria-hidden": "true" }, ">"),
      h("strong", null, step?.command ?? ""),
      live && h("span", { class: "term-live", lang: document.documentElement.lang }, h("span", { class: "dot dot--pulse", "aria-hidden": "true" }), c.live),
      step &&
        !live &&
        h("span", { class: "term-live term-live--idle", lang: document.documentElement.lang }, step.state === "pending" ? c.notRun : c.lines(t.common.stepState[step.state], kept.length)),
    ]);
    redraw(termBody, [shown, step?.state], () => {
      shownStep = shown;
      lines = h("div");
      lines.append(...kept.map(tasks.logLine));
      placeholder =
        kept.length > 0 || live || !step ? null : h("span", { class: "log-line", "data-kind": "dim", lang: document.documentElement.lang }, step.state === "pending" ? c.noOutput : c.silent);
      scroller = h(
        "div",
        { class: "term-body", role: "log", tabindex: 0, "aria-label": step ? c.outputOf(step.command) : c.output },
        lines,
        placeholder,
        live && h("span", { class: "caret", "aria-hidden": "true" }),
      );
      return [scroller];
    });
  }

  // The stages come from the VM list, which says where the VM is; the
  // output only tells it in words.
  function sync(): void {
    const vm = data.vms?.find((v) => v.name === r.name);
    // a start that reports its steps shows them in the list instead
    const following = ended === 0 && task !== null && viewed() === currentStepIdx() && (steps()[currentStepIdx()]?.substeps.length ?? 0) === 0;
    redraw(stageSlot, [following, vm?.state, vm?.stage], () => {
      const bars = following && vm?.state === "starting" ? stageBars(vm.stage, true) : null;
      return [bars && h("div", { class: "run-stages" }, bars)];
    });
  }

  function toEnd(): void {
    // the page is put back after this call
    requestAnimationFrame(() => {
      if (scroller && selected === null) {
        scroller.scrollTop = scroller.scrollHeight;
      }
    });
  }

  function draw(): void {
    drawHead();
    drawSteps();
    const before = scroller;
    drawTerminal();
    sync();
    if (scroller && scroller !== before) {
      scroller.scrollTop = scroller.scrollHeight;
    }
  }

  const observer: tasks.Observer = {
    update(next) {
      task = next;
      if (next.done && ended === 0) {
        ended = Date.now();
        if (timer) {
          window.clearInterval(timer);
        }
        if (!next.ok && jobOf(r.name)?.status !== "interrupted") {
          showOutput(true);
        }
      }
      next.steps.forEach((_, i) => (outputs[i] ??= []));
      draw();
      drawPageHead();
    },
    append(step, line) {
      const kept = (outputs[step] ??= []);
      kept.push(line);
      if (kept.length > tasks.keptLines) {
        kept.shift();
      }
      if (step === shownStep && lines && scroller) {
        placeholder?.remove();
        placeholder = null;
        tasks.appendLine(lines, line, scroller);
      }
    },
  };

  draw();
  const run: Run = {
    name: r.name,
    mode: opts.mode,
    jobSig: opts.jobSig ?? "",
    taskId: 0,
    hadCheckpoint: opts.mode !== "action" || opts.stoppedJob !== undefined,
    observer,
    unwatch: () => {},
    phase,
    bindTask(id) {
      if (run.taskId === id) {
        return;
      }
      run.unwatch();
      run.taskId = id;
      run.unwatch = tasks.watch(id, observer);
    },
    finish(result) {
      ended = Date.now();
      if (timer) {
        window.clearInterval(timer);
      }
      if (result) {
        task = result;
      }
      if (!task?.ok && jobOf(r.name)?.status !== "interrupted") {
        showOutput(true);
      }
      draw();
      drawPageHead();
    },
    draw,
    sync,
    toEnd,
    stop() {
      if (timer) {
        window.clearInterval(timer);
      }
      run.unwatch();
    },
  };
  return run;
}

let current: Run | null = null;
let pickedJob = "";

function showRun(on: boolean): void {
  wizard.hidden = on;
  runBody.hidden = !on;
  drawPageHead();
}

function drawPageHead(): void {
  const lede = current && current.phase() !== "success" ? t.create.runLede : t.create.wizard.lede;
  redraw(head, [lede], () => [h("div", null, h("h1", { class: "page-title" }, t.create.title), h("p", { class: "page-sub" }, lede))]);
}

function leaveRunToWizard(): void {
  current?.stop();
  current = null;
  runJobsSlot.replaceChildren();
  runPanelSlot.replaceChildren();
  showRun(false);
  if (nav.current === "create") {
    enter();
  }
}

function jobSignature(j: CreateJob): string {
  return JSON.stringify([j.status, j.updated_at, j.failed_step, j.current_step, j.error, j.vm_created, j.completed_steps, j.steps?.length ?? 0, j.logs?.length ?? 0]);
}

function syncCreateJobs(): void {
  const list = data.createJobs ?? [];
  const showTabs = list.length > 1 && current?.phase() !== "success";
  redraw(
    runJobsSlot,
    [showTabs, list.map((j) => [j.name, j.status]), pickedJob],
    () =>
      !showTabs
        ? []
        : [
            h(
              "div",
              { class: "tabs", role: "tablist", "aria-label": t.jobs.title },
              ...list.map((j) =>
                h(
                  "button",
                  {
                    type: "button",
                    class: "tab",
                    role: "tab",
                    "aria-selected": String(j.name === (current?.name || pickedJob)),
                    "data-key": "create:job-tab:" + j.name,
                    onclick: () => {
                      pickedJob = j.name;
                      syncCreateJobs();
                    },
                  },
                  h("span", { lang: "en" }, j.name),
                  " · ",
                  j.status === "running" ? t.tasks.running : j.status === "interrupted" ? t.jobs.stoppedHere : t.tasks.failed,
                ),
              ),
            ),
          ],
  );

  if (current?.mode === "action") {
    const p = current.phase();
    if (p === "starting" || p === "running" || p === "success") {
      if (current.taskId === 0) {
        const live = tasks.liveId("Create " + current.name);
        if (live !== undefined) {
          current.bindTask(live);
        }
      }
      return;
    }
  }

  let job = list.find((j) => j.name === pickedJob) ?? list.find((j) => j.status === "running") ?? list[0];

  if (!job) {
    if (current?.mode === "stopped") {
      leaveRunToWizard();
    } else if (current?.mode === "followed" && current.phase() !== "success" && !tasks.live("Create " + current.name)) {
      leaveRunToWizard();
    } else if (current?.mode === "action" && (current.phase() === "failed" || current.phase() === "interrupted") && current.hadCheckpoint) {
      leaveRunToWizard();
    }
    return;
  }

  pickedJob = job.name;
  if (job.status === "running") {
    if (current && current.name === job.name && (current.mode === "action" || current.mode === "followed") && (current.phase() === "starting" || current.phase() === "running")) {
      if (current.taskId === 0) {
        const live = tasks.liveId("Create " + job.name);
        if (live !== undefined) {
          current.bindTask(live);
        }
      }
      return;
    }
    current?.stop();
    const run = newRun(job.request, { mode: "followed", stoppedJob: job });
    current = run;
    showRun(true);
    const live = tasks.liveId("Create " + job.name);
    if (live !== undefined) {
      run.bindTask(live);
    } else {
      run.unwatch = tasks.whenStarted("Create " + job.name, (id) => {
        if (current === run) {
          run.bindTask(id);
        }
      });
    }
    return;
  }

  const sig = jobSignature(job);
  if (current?.mode === "stopped" && current.name === job.name && current.jobSig === sig) {
    current.draw();
    return;
  }
  if (current?.mode === "action" && current.name === job.name) {
    current.hadCheckpoint = true;
    if (job.status !== "interrupted") {
      current.draw();
      return;
    }
  }
  current?.stop();
  current = newRun(job.request, { mode: "stopped", stoppedJob: job, jobSig: sig });
  showRun(true);
}

// back returns from the run to the wizard: to the review after a failure,
// to the start for another VM.
function back(again: boolean): void {
  current?.stop();
  current = null;
  runJobsSlot.replaceChildren();
  runPanelSlot.replaceChildren();
  showRun(false);
  if (again) {
    reset();
    return;
  }
  at = "review";
  motion = "";
  enter();
}

// create runs r and shows it. reveal opens the task drawer at the new
// task, as when it was asked for from there. resuming goes on with the
// create the daemon kept, from where it failed.
async function create(r: CreateRequest, reveal = false, resuming = false): Promise<void> {
  current?.stop();
  pickedJob = r.name;
  const mine = { request: r, task: 0 };
  kept.set(r.name, mine);
  // an earlier failure of this name cannot be run again beside this one
  tasks.offersChanged();
  const prevJob = resuming ? jobOf(r.name) : undefined;
  const run = newRun(r, {
    firstUse: !resuming && (images ?? []).some((i) => i.spec === r.image && !i.golden),
    mode: "action",
    stoppedJob: prevJob,
  });
  current = run;
  showRun(true);
  // An action learns its task only when it ends; the steps show while
  // they run, from the first snapshot on.
  const cancel = tasks.whenStarted("Create " + r.name, (id) => {
    mine.task = id;
    run.bindTask(id);
    if (reveal) {
      tasks.reveal(id);
    }
  });

  const { task, error } = await actStart(r.name, () => (resuming ? backend().ResumeCreateVM(r.name) : backend().CreateVM(r)), true);
  cancel();
  // the request is done with once the VM is there, or when nothing ran
  if ((task?.ok || error !== undefined) && kept.get(r.name) === mine) {
    kept.delete(r.name);
  }
  if (task?.ok && filled && r === fromFilled) {
    filled = fromFilled = null;
    carried = { scale: newAppConfig.scale, render_cpus: newAppConfig.render_cpus, audio_silence: newAppConfig.audio_silence };
  }
  tasks.offersChanged();
  const shown = current === run && nav.current === "create";
  if (error !== undefined) {
    if (current === run) {
      if (resuming && jobOf(r.name)) {
        syncCreateJobs();
      } else {
        // refused before anything ran: back to the review with the reason
        back(false);
        failure = { what: "", detail: error };
        draw();
      }
    }
    if (!shown) {
      toast(t.common.notRun, error);
    }
    return;
  }
  if (current === run) {
    if (jobOf(r.name)) {
      run.hadCheckpoint = true;
    }
    run.finish(task);
  }
  if (!task?.ok && !shown) {
    toast(t.common.failed("Create " + r.name), task?.error ?? "");
  }
}

// offer is what the task drawer shows on a failed create.
function offer(task: Task): tasks.CreateOffer | null {
  if (!task.done || task.ok || (!task.can_retry_create && !task.vm_created)) {
    return null;
  }
  const mine = [...kept.values()].find((k) => k.task === task.id);
  const vm = mine?.request.name ?? tasks.createName(task);
  if (vm === "") {
    return null;
  }
  return {
    vm,
    resume: resumable(vm) ? () => jobs.resume(vm) : undefined,
    retry: task.can_retry_create && mine ? () => void create(mine.request, true) : undefined,
    resumes: inBake(task.failed_step),
    open:
      task.vm_created && listed(vm)
        ? () => {
            tasks.setOpen(false);
            nav.go("vm", vm);
          }
        : undefined,
  };
}
tasks.failedCreate.offer = offer;
createForm.prefill = prefill;
createForm.resume = (name: string) => {
  const job = jobOf(name);
  if (job) {
    pickedJob = name;
    void create(job.request, false, true);
  }
};

// A failed create leads to its VM only while the VM is there, and goes
// on only while the daemon keeps it. The steps follow the exits, builds
// and VMs as they change.
let names = "";
onChange(() => {
  const now = (data.vms ?? []).map((v) => v.name).join(" ") + "|" + (data.createJobs ?? []).map((j) => j.name + ":" + j.status).join(" ");
  if (now !== names) {
    names = now;
    tasks.offersChanged();
    current?.draw();
  }
  syncCreateJobs();
  draw();
});

onLanguage(() => {
  drawPageHead();
  cpus.label();
  mem.label();
  disk.label();
  motion = "";
  view = null;
  draw();
  current?.draw();
});
drawPageHead();
cpus.label();
mem.label();
disk.label();

export function render(): HTMLElement {
  syncCreateJobs();
  current?.sync();
  if (!current) {
    draw();
  }
  return page;
}

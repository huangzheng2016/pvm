// Launches: a program opening from its tile, the app menu or a shortcut,
// followed from the click to its window. Its tile shows how far it is.
// A shortcut's launch also shows a card at the bottom right, as in the
// design: inside the window when the window is open, or, when it is
// minimised, the window itself becomes the card (LaunchCard) until the
// launch is over. An open window is never taken away from the user.

import { backend, errorText, onTask, openURL, windowIsMinimised, type Task } from "./api";
import { button, dialog, h, type Child } from "./dom";
import { t } from "./i18n";
import { icon } from "./icons";
import { platform, xpraAvailable } from "./shell";
import { data, nav, touched } from "./store";
import * as tasks from "./tasks";
import { stageNames } from "./vms";

type Phase = "ask" | "start" | "open" | "done" | "fail" | "cancel";

export interface Launching {
  key: string;
  vm: string;
  name: string;
  // title is the title of its task, by which the task is found
  title: string;
  art: () => HTMLElement;
  phase: Phase;
  // when pvm app began, for the part of the bar it takes
  openedAt: number;
  task: Task | null;
  error: string;
  failedIn: "start" | "open";
  card: boolean;
  // go starts it: after the question, or once more
  go: () => void;
  // what the card last showed, so it is drawn again only on a change
  drawn: string;
}

// the last launch of each program, by its key
const launches = new Map<string, Launching>();

// A VM's start takes this share of the bar and pvm app the rest, as in the
// design; pvm app tells nothing of its progress, so its part eases on.
const startShare = 0.72;
const openPace = 2500;

export interface LaunchSpec {
  key: string;
  vm: string;
  name: string;
  title: string;
  art: () => HTMLElement;
  card: boolean;
  go: () => void;
}

// begin follows a launch that starts now; start says the VM starts first.
export function begin(spec: LaunchSpec, start: boolean): Launching {
  const l: Launching = { ...spec, phase: start ? "start" : "open", openedAt: Date.now(), task: null, error: "", failedIn: "start", drawn: "" };
  launches.set(spec.key, l);
  changed();
  return l;
}

// ask shows a card that asks before the VM starts, for a shortcut.
export function ask(spec: LaunchSpec): void {
  launches.set(spec.key, { ...spec, phase: "ask", openedAt: 0, task: null, error: "", failedIn: "start", drawn: "" });
  changed();
}

// follow takes the end of a launch from its call.
export function follow(l: Launching, run: Promise<Task>): void {
  run.then(
    (task) => settle(l, task),
    (e) => {
      l.phase = "fail";
      l.error = errorText(e);
      changed();
    },
  );
}

// active is the launch of a program while it runs, for its tile.
export function active(key: string): Launching | undefined {
  const l = launches.get(key);
  return l && (l.phase === "start" || l.phase === "open") ? l : undefined;
}

// ensureXpra says how to install the Xpra client that shows VM windows on
// this host, and returns false when it is not installed.
export function ensureXpra(): boolean {
  if (xpraAvailable()) {
    return true;
  }
  const p = platform();
  const how = p === "darwin" ? t.launch.xpraMac : p === "linux" ? t.launch.xpraLinux : t.launch.xpraWindows;
  const url = p === "darwin" ? "https://xpra.org/dists/macos/" : "https://xpra.org/";
  dialog({
    title: [t.launch.xpraTitle],
    content: [
      h("p", null, t.launch.xpraText),
      h("p", null, how),
      p !== "windows" && h("div", { class: "row-gap" }, button(t.launch.xpraDownload, () => openURL(url), { size: "sm", icon: "route", key: "xpra:download" })),
    ],
    submit: t.common.dismiss,
    narrow: true,
    onSubmit: () => {},
  });
  return false;
}

function settle(l: Launching, task: Task): void {
  l.task = task;
  if (!task.done) {
    const at = task.steps.findIndex((s) => s.state === "running");
    const phase = at >= 0 && at === task.steps.length - 1 ? "open" : "start";
    if (phase === "open" && l.phase !== "open") {
      l.openedAt = Date.now();
    }
    l.phase = phase;
  } else if (task.ok) {
    l.phase = "done";
  } else if (task.remaining.length > 0 && task.steps.some((s) => s.state === "done") && !task.steps.some((s) => s.state === "failed")) {
    // stopped before pvm app: what the card's Cancel asked
    l.phase = "cancel";
  } else {
    l.failedIn = task.steps.findIndex((s) => s.state === "failed") === task.steps.length - 1 ? "open" : "start";
    l.phase = "fail";
    l.error = task.error.split("\n")[0];
  }
  changed();
}

// progress is how far a launch is, from 0 to 1.
function progress(l: Launching): number {
  if (l.phase === "done" || l.phase === "fail") {
    return 1;
  }
  if (l.phase === "start") {
    const vm = data.vms?.find((v) => v.name === l.vm);
    const at = vm?.state === "starting" ? stageNames.indexOf(vm.stage) : -1;
    return startShare * (at < 0 ? 0.04 : (at + 0.5) / stageNames.length);
  }
  const base = l.task && l.task.steps.length > 1 ? startShare : 0;
  return Math.min(0.97, base + (1 - base) * (1 - Math.exp(-(Date.now() - l.openedAt) / openPace)));
}

// bar is the progress bar of a launch; tick keeps it moving.
export function bar(l: Launching, kind = ""): HTMLElement {
  const fill = h("i");
  fill.style.width = Math.round(progress(l) * 100) + "%";
  return h("div", { class: "progress" + (kind ? " progress--" + kind : ""), role: "progressbar", "aria-label": t.launch.progress(l.name), "data-launch": l.key }, fill);
}

let ticking = 0;
function tick(): void {
  const running = [...launches.values()].filter((l) => l.phase === "start" || l.phase === "open");
  for (const el of document.querySelectorAll<HTMLElement>("[data-launch]")) {
    const l = launches.get(el.dataset.launch!);
    const fill = el.firstElementChild as HTMLElement | null;
    if (l && fill) {
      fill.style.width = Math.round(progress(l) * 100) + "%";
    }
  }
  // the stage the card names changes with the VM
  drawCards();
  if (running.length === 0) {
    window.clearInterval(ticking);
    ticking = 0;
  }
}

function changed(): void {
  if (!ticking && [...launches.values()].some((l) => l.phase === "start" || l.phase === "open")) {
    ticking = window.setInterval(tick, 250);
  }
  for (const l of launches.values()) {
    if (l.phase === "done" && l.card && !doneTimers.has(l)) {
      doneTimers.add(l);
      // an opened program needs nothing more: its card goes
      window.setTimeout(() => close(l), 2500);
    }
  }
  drawCards();
  touched();
}
const doneTimers = new WeakSet<Launching>();

// The cards, at the bottom right of the window or as the window.
export const cardBox = h("div", { class: "lcards", role: "region" });
let cardMode = false;
let cardSize = "";

function close(l: Launching): void {
  l.card = false;
  if (l.phase === "ask") {
    launches.delete(l.key);
  }
  changed();
}

function cardOf(l: Launching): { el: HTMLElement; shown: string } {
  const vm = data.vms?.find((v) => v.name === l.vm);
  const stage = vm?.state === "starting" && vm.stage !== "" ? vm.stage : "";
  let msg: Child = "";
  let sub: Child = "";
  let mark: Child = null;
  let progressBar: Child = null;
  const acts: HTMLElement[] = [];
  const act = (label: string, run: () => void, kind: "" | "ghost" | "primary" = "") => acts.push(button(label, run, { size: "sm", kind: kind || undefined, key: "card:" + l.key + ":" + label }));
  switch (l.phase) {
    case "ask":
      msg = t.launch.ask(l.vm, l.name);
      sub = t.launch.askHint;
      act(t.launch.cancel, () => close(l), "ghost");
      act(t.launch.startAndOpen(l.vm), () => l.go(), "primary");
      break;
    case "start":
    case "open":
      msg = l.phase === "start" ? t.launch.startingVM(l.vm) : t.launch.opening(l.name);
      sub = l.phase === "start" ? (stage ? t.common.stage(stageNames.indexOf(stage) + 1, stageNames.length, stage) : "") : h("code", { lang: "en" }, l.task?.steps.at(-1)?.command ?? "");
      progressBar = bar(l);
      // pvm app, once it runs, goes to its end: only the start can be cut
      if (l.phase === "start" && l.task) {
        const id = l.task.id;
        act(t.launch.cancel, () => void backend().StopTask(id), "ghost");
      }
      act(t.launch.show, () => void showApp(l));
      break;
    case "done":
      msg = t.launch.opened(l.name);
      mark = h("span", { class: "badge-ok", "aria-hidden": "true" }, icon("check"));
      progressBar = bar(l, "ok");
      break;
    case "fail":
      msg = h("span", { lang: "en" }, l.error);
      sub = l.failedIn === "start" ? t.launch.failedStart : t.launch.failedOpen;
      mark = h("span", { class: "badge-err", "aria-hidden": "true" }, icon("cross"));
      progressBar = bar(l, "fail");
      act(t.launch.close, () => close(l), "ghost");
      if (l.task) {
        const id = l.task.id;
        act(t.launch.details, () => void showApp(l, id));
      }
      act(
        t.launch.retry,
        () => {
          l.card = false;
          l.go();
        },
        "primary",
      );
      break;
    case "cancel":
      msg = t.launch.cancelled(l.name);
      sub = t.launch.keepsStarting(l.vm);
      act(t.launch.close, () => close(l), "ghost");
      break;
  }
  const el = h(
    "div",
    { class: "lcard", role: "status", "aria-label": l.name + " · " + l.vm },
    h(
      "div",
      { class: "lcard-top" },
      h("span", { class: "lcard-icon" }, l.art(), mark),
      h(
        "div",
        { class: "grow" },
        h("div", { class: "lcard-title" }, h("span", { lang: "en" }, l.name), " · ", h("span", { lang: "en" }, l.vm)),
        h("div", { class: "lcard-msg" + (l.phase === "fail" ? " lcard-msg--err" : "") }, msg),
        h("div", { class: "lcard-sub" }, sub),
      ),
    ),
    progressBar,
    acts.length > 0 && h("div", { class: "lcard-acts" }, ...acts),
  );
  return { el, shown: [l.phase, stage, l.error, l.task?.id ?? "", l.task?.steps.at(-1)?.command ?? ""].join("|") };
}

// showApp leaves the card for the window, at the task when there is one.
async function showApp(l: Launching, task?: number): Promise<void> {
  l.card = false;
  changed();
  await leaveCard(true);
  if (task !== undefined) {
    tasks.reveal(task);
  } else {
    nav.go("apps");
  }
}

function drawCards(): void {
  const shown = [...launches.values()].filter((l) => l.card);
  let redrawn = shown.length !== cardBox.childElementCount;
  const cards = shown.map((l, i) => {
    const old = cardBox.children[i] as HTMLElement | undefined;
    const next = cardOf(l);
    if (old && l.drawn === next.shown && old.dataset.card === l.key) {
      return old;
    }
    redrawn = true;
    l.drawn = next.shown;
    next.el.dataset.card = l.key;
    return next.el;
  });
  if (redrawn) {
    const focused = document.activeElement instanceof HTMLElement && cardBox.contains(document.activeElement) ? document.activeElement.dataset.key : undefined;
    cardBox.replaceChildren(...cards);
    if (focused) {
      cardBox.querySelector<HTMLElement>(`[data-key="${CSS.escape(focused)}"]`)?.focus({ preventScroll: true });
    }
  }
  cardBox.setAttribute("aria-label", t.launch.cards);
  void fitCard(shown.length);
}

// fitCard keeps the window the size of its cards while it is the card,
// and gives it back when the last card goes.
async function fitCard(count: number): Promise<void> {
  if (!cardMode) {
    return;
  }
  if (count === 0) {
    await leaveCard(false);
    return;
  }
  const size = Math.ceil(cardBox.scrollWidth) + "x" + Math.ceil(cardBox.scrollHeight);
  if (size !== cardSize) {
    cardSize = size;
    await backend()
      .LaunchCard(Math.ceil(cardBox.scrollWidth), Math.ceil(cardBox.scrollHeight))
      .catch((e) => console.warn("launch card: " + errorText(e)));
  }
}

// fromShortcut shows a shortcut's launch: a minimised window, as a
// shortcut that started the app leaves it, becomes the card; an open one
// stays as it is and shows the card inside.
export async function fromShortcut(): Promise<void> {
  if (cardMode || !(await windowIsMinimised())) {
    return;
  }
  cardMode = true;
  cardSize = "";
  document.documentElement.classList.add("card-mode");
  drawCards();
}

async function leaveCard(show: boolean): Promise<void> {
  if (!cardMode) {
    return;
  }
  cardMode = false;
  document.documentElement.classList.remove("card-mode");
  await backend()
    .EndLaunchCard(show)
    .catch((e) => console.warn("launch card: " + errorText(e)));
}

// listen follows the tasks of launches: a launch's call answers only when
// its task is over, and the task says on the way which step it is at.
export function listen(): void {
  onTask((task) => {
    for (const l of launches.values()) {
      if ((l.phase === "start" || l.phase === "open") && (l.task?.id === task.id || (l.task === null && task.title === l.title && !task.done))) {
        settle(l, task);
        return;
      }
    }
  });
}

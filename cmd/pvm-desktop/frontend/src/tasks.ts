// Tasks are the commands the app runs. The backend sends a snapshot on
// every step change and each output line as it is printed; this module
// keeps them and draws them in the task drawer. Create watches its own
// task through watch.

import { backend, errorText, onTask, onTaskOutput, type Step, type Task } from "./api";
import { badge, button, callout, command, dot, h, iconButton, spinner } from "./dom";
import { toast } from "./store";
import { onLanguage, t } from "./i18n";
import { icon } from "./icons";

const keptTasks = 30;
export const keptLines = 2000;

// Observer follows one task: every snapshot, and every line as it comes.
export interface Observer {
  update(task: Task): void;
  append(step: number, line: string): void;
}

interface Entry {
  task: Task;
  output: string[][];
  // when the page first heard of the task, and when it ended
  started: number;
  ended: number;
  observers: Set<Observer>;
}

const entries = new Map<number, Entry>();
const starts: { title: string; found: (id: number) => void }[] = [];

export function statusBadge(task: Task): HTMLElement {
  if (!task.done) {
    return badge(t.tasks.running, "accent", dot(true));
  }
  return task.ok ? badge(t.tasks.done, "ok", dot()) : badge(t.tasks.failed, "danger", dot());
}

// stepMark is the round sign in front of a step.
export function stepMark(state: Step["state"]): HTMLElement {
  const sign = state === "running" ? spinner() : state === "done" ? icon("check") : state === "failed" ? icon("cross") : null;
  return h("span", { class: "step-mark", "aria-hidden": "true" }, sign);
}

// logLine is one line of output: always a text node.
export const logLine = (line: string): HTMLElement => h("span", { class: "log-line" }, line);

// appendLine adds a line to a log and stays at the end of scroller, the
// box that scrolls it, when it was there.
export function appendLine(log: HTMLElement, line: string, scroller = log): void {
  const atEnd = scroller.scrollHeight - scroller.scrollTop - scroller.clientHeight < 8;
  log.append(logLine(line));
  while (log.childElementCount > keptLines) {
    log.firstElementChild?.remove();
  }
  if (atEnd) {
    scroller.scrollTop = scroller.scrollHeight;
  }
}

function since(from: number, now: string, minutes: (n: number) => string, hours: (n: number) => string): string {
  const passed = Math.floor((Date.now() - from) / 60000);
  if (passed < 1) {
    return now;
  }
  return passed < 60 ? minutes(passed) : hours(Math.floor(passed / 60));
}

interface PanelView extends Observer {
  el: HTMLElement;
  tick(): void;
  // open shows the steps and their output
  open(on: boolean): void;
}

interface Row {
  item: HTMLElement;
  mark: HTMLElement;
  state: HTMLElement;
  toggle: HTMLButtonElement;
  log: HTMLElement;
  is: Step["state"] | "";
  lines: number;
  // chosen is what the user asked for with the toggle, when they did.
  chosen: boolean | undefined;
}

// A task is a line with its state, a bar while it runs, and its steps
// with their output under it once opened.
function panelView(entry: Entry): PanelView {
  const mark = h("span", { class: "task-mark", "aria-hidden": "true" });
  const status = h("span", { class: "task-status" });
  const time = h("span", { class: "task-time" });
  const head = h(
    "button",
    { type: "button", class: "task-head", "aria-expanded": "false", onclick: () => open(head.getAttribute("aria-expanded") !== "true") },
    mark,
    h("span", { class: "task-words" }, h("span", { class: "task-title", lang: "en" }, entry.task.title), status),
    time,
  );
  const fill = h("i");
  const bar = h("div", { class: "meter task-bar", "aria-hidden": "true" }, fill);
  const steps = h("ol", { class: "steps" });
  const result = h("div", { class: "task-result" });
  let asked = false;
  const stop = button(
    t.tasks.stop,
    () => {
      asked = true;
      stop.disabled = true;
      stop.textContent = t.tasks.stopping;
      backend()
        .StopTask(entry.task.id)
        .catch((e) => {
          asked = false;
          toast(t.tasks.stop, errorText(e));
        });
    },
    { size: "sm" },
  );
  const stopRow = h("div", { class: "task-stop" }, stop, h("span", { class: "hint" }, t.tasks.stopHint));
  const detail = h("div", { class: "task-detail", hidden: true }, steps, result, stopRow);
  const el = h("article", { class: "task" }, head, bar, detail);
  const rows: Row[] = [];

  function open(on: boolean): void {
    head.setAttribute("aria-expanded", String(on));
    detail.hidden = !on;
  }

  // the step at work and a failed one show their output
  function draw(row: Row): void {
    const shown = row.lines > 0 && (row.chosen ?? (row.is === "running" || row.is === "failed"));
    const wasHidden = row.log.hidden === true;
    row.log.hidden = !shown;
    if (shown && wasHidden) {
      // shown again: start at the newest line
      row.log.scrollTop = row.log.scrollHeight;
    }
    row.toggle.hidden = row.lines === 0;
    row.toggle.textContent = shown ? t.tasks.hideOutput : t.tasks.showOutput(row.lines);
    row.toggle.setAttribute("aria-expanded", String(shown));
  }

  function newRow(step: Step): Row {
    const log = h("div", { class: "log", role: "log", lang: "en", tabindex: 0, hidden: true, "aria-label": t.tasks.outputOf(step.command) });
    const toggle = h("button", {
      type: "button",
      class: "step-toggle",
      hidden: true,
      onclick: () => {
        row.chosen = row.log.hidden === true;
        draw(row);
      },
    });
    const state = h("span", { class: "step-state" });
    const item = h(
      "li",
      { class: "step" },
      h("span"),
      h("div", { class: "step-body" }, h("div", { class: "step-line" }, h("code", { class: "step-cmd", lang: "en" }, step.command), state), toggle, log),
    );
    const row: Row = { item, mark: item.firstElementChild as HTMLElement, state, toggle, log, is: "", lines: 0, chosen: undefined };
    return row;
  }

  function tick(): void {
    time.textContent = entry.task.done
      ? since(entry.ended, t.tasks.justNow, t.tasks.minutesAgo, t.tasks.hoursAgo)
      : since(entry.started, t.tasks.startedNow, t.tasks.startedMinutes, t.tasks.startedHours);
  }

  function append(step: number, line: string): void {
    const row = rows[step];
    if (!row) {
      return;
    }
    appendLine(row.log, line);
    row.lines = Math.min(row.lines + 1, keptLines);
    draw(row);
  }

  function update(task: Task): void {
    task.steps.forEach((step, i) => {
      if (!rows[i]) {
        rows[i] = newRow(step);
        steps.append(rows[i].item);
      }
      const row = rows[i];
      if (row.is !== step.state) {
        row.is = step.state;
        row.item.dataset.state = step.state;
        row.state.textContent = t.common.stepState[step.state];
        const sign = stepMark(step.state);
        row.mark.replaceWith(sign);
        row.mark = sign;
        draw(row);
      }
    });
    const at = task.steps.findIndex((s) => s.state === "running");
    const done = task.steps.filter((s) => s.state === "done").length;
    el.dataset.state = !task.done ? "running" : task.ok ? "done" : "failed";
    mark.replaceChildren(!task.done ? spinner(true) : icon(task.ok ? "check" : "cross", "sm"));
    status.classList.toggle("err-text", task.done && !task.ok);
    status.textContent = !task.done
      ? t.tasks.stepOf(Math.max(at, done) + 1, task.steps.length) + (at >= 0 ? " · " + task.steps[at].command : "")
      : task.ok
        ? t.tasks.done
        : t.tasks.failedWith(task.error.split("\n")[0]);
    bar.hidden = task.done;
    fill.style.width = Math.round(((done + (at >= 0 ? 0.5 : 0)) / task.steps.length) * 100) + "%";
    // only steps that have not started can still be skipped
    stopRow.hidden = task.done || task.steps.length - done - (at >= 0 ? 1 : 0) === 0;
    if (!asked) {
      stop.disabled = false;
      stop.textContent = t.tasks.stop;
    }
    tick();
    result.replaceChildren();
    if (task.done && !task.ok) {
      result.append(callout("danger", "alert", h("span", { lang: "en" }, task.error)));
      if (task.remaining.length > 0) {
        result.append(h("p", { class: "hint" }, t.common.notRunSteps), h("div", { class: "cmd-list" }, ...task.remaining.map(command)));
      }
    }
  }

  return { el, update, append, tick, open };
}

// replay brings an observer up to what a task has shown so far.
function replay(entry: Entry, observer: Observer): void {
  observer.update(entry.task);
  entry.output.forEach((lines, step) => lines.forEach((line) => observer.append(step, line)));
}

// watch follows a task from its start, including the output it printed
// before now. The result ends the watch.
export function watch(id: number, observer: Observer): () => void {
  const entry = entries.get(id);
  if (!entry) {
    return () => {};
  }
  entry.observers.add(observer);
  replay(entry, observer);
  return () => void entry.observers.delete(observer);
}

// whenStarted calls found once, with the id of the next new task of
// that title. An action learns its task only when it ends, and Create
// shows the steps while they run. The result cancels the wait.
export function whenStarted(title: string, found: (id: number) => void): () => void {
  const wait = { title, found };
  starts.push(wait);
  return () => {
    const at = starts.indexOf(wait);
    if (at >= 0) {
      starts.splice(at, 1);
    }
  };
}

const views = new Map<number, PanelView>();

const title = h("h2", { class: "drawer-title", id: "drawer-title" });
const intro = h("p", { class: "drawer-intro" });
const clear = button(
  "",
  () => {
    for (const [id, entry] of entries) {
      if (entry.task.done) {
        drop(id);
      }
    }
    setOpen(false, true);
  },
  { size: "sm", kind: "ghost" },
);
const close = iconButton("cross", "", () => setOpen(false, true), { small: true });
const runningHead = h("h3", { class: "drawer-group" });
const noneRunning = h("p", { class: "hint" });
const runningList = h("div", { class: "activity-tasks" });
const recentHead = h("h3", { class: "drawer-group" });
const recentList = h("div", { class: "activity-tasks" });

// panel is the task drawer at the window's right edge. The top bar's
// Tasks button opens it; a failed task opens it at that task.
export const panel = h(
  "aside",
  { class: "drawer", hidden: true, "aria-labelledby": "drawer-title", tabindex: -1 },
  h("div", { class: "drawer-head" }, title, clear, close),
  h("div", { class: "drawer-body" }, runningHead, noneRunning, runningList, recentHead, recentList, intro),
);
panel.addEventListener("keydown", (e) => {
  if (e.key === "Escape") {
    e.stopPropagation();
    setOpen(false, true);
  }
});

// a click elsewhere closes it, except on its own button, which toggles it,
// and on dialogs, menus and notices, which belong to the task at hand
document.addEventListener("pointerdown", (e) => {
  if (!panel.hidden && e.target instanceof Element && !panel.contains(e.target) && !e.target.closest('[data-key="top:tasks"], dialog, .menu, .toasts')) {
    setOpen(false);
  }
});

const summaryListeners: ((running: number, open: boolean) => void)[] = [];

// onSummary hears how many tasks run and whether the drawer is open, for
// the top bar's button.
export const onSummary = (f: (running: number, open: boolean) => void): void => void summaryListeners.push(f);

let opener: HTMLElement | null = null;

// setOpen shows or hides the drawer. Closed by the user, focus goes back
// to what opened it.
export function setOpen(open: boolean, byUser = false): void {
  if (open && panel.hidden) {
    opener = document.activeElement instanceof HTMLElement ? document.activeElement : null;
  }
  panel.hidden = !open;
  if (!open && byUser) {
    opener?.focus();
  }
  summarise();
}

export const toggle = (): void => setOpen(panel.hidden === true);

function drop(id: number): void {
  entries.delete(id);
  views.get(id)?.el.remove();
  views.delete(id);
}

function summarise(): void {
  const all = [...entries.values()].map((e) => e.task);
  const running = all.filter((task) => !task.done).length;
  clear.hidden = all.every((task) => !task.done);
  runningHead.textContent = t.tasks.runningHead(running);
  noneRunning.hidden = running > 0;
  recentHead.hidden = running === all.length;
  summaryListeners.forEach((f) => f(running, !panel.hidden));
}

function label(): void {
  title.textContent = t.tasks.title;
  intro.textContent = t.tasks.intro;
  clear.textContent = t.tasks.clear;
  close.setAttribute("aria-label", t.tasks.close);
  close.dataset.tip = t.tasks.close;
  noneRunning.textContent = t.tasks.noneRunning;
  recentHead.textContent = t.tasks.recent;
  summarise();
}

// record keeps a snapshot. A task without steps ran nothing in the
// background, such as opening a terminal, and is not shown.
export function record(task: Task): void {
  if (task.steps.length === 0) {
    return;
  }
  let entry = entries.get(task.id);
  if (!entry) {
    entry = { task, output: task.steps.map(() => []), started: Date.now(), ended: 0, observers: new Set() };
    entries.set(task.id, entry);
    const view = panelView(entry);
    entry.observers.add(view);
    views.set(task.id, view);
    (task.done ? recentList : runningList).prepend(view.el);
    const done = [...entries].filter(([, e]) => e.task.done).map(([id]) => id);
    for (const id of done.slice(0, Math.max(0, entries.size - keptTasks))) {
      drop(id);
    }
    const at = starts.findIndex((s) => s.title === task.title);
    if (at >= 0) {
      starts.splice(at, 1)[0].found(task.id);
    }
  }
  entry.task = task;
  if (task.done && entry.ended === 0) {
    entry.ended = Date.now();
    // an ended task goes to the top of the recent ones
    const el = views.get(task.id)?.el;
    if (el) {
      recentList.prepend(el);
    }
  }
  entry.observers.forEach((o) => o.update(task));
  summarise();
}

// reveal opens the drawer at a task, as when it failed.
export function reveal(id: number): void {
  setOpen(true);
  views.get(id)?.open(true);
  views.get(id)?.el.scrollIntoView({ block: "nearest" });
}

export function listen(): void {
  onTask(record);
  onTaskOutput((o) => {
    const entry = entries.get(o.id);
    const lines = entry?.output[o.step];
    if (!entry || !lines) {
      return;
    }
    lines.push(o.line);
    if (lines.length > keptLines) {
      lines.shift();
    }
    entry.observers.forEach((v) => v.append(o.step, o.line));
  });
  // the ages shown in the panel
  window.setInterval(() => views.forEach((view) => view.tick()), 30000);
}

// The words inside a task are drawn once, so a change of language draws
// every task again from what was kept.
onLanguage(() => {
  for (const [id, entry] of entries) {
    const old = views.get(id);
    const view = panelView(entry);
    if (old) {
      entry.observers.delete(old);
      view.open(old.el.querySelector(".task-head")?.getAttribute("aria-expanded") === "true");
      old.el.replaceWith(view.el);
    }
    entry.observers.add(view);
    views.set(id, view);
    replay(entry, view);
  }
  label();
});
label();

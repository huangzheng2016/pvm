// The steps inside one command, as pvm reports them with --json: a tree
// of steps with their state, what they measured and the time pvm expects
// them to take. Every number shown is one the backend sent. A time it
// did not send stays unknown: nothing here estimates or counts down.

import type { ProgressStep, Step, Task } from "./api";
import { h, spinner } from "./dom";
import { t } from "./i18n";
import { icon } from "./icons";

const KiB = 1024;
const MiB = 1024 * KiB;
const GiB = 1024 * MiB;

// scale is the unit a size is written in and its decimals, three figures
// at most.
function scale(n: number): { per: number; unit: string; places: number } {
  if (n >= GiB) {
    return { per: GiB, unit: "GiB", places: 2 };
  }
  if (n >= MiB) {
    return { per: MiB, unit: "MiB", places: n >= 100 * MiB ? 0 : 1 };
  }
  return n >= KiB ? { per: KiB, unit: "KiB", places: 0 } : { per: 1, unit: "B", places: 0 };
}

export function size(n: number): string {
  const s = scale(n);
  return (n / s.per).toFixed(s.places) + " " + s.unit;
}

// sizePair writes both numbers in the unit of the total: 245 / 620 MiB.
export function sizePair(done: number, total: number): string {
  const s = scale(total);
  return (done / s.per).toFixed(s.places) + " / " + (total / s.per).toFixed(s.places) + " " + s.unit;
}

// timeLeft is the time pvm expects a running step or task to take from
// now. null is unknown and 0 is overdue: neither is a time to show.
export function timeLeft(eta: number | null): string {
  return eta !== null && eta > 0 ? t.progress.left(t.progress.duration(Math.round(eta))) : "";
}

interface Measure {
  text: string;
  // part is how far it is, from 0 to 1; null when the total is not known
  part: number | null;
  rate: string;
}

const part = (done: number, total: number): number => Math.min(1, Math.max(0, done / total));

// measure is what a step counted. Bytes without a total show what has
// arrived and no share of it.
function measure(s: ProgressStep): Measure | null {
  if (s.unit === "bytes") {
    const rate = s.state === "running" && s.rate_bps > 0 ? size(s.rate_bps) + "/s" : "";
    if (s.total > 0) {
      return { text: sizePair(s.done, s.total), part: part(s.done, s.total), rate };
    }
    return s.done > 0 ? { text: size(s.done), part: null, rate } : null;
  }
  if (s.total <= 0) {
    return null;
  }
  if (s.unit === "packages") {
    return { text: t.progress.packages(s.done, s.total), part: part(s.done, s.total), rate: "" };
  }
  return s.unit === "percent" ? { text: Math.round(part(s.done, s.total) * 100) + "%", part: part(s.done, s.total), rate: "" } : null;
}

// pvm repeats a count in the detail, in English; the row shows it once.
const repeats = (s: ProgressStep): boolean =>
  (s.unit === "packages" && /^\d+ \/ \d+ packages$/.test(s.detail)) || (s.unit === "percent" && /^\d+(\.\d+)?%$/.test(s.detail));

// detailOf formats a step's detail line, stripping redundant byte totals
// that older daemons appended to package prefetch details.
function detailOf(s: ProgressStep, state: State, of: Of): { text: string; en: boolean } {
  if (repeats(s) || (state === "failed" && of.error.includes(s.detail))) {
    return { text: "", en: true };
  }
  if (s.unit === "bytes") {
    const m = /^(\d+) \/ (\d+) packages(?: \([^)]+\))?$/.exec(s.detail);
    if (m) {
      return { text: t.progress.packages(Number(m[1]), Number(m[2])), en: false };
    }
  }
  return { text: s.detail, en: true };
}

// reached is how far a list of steps is, from 0 to 1. Every step without
// steps of its own counts the same, and one at work by what it measured.
// It counts steps: it says nothing about time.
export function reached(steps: ProgressStep[]): number {
  let all = 0;
  let got = 0;
  const walk = (list: ProgressStep[], over: boolean): void =>
    list.forEach((s) => {
      const ended = over || s.state === "done" || s.state === "skipped";
      if (s.steps.length > 0) {
        walk(s.steps, ended);
        return;
      }
      all++;
      got += ended ? 1 : s.state === "running" ? (measure(s)?.part ?? 0) : 0;
    });
  walk(steps, false);
  return all === 0 ? 0 : got / all;
}

// atWork is the innermost step that runs.
export function atWork(steps: ProgressStep[]): ProgressStep | undefined {
  const s = steps.find((x) => x.state === "running");
  return s && (atWork(s.steps) ?? s);
}

// locate finds the step failed_step names. pvm writes the path of ids
// from the top, joined by "/"; a lone id is looked up anywhere.
export function locate(steps: ProgressStep[], failed: string): { path: string; step: ProgressStep } | undefined {
  if (failed === "") {
    return undefined;
  }
  const all: { path: string; step: ProgressStep }[] = [];
  const walk = (list: ProgressStep[], prefix: string): void =>
    list.forEach((step) => {
      const path = prefix + step.id;
      all.push({ path, step });
      walk(step.steps, path + "/");
    });
  walk(steps, "");
  return all.find((x) => x.path === failed) ?? all.find((x) => x.step.id === failed);
}

type State = ProgressStep["state"];

interface Row {
  item: HTMLElement;
  mark: HTMLElement;
  name: HTMLElement;
  word: HTMLElement;
  meta: HTMLElement;
  figures: HTMLElement;
  bar: HTMLElement;
  fill: HTMLElement;
  amount: HTMLElement;
  rate: HTMLElement;
  detail: HTMLElement;
  list: HTMLElement;
  rows: Map<string, Row>;
  state: State | "";
}

function sign(state: State): Node | null {
  switch (state) {
    case "running":
      return spinner(true);
    case "done":
      return icon("check", "sm");
    case "skipped":
      return icon("minus", "sm");
    case "failed":
      return icon("cross", "sm");
  }
  // a pending step is the empty ring the stylesheet draws
  return null;
}

// Of is what a tree knows of its command: how it ended, "" while it
// runs, and the error its task shows below the steps.
interface Of {
  ended: "" | "done" | "failed";
  error: string;
}

// ending is what stands at the end of a step's line: the time left while
// it runs, how long it took, or how it ended.
function ending(s: ProgressStep, state: State, ended: Of["ended"]): string {
  switch (state) {
    case "running":
      // a step with steps under it leaves the unknown to the one at work
      return timeLeft(s.eta_sec) || (s.eta_sec === null && s.steps.length === 0 ? t.progress.unknown : "");
    case "done":
      return s.elapsed_ms > 0 ? t.progress.elapsed(s.elapsed_ms) : "";
    case "pending":
      // a step its command never reached has no time to expect
      return ended === "" && s.eta_sec !== null && s.eta_sec > 0 ? t.progress.about(t.progress.duration(Math.round(s.eta_sec))) : "";
  }
  return t.common.stepState[state];
}

function put(el: HTMLElement, text: string): void {
  if (el.textContent !== text) {
    el.textContent = text;
  }
  el.hidden = text === "";
}

function newRow(): Row {
  const mark = h("span", { class: "sub-mark", "aria-hidden": "true" });
  // what pvm sends is English in every language
  const name = h("span", { class: "sub-name", lang: "en" });
  const word = h("span", { class: "sr-only" });
  const meta = h("span", { class: "sub-meta" });
  const fill = h("i");
  // the figures beside it say the same in words
  const bar = h("div", { class: "meter sub-bar", "aria-hidden": "true" }, fill);
  const amount = h("span", { class: "sub-amount" });
  const rate = h("span", { class: "sub-rate" });
  const figures = h("div", { class: "sub-figures", hidden: true }, bar, h("div", { class: "sub-counts" }, amount, rate));
  const detail = h("p", { class: "sub-detail", lang: "en", hidden: true });
  const list = h("ol", { class: "subs" });
  const item = h("li", { class: "sub" }, mark, h("div", { class: "sub-line" }, name, word, meta), figures, detail, list);
  return { item, mark, name, word, meta, figures, bar, fill, amount, rate, detail, list, rows: new Map(), state: "" };
}

function show(row: Row, s: ProgressStep, failed: boolean, of: Of): void {
  // The last word of a command that ended without one more report leaves
  // its step at work: that step ended as the command did.
  const state = s.state === "running" && of.ended !== "" ? of.ended : s.state;
  if (row.state !== state) {
    row.state = state;
    row.item.dataset.state = state;
    row.mark.replaceChildren(...[sign(state)].filter((n): n is Node => n !== null));
  }
  row.item.toggleAttribute("data-failed", failed);
  put(row.name, s.label || s.id);
  // the end of the line names a skipped or failed step already
  put(row.word, state === "skipped" || state === "failed" ? "" : t.common.stepState[state]);
  put(row.meta, ending(s, state, of.ended));
  // what a step counted shows while it counts, and where a failed one stopped
  const m = state === "running" || state === "failed" ? measure(s) : null;
  row.figures.hidden = m === null;
  if (m) {
    row.bar.toggleAttribute("data-unknown", m.part === null);
    row.fill.style.width = m.part === null ? "" : (m.part * 100).toFixed(1) + "%";
    put(row.amount, m.text);
    put(row.rate, state === "running" ? m.rate : "");
  }
  // pvm gives a failed step the error as its detail: the task shows it once
  const d = detailOf(s, state, of);
  if (d.en) {
    row.detail.setAttribute("lang", "en");
  } else {
    row.detail.removeAttribute("lang");
  }
  put(row.detail, d.text);
}

// lay makes list show one row per step, in order. A row stays as its
// step changes, so its spinner and its bar are not started again.
function lay(list: HTMLElement, rows: Map<string, Row>, steps: ProgressStep[], prefix: string, failed: string, of: Of): void {
  const seen = new Set<string>();
  steps.forEach((s, i) => {
    // two steps of one id still get a row each
    const key = seen.has(s.id) || s.id === "" ? s.id + "#" + i : s.id;
    seen.add(key);
    let row = rows.get(key);
    if (!row) {
      row = newRow();
      rows.set(key, row);
    }
    const path = prefix + s.id;
    show(row, s, path === failed, of);
    lay(row.list, row.rows, s.steps, path + "/", failed, of);
    if (list.children[i] !== row.item) {
      list.insertBefore(row.item, list.children[i] ?? null);
    }
  });
  for (const [key, row] of rows) {
    if (!seen.has(key)) {
      row.item.remove();
      rows.delete(key);
    }
  }
}

export interface Tree {
  el: HTMLElement;
  // update shows the steps that step, a command of task, reports.
  update(step: Step, task: Task): void;
}

// stepTree is the view of one command's steps. It is empty, and takes
// no room, for a command that reports none.
export function stepTree(): Tree {
  const el = h("ol", { class: "subs" });
  const rows = new Map<string, Row>();
  return {
    el,
    update(step, task) {
      const failed = step.failed_step || (step.state === "failed" ? task.failed_step : "");
      const ended = step.state === "done" || step.state === "failed" ? step.state : "";
      lay(el, rows, step.substeps, "", locate(step.substeps, failed)?.path ?? "", { ended, error: task.error });
    },
  };
}

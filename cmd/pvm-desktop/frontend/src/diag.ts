// Diagnostics: the read-only checks of pvm for this computer and for one
// VM, and the redacted zip for a bug report. Each check is a task; its
// output shows under the card as it is printed.

import { backend, type Task } from "./api";
import { button, checkbox, dialog, h, mono, redraw, select } from "./dom";
import { t } from "./i18n";
import { act, busy, data } from "./store";
import { appendLine, statusBadge, watch, whenStarted } from "./tasks";

// Output is a box that shows the lines of the last task run through it.
export interface Output {
  el: HTMLElement;
  // run starts call, whose task has the given title, and shows its lines.
  // run resolves once the task has ended
  run(keys: string[], title: string, call: () => Promise<Task>): Promise<void>;
}

export function output(): Output {
  const log = h("div", { class: "log" });
  const state = h("span");
  const el = h("div", { class: "term term--inline", hidden: true }, h("div", { class: "term-head" }, state), h("div", { class: "term-body" }, log));
  let stop = (): void => {};
  let cancel = (): void => {};
  const follow = (id: number): void => {
    stop();
    log.replaceChildren();
    stop = watch(id, {
      update: (task) => state.replaceChildren(h("strong", { lang: "en" }, task.title), statusBadge(task)),
      append: (_step, line) => appendLine(log, line, el.lastElementChild as HTMLElement),
    });
  };
  return {
    el,
    run(keys, title, call) {
      cancel();
      el.hidden = false;
      log.replaceChildren();
      state.replaceChildren(h("strong", { lang: "en" }, title));
      cancel = whenStarted(title, follow);
      return act(keys, call, true).then((o) => {
        cancel();
        if (o.task) {
          follow(o.task.id);
        } else if (o.error) {
          log.replaceChildren(h("span", { class: "log-line log-line--error", lang: "en" }, o.error));
        }
      });
    },
  };
}

const host = output();
const guest = output();
let chosen = "";

function exportDialog(): void {
  const offline = checkbox([t.diag.offline], false);
  dialog({
    title: [t.diag.exportTitle],
    content: [h("p", null, t.diag.exportText), offline.el],
    submit: t.diag.exportSubmit,
    submitIcon: "download",
    narrow: true,
    onSubmit: async () => {
      const day = new Date().toISOString().slice(0, 10).replaceAll("-", "");
      const path = await backend().PickSaveFile("pvm-diag-" + day + ".zip");
      if (path === "") {
        return t.diag.noFile;
      }
      void act(["diag"], () => backend().ExportDiag(path, offline.box.checked));
      return "";
    },
  });
}

// The page is built once. The outputs and the VM choice stay where they
// are, so an output keeps where it is scrolled to and the choice its open
// list; the words and the buttons around them are drawn again when what
// they show changes.
const head = h("header", { class: "page-head" });
const hostHead = h("div", { class: "block-head" });
const pick = select([], "", {
  "data-key": "diag:vm",
  onchange: () => {
    chosen = pick.value;
    // the buttons follow the choice at once: the screen itself is not
    // drawn again under a field that has the focus
    draw();
  },
});
const guestWords = h("div");
const guestButtons = h("div", { class: "slot" });
const guestNote = h("p", { class: "hint" });
const guestBlock = h(
  "section",
  { class: "panel panel--pad" },
  h("div", { class: "block-head" }, guestWords, h("div", { class: "row-gap" }, pick, guestButtons)),
  guestNote,
  guest.el,
);
const page = h("div", { class: "page page--measure" }, head, h("div", { class: "page-body" }, h("section", { class: "panel panel--pad" }, hostHead, host.el), guestBlock));

export function enter(): void {
  const names = (data.vms ?? []).map((vm) => vm.name);
  if (!names.includes(chosen)) {
    chosen = data.vms?.find((vm) => vm.default)?.name ?? names[0] ?? "";
  }
}

function draw(): void {
  const vms = data.vms ?? [];
  const working = busy.has("diag");
  if (!vms.some((vm) => vm.name === chosen)) {
    enter();
  }
  const running = vms.find((vm) => vm.name === chosen)?.state === "ready";
  redraw(head, working, () => [
    h("div", null, h("h1", { class: "page-title" }, t.diag.title), h("p", { class: "page-sub" }, t.diag.text)),
    h("div", { class: "page-actions" }, button(t.diag.export, exportDialog, { icon: "download", disabled: working, key: "diag:export" })),
  ]);
  redraw(hostHead, working, () => [
    h("div", null, h("h2", { class: "block-title" }, t.diag.host, " ", mono("pvm doctor")), h("p", { class: "hint" }, t.diag.hostText)),
    button(t.diag.run, () => host.run(["diag"], "Check this computer", () => backend().Doctor()), { kind: "primary", size: "sm", disabled: working, key: "diag:doctor" }),
  ]);
  guestBlock.hidden = vms.length === 0;
  redraw(guestWords, null, () => [h("h2", { class: "block-title" }, t.diag.vm), h("p", { class: "hint" }, ...t.diag.vmText(mono("pvm check"), mono("pvm audit")))]);
  redraw(pick, vms.map((vm) => vm.name), () => vms.map((vm) => h("option", { value: vm.name }, vm.name)));
  if (pick.value !== chosen) {
    pick.value = chosen;
  }
  pick.setAttribute("aria-label", t.diag.whichVM);
  // the buttons name the VM they act on when they are pressed
  redraw(guestButtons, [working, running], () => [
    button(t.diag.check, () => guest.run(["diag"], "Check " + chosen, () => backend().CheckVM(chosen)), { size: "sm", disabled: working || !running, key: "diag:check" }),
    button(t.diag.audit, () => guest.run(["diag"], "Audit " + chosen, () => backend().AuditVM(chosen)), { size: "sm", disabled: working, key: "diag:audit" }),
  ]);
  redraw(guestNote, null, () => [t.diag.checkNeedsRunning]);
  guestNote.hidden = running;
}

export function render(): HTMLElement {
  draw();
  return page;
}

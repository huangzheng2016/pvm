// Diagnostics: the read-only checks of pvm for this computer and for one
// VM, and the redacted zip for a bug report. Each check is a task; its
// output shows under the card as it is printed.

import { backend, type Task } from "./api";
import { button, checkbox, dialog, h, mono, select } from "./dom";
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

const page = h("div", { class: "page page--measure" });

export function enter(): void {
  const names = (data.vms ?? []).map((vm) => vm.name);
  if (!names.includes(chosen)) {
    chosen = data.vms?.find((vm) => vm.default)?.name ?? names[0] ?? "";
  }
}

export function render(): HTMLElement {
  const vms = data.vms ?? [];
  const working = busy.has("diag");
  if (!vms.some((vm) => vm.name === chosen)) {
    enter();
  }
  const pick = select(
    vms.map((vm) => ({ value: vm.name, label: vm.name })),
    chosen,
    { "aria-label": t.diag.whichVM, "data-key": "diag:vm", onchange: () => (chosen = pick.value) },
  );
  const running = vms.find((vm) => vm.name === chosen)?.state === "ready";
  page.replaceChildren(
    h(
      "header",
      { class: "page-head" },
      h("div", null, h("h1", { class: "page-title" }, t.diag.title), h("p", { class: "page-sub" }, t.diag.text)),
      h("div", { class: "page-actions" }, button(t.diag.export, exportDialog, { icon: "download", disabled: working, key: "diag:export" })),
    ),
    h(
      "div",
      { class: "page-body" },
      h(
        "section",
        { class: "panel panel--pad" },
        h(
          "div",
          { class: "block-head" },
          h("div", null, h("h2", { class: "block-title" }, t.diag.host, " ", mono("pvm doctor")), h("p", { class: "hint" }, t.diag.hostText)),
          button(t.diag.run, () => host.run(["diag"], "Check this computer", () => backend().Doctor()), { kind: "primary", size: "sm", disabled: working, key: "diag:doctor" }),
        ),
        host.el,
      ),
      vms.length > 0 &&
        h(
          "section",
          { class: "panel panel--pad" },
          h(
            "div",
            { class: "block-head" },
            h("div", null, h("h2", { class: "block-title" }, t.diag.vm), h("p", { class: "hint" }, ...t.diag.vmText(mono("pvm check"), mono("pvm audit")))),
            h(
              "div",
              { class: "row-gap" },
              pick,
              button(t.diag.check, () => guest.run(["diag"], "Check " + chosen, () => backend().CheckVM(chosen)), { size: "sm", disabled: working || !running, key: "diag:check" }),
              button(t.diag.audit, () => guest.run(["diag"], "Audit " + chosen, () => backend().AuditVM(chosen)), { size: "sm", disabled: working, key: "diag:audit" }),
            ),
          ),
          !running && h("p", { class: "hint" }, t.diag.checkNeedsRunning),
          guest.el,
        ),
    ),
  );
  return page;
}

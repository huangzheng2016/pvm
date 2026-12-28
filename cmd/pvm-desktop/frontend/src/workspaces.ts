import { backend, errorText, type VM, type Workspace } from "./api";
import {
  badge,
  banner,
  button,
  checkbox,
  command,
  dialog,
  empty,
  field,
  h,
  held,
  input,
  keyed,
  loading,
  mono,
  redraw,
  select,
  setFieldError,
  since,
  stagger,
} from "./dom";
import { language, t } from "./i18n";
import { icon, type IconName } from "./icons";
import { hostPathExample, isWindows } from "./shell";
import { act, actStart, busy, data, following, nav, onlyFollowed, toast } from "./store";
import { appDialog, openTerminal, readiness, runIn, startDialog, strong } from "./vms";

// The CLI's rule, workspace.ValidID.
const idRule = /^[a-z0-9][a-z0-9-]{0,62}$/;
// An absolute host path, as the backend requires: on Windows a drive or a
// share, elsewhere a leading slash.
const windowsAbsolute = /^([a-zA-Z]:[\\/]|\\\\)/;
const absolute = (path: string): boolean => (isWindows() ? windowsAbsolute.test(path) : path.startsWith("/"));

const modes = ["mount", "sync", "copy"] as const;

// createFor opens the form for a folder sent by Windows Explorer's "Create
// PVM workspace": the folder is filled in, with an id made from its name.
export function createFor(dir: string): void {
  createDialog(dir);
}

// idFor makes a workspace id from a folder's name, one no workspace has.
function idFor(dir: string): string {
  const name = dir.replace(/[\\/]+$/, "").split(/[\\/]/).pop() ?? "";
  const base = name.toLowerCase().replace(/[^a-z0-9-]+/g, "-").replace(/^-+|-+$/g, "").slice(0, 60) || "workspace";
  const taken = new Set((data.workspaces ?? []).map((w) => w.id));
  let id = base;
  for (let n = 2; taken.has(id); n++) {
    id = base + "-" + n;
  }
  return id;
}

function createDialog(folder = ""): void {
  const id = input({ class: "input input--mono", placeholder: "my-project" });
  const vm = select((data.vms ?? []).map((v) => ({ value: v.name, label: v.name })), data.settings?.default_vm ?? "");
  if (vm.value === "") {
    vm.selectedIndex = 0;
  }
  // the id and the VM share a row, and the line under it
  const idError = h("p", { class: "field-error", role: "alert" });
  // a VM that is not running yet is started or waited for first
  const vmNote = h("p", { class: "hint" });
  const chosen = () => data.vms?.find((v) => v.name === vm.value);
  const noteVM = () => {
    const need = readiness(chosen());
    vmNote.replaceChildren(...(need === "start" ? t.workspaces.startCreate(strong(vm.value)) : need === "wait" ? t.workspaces.waitCreate(strong(vm.value)) : []));
    vmNote.hidden = need === "now";
  };
  noteVM();
  vm.addEventListener("change", noteVM);
  const guest = mono("/workspace/<id>");
  id.addEventListener("input", () => (guest.textContent = "/workspace/" + (id.value === "" ? "<id>" : id.value)));

  const radios = modes.map((mode, i) => {
    const box = h("input", { type: "radio", name: "workspace-mode", value: mode });
    box.checked = i === 0;
    return { box, el: h("label", { class: "radio-card" }, box, h("span", null, h("strong", null, t.workspaces.modes[mode]), h("span", { class: "hint" }, t.workspaces[mode]))) };
  });
  const mode = () => radios.find((r) => r.box.checked)?.box.value ?? "mount";

  const path = input({ class: "input input--mono" });
  const choose = button(
    t.workspaces.choose,
    () => {
      backend()
        .PickFolder()
        .then(
          (folder) => {
            if (folder !== "") {
              path.value = folder;
              path.dispatchEvent(new Event("input", { bubbles: true }));
            }
          },
          (e) => form.fail(t.workspaces.chooseError + errorText(e)),
        );
    },
    { icon: "folder" },
  );
  const readOnly = checkbox([t.workspaces.readOnlyCheck], false);
  const confirmed = checkbox([t.workspaces.confirmCheck], false);
  // read-only is a property of a mount
  const modeChanged = () => {
    readOnly.box.disabled = mode() !== "mount";
    readOnly.el.toggleAttribute("data-disabled", readOnly.box.disabled);
    if (readOnly.box.disabled) {
      readOnly.box.checked = false;
    }
  };
  radios.forEach((r) => r.box.addEventListener("change", modeChanged));
  // the command the dialog runs, as it is filled in
  const preview = h("div", { class: "slot" });
  const showCommand = () => {
    const argv = ["pvm workspace create", id.value || "...", vm.value || "...", "--mode", mode(), "--path", path.value.trim() || "..."];
    preview.replaceChildren(command(argv.concat(readOnly.box.checked ? ["--read-only"] : [], confirmed.box.checked ? ["-y"] : []).join(" ")));
  };
  for (const el of [id, vm, path, readOnly.box, confirmed.box, ...radios.map((r) => r.box)]) {
    el.addEventListener("input", showCommand);
    el.addEventListener("change", showCommand);
  }
  if (folder !== "") {
    path.value = folder;
    id.value = idFor(folder);
    id.dispatchEvent(new Event("input", { bubbles: true }));
  }
  showCommand();

  const form = dialog({
    title: [t.workspaces.newTitle],
    content: [
      h(
        "div",
        { class: "form-grid form-grid--id" },
        field(t.workspaces.id, id),
        field(t.workspaces.vm, vm),
        h("div", { class: "field field--span field--tight" }, idError, h("p", { class: "hint" }, ...t.workspaces.idHint(guest)), vmNote),
      ),
      h("div", { class: "field", role: "radiogroup", "aria-labelledby": "workspace-mode" }, h("span", { class: "label", id: "workspace-mode" }, t.workspaces.mode), h("div", { class: "radio-list" }, ...radios.map((r) => r.el))),
      field(t.workspaces.hostFolder, h("div", { class: "input-row" }, path, choose)),
      h("div", { class: "field" }, readOnly.el, confirmed.el),
      preview,
    ],
    submit: t.workspaces.newSubmit,
    validate: () => {
      const taken = data.workspaces?.some((w) => w.id === id.value);
      setFieldError(id, !idRule.test(id.value) ? t.workspaces.idBad : taken ? t.workspaces.idTaken(id.value) : "", idError);
      setFieldError(path, absolute(path.value.trim()) ? "" : t.workspaces.hostBad(hostPathExample()));
      if (id.hasAttribute("aria-invalid") || path.hasAttribute("aria-invalid")) {
        return false;
      }
      if (vm.value === "") {
        form.fail(t.workspaces.vmFirst);
        return false;
      }
      return true;
    },
    // the dialog stays open until the workspace is made, so that a failure
    // keeps what was entered
    onSubmit: async () => {
      const name = vm.value;
      const need = readiness(chosen());
      const create = (start: boolean) =>
        backend().CreateWorkspace({
          id: id.value,
          vm: name,
          mode: mode(),
          host_path: path.value.trim(),
          read_only: readOnly.box.checked,
          confirmed: confirmed.box.checked,
          start,
        });
      const keys = ["workspace:" + id.value];
      const quiet = true;
      const outcome = need === "now" ? await act(keys, () => create(false), quiet) : await actStart(name, () => create(true), quiet);
      const problem = outcome.error ?? (outcome.task && !outcome.task.ok ? outcome.task.error || t.common.failed(outcome.task.title) : "");
      if (problem !== "" && !form.isOpen()) {
        toast(t.common.failed(t.workspaces.newSubmit), problem);
      }
      return problem;
    },
  });
}

function removeDialog(ws: Workspace): void {
  dialog({
    title: t.workspaces.removeTitle(mono(ws.id)),
    content: [h("p", null, ...t.workspaces.removeText(h("strong", { lang: "en" }, ws.id)))],
    submit: t.workspaces.removeSubmit(ws.id),
    submitIcon: "trash",
    danger: true,
    narrow: true,
    onSubmit: () => void act(["workspace:" + ws.id], () => backend().RemoveWorkspace(ws.id, true)),
  });
}

// ago says how long since a transfer; the exact time is in the tooltip.
function ago(stamp: string): string {
  const at = new Date(stamp).getTime();
  if (stamp === "" || Number.isNaN(at)) {
    return t.workspaces.never;
  }
  const minutes = Math.max(0, Math.round((Date.now() - at) / 60000));
  if (minutes < 1) {
    return t.workspaces.justNow;
  }
  if (minutes < 60) {
    return t.workspaces.minutesAgo(minutes);
  }
  const hours = Math.round(minutes / 60);
  return hours < 24 ? t.workspaces.hoursAgo(hours) : t.workspaces.daysAgo(Math.round(hours / 24));
}

export function when(stamp: string): HTMLElement {
  const at = new Date(stamp);
  if (stamp === "" || Number.isNaN(at.getTime())) {
    return h("span", null, t.workspaces.never);
  }
  // the age counts on by itself: a page that shows it is not drawn again
  // for that
  return h("time", { datetime: stamp, "data-tip": at.toLocaleString(language(), { dateStyle: "medium", timeStyle: "short" }) }, since(at.getTime(), () => ago(stamp)));
}

// vmChip says what the VM of a workspace is doing: what needs it starts
// it first or waits for it.
function vmChip(vm: VM): HTMLElement {
  const kind = vm.state === "ready" ? "ok" : vm.state === "failed" ? "danger" : vm.state === "starting" ? "info" : "";
  return badge(vm.state === "starting" && vm.stage !== "" ? t.vms.startingAt(vm.stage) : t.vms.state[vm.state], kind);
}

// What a row shows of its VM, so that the row follows it.
function vmShows(name: string): unknown {
  const vm = data.vms?.find((v) => v.name === name);
  return [vm?.state, vm?.stage, busy.count("vm:" + name), following.count(name)];
}

const modeKind = { mount: "info", sync: "accent", copy: "" } as const;

// cloneTo asks for an empty folder and brings the VM's copy back into it.
function cloneTo(ws: Workspace): void {
  backend()
    .PickFolder()
    .then(
      (folder) => {
        if (folder !== "") {
          void act(["workspace:" + ws.id], () => backend().CloneWorkspace(ws.id, folder));
        }
      },
      (e) => toast(t.workspaces.chooseError, errorText(e)),
    );
}

function row(ws: Workspace): HTMLElement {
  const key = ["workspace:" + ws.id];
  const working = busy.has(key[0]);
  const vm = data.vms?.find((v) => v.name === ws.vm);
  const need = readiness(vm);
  // what needs the VM waits for the VM's own actions, as on its row; the
  // wait of a start leaves the terminal free
  const vmWorking = busy.has("vm:" + ws.vm);
  const vmWaiting = vmWorking && onlyFollowed(ws.vm) && vm?.state === "starting";
  const k = (action: string) => "workspace:" + ws.id + ":" + action;
  const sync = (direction: "push" | "pull") => () => void act(key, () => backend().SyncWorkspace(ws.id, direction));
  const sm = (label: string, glyph: IconName, action: () => void, opts: { disabled?: boolean; key: string; title?: string }) =>
    button(label, action, { size: "sm", icon: glyph, disabled: opts.disabled, key: opts.key, title: opts.title });
  const last =
    ws.mode === "mount"
      ? h("span", null, t.workspaces.live)
      : h("span", null, ws.mode === "copy" ? t.workspaces.lastCopy : t.workspaces.lastSync, when(ws.last_transfer));
  return h(
    "article",
    { class: "item ws-card", "data-busy": working ? "true" : undefined },
    working && h("div", { class: "busybar", role: "progressbar", "aria-label": t.common.workingOn(ws.id) }),
    h(
      "div",
      { class: "ws-head" },
      h("h2", { class: "ws-name", lang: "en" }, ws.id),
      badge(t.workspaces.modes[ws.mode], modeKind[ws.mode]),
      ws.vm === "" ? badge(t.workspaces.noVm, "outline") : badge(ws.vm, "outline", icon("server", "sm")),
      vm && vmChip(vm),
      ws.read_only && badge(t.workspaces.readOnly, "outline", icon("lock", "sm")),
      h("span", { class: "hint ws-last" }, last),
    ),
    h(
      "div",
      { class: "ws-path", lang: "en" },
      h("span", { "data-tip": t.workspaces.host }, ws.host_path),
      icon(ws.mode === "mount" ? "link" : "refresh", "sm"),
      h("span", { "data-tip": t.workspaces.vm }, (ws.vm === "" ? "" : ws.vm + ":") + ws.guest_path),
    ),
    h(
      "div",
      { class: "ws-acts" },
      ws.mode === "sync" && sm(t.workspaces.push, "upload", sync("push"), { disabled: working || vmWorking, key: k("push"), title: t.workspaces.pushHint }),
      ws.mode === "sync" && sm(t.workspaces.pull, "download", sync("pull"), { disabled: working || vmWorking, key: k("pull"), title: t.workspaces.pullHint }),
      ws.mode === "copy" && sm(t.workspaces.clone, "download", () => cloneTo(ws), { disabled: working || vmWorking, key: k("clone"), title: t.workspaces.cloneHint }),
      // a stopped VM is started first, once the user agrees; a starting
      // one is waited for
      sm(
        t.common.terminal,
        "terminal",
        () =>
          openTerminal(
            vm,
            ws.vm,
            () => t.workspaces.startTerminal(strong(ws.vm), mono(ws.guest_path)),
            () => backend().OpenWorkspaceTerminal(ws.id),
          ),
        { disabled: working || (vmWorking && !vmWaiting), key: k("terminal") },
      ),
      sm(
        t.workspaces.app,
        "window",
        () =>
          appDialog({
            title: t.workspaces.runTitle(mono(ws.id)),
            text: t.workspaces.runText(mono(ws.guest_path)),
            need,
            vm: ws.vm,
            run: (target) => runIn(ws.vm, key, need, (start) => backend().RunWorkspaceApp(ws.id, target, start)),
          }),
        { disabled: working || vmWorking, key: k("app") },
      ),
      sm(
        t.common.files,
        "files",
        () => {
          const run = () => runIn(ws.vm, key, need, (start) => backend().OpenWorkspaceFiles(ws.id, start));
          if (need === "start") {
            startDialog(ws.vm, t.workspaces.startFiles(strong(ws.vm), mono(ws.guest_path)), run);
          } else {
            run();
          }
        },
        { disabled: working || vmWorking, key: k("files") },
      ),
      sm(t.workspaces.openHostFolder, "folder", () => void act([], () => backend().OpenWorkspaceFolder(ws.id)), { disabled: working, key: k("folder") }),
      h("span", { class: "spacer" }),
      button(t.workspaces.removeMore, () => removeDialog(ws), { size: "sm", kind: "ghost-danger", disabled: working, key: k("remove") }),
    ),
  );
}

const head = h("header", { class: "page-head" });
const notice = h("div", { class: "slot" });
const rest = h("div", { class: "slot" });
const list = h("div", { class: "ws-list" });
const page = h("div", { class: "page page--measure" }, head, h("div", { class: "page-body" }, notice, rest, list));

export function enter(): void {
  stagger(list);
}

export function render(): HTMLElement {
  const all = data.workspaces;
  const error = data.errors.workspaces ?? "";
  const noVMs = data.vms?.length === 0;
  redraw(head, [all?.length, noVMs], () => [
    h("div", null, h("h1", { class: "page-title" }, t.workspaces.title), h("p", { class: "page-sub" }, t.workspaces.lede)),
    all &&
      all.length > 0 &&
      !noVMs &&
      h("div", { class: "page-actions" }, button(t.workspaces.createMore, () => createDialog(), { kind: "primary", icon: "plus", key: "workspaces:new" })),
  ]);
  redraw(notice, error, () => [error !== "" && banner(t.workspaces.readError, error)]);
  redraw(rest, [all === null, all?.length === 0, error !== "", noVMs], () => {
    if (!all) {
      return [error === "" && loading()];
    }
    const first = noVMs
      ? button(t.workspaces.vmFirst, () => nav.go("create"), { kind: "primary", key: "workspaces:vm" })
      : button(t.workspaces.create, () => createDialog(), { kind: "primary", icon: "plus", key: "workspaces:first" });
    return [all.length === 0 && empty("folder", t.workspaces.emptyTitle, t.workspaces.emptyText, first)];
  });
  list.hidden = !all || all.length === 0;
  keyed(
    list,
    all ?? [],
    (ws) => ws.id,
    // the age of the last transfer is part of what the row shows
    (ws) => [ws, busy.has("workspace:" + ws.id), ws.mode === "mount" ? "" : ago(ws.last_transfer), vmShows(ws.vm)],
    row,
  );
  return page;
}

// The ages grow while nothing else changes.
window.setInterval(() => {
  if (page.isConnected && held.count === 0) {
    render();
  }
}, 60000);

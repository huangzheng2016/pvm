// What the screens show, and the one way they change anything.

import {
  backend,
  errorText,
  type CreateJob,
  type CreateRequest,
  type Exit,
  type ExitGroup,
  type QEMUBuild,
  type RouteGroup,
  type RouteRule,
  type Settings,
  type State,
  type Task,
  type VM,
  type Workspace,
} from "./api";
import { button, h } from "./dom";
import { onLanguage, t } from "./i18n";
import { icon } from "./icons";
import * as tasks from "./tasks";

export const data = {
  state: null as State | null,
  // stateError is why State itself could not be read.
  stateError: "",
  vms: null as VM[] | null,
  exits: null as Exit[] | null,
  // exitGroups fail over between exits; routeGroups are named lists of
  // rules a VM can be routed through. Both are route targets, as exits are.
  exitGroups: null as ExitGroup[] | null,
  routeGroups: null as RouteGroup[] | null,
  // legacyRules are the global rules an older pvm made. They apply until
  // cleared, and pvm no longer adds them, so most installs have none.
  legacyRules: null as RouteRule[] | null,
  // defaultExit is direct or a name; the name of a removed exit stays.
  defaultExit: null as string | null,
  workspaces: null as Workspace[] | null,
  settings: null as Settings | null,
  qemuBuilds: null as QEMUBuild[] | null,
  // createJobs are the creates the daemon runs, or stopped and can resume.
  createJobs: null as CreateJob[] | null,
  // upgrade is a newer pvm the CLI's update check found, or "".
  upgrade: "",
  // errors holds the last failure of each list, by its key in data.
  errors: {} as Record<string, string>,
};

// Holds counts the actions that hold a name. Two can overlap, as a stop
// during a start's wait does, and the name stays until the last ends.
export class Holds {
  private readonly held = new Map<string, number>();
  has = (name: string): boolean => this.held.has(name);
  count = (name: string): number => this.held.get(name) ?? 0;
  add(name: string): void {
    this.held.set(name, this.count(name) + 1);
  }
  delete(name: string): void {
    const left = this.count(name) - 1;
    if (left > 0) {
      this.held.set(name, left);
    } else {
      this.held.delete(name);
    }
  }
  entries = (): [string, number][] => [...this.held];
}

// busy names what a running action works on: vm:<name>, exit:<name>,
// workspace:<id>, daemon or settings. Its controls are disabled.
export const busy = new Holds();

// following names the VMs whose action is a start. Its wait can take
// many minutes, so such a VM can still be stopped or deleted.
export const following = new Holds();

// onlyFollowed is true while nothing but a start's wait works on the VM:
// a stop or a delete sent meanwhile locks the row again.
export const onlyFollowed = (name: string): boolean => following.has(name) && busy.count("vm:" + name) === following.count(name);

const listeners: (() => void)[] = [];
export const onChange = (f: () => void): void => void listeners.push(f);
export const changed = (): void => listeners.forEach((f) => f());

// touched redraws after a change of what a screen holds itself, such as
// its tab or a draft, which the data alone would not show.
let rev = 0;
export const revision = (): number => rev;
export function touched(): void {
  rev++;
  changed();
}

// appSettingsVersion counts the saves of a VM's App settings, from the VM
// list's dialog or the VM page, so that the other one reads them again.
const appSettingsSaves = new Map<string, number>();
export const appSettingsVersion = (vm: string): number => appSettingsSaves.get(vm) ?? 0;
export function appSettingsSaved(vm: string): void {
  appSettingsSaves.set(vm, appSettingsVersion(vm) + 1);
  touched();
}

// ready is false while the screens cannot work: under WSL2, without a
// daemon, or before a QEMU is set up, which the daemon does not need.
export const ready = (): boolean => data.state?.backend === "native" && data.state.daemon_healthy && data.state.qemu.ready;

type Listed = "vms" | "exits" | "exitGroups" | "routeGroups" | "legacyRules" | "defaultExit" | "workspaces" | "settings" | "qemuBuilds" | "createJobs";
async function read<T>(key: Listed, call: () => Promise<T>): Promise<void> {
  try {
    (data[key] as T | null) = await call();
    delete data.errors[key];
  } catch (e) {
    data.errors[key] = errorText(e);
  }
}

export const readVMs = (): Promise<void> => read("vms", () => backend().VMs());

let refreshing: Promise<void> | null = null;
let again = false;

// refresh re-reads everything the daemon and the stores hold. A call
// during a refresh makes that one run once more instead of overlapping.
export function refresh(): Promise<void> {
  if (refreshing) {
    again = true;
    return refreshing;
  }
  refreshing = (async () => {
    do {
      again = false;
      if (ready()) {
        await Promise.all([
          readVMs(),
          read("exits", () => backend().Exits()),
          read("exitGroups", () => backend().ExitGroups()),
          read("routeGroups", () => backend().RouteGroups()),
          read("legacyRules", () => backend().RouteRules()),
          read("createJobs", () => backend().CreateJobs()),
          read("defaultExit", () => backend().DefaultExit()),
          read("workspaces", () => backend().Workspaces()),
          read("settings", () => backend().Settings()),
          read("qemuBuilds", () => backend().QEMUBuilds()),
          backend()
            .Upgrade()
            .then(
              (v) => void (data.upgrade = v),
              () => void (data.upgrade = ""),
            ),
        ]);
      }
      changed();
    } while (again);
  })().finally(() => (refreshing = null));
  return refreshing;
}

const toasts = h("div", { class: "toasts", role: "region", "aria-label": t.common.notices });
export const toastArea: HTMLElement = toasts;
onLanguage(() => toasts.setAttribute("aria-label", t.common.notices));

// toast reports something that went wrong. detail is the backend's own
// words. It stays until dismissed: a failure should not slip by.
export function toast(title: string, detail = ""): void {
  const el = h(
    "div",
    { class: "toast", role: "alert" },
    icon("alert"),
    h("div", { class: "grow" }, h("p", { class: "toast-title" }, title), detail !== "" && h("p", { class: "toast-text", lang: "en" }, detail)),
    button(t.common.dismiss, () => el.remove(), { kind: "ghost", size: "sm" }),
  );
  toasts.append(el);
  while (toasts.childElementCount > 3) {
    toasts.firstElementChild?.remove();
  }
}

export interface Outcome {
  task?: Task;
  // error is why the backend refused, before running anything.
  error?: string;
}

// act runs one action: it marks what it works on as busy, reports a
// refusal or a failed task, and re-reads the state afterwards. quiet
// leaves the reporting to the caller.
export async function act(keys: string[], call: () => Promise<Task | void>, quiet = false): Promise<Outcome> {
  keys.forEach((k) => busy.add(k));
  changed();
  const outcome: Outcome = {};
  try {
    const task = await call();
    if (task) {
      outcome.task = task;
      tasks.record(task);
      if (!task.ok && !quiet) {
        tasks.reveal(task.id);
        toast(t.common.failed(task.title), task.error);
      }
    }
  } catch (e) {
    outcome.error = errorText(e);
    if (!quiet) {
      toast(t.common.notRun, outcome.error);
    }
  }
  // the lists are current again before the controls come back
  await refresh();
  keys.forEach((k) => busy.delete(k));
  changed();
  return outcome;
}

// actStart is act for an action that starts a VM and waits for it.
export async function actStart(name: string, call: () => Promise<Task>, quiet = false): Promise<Outcome> {
  following.add(name);
  try {
    return await act(["vm:" + name], call, quiet);
  } finally {
    following.delete(name);
  }
}

// nav is the screen shown. vm names the VM whose page is open, and stays
// as the last one when another screen shows.
// tab is the tab a VM's page opens on, "" for its first.
export const nav = { current: "apps", vm: "", tab: "", go: (_screen: string, _vm?: string, _tab?: string): void => {} };

// createForm is how the VM screens fill in the Create form or jump to a
// resumed creation: create.ts sets it. They cannot import create.ts, which
// imports them.
export const createForm = { prefill: (_request: CreateRequest): void => {}, resume: (_name: string): void => {} };

export function memory(mb: number): string {
  return mb >= 1024 ? Number((mb / 1024).toFixed(1)) + " GB" : mb + " MB";
}

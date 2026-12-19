// QEMU setup: the page shown until a QEMU build is the default, and the
// QEMU panel of Settings. Every change runs `pvm qemu` as a task.

import { backend, errorText, openURL, type QEMUBuild, type QEMUPinned, type QEMUState, type Task } from "./api";
import { badge, banner, button, callout, command, dialog, h, loading, mono, part, redraw, spinner } from "./dom";
import { type Part } from "./en";
import { t } from "./i18n";
import { icon } from "./icons";
import { platform, type Platform } from "./shell";
import { act, busy, data, touched } from "./store";
import { qemuName } from "./vms";

interface OfficialGuide {
  title: string;
  text: string;
  notFound: string;
  command: string;
  url: string;
}

function officialGuide(p: Platform): OfficialGuide {
  switch (p) {
    case "darwin":
      return {
        title: "QEMU from Homebrew",
        text: t.qemu.officialTextMac,
        notFound: t.qemu.notFoundMac,
        command: "brew install qemu",
        url: "https://www.qemu.org/download/#macos",
      };
    case "linux":
      return {
        title: t.qemu.officialTitleLinux,
        text: t.qemu.officialTextLinux,
        notFound: t.qemu.notFoundLinux,
        command: "sudo apt install qemu-system-x86 qemu-utils",
        url: "https://www.qemu.org/download/#linux",
      };
    default:
      return {
        title: "QEMU from MSYS2 UCRT64",
        text: t.qemu.officialText,
        notFound: t.qemu.notFound,
        command: "pacman -S mingw-w64-ucrt-x86_64-qemu",
        url: "https://www.qemu.org/download/#windows",
      };
  }
}

// failure is the last setup task that failed, shown on the page with a
// way to try again.
let failure: { text: string; again: () => void } | null = null;

function run(again: () => void, call: () => Promise<Task | void>): void {
  failure = null;
  void act(["qemu"], call, true).then((o) => {
    const text = o.error ?? (o.task && !o.task.ok ? o.task.error : "");
    failure = text ? { text, again } : null;
    // act drew the page before this was known
    touched();
  });
}

const install = (): void => run(install, () => backend().InstallQEMU());

function installFile(): void {
  run(installFile, async () => {
    const path = await backend().PickQEMUArchive();
    return path === "" ? undefined : backend().InstallQEMUFromFile(path);
  });
}

const useOfficial = (): void => run(useOfficial, () => backend().UseOfficialQEMU());

function checkAgain(): void {
  void act(["qemu"], () => backend().CheckQEMUAgain());
}

function problem(): HTMLElement | false {
  if (!failure) {
    return false;
  }
  const f = failure;
  // a PAC-only proxy cannot be followed by pvm; a downloaded archive can
  const pac = /\bPAC\b|proxy auto-config/i.test(f.text);
  return callout(
    "danger",
    "alert",
    h("p", { lang: "en", class: "mono" }, f.text),
    pac && h("p", null, t.qemu.pacHint),
    h("div", { class: "qemu-actions" }, button(t.qemu.tryAgain, f.again, { size: "sm", icon: "play" }), pac && button(t.qemu.fromFile, installFile, { size: "sm", icon: "upload" })),
  );
}

function projectCard(q: QEMUState): HTMLElement {
  const working = busy.has("qemu");
  const r = q.recommended;
  return h(
    "section",
    { class: "panel qemu-card" },
    h("div", { class: "panel-head" }, h("h2", { class: "fieldset-title" }, t.qemu.projectTitle, " ", badge(t.qemu.recommended, "accent"))),
    h(
      "div",
      { class: "setting setting--stack" },
      h("p", { class: "hint" }, t.qemu.projectText(r.size_mb)),
      r.id === ""
        ? callout("warn", "note", t.qemu.noPin(officialGuide(platform()).title))
        : h(
            "div",
            { class: "qemu-actions" },
            button(t.qemu.install, install, { kind: "primary", icon: "download", disabled: working, key: "qemu:install" }),
            button(t.qemu.fromFile, installFile, { icon: "upload", disabled: working, key: "qemu:file" }),
          ),
    ),
  );
}

function officialCard(q: QEMUState): HTMLElement {
  const working = busy.has("qemu");
  const o = q.official;
  const guide = officialGuide(platform());
  return h(
    "section",
    { class: "panel qemu-card" },
    h("div", { class: "panel-head" }, h("h2", { class: "fieldset-title", lang: "en" }, o.label || guide.title)),
    h(
      "div",
      { class: "setting setting--stack" },
      h("p", { class: "hint" }, guide.text),
      o.found
        ? h(
            "div",
            null,
            h("p", null, t.qemu.found(o.version), " ", mono(o.path)),
            h("div", { class: "qemu-actions" }, button(t.qemu.useOfficial, useOfficial, { kind: "primary", icon: "check", disabled: working, key: "qemu:official" })),
          )
        : h(
            "div",
            null,
            h("p", { class: "hint" }, guide.notFound),
            command(guide.command),
            h(
              "div",
              { class: "qemu-actions" },
              button(t.qemu.openDownloads, () => openURL(guide.url), { icon: "route", key: "qemu:downloads" }),
              button(t.qemu.checkAgain, checkAgain, { icon: "clock", disabled: working, key: "qemu:check" }),
            ),
          ),
    ),
  );
}

// page is the first-run page. Under WSL2 it also says that setting up
// QEMU moves the app to the native backend.
export function page(wsl: boolean, back?: () => void): HTMLElement {
  const q = data.state!.qemu;
  const working = busy.has("qemu");
  return h(
    "div",
    { class: "state qemu-page" },
    working ? h("div", { class: "state-art state-art--accent", "aria-hidden": "true" }, spinner()) : h("div", { class: "state-art", "aria-hidden": "true" }, icon("cpu", "xl")),
    h("h1", { class: "state-title" }, working ? t.qemu.working : t.qemu.title),
    h("p", { class: "state-text" }, t.qemu.text),
    wsl && h("div", { class: "state-block" }, callout("info", "note", ...t.qemu.wslNote(mono("wsl -- pvm")))),
    q.problem !== "" && h("div", { class: "state-block" }, callout("warn", "note", h("span", { lang: "en" }, q.problem))),
    h("div", { class: "state-block qemu-block" }, problem(), projectCard(q), officialCard(q)),
    back && button(t.qemu.back, back, { kind: "ghost" }),
    h("p", { class: "hint qemu-notice" }, t.qemu.notice),
  );
}

function removeDialog(b: QEMUBuild): void {
  dialog({
    title: [t.qemu.removeTitle(b.id)],
    content: [h("p", null, b.source === "project" ? t.qemu.removeProject : t.qemu.removeOfficial)],
    submit: t.qemu.remove,
    submitIcon: "trash",
    danger: true,
    narrow: true,
    onSubmit: () => void act(["qemu"], () => backend().RemoveQEMU(b.id, true)),
  });
}

// installDialog offers the builds this pvm pins for the host, an archive
// from a file and the host's official QEMU.
function installDialog(): void {
  const q = data.state!.qemu;
  const list = h("div", { class: "radio-list", role: "radiogroup", "aria-label": t.qemu.build }, loading());
  const preview = h("div", { class: "slot" });
  let chosen = "";
  const show = () => preview.replaceChildren(chosen === "" ? h("span") : command("pvm qemu install " + chosen));
  const d = dialog({
    title: [t.qemu.moreTitle],
    content: [
      list,
      preview,
      h(
        "div",
        { class: "row-gap" },
        button(t.qemu.fromFile, () => {
          d.close();
          installFile();
        }, { size: "sm", icon: "upload" }),
        q.official.found &&
          !q.official.registered &&
          button(t.qemu.useOfficial, () => {
            d.close();
            useOfficial();
          }, { size: "sm" }),
      ),
    ],
    submit: t.qemu.install,
    submitIcon: "download",
    narrow: true,
    submitState: () => ({ disabled: chosen === "", label: chosen === "" ? t.qemu.install : t.qemu.installNamed(chosen) }),
    onSubmit: () => {
      const tag = chosen;
      run(() => void backend().InstallQEMUBuild(tag), () => backend().InstallQEMUBuild(tag));
    },
  });
  backend()
    .QEMUPinned()
    .then(
      (pins) => {
        const open = pins.filter((p) => !p.installed && p.withdrawn === "");
        chosen = open[0]?.id ?? "";
        list.replaceChildren(
          ...pins.map((p) => {
            const radio = h("input", { type: "radio", name: "qemu-build", value: p.id, disabled: p.installed || p.withdrawn !== "" });
            radio.checked = p.id === chosen;
            radio.addEventListener("change", () => {
              chosen = p.id;
              show();
            });
            const notes = [p.recommended ? t.qemu.recommendedNote : "", p.size_mb > 0 ? t.qemu.about(p.size_mb) : "", p.installed ? t.qemu.installed : "", p.withdrawn !== "" ? t.qemu.withdrawn(p.withdrawn) : ""];
            return h("label", { class: "radio-card" }, radio, h("span", null, h("strong", { lang: "en" }, "QEMU " + p.id), h("span", { class: "hint" }, notes.filter(Boolean).join(" · "))));
          }),
          ...(pins.length === 0 ? [h("p", { class: "hint" }, t.qemu.noPin(officialGuide(platform()).title))] : []),
        );
        show();
        list.dispatchEvent(new Event("input", { bubbles: true }));
      },
      (e) => list.replaceChildren(banner(t.qemu.pinnedError, errorText(e))),
    );
}

// cleanDialog lists what `pvm qemu gc` deletes before it asks.
function cleanDialog(): void {
  const list = h("div", { class: "slot" }, loading());
  let count = 0;
  dialog({
    title: [t.qemu.cleanTitle],
    content: [list],
    submit: t.qemu.clean,
    submitIcon: "trash",
    danger: true,
    narrow: true,
    submitState: () => ({ disabled: count === 0 }),
    onSubmit: () => void act(["qemu"], () => backend().CleanQEMU(true)),
  });
  backend()
    .QEMULeftovers()
    .then(
      (all) => {
        count = all.length;
        list.replaceChildren(
          all.length === 0
            ? h("p", null, t.qemu.cleanNone)
            : h(
                "div",
                null,
                h("p", null, t.qemu.cleanText),
                h("ul", { class: "plain-list" }, ...all.map((l) => h("li", null, mono(l.path), h("span", { class: "hint" }, " " + l.size_mb + " MB · " + l.reason)))),
              ),
        );
        list.dispatchEvent(new Event("input", { bubbles: true }));
      },
      (e) => list.replaceChildren(banner(t.qemu.cleanError, errorText(e))),
    );
}

// pinned is read once: it is built into this pvm.
let pinned: QEMUPinned[] | null = null;
let pinning = false;
function readPinned(): void {
  if (pinned || pinning) {
    return;
  }
  pinning = true;
  backend()
    .QEMUPinned()
    .then((list) => {
      pinned = list;
      touched();
    })
    .catch(() => (pinning = false));
}

// users are the VMs that run on a build: pinned to it, or following the
// default when it is the default.
function users(id: string, isDefault: boolean): string[] {
  return (data.vms ?? []).filter((vm) => vm.qemu === id || (isDefault && vm.qemu === "") || vm.qemu_running === id).map((vm) => vm.name);
}

function ago(iso: string): string {
  const days = Math.floor((Date.now() - new Date(iso).getTime()) / 86400e3);
  return days < 1 ? t.qemu.today : days < 14 ? t.qemu.daysAgo(days) : days < 60 ? t.qemu.weeksAgo(Math.floor(days / 7)) : t.qemu.monthsAgo(Math.floor(days / 30));
}

// buildMode says which CPU mode the build runs VMs in under WHPX, with
// the name PerfVM in its colour.
function buildMode(b: QEMUBuild): Part[] {
  const perfvm = h("span", { class: "perf-text", lang: "en" }, "PerfVM");
  if (b.perfvm) {
    return t.qemu.perfBuild(perfvm);
  }
  return b.source === "official" ? t.qemu.compatOfficial(perfvm) : t.qemu.compatProject(perfvm);
}

function buildRow(b: QEMUBuild): HTMLElement {
  const working = busy.has("qemu");
  const q = data.state!.qemu;
  const using = users(b.id, b.default);
  const sub = [
    b.source === "project" ? t.qemu.projectBuild : b.label,
    b.size_mb > 0 ? b.size_mb + " MB" : "",
    b.installed_at !== "" ? ago(b.installed_at) : "",
    using.length > 0 ? t.qemu.usedBy(using.join(t.qemu.and)) : t.qemu.unused,
  ];
  const why = b.default ? t.qemu.defaultKept : using.length > 0 ? t.qemu.inUse(using.join(t.qemu.and)) : "";
  return h(
    "div",
    { class: "li", title: b.path },
    icon("cpu"),
    h(
      "div",
      { class: "grow" },
      h(
        "div",
        { class: "li-name" },
        h("span", { lang: "en" }, qemuName(b)),
        b.id === q.recommended.id && badge(t.qemu.recommended, "accent"),
        b.default && badge(t.qemu.isDefault, "ok"),
        b.withdrawn !== "" && badge(t.qemu.withdrawnShort, "danger"),
      ),
      h("div", { class: "li-sub" }, sub.filter(Boolean).join(" · ")),
      data.state!.accel === "whpx" && h("div", { class: "li-sub" }, ...buildMode(b)),
      b.withdrawn !== "" && h("div", { class: "li-sub li-sub--warn" }, t.qemu.withdrawn(b.withdrawn)),
    ),
    h(
      "div",
      { class: "row-gap" },
      !b.default && button(t.qemu.makeDefault, () => void act(["qemu"], () => backend().UseQEMU(b.id)), { size: "sm", disabled: working, key: "qemu:use:" + b.id }),
      button(t.qemu.removeMore, () => removeDialog(b), {
        size: "sm",
        kind: "ghost-danger",
        disabled: working || why !== "",
        title: why,
        key: "qemu:rm:" + b.id,
      }),
    ),
  );
}

// missingRow is a build VMs are pinned to that is not installed.
function missingRow(id: string, pinned: boolean): HTMLElement {
  const working = busy.has("qemu");
  const names = (data.vms ?? []).filter((vm) => vm.qemu === id).map((vm) => vm.name);
  return h(
    "div",
    { class: "li" },
    icon("cpu"),
    h(
      "div",
      { class: "grow" },
      h("div", { class: "li-name" }, h("span", { lang: "en" }, "QEMU " + id), badge(t.vms.qemuMissing, "danger")),
      h("div", { class: "li-sub" }, t.qemu.missingText(names.join(t.qemu.and))),
    ),
    pinned &&
      button(t.qemu.installNamed(id), () => run(() => void backend().InstallQEMUBuild(id), () => backend().InstallQEMUBuild(id)), {
        size: "sm",
        kind: "primary",
        disabled: working,
        key: "qemu:install:" + id,
      }),
  );
}

// The QEMU page of the sidebar stays as it is built here; its parts are
// drawn again only when what they show changes.
const head = h("header", { class: "page-head" });
const failed = h("div");
const warned = h("div");
const list = h("div", { class: "list" });
const perVM = h("p", { class: "hint" });
const notice = h("p", { class: "hint qemu-notice" });
const body = h("div", { class: "page-body" }, failed, warned, list, perVM, notice);
const builtPage = h("div", { class: "page page--measure" }, head, body);

// screen is the QEMU page of the sidebar: the builds, which VMs run on
// them, and how to add more.
export function screen(): HTMLElement {
  const q = data.state!.qemu;
  const builds = data.qemuBuilds ?? [];
  const working = busy.has("qemu");
  const vms = data.vms ?? [];
  const missing = [...new Set(vms.filter((vm) => vm.qemu_missing).map((vm) => vm.qemu))];
  const offered = (id: string): boolean => (pinned ?? []).some((p) => p.id === id && p.withdrawn === "");
  readPinned();
  redraw(head, working, () => [
    h("div", null, h("h1", { class: "page-title" }, "QEMU"), h("p", { class: "page-sub" }, t.qemu.pageText)),
    h(
      "div",
      { class: "page-actions" },
      button(t.qemu.more, installDialog, { icon: "download", disabled: working, key: "qemu:more" }),
      button(t.qemu.cleanButton, cleanDialog, { kind: "ghost", disabled: working, key: "qemu:gc" }),
    ),
  ]);
  part(failed, failure && failure.text, () => [problem()]);
  part(warned, q.problem, () => [q.problem !== "" && callout("warn", "note", h("span", { lang: "en" }, q.problem))]);
  // a row says how long ago its build was installed, in days
  const today = Math.floor(Date.now() / 86400e3);
  redraw(
    list,
    [builds, missing.map((id) => [id, offered(id)]), vms.map((vm) => [vm.name, vm.qemu, vm.qemu_running]), working, q.recommended.id, data.state!.accel, today],
    () => [...missing.map((id) => missingRow(id, offered(id))), ...builds.map(buildRow)],
  );
  redraw(perVM, null, () => [t.qemu.perVM]);
  redraw(notice, null, () => [t.qemu.notice]);
  return builtPage;
}

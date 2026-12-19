// The Images screen: the images pvm makes VMs from, on this computer. A
// base image is a distribution's cloud image as downloaded; a golden one is
// what pvm bakes from it, in numbered versions, with the programs and the
// settings a VM needs. A VM's disk is an overlay on the image it was made
// from, so an image a VM uses cannot be removed.

import { backend, errorText, type Image, type ImageRecord, type Task } from "./api";
import { output, type Output } from "./diag";
import { badge, banner, button, command, dialog, h, loading, mono, part, place, redraw, type Child } from "./dom";
import { t } from "./i18n";
import { icon } from "./icons";
import { size } from "./progress";
import { busy, data, touched } from "./store";
import { when } from "./workspaces";

let records: ImageRecord[] | null = null;
let specs: Image[] = [];
let readError = "";
// the VMs the records were read with: a VM made or deleted changes who uses what
let readWith = "";

const vmNames = (): string => (data.vms ?? []).map((vm) => vm.name).join(",");

async function read(): Promise<void> {
  readWith = vmNames();
  try {
    const [list, supported] = await Promise.all([backend().ImageRecords(), backend().Images()]);
    records = list;
    specs = supported;
    readError = "";
  } catch (e) {
    readError = errorText(e);
  }
  touched();
}

export function enter(): void {
  void read();
}

// A spec with what is on disk for it: its golden versions, newest first,
// and its base image.
interface Group {
  spec: string;
  supported: boolean;
  golden: ImageRecord[];
  base: ImageRecord | undefined;
  isDefault: boolean;
}

function groups(): Group[] {
  const by = new Map<string, Group>();
  const of = (spec: string): Group => {
    let g = by.get(spec);
    if (!g) {
      g = { spec, supported: false, golden: [], base: undefined, isDefault: false };
      by.set(spec, g);
    }
    return g;
  };
  specs.forEach((s) => (of(s.spec).supported = true));
  for (const r of records ?? []) {
    const g = of(r.spec);
    if (r.kind === "golden") {
      g.golden.push(r);
    } else {
      g.base = r;
    }
    g.isDefault ||= r.default;
  }
  by.forEach((g) => g.golden.sort((a, b) => b.version - a.version));
  // the default first, the other images on disk, then the ones pvm can fetch
  const has = (g: Group): number => (g.golden.length > 0 || g.base ? 0 : 1);
  return [...by.values()].sort((a, b) => Number(b.isDefault) - Number(a.isDefault) || has(a) - has(b) || a.spec.localeCompare(b.spec));
}

// Each action's output shows in its image's panel, and the prune's under
// the page's head; an output stays where it is while the rows around it
// change.
const outputs = new Map<string, Output>();
function outOf(spec: string): Output {
  let out = outputs.get(spec);
  if (!out) {
    out = output();
    outputs.set(spec, out);
  }
  return out;
}

// run is one action on the images: it shows its output and reads the
// images again once it ends. title is the task's, as the backend names it.
function run(spec: string, title: string, call: () => Promise<Task>): void {
  const key = spec === "" ? "images" : "image:" + spec;
  void outOf(spec)
    .run([key], title, call)
    .then(read);
}

const working = (spec: string): boolean => busy.has("image:" + spec) || busy.has("images");

const bake = (spec: string, fresh: boolean): void => run(spec, "Bake image " + spec, () => backend().BakeImage(spec, fresh));
const fetch = (spec: string): void => run(spec, "Fetch base image " + spec, () => backend().FetchImage(spec));
const setDefault = (spec: string, on: boolean): void =>
  run(spec, on ? "Set default image to " + spec : "Clear default image", () => backend().SetDefaultImage(on ? spec : ""));

function removeCommand(r: ImageRecord): string {
  return ["pvm image rm", r.spec, ...(r.kind === "base" ? ["--base"] : ["v" + r.version]), "-y"].join(" ");
}

function removeDialog(r: ImageRecord): void {
  const what = r.kind === "golden" ? t.images.goldenIn(r.version) : t.images.baseIn;
  dialog({
    title: t.images.removeTitle(mono(r.spec), what),
    content: [
      h("p", null, t.images.removeText(r.file, size(r.size_bytes))),
      h("p", { class: "hint" }, r.kind === "base" ? t.images.removeBase : r.latest ? t.images.removeLatest : t.images.removeOld),
      command(removeCommand(r)),
    ],
    submit: t.images.removeSubmit,
    submitIcon: "trash",
    danger: true,
    narrow: true,
    onSubmit: () => run(r.spec, "Remove image " + r.spec, () => backend().RemoveImage(r.spec, r.kind === "golden" ? r.version : 0, r.kind === "base", true)),
  });
}

// pruneDialog names the old versions it knows no VM uses; the files that
// belong to no image are found by pvm itself.
function pruneDialog(): void {
  const old = (records ?? []).filter((r) => r.kind === "golden" && !r.latest && r.used_by.length === 0);
  dialog({
    title: [t.images.pruneTitle],
    content: [
      h("p", null, t.images.pruneText),
      h("p", { class: "hint" }, old.length > 0 ? t.images.pruneFound(old.map((r) => r.spec + " v" + r.version + " (" + size(r.size_bytes) + ")").join(t.images.listSep)) : t.images.pruneNone),
      h("p", { class: "hint" }, t.images.pruneKeeps),
      command("pvm image prune -y"),
    ],
    submit: t.images.pruneSubmit,
    submitIcon: "trash",
    danger: true,
    narrow: true,
    onSubmit: () => run("", "Prune unused images", () => backend().PruneImages(true)),
  });
}

// users names the VMs on an image; a gateway VM is pvm's own.
function users(r: ImageRecord): Child {
  if (r.used_by.length === 0) {
    return h("span", { class: "hint" }, t.images.unused);
  }
  return h(
    "span",
    { class: "image-users" },
    h("span", { class: "hint" }, t.images.usedBy),
    ...r.used_by.map((vm) => (vm.startsWith("gateway") ? h("span", { class: "tag", title: vm }, t.images.gateway) : h("span", { class: "tag", lang: "en" }, vm))),
  );
}

function recordRow(r: ImageRecord, busyNow: boolean): HTMLElement {
  const used = r.used_by.length > 0;
  const inUse = used ? t.images.inUse(r.used_by.filter((vm) => !vm.startsWith("gateway")).join(t.images.listSep) || t.images.gateway) : "";
  return h(
    "div",
    { class: "image-row", "data-kind": r.kind },
    h("span", { class: "image-icon", "aria-hidden": "true" }, icon(r.kind === "golden" ? "sparkle" : "download")),
    h(
      "div",
      { class: "grow" },
      h(
        "div",
        { class: "image-name" },
        h("span", null, r.kind === "golden" ? t.images.golden(r.version) : t.images.base),
        r.kind === "golden" && r.latest && badge(t.images.latest, "ok"),
        r.kind === "golden" && r.outdated && badge(t.images.outdated, "warn"),
      ),
      h(
        "div",
        { class: "image-sub" },
        h("span", null, size(r.size_bytes)),
        r.built_at !== "" && h("span", null, t.images.built, when(r.built_at)),
        r.qemu_build !== "" && h("span", { lang: "en" }, "QEMU " + r.qemu_build),
        h("span", { class: "mono", lang: "en" }, r.file),
      ),
      users(r),
      r.kind === "golden" &&
        r.outdated &&
        r.latest &&
        h(
          "div",
          { class: "image-note" },
          h("p", { class: "hint" }, t.images.outdatedText),
          button(t.images.rebake, () => bake(r.spec, true), { size: "sm", icon: "refresh", disabled: busyNow, key: "image:rebake:" + r.spec }),
        ),
    ),
    button(t.images.remove, () => removeDialog(r), {
      size: "sm",
      kind: "ghost-danger",
      disabled: busyNow || used,
      title: inUse,
      label: t.images.removeLabel(r.spec, r.kind === "golden" ? t.images.goldenIn(r.version) : t.images.baseIn),
      key: "image:rm:" + r.file,
    }),
  );
}

// One panel per image, kept across redraws: its head and its rows are
// drawn again when what they show changes, and its output stays put.
interface Panel {
  el: HTMLElement;
  head: HTMLElement;
  rows: HTMLElement;
}
const panels = new Map<string, Panel>();
function panelOf(g: Group): HTMLElement {
  let p = panels.get(g.spec);
  if (!p) {
    const head = h("div", { class: "image-head" });
    const rows = h("div", { class: "image-rows" });
    p = { el: h("section", { class: "panel panel--pad image-group" }, head, rows, outOf(g.spec).el), head, rows };
    panels.set(g.spec, p);
  }
  const busyNow = working(g.spec);
  const hasGolden = g.golden.length > 0;
  redraw(p.head, [g.spec, g.isDefault, hasGolden, !!g.base, g.supported, busyNow], () => [
    h("h2", { class: "image-spec", lang: "en" }, g.spec),
    g.isDefault && badge(t.images.isDefault, "accent"),
    h("span", { class: "grow" }),
    g.supported && !hasGolden && button(t.images.bake, () => bake(g.spec, false), { size: "sm", icon: "sparkle", disabled: busyNow, key: "image:bake:" + g.spec }),
    g.supported && !g.base && button(t.images.fetch, () => fetch(g.spec), { size: "sm", kind: "ghost", icon: "download", disabled: busyNow, key: "image:fetch:" + g.spec }),
    button(g.isDefault ? t.images.clearDefault : t.images.setDefault, () => setDefault(g.spec, !g.isDefault), {
      size: "sm",
      kind: "ghost",
      disabled: busyNow || !g.supported,
      key: "image:default:" + g.spec,
    }),
  ]);
  const list = [...g.golden, ...(g.base ? [g.base] : [])];
  redraw(p.rows, [list, busyNow], () => (list.length > 0 ? list.map((r) => recordRow(r, busyNow)) : [h("p", { class: "hint" }, t.images.notHere)]));
  return p.el;
}

// The page, its head and its list stay; see settings.ts.
const head = h("header", { class: "page-head" });
const notice = h("div");
const intro = h("p", { class: "hint page-intro" });
const list = h("div", { class: "image-list" });
const pruneOut = outOf("").el;
const page = h("div", { class: "page page--measure" }, head, h("div", { class: "page-body" }, notice, intro, pruneOut, list));

export function render(): HTMLElement {
  if (records !== null && vmNames() !== readWith) {
    void read();
  }
  const pruning = busy.has("images");
  redraw(head, [pruning, records === null], () => [
    h("div", null, h("h1", { class: "page-title" }, t.images.title), h("p", { class: "page-sub" }, t.images.lede)),
    h(
      "div",
      { class: "page-actions" },
      button(t.images.prune, pruneDialog, { icon: "trash", disabled: pruning || records === null, key: "images:prune" }),
    ),
  ]);
  part(notice, readError, () => [readError !== "" && banner(t.images.readError, readError)]);
  redraw(intro, null, () => [t.images.intro, " ", h("span", null, t.images.defaultHint)]);
  if (records === null && readError === "") {
    redraw(list, "loading", () => [loading()]);
  } else {
    place(list, groups().map(panelOf));
    delete list.dataset.shows;
  }
  return page;
}

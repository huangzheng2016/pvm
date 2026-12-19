// The Plugins screen: where the apps pvm installs in VMs come from. The
// sources whose signed indexes pvm syncs, the apps of the catalog by
// origin, and plugin packages installed from a file or a link.

import { backend, copyText, errorText, type AppPlugin, type AppSource, type Task } from "./api";
import { badge, banner, button, callout, command, dialog, field, h, iconButton, input, loading, mono, redraw, setFieldError, tag } from "./dom";
import { t } from "./i18n";
import { icon } from "./icons";
import { act, busy, touched } from "./store";
import { when } from "./workspaces";

let sources: AppSource[] | null = null;
let plugins: AppPlugin[] | null = null;
let readError = "";
let query = "";
let show: "all" | "installed" | "available" = "all";

async function load(): Promise<void> {
  try {
    [sources, plugins] = await Promise.all([backend().AppSources(), backend().AppPlugins()]);
    readError = "";
  } catch (e) {
    readError = errorText(e);
  }
  touched();
}

export function enter(): void {
  void load();
}

// run is act for what changes the sources or the plugins, which the store
// does not read: they are read again after.
function run(keys: string[], call: () => Promise<Task>, quiet = false): ReturnType<typeof act> {
  return act(keys, call, quiet).then(async (o) => {
    await load();
    return o;
  });
}

// originName is where an app comes from: built into pvm, a source (pvm's
// own is the official one) or a package installed on this computer.
export function originName(origin: string): string {
  if (origin === "builtin") {
    return t.plugins.origin.builtin;
  }
  if (origin === "local") {
    return t.plugins.origin.local;
  }
  const source = origin.replace(/^source:/, "");
  return source === "official" ? t.plugins.origin.official : t.plugins.origin.source(source);
}

// The rules of the backend: a source's name, and a signing key's type.
const sourceRule = /^[a-z0-9][a-z0-9-]{0,31}$/;
const keyRule = /^(ecdsa-sha2-nistp384|ecdsa-sha2-nistp521|ssh-ed25519) [A-Za-z0-9+/]+={0,2}( \S.*)?$/;

// mark shows what is wrong with each field and says whether all are right.
function mark(...checks: [HTMLElement, string][]): boolean {
  checks.forEach(([control, problem]) => setFieldError(control, problem));
  return checks.every(([, problem]) => problem === "");
}

/* ---- sources ---- */

function addSourceDialog(): void {
  const name = input({ class: "input input--mono", placeholder: "my-apps", "data-key": "source:name" });
  const link = input({ class: "input input--mono", placeholder: "https://example.com/index.json", "data-key": "source:link" });
  const key = h("textarea", { class: "input input--mono textarea", rows: 3, spellcheck: "false", placeholder: "ssh-ed25519 AAAA…", "data-key": "source:key" });
  const cmd = h("div", { class: "slot" });
  const show = (): void => cmd.replaceChildren(command("pvm app source add " + (name.value.trim() || "<name>") + " " + (link.value.trim() || "<index link>") + " --key <public key>"));
  [name, link].forEach((c) => c.addEventListener("input", show));
  show();
  dialog({
    title: [t.plugins.addTitle],
    text: [t.plugins.addText],
    content: [field(t.plugins.name, name, t.plugins.nameHint), field(t.plugins.indexLink, link, t.plugins.indexHint), field(t.plugins.publicKey, key, t.plugins.keyHint), cmd],
    submit: t.plugins.addSubmit,
    submitIcon: "plus",
    validate: () => {
      const n = name.value.trim();
      const k = key.value.trim();
      return mark(
        [name, !sourceRule.test(n) ? t.plugins.nameBad : sources?.some((s) => s.name === n) ? t.plugins.nameTaken(n) : ""],
        [link, /^https:\/\/\S+$/.test(link.value.trim()) ? "" : t.plugins.linkBad],
        [key, k === "" ? t.plugins.keyNeeded : keyRule.test(k) ? "" : t.plugins.keyBad],
      );
    },
    onSubmit: () => {
      const n = name.value.trim();
      // a source lists its apps once it is synced
      void run(["source:" + n], () => backend().AddAppSource(n, link.value.trim(), key.value.trim())).then((o) => {
        if (o.task?.ok) {
          void run(["source:" + n], () => backend().SyncAppSources(n));
        }
      });
    },
  });
}

function removeSourceDialog(s: AppSource): void {
  dialog({
    title: t.plugins.removeSourceTitle(mono(s.name)),
    content: [h("p", null, t.plugins.removeSourceText), s.builtin && h("p", { class: "hint" }, t.plugins.removeOfficial), command("pvm app source rm " + s.name)],
    submit: t.plugins.removeSourceSubmit,
    submitIcon: "trash",
    danger: true,
    narrow: true,
    onSubmit: () => void run(["source:" + s.name], () => backend().RemoveAppSource(s.name, true)),
  });
}

// short shows a fingerprint by its ends; the whole is copied.
const short = (fp: string): string => (fp.length > 24 ? fp.slice(0, 15) + "…" + fp.slice(-6) : fp);

function sourceRow(s: AppSource): HTMLElement {
  const working = busy.has("source:" + s.name) || busy.has("source:*");
  let host = s.url;
  try {
    host = new URL(s.url).host;
  } catch {
    // shown as it is
  }
  const copied = h("span", { class: "hint", role: "status" });
  return h(
    "div",
    { class: "li source", "data-row": s.name },
    h("span", { class: "source-icon", "aria-hidden": "true" }, working ? h("span", { class: "spinner spinner--sm" }) : icon(s.builtin ? "shield" : "link")),
    h(
      "div",
      { class: "grow" },
      h("div", { class: "li-name" }, h("span", { lang: "en" }, s.name), s.builtin && badge(t.plugins.builtin, "accent")),
      h(
        "div",
        { class: "li-sub" },
        h("span", { class: "mono", lang: "en", title: s.url }, host),
        " · ",
        t.plugins.apps(s.app_count),
        " · ",
        s.synced_at === "" ? t.plugins.notSynced : h("span", null, t.plugins.synced, when(s.synced_at)),
      ),
      h(
        "div",
        { class: "li-sub source-key" },
        t.plugins.key + " ",
        h("code", { class: "mono", lang: "en", title: s.fingerprint }, short(s.fingerprint)),
        iconButton("copy", t.plugins.copyKey(s.name), () => void copyText(s.fingerprint).then((ok) => (copied.textContent = ok ? t.common.copied : t.common.copyFailed)), {
          small: true,
          tip: t.common.copy,
          key: "source:" + s.name + ":copy",
        }),
        copied,
      ),
      s.last_error !== "" && callout("danger", "alert", h("p", null, t.plugins.syncFailed), h("p", { class: "mono", lang: "en" }, s.last_error)),
    ),
    h(
      "div",
      { class: "row-gap" },
      button(t.plugins.sync, () => void run(["source:" + s.name], () => backend().SyncAppSources(s.name)), {
        size: "sm",
        icon: "refresh",
        disabled: working,
        label: t.plugins.syncOf(s.name),
        key: "source:" + s.name + ":sync",
      }),
      iconButton("trash", t.plugins.removeSourceOf(s.name), () => removeSourceDialog(s), { small: true, disabled: working, key: "source:" + s.name + ":remove" }),
    ),
  );
}

/* ---- the catalog ---- */

function removePluginDialog(p: AppPlugin): void {
  const source = p.origin.startsWith("source:") ? p.origin.slice("source:".length) : "";
  dialog({
    title: t.plugins.removeTitle(h("span", { lang: "en" }, p.name)),
    content: [
      h("p", null, t.plugins.removeText),
      p.overridden === "builtin" && h("p", null, t.plugins.removeBack),
      source !== "" && h("p", { class: "hint" }, t.plugins.removeListed(source)),
      command("pvm app plugin rm " + p.id),
    ],
    submit: t.plugins.removeSubmit,
    submitIcon: "trash",
    danger: true,
    narrow: true,
    onSubmit: () => void run(["plugin:" + p.id], () => backend().RemoveAppPlugin(p.id, true)),
  });
}

// glyph is an app's icon, or its first letter when the plugin has none.
export const glyph = (p: AppPlugin): HTMLElement =>
  p.icon !== ""
    ? h("img", { class: "plugin-icon", src: p.icon, alt: "" })
    : h("span", { class: "plugin-icon plugin-icon--letter", "aria-hidden": "true" }, p.name.slice(0, 1).toUpperCase());

function pluginCard(p: AppPlugin): HTMLElement {
  const working = busy.has("plugin:" + p.id);
  const systems = [p.distros.join(", "), p.arches.join(", ")].filter(Boolean).join(" · ");
  return h(
    "article",
    { class: "plugin", "data-row": p.id },
    h(
      "div",
      { class: "plugin-head" },
      glyph(p),
      h(
        "div",
        { class: "plugin-words" },
        h("h3", { class: "plugin-name" }, h("span", { lang: "en" }, p.name), p.version !== "" && p.version !== "builtin" && h("span", { class: "plugin-version" }, t.plugins.version(p.version))),
        h(
          "div",
          { class: "plugin-tags" },
          tag(originName(p.origin)),
          tag(p.window ? t.plugins.window : t.plugins.terminal),
          p.overridden !== "" && badge(t.plugins.overrides(p.overridden === "builtin" ? t.plugins.builtinApp : originName(p.overridden)), "warn"),
        ),
      ),
    ),
    h("p", { class: "plugin-desc", lang: "en" }, p.description),
    systems !== "" && h("p", { class: "hint mono", lang: "en" }, systems),
    !p.installed && h("p", { class: "hint" }, t.plugins.notDownloaded),
    (!p.installed || p.origin !== "builtin") &&
      h(
        "div",
        { class: "row-gap" },
        !p.installed &&
          button(t.plugins.download, () => void run(["plugin:" + p.id], () => backend().InstallAppPlugin(p.id, "", false, false)), {
            size: "sm",
            icon: "download",
            disabled: working,
            label: t.plugins.downloadOf(p.name),
            key: "plugin:" + p.id + ":download",
          }),
        p.installed &&
          p.origin !== "builtin" &&
          button(t.plugins.remove, () => removePluginDialog(p), { size: "sm", kind: "ghost", disabled: working, label: t.plugins.removeOf(p.name), key: "plugin:" + p.id + ":remove" }),
      ),
  );
}

/* ---- a package from a file or a link ---- */

function installDialog(): void {
  let from: "file" | "link" = "file";
  let path = "";
  const pathShown = h("span", { class: "mono hint", lang: "en" });
  const choose = button(
    t.plugins.chooseFile,
    () =>
      void backend()
        .PickPluginPackage()
        .then((p) => {
          if (p !== "") {
            path = p;
            pathShown.textContent = p;
            setFieldError(choose, "");
            choose.dispatchEvent(new Event("input", { bubbles: true }));
          }
        }),
    { size: "sm", icon: "folder", key: "package:file" },
  );
  const link = input({ class: "input input--mono", placeholder: "https://example.com/my-app_1.0.0.pvmapp", "data-key": "package:link" });
  const key = h("textarea", { class: "input input--mono textarea", rows: 2, spellcheck: "false", placeholder: "ssh-ed25519 AAAA…", "data-key": "package:key" });
  const unsigned = h("input", { type: "checkbox", "data-key": "package:unsigned" });
  const override = h("input", { type: "checkbox", "data-key": "package:override" });
  const unsignedWarn = h("div", { hidden: true }, callout("warn", "note", t.plugins.unsignedWarn));
  unsigned.addEventListener("change", () => (unsignedWarn.hidden = !unsigned.checked));
  const fileField = field(t.plugins.fromFile, h("div", { class: "row-gap" }, choose, pathShown));
  const linkField = field(t.plugins.link, link);
  linkField.hidden = true;
  const target = (): string => (from === "file" ? path : link.value.trim());
  const cmd = h("div", { class: "slot" });
  const showCommand = (): void => {
    const flags = [key.value.trim() !== "" && "--key <public key>", unsigned.checked && "--allow-unsigned", override.checked && "--override"].filter(Boolean).join(" ");
    cmd.replaceChildren(command("pvm app plugin install " + (target() || "<package>") + (flags ? " " + flags : "")));
  };
  const pick = (f: "file" | "link"): void => {
    from = f;
    fileField.hidden = f !== "file";
    linkField.hidden = f !== "link";
    for (const b of seg.children) {
      b.setAttribute("aria-pressed", String((b as HTMLElement).dataset.from === f));
    }
    showCommand();
  };
  const seg = h(
    "div",
    { class: "seg", role: "group", "aria-label": t.plugins.from },
    ...(["file", "link"] as const).map((f) =>
      h("button", { type: "button", "aria-pressed": String(f === from), "data-from": f, "data-key": "package:from:" + f, onclick: () => pick(f) }, f === "file" ? t.plugins.fromFile : t.plugins.fromLink),
    ),
  );
  const check = (box: HTMLInputElement, label: string, hint: string): HTMLElement =>
    h("label", { class: "check check--two" }, box, h("span", null, h("span", null, label), h("small", null, hint)));
  const form = h(
    "div",
    { class: "form-stack" },
    h("div", { class: "field" }, h("span", { class: "label" }, t.plugins.from), seg),
    fileField,
    linkField,
    field(t.plugins.publicKey, key, t.plugins.keyOptional),
    check(unsigned, t.plugins.unsigned, ""),
    unsignedWarn,
    check(override, t.plugins.override, t.plugins.overrideHint),
    cmd,
  );
  form.addEventListener("input", showCommand);
  form.addEventListener("change", showCommand);
  showCommand();
  dialog({
    title: [t.plugins.installTitle],
    text: [t.plugins.installText],
    content: [form],
    submit: t.plugins.install,
    submitIcon: "download",
    validate: () => {
      const k = key.value.trim();
      return mark(
        from === "file" ? [choose, path === "" ? t.plugins.noFile : ""] : [link, /^https:\/\/\S+$/.test(link.value.trim()) ? "" : t.plugins.linkBad],
        [key, k === "" || keyRule.test(k) ? "" : t.plugins.keyBad],
      );
    },
    // An id the catalog has already needs --override: the dialog stays
    // with the package and says to tick it.
    onSubmit: async () => {
      const o = await run(["plugins:install"], () => backend().InstallAppPlugin(target(), key.value.trim(), unsigned.checked, override.checked), true);
      if (o.error !== undefined) {
        return o.error;
      }
      if (o.task && !o.task.ok) {
        if (!override.checked && o.task.error.includes("--override")) {
          override.focus();
          return t.plugins.overrideAsk;
        }
        return o.task.error;
      }
      return "";
    },
  });
}

/* ---- the page ---- */

const head = h("header", { class: "page-head" });
const notice = h("div", { class: "slot" });
const sourcesHead = h("div", { class: "block-head" });
const sourcesText = h("p", { class: "hint" });
const sourceList = h("div", { class: "list" });
const sourcesBox = h("section", { class: "section" }, sourcesHead, sourcesText, sourceList);
const search = input({
  type: "search",
  "data-key": "plugins:search",
  oninput: () => {
    query = search.value;
    touched();
  },
});
const filterBox = h("div", { class: "seg", role: "group" });
const appsHead = h("div", { class: "block-head" });
const toolbar = h("div", { class: "toolbar", role: "search" }, h("label", { class: "search" }, icon("search"), search), filterBox);
const pluginList = h("div", { class: "plugin-grid" });
const appsBox = h("section", { class: "section" }, appsHead, toolbar, pluginList);
const body = h("div", { class: "page-body" }, notice, sourcesBox, appsBox);
const page = h("div", { class: "page" }, head, body);

export function render(): HTMLElement {
  redraw(head, null, () => [
    h("div", null, h("h1", { class: "page-title" }, t.plugins.title), h("p", { class: "page-sub" }, t.plugins.text)),
    h("div", { class: "page-actions" }, button(t.plugins.installPackage, installDialog, { kind: "primary", icon: "download", key: "plugins:install", disabled: busy.has("plugins:install") })),
  ]);
  redraw(notice, [readError, sources === null], () => [readError !== "" ? banner(t.plugins.readError, readError) : sources === null && loading()]);
  sourcesBox.hidden = appsBox.hidden = sources === null || plugins === null;
  if (!sources || !plugins) {
    return page;
  }

  const listed = sources;
  const syncing = busy.has("source:*");
  redraw(sourcesHead, [syncing, listed.length], () => [
    h("h2", { class: "h2" }, t.plugins.sourcesTitle),
    h(
      "div",
      { class: "row-gap" },
      listed.length > 0 &&
        button(t.plugins.syncAll, () => void run(["source:*"], () => backend().SyncAppSources("")), { size: "sm", icon: "refresh", disabled: syncing, key: "plugins:sync-all" }),
      button(t.plugins.addSource, addSourceDialog, { size: "sm", icon: "plus", key: "plugins:add-source" }),
    ),
  ]);
  redraw(sourcesText, null, () => [t.plugins.sourcesText]);
  const sourceBusy = listed.map((s) => busy.has("source:" + s.name));
  redraw(sourceList, [listed, sourceBusy, syncing], () => (listed.length > 0 ? listed.map(sourceRow) : [h("p", { class: "hint" }, t.plugins.noSources)]));

  const all = plugins;
  const q = query.trim().toLowerCase();
  const shown = all.filter(
    (p) =>
      (show === "all" || (show === "installed") === p.installed) &&
      (q === "" || [p.id, p.name, p.description, originName(p.origin)].some((s) => s.toLowerCase().includes(q))),
  );
  redraw(appsHead, all.length, () => [h("h2", { class: "h2" }, t.plugins.catalogTitle, " ", h("span", { class: "count count--idle" }, String(all.length)))]);
  search.placeholder = t.plugins.search;
  search.setAttribute("aria-label", t.plugins.search);
  redraw(filterBox, show, () =>
    (["all", "installed", "available"] as const).map((f) =>
      h(
        "button",
        {
          type: "button",
          "aria-pressed": String(show === f),
          "data-key": "plugins:show:" + f,
          onclick: () => {
            show = f;
            touched();
          },
        },
        t.plugins.filter[f],
      ),
    ),
  );
  filterBox.setAttribute("aria-label", t.plugins.filterLabel);
  redraw(pluginList, [shown, shown.map((p) => busy.has("plugin:" + p.id))], () => (shown.length > 0 ? shown.map(pluginCard) : [h("p", { class: "hint" }, t.plugins.noMatch)]));
  return page;
}

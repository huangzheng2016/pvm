// The split routing rules, on the Exits page. The rules are edited as a
// draft and saved at once: `pvm route add` only appends, so the backend
// removes the rules from the first change on and adds the rest back.

import { backend, errorText, type RouteRule } from "./api";
import { output } from "./diag";
import { banner, button, command, fold, h, iconButton, input, loading, select, setFieldError, type Child } from "./dom";
import { t } from "./i18n";
import { icon } from "./icons";
import { act, busy, data, touched } from "./store";

let was: RouteRule[] | null = null;
let draft: RouteRule[] = [];
let readError = "";

const same = (a: RouteRule, b: RouteRule): boolean =>
  a.type === b.type && a.pattern === b.pattern && a.action === b.action && (a.action !== "proxy" || a.exit === b.exit) && (a.action !== "internal" || a.dns === b.dns);

async function load(): Promise<void> {
  try {
    was = await backend().RouteRules();
    draft = was.map((r) => ({ ...r }));
    readError = "";
  } catch (e) {
    readError = errorText(e);
  }
  touched();
}

export function enter(): void {
  void load();
}

export const count = (): number => was?.length ?? 0;

// saved is the list as pvm has it, null before it was read.
export const saved = (): RouteRule[] | null => was;

// The target of a rule in one choice: direct, noexit, an exit or internal.
function targetOf(r: RouteRule): string {
  return r.action === "proxy" ? r.exit : r.action;
}

function setTarget(r: RouteRule, target: string): void {
  if (target === "direct" || target === "internal") {
    r.action = target;
    r.exit = "";
  } else {
    r.action = "proxy";
    r.exit = target;
  }
  if (r.action !== "internal") {
    r.dns = "";
  }
}

// commands lists what turning from into want runs, as the backend does.
export function commands(from: RouteRule[], want: RouteRule[]): string[] {
  let first = 0;
  while (first < from.length && first < want.length && same(from[first], want[first])) {
    first++;
  }
  const out: string[] = [];
  for (let i = from.length - 1; i >= first; i--) {
    out.push("pvm route rm " + i);
  }
  for (const r of want.slice(first)) {
    let line = "pvm route add " + r.action + " --" + r.type + " " + r.pattern;
    if (r.action === "proxy") {
      line += " --via " + r.exit;
    } else if (r.action === "internal" && r.dns !== "") {
      line += " --dns " + r.dns;
    }
    out.push(line);
  }
  return out;
}

function problem(r: RouteRule): string {
  if (r.pattern.trim() === "" || /[\s,]/.test(r.pattern)) {
    return t.rules.patternBad;
  }
  if (r.type === "cidr" && !/^[0-9a-fA-F:.]+\/\d{1,3}$/.test(r.pattern)) {
    return t.rules.cidrBad;
  }
  if (r.action === "internal" && r.type === "cidr") {
    return t.rules.internalCidr;
  }
  return "";
}

const types = (): { value: string; label: string }[] =>
  (["domain-suffix", "domain-prefix", "domain-keyword", "cidr"] as const).map((v) => ({ value: v, label: t.rules.types[v] }));

function targets(current: string): { value: string; label: string }[] {
  const exits = (data.exits ?? []).map((e) => ({ value: e.name, label: t.rules.via(e.name) }));
  const list = [...exits, { value: "direct", label: t.rules.direct }, { value: "noexit", label: t.rules.block }, { value: "internal", label: t.rules.internal }];
  if (!list.some((o) => o.value === current)) {
    list.push({ value: current, label: t.rules.gone(current) });
  }
  return list;
}

// The row being dragged, by its place in the draft.
let dragging = -1;

function row(r: RouteRule, i: number): HTMLElement {
  const k = (a: string) => "rule:" + i + ":" + a;
  const type = select(types(), r.type, {
    class: "select select--sm",
    "data-key": k("type"),
    "aria-label": t.rules.typeOf(i + 1),
    onchange: () => {
      r.type = type.value as RouteRule["type"];
      touched();
    },
  });
  const pattern = input({
    class: "input input--sm input--mono",
    value: r.pattern,
    placeholder: r.type === "cidr" ? "203.0.113.0/24" : "example.com",
    "data-key": k("pattern"),
    "aria-label": t.rules.patternOf(i + 1),
  });
  // typing redraws only the status and the commands, so the caret stays
  pattern.addEventListener("input", () => {
    r.pattern = pattern.value.trim();
    pattern.toggleAttribute("aria-invalid", r.pattern !== "" && problem(r) !== "");
    drawFoot();
  });
  pattern.addEventListener("change", () => touched());
  const target = select(targets(targetOf(r)), targetOf(r), {
    class: "select select--sm",
    "data-key": k("target"),
    "aria-label": t.rules.targetOf(i + 1),
    onchange: () => {
      setTarget(r, target.value);
      touched();
    },
  });
  const dns = input({ class: "input input--sm input--mono", value: r.dns, placeholder: t.rules.hostDNS, "data-key": k("dns"), "aria-label": t.rules.dnsOf(i + 1) });
  dns.addEventListener("input", () => {
    r.dns = dns.value.trim();
    drawFoot();
  });
  if (r.pattern !== "" && problem(r) !== "") {
    pattern.setAttribute("aria-invalid", "true");
  }
  const moveBy = (d: number) => () => {
    const [x] = draft.splice(i, 1);
    draft.splice(i + d, 0, x);
    touched();
  };
  const grip = h("button", { type: "button", class: "grip", "aria-label": t.rules.grip(i + 1), "data-tip": t.rules.grip(i + 1) }, icon("grip", "sm"));
  const tr = h(
    "tr",
    null,
    h("td", { class: "rules-grip" }, grip),
    h("td", { class: "rules-n" }, String(i + 1)),
    h("td", null, type),
    h("td", null, pattern),
    h("td", null, h("div", { class: "rules-target" }, target, r.action === "internal" && dns)),
    h(
      "td",
      { class: "rules-ops" },
      iconButton("arrowUp", t.rules.up(i + 1), moveBy(-1), { small: true, disabled: i === 0, key: k("up") }),
      iconButton("arrowDown", t.rules.down(i + 1), moveBy(1), { small: true, disabled: i === draft.length - 1, key: k("down") }),
      iconButton(
        "trash",
        t.rules.remove(i + 1),
        () => {
          draft.splice(i, 1);
          touched();
        },
        { small: true, key: k("rm") },
      ),
    ),
  );
  // only the grip starts a drag, so the fields keep their text selection
  grip.addEventListener("pointerdown", () => (tr.draggable = true));
  tr.addEventListener("dragstart", (ev) => {
    dragging = i;
    ev.dataTransfer?.setData("text/plain", String(i));
    tr.classList.add("rules-dragging");
  });
  tr.addEventListener("dragend", () => {
    dragging = -1;
    tr.draggable = false;
    tr.classList.remove("rules-dragging");
    document.querySelectorAll(".rules-before, .rules-after").forEach((x) => x.classList.remove("rules-before", "rules-after"));
  });
  tr.addEventListener("dragover", (ev) => {
    if (dragging < 0 || dragging === i) {
      return;
    }
    ev.preventDefault();
    const box = tr.getBoundingClientRect();
    const after = ev.clientY > box.top + box.height / 2;
    tr.classList.toggle("rules-before", !after);
    tr.classList.toggle("rules-after", after);
  });
  tr.addEventListener("dragleave", () => tr.classList.remove("rules-before", "rules-after"));
  tr.addEventListener("drop", (ev) => {
    if (dragging < 0) {
      return;
    }
    ev.preventDefault();
    const after = tr.classList.contains("rules-after");
    const [x] = draft.splice(dragging, 1);
    let to = dragging < i ? i - 1 : i;
    if (after) {
      to++;
    }
    draft.splice(to, 0, x);
    dragging = -1;
    touched();
  });
  return tr;
}

const status = h("span", { class: "hint", role: "status" });
const saveButtons = h("div", { class: "row-gap" });
const cmds = h("div", { class: "cmd-list" });

// drawFoot follows the draft as it is typed: the buttons, the state and
// the commands saving runs.
function drawFoot(): void {
  const from = was ?? [];
  const dirty = draft.length !== from.length || draft.some((r, i) => !same(r, from[i]));
  const bad = draft.findIndex((r) => problem(r) !== "");
  const working = busy.has("rules");
  status.textContent = bad >= 0 ? t.rules.ruleBad(bad + 1, problem(draft[bad])) : dirty ? t.rules.dirty : t.rules.saved;
  status.classList.toggle("err-text", bad >= 0);
  saveButtons.replaceChildren(
    button(working ? t.rules.saving : t.rules.save, save, { kind: "primary", disabled: !dirty || bad >= 0 || working, key: "rules:save" }),
    ...(dirty
      ? [
          button(
            t.rules.discard,
            () => {
              draft = from.map((r) => ({ ...r }));
              touched();
            },
            { kind: "ghost", disabled: working, key: "rules:discard" },
          ),
        ]
      : []),
    status,
  );
  const list = bad >= 0 ? [] : commands(from, draft);
  cmds.replaceChildren(
    ...(bad >= 0
      ? [h("p", { class: "hint" }, t.rules.fixFirst)]
      : list.length === 0
        ? [h("p", { class: "hint" }, t.rules.unchanged)]
        : [...list.map((c) => command(c)), h("p", { class: "hint" }, t.rules.appendNote)]),
  );
}

function save(): void {
  const from = was ?? [];
  const want = draft.map((r) => ({ ...r }));
  void act(["rules"], () => backend().SaveRouteRules(from, want)).then(load);
}

const tryOut = output();
const tryTarget = input({ class: "input input--mono", placeholder: "www.example.org", "data-key": "rules:try" });
let tryVM = "";

function tester(): HTMLElement | false {
  const vms = data.vms ?? [];
  if (vms.length === 0) {
    return false;
  }
  if (!vms.some((vm) => vm.name === tryVM)) {
    tryVM = vms.find((vm) => vm.default)?.name ?? vms[0].name;
  }
  const pick = select(
    vms.map((vm) => ({ value: vm.name, label: vm.name })),
    tryVM,
    { class: "select select--fit", "data-key": "rules:try-vm", "aria-label": t.rules.tryVM, onchange: () => (tryVM = pick.value) },
  );
  tryTarget.setAttribute("aria-label", t.rules.tryTarget);
  const go = (): void => {
    const target = tryTarget.value.trim();
    if (target === "" || /[\s/]/.test(target)) {
      setFieldError(tryTarget, t.rules.tryBad);
      return;
    }
    setFieldError(tryTarget, "");
    tryOut.run(["rules:try"], "Where " + tryVM + " sends " + target, () => backend().ExplainRoute(tryVM, target));
  };
  // a handler property that returns false cancels the key, so this one
  // returns nothing
  tryTarget.onkeydown = (e) => {
    if (e.key === "Enter") {
      go();
    }
  };
  return h(
    "section",
    { class: "panel panel--pad" },
    h("div", { class: "block-head" }, h("h3", { class: "block-title" }, t.rules.tryTitle), h("code", { class: "flag" }, "pvm route explain")),
    h("div", { class: "field" }, h("div", { class: "inline-form" }, pick, tryTarget, button(t.rules.tryRun, go, { size: "sm", disabled: busy.has("rules:try"), key: "rules:try-run" })), h("p", { class: "field-error", role: "alert" })),
    tryOut.el,
  );
}

export function render(): HTMLElement {
  const parts: Child[] = [h("p", { class: "hint" }, t.rules.text)];
  if (readError !== "") {
    parts.push(banner(t.rules.readError, readError));
  } else if (!was) {
    parts.push(loading());
  } else {
    const head = (label: string, cls = "", hidden = false) => h("th", { class: cls || undefined, scope: "col" }, hidden ? h("span", { class: "sr-only" }, label) : label);
    parts.push(
      h(
        "div",
        { class: "panel rules-card" },
        draft.length > 0
          ? h(
              "table",
              { class: "rules" },
              h(
                "thead",
                null,
                h(
                  "tr",
                  null,
                  head(t.rules.colDrag, "rules-grip", true),
                  head("#", "rules-n"),
                  head(t.rules.colType),
                  head(t.rules.colValue),
                  head(t.rules.colTarget),
                  head(t.rules.colActions, "rules-ops", true),
                ),
              ),
              h("tbody", null, ...draft.map(row)),
            )
          : h("p", { class: "hint rules-none" }, t.rules.none),
        h(
          "div",
          { class: "rules-add" },
          button(
            t.rules.add,
            () => {
              draft.push({ type: "domain-suffix", pattern: "", action: "direct", exit: "", dns: "" });
              touched();
            },
            { size: "sm", icon: "plus", key: "rules:add" },
          ),
        ),
      ),
      saveButtons,
      fold("rules:commands", t.rules.willRun, "", [cmds], { flat: true }),
    );
    drawFoot();
  }
  parts.push(tester());
  return h("div", { class: "rules-page" }, ...(parts.filter(Boolean) as Node[]));
}

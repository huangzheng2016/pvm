// Split routing, on the Routing tab of the Exits page: the rules of each
// rule group, edited as a draft and saved at once, the tester, and the
// global rules older versions of pvm left behind. pvm no longer adds or
// changes global rules; those left apply until they are cleared, all at
// once, so the page only lists them and offers that.

import { backend, errorText, type RouteRule, type Task } from "./api";
import { output } from "./diag";
import { banner, button, callout, command, dialog, fold, h, iconButton, input, loading, optionNodes, redraw, select, setFieldError, sortable, tag, type Child, type OptionGroup } from "./dom";
import { t } from "./i18n";
import { icon } from "./icons";
import { act, busy, data, touched } from "./store";

const same = (a: RouteRule, b: RouteRule): boolean =>
  a.type === b.type && a.pattern === b.pattern && a.action === b.action && (a.action !== "proxy" || a.exit === b.exit) && (a.action !== "internal" || a.dns === b.dns);

const sameList = (a: RouteRule[], b: RouteRule[]): boolean => a.length === b.length && a.every((r, i) => same(r, b[i]));

// The target of a rule in one choice: direct, noexit, an exit, an exit
// group or internal.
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

const addLine = (r: RouteRule): string =>
  r.action === "proxy" ? " --via " + r.exit : r.action === "internal" && r.dns !== "" ? " --dns " + r.dns : "";

// moved finds want as was with one rule moved, as the backend looks for
// it: the rule's place before and after.
function moved(was: RouteRule[], want: RouteRule[]): [number, number] | null {
  if (was.length !== want.length || was.length < 2) {
    return null;
  }
  for (let i = 0; i < was.length; i++) {
    const rest = [...was.slice(0, i), ...was.slice(i + 1)];
    for (let j = 0; j < want.length; j++) {
      if (i !== j && sameList([...rest.slice(0, j), was[i], ...rest.slice(j)], want)) {
        return [i, j];
      }
    }
  }
  return null;
}

// groupCommands lists what turning the rules of a rule group from into
// want runs, as the backend does: one move, or the rules from the first
// change on removed and added back.
export function groupCommands(name: string, from: RouteRule[], want: RouteRule[]): string[] {
  if (sameList(from, want)) {
    return [];
  }
  const move = moved(from, want);
  if (move) {
    return ["pvm route group move " + name + " " + move[0] + " " + move[1]];
  }
  let first = 0;
  while (first < from.length && first < want.length && same(from[first], want[first])) {
    first++;
  }
  const out: string[] = [];
  for (let i = from.length - 1; i >= first; i--) {
    out.push("pvm route group remove-rule " + name + " " + i);
  }
  for (const r of want.slice(first)) {
    out.push("pvm route group add " + name + " " + r.action + (r.type === "any" ? " --any" : " --" + r.type + " " + r.pattern) + addLine(r));
  }
  return out;
}

function problem(r: RouteRule): string {
  if (r.type === "any") {
    return r.action === "internal" ? t.rules.internalCidr : "";
  }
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
  (["domain-suffix", "domain-prefix", "domain-keyword", "cidr", "any"] as const).map((v) => ({ value: v, label: t.rules.types[v] }));

// targets are where a rule can send traffic: an exit or an exit group,
// never a rule group, or one of the routes pvm has by itself.
function targets(current: string): OptionGroup[] {
  const list: OptionGroup[] = [
    { label: t.routes.exits, options: (data.exits ?? []).map((e) => ({ value: e.name, label: t.rules.via(e.name) })) },
    { label: t.routes.exitGroups, options: (data.exitGroups ?? []).map((g) => ({ value: g.name, label: t.rules.viaGroup(g.name) })) },
    {
      label: "",
      options: [
        { value: "direct", label: t.rules.direct },
        { value: "noexit", label: t.rules.block },
        { value: "internal", label: t.rules.internal },
      ],
    },
  ];
  if (!list.some((g) => g.options.some((o) => o.value === current))) {
    list.push({ label: "", options: [{ value: current, label: t.rules.gone(current) }] });
  }
  return list;
}

export interface RuleEditorSpec {
  // key starts the keys of the buttons, and is what busy holds while the
  // rules are saved; rowKey starts the keys of the rows.
  key: string;
  rowKey: string;
  read(): Promise<RouteRule[]>;
  save(was: RouteRule[], want: RouteRule[]): Promise<Task>;
  commands(was: RouteRule[], want: RouteRule[]): string[];
}

export interface RuleEditor {
  enter(): void;
  // el is the table, the buttons and the commands, built once.
  el: HTMLElement;
  render(): void;
}

// ruleEditor is the table of a rule group's rules, edited as a draft,
// with its buttons and the commands saving runs.
export function ruleEditor(spec: RuleEditorSpec): RuleEditor {
  let was: RouteRule[] | null = null;
  let draft: RouteRule[] = [];
  let readError = "";

  async function load(): Promise<void> {
    try {
      was = await spec.read();
      draft = was.map((r) => ({ ...r }));
      readError = "";
    } catch (e) {
      readError = errorText(e);
    }
    touched();
  }

  function row(r: RouteRule, i: number): HTMLElement {
    const k = (a: string) => spec.rowKey + ":" + i + ":" + a;
    const type = select(types(), r.type, {
      class: "select select--sm rules-type",
      "data-key": k("type"),
      "aria-label": t.rules.typeOf(i + 1),
      onchange: () => {
        const was = r.type;
        r.type = type.value as RouteRule["type"];
        // a rule that matches everything has no value to type
        if (r.type === "any") {
          r.pattern = "*";
        } else if (was === "any") {
          r.pattern = "";
        }
        // the buttons and the commands follow at once; the row is drawn
        // again when the choice lets go of the focus
        drawFoot();
        touched();
      },
    });
    const pattern = input({
      class: "input input--sm input--mono rules-value",
      value: r.type === "any" ? "*" : r.pattern,
      placeholder: r.type === "cidr" ? "203.0.113.0/24" : "example.com",
      disabled: r.type === "any",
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
    const target = select([], targetOf(r), {
      class: "select select--sm",
      "data-key": k("target"),
      "aria-label": t.rules.targetOf(i + 1),
      onchange: () => {
        setTarget(r, target.value);
        drawFoot();
        touched();
      },
    });
    target.replaceChildren(...optionNodes(targets(targetOf(r))));
    target.value = targetOf(r);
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
    sortable(tr, grip, i, (from, to) => {
      const [x] = draft.splice(from, 1);
      draft.splice(to, 0, x);
      touched();
    });
    return tr;
  }

  // The rule group's last rule: what no rule matches is blocked. It is not
  // a rule of the list, so it cannot be moved or removed.
  const terminal = (): HTMLElement =>
    h(
      "tr",
      { class: "rules-terminal" },
      h("td", { class: "rules-grip" }, h("span", { class: "rules-lock", "aria-hidden": "true" }, icon("lock", "sm"))),
      h("td", { class: "rules-n" }),
      h("td", { colspan: 2 }, t.ruleGroups.terminal),
      h("td", null, t.ruleGroups.terminalTarget),
      h("td", { class: "rules-ops" }, h("span", { class: "sr-only" }, t.ruleGroups.terminalHint)),
    );

  const status = h("span", { class: "hint", role: "status" });
  const saveButtons = h("div", { class: "row-gap" });
  const cmds = h("div", { class: "cmd-list" });

  // drawFoot follows the draft as it is typed: the buttons, the state and
  // the commands saving runs. A button that did not change stays, with the
  // focus it has.
  function drawFoot(): void {
    const from = was ?? [];
    const dirty = !sameList(draft, from);
    const bad = draft.findIndex((r) => problem(r) !== "");
    const working = busy.has(spec.key);
    const said = bad >= 0 ? t.rules.ruleBad(bad + 1, problem(draft[bad])) : dirty ? t.rules.dirty : t.rules.saved;
    if (status.textContent !== said) {
      status.textContent = said;
    }
    status.classList.toggle("err-text", bad >= 0);
    redraw(saveButtons, [dirty, bad >= 0, working], () => [
      button(working ? t.rules.saving : t.rules.save, save, { kind: "primary", disabled: !dirty || bad >= 0 || working, key: spec.key + ":save" }),
      dirty &&
        button(
          t.rules.discard,
          () => {
            draft = (was ?? []).map((r) => ({ ...r }));
            touched();
          },
          { kind: "ghost", disabled: working, key: spec.key + ":discard" },
        ),
      status,
    ]);
    const list = bad >= 0 ? [] : spec.commands(from, draft);
    redraw(cmds, [bad >= 0, list], () =>
      bad >= 0 ? [h("p", { class: "hint" }, t.rules.fixFirst)] : list.length === 0 ? [h("p", { class: "hint" }, t.rules.unchanged)] : list.map((c) => command(c)),
    );
  }

  function save(): void {
    const from = was ?? [];
    const want = draft.map((r) => ({ ...r }));
    void act([spec.key], () => spec.save(from, want)).then(load);
  }

  const unread = h("div", { class: "slot" });
  const card = h("div", { class: "panel rules-card" });
  const willRun = h("div", { class: "slot" });
  const el = h("div", { class: "rules-editor" }, unread, card, saveButtons, willRun);

  return {
    enter: () => void load(),
    el,
    render() {
      const listed = readError === "" && was !== null;
      redraw(unread, [readError, was === null], () => [readError !== "" ? banner(t.rules.readError, readError) : !was && loading()]);
      card.hidden = saveButtons.hidden = !listed;
      const named = [(data.exits ?? []).map((e) => e.name), (data.exitGroups ?? []).map((g) => g.name)];
      redraw(card, listed && [draft, named], () => {
        if (!listed) {
          return [];
        }
        const head = (label: string, cls = "", hidden = false) => h("th", { class: cls || undefined, scope: "col" }, hidden ? h("span", { class: "sr-only" }, label) : label);
        // a rule that matches everything leaves nothing to the rules under it
        const everything = draft.findIndex((r) => r.type === "any");
        return [
          h(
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
            h("tbody", null, ...draft.map(row), terminal()),
          ),
          everything >= 0 && everything < draft.length - 1 && callout("warn", "note", t.ruleGroups.anyNotLast(everything + 1)),
          h(
            "div",
            { class: "rules-add" },
            button(
              t.rules.add,
              () => {
                draft.push({ type: "domain-suffix", pattern: "", action: "direct", exit: "", dns: "" });
                touched();
              },
              { size: "sm", icon: "plus", key: spec.key + ":add" },
            ),
          ),
        ];
      });
      redraw(willRun, listed, () => (listed ? [fold(spec.key + ":commands", t.rules.willRun, "", [cmds], { flat: true })] : []));
      if (listed) {
        drawFoot();
      }
    },
  };
}

/* ---- the global rules of older versions ---- */

export const legacy = (): RouteRule[] => data.legacyRules ?? [];

// legacyRefs are the legacy rules that send traffic to name, an exit or
// an exit group. A rule of an old version may name no action: it proxies.
export const legacyRefs = (name: string): RouteRule[] => legacy().filter((r) => r.action !== "direct" && r.action !== "internal" && r.exit === name);

// blocking are the legacy rules that block what they match: clearing
// them lets that traffic out.
const blocking = (): RouteRule[] => legacy().filter((r) => r.action !== "direct" && r.action !== "internal" && r.exit === "noexit");

function legacyTarget(r: RouteRule): string {
  if (r.action === "direct") {
    return t.rules.direct;
  }
  if (r.action === "internal") {
    return t.rules.internal + " · " + (r.dns || t.rules.hostDNS);
  }
  if (r.exit === "noexit") {
    return t.rules.block;
  }
  if ((data.exitGroups ?? []).some((g) => g.name === r.exit)) {
    return t.rules.viaGroup(r.exit);
  }
  return (data.exits ?? []).some((e) => e.name === r.exit) ? t.rules.via(r.exit) : t.rules.gone(r.exit);
}

const legacyValue = (r: RouteRule): string => (r.type === "any" ? "*" : r.pattern);

function legacyTable(list: RouteRule[]): HTMLElement {
  const head = (label: string, cls = "") => h("th", { class: cls || undefined, scope: "col" }, label);
  return h(
    "table",
    { class: "rules" },
    h("thead", null, h("tr", null, head("#", "rules-n"), head(t.rules.colType), head(t.rules.colValue), head(t.rules.colTarget))),
    h(
      "tbody",
      null,
      ...list.map((r, i) =>
        h(
          "tr",
          null,
          h("td", { class: "rules-n" }, String(i + 1)),
          h("td", null, t.rules.types[r.type] ?? r.type),
          h("td", null, h("span", { class: "mono", lang: "en" }, legacyValue(r))),
          h("td", null, legacyTarget(r)),
        ),
      ),
    ),
  );
}

// clearLegacy asks before it clears every legacy rule. A rule that
// blocks is named: once it is gone, what it blocked goes out.
export function clearLegacy(): void {
  const list = legacy();
  const blocked = blocking();
  dialog({
    title: [t.legacy.clearTitle],
    content: [
      h("p", null, t.legacy.clearText(list.length)),
      blocked.length > 0 && callout("warn", "alert", t.legacy.clearBlocks(blocked.map(legacyValue).join(t.exits.listSep))),
      h("p", { class: "hint" }, t.legacy.keep),
      command("pvm route legacy clear -y"),
    ],
    submit: t.legacy.clearSubmit(list.length),
    submitIcon: "trash",
    danger: true,
    narrow: true,
    onSubmit: () => void act(["exit:__legacy"], () => backend().ClearLegacyRouteRules(true)),
  });
}

// legacyDetail is what the Routing tab shows of the legacy rules: what
// they still do, the list, and the way to clear them.
export function legacyDetail(): Child[] {
  const list = legacy();
  const working = busy.has("exit:__legacy");
  return [
    h(
      "div",
      { class: "detail-head" },
      h("h2", { class: "detail-title" }, t.legacy.title),
      tag(t.legacy.tag, true),
      h("span", { class: "grow" }),
      button(working ? t.legacy.clearing : t.legacy.clear, clearLegacy, { size: "sm", kind: "danger-text", icon: "trash", disabled: working, key: "legacy:clear" }),
    ),
    h("p", { class: "hint detail-used" }, t.legacy.sub(list.length)),
    callout("warn", "note", h("p", null, t.legacy.text), h("p", null, t.legacy.keep)),
    h("div", { class: "panel rules-card" }, legacyTable(list)),
  ];
}

/* ---- the tester ---- */

// The tester stays as it is built: its output keeps where it is scrolled
// to, and the VM choice and the target what was put in.
const tryOut = output();
const tryTarget = input({ class: "input input--mono", placeholder: "www.example.org", "data-key": "rules:try" });
let tryVM = "";
const tryPick = select([], "", { class: "select select--fit", "data-key": "rules:try-vm", onchange: () => (tryVM = tryPick.value) });
const tryHead = h("div", { class: "block-head" });
const tryButton = h("div", { class: "slot" });
const trySection = h(
  "section",
  { class: "panel panel--pad" },
  tryHead,
  h("div", { class: "field" }, h("div", { class: "inline-form" }, tryPick, tryTarget, tryButton), h("p", { class: "field-error", role: "alert" })),
  tryOut.el,
);

function tryIt(): void {
  const target = tryTarget.value.trim();
  if (target === "" || /[\s/]/.test(target)) {
    setFieldError(tryTarget, t.rules.tryBad);
    return;
  }
  setFieldError(tryTarget, "");
  tryOut.run(["rules:try"], "Where " + tryVM + " sends " + target, () => backend().ExplainRoute(tryVM, target));
}
tryTarget.addEventListener("keydown", (e) => {
  if (e.key === "Enter") {
    tryIt();
  }
});
// a complaint goes as the target is put right
tryTarget.addEventListener("input", () => {
  if (tryTarget.hasAttribute("aria-invalid")) {
    setFieldError(tryTarget, "");
  }
});

// tester is where a VM sends an address, by every rule it meets: those
// of the rule group it is routed through, or the legacy rules.
export function tester(): HTMLElement {
  const vms = data.vms ?? [];
  trySection.hidden = vms.length === 0;
  if (vms.length === 0) {
    return trySection;
  }
  if (!vms.some((vm) => vm.name === tryVM)) {
    tryVM = vms.find((vm) => vm.default)?.name ?? vms[0].name;
  }
  redraw(tryHead, null, () => [h("h3", { class: "block-title" }, t.rules.tryTitle), h("code", { class: "flag" }, "pvm route explain")]);
  redraw(tryPick, vms.map((vm) => vm.name), () => vms.map((vm) => h("option", { value: vm.name }, vm.name)));
  if (tryPick.value !== tryVM) {
    tryPick.value = tryVM;
  }
  tryPick.setAttribute("aria-label", t.rules.tryVM);
  tryTarget.setAttribute("aria-label", t.rules.tryTarget);
  redraw(tryButton, busy.has("rules:try"), () => [button(t.rules.tryRun, tryIt, { size: "sm", disabled: busy.has("rules:try"), key: "rules:try-run" })]);
  return trySection;
}

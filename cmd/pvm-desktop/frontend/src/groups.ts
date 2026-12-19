// Exit groups and rule groups, on the Exits page. An exit group is a list
// of exits tried in order: traffic fails over down the list and back to
// the first. A rule group is a set of rules a VM is routed through in
// place of an exit; what its rules do not match is blocked.

import { backend, type ExitGroup, type RouteGroup, type RouteRule } from "./api";
import { output, type Output } from "./diag";
import { badge, button, callout, command, dialog, field, focusKey, groupedSelect, h, iconButton, input, mono, part, select, setFieldError, sortable, tag, type Child, type MenuItem } from "./dom";
import { t } from "./i18n";
import { icon } from "./icons";
import * as rules from "./rules";
import { act, busy, data } from "./store";
import { kindName, routeChoices } from "./vms";

// The CLI's rule, exit.ValidName.
const nameRule = /^[a-zA-Z][a-zA-Z0-9_-]{0,31}$/;
// Route targets that name no exit; pvm refuses them as names.
const reserved = ["direct", "noexit", "default"];

// Each group's test shows its output in its detail: a test of a group
// reaches the internet through its members, or through the targets of its
// rules, and passes when one of them answers.
const tests = new Map<string, Output>();
function testOf(name: string): Output {
  let out = tests.get(name);
  if (!out) {
    out = output();
    tests.set(name, out);
  }
  return out;
}
const test = (name: string): Promise<void> => testOf(name).run(["exit:" + name], "Test exit " + name, () => backend().TestExit(name, false));

// nameProblem says why name cannot name a new exit or group: a route
// names any of them, so exits, exit groups and rule groups share names.
export function nameProblem(name: string): string {
  if (!nameRule.test(name)) {
    return t.exits.nameBad;
  }
  if (reserved.includes(name)) {
    return t.exits.nameReserved(name);
  }
  if (data.exits?.some((e) => e.name === name)) {
    return t.exits.nameTaken(name);
  }
  if (data.exitGroups?.some((g) => g.name === name) || data.routeGroups?.some((g) => g.name === name)) {
    return t.exits.nameTakenGroup(name);
  }
  return "";
}

// Page is what the dialogs here ask of the Exits page.
export interface Page {
  // pick shows a route: an exit group on the Exits tab, a rule group on
  // the Routing tab.
  pick(name: string): void;
  // rules shows the legacy global rules.
  rules(): void;
}

export function setDefault(name: string): void {
  void act(["exit:" + name, "exit:__default"], () => backend().SetDefaultExit(name));
}

const listed = (names: string[]): string => names.join(t.exits.listSep);

// vmsLine names the VMs on a route, marking those that only follow the
// default.
function vmsLine(vms: string[]): string {
  return t.exits.usedVMs(listed(vms.map((n) => n + ((data.vms ?? []).find((vm) => vm.name === n)?.exit_own === false ? t.exits.followsDefault : ""))));
}

// own are the VMs routed through name by a route of their own, which a
// removal moves; those that follow the default move with it.
const own = (name: string) => (data.vms ?? []).filter((vm) => vm.exit_own && vm.exit === name);

// restarting are the VMs of vms that restart when their route changes.
const restarting = (vms: { name: string; state: string }[]): string[] => vms.filter((vm) => vm.state === "ready" || vm.state === "starting").map((vm) => vm.name);

// RuleRefs are the rule groups whose rules send traffic to a route, each
// with the values those rules match.
type RuleRefs = [group: string, patterns: string[]][];

export function ruleRefs(name: string): RuleRefs {
  return (data.routeGroups ?? []).flatMap((g): RuleRefs => {
    const patterns = g.rules.filter((r) => r.action === "proxy" && r.exit === name).map((r) => (r.type === "any" ? "*" : r.pattern));
    return patterns.length > 0 ? [[g.name, patterns]] : [];
  });
}

// byRuleGroup says refs one rule group at a time, such as
// work (example.com, 203.0.113.0/24).
export const byRuleGroup = (refs: RuleRefs): string => listed(refs.map(([group, patterns]) => t.exits.ruleGroupRules(group, listed(patterns))));

// moveRules is rules with the traffic they send to name sent to to: a
// rule cannot proxy to direct, so such a rule goes direct.
export function moveRules(list: RouteRule[], name: string, to: string): RouteRule[] {
  return list.map((r) => (r.action === "proxy" && r.exit === name ? (to === "direct" ? { ...r, action: "direct", exit: "" } : { ...r, exit: to }) : r));
}

// directNote warns, while to chooses direct, that the traffic moved there
// leaves through this computer's network.
export function directNote(to: HTMLSelectElement): HTMLElement {
  const note = h("div", { class: "slot" });
  const show = (): void => part(note, to.value === "direct", () => [to.value === "direct" && callout("warn", "note", t.exits.toDirect)]);
  to.addEventListener("change", show);
  show();
  return note;
}

// moveLines are the commands that move the default and the VMs' own
// routes from name to to, before name is removed.
function moveLines(name: string, isDefault: boolean, to: string): string[] {
  return [...(isDefault ? ["pvm route default --via " + to] : []), ...own(name).map((vm) => "pvm route " + vm.name + " --via " + to)];
}

/* ---- exit groups ---- */

export function exitGroupUsed(g: ExitGroup): string {
  const parts: string[] = [];
  if (g.vms.length > 0) {
    parts.push(vmsLine(g.vms));
  }
  const legacy = rules.legacyRefs(g.name);
  if (legacy.length > 0) {
    parts.push(t.exits.usedRules(listed(legacy.map((r) => r.pattern))));
  }
  const refs = ruleRefs(g.name);
  if (refs.length > 0) {
    parts.push(t.exits.usedRuleGroups(byRuleGroup(refs)));
  }
  return parts.length > 0 ? parts.join(t.exits.usedSep) : t.exits.notUsed;
}

// state is how the group stands: failed over to a fallback, or with no
// member up while a running VM needs it. active is "" both then and
// while the gateway follows no VM on the group, which only a running VM
// tells apart.
export function groupState(g: ExitGroup): "ok" | "failover" | "down" | "idle" {
  if (g.active !== "") {
    return g.active === g.members[0] ? "ok" : "failover";
  }
  return (data.vms ?? []).some((vm) => g.vms.includes(vm.name) && vm.state === "ready") ? "down" : "idle";
}

export function exitGroupMenu(g: ExitGroup, page: Page): MenuItem[] {
  return [
    { label: t.groups.editMore, icon: "edit", action: () => exitGroupDialog(g, page) },
    { label: t.exits.removeMore(g.name), icon: "trash", action: () => removeExitGroupDialog(g, page), danger: true, divided: true },
  ];
}

export function exitGroupDetail(g: ExitGroup, page: Page): Child[] {
  const working = busy.has("exit:" + g.name);
  const primary = g.members[0] ?? "";
  const state = groupState(g);
  return [
    h(
      "div",
      { class: "detail-head" },
      h("h2", { class: "detail-title", lang: "en" }, g.name),
      tag(t.groups.tag),
      g.default && badge(t.common.isDefault, "accent"),
      h("span", { class: "grow" }),
      !g.default && button(t.exits.setDefault, () => setDefault(g.name), { size: "sm", disabled: working, key: "exit:default" }),
      button(t.exits.testReach, () => void test(g.name), { size: "sm", icon: "pulse", disabled: working || g.members.length === 0, key: "exitgroup:test" }),
      button(t.groups.edit, () => exitGroupDialog(g, page), { size: "sm", icon: "edit", disabled: working, key: "exitgroup:edit" }),
      iconButton("trash", t.exits.removeMore(g.name), () => removeExitGroupDialog(g, page), { small: true, disabled: working, key: "exitgroup:remove" }),
    ),
    h("p", { class: "hint detail-used" }, exitGroupUsed(g)),
    state === "down" && callout("danger", "alert", t.groups.allDown),
    state === "failover" && callout("warn", "note", t.groups.failedOver(g.active, primary)),
    h(
      "section",
      { class: "panel panel--pad" },
      h("div", { class: "block-head" }, h("h3", { class: "block-title" }, t.groups.orderTitle)),
      h(
        "ol",
        { class: "hop-list" },
        ...g.members.map((m, i) => {
          const exit = (data.exits ?? []).find((e) => e.name === m);
          return h(
            "li",
            { class: "hop-row" + (m === g.active ? " hop-row--active" : "") },
            h("span", { class: "hop-role" }, i === 0 ? t.groups.primary : t.groups.fallback(i)),
            h("span", { class: "grow" }, h("span", { lang: "en" }, m), " ", exit ? h("span", { class: "member-kind" }, kindName(exit)) : badge(t.groups.memberGone, "warn")),
            m === g.active && badge(t.groups.active, "ok"),
          );
        }),
      ),
      h("p", { class: "hint" }, t.groups.orderText),
      state === "idle" && h("p", { class: "hint" }, t.groups.notLive),
    ),
    testOf(g.name).el,
  ];
}

// exitGroupDialog makes a new exit group, or changes the members of g.
export function exitGroupDialog(g: ExitGroup | null, page: Page): void {
  const members = g ? [...g.members] : [];
  const name = input({ class: "input input--mono", value: g?.name ?? "", "data-key": "exitgroup:name" });
  const groupName = (): string => (g ? g.name : name.value.trim());
  const list = h("ol", { class: "hop-list", "aria-label": t.groups.members });
  const add = select([], "", { "aria-label": t.groups.memberToAdd, "data-key": "exitgroup:add-pick" });
  const addButton = button(
    t.groups.addMember,
    () => {
      if (add.value !== "") {
        members.push(add.value);
        draw("exitgroup:add-pick");
      }
    },
    { size: "sm", icon: "plus", key: "exitgroup:add" },
  );
  add.addEventListener("change", () => (addButton.disabled = add.value === ""));
  const note = h("p", { class: "hint" });
  const cmd = h("div", { class: "slot" });
  const showCommand = (): void => {
    cmd.replaceChildren(command("pvm exit group set " + (groupName() || "<name>") + " " + members.join(" ")));
  };
  name.addEventListener("input", showCommand);

  function row(m: string, i: number): HTMLElement {
    const exit = (data.exits ?? []).find((e) => e.name === m);
    const k = (a: string): string => "exitgroup:member:" + m + ":" + a;
    const moveBy = (d: number) => () => {
      members.splice(i, 1);
      members.splice(i + d, 0, m);
      draw(k(d < 0 ? "up" : "down"));
    };
    const grip = h("button", { type: "button", class: "grip", "aria-label": t.groups.grip(m), "data-tip": t.groups.grip(m) }, icon("grip", "sm"));
    const li = h(
      "li",
      { class: "hop-row" },
      grip,
      h("span", { class: "hop-role" }, i === 0 ? t.groups.primary : t.groups.fallback(i)),
      h("span", { class: "grow" }, h("span", { lang: "en" }, m), " ", exit ? h("span", { class: "member-kind" }, kindName(exit)) : badge(t.groups.memberGone, "warn")),
      iconButton("arrowUp", t.exits.moveUp(m), moveBy(-1), { small: true, disabled: i === 0, key: k("up") }),
      iconButton("arrowDown", t.exits.moveDown(m), moveBy(1), { small: true, disabled: i === members.length - 1, key: k("down") }),
      iconButton(
        "cross",
        t.exits.removeHop(m),
        () => {
          members.splice(i, 1);
          // the focus goes to the row that takes this one's place
          const next = members[Math.min(i, members.length - 1)];
          draw(next === undefined ? "exitgroup:add-pick" : "exitgroup:member:" + next + ":rm");
        },
        { small: true, key: k("rm") },
      ),
    );
    sortable(li, grip, i, (from, to) => {
      const [x] = members.splice(from, 1);
      members.splice(to, 0, x);
      draw();
    });
    return li;
  }

  function draw(focus?: string): void {
    list.replaceChildren(...members.map(row));
    list.hidden = members.length === 0;
    const free = (data.exits ?? []).filter((e) => !members.includes(e.name));
    add.replaceChildren(h("option", { value: "" }, t.groups.pickMember), ...free.map((e) => h("option", { value: e.name }, e.name + " · " + kindName(e))));
    add.disabled = free.length === 0;
    addButton.disabled = true;
    note.textContent = (data.exits ?? []).length === 0 ? t.groups.noExits : members.length === 0 ? t.groups.noMembers : free.length === 0 ? t.groups.allIn : "";
    note.hidden = note.textContent === "";
    showCommand();
    // the submit button follows the members
    list.dispatchEvent(new Event("input", { bubbles: true }));
    focusKey(focus);
  }
  draw();

  dialog({
    title: g ? t.groups.editTitle(mono(g.name)) : [t.groups.newTitle],
    content: [
      !g && field(t.groups.name, name, t.exits.nameHint),
      h(
        "div",
        { class: "field" },
        h("span", { class: "label" }, t.groups.members),
        list,
        note,
        h("div", { class: "row-gap" }, add, addButton),
        h("p", { class: "hint" }, t.groups.membersHint),
      ),
      h("p", { class: "hint" }, t.groups.orderText),
      cmd,
    ],
    submit: g ? t.groups.saveSubmit : t.groups.createSubmit,
    submitIcon: g ? undefined : "plus",
    submitState: () => ({ disabled: members.length === 0 || (g !== null && members.join("\n") === g.members.join("\n")) }),
    validate: () => {
      if (g) {
        return true;
      }
      const bad = nameProblem(name.value.trim());
      setFieldError(name, bad);
      return bad === "";
    },
    onSubmit: () => {
      const n = groupName();
      void act(["exit:" + n], () => backend().SetExitGroup(n, [...members])).then((o) => {
        if (!g && o.task?.ok) {
          page.pick(n);
        }
      });
    },
  });
}

// removeExitGroupCommands is what RemoveExitGroup runs, as the backend
// lists it.
function removeExitGroupCommands(g: ExitGroup, to: string): string[] {
  const out = to === "" ? [] : moveLines(g.name, g.default, to);
  if (to !== "") {
    for (const rg of data.routeGroups ?? []) {
      out.push(...rules.groupCommands(rg.name, rg.rules, moveRules(rg.rules, g.name, to)));
    }
  }
  out.push("pvm exit group rm " + g.name);
  return out;
}

export function removeExitGroupDialog(g: ExitGroup, page: Page): void {
  const legacy = rules.legacyRefs(g.name).map((r) => r.pattern);
  const ruled = ruleRefs(g.name).length > 0;
  const used = g.default || own(g.name).length > 0 || ruled;
  // a rule group's rule cannot send traffic to another rule group
  const to = groupedSelect(routeChoices({ skip: g.name, ruleGroups: !ruled }), "noexit");
  const cmds = h("div", { class: "cmd-list" });
  const show = (): void => cmds.replaceChildren(...removeExitGroupCommands(g, used ? to.value : "").map(command));
  to.addEventListener("change", show);
  show();
  const restarts = restarting(own(g.name));
  const d = dialog({
    title: t.groups.removeTitle(mono(g.name)),
    content: [
      h("p", null, t.groups.removeText),
      // pvm refuses, before it changes anything, while a legacy rule names
      // the group
      legacy.length > 0 &&
        callout(
          "warn",
          "alert",
          h("p", null, t.legacy.refs(listed(legacy))),
          button(
            t.legacy.show,
            () => {
              d.close();
              page.rules();
            },
            { size: "sm" },
          ),
        ),
      ...(legacy.length > 0
        ? [h("p", { class: "hint" }, exitGroupUsed(g))]
        : used
          ? [
              h("p", null, exitGroupUsed(g)),
              g.default && h("p", null, t.groups.isDefault),
              field(t.exits.moveTo, to, t.exits.moveHint, ruled && t.common.gap + t.routes.noRuleGroups),
              directNote(to),
              restarts.length > 0 && callout("warn", "note", t.exits.restarts(listed(restarts))),
              cmds,
            ]
          : [h("p", { class: "hint" }, t.exits.noUsers), cmds]),
    ],
    submit: t.groups.removeSubmit(g.name),
    submitIcon: "trash",
    danger: true,
    narrow: true,
    submitState: () => ({ disabled: legacy.length > 0 }),
    onSubmit: () => void act(["exit:" + g.name], () => backend().RemoveExitGroup(g.name, used ? to.value : "", true)),
  });
}

/* ---- rule groups ---- */

// Each rule group's editor stays once it is built, with its draft.
const editors = new Map<string, rules.RuleEditor>();

export function editorOf(name: string): rules.RuleEditor {
  let ed = editors.get(name);
  if (!ed) {
    ed = rules.ruleEditor({
      key: "rg:" + name,
      rowKey: "rg:" + name + ":rule",
      read: async () => (await backend().RouteGroups()).find((g) => g.name === name)?.rules ?? [],
      save: (was, want) => backend().SaveRouteGroup(name, was, want),
      commands: (was, want) => rules.groupCommands(name, was, want),
    });
    editors.set(name, ed);
    ed.enter();
  }
  return ed;
}

// enter reads the rules of each group again as the page opens; a group
// that is gone drops its editor.
export function enter(): void {
  for (const [name, ed] of editors) {
    if (data.routeGroups?.some((g) => g.name === name) === false) {
      editors.delete(name);
    } else {
      ed.enter();
    }
  }
}

export const ruleGroupUsed = (g: RouteGroup): string => (g.vms.length > 0 ? vmsLine(g.vms) : t.ruleGroups.notUsed);

export function ruleGroupMenu(g: RouteGroup): MenuItem[] {
  return [{ label: t.exits.removeMore(g.name), icon: "trash", action: () => removeRuleGroupDialog(g), danger: true }];
}

// ruleGroupDetail is the head of a rule group's detail and its editor;
// the caller draws the editor first.
export function ruleGroupDetail(g: RouteGroup): Child[] {
  const working = busy.has("exit:" + g.name);
  return [
    h(
      "div",
      { class: "detail-head" },
      h("h2", { class: "detail-title", lang: "en" }, g.name),
      tag(t.ruleGroups.tag),
      g.default && badge(t.common.isDefault, "accent"),
      h("span", { class: "grow" }),
      !g.default && button(t.exits.setDefault, () => setDefault(g.name), { size: "sm", disabled: working, key: "rulegroup:default" }),
      button(t.exits.testReach, () => void test(g.name), { size: "sm", icon: "pulse", disabled: working || g.rules.length === 0, key: "rulegroup:test" }),
      iconButton("trash", t.exits.removeMore(g.name), () => removeRuleGroupDialog(g), { small: true, disabled: working, key: "rulegroup:remove" }),
    ),
    h("p", { class: "hint detail-used" }, ruleGroupUsed(g)),
    h("p", { class: "hint" }, t.ruleGroups.text),
    testOf(g.name).el,
    editorOf(g.name).el,
  ];
}

export function newRuleGroupDialog(page: Page): void {
  const name = input({ class: "input input--mono", "data-key": "rulegroup:name" });
  const cmd = h("div", { class: "slot" });
  const show = (): void => cmd.replaceChildren(command("pvm route group create " + (name.value.trim() || "<name>")));
  name.addEventListener("input", show);
  show();
  dialog({
    title: [t.ruleGroups.newTitle],
    content: [h("p", { class: "hint" }, t.ruleGroups.newText), field(t.ruleGroups.name, name, t.exits.nameHint), cmd],
    submit: t.ruleGroups.createSubmit,
    submitIcon: "plus",
    narrow: true,
    validate: () => {
      const bad = nameProblem(name.value.trim());
      setFieldError(name, bad);
      return bad === "";
    },
    onSubmit: () => {
      const n = name.value.trim();
      void act(["exit:" + n], () => backend().CreateRouteGroup(n)).then((o) => {
        if (o.task?.ok) {
          page.pick(n);
        }
      });
    },
  });
}

export function removeRuleGroupDialog(g: RouteGroup): void {
  const used = g.default || own(g.name).length > 0;
  const to = groupedSelect(routeChoices({ skip: g.name }), "noexit");
  const cmds = h("div", { class: "cmd-list" });
  const show = (): void => cmds.replaceChildren(...[...(used ? moveLines(g.name, g.default, to.value) : []), "pvm route group rm " + g.name].map(command));
  to.addEventListener("change", show);
  show();
  const restarts = restarting(own(g.name));
  dialog({
    title: t.ruleGroups.removeTitle(mono(g.name)),
    content: [
      h("p", null, t.ruleGroups.removeText),
      used && h("p", null, ruleGroupUsed(g)),
      used && g.default && h("p", null, t.groups.isDefault),
      used && field(t.exits.moveTo, to, t.exits.moveHint),
      used && directNote(to),
      used && restarts.length > 0 && callout("warn", "note", t.exits.restarts(listed(restarts))),
      !used && h("p", { class: "hint" }, t.ruleGroups.notUsed),
      cmds,
    ],
    submit: t.ruleGroups.removeSubmit(g.name),
    submitIcon: "trash",
    danger: true,
    narrow: true,
    onSubmit: () =>
      void act(["exit:" + g.name], () => backend().RemoveRouteGroup(g.name, used ? to.value : "", true)).then((o) => {
        if (o.task?.ok) {
          editors.delete(g.name);
        }
      }),
  });
}

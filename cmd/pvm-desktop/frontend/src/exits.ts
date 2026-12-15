import { backend, errorText, planned, type Exit, type ExitOptions, type MihomoHealth, type MihomoSource, type NodeHealth, type Task } from "./api";
import { output, type Output } from "./diag";
import { badge, banner, button, callout, command, contextMenu, dialog, field, h, iconButton, input, loading, mono, select, setFieldError, tag, type Child, type MenuItem } from "./dom";
import { language, t } from "./i18n";
import { icon, type IconName } from "./icons";
import * as prefs from "./prefs";
import * as rules from "./rules";
import { act, busy, data, refresh, toast, touched } from "./store";
import { kindName } from "./vms";
import { when } from "./workspaces";

// The CLI's rule, exit.ValidName.
const nameRule = /^[a-zA-Z][a-zA-Z0-9_-]{0,31}$/;
// What the backend takes as host:port: a name or an IPv4 address, or an
// IPv6 address in brackets.
const serverRule = /^([^\s:[\]-][^\s:[\]]*|\[[0-9a-fA-F:.]+\]):\d+$/;

// Route targets that name no exit; `pvm exit` refuses them as names.
const reserved = ["direct", "noexit", "default"];

function checkName(name: string): string {
  if (!nameRule.test(name)) {
    return t.exits.nameBad;
  }
  if (reserved.includes(name)) {
    return t.exits.nameReserved(name);
  }
  if (data.exits?.some((e) => e.name === name)) {
    return t.exits.nameTaken(name);
  }
  return "";
}

// linkHost is the host of a subscription link, or why it is none.
function linkHost(link: string): { host: string; bad: string } {
  try {
    const u = new URL(link.trim());
    return u.protocol === "https:" ? { host: u.hostname, bad: "" } : { host: "", bad: t.exits.linkHttps };
  } catch {
    return { host: "", bad: t.exits.linkBad };
  }
}

const quoted = (s: string): string => (/[\s"]/.test(s) ? JSON.stringify(s) : s);

// changed tells the form around el that something it holds changed, so
// its submit button and previews follow a control that is no input.
const changed = (el: HTMLElement): boolean => el.dispatchEvent(new Event("input", { bubbles: true }));

/* ---- adding an exit: a wizard of small dialogs ---- */

// The answers of the wizard, kept across its steps.
interface Draft {
  name: string;
  invite: string;
  vpsMode: "token" | "ssh";
  server: string;
  token: string;
  transport: string;
  ssh: string;
  src: "sub" | "file";
  link: string;
  file: string;
  nodes: string[];
  node: string;
}
let draft: Draft;

// The exits being added, listed until they are there.
const adding = new Set<string>();

function steps(names: string[], at: number): HTMLElement {
  return h(
    "div",
    { class: "wizard-steps", "aria-label": t.exits.steps },
    ...names.flatMap((n, i) => [i > 0 && h("span", { "aria-hidden": "true" }, "›"), i === at ? h("b", { "aria-current": "step" }, i + 1 + ". " + n) : h("span", null, i + 1 + ". " + n)]),
  );
}
const twoSteps = (at: number) => steps([t.exits.stepType, t.exits.stepDetails], at);
const mihomoSteps = (at: number) => steps([t.exits.stepType, t.exits.stepSource, t.exits.stepNode], at);

// nameField is the exit name, kept in the draft as it is typed.
function nameField(): { el: HTMLElement; input: HTMLInputElement } {
  const el = input({ class: "input input--mono", placeholder: "my-exit", value: draft.name });
  el.addEventListener("input", () => (draft.name = el.value.trim()));
  return { el: field(t.exits.name, el, t.exits.nameHint), input: el };
}

// preview shows the command a step runs and follows the controls.
function preview(line: () => string, ...controls: HTMLElement[]): HTMLElement {
  const slot = h("div", { class: "slot" });
  const show = () => slot.replaceChildren(command(line()));
  controls.forEach((c) => {
    c.addEventListener("input", show);
    c.addEventListener("change", show);
  });
  show();
  return slot;
}

function seg(label: string, choices: { value: string; label: string }[], value: string, pick: (v: string) => void): HTMLElement {
  const group = h("div", { class: "seg", role: "group", "aria-label": label });
  const buttons = choices.map((c) =>
    h(
      "button",
      {
        type: "button",
        "aria-pressed": String(c.value === value),
        onclick: () => {
          buttons.forEach((b, i) => b.setAttribute("aria-pressed", String(choices[i].value === c.value)));
          pick(c.value);
          changed(group);
        },
      },
      c.label,
    ),
  );
  group.append(...buttons);
  return group;
}

const trFlag = (): string => (draft.transport === "auto" ? "" : " --transport " + draft.transport);

function addWizard(): void {
  draft = { name: "", invite: "", vpsMode: "token", server: "", token: "", transport: "auto", ssh: "", src: "sub", link: "", file: "", nodes: [], node: "" };
  typeStep();
}

function typeStep(): void {
  let close = (): void => {};
  const card = (go: () => void, glyph: IconName, title: string, text: string, key: string) =>
    h(
      "button",
      {
        type: "button",
        class: "type-card",
        "data-key": "exits:type:" + key,
        onclick: () => {
          close();
          go();
        },
      },
      h("span", { class: "type-icon", "aria-hidden": "true" }, icon(glyph)),
      h("span", { class: "type-words" }, h("b", null, title), h("span", null, text)),
    );
  close = dialog({
    title: [t.exits.add],
    content: [
      twoSteps(0),
      h(
        "div",
        { class: "type-grid" },
        card(inviteStep, "link", t.exits.typeInvite, t.exits.typeInviteText, "invite"),
        card(vpsStep, "server", t.exits.typeVps, t.exits.typeVpsText, "vps"),
        card(warpStep, "cloud", t.exits.typeWarp, t.exits.typeWarpText, "warp"),
        card(sourceStep, "route", t.exits.typeMihomo, t.exits.typeMihomoText, "mihomo"),
      ),
    ],
    submit: "",
    wide: true,
    onSubmit: () => {},
  }).close;
}

// addExit runs the adding, lists the new exit meanwhile and selects it.
function addExit(name: string, call: () => Promise<Task>): void {
  selected = name;
  opened = true;
  view = "exits";
  adding.add(name);
  void act(["exit:" + name], call).finally(() => {
    adding.delete(name);
    touched();
  });
}

function inviteStep(): void {
  const name = nameField();
  const invite = input({ class: "input input--mono", type: "password", placeholder: "pvmx1:...", value: draft.invite });
  invite.addEventListener("input", () => (draft.invite = invite.value.trim()));
  dialog({
    title: [t.exits.inviteTitle],
    content: [
      twoSteps(1),
      name.el,
      field(t.exits.invite, invite, t.exits.inviteHint),
      preview(() => "pvm exit add " + (draft.name || "...") + " --invite <invite>", name.input),
      callout("info", "note", t.exits.probe),
    ],
    submit: t.exits.join,
    back: typeStep,
    submitState: () => ({ disabled: draft.name === "" || draft.invite === "" }),
    validate: () => {
      setFieldError(name.input, checkName(draft.name));
      setFieldError(invite, /^pvmx1:\S+$/.test(draft.invite) ? "" : t.exits.inviteBad);
      return ![name.input, invite].some((el) => el.hasAttribute("aria-invalid"));
    },
    onSubmit: () => addExit(draft.name, () => backend().AddExit({ name: draft.name, invite: draft.invite, server: "", token: "", transport: "auto" })),
  });
}

function vpsStep(): void {
  const name = nameField();
  const server = input({ class: "input input--mono", placeholder: "vps.example.com:18443", value: draft.server });
  server.addEventListener("input", () => (draft.server = server.value.trim()));
  const token = input({ class: "input input--mono", type: "password", value: draft.token });
  token.addEventListener("input", () => (draft.token = token.value.trim()));
  const ssh = input({ class: "input input--mono", placeholder: "root@vps.example.com", value: draft.ssh });
  ssh.addEventListener("input", () => (draft.ssh = ssh.value.trim()));
  const transport = select(
    [
      { value: "auto", label: t.exits.transportAuto },
      { value: "udp", label: "UDP" },
      { value: "tcp", label: t.exits.transportTcp },
    ],
    draft.transport,
  );
  transport.addEventListener("change", () => (draft.transport = transport.value));
  const tokenPart = h("div", { class: "form-stack" }, field(t.exits.server, server, t.exits.serverHint), field(t.exits.token, token, t.exits.tokenHint));
  const sshPart = h("div", { class: "form-stack" }, field(t.exits.sshAddr, ssh, t.exits.sshHint));
  const show = () => {
    tokenPart.hidden = draft.vpsMode !== "token";
    sshPart.hidden = draft.vpsMode !== "ssh";
  };
  const mode = seg(
    t.exits.method,
    [
      { value: "token", label: t.exits.vpsToken },
      { value: "ssh", label: t.exits.vpsSsh },
    ],
    draft.vpsMode,
    (v) => {
      draft.vpsMode = v as Draft["vpsMode"];
      show();
    },
  );
  show();
  dialog({
    title: [t.exits.vpsTitle],
    content: [
      twoSteps(1),
      name.el,
      mode,
      tokenPart,
      sshPart,
      field(t.exits.transport, transport),
      preview(
        () =>
          draft.vpsMode === "token"
            ? "pvm exit add " + (draft.name || "...") + " --server " + (draft.server || "...") + " --token-file <token file>" + trFlag()
            : "pvm exit deploy " + (draft.name || "...") + " --ssh " + (draft.ssh || "...") + trFlag(),
        name.input,
        server,
        ssh,
        transport,
        mode,
      ),
      callout("info", "note", t.exits.probe),
    ],
    submit: t.exits.addSubmit,
    back: typeStep,
    submitState: () => ({
      disabled: draft.name === "" || (draft.vpsMode === "token" ? draft.server === "" || draft.token === "" : draft.ssh === ""),
      label: draft.vpsMode === "token" ? t.exits.addSubmit : t.exits.deploySubmit,
    }),
    validate: () => {
      setFieldError(name.input, checkName(draft.name));
      if (draft.vpsMode === "token") {
        setFieldError(server, serverRule.test(draft.server) ? "" : t.exits.serverBad);
        setFieldError(token, /^\S+$/.test(draft.token) ? "" : t.exits.tokenBad);
        return ![name.input, server, token].some((el) => el.hasAttribute("aria-invalid"));
      }
      setFieldError(ssh, /^[^\s-]\S*$/.test(draft.ssh) ? "" : t.exits.sshBad);
      return ![name.input, ssh].some((el) => el.hasAttribute("aria-invalid"));
    },
    onSubmit: () =>
      addExit(draft.name, () =>
        draft.vpsMode === "token"
          ? backend().AddExit({ name: draft.name, invite: "", server: draft.server, token: draft.token, transport: draft.transport })
          : backend().DeployExit(draft.name, draft.ssh, draft.transport),
      ),
  });
}

function warpStep(): void {
  const name = nameField();
  dialog({
    title: [t.exits.warpTitle],
    content: [twoSteps(1), name.el, h("p", null, t.exits.warpText), preview(() => "pvm exit add-warp " + (draft.name || "..."), name.input)],
    submit: t.exits.warpSubmit,
    back: typeStep,
    submitState: () => ({ disabled: draft.name === "" }),
    validate: () => {
      setFieldError(name.input, checkName(draft.name));
      return !name.input.hasAttribute("aria-invalid");
    },
    onSubmit: () => addExit(draft.name, () => backend().AddWarpExit(draft.name)),
  });
}

function sourceStep(): void {
  const name = nameField();
  const link = input({ class: "input input--mono", type: "password", value: draft.link });
  const linkNote = h("p", { class: "hint" });
  const showLink = () => {
    const { host, bad } = draft.link === "" ? { host: "", bad: "" } : linkHost(draft.link);
    linkNote.replaceChildren(...(host !== "" ? [t.exits.linkHost, mono(host)] : []));
    setFieldError(link, bad);
  };
  link.addEventListener("input", () => {
    draft.link = link.value.trim();
    showLink();
  });
  const file = h("span", { class: "hint" });
  const showFile = () => file.replaceChildren(draft.file === "" ? t.exits.fileHint : mono(draft.file));
  const choose = button(
    t.exits.chooseFile,
    () =>
      void backend()
        .PickMihomoFile()
        .then((p) => {
          if (p !== "") {
            draft.file = p;
            showFile();
            changed(choose);
          }
        }),
    { size: "sm" },
  );
  const subPart = h("div", { class: "form-stack" }, field(t.exits.link, link, t.exits.linkHint), linkNote);
  const filePart = h("div", { class: "field" }, h("span", { class: "label" }, t.exits.srcFile), h("div", { class: "row-gap" }, choose, file));
  const hint = h("p", { class: "hint" });
  const src = seg(
    t.exits.stepSource,
    [
      { value: "sub", label: t.exits.srcSub },
      { value: "file", label: t.exits.srcFile },
    ],
    draft.src,
    (v) => {
      draft.src = v as Draft["src"];
      show();
    },
  );
  const show = () => {
    subPart.hidden = draft.src !== "sub";
    filePart.hidden = draft.src !== "file";
    hint.textContent = draft.src === "sub" ? t.exits.readHintSub : t.exits.readHintFile;
  };
  showLink();
  showFile();
  show();
  dialog({
    title: [t.exits.importTitle],
    content: [
      mihomoSteps(1),
      name.el,
      src,
      subPart,
      filePart,
      preview(() => "pvm exit import " + (draft.name || "...") + (draft.src === "sub" ? " --subscription - --list" : " --file " + (draft.file || "...") + " --list"), name.input, src, choose),
      hint,
    ],
    submit: t.exits.readNodes,
    back: typeStep,
    submitState: () => ({ disabled: draft.name === "" || (draft.src === "sub" ? linkHost(draft.link).host === "" : draft.file === "") }),
    validate: () => {
      setFieldError(name.input, checkName(draft.name));
      return !name.input.hasAttribute("aria-invalid");
    },
    onSubmit: async () => {
      const source: MihomoSource = { name: draft.name, file: draft.src === "file" ? draft.file : "", link: draft.src === "sub" ? draft.link : "" };
      try {
        draft.nodes = await backend().ReadMihomoNodes(source);
      } catch (e) {
        return errorText(e);
      }
      if (draft.nodes.length === 0) {
        return t.exits.noNodes;
      }
      if (!draft.nodes.includes(draft.node)) {
        draft.node = "";
      }
      // the next step opens once this one has closed
      window.setTimeout(nodeStep);
      return "";
    },
  });
}

function nodeStep(): void {
  const query = input({ class: "input", type: "search", placeholder: t.exits.searchLabel, "aria-label": t.exits.searchLabel });
  const list = h("div", { class: "nodes", role: "radiogroup", "aria-label": t.exits.nodes });
  const draw = () => {
    const q = query.value.trim().toLowerCase();
    const shown = draft.nodes.filter((n) => q === "" || n.toLowerCase().includes(q));
    list.replaceChildren(
      ...(shown.length === 0
        ? [h("p", { class: "hint nodes-none" }, t.exits.noMatch)]
        : shown.map((n) => {
            const radio = h("input", { type: "radio", name: "wizard-node", value: n, checked: n === draft.node });
            // on input, which reaches the form after this: the button follows
            radio.addEventListener("input", () => {
              draft.node = n;
              list.querySelectorAll(".node").forEach((el) => el.classList.toggle("node--current", el.contains(radio)));
            });
            return h("label", { class: "node" + (n === draft.node ? " node--current" : "") }, radio, h("span", { class: "grow", lang: "en" }, n));
          })),
    );
  };
  query.addEventListener("input", draw);
  draw();
  const from = draft.src === "sub" ? linkHost(draft.link).host : draft.file;
  dialog({
    title: [t.exits.pickTitle],
    content: [
      mihomoSteps(2),
      h("p", { class: "hint" }, t.exits.pickText(from, draft.nodes.length)),
      h("label", { class: "search search--wide" }, icon("search"), query),
      list,
      preview(() => "pvm exit import " + draft.name + (draft.src === "sub" ? " --subscription -" : " --file " + draft.file) + (draft.node ? " --select " + quoted(draft.node) : ""), list),
    ],
    submit: t.exits.addNamed(draft.name),
    back: sourceStep,
    wide: true,
    submitState: () => ({ disabled: draft.node === "" }),
    onSubmit: () =>
      addExit(draft.name, () =>
        draft.src === "sub" ? backend().ImportMihomoSubscription(draft.name, draft.link, draft.node) : backend().ImportMihomoExit(draft.name, draft.file, draft.node),
      ),
  });
}

/* ---- the dialogs of one exit ---- */

function exitUsers(name: string) {
  const vms = (data.vms ?? []).filter((vm) => vm.exit === name);
  const exit = data.exits?.find((e) => e.name === name);
  return {
    vms,
    own: vms.filter((vm) => vm.exit_own),
    // the backend says "domain-suffix example.com"; the page shows the pattern
    patterns: (exit?.rules ?? []).map((r) => r.slice(r.indexOf(" ") + 1)),
  };
}

function usedText(name: string): string {
  const u = exitUsers(name);
  const parts: string[] = [];
  if (u.vms.length > 0) {
    parts.push(t.exits.usedVMs(u.vms.map((vm) => vm.name + (vm.exit_own ? "" : t.exits.followsDefault)).join(t.exits.listSep)));
  }
  if (u.patterns.length > 0) {
    parts.push(t.exits.usedRules(u.patterns.join(t.exits.listSep)));
  }
  return parts.length > 0 ? parts.join(t.exits.usedSep) : t.exits.notUsed;
}

// removeCommands is what RemoveExit runs, as the backend lists it.
function removeCommands(name: string, to: string): string[] {
  const out: string[] = [];
  if (to !== "") {
    if (data.defaultExit === name) {
      out.push("pvm route default --via " + to);
    }
    exitUsers(name).own.forEach((vm) => out.push("pvm route " + vm.name + " --via " + to));
    const was = rules.saved();
    if (was) {
      const want = was.map((r) => (r.action === "proxy" && r.exit === name ? (to === "direct" ? { ...r, action: "direct" as const, exit: "" } : { ...r, exit: to }) : r));
      out.push(...rules.commands(was, want));
    }
  }
  out.push("pvm exit rm " + name);
  return out;
}

function removeDialog(exit: Exit): void {
  const u = exitUsers(exit.name);
  const isDefault = data.defaultExit === exit.name;
  const used = isDefault || u.own.length > 0 || u.patterns.length > 0;
  const to = select(
    [
      ...(data.exits ?? []).filter((e) => e.name !== exit.name).map((e) => ({ value: e.name, label: e.name })),
      { value: "direct", label: t.common.exitName("direct") },
      { value: "noexit", label: t.common.exitName("noexit") },
    ],
    "noexit",
  );
  const restarting = u.own.filter((vm) => vm.state === "ready" || vm.state === "starting").map((vm) => vm.name);
  const cmds = h("div", { class: "cmd-list" });
  const show = () => cmds.replaceChildren(...removeCommands(exit.name, used ? to.value : "").map(command));
  to.addEventListener("change", show);
  show();
  const what =
    exit.kind === "agent" ? t.exits.removeAgent(exit.server.replace(/:\d+$/, "")) : exit.kind === "warp" ? t.exits.removeWarp : exit.subscription ? t.exits.removeSub : t.exits.removeFile;
  const content: Child[] = [h("p", null, what)];
  if (used) {
    content.push(
      u.vms.length + u.patterns.length > 0 && h("p", null, usedText(exit.name)),
      isDefault && h("p", null, t.exits.isDefault),
      field(t.exits.moveTo, to, t.exits.moveHint),
      restarting.length > 0 && callout("warn", "note", t.exits.restarts(restarting.join(t.exits.listSep))),
    );
  } else {
    content.push(h("p", { class: "hint" }, t.exits.noUsers));
  }
  content.push(cmds);
  dialog({
    title: t.exits.removeTitle(mono(exit.name)),
    content,
    submit: t.exits.removeSubmit(exit.name),
    submitIcon: "trash",
    danger: true,
    narrow: true,
    onSubmit: () => void act(["exit:" + exit.name], () => backend().RemoveExit(exit.name, used ? to.value : "", true)),
  });
}

function chainDialog(exit: Exit, nodes: string[]): void {
  const hops = [...exit.chain];
  const kept = exit.subscription?.kept ?? [];
  const list = h("ol", { class: "hop-list" });
  const add = select([], "", { "aria-label": t.exits.nodeToAdd });
  const cmd = h("div", { class: "slot" });
  const draw = (): void => {
    const move = (i: number, j: number) => () => {
      [hops[i], hops[j]] = [hops[j], hops[i]];
      draw();
    };
    list.replaceChildren(
      ...hops.map((n, i) =>
        h(
          "li",
          { class: "hop-row" },
          h("span", { class: "hop-role" }, i === hops.length - 1 ? t.exits.exitRole : t.exits.relay(i + 1)),
          h("span", { class: "grow", lang: "en" }, n, kept.includes(n) && " ", kept.includes(n) && badge(t.exits.gone, "warn")),
          iconButton("arrowUp", t.exits.moveUp(n), move(i, i - 1), { small: true, disabled: i === 0 }),
          iconButton("arrowDown", t.exits.moveDown(n), move(i, i + 1), { small: true, disabled: i === hops.length - 1 }),
          iconButton(
            "cross",
            t.exits.removeHop(n),
            () => {
              hops.splice(i, 1);
              draw();
            },
            { small: true, disabled: hops.length === 1 },
          ),
        ),
      ),
    );
    add.replaceChildren(h("option", { value: "" }, t.exits.addPick), ...nodes.filter((n) => !hops.includes(n)).map((n) => h("option", { value: n }, n)));
    addFirst.disabled = true;
    cmd.replaceChildren(command("pvm exit set " + exit.name + " --chain " + quoted(hops.join(","))));
    changed(list);
  };
  const addFirst = button(
    t.exits.addFirst,
    () => {
      if (add.value !== "") {
        hops.unshift(add.value);
        draw();
      }
    },
    { size: "sm" },
  );
  add.addEventListener("change", () => (addFirst.disabled = add.value === ""));
  draw();
  dialog({
    title: [t.exits.chainTitle(exit.name)],
    content: [h("p", { class: "hint" }, t.exits.chainText), list, h("div", { class: "row-gap" }, add, addFirst), cmd],
    submit: t.exits.saveChain,
    submitState: () => ({ disabled: hops.join("\n") === exit.chain.join("\n") }),
    onSubmit: () => void act(["exit:" + exit.name], () => backend().SetMihomoChain(exit.name, [...hops])).then(() => forget(exit.name)),
  });
}

function inviteDialog(exit: Exit): void {
  const client = input({ class: "input input--mono", placeholder: "laptop" });
  const ssh = input({ class: "input input--mono", placeholder: "root@vps.example.com" });
  dialog({
    title: [t.exits.inviteFor(exit.name)],
    text: [t.exits.inviteHow],
    content: [
      field(t.exits.inviteClient, client, t.exits.inviteClientHint),
      exit.ssh === "" && field(t.exits.inviteSSH, ssh, t.exits.inviteSSHHint),
      exit.ssh !== "" && h("p", { class: "hint" }, t.exits.inviteVia(exit.ssh)),
    ],
    submit: t.exits.inviteMake,
    narrow: true,
    submitState: () => ({ disabled: client.value.trim() === "" || (exit.ssh === "" && ssh.value.trim() === "") }),
    validate: () => {
      setFieldError(client, /^[A-Za-z0-9._-]{1,64}$/.test(client.value.trim()) ? "" : t.exits.inviteClientBad);
      return !client.hasAttribute("aria-invalid");
    },
    onSubmit: () =>
      backend()
        .CreateExitInvite(exit.name, client.value.trim(), exit.ssh === "" ? ssh.value.trim() : "")
        .then(
          (invite) => {
            void refresh();
            showInvite(exit, invite);
            return "";
          },
          (e) => errorText(e),
        ),
  });
}

// showInvite shows an invite made for exit, to copy.
function showInvite(exit: Exit, invite: string): void {
  dialog({
    title: [t.exits.inviteFor(exit.name)],
    content: [h("p", null, t.exits.inviteForText), command(invite), h("p", { class: "hint" }, t.exits.inviteSecret)],
    submit: t.exits.copyInvite,
    narrow: true,
    onSubmit: () => void navigator.clipboard?.writeText(invite),
  });
}

async function exportConfig(exit: Exit): Promise<void> {
  const path = await backend().PickSaveFile(exit.name + "-client.conf");
  if (path !== "") {
    void act(["exit:" + exit.name], () => backend().ExportClientConfig(exit.name, path));
  }
}

function setDefault(name: string): void {
  void act(["exit:" + name, "exit:__default"], () => backend().SetDefaultExit(name));
}

function setOptions(exit: Exit, o: Partial<ExitOptions>): void {
  void act(["exit:" + exit.name], () => backend().SetExitOptions(exit.name, { tz: "", locale: "", ip_mode: "", ip_scope: "", rebind: false, ...o }));
}

/* ---- the page ---- */

// selected is the exit the detail shows; view is the tab of the page.
let selected = "";
// opened is true while a narrow window shows the chosen exit in place of
// the list; a wide one shows both and ignores it
let opened = false;
let view: "exits" | "rules" = "exits";

// Each exit's test shows its output in its own detail.
const outputs = new Map<string, Output>();
function testOut(name: string): Output {
  let out = outputs.get(name);
  if (!out) {
    out = output();
    outputs.set(name, out);
  }
  return out;
}

function test(exit: Exit): void {
  void testOut(exit.name)
    .run(["exit:" + exit.name], "Test exit " + exit.name, () => backend().TestExit(exit.name, exit.kind === "agent"))
    .then(() => exit.kind === "mihomo" && forget(exit.name));
}

// The nodes of each Mihomo exit: null while they are read, or why they
// could not be.
const pools = new Map<string, string[] | string | null>();
// The last test of each Mihomo exit's nodes: null while it is read or
// when it cannot be.
const healths = new Map<string, MihomoHealth | null>();
function forget(name: string): void {
  pools.delete(name);
  healths.delete(name);
  touched();
}
function health(name: string): MihomoHealth | null {
  if (!healths.has(name)) {
    healths.set(name, null);
    backend()
      .MihomoNodeHealth(name)
      .then(
        (h) => healths.set(name, h),
        () => healths.set(name, null),
      )
      .finally(touched);
  }
  return healths.get(name) ?? null;
}

// at shows a time to come, to the minute.
function at(stamp: string): string {
  return new Date(stamp).toLocaleString(language(), { dateStyle: "medium", timeStyle: "short" });
}

// nodeStat shows a node's last test: its latency, or that it could not be
// reached, and the bandwidth when it was measured.
function nodeStat(hh: NodeHealth | undefined): HTMLElement | false {
  if (!hh) {
    return false;
  }
  const lat = hh.reachable
    ? badge(t.exits.latency(hh.latency_ms), hh.latency_ms < 300 ? "ok" : hh.latency_ms < 800 ? "warn" : "danger")
    : badge(t.exits.unreachable, "danger");
  if (hh.error !== "") {
    lat.title = hh.error;
  }
  return h(
    "span",
    { class: "node-stat" },
    lat,
    hh.speed_at !== "" && hh.mbps > 0 && h("span", { class: "hint", "data-tip": at(hh.speed_at) }, t.exits.bandwidth(hh.mbps)),
  );
}
function pool(name: string): string[] | string | null {
  if (!pools.has(name)) {
    pools.set(name, null);
    backend()
      .MihomoNodes(name)
      .then(
        (list) => pools.set(name, list),
        (e) => pools.set(name, errorText(e)),
      )
      .finally(touched);
  }
  return pools.get(name) ?? null;
}

// The node search keeps what was typed across redraws.
let nodeQuery = "";

const kindIcon = { agent: "server", warp: "cloud", mihomo: "route" } as const;

// exitSub is the line under an exit's name; each part stays on one line
// unless it is too long for a line alone.
function exitSub(e: Exit): HTMLElement {
  const place = e.kind === "agent" ? e.anchor || e.server.replace(/:\d+$/, "") : e.kind === "mihomo" ? e.chain.join(" → ") : "";
  const parts = [kindName(e), place, t.exits.vmCount(e.vms.length)].filter(Boolean);
  return h("span", null, ...parts.flatMap((part, i) => [i > 0 && " · ", h("span", { class: "exit-sub-part" }, part)]));
}

function item(name: string, glyph: IconName, title: string, sub: Child, mark: Child = null): HTMLElement {
  const working = busy.has("exit:" + name);
  return h(
    "button",
    {
      type: "button",
      class: "exit-item",
      role: "listitem",
      "aria-current": selected === name ? "true" : undefined,
      "data-key": "exits:pick:" + name,
      onclick: () => {
        selected = name;
        opened = true;
        nodeQuery = "";
        touched();
      },
    },
    h("span", { class: "exit-glyph", "aria-hidden": "true" }, working ? h("span", { class: "spinner spinner--sm" }) : icon(glyph)),
    h(
      "span",
      { class: "exit-words" },
      h("span", { class: "exit-name" }, h("span", { lang: "en" }, title), data.defaultExit === name && badge(t.common.isDefault, "accent"), mark),
      h("span", { class: "exit-sub" }, sub),
    ),
  );
}

// withMenu opens the exit's menu on a right click, unless it is busy.
function withMenu(exit: Exit, el: HTMLElement): HTMLElement {
  el.addEventListener("contextmenu", (ev) => {
    if (busy.has("exit:" + exit.name)) {
      ev.preventDefault();
      return;
    }
    contextMenu(ev, t.common.moreFor(exit.name), exitMenu(exit));
  });
  return el;
}

function pendingItem(name: string): HTMLElement {
  return h(
    "div",
    { class: "exit-item", role: "listitem", "aria-busy": "true" },
    h("span", { class: "exit-glyph", "aria-hidden": "true" }, h("span", { class: "spinner spinner--sm" })),
    h("span", { class: "exit-words" }, h("span", { class: "exit-name", lang: "en" }, name), h("span", { class: "exit-sub" }, t.exits.adding)),
  );
}

const block = (title: string, aside: Child, ...body: Child[]): HTMLElement =>
  h("section", { class: "panel panel--pad" }, h("div", { class: "block-head" }, h("h3", { class: "block-title" }, title), aside), ...body);

const kv = (...rows: [string, Child][]): HTMLElement => h("dl", { class: "kv" }, ...rows.flatMap(([k, v]) => [h("dt", null, k), h("dd", null, v)]));

const tzChoices = ["Asia/Tokyo", "Asia/Shanghai", "Asia/Hong_Kong", "Asia/Singapore", "America/Los_Angeles", "America/New_York", "Europe/London", "Europe/Berlin", "UTC"];
const localeChoices = ["ja_JP.UTF-8", "zh_CN.UTF-8", "zh_HK.UTF-8", "zh_TW.UTF-8", "en_US.UTF-8", "en_SG.UTF-8", "en_GB.UTF-8", "de_DE.UTF-8"];

function tzBlock(exit: Exit): HTMLElement {
  const working = busy.has("exit:" + exit.name);
  const options = (list: string[], now: string, auto: string) => [{ value: "auto", label: auto }, ...[...new Set([...list, ...(now === "" ? [] : [now])])].map((v) => ({ value: v, label: v }))];
  const tz = select(options(tzChoices, exit.tz, exit.tz_auto !== "" ? t.exits.tzAutoIs(exit.tz_auto) : t.exits.tzAutoLater), exit.tz || "auto", {
    "data-key": "exit:tz",
    disabled: working,
    onchange: () => setOptions(exit, { tz: tz.value }),
  });
  const locale = select(options(localeChoices, exit.locale, t.exits.tzAutoIs("en_US.UTF-8")), exit.locale || "auto", {
    "data-key": "exit:locale",
    disabled: working,
    onchange: () => setOptions(exit, { locale: locale.value }),
  });
  return block(
    t.exits.tzTitle,
    h("span", { class: "hint" }, t.exits.tzHead),
    h("div", { class: "form-row" }, field(t.exits.tz, tz), field(t.exits.locale, locale)),
    h("p", { class: "hint" }, t.exits.tzWhen),
  );
}

// flagLabel names a control with the flag it sets.
function flagLabel(f: HTMLElement, label: string, flag: string): HTMLElement {
  f.querySelector("label")?.replaceChildren(label, " ", h("code", { class: "flag" }, flag));
  return f;
}

function driftBlock(exit: Exit): HTMLElement {
  const working = busy.has("exit:" + exit.name);
  const mode = select(
    [
      { value: "static", label: t.exits.driftStatic },
      { value: "dynamic", label: t.exits.driftDynamic },
      { value: "off", label: t.exits.driftOff },
    ],
    exit.ip_mode || "off",
    { "data-key": "exit:ipmode", disabled: working },
  );
  const scope = select(
    (["city", "region", "country", "any"] as const).map((v) => ({ value: v, label: t.exits.scope[v] })),
    exit.ip_scope || "country",
    { "data-key": "exit:ipscope", disabled: working || exit.ip_mode !== "dynamic" },
  );
  mode.addEventListener("change", () => setOptions(exit, { ip_mode: mode.value, ip_scope: mode.value === "dynamic" ? scope.value : "" }));
  scope.addEventListener("change", () => setOptions(exit, { ip_mode: "dynamic", ip_scope: scope.value }));
  return block(
    t.exits.driftTitle,
    button(t.exits.rebind, () => setOptions(exit, { rebind: true, ip_mode: exit.ip_mode, ip_scope: exit.ip_mode === "dynamic" ? exit.ip_scope : "" }), {
      size: "sm",
      icon: "refresh",
      disabled: working || exit.ip_mode === "off",
      key: "exit:rebind",
      title: t.exits.rebindHint,
    }),
    h("p", { class: "hint" }, t.exits.driftText),
    kv([t.exits.baseline, exit.ip_mode === "off" || exit.anchor_ip === "" ? t.exits.noBaseline : h("span", null, mono(exit.anchor_ip), exit.anchor !== "" && " · " + exit.anchor)]),
    h(
      "div",
      { class: "form-row" },
      flagLabel(field(t.exits.mode, mode), t.exits.mode, "--ip-mode"),
      flagLabel(field(t.exits.scopeLabel, scope, ...(exit.ip_mode !== "dynamic" ? [t.exits.scopeOnly] : [])), t.exits.scopeLabel, "--ip-scope"),
    ),
  );
}

function testBlock(exit: Exit): HTMLElement {
  const working = busy.has("exit:" + exit.name);
  const text = exit.kind === "agent" ? t.exits.testAgentText : exit.kind === "warp" ? t.exits.testWarpText : t.exits.testMihomoText;
  const el = block(
    t.exits.testTitle,
    button(exit.kind === "agent" ? t.exits.testSpeed : exit.kind === "mihomo" ? t.exits.testNodes : t.exits.testConn, () => test(exit), { size: "sm", icon: "pulse", disabled: working, key: "exit:test" }),
    h("p", { class: "hint" }, text),
    testOut(exit.name).el,
  );
  el.dataset.block = "test";
  return el;
}

// testFromHead runs the test from the button at the top of the detail and
// brings its section, where the output shows, smoothly into view. That
// waits for the redraw the test starts, which would stop the scroll.
function testFromHead(exit: Exit): void {
  test(exit);
  requestAnimationFrame(() =>
    requestAnimationFrame(() => {
      const column = page.querySelector<HTMLElement>(".exit-detail");
      const section = column?.querySelector<HTMLElement>('[data-block="test"]');
      if (column && section) {
        column.scrollTo({ top: column.scrollTop + section.getBoundingClientRect().top - column.getBoundingClientRect().top - 4, behavior: "smooth" });
      }
    }),
  );
}

function deviceRow(glyph: IconName, title: string, text: Child[], action: HTMLElement): HTMLElement {
  return h("div", { class: "device-row" }, h("span", { class: "device-icon", "aria-hidden": "true" }, icon(glyph)), h("div", { class: "grow" }, h("div", { class: "device-name" }, title), h("p", { class: "hint" }, ...text)), action);
}

function agentDetail(exit: Exit): Child[] {
  const working = busy.has("exit:" + exit.name);
  const p = planned();
  const transport = select(
    [
      { value: "auto", label: t.exits.transportAuto },
      { value: "udp", label: "UDP" },
      { value: "tcp", label: t.exits.transportTcp },
    ],
    exit.transport || "auto",
    {
      class: "select select--sm select--fit",
      "aria-label": t.exits.transport,
      "data-key": "exit:transport",
      disabled: working || !p,
      title: p ? undefined : t.exits.planned,
      onchange: () => p && void act(["exit:" + exit.name], () => p.SetExitTransport(exit.name, transport.value)),
    },
  );
  return [
    block(
      t.exits.connection,
      null,
      kv([t.exits.server, mono(exit.server)], [t.exits.endpoint, mono(exit.endpoint)], [t.exits.transport, h("span", { class: "row-gap" }, transport, !p && h("span", { class: "hint" }, t.exits.planned))]),
    ),
    tzBlock(exit),
    driftBlock(exit),
    testBlock(exit),
    block(
      t.exits.devices,
      null,
      deviceRow("download", t.exits.wgTitle, [t.exits.wgText], button(t.exits.exportMore, () => void exportConfig(exit), { size: "sm", disabled: working, key: "exit:wg" })),
      deviceRow(
        "link",
        t.exits.inviteMake,
        [t.exits.inviteMakeText],
        button(t.exits.createMore, () => inviteDialog(exit), { size: "sm", disabled: working, key: "exit:invite" }),
      ),
    ),
  ];
}

function warpDetail(exit: Exit): Child[] {
  const rows: [string, Child][] = [[t.exits.device, t.exits.deviceText]];
  if (exit.endpoint !== "") {
    rows.push([t.exits.endpoint, mono(exit.endpoint)]);
  }
  return [block(t.exits.account, badge(t.exits.registered, "ok", icon("check", "sm")), kv(...rows)), tzBlock(exit), exit.ip_mode !== "off" && driftBlock(exit), testBlock(exit)];
}

function nodeList(exit: Exit, nodes: string[]): HTMLElement {
  const working = busy.has("exit:" + exit.name);
  const tested = health(exit.name);
  const role = (n: string): string => {
    const i = exit.chain.indexOf(n);
    return i < 0 ? "" : exit.chain.length === 1 ? t.exits.roleCurrent : i === exit.chain.length - 1 ? t.exits.roleExit : t.exits.roleRelay;
  };
  const rows = nodes.map((n) =>
    h(
      "div",
      { class: "node" + (exit.chain.includes(n) ? " node--current" : ""), role: "listitem", "data-node": n.toLowerCase() },
      h("span", { class: "grow" }, h("b", { lang: "en" }, n), role(n) !== "" && " ", role(n) !== "" && badge(role(n), "accent")),
      nodeStat(tested?.nodes[n]),
      !(exit.chain.length === 1 && exit.chain[0] === n) &&
        button(t.exits.useOnly, () => void act(["exit:" + exit.name], () => backend().SetMihomoChain(exit.name, [n])).then(() => forget(exit.name)), {
          size: "sm",
          kind: "ghost",
          label: t.exits.useOnlyLabel(n),
          disabled: working,
          key: "exit:use:" + n,
        }),
    ),
  );
  const none = h("p", { class: "hint nodes-none" }, t.exits.noMatch);
  const filter = () => {
    const q = nodeQuery.trim().toLowerCase();
    let shown = 0;
    rows.forEach((r) => {
      r.hidden = q !== "" && !(r.dataset.node ?? "").includes(q);
      shown += r.hidden ? 0 : 1;
    });
    none.hidden = shown > 0;
  };
  filter();
  const query = input({ class: "input", type: "search", value: nodeQuery, placeholder: t.exits.searchNodes(nodes.length), "aria-label": t.exits.searchLabel, "data-key": "exit:nodeq" });
  query.addEventListener("input", () => {
    nodeQuery = query.value;
    filter();
  });
  return h("div", { class: "form-stack" }, h("label", { class: "search search--wide" }, icon("search"), query), h("div", { class: "nodes", role: "list" }, ...rows, none));
}

function updatesBlock(exit: Exit): HTMLElement | false {
  const sub = exit.subscription;
  if (!sub) {
    return false;
  }
  const working = busy.has("exit:" + exit.name);
  const every = select(
    (["off", "6h", "12h", "24h", "7d"] as const).map((v) => ({ value: v, label: t.exits.every[v] })),
    sub.every || "off",
    { class: "select select--sm select--fit", "aria-label": t.exits.autoUpdate, "data-key": "exit:every", disabled: working },
  );
  every.addEventListener("change", () => void act(["exit:" + exit.name], () => backend().SetMihomoUpdateEvery(exit.name, every.value)));
  let result: Child;
  if (sub.error !== "") {
    result = h("span", { class: "err-text", lang: "en" }, sub.error);
  } else if (sub.added.length + sub.removed.length > 0) {
    result = h("span", { class: "delta" }, ...sub.added.map((n) => badge("+" + n, "ok")), ...sub.removed.map((n) => badge("−" + n, "danger")));
  } else {
    result = h("span", { class: "hint" }, t.exits.noChanges);
  }
  return block(
    t.exits.updates,
    button(working ? t.exits.updating : t.exits.updateNow, () => void act(["exit:" + exit.name], () => backend().UpdateMihomoExit(exit.name)).then(() => forget(exit.name)), {
      size: "sm",
      icon: "refresh",
      disabled: working,
      key: "exit:update",
    }),
    kv(
      [t.exits.lastUpdate, sub.updated_at === "" ? t.exits.neverUpdated : h("span", null, when(sub.updated_at), sub.error === "" ? t.exits.lastOk : t.exits.lastFailed)],
      [t.exits.lastResult, result],
      [t.exits.autoUpdate, every],
      [t.exits.nextUpdate, sub.next_update === "" ? t.exits.byHandOnly : h("span", null, at(sub.next_update), h("span", { class: "hint" }, t.exits.nextUpdateHint))],
    ),
    h("p", { class: "hint" }, t.exits.updatesHint),
  );
}

function mihomoDetail(exit: Exit): Child[] {
  const working = busy.has("exit:" + exit.name);
  const sub = exit.subscription;
  const kept = sub?.kept ?? [];
  const nodes = pool(exit.name);
  return [
    kept.length > 0 &&
      callout(
        "warn",
        "alert",
        h("strong", null, t.exits.keptTitle(kept.join(t.exits.listSep))),
        h("p", null, t.exits.keptText),
        button(
          t.exits.chooseOther,
          () => {
            const q = document.querySelector<HTMLInputElement>("[data-key='exit:nodeq']");
            q?.scrollIntoView({ block: "center" });
            q?.focus();
          },
          { size: "sm", kind: "primary" },
        ),
      ),
    (sub || exit.file !== "") &&
      block(
        t.exits.source,
        null,
        kv(sub ? [t.exits.subscription, h("span", { class: "row-gap" }, mono(sub.host), h("span", { class: "hint" }, t.exits.hostOnly))] : [t.exits.file, mono(exit.file)]),
      ),
    block(
      t.exits.nodesTitle,
      button(t.exits.editChain, () => Array.isArray(nodes) && chainDialog(exit, nodes), {
        size: "sm",
        icon: "edit",
        disabled: working || !Array.isArray(nodes) || nodes.length === 0,
        key: "exit:chain",
      }),
      h(
        "div",
        { class: "chain", "aria-label": t.exits.chainLabel },
        ...exit.chain.flatMap((n, i) => [
          i > 0 && h("span", { class: "chain-arrow", "aria-hidden": "true" }, "→"),
          h("span", { class: "hop" + (kept.includes(n) ? " hop--gone" : ""), lang: "en" }, kept.includes(n) && icon("warning", "sm"), n),
        ]),
      ),
      h("p", { class: "hint" }, exit.chain.length > 1 ? t.exits.chainMany(exit.chain[0], exit.chain[exit.chain.length - 1]) : t.exits.chainOne),
      testedLine(exit),
      nodes === null ? loading() : typeof nodes === "string" ? banner(t.exits.nodesError, nodes) : nodeList(exit, nodes),
    ),
    updatesBlock(exit),
    tzBlock(exit),
    exit.ip_mode !== "off" && driftBlock(exit),
    testBlock(exit),
  ];
}

// testedLine says when the nodes were last tested, and how the chain as
// a whole did.
function testedLine(exit: Exit): HTMLElement {
  const tested = health(exit.name);
  if (!tested || tested.tested_at === "") {
    return h("p", { class: "hint" }, t.exits.notTested);
  }
  return h(
    "p",
    { class: "hint row-gap" },
    h("span", null, t.exits.testedAt, when(tested.tested_at), t.exits.recheck),
    tested.chain && h("span", null, t.exits.wholeChain),
    tested.chain && nodeStat(tested.chain),
  );
}

// editChain opens the chain editor once the exit's nodes are read.
function editChain(exit: Exit): void {
  const nodes = pools.get(exit.name);
  if (Array.isArray(nodes)) {
    chainDialog(exit, nodes);
    return;
  }
  backend()
    .MihomoNodes(exit.name)
    .then(
      (list) => {
        pools.set(exit.name, list);
        chainDialog(exit, list);
      },
      (e) => toast(t.exits.nodesError, errorText(e)),
    );
}

// exitMenu is what the More button and a right click on the exit offer.
function exitMenu(exit: Exit): MenuItem[] {
  return [
    { label: t.exits.test, icon: "pulse", action: () => test(exit) },
    exit.kind === "agent" && { label: t.exits.exportWg, icon: "download", action: () => void exportConfig(exit) },
    exit.kind === "agent" && { label: t.exits.makeInvite, icon: "link", action: () => inviteDialog(exit) },
    exit.kind === "mihomo" && { label: t.exits.editChain, icon: "edit", action: () => editChain(exit) },
    { label: t.exits.removeMore(exit.name), icon: "trash", action: () => removeDialog(exit), danger: true, divided: true },
  ].filter(Boolean) as MenuItem[];
}

function detail(exit: Exit): Child[] {
  const working = busy.has("exit:" + exit.name);
  return [
    h(
      "div",
      { class: "detail-head" },
      h("h2", { class: "detail-title", lang: "en" }, exit.name),
      tag(kindName(exit)),
      exit.default && badge(t.common.isDefault, "accent"),
      h("span", { class: "grow" }),
      !exit.default && button(t.exits.setDefault, () => setDefault(exit.name), { size: "sm", disabled: working, key: "exit:default" }),
      button(t.exits.test, () => testFromHead(exit), { size: "sm", icon: "pulse", disabled: working, key: "exit:test-head" }),
    ),
    h("p", { class: "hint detail-used" }, usedText(exit.name)),
    ...(exit.kind === "agent" ? agentDetail(exit) : exit.kind === "warp" ? warpDetail(exit) : mihomoDetail(exit)),
  ];
}

// The routes that name no exit, listed after the exits.
const builtins = ["direct", "noexit"] as const;
type Builtin = (typeof builtins)[number];
const isBuiltin = (name: string): name is Builtin => (builtins as readonly string[]).includes(name);

function builtinDetail(name: Builtin): Child[] {
  const isDefault = data.defaultExit === name;
  return [
    h(
      "div",
      { class: "detail-head" },
      h("h2", { class: "detail-title" }, t.common.exitName(name)),
      tag(t.exits.builtin),
      isDefault && badge(t.common.isDefault, "accent"),
      h("span", { class: "grow" }),
      !isDefault && button(t.exits.builtinDefault, () => setDefault(name), { size: "sm", disabled: busy.has("exit:" + name), key: "exit:" + name + ":default" }),
    ),
    h("section", { class: "panel panel--pad" }, h("p", null, name === "direct" ? t.exits.directText : t.exits.noexitText), h("p", { class: "hint" }, usedText(name))),
  ];
}

const page = h("div", { class: "page page--wide" });

// The divider between the list and the detail sets the list's width: by a
// drag, by the arrow keys, or back to the default by a double click. The
// window remembers it; style.css keeps the detail at least 360px wide.
const listDefault = 260;
const listMin = 200;
const detailMin = 360;
let listWidth = Number(prefs.load("exit-list-width")) || listDefault;
page.style.setProperty("--exit-list-w", listWidth + "px");

function setListWidth(width: number, keep: boolean): void {
  const split = page.querySelector<HTMLElement>(".split");
  const most = split ? split.clientWidth - detailMin - 32 : width;
  listWidth = Math.round(Math.max(listMin, Math.min(most, width)));
  page.style.setProperty("--exit-list-w", listWidth + "px");
  page.querySelector(".split-divider")?.setAttribute("aria-valuenow", String(listWidth));
  if (keep) {
    prefs.save("exit-list-width", listWidth === listDefault ? null : String(listWidth));
  }
}

function divider(): HTMLElement {
  return h("div", {
    class: "split-divider",
    role: "separator",
    tabindex: 0,
    "aria-orientation": "vertical",
    "aria-label": t.exits.resizeList,
    "aria-valuenow": listWidth,
    "aria-valuemin": listMin,
    "data-tip": t.exits.resizeList,
    // a redraw may replace the divider in the middle of a drag, so the
    // drag listens on the document
    onpointerdown: (e: Event) => {
      const down = e as PointerEvent;
      if (down.button !== 0) {
        return;
      }
      down.preventDefault();
      const left = (down.currentTarget as HTMLElement).parentElement!.getBoundingClientRect().left;
      document.body.classList.add("col-resizing");
      const move = (m: PointerEvent) => setListWidth(m.clientX - left - 16, false);
      const up = () => {
        document.removeEventListener("pointermove", move);
        document.body.classList.remove("col-resizing");
        setListWidth(listWidth, true);
      };
      document.addEventListener("pointermove", move);
      document.addEventListener("pointerup", up, { once: true });
    },
    onkeydown: (e: Event) => {
      const k = e as KeyboardEvent;
      const to = { ArrowLeft: listWidth - 16, ArrowRight: listWidth + 16, Home: listMin, End: Infinity }[k.key];
      if (to !== undefined) {
        k.preventDefault();
        setListWidth(to, true);
      }
    },
    ondblclick: () => setListWidth(listDefault, true),
  });
}

export function enter(): void {
  rules.enter();
  pools.clear();
}

export function render(): HTMLElement {
  const all = data.exits;
  const def = data.defaultExit;
  const error = data.errors.exits ?? "";
  const known = (name: string) => isBuiltin(name) || (all ?? []).some((e) => e.name === name);
  const defaultGone = all !== null && def !== null && !known(def);
  if (all && !known(selected) && !adding.has(selected)) {
    selected = def !== null && known(def) ? def : (all[0]?.name ?? "direct");
  }
  const defaultPick = select(
    [
      ...(all ?? []).map((e) => ({ value: e.name, label: e.name + " · " + kindName(e) })),
      { value: "direct", label: t.common.exitName("direct") },
      { value: "noexit", label: t.common.exitName("noexit") },
      ...(defaultGone && def ? [{ value: def, label: def }] : []),
    ],
    def ?? "direct",
    {
      id: "exits-default",
      "data-key": "exits:default",
      disabled: busy.has("exit:__default"),
      onchange: () => setDefault(defaultPick.value),
    },
  );
  const following = (data.vms ?? []).filter((vm) => !vm.exit_own).map((vm) => vm.name);
  const tabButton = (id: "exits" | "rules", label: string) =>
    h(
      "button",
      {
        type: "button",
        "aria-pressed": String(view === id),
        "data-key": "exits:view:" + id,
        onclick: () => {
          view = id;
          touched();
        },
      },
      label,
    );
  let body: Child[];
  if (!all) {
    body = [error !== "" ? banner(t.exits.readError, error) : loading()];
  } else if (view === "rules") {
    body = [rules.render()];
  } else {
    const chosen = all.find((e) => e.name === selected);
    let shown: Child[];
    if (chosen) {
      shown = detail(chosen);
    } else if (isBuiltin(selected)) {
      shown = builtinDetail(selected);
    } else {
      shown = [h("p", { class: "hint" }, adding.has(selected) ? t.exits.adding : t.exits.pick)];
    }
    body = [
      h(
        "div",
        { class: "split" },
        h(
          "div",
          { class: "exit-list", role: "list", "data-scroll": "list" },
          all.length === 0 && adding.size === 0 && h("p", { class: "hint exit-empty" }, t.exits.emptyHint),
          ...all.map((e) =>
            withMenu(e, item(
              e.name,
              kindIcon[e.kind],
              e.name,
              exitSub(e),
              (e.subscription?.kept.length ?? 0) > 0 && h("span", { class: "exit-warn", role: "img", "aria-label": t.exits.keptMark, "data-tip": t.exits.keptMark }, icon("warning", "sm")),
            )),
          ),
          ...[...adding].filter((name) => !known(name)).map(pendingItem),
          h("div", { class: "exit-group" }, t.exits.builtin),
          item("direct", "globe", t.common.exitName("direct"), t.exits.directSub),
          item("noexit", "lock", t.common.exitName("noexit"), t.exits.noexitSub),
        ),
        divider(),
        h(
          "div",
          { class: "exit-detail", "data-scroll": "detail:" + selected },
          ...shown,
        ),
      ),
    ];
  }
  // a redraw keeps where each column was scrolled to
  const scrolled = new Map([...page.querySelectorAll<HTMLElement>("[data-scroll]")].map((el) => [el.dataset.scroll!, el.scrollTop]));
  page.replaceChildren(
    h(
      "header",
      { class: "page-head" },
      h("div", null, h("h1", { class: "page-title" }, t.exits.title), h("p", { class: "page-sub" }, t.exits.text)),
      h("div", { class: "page-actions" }, button(t.exits.add, addWizard, { kind: "primary", icon: "plus", key: "exits:add" })),
    ),
    h(
      "div",
      { class: view === "exits" && all ? "page-body page-body--split" : "page-body", "data-open": view === "exits" && opened ? "true" : undefined },
      error !== "" && all && banner(t.exits.readError, error),
      defaultGone && callout("warn", "alert", ...t.exits.defaultGone(def ?? "", mono("pvm route default --via <exit>"))),
      all &&
        h(
          "div",
          { class: "panel panel--pad default-bar" },
          h("label", { class: "default-label", for: "exits-default" }, t.exits.defaultLabel),
          defaultPick,
          h("span", { class: "hint" }, t.exits.defaultText, following.length > 0 && t.common.gap + t.exits.defaultNow(following)),
        ),
      all &&
        h(
          "div",
          { class: "exits-tabs" },
          h("div", { class: "seg", role: "group", "aria-label": t.exits.pageTabs }, tabButton("exits", t.exits.tabExits(all.length)), tabButton("rules", t.exits.tabRules(rules.count()))),
          // only a narrow window shows it: there the detail takes the list's place
          view === "exits" &&
            h(
              "button",
              {
                type: "button",
                class: "back exit-back",
                "data-key": "exits:back",
                onclick: () => {
                  opened = false;
                  touched();
                },
              },
              icon("arrowLeft"),
              t.nav.exits,
            ),
        ),
      ...body,
    ),
  );
  for (const el of page.querySelectorAll<HTMLElement>("[data-scroll]")) {
    el.scrollTop = scrolled.get(el.dataset.scroll!) ?? 0;
  }
  return page;
}

// A small DOM builder and the parts every screen shares. Text from VMs
// and the API only ever becomes text nodes and attribute values; nothing
// here parses HTML.

import { copyText } from "./api";
import { language, t } from "./i18n";
import { icon, type IconName } from "./icons";

export type Child = Node | string | null | undefined | false;

type Value = string | number | boolean | undefined | ((event: Event) => void);

export function h<K extends keyof HTMLElementTagNameMap>(
  tag: K,
  props?: Record<string, Value> | null,
  ...children: Child[]
): HTMLElementTagNameMap[K] {
  const el = document.createElement(tag);
  for (const [name, value] of Object.entries(props ?? {})) {
    if (typeof value === "function") {
      el.addEventListener(name.replace(/^on/, ""), value);
    } else if (typeof value === "boolean") {
      el.toggleAttribute(name, value);
    } else if (value !== undefined) {
      el.setAttribute(name, String(value));
    }
  }
  el.append(...children.filter((c): c is Node | string => c !== null && c !== undefined && c !== false));
  return el;
}

const classes = (...names: (string | false | undefined)[]): string => names.filter(Boolean).join(" ");

// mono shows a name or a command as pvm writes it, in every language.
export const mono = (text: string): HTMLElement => h("span", { class: "mono", lang: "en" }, text);

// The words are part of what a piece of the page shows.
const signed = (shows: unknown): string => JSON.stringify([language(), shows]);

// place makes el hold these children, in this order. A node that stays is
// not taken out and put back: that would lose where it and the boxes in
// it are scrolled to, and its focus.
export function place(el: HTMLElement, children: Child[]): void {
  const nodes = children.filter((c): c is Node | string => c !== null && c !== undefined && c !== false).map((c) => (typeof c === "string" ? document.createTextNode(c) : c));
  const stay = new Set(nodes);
  for (const child of [...el.childNodes]) {
    if (!stay.has(child)) {
      child.remove();
    }
  }
  nodes.forEach((node, i) => {
    if (el.childNodes[i] !== node) {
      el.insertBefore(node, el.childNodes[i] ?? null);
    }
  });
}

// redraw fills el again only when what it shows has changed, so a control
// that did not change keeps its focus and the pointer over it. A node the
// new filling has too stays where it is.
export function redraw(el: HTMLElement, shows: unknown, build: () => Child[]): void {
  const signature = signed(shows);
  if (el.dataset.shows === signature) {
    return;
  }
  el.dataset.shows = signature;
  place(el, build());
}

// part is redraw for a box that may have nothing to show: it is hidden
// then, so that it takes no room between its neighbours.
export function part(el: HTMLElement, shows: unknown, build: () => Child[]): void {
  redraw(el, shows, build);
  el.hidden = el.childNodes.length === 0;
}

// keyed makes list show one row per item, in order. A row whose item did
// not change stays as it is; a changed one is built again in its place,
// and only a row for a new key is marked to rise in.
export function keyed<T>(list: HTMLElement, items: T[], key: (item: T) => string, shows: (item: T) => unknown, build: (item: T) => HTMLElement): void {
  const old = new Map<string, HTMLElement>();
  for (const row of list.children) {
    if (row instanceof HTMLElement && row.dataset.row !== undefined) {
      old.set(row.dataset.row, row);
    }
  }
  const rows = items.map((item, index) => {
    const name = key(item);
    const signature = signed(shows(item));
    const had = old.get(name);
    old.delete(name);
    if (had && had.dataset.shows === signature) {
      return had;
    }
    const row = build(item);
    row.dataset.row = name;
    row.dataset.shows = signature;
    if (!had) {
      row.dataset.enter = "true";
      row.style.setProperty("--i", String(index));
    }
    had?.replaceWith(row);
    return row;
  });
  old.forEach((row) => row.remove());
  rows.forEach((row, index) => {
    if (list.children[index] !== row) {
      list.insertBefore(row, list.children[index] ?? null);
    }
  });
}

// stagger makes the rows of a list rise in one after another, as when its
// screen opens.
export function stagger(list: HTMLElement): void {
  [...list.children].forEach((row, index) => {
    if (row instanceof HTMLElement) {
      row.dataset.enter = "true";
      row.style.setProperty("--i", String(index));
    }
  });
}

export interface ButtonOptions {
  // ghost-danger is red text without a border, for a delete in a row
  kind?: "primary" | "danger" | "ghost" | "danger-text" | "ghost-danger";
  size?: "sm" | "lg";
  icon?: IconName;
  disabled?: boolean;
  // label is the accessible name where the text alone does not say what
  // the button acts on.
  label?: string;
  // key names the button across redraws, so the focus can return to it.
  key?: string;
  // title says on hover why a disabled button is off.
  title?: string;
}

export function button(label: string, onclick: () => void, opts: ButtonOptions = {}): HTMLButtonElement {
  return h(
    "button",
    {
      type: "button",
      class: classes("btn", opts.kind && (opts.kind === "ghost-danger" ? "btn--ghost btn--danger-text" : "btn--" + opts.kind), opts.size && "btn--" + opts.size),
      disabled: opts.disabled ?? false,
      "aria-label": opts.label,
      "data-key": opts.key,
      title: opts.title || undefined,
      onclick: () => onclick(),
    },
    opts.icon && icon(opts.icon, opts.size === "sm" ? "sm" : "md"),
    label,
  );
}

export interface IconButtonOptions {
  // tip is the short name shown on hover; label says it in full.
  tip?: string;
  disabled?: boolean;
  small?: boolean;
  key?: string;
}

// iconButton is a button that shows only an icon. A disabled one keeps the
// focus and its tooltip, which can say why, so it is marked aria-disabled
// and ignores the click.
export function iconButton(name: IconName, label: string, onclick: () => void, opts: IconButtonOptions = {}): HTMLButtonElement {
  const el = h(
    "button",
    {
      type: "button",
      class: classes("icon-btn", opts.small && "icon-btn--sm"),
      "aria-label": label,
      "aria-disabled": opts.disabled ? "true" : undefined,
      "data-tip": opts.tip ?? label,
      "data-key": opts.key,
      onclick: () => {
        if (el.getAttribute("aria-disabled") !== "true") {
          onclick();
        }
      },
    },
    icon(name, opts.small ? "sm" : "md"),
  );
  return el;
}

// wanted is the key of the control that should have the focus but is
// disabled or gone for now, as while its action runs. It holds until the
// user does something else: the focus goes elsewhere, the pointer is
// pressed anywhere but on that control, the wheel turns, a key is pressed
// while nothing has the focus, or another screen opens
// (clearFocusWanted). The focus does not follow a control the user has
// left: a key meant to scroll the page would press it again. A press on a
// blank part of the page, the wheel and such a key move no focus, so
// focusin alone would miss them.
let wanted: string | undefined;
document.addEventListener("focusin", () => (wanted = undefined));
document.addEventListener("wheel", () => (wanted = undefined), { capture: true, passive: true });
document.addEventListener(
  "pointerdown",
  (e) => {
    if (wanted !== undefined && !(e.target instanceof Element && e.target.closest<HTMLElement>("[data-key]")?.dataset.key === wanted)) {
      wanted = undefined;
    }
  },
  true,
);
document.addEventListener(
  "keydown",
  (e) => {
    // a key held down still belongs to the press that started the action
    if (wanted !== undefined && document.activeElement === document.body && !e.repeat && !["Shift", "Control", "Alt", "Meta"].includes(e.key)) {
      wanted = undefined;
    }
  },
  true,
);

// clearFocusWanted forgets the control the focus was to return to, as
// when its screen is left.
export function clearFocusWanted(): void {
  wanted = undefined;
}

// focusKey moves the focus to the control with that key, now or once
// refocus finds it enabled again.
export function focusKey(key: string | undefined): void {
  if (key === undefined) {
    return;
  }
  const el = [...document.querySelectorAll<HTMLElement>("[data-key]")].find((c) => c.dataset.key === key);
  if (el && !el.matches(":disabled")) {
    // a redraw must not scroll: a button that comes back after a task
    // would pull its box to it while the user reads elsewhere
    el.focus({ preventScroll: true });
  } else {
    wanted = key;
  }
}

// refocus runs after a redraw. It never takes the focus from where the
// user has moved it meanwhile.
export function refocus(): void {
  if (document.activeElement === document.body) {
    focusKey(wanted);
  }
}

// fold is a part that opens on request. key keeps it open or shut across
// redraws, for as long as the window is open.
const opened = new Set<string>();
export function fold(key: string, title: string, hint: string, body: Child[], opts: { flat?: boolean } = {}): HTMLDetailsElement {
  const el = h(
    "details",
    { class: classes("fold", opts.flat && "fold--flat"), "data-key": key },
    h("summary", null, icon("chevronRight", "sm"), h("span", null, title), hint !== "" && h("span", { class: "hint" }, hint)),
    h("div", { class: "fold-body" }, ...body),
  );
  el.open = opened.has(key);
  el.addEventListener("toggle", () => (el.open ? opened.add(key) : opened.delete(key)));
  return el;
}

// since shows how long ago start (ms since the epoch) was, in the words of
// say, and keeps them current while it is on the page. A screen left and
// shown again keeps its elements, so the clock goes by what is on the
// page, not by what was made.
const clocks = new WeakMap<HTMLElement, { start: number; say: (s: number) => string }>();
let ticking = 0;
export function since(start: number, say: (s: number) => string): HTMLElement {
  const el = h("span", { class: "since" }, say(Math.max(0, (Date.now() - start) / 1000)));
  clocks.set(el, { start, say });
  ticking ||= window.setInterval(tickClocks, 20_000);
  return el;
}

// tickClocks brings every since on the page up to now.
export function tickClocks(): void {
  for (const el of document.querySelectorAll<HTMLElement>(".since")) {
    const c = clocks.get(el);
    if (c) {
      el.textContent = c.say(Math.max(0, (Date.now() - c.start) / 1000));
    }
  }
}

export const dot = (pulse = false): HTMLElement => h("span", { class: classes("dot", pulse && "dot--pulse"), "aria-hidden": "true" });

export function badge(text: string, kind: "" | "ok" | "info" | "warn" | "danger" | "accent" | "outline" = "", lead?: Child): HTMLElement {
  return h("span", { class: classes("badge", kind !== "" && "badge--" + kind) }, lead, text);
}

export const tag = (text: string, warn = false): HTMLElement => h("span", { class: classes("tag", warn && "tag--warn") }, text);

const calloutIcon: Record<string, IconName> = { warn: "warning", danger: "alert", info: "info" };

// callout is a block of advice: amber for a warning, red for what went
// wrong, grey for a note.
export function callout(kind: "warn" | "danger" | "info", role: "alert" | "note", ...content: Child[]): HTMLElement {
  return h("div", { class: classes("callout", kind !== "warn" && "callout--" + kind), role }, icon(calloutIcon[kind]), h("div", null, ...content));
}

// banner reports a list that could not be read; detail is the backend's
// own words.
export function banner(what: string, detail: string): HTMLElement {
  return h("div", { class: "banner", role: "alert" }, icon("alert"), h("span", null, what, h("span", { lang: "en" }, detail)));
}

export const spinner = (small = false): HTMLElement => h("span", { class: classes("spinner", small && "spinner--sm"), "aria-hidden": "true" });

export const loading = (): HTMLElement => h("p", { class: "loading", role: "status" }, spinner(true), t.common.loading);

export function empty(art: IconName, title: string, text: string, ...actions: Child[]): HTMLElement {
  return h(
    "div",
    { class: "empty" },
    h("div", { class: "empty-art", "aria-hidden": "true" }, icon(art, "xl")),
    h("h2", { class: "empty-title" }, title),
    h("p", { class: "empty-text" }, text),
    ...actions,
  );
}

// One tooltip for the whole page, placed next to whatever carries
// data-tip. It hangs under the body, so no scrolling box cuts it off.
const tip = h("div", { class: "tip", "aria-hidden": "true" });
let tipFor: HTMLElement | null = null;
let tipTimer = 0;
const tipDelay = 350;
// The text of the tooltip a click sent away. It stays away while the
// pointer is on that control, also when a redraw has replaced the control.
let tipQuiet: string | null = null;

function hideTip(forget = true): void {
  window.clearTimeout(tipTimer);
  tip.removeAttribute("data-show");
  if (forget) {
    tipFor = null;
  }
}

function showTip(el: HTMLElement): void {
  // the names of the rail show only while it is too narrow for them
  const rail = el.hasAttribute("data-tip-rail") ? el.closest<HTMLElement>(".nav") : null;
  const text = rail && rail.offsetWidth > 100 ? "" : (el.dataset.tip ?? "");
  if (text === "" || !el.isConnected) {
    return;
  }
  tip.textContent = text;
  // a modal dialog covers everything outside it
  (el.closest("dialog") ?? document.body).append(tip);
  const box = el.getBoundingClientRect();
  let left = box.left + (box.width - tip.offsetWidth) / 2;
  let top = box.bottom + 6;
  if (rail) {
    left = box.right + 10;
    top = box.top + (box.height - tip.offsetHeight) / 2;
  } else if (top + tip.offsetHeight > window.innerHeight - 4) {
    top = box.top - tip.offsetHeight - 6;
  }
  left = Math.max(4, Math.min(left, window.innerWidth - tip.offsetWidth - 4));
  tip.style.transform = "translate(" + Math.round(left) + "px, " + Math.round(top) + "px)";
  tip.dataset.show = "true";
}

const tipTarget = (e: Event): HTMLElement | null => (e.target instanceof Element ? e.target.closest<HTMLElement>("[data-tip]") : null);

document.addEventListener("pointerover", (e) => {
  const el = tipTarget(e);
  if (el === tipFor) {
    return;
  }
  hideTip();
  if (el && el.dataset.tip === tipQuiet) {
    tipFor = el;
    return;
  }
  tipQuiet = null;
  if (el) {
    tipFor = el;
    tipTimer = window.setTimeout(() => showTip(el), tipDelay);
  }
});
document.addEventListener("focusin", (e) => {
  const el = tipTarget(e);
  if (el && el.matches(":focus-visible")) {
    hideTip();
    tipFor = el;
    showTip(el);
  }
});
document.addEventListener("focusout", () => hideTip());
document.addEventListener(
  "pointerdown",
  (e) => {
    tipQuiet = tipTarget(e)?.dataset.tip ?? null;
    hideTip(false);
  },
  true,
);
document.addEventListener("keydown", (e) => e.key === "Escape" && hideTip(false));
document.addEventListener("scroll", () => hideTip(false), true);
document.documentElement.addEventListener("pointerleave", () => hideTip());
window.addEventListener("blur", () => hideTip());

// dropTip takes the tooltip away when a redraw removed what it was for.
export function dropTip(): void {
  if (tipFor && !tipFor.isConnected) {
    hideTip();
  }
}

// held counts open menus: while one is open the list under it is not
// re-rendered. onRelease runs when the last one closes.
export const held = { count: 0, onRelease: () => {} };

export interface MenuItem {
  label: string;
  action: () => void;
  icon?: IconName;
  disabled?: boolean;
  danger?: boolean;
  // divided draws a line above the item.
  divided?: boolean;
  // strong is the item a click on the thing itself does.
  strong?: boolean;
}

// showMenu opens a menu of items placed by place, which gets the menu
// once it is on the page. within is the element whose moving closes the
// menu, and a press on it does not when it is the trigger; back returns
// the focus once it closes by Escape or a choice.
function showMenu(
  name: string,
  items: MenuItem[],
  place: (list: HTMLElement) => void,
  within: Element,
  trigger: boolean,
  back: () => void,
  closed: () => void,
): () => void {
  let list: HTMLElement | null = null;
  const outside = (e: Event) => {
    if (list && e.target instanceof Node && !list.contains(e.target) && !(trigger && within.contains(e.target))) {
      close();
    }
  };
  // The menu does not follow its row, so it closes when the row moves:
  // not when something else scrolls, as a task's output does by itself.
  const scrolled = (e: Event) => {
    if (e.target instanceof Node && e.target.contains(within)) {
      close();
    }
  };
  function close(): void {
    if (!list) {
      return;
    }
    list.remove();
    list = null;
    document.removeEventListener("pointerdown", outside, true);
    window.removeEventListener("resize", close);
    window.removeEventListener("blur", close);
    document.removeEventListener("scroll", scrolled, true);
    closed();
    if (--held.count === 0) {
      held.onRelease();
    }
  }
  const entries = items.map((item) =>
    h(
      "button",
      {
        type: "button",
        role: "menuitem",
        class: classes("menu-item", item.danger && "menu-item--danger", item.strong && "menu-item--strong"),
        disabled: item.disabled ?? false,
        onclick: () => {
          close();
          // a dialog the action opens returns the focus here
          back();
          item.action();
        },
      },
      item.icon && icon(item.icon),
      item.label,
    ),
  );
  list = h(
    "div",
    {
      class: "menu",
      role: "menu",
      "aria-label": name,
      onkeydown: (e) => {
        const pressed = (e as KeyboardEvent).key;
        const enabled = entries.filter((b) => !b.disabled);
        const at = enabled.indexOf(document.activeElement as HTMLButtonElement);
        if (pressed === "Escape") {
          close();
          back();
        } else if (pressed === "ArrowDown" || pressed === "ArrowUp") {
          e.preventDefault();
          const step = pressed === "ArrowDown" ? 1 : -1;
          enabled[(at + step + enabled.length) % enabled.length]?.focus();
        } else if (pressed === "Home" || pressed === "End") {
          e.preventDefault();
          enabled[pressed === "Home" ? 0 : enabled.length - 1]?.focus();
        } else if (pressed === "Tab") {
          close();
        }
      },
      oncontextmenu: (e) => e.preventDefault(),
    },
    ...items.flatMap((item, i) => [item.divided && h("div", { class: "menu-sep", role: "separator" }), entries[i]]),
  );
  document.body.append(list);
  place(list);
  held.count++;
  document.addEventListener("pointerdown", outside, true);
  window.addEventListener("resize", close);
  window.addEventListener("blur", close);
  // scroll events do not bubble
  document.addEventListener("scroll", scrolled, true);
  entries.find((b) => !b.disabled)?.focus();
  return close;
}

function attachMenu(trigger: HTMLButtonElement, name: string, items: MenuItem[], key: string | undefined): void {
  let close: (() => void) | null = null;
  // Closing lets a held redraw run, which may replace the trigger: the
  // focus goes to the control that has its key now.
  const backToTrigger = () => (key === undefined ? trigger.focus() : focusKey(key));
  function open(): void {
    close = showMenu(
      name,
      items,
      (list) => {
        const box = trigger.getBoundingClientRect();
        const below = box.bottom + list.offsetHeight + 8 <= window.innerHeight;
        list.classList.toggle("menu--up", !below);
        list.style.top = (below ? box.bottom + 4 : Math.max(8, box.top - list.offsetHeight - 4)) + "px";
        list.style.left = Math.max(8, box.right - list.offsetWidth) + "px";
      },
      trigger,
      true,
      backToTrigger,
      () => {
        close = null;
        trigger.setAttribute("aria-expanded", "false");
      },
    );
    trigger.setAttribute("aria-expanded", "true");
  }

  trigger.setAttribute("aria-haspopup", "menu");
  trigger.setAttribute("aria-expanded", "false");
  trigger.addEventListener("click", () => {
    if (close) {
      close();
    } else if (trigger.getAttribute("aria-disabled") !== "true") {
      open();
    }
  });
}

// contextMenu opens items where the pointer was, for a right click on a
// row or a tile; the focus goes back to what was focused before.
export function contextMenu(e: MouseEvent, name: string, items: MenuItem[]): void {
  e.preventDefault();
  const before = document.activeElement instanceof HTMLElement ? document.activeElement : null;
  const key = before?.dataset.key;
  const within = e.currentTarget instanceof Element ? e.currentTarget : document.body;
  // the keyboard's menu key opens it at the element
  const box = within.getBoundingClientRect();
  const x = e.clientX === 0 && e.clientY === 0 ? box.left + 16 : e.clientX;
  const y = e.clientX === 0 && e.clientY === 0 ? box.top + 16 : e.clientY;
  showMenu(
    name,
    items,
    (list) => {
      const right = x + list.offsetWidth + 8 <= window.innerWidth;
      const below = y + list.offsetHeight + 8 <= window.innerHeight;
      list.style.left = Math.max(8, right ? x : x - list.offsetWidth) + "px";
      list.style.top = Math.max(8, below ? y : y - list.offsetHeight) + "px";
    },
    within,
    false,
    () => (key !== undefined ? focusKey(key) : before?.focus()),
    () => {},
  );
}

// menuButton is a button with a caret that opens a menu.
export function menuButton(label: string, items: MenuItem[], opts: ButtonOptions = {}): HTMLButtonElement {
  const trigger = button(label, () => {}, opts);
  const caret = icon("chevronDown");
  caret.classList.add("ico--caret");
  trigger.append(caret);
  attachMenu(trigger, label, items, opts.key);
  return trigger;
}

// moreButton is the three dots at the end of a row; label names the row.
export function moreButton(label: string, items: MenuItem[], opts: { disabled?: boolean; key?: string } = {}): HTMLButtonElement {
  const trigger = iconButton("more", label, () => {}, { tip: t.common.more, disabled: opts.disabled, key: opts.key });
  attachMenu(trigger, label, items, opts.key);
  return trigger;
}

export interface DialogOptions {
  title: Child[];
  // text is a line under the title.
  text?: Child[];
  content: Child[];
  // submit names the button that submits; "" leaves it out, as for a
  // first step that goes on by its own buttons.
  submit: string;
  submitIcon?: IconName;
  // back adds a Back button that closes the dialog and calls it: a step
  // of a wizard opens the one before.
  back?: () => void;
  // danger makes the dialog a confirmation: red, and starting on Cancel.
  danger?: boolean;
  // dismiss names the button that closes the dialog unsubmitted, where
  // Cancel would read as the submit's own word.
  dismiss?: string;
  narrow?: boolean;
  // wide makes room for two columns, as App settings has.
  wide?: boolean;
  // submitState is asked when the dialog opens and at every change of
  // the form: whether there is something to submit, and under what name.
  submitState?: () => { disabled: boolean; label?: string };
  // validate marks what is wrong, with setFieldError or fail, and returns
  // whether to go on.
  validate?: () => boolean;
  // onSubmit closes the dialog at once, unless it returns a promise: then
  // the dialog stays open until it settles, closes on "", and otherwise
  // shows the problem with what was entered kept.
  onSubmit: () => void | Promise<string>;
}

// dialog shows a modal form. The native dialog element keeps the focus
// inside, closes on Escape and returns the focus to where it was; when
// that control was redrawn meanwhile, the focus goes to its successor.
// fail shows a problem in the dialog: a toast would sit under it.
export function dialog(opts: DialogOptions): { close: () => void; fail: (text: string) => void; isOpen: () => boolean } {
  const opener = (document.activeElement as HTMLElement | null)?.dataset.key;
  const problem = h("span", { lang: "en" });
  const error = h("div", { class: "callout callout--danger", role: "alert", hidden: true }, icon("alert"), problem);
  const fail = (text: string) => {
    problem.textContent = text;
    error.hidden = false;
    error.scrollIntoView({ block: "nearest" });
  };
  const cancel = button(opts.dismiss ?? t.common.cancel, () => el.close());
  const back =
    opts.back &&
    button(t.common.back, () => {
      el.close();
      opts.back?.();
    }, { kind: "ghost" });
  const body = h("div", { class: "dialog-body" }, ...opts.content, error);
  edges(body);
  const submitLabel = h("span", null, opts.submit);
  const submit = h(
    "button",
    { type: "submit", class: classes("btn", opts.danger ? "btn--danger" : "btn--primary") },
    opts.submitIcon && icon(opts.submitIcon),
    submitLabel,
  );
  const settle = () => {
    const state = opts.submitState?.();
    if (state) {
      submit.disabled = state.disabled;
      submitLabel.textContent = state.label ?? opts.submit;
    }
  };
  // a destructive dialog starts on Cancel
  (opts.danger ? cancel : submit).toggleAttribute("autofocus", true);
  const form = h(
    "form",
    {
      method: "dialog",
      novalidate: true,
      class: "dialog-form",
      // a complaint goes away once the form is touched again
      oninput: (e) => {
        error.hidden = true;
        if (e.target instanceof HTMLElement && e.target.hasAttribute("aria-invalid")) {
          setFieldError(e.target, "");
        }
        settle();
      },
      onsubmit: (e) => {
        e.preventDefault();
        if (opts.validate && !opts.validate()) {
          form.querySelector<HTMLElement>("[aria-invalid]")?.focus();
          return;
        }
        if (submit.disabled) {
          return;
        }
        const pending = opts.onSubmit();
        if (!(pending instanceof Promise)) {
          el.close();
          return;
        }
        submit.disabled = true;
        void pending.then((problem) => {
          submit.disabled = false;
          settle();
          if (problem === "") {
            el.close();
          } else {
            fail(problem);
          }
        });
      },
    },
    h(
      "div",
      { class: "dialog-head" },
      h("h2", { class: "dialog-title", id: "dialog-title" }, ...opts.title),
      opts.text && h("p", { class: "dialog-desc" }, ...opts.text),
    ),
    body,
    h("div", { class: "dialog-foot" }, back && h("span", { class: "dialog-back" }, back), cancel, opts.submit !== "" && submit),
  );
  const el = h(
    "dialog",
    {
      class: classes("dialog", opts.narrow && "dialog--narrow", opts.wide && "dialog--wide"),
      role: opts.danger ? "alertdialog" : undefined,
      "aria-labelledby": "dialog-title",
      onclose: () => {
        el.remove();
        if (document.activeElement === document.body) {
          focusKey(opener);
        }
      },
    },
    form,
  );
  document.body.append(el);
  settle();
  el.showModal();
  // a field comes before the buttons for typing dialogs
  const first = form.querySelector<HTMLElement>(".dialog-body input:not([type=checkbox]):not([type=radio]), .dialog-body select");
  if (first && !opts.danger) {
    first.focus();
  }
  return { close: () => el.close(), fail, isOpen: () => el.open };
}

// edges marks a box that scrolls with what lies past its top and bottom
// edges, so the page can show that there is more than fits.
export function edges(box: HTMLElement): void {
  const mark = () => {
    box.toggleAttribute("data-above", box.scrollTop > 1);
    box.toggleAttribute("data-below", box.scrollTop + box.clientHeight < box.scrollHeight - 1);
  };
  box.addEventListener("scroll", mark, { passive: true });
  // what is in the box changes its height, as a hint that opens does
  const sizes = new ResizeObserver(mark);
  sizes.observe(box);
  const watch = (nodes: Iterable<Node>) => [...nodes].forEach((n) => n instanceof Element && sizes.observe(n));
  watch(box.children);
  new MutationObserver((changes) => changes.forEach((c) => watch(c.addedNodes))).observe(box, { childList: true });
}

// The boxes that scroll. Each fades out at an edge it can scroll past, so
// the page shows there is more; dialogs do it on their own, with edges.
const scrollers = [
  ".page-body",
  ".exit-list",
  ".exit-detail",
  ".drawer-body",
  ".launcher",
  ".log",
  ".state",
  ".nodes",
  ".cmd-text",
  ".recent-row",
  ".tabs",
].join(", ");

// markEdges says which edges of a scrolling box have more past them:
// data-above and data-below, data-left and data-right, for style.css.
function markEdges(box: HTMLElement): void {
  const down = box.scrollHeight > box.clientHeight + 1;
  const across = box.scrollWidth > box.clientWidth + 1;
  box.toggleAttribute("data-above", down && box.scrollTop > 1);
  box.toggleAttribute("data-below", down && box.scrollTop + box.clientHeight < box.scrollHeight - 1);
  box.toggleAttribute("data-left", across && box.scrollLeft > 1);
  box.toggleAttribute("data-right", across && box.scrollLeft + box.clientWidth < box.scrollWidth - 1);
}

// fadeEdges keeps every scrolling box of the page marked: as it scrolls,
// as it or the window changes size, and as what is in it changes.
export function fadeEdges(): void {
  const sizes = new ResizeObserver((seen) => seen.forEach((s) => markEdges(s.target as HTMLElement)));
  const due = new Set<HTMLElement>();
  let pending = false;
  const later = (box: HTMLElement) => {
    due.add(box);
    if (!pending) {
      pending = true;
      requestAnimationFrame(() => {
        pending = false;
        due.forEach((b) => b.isConnected && markEdges(b));
        due.clear();
      });
    }
  };
  const adopt = (el: Element) => {
    const found = [...(el.matches(scrollers) ? [el] : []), ...el.querySelectorAll(scrollers)];
    for (const box of found as HTMLElement[]) {
      if (!box.hasAttribute("data-fade")) {
        box.setAttribute("data-fade", "");
        sizes.observe(box);
      }
      later(box);
    }
  };
  adopt(document.body);
  new MutationObserver((changes) => {
    for (const c of changes) {
      c.addedNodes.forEach((n) => n instanceof Element && adopt(n));
      const at = c.target instanceof Element ? c.target : c.target.parentElement;
      const box = at?.closest<HTMLElement>("[data-fade]");
      if (box) {
        later(box);
      }
    }
  }).observe(document.body, { childList: true, subtree: true, characterData: true, attributes: true, attributeFilter: ["hidden", "open", "class"] });
  document.addEventListener(
    "scroll",
    (e) => {
      if (e.target instanceof HTMLElement && e.target.hasAttribute("data-fade")) {
        markEdges(e.target);
      }
    },
    { capture: true, passive: true },
  );
  window.addEventListener("resize", () => document.querySelectorAll<HTMLElement>("[data-fade]").forEach(later));
}

let fields = 0;

// field is a labelled control with room for an error and a hint. control
// may be a row that holds the input next to a button.
export function field(label: string, control: HTMLElement, ...hint: Child[]): HTMLElement {
  const target = control.matches("input, select, textarea") ? control : control.querySelector<HTMLElement>("input, select, textarea");
  if (target && target.id === "") {
    target.id = "field-" + ++fields;
  }
  return h(
    "div",
    { class: "field" },
    h("label", { class: "label", for: target?.id }, label),
    control,
    h("p", { class: "field-error", role: "alert" }),
    hint.length > 0 && h("p", { class: "hint" }, ...hint),
  );
}

// Where a control's complaint goes when it is not the line of its own field.
const errorSlots = new WeakMap<HTMLElement, Element>();

// setFieldError shows what is wrong with a control under it; "" takes the
// complaint away. slot is another place for it, remembered for the
// control: a line that controls in one row share.
export function setFieldError(control: HTMLElement, text: string, slot?: Element): void {
  if (slot) {
    errorSlots.set(control, slot);
  }
  const place = errorSlots.get(control) ?? control.closest(".field")?.querySelector(".field-error");
  place?.replaceChildren(...(text === "" ? [] : [icon("alert", "sm"), h("span", null, text)]));
  if (text === "") {
    control.removeAttribute("aria-invalid");
  } else {
    control.setAttribute("aria-invalid", "true");
  }
}

export function input(props: Record<string, Value> = {}): HTMLInputElement {
  return h("input", { type: "text", class: "input", spellcheck: "false", autocomplete: "off", ...props });
}

export function select(options: { value: string; label: string }[], value: string, props: Record<string, Value> = {}): HTMLSelectElement {
  const el = h("select", { class: "select", ...props }, ...options.map((o) => h("option", { value: o.value }, o.label)));
  el.value = value;
  return el;
}

// The list a row is dragged in, and the row's place in it, while a drag
// lasts.
let dragList: Element | null = null;
let dragFrom = -1;

// sortable lets row be dragged by grip to another place in its list: a
// drop goes before or after the row under the pointer, as its mark
// shows. at is the row's place, and move takes a row from one place to
// another. Only the grip starts a drag, so the fields in the row keep
// their text selection.
export function sortable(row: HTMLElement, grip: HTMLElement, at: number, move: (from: number, to: number) => void): void {
  const unmark = (): void => document.querySelectorAll(".drop-before, .drop-after").forEach((x) => x.classList.remove("drop-before", "drop-after"));
  const mine = (): boolean => dragFrom >= 0 && dragList === row.parentElement;
  grip.addEventListener("pointerdown", () => (row.draggable = true));
  // a press that starts no drag leaves the row as it was
  grip.addEventListener("pointerup", () => (row.draggable = false));
  row.addEventListener("dragstart", (ev) => {
    dragList = row.parentElement;
    dragFrom = at;
    ev.dataTransfer?.setData("text/plain", String(at));
    row.classList.add("dragging");
  });
  row.addEventListener("dragend", () => {
    dragList = null;
    dragFrom = -1;
    row.draggable = false;
    row.classList.remove("dragging");
    unmark();
  });
  row.addEventListener("dragover", (ev) => {
    if (!mine() || dragFrom === at) {
      return;
    }
    ev.preventDefault();
    const box = row.getBoundingClientRect();
    const after = ev.clientY > box.top + box.height / 2;
    row.classList.toggle("drop-before", !after);
    row.classList.toggle("drop-after", after);
  });
  row.addEventListener("dragleave", () => row.classList.remove("drop-before", "drop-after"));
  row.addEventListener("drop", (ev) => {
    if (!mine()) {
      return;
    }
    ev.preventDefault();
    const from = dragFrom;
    const to = (from < at ? at - 1 : at) + (row.classList.contains("drop-after") ? 1 : 0);
    dragList = null;
    dragFrom = -1;
    unmark();
    if (to !== from) {
      move(from, to);
    }
  });
}

// OptionGroup is a part of a list of choices, an optgroup of a select. A
// group without a label puts its choices at the top level.
export interface OptionGroup {
  label: string;
  options: { value: string; label: string }[];
}

// optionNodes are the options of groups; a group without choices is left out.
export function optionNodes(groups: OptionGroup[]): (HTMLOptionElement | HTMLOptGroupElement)[] {
  return groups
    .filter((g) => g.options.length > 0)
    .flatMap((g) => {
      const options = g.options.map((o) => h("option", { value: o.value }, o.label));
      return g.label === "" ? options : [h("optgroup", { label: g.label }, ...options)];
    });
}

export function groupedSelect(groups: OptionGroup[], value: string, props: Record<string, Value> = {}): HTMLSelectElement {
  const el = h("select", { class: "select", ...props }, ...optionNodes(groups));
  el.value = value;
  return el;
}

export interface Slider {
  el: HTMLElement;
  range: HTMLInputElement;
  // set moves the thumb; most is where the range ends.
  set(value: number, most: number): void;
}

// slider is a range from 1 with its value beside it, as "4 / 16". said
// puts the same into words for a screen reader.
export function slider(said: (value: number, most: number) => string, props: Record<string, Value> = {}): Slider {
  const range = h("input", { type: "range", class: "slider-range", min: 1, max: 1, step: 1, ...props });
  const now = h("strong");
  const of = h("span");
  const draw = () => {
    const value = Number(range.value);
    const most = Number(range.max);
    now.textContent = String(value);
    of.textContent = " / " + most;
    range.setAttribute("aria-valuetext", said(value, most));
    // how far along the thumb is: the track is filled up to it
    range.style.setProperty("--at", String(most > 1 ? (value - 1) / (most - 1) : 1));
  };
  range.addEventListener("input", draw);
  draw();
  return {
    el: h("div", { class: "slider" }, range, h("span", { class: "slider-value", "aria-hidden": "true" }, now, of)),
    range,
    set(value, most) {
      range.max = String(most);
      range.value = String(value);
      draw();
    },
  };
}

export function checkbox(
  label: Child[],
  checked: boolean,
  props: Record<string, Value> = {},
): { box: HTMLInputElement; el: HTMLLabelElement } {
  const box = h("input", { type: "checkbox", ...props });
  box.checked = checked;
  return { box, el: h("label", { class: "check" }, box, h("span", null, ...label)) };
}

// command is a command line with a button that copies it.
export function command(line: string): HTMLElement {
  const said = h("span", { class: "cmd-copied", role: "status", hidden: true });
  let timer = 0;
  const say = (ok: boolean) => {
    said.textContent = ok ? t.common.copied : t.common.copyFailed;
    said.toggleAttribute("data-failed", !ok);
    said.hidden = false;
    copy.replaceChildren(icon(ok ? "check" : "copy", "sm"));
    window.clearTimeout(timer);
    timer = window.setTimeout(() => {
      said.hidden = true;
      copy.replaceChildren(icon("copy", "sm"));
    }, 1600);
  };
  const copy = iconButton("copy", t.common.copyCommand(line), () => void copyText(line).then(say, () => say(false)), {
    tip: t.common.copy,
    small: true,
  });
  return h(
    "div",
    { class: "cmd" },
    h("code", { class: "cmd-text", lang: "en" }, h("span", { class: "cmd-prompt", "aria-hidden": "true" }, "> "), line),
    said,
    copy,
  );
}

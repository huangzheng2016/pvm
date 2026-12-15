// The window's own look, kept by prefs like the language: light, dark, or
// "system", which follows the host.

import * as prefs from "./prefs";

export type Theme = "system" | "light" | "dark";

function stored(): Theme {
  const value = prefs.load("theme");
  return value === "light" || value === "dark" ? value : "system";
}

let chosen = stored();

export const theme = (): Theme => chosen;

function apply(): void {
  if (chosen === "system") {
    delete document.documentElement.dataset.theme;
  } else {
    document.documentElement.dataset.theme = chosen;
  }
}

export function chooseTheme(next: Theme): void {
  chosen = next;
  prefs.save("theme", next === "system" ? null : next);
  apply();
}

apply();

// Motion: whether the window animates. system follows the host's reduced
// motion setting (prefers-reduced-motion); reduce and full set it here,
// through data-motion on the page, which style.css reads.
export type Motion = "system" | "reduce" | "full";

function storedMotion(): Motion {
  const value = prefs.load("motion");
  return value === "reduce" || value === "full" ? value : "system";
}

let motionChosen = storedMotion();

export const motion = (): Motion => motionChosen;

function applyMotion(): void {
  if (motionChosen === "system") {
    delete document.documentElement.dataset.motion;
  } else {
    document.documentElement.dataset.motion = motionChosen;
  }
}

export function chooseMotion(next: Motion): void {
  motionChosen = next;
  prefs.save("motion", next === "system" ? null : next);
  applyMotion();
}

applyMotion();

// What a click on an app of a stopped VM does: start the VM and open the
// app, or ask first.
export type WhenStopped = "start" | "ask";

export const whenStopped = (): WhenStopped => (prefs.load("when-stopped") === "ask" ? "ask" : "start");

export const chooseWhenStopped = (next: WhenStopped): void => prefs.save("when-stopped", next === "start" ? null : next);

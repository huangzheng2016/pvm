// The host window's platform and title bar, from State.

import type { State } from "./api";
import { t } from "./i18n";
import { data } from "./store";

export type Platform = "darwin" | "linux" | "windows";
export type Titlebar = "" | "inset" | "system";

export function platform(): Platform {
  const p = data.state?.platform;
  return p === "darwin" || p === "linux" ? p : "windows";
}

export const isWindows = (): boolean => platform() === "windows";

export function titlebar(): Titlebar {
  const b = data.state?.native_titlebar;
  return b === "inset" || b === "system" ? b : "";
}

export const powerScheduling = (): boolean => data.state?.power_scheduling ?? false;
export const xpraAvailable = (): boolean => data.state?.xpra_available ?? true;
export const desktopCommand = (): string => (isWindows() ? "pvm-desktop.exe" : "pvm-desktop");

export function hostPathExample(): string {
  switch (platform()) {
    case "darwin":
      return "/Users/me/project";
    case "linux":
      return "/home/me/project";
    default:
      return "C:\\Users\\me\\project";
  }
}

// menuPlace is the host's app menu as a phrase in the current language:
// "the Start menu", "Applications" or "the Applications menu".
export function menuPlace(): string {
  return t.apps.menuPlace(data.state?.app_menu_label ?? "");
}

export function applyShell(st: State | null): void {
  if (!st) {
    return;
  }
  if (st.platform) {
    document.documentElement.dataset.platform = st.platform;
  }
  document.documentElement.dataset.titlebar = titlebar();
}

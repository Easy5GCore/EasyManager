import { useSyncExternalStore } from "react";

// Dark is the default theme, set by class="dark" on <html>; the header switch
// toggles it and the choice is kept in the browser.
export type Theme = "dark" | "light";

const STORAGE_KEY = "easymanager.theme";
const listeners = new Set<() => void>();

export function getStoredTheme(): Theme {
  try {
    return window.localStorage.getItem(STORAGE_KEY) === "light"
      ? "light"
      : "dark";
  } catch {
    return "dark";
  }
}

export function currentTheme(): Theme {
  return document.documentElement.classList.contains("dark") ? "dark" : "light";
}

export function applyTheme(theme: Theme): void {
  document.documentElement.classList.toggle("dark", theme === "dark");
  listeners.forEach((l) => l());
}

export function storeTheme(theme: Theme): void {
  try {
    window.localStorage.setItem(STORAGE_KEY, theme);
  } catch {
    // Storage unavailable (private mode, blocked): the theme still applies for this page view.
  }
}

function subscribe(listener: () => void) {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
}

/** The current theme and a toggle. Every user of the hook follows a change. */
export function useTheme(): [Theme, () => void] {
  const theme = useSyncExternalStore(
    subscribe,
    currentTheme,
    () => "dark" as const,
  );
  return [
    theme,
    () => {
      const next = theme === "dark" ? "light" : "dark";
      storeTheme(next);
      applyTheme(next);
    },
  ];
}

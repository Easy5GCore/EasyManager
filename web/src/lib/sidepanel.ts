// The logic of the shared side panel (components/layout/SidePanel.tsx): the
// width that fits the names, drag and keyboard resizing, collapsing, the
// narrow (overlay) layout and what is remembered in localStorage. Free of
// React and the DOM so `npm test` covers it (sidepanel.test.ts).

export type Side = "left" | "right";

export interface Limits {
  min: number;
  max: number;
}

/** clampWidth keeps w within the limits, in whole pixels. A max below the min gives the min. */
export function clampWidth(w: number, { min, max }: Limits): number {
  return Math.round(Math.min(Math.max(min, max), Math.max(min, w)));
}

/** limitsFor: the most the panel takes is the smaller of a fixed cap and a share of its container. */
export function limitsFor(container: number | undefined, o: { min: number; max: number; maxFraction: number }): Limits {
  const share = container && container > 0 ? Math.floor(container * o.maxFraction) : Infinity;
  return { min: o.min, max: Math.max(o.min, Math.min(o.max, share)) };
}

/** One name in the panel: the width its text needs, and the width its box has now. */
export interface LabelMeasure {
  natural: number;
  visible: number;
}

/**
 * fitWidth is the panel width at which every name shows in full. Name boxes
 * grow and shrink with the panel (flex-1), so a box `visible` px wide whose
 * text needs `natural` px fits once the panel changes by natural - visible
 * (negative: the slack it can give up). The name needing the most wins.
 * The result doesn't depend on the panel's current width, so measuring again
 * at the fitted width gives the same answer. Undefined without names.
 */
export function fitWidth(panel: number, labels: LabelMeasure[]): number | undefined {
  let need = -Infinity;
  for (const l of labels) if (Number.isFinite(l.natural) && Number.isFinite(l.visible)) need = Math.max(need, l.natural - l.visible);
  if (need === -Infinity) return undefined;
  // Round up: a name a fraction of a pixel too wide still gets an ellipsis.
  return Math.ceil(panel + need - 0.01);
}

/** dragWidth: the width while the handle on the panel's inner edge is dragged from start.x to x. */
export function dragWidth(side: Side, start: { x: number; width: number }, x: number, limits: Limits): number {
  const dx = x - start.x;
  // A left panel's handle is on its right edge: moving right widens it.
  return clampWidth(side === "left" ? start.width + dx : start.width - dx, limits);
}

export type KeyResult = { width: number } | { collapse: true } | undefined;

/**
 * keyResize: what a key does on the focused resize handle. Arrows move the
 * edge 16 px (64 with Shift) in their direction, Home and End go to the
 * narrowest and widest, Enter collapses. Other keys: undefined.
 */
export function keyResize(side: Side, key: string, shift: boolean, width: number, limits: Limits): KeyResult {
  const step = shift ? 64 : 16;
  const wider = side === "left" ? "ArrowRight" : "ArrowLeft";
  const narrower = side === "left" ? "ArrowLeft" : "ArrowRight";
  switch (key) {
    case wider:
      return { width: clampWidth(width + step, limits) };
    case narrower:
      return { width: clampWidth(width - step, limits) };
    case "Home":
      return { width: limits.min };
    case "End":
      return { width: limits.max };
    case "Enter":
      return { collapse: true };
    default:
      return undefined;
  }
}

// ---- State ----

export interface PanelState {
  /** The width the user chose (drag or keyboard); undefined: fit the names, or the default. */
  user?: number;
  /** The width that fits every name, as last measured. */
  fit?: number;
  /** Wide layout: folded to the rail. Remembered. */
  collapsed: boolean;
  /** The container is too narrow to keep the panel open beside the content. */
  narrow: boolean;
  /** Narrow layout: the panel is open over the content. Never remembered. */
  open: boolean;
}

export type PanelAction =
  | { type: "measured"; fit: number | undefined }
  | { type: "resize"; width: number }
  | { type: "reset" }
  | { type: "collapse" }
  | { type: "expand" }
  | { type: "toggle" }
  | { type: "narrow"; narrow: boolean };

export function initialState(saved: Saved, narrow = false): PanelState {
  return { user: saved.width, collapsed: saved.collapsed ?? false, narrow, open: false };
}

export function panelReducer(s: PanelState, a: PanelAction): PanelState {
  switch (a.type) {
    case "measured":
      return a.fit === s.fit ? s : { ...s, fit: a.fit };
    case "resize":
      return a.width === s.user ? s : { ...s, user: a.width };
    case "reset":
      return s.user === undefined ? s : { ...s, user: undefined };
    case "collapse":
      // Narrow: close the overlay and leave the remembered choice alone.
      return s.narrow ? (s.open ? { ...s, open: false } : s) : s.collapsed ? s : { ...s, collapsed: true };
    case "expand":
      return s.narrow ? (s.open ? s : { ...s, open: true }) : s.collapsed ? { ...s, collapsed: false } : s;
    case "toggle":
      return panelReducer(s, { type: expanded(s) ? "collapse" : "expand" });
    case "narrow":
      // Entering or leaving the narrow layout starts with the overlay closed.
      return a.narrow === s.narrow ? s : { ...s, narrow: a.narrow, open: false };
  }
}

/** expanded: whether the panel's content shows (beside the content, or over it when narrow). */
export function expanded(s: PanelState): boolean {
  return s.narrow ? s.open : !s.collapsed;
}

/** shownWidth: the user's width, else the fitted one, else the default; within the limits. */
export function shownWidth(s: PanelState, fallback: number, limits: Limits): number {
  return clampWidth(s.user ?? s.fit ?? fallback, limits);
}

// ---- Persistence ----

export interface KV {
  getItem(k: string): string | null;
  setItem(k: string, v: string): void;
  removeItem(k: string): void;
}

/** What is remembered per page: the user's width (none: fit the names) and the collapsed choice. */
export interface Saved {
  width?: number;
  collapsed?: boolean;
}

function get(kv: KV, k: string): string | null {
  try {
    return kv.getItem(k);
  } catch {
    return null;
  }
}

/** loadSaved reads `<key>.width` and `<key>.collapsed`; bad or missing values are ignored. */
export function loadSaved(kv: KV | undefined, key: string | undefined): Saved {
  if (!kv || !key) return {};
  const out: Saved = {};
  const w = get(kv, `${key}.width`);
  const n = w === null || w.trim() === "" ? NaN : Number(w);
  if (Number.isFinite(n) && n > 0) out.width = Math.round(n);
  const c = get(kv, `${key}.collapsed`);
  if (c === "1") out.collapsed = true;
  else if (c === "0") out.collapsed = false;
  return out;
}

/** toSaved: the part of the state that is remembered. The narrow overlay and the measured fit are not. */
export function toSaved(s: PanelState): Saved {
  return { width: s.user, collapsed: s.collapsed };
}

/** saveState writes what changed between two saved states (a width of undefined removes it). Storage errors are ignored. */
export function saveState(kv: KV | undefined, key: string | undefined, prev: Saved | undefined, next: Saved) {
  if (!kv || !key) return;
  try {
    if (prev?.width !== next.width) {
      if (next.width === undefined) kv.removeItem(`${key}.width`);
      else kv.setItem(`${key}.width`, String(next.width));
    }
    if (prev?.collapsed !== next.collapsed && next.collapsed !== undefined) kv.setItem(`${key}.collapsed`, next.collapsed ? "1" : "0");
  } catch {
    /* private mode or full: the choice lasts for this page only */
  }
}

// ---- Long names ----

/**
 * splitName cuts a name for middle truncation: the head shrinks behind an
 * ellipsis and the tail always shows. The tail is the file name of a path
 * (when short), else the extension and ten characters before it. Short
 * names keep no tail.
 */
export function splitName(name: string): { head: string; tail: string } {
  if (name.length <= 16) return { head: name, tail: "" };
  const slash = name.lastIndexOf("/");
  if (slash > 0 && slash < name.length - 1 && name.length - slash - 1 <= 24) return { head: name.slice(0, slash + 1), tail: name.slice(slash + 1) };
  const base = slash >= 0 ? name.slice(slash + 1) : name;
  const dot = base.lastIndexOf(".");
  const ext = dot > 0 && base.length - dot <= 8 ? base.length - dot : 0;
  let start = name.length - Math.min(ext + 10, Math.floor(name.length / 2));
  // Start the tail at a word when one begins just before: "example.net.signed", not "xample.net.signed".
  for (let i = start; i >= Math.max(1, start - 6); i--) {
    if ("._-/".includes(name[i - 1])) {
      start = i;
      break;
    }
  }
  return { head: name.slice(0, start), tail: name.slice(start) };
}

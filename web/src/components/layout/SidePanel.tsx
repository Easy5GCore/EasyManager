// Side panels: a column beside the main content with a drag handle on its
// inner edge, keyboard resizing, a collapse rail, and its width and collapsed
// state remembered per page in localStorage.
//
// SideNav is THE component for every left-hand navigation box that lists
// config files (or file sections): the component pages' file list (Settings,
// Advanced and the routing flow), and the file lists of the review, rollback
// and history dialogs. Use it for any new one; don't hand-roll a fixed-width
// column. It
//  - fits its width to the longest name, measured as rendered (mark names
//    with <SideNavLabel>), between a minimum and a maximum; past the maximum
//    a name is cut in the middle, with the full name on hover and in the
//    accessible name;
//  - resizes from its right edge (drag, or the arrow keys on the focused
//    handle; double-click fits the names again);
//  - collapses to a rail that still shows a files icon;
//  - remembers the width and collapsed state per page (`id`); without an id
//    (dialogs) nothing is stored;
//  - in a narrow container (an 800 px window) starts as the rail and opens
//    over the content, closing again once a file is picked.
//
// SidePanel is the general frame both use; the flow view's inspector on the
// right is one. The logic lives in lib/sidepanel.ts (tested by npm test).
import { createContext, useCallback, useContext, useEffect, useId, useLayoutEffect, useReducer, useRef, useState } from "react";
import { Files, GripVertical, PanelLeftClose, PanelLeftOpen, PanelRightClose, PanelRightOpen } from "lucide-react";
import { cn } from "@/lib/utils";
import {
  dragWidth,
  expanded,
  fitWidth,
  initialState,
  keyResize,
  limitsFor,
  loadSaved,
  panelReducer,
  saveState,
  shownWidth,
  splitName,
  toSaved,
  type KV,
  type LabelMeasure,
  type Saved,
  type Side,
} from "@/lib/sidepanel";

/** The collapsed panel's width. */
export const RAIL = 40;
const LABEL = "[data-sidenav-label]";
const PROBE = "data-sidenav-probe";

function storage(): KV | undefined {
  try {
    return window.localStorage;
  } catch {
    return undefined;
  }
}

interface PanelCtx {
  side: Side;
  label: string;
  narrow: boolean;
  collapse: () => void;
}
const Ctx = createContext<PanelCtx | null>(null);

/** PanelCollapseButton folds the panel it sits in to its rail; put it in the panel's header. */
export function PanelCollapseButton({ className }: { className?: string }) {
  const c = useContext(Ctx);
  if (!c) return null;
  const Icon = c.side === "left" ? PanelLeftClose : PanelRightClose;
  return (
    <button
      type="button"
      onClick={c.collapse}
      className={cn("rounded p-1 text-fg-subtle hover:bg-surface-3 hover:text-fg", className)}
      aria-label={`Collapse the ${c.label}`}
      title={c.narrow ? `Close the ${c.label}` : `Collapse the ${c.label}`}
    >
      <Icon className="size-4" />
    </button>
  );
}

/**
 * measureFit: the panel width at which every visible name in box shows in
 * full. Each name is cloned next to itself at its max-content width, so the
 * clone has the font, size and spacing the name is drawn with.
 */
function measureFit(box: HTMLElement, panel: HTMLElement): number | undefined {
  const labels = [...box.querySelectorAll<HTMLElement>(LABEL)].filter((el) => el.getClientRects().length > 0 && el.parentElement);
  if (!labels.length) return undefined;
  const probes = labels.map((el) => {
    const c = el.cloneNode(true) as HTMLElement;
    c.removeAttribute("data-sidenav-label");
    c.removeAttribute("id");
    c.setAttribute(PROBE, "");
    c.setAttribute("aria-hidden", "true");
    c.style.cssText += ";position:absolute;visibility:hidden;pointer-events:none;left:0;top:0;width:max-content;min-width:0;max-width:none;flex:none;overflow:visible";
    el.parentElement!.appendChild(c);
    return c;
  });
  const m: LabelMeasure[] = labels.map((el, i) => ({ natural: probes[i].getBoundingClientRect().width, visible: el.getBoundingClientRect().width }));
  for (const p of probes) p.remove();
  return fitWidth(panel.getBoundingClientRect().width, m);
}

const ownMutation = (r: MutationRecord) =>
  r.type === "childList" && [...r.addedNodes, ...r.removedNodes].every((n) => n instanceof Element && n.hasAttribute(PROBE));

export interface SidePanelProps {
  /** Which side of the content the panel is on; its handle is on the inner edge. */
  side: Side;
  /** What the panel is, for accessible names: "file list", "details panel". */
  label: string;
  /** localStorage prefix (<key>.width, <key>.collapsed). Omitted: nothing is stored. */
  storageKey?: string;
  /** Fit the width to the names marked with <SideNavLabel> (data-sidenav-label). */
  auto?: boolean;
  /** The width before the names are measured, and without auto. */
  defaultWidth: number;
  min: number;
  /** The most, in px; also never more than maxFraction of the container. */
  max?: number;
  maxFraction: number;
  /** Below this container width the panel is a rail that opens over the content. */
  narrowBelow?: number;
  /** The rail: an icon and a short vertical text. */
  rail: { icon?: React.ReactNode; text: string };
  /** Above the content, kept in view (a title and a PanelCollapseButton). */
  header?: React.ReactNode;
  /** Scroll the content inside the panel. */
  scroll?: boolean;
  /** The panel's own look: its border and background. */
  className?: string;
  children: React.ReactNode;
}

export function SidePanel(props: SidePanelProps) {
  // Another page (another component's files) starts from its own remembered state.
  return <Panel key={props.storageKey ?? ""} {...props} />;
}

function Panel({
  side,
  label,
  storageKey,
  auto = false,
  defaultWidth,
  min,
  max = Infinity,
  maxFraction,
  narrowBelow,
  rail,
  header,
  scroll = false,
  className,
  children,
}: SidePanelProps) {
  const kv = storageKey ? storage() : undefined;
  const [s, dispatch] = useReducer(panelReducer, undefined, () => initialState(loadSaved(kv, storageKey)));
  const root = useRef<HTMLElement>(null);
  const body = useRef<HTMLDivElement>(null);
  const content = useRef<HTMLDivElement>(null);
  const railBtn = useRef<HTMLButtonElement>(null);
  const [container, setContainer] = useState<number>();
  const [dragging, setDragging] = useState(false);
  const drag = useRef<{ x: number; width: number; moved: boolean } | null>(null);
  const id = useId();
  const open = expanded(s);
  // Wide, the aside itself holds the content; narrow, the overlay does.
  const asideRef = useCallback((el: HTMLElement | null) => {
    root.current = el;
    body.current = el as HTMLDivElement | null;
  }, []);

  // The container sets the most the panel may take, and the narrow layout.
  useLayoutEffect(() => {
    const el = root.current?.parentElement;
    if (!el) return;
    const measure = () => {
      const w = el.clientWidth;
      setContainer(w);
      if (narrowBelow) dispatch({ type: "narrow", narrow: w > 0 && w < narrowBelow });
    };
    measure();
    const ro = new ResizeObserver(measure);
    ro.observe(el);
    return () => ro.disconnect();
  }, [narrowBelow]);

  // Over the content (narrow), the panel may take all but a strip of it.
  const limits = s.narrow
    ? { min, max: Math.max(min, Math.min(max, (container ?? Infinity) - 56)) }
    : limitsFor(container, { min, max, maxFraction });
  const w = shownWidth(s, defaultWidth, limits);

  // Fit the names: when the panel opens, when its content changes, and once the fonts are in.
  const fit = useCallback(() => {
    if (content.current && body.current) dispatch({ type: "measured", fit: measureFit(content.current, body.current) });
  }, []);
  useLayoutEffect(() => {
    if (!auto || !open) return;
    fit();
    const box = content.current;
    if (!box) return;
    let raf = 0;
    const later = () => {
      cancelAnimationFrame(raf);
      raf = requestAnimationFrame(fit);
    };
    const mo = new MutationObserver((rs) => {
      if (!rs.every(ownMutation)) later();
    });
    mo.observe(box, { childList: true, subtree: true, characterData: true });
    const fonts = document.fonts;
    void fonts?.ready.then(later);
    fonts?.addEventListener?.("loadingdone", later);
    return () => {
      mo.disconnect();
      cancelAnimationFrame(raf);
      fonts?.removeEventListener?.("loadingdone", later);
    };
  }, [auto, open, fit]);

  // Remember the width the user chose and the collapsed choice (not mid-drag).
  const saved = useRef<Saved | undefined>(undefined);
  useEffect(() => {
    if (dragging) return;
    const next = toSaved(s);
    // The first state comes from storage: nothing to write yet.
    if (saved.current) saveState(kv, storageKey, saved.current, next);
    saved.current = next;
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [s.user, s.collapsed, dragging, storageKey]);

  const collapse = useCallback(() => dispatch({ type: "collapse" }), []);

  // Narrow: the open panel closes on Escape and on a press outside it.
  const overlay = s.narrow && s.open;
  useEffect(() => {
    if (!overlay) return;
    const onDown = (e: PointerEvent) => {
      if (!root.current?.contains(e.target as Node)) collapse();
    };
    // On the window, capturing: before a dialog or full screen sees the Escape.
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== "Escape") return;
      e.preventDefault();
      e.stopPropagation();
      collapse();
      railBtn.current?.focus();
    };
    document.addEventListener("pointerdown", onDown, true);
    window.addEventListener("keydown", onKey, true);
    // Into the list: the current item, else the first.
    const f = requestAnimationFrame(() => {
      const box = content.current;
      const el = box?.querySelector<HTMLElement>('[aria-current="true"], [aria-current="page"]') ?? box?.querySelector<HTMLElement>("button, a[href]");
      el?.focus({ preventScroll: false });
    });
    return () => {
      document.removeEventListener("pointerdown", onDown, true);
      window.removeEventListener("keydown", onKey, true);
      cancelAnimationFrame(f);
    };
  }, [overlay, collapse]);

  // Dragging: the whole page shows the resize cursor and selects no text.
  useEffect(() => {
    if (!dragging) return;
    const st = document.documentElement.style;
    const prev = [st.cursor, st.userSelect];
    st.cursor = "col-resize";
    st.userSelect = "none";
    return () => {
      [st.cursor, st.userSelect] = prev;
    };
  }, [dragging]);

  const RailOpen = side === "left" ? PanelLeftOpen : PanelRightOpen;
  const RailClose = side === "left" ? PanelLeftClose : PanelRightClose;
  const railEl = (
    <button
      ref={railBtn}
      type="button"
      onClick={() => dispatch({ type: "toggle" })}
      aria-expanded={open}
      aria-controls={open ? id : undefined}
      aria-label={`${open ? "Close" : "Show"} the ${label}`}
      title={open ? `Close the ${label}` : `Show the ${label}`}
      className={cn(
        "flex h-full w-full flex-col items-center gap-2.5 py-2.5 transition-colors",
        open ? "bg-surface-3 text-fg" : "text-fg-subtle hover:bg-surface-2 hover:text-fg",
      )}
    >
      {open ? <RailClose className="size-4" aria-hidden /> : <RailOpen className="size-4" aria-hidden />}
      {rail.icon && <span className={cn("flex", open && "text-accent")}>{rail.icon}</span>}
      <span className="text-[11px] font-medium tracking-wide [writing-mode:vertical-rl]">{rail.text}</span>
    </button>
  );

  const handle = (
    <div
      role="separator"
      aria-orientation="vertical"
      aria-controls={id}
      aria-label={`Resize the ${label}`}
      aria-valuemin={limits.min}
      aria-valuemax={limits.max}
      aria-valuenow={w}
      aria-valuetext={`${w} pixels wide`}
      tabIndex={0}
      title={`Drag to resize; double-click to ${auto ? "fit the names" : "reset"}; Enter collapses`}
      onPointerDown={(e) => {
        if (e.button !== 0) return;
        e.preventDefault();
        e.currentTarget.setPointerCapture(e.pointerId);
        drag.current = { x: e.clientX, width: w, moved: false };
        setDragging(true);
      }}
      onPointerMove={(e) => {
        const d = drag.current;
        if (!d) return;
        // A click (or a jitter) isn't a resize: auto width stays on.
        if (!d.moved && Math.abs(e.clientX - d.x) < 3) return;
        d.moved = true;
        dispatch({ type: "resize", width: dragWidth(side, d, e.clientX, limits) });
      }}
      onPointerUp={(e) => {
        if (e.currentTarget.hasPointerCapture(e.pointerId)) e.currentTarget.releasePointerCapture(e.pointerId);
        drag.current = null;
        setDragging(false);
      }}
      onPointerCancel={() => {
        drag.current = null;
        setDragging(false);
      }}
      onDoubleClick={() => dispatch({ type: "reset" })}
      onKeyDown={(e) => {
        const r = keyResize(side, e.key, e.shiftKey, w, limits);
        if (!r) return;
        e.preventDefault();
        if ("collapse" in r) {
          collapse();
          requestAnimationFrame(() => railBtn.current?.focus());
        } else dispatch({ type: "resize", width: r.width });
      }}
      className={cn("group absolute inset-y-0 z-20 w-3 cursor-col-resize touch-none outline-none", side === "left" ? "-right-1.5" : "-left-1.5")}
    >
      <span className={cn("absolute inset-y-0 left-1/2 w-px -translate-x-1/2 transition-colors group-hover:bg-accent group-focus-visible:bg-accent", dragging ? "bg-accent" : "bg-transparent")} />
      <span className="absolute left-1/2 top-1/2 -translate-x-1/2 -translate-y-1/2">
        <GripVertical
          className={cn("size-3.5 rounded bg-surface text-fg-subtle opacity-0 transition-opacity group-hover:opacity-100 group-focus-visible:opacity-100", dragging && "text-accent opacity-100")}
          aria-hidden
        />
      </span>
    </div>
  );

  const inner = (
    <Ctx.Provider value={{ side, label, narrow: s.narrow, collapse }}>
      {header}
      <div
        ref={content}
        className={cn("relative min-h-0 flex-1", scroll && "overflow-y-auto")}
        // Narrow: picking an item closes the panel to show what was picked.
        onClick={(e) => {
          if (overlay && (e.target as Element).closest("button, a[href]")) collapse();
        }}
      >
        {children}
      </div>
    </Ctx.Provider>
  );

  if (s.narrow) {
    return (
      <aside ref={root} aria-label={label} style={{ width: RAIL }} className={cn("relative shrink-0", className)}>
        {railEl}
        {s.open && (
          <div
            ref={body}
            id={id}
            style={{ width: w }}
            className={cn(
              "absolute inset-y-0 z-30 flex min-h-0 flex-col border-line bg-surface shadow-xl",
              side === "left" ? "left-0 border-r" : "right-0 border-l",
            )}
          >
            {inner}
            {handle}
          </div>
        )}
      </aside>
    );
  }
  if (!open) {
    return (
      <aside ref={root} aria-label={label} style={{ width: RAIL }} className={cn("relative shrink-0", className)}>
        {railEl}
      </aside>
    );
  }
  return (
    <aside
      ref={asideRef}
      id={id}
      aria-label={label}
      style={{ width: w }}
      className={cn("relative flex min-h-0 shrink-0 flex-col", className)}
    >
      {inner}
      {handle}
    </aside>
  );
}

export interface SideNavProps {
  /** Remembers the width and collapsed state per page under easymanager.sidenav.<id>. Omit in dialogs. */
  id?: string;
  /** The header and rail title. */
  title?: string;
  /** How many items, shown beside the title. */
  count?: number;
  /** What the list is, for accessible names. */
  label?: string;
  /** Fit the width to the names (the default). Off: defaultWidth until resized. */
  auto?: boolean;
  defaultWidth?: number;
  /** The narrowest it may be dragged; raise it for rows with more than a name. */
  min?: number;
  /** Border and background, matching where the list sits. */
  className?: string;
  children: React.ReactNode;
}

/** SideNav is THE left-hand list of config files (or file sections). See the top of this file. */
export function SideNav({ id, title = "Files", count, label = "file list", auto = true, defaultWidth = 240, min = 176, className, children }: SideNavProps) {
  return (
    <SidePanel
      side="left"
      label={label}
      storageKey={id ? `easymanager.sidenav.${id}` : undefined}
      auto={auto}
      defaultWidth={defaultWidth}
      min={min}
      max={480}
      maxFraction={0.5}
      narrowBelow={880}
      rail={{ icon: <Files className="size-4" aria-hidden />, text: count === undefined ? title : `${title} · ${count}` }}
      header={
        <div className="flex h-9 shrink-0 items-center gap-2 border-b border-line pl-3 pr-1.5">
          <span className="label-caps">{title}</span>
          {count !== undefined && <span className="text-[11px] text-fg-subtle tabular-nums">{count}</span>}
          <PanelCollapseButton className="ml-auto" />
        </div>
      }
      scroll
      className={className}
    >
      {children}
    </SidePanel>
  );
}

/**
 * SideNavLabel shows a name in a SideNav row. The panel fits its width to
 * these; a name longer than the widest panel is cut in the middle (the end,
 * usually the file name, stays). The full name is the hover text and stays
 * whole in the accessible name.
 */
export function SideNavLabel({ name, title, className }: { name: string; title?: string; className?: string }) {
  const { head, tail } = splitName(name);
  return (
    <span data-sidenav-label="" title={title ?? name} className={cn("flex min-w-0 flex-1", className)}>
      <span className="truncate">{head}</span>
      {tail && <span className="shrink-0 whitespace-pre">{tail}</span>}
    </span>
  );
}

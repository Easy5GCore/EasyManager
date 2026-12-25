import { useEffect, useMemo, useRef } from "react";
import { Link } from "@tanstack/react-router";
import { BookOpen, ChevronRight, Search, X } from "lucide-react";
import { cn } from "@/lib/utils";
import { groupByTag, searchOps, tagLabel } from "@/lib/apidocs/spec";
import type { OpInfo } from "@/lib/apidocs/types";
import { MethodBadge, useNavState } from "./common";

/** OperationNav lists the operations by tag, with search. */
export function OperationNav({ ops, active }: { ops: OpInfo[]; active?: string }) {
  const [nav, setNav] = useNavState();
  const { q } = nav;
  const setQ = (v: string) => setNav({ ...nav, q: v });
  const input = useRef<HTMLInputElement>(null);
  const groups = useMemo(() => groupByTag(searchOps(ops, q)), [ops, q]);
  const activeTag = ops.find((o) => o.id === active)?.tag;
  const open = useMemo(() => new Set(activeTag ? [...nav.open, activeTag] : nav.open), [nav.open, activeTag]);

  // Keep the current operation in view (the list remounts with each page).
  const list = useRef<HTMLDivElement>(null);
  useEffect(() => {
    list.current?.querySelector('[aria-current="page"]')?.scrollIntoView({ block: "nearest" });
  }, [active]);

  // "/" focuses the search, as on most documentation sites.
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const t = e.target as HTMLElement | null;
      if (e.key !== "/" || t?.closest("input, textarea, select, [contenteditable], .monaco-editor")) return;
      e.preventDefault();
      input.current?.focus();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, []);

  const searching = q.trim() !== "";
  const toggle = (tag: string) => {
    const n = new Set(open);
    if (n.has(tag)) n.delete(tag);
    else n.add(tag);
    setNav({ ...nav, open: [...n] });
  };

  return (
    <nav aria-label="API operations" className="flex min-h-0 flex-col gap-2">
      <div className="relative">
        <Search className="pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-fg-subtle" aria-hidden />
        <input
          ref={input}
          value={q}
          onChange={(e) => setQ(e.target.value)}
          onKeyDown={(e) => e.key === "Escape" && setQ("")}
          placeholder={`Search ${ops.length} operations`}
          aria-label="Search operations"
          className="h-8 w-full rounded-md border border-line bg-surface pr-7 pl-8 text-sm text-fg shadow-xs placeholder:text-fg-subtle focus:border-accent focus:ring-2 focus:ring-accent/20 focus:outline-none"
        />
        {searching ? (
          <button type="button" onClick={() => setQ("")} aria-label="Clear search" className="absolute top-1/2 right-1.5 -translate-y-1/2 rounded p-0.5 text-fg-subtle hover:text-fg">
            <X className="size-3.5" />
          </button>
        ) : (
          <kbd className="mono pointer-events-none absolute top-1/2 right-2 -translate-y-1/2 rounded border border-line px-1 text-[10px] text-fg-subtle">/</kbd>
        )}
      </div>
      <Link
        to="/docs/api"
        activeOptions={{ exact: true }}
        className="flex items-center gap-2 rounded-md px-2 py-1.5 text-sm font-medium text-fg-muted hover:bg-surface-3 hover:text-fg data-[status=active]:bg-accent-soft data-[status=active]:text-accent"
      >
        <BookOpen className="size-4" aria-hidden /> Overview
      </Link>
      <div ref={list} className="min-h-0 space-y-0.5 overflow-y-auto pr-1">
        {groups.length === 0 && <p className="px-2 py-4 text-sm text-fg-muted">No operation matches “{q}”.</p>}
        {groups.map((g) => {
          const isOpen = searching || open.has(g.tag);
          return (
            <div key={g.tag}>
              <button
                type="button"
                onClick={() => toggle(g.tag)}
                aria-expanded={isOpen}
                className="flex w-full items-center gap-1.5 rounded-md px-2 py-1.5 text-left text-[13px] font-semibold text-fg hover:bg-surface-3"
              >
                <ChevronRight className={cn("size-3.5 shrink-0 text-fg-subtle transition-transform", isOpen && "rotate-90")} aria-hidden />
                <span className="flex-1 truncate">{tagLabel(g.tag)}</span>
                <span className="text-[11px] font-normal text-fg-subtle">{g.ops.length}</span>
              </button>
              {isOpen && (
                <ul className="mb-1 ml-2 border-l border-line pl-1.5">
                  {g.ops.map((o) => (
                    <li key={o.id}>
                      <Link
                        to="/docs/api/$operationId"
                        params={{ operationId: o.id }}
                        title={`${o.method} ${o.path}${o.summary ? ` — ${o.summary}` : ""}`}
                        className={cn(
                          "flex flex-col gap-0.5 rounded-md px-1.5 py-1 hover:bg-surface-3",
                          o.id === active && "bg-accent-soft hover:bg-accent-soft",
                        )}
                        aria-current={o.id === active ? "page" : undefined}
                      >
                        <span className="flex min-w-0 items-center gap-1.5">
                          <MethodBadge method={o.method} className="w-12 text-[9.5px]" />
                          <span className={cn("mono min-w-0 truncate text-[11.5px]", o.id === active ? "text-accent" : "text-fg")}>{o.path}</span>
                        </span>
                        {o.summary && <span className="truncate pl-[3.375rem] text-[11px] text-fg-muted">{o.summary}</span>}
                      </Link>
                    </li>
                  ))}
                </ul>
              )}
            </div>
          );
        })}
      </div>
    </nav>
  );
}

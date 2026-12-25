import { useEffect, useMemo, useRef, useState } from "react";
import { useRouter } from "@tanstack/react-router";
import { CornerDownLeft, Search as SearchIcon, X } from "lucide-react";
import { cn } from "@/lib/utils";
import { search, type SearchResult } from "@/lib/docs/search";
import { searchIndex, site } from "./content";

const sectionTitle = new Map(site.sections.map((s) => [s.id, s.title]));

/**
 * Search box with live results. "/" or Ctrl/Cmd+K focuses it; arrows move
 * through the results, Enter opens one, Escape closes the list.
 */
export function DocsSearch({
  className,
  big,
  onNavigate,
}: {
  className?: string;
  big?: boolean;
  onNavigate?: () => void;
}) {
  const router = useRouter();
  const input = useRef<HTMLInputElement>(null);
  const list = useRef<HTMLDivElement>(null);
  const [q, setQ] = useState("");
  const [open, setOpen] = useState(false);
  const [active, setActive] = useState(0);
  const results = useMemo(
    () => (q.trim() ? search(searchIndex(), q, 12) : []),
    [q],
  );
  useEffect(() => setActive(0), [q]);

  // The shortcut goes to the first visible box on the page.
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const el = input.current;
      if (!el || el.offsetParent === null) return;
      const typing =
        e.target instanceof HTMLElement &&
        (e.target.isContentEditable || /^(INPUT|TEXTAREA|SELECT)$/.test(e.target.tagName));
      if ((e.key === "/" && !typing) || (e.key === "k" && (e.metaKey || e.ctrlKey))) {
        const boxes = [...document.querySelectorAll<HTMLInputElement>("input[data-docs-search]")].filter(
          (b) => b.offsetParent !== null,
        );
        if (boxes[0] !== el) return;
        e.preventDefault();
        el.focus();
        el.select();
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, []);

  useEffect(() => {
    list.current
      ?.querySelector<HTMLElement>(`[data-index="${active}"]`)
      ?.scrollIntoView({ block: "nearest" });
  }, [active]);

  const go = (r: SearchResult) => {
    setOpen(false);
    setQ("");
    input.current?.blur();
    onNavigate?.();
    router.navigate({ href: r.href });
  };

  return (
    <div className={cn("relative", className)}>
      <div
        className={cn(
          "flex items-center gap-2 rounded-lg border border-line bg-surface px-2.5 shadow-xs focus-within:border-accent focus-within:ring-2 focus-within:ring-accent/20",
          big ? "h-11" : "h-9",
        )}
      >
        <SearchIcon className="size-4 shrink-0 text-fg-subtle" aria-hidden />
        <input
          ref={input}
          data-docs-search
          value={q}
          onChange={(e) => {
            setQ(e.target.value);
            setOpen(true);
          }}
          onFocus={() => setOpen(true)}
          onBlur={() => setTimeout(() => setOpen(false), 150)}
          onKeyDown={(e) => {
            if (e.key === "ArrowDown") {
              e.preventDefault();
              setActive((a) => Math.min(a + 1, results.length - 1));
            } else if (e.key === "ArrowUp") {
              e.preventDefault();
              setActive((a) => Math.max(a - 1, 0));
            } else if (e.key === "Enter" && results[active]) {
              e.preventDefault();
              go(results[active]);
            } else if (e.key === "Escape") {
              if (q) setQ("");
              else input.current?.blur();
            }
          }}
          placeholder={big ? "Search the documentation" : "Search the docs"}
          aria-label="Search the documentation"
          role="combobox"
          aria-expanded={open && results.length > 0}
          aria-controls="docs-search-results"
          aria-activedescendant={results[active] ? `docs-result-${active}` : undefined}
          className={cn(
            "min-w-0 flex-1 bg-transparent text-fg outline-none placeholder:text-fg-subtle",
            big ? "text-[15px]" : "text-[13px]",
          )}
        />
        {q ? (
          <button
            type="button"
            onClick={() => {
              setQ("");
              input.current?.focus();
            }}
            className="rounded p-0.5 text-fg-subtle hover:text-fg"
            aria-label="Clear the search"
          >
            <X className="size-3.5" aria-hidden />
          </button>
        ) : (
          <kbd className="hidden sm:inline">/</kbd>
        )}
      </div>
      {open && q.trim() && (
        <div
          ref={list}
          id="docs-search-results"
          role="listbox"
          className={cn(
            "absolute top-full left-0 z-40 mt-1.5 max-h-[min(70vh,560px)] overflow-y-auto rounded-xl border border-line bg-surface p-1.5 shadow-2xl",
            big ? "w-full" : "w-[min(34rem,calc(100vw-2rem))]",
          )}
        >
          {results.length === 0 ? (
            <div className="px-3 py-6 text-center text-[13px] text-fg-muted">
              Nothing matches “{q.trim()}”.
            </div>
          ) : (
            results.map((r, i) => (
              <button
                type="button"
                key={r.href + i}
                id={`docs-result-${i}`}
                data-index={i}
                role="option"
                aria-selected={i === active}
                onMouseEnter={() => setActive(i)}
                onMouseDown={(e) => e.preventDefault()}
                onClick={() => go(r)}
                className={cn(
                  "block w-full rounded-lg px-3 py-2 text-left",
                  i === active ? "bg-accent-soft" : "hover:bg-surface-2",
                )}
              >
                <div className="flex items-center gap-1.5 text-[13px]">
                  <span className="font-semibold text-fg">{r.page.title}</span>
                  {r.heading && (
                    <span className="truncate text-fg-muted">› {r.heading.text}</span>
                  )}
                  <span className="ml-auto shrink-0 text-[11px] text-fg-subtle">
                    {sectionTitle.get(r.page.section) ?? r.page.section}
                  </span>
                  {i === active && (
                    <CornerDownLeft className="size-3.5 shrink-0 text-accent" aria-hidden />
                  )}
                </div>
                <div className="mt-0.5 line-clamp-2 text-[12.5px] leading-relaxed text-fg-muted">
                  <Marked text={r.snippet} marks={r.marks} />
                </div>
              </button>
            ))
          )}
          {results.length > 0 && (
            <div className="flex items-center gap-3 border-t border-line px-3 pt-2 pb-1 text-[11px] text-fg-subtle">
              <span>
                <kbd>↑</kbd> <kbd>↓</kbd> to move
              </span>
              <span>
                <kbd>Enter</kbd> to open
              </span>
              <span>
                <kbd>Esc</kbd> to clear
              </span>
            </div>
          )}
        </div>
      )}
    </div>
  );
}

function Marked({ text, marks }: { text: string; marks: [number, number][] }) {
  const out: React.ReactNode[] = [];
  let at = 0;
  marks.forEach(([a, b], i) => {
    if (a > at) out.push(text.slice(at, a));
    out.push(
      <mark key={i} className="rounded-sm bg-warn-soft text-fg">
        {text.slice(a, b)}
      </mark>,
    );
    at = b;
  });
  if (at < text.length) out.push(text.slice(at));
  return <>{out}</>;
}

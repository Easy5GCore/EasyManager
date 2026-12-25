import { useState, useSyncExternalStore, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { useRouter, useRouterState } from "@tanstack/react-router";
import { Check, Copy } from "lucide-react";
import { cn } from "@/lib/utils";
import type { Spec } from "@/lib/apidocs/types";

/** useApiSpec loads the OpenAPI document from the running server. */
export function useApiSpec() {
  return useQuery({
    queryKey: ["openapi-spec"],
    queryFn: async (): Promise<Spec> => {
      const r = await fetch("/api/v1/openapi.json", { credentials: "same-origin", cache: "no-store" });
      if (!r.ok) throw new Error(`Couldn't load the API description (HTTP ${r.status})`);
      return (await r.json()) as Spec;
    },
    staleTime: 5 * 60_000,
  });
}

/** apiBase is the absolute base URL of this EasyManager's API. */
export function apiBase(spec?: Spec): string {
  const path = spec?.servers?.[0]?.url ?? "/api/v1";
  return /^https?:/.test(path) ? path : `${window.location.origin}${path}`;
}

const methodTones: Record<string, string> = {
  GET: "bg-info-soft text-info",
  POST: "bg-ok-soft text-ok",
  PUT: "bg-warn-soft text-warn",
  PATCH: "bg-violet-soft text-violet",
  DELETE: "bg-err-soft text-err",
};

export function MethodBadge({ method, className }: { method: string; className?: string }) {
  return (
    <span
      className={cn(
        "mono inline-flex w-14 shrink-0 justify-center rounded px-1 py-0.5 text-[10.5px] font-semibold tracking-wide",
        methodTones[method] ?? "bg-neutral-soft text-fg-muted",
        className,
      )}
    >
      {method}
    </span>
  );
}

export function copyText(text: string): Promise<void> {
  if (navigator.clipboard?.writeText) return navigator.clipboard.writeText(text);
  // Plain-HTTP origins have no async clipboard.
  const ta = document.createElement("textarea");
  ta.value = text;
  ta.style.position = "fixed";
  ta.style.opacity = "0";
  document.body.appendChild(ta);
  ta.select();
  try {
    document.execCommand("copy");
  } finally {
    ta.remove();
  }
  return Promise.resolve();
}

export function CopyButton({ text, label = "Copy", className }: { text: string; label?: string; className?: string }) {
  const [done, setDone] = useState(false);
  return (
    <button
      type="button"
      onClick={() =>
        void copyText(text).then(() => {
          setDone(true);
          setTimeout(() => setDone(false), 1500);
        })
      }
      className={cn(
        "inline-flex h-6 shrink-0 items-center gap-1 rounded px-1.5 text-[11px] font-medium whitespace-nowrap text-fg-muted hover:bg-surface-3 hover:text-fg",
        className,
      )}
      aria-label={label}
    >
      {done ? <Check className="size-3.5 text-ok" aria-hidden /> : <Copy className="size-3.5" aria-hidden />}
      {done ? "Copied" : label}
    </button>
  );
}

export function CodeBlock({
  code,
  title,
  className,
  maxHeight = "max-h-96",
  actions,
}: {
  code: string;
  title?: ReactNode;
  className?: string;
  maxHeight?: string;
  actions?: ReactNode;
}) {
  return (
    <div className={cn("overflow-hidden rounded-md border border-line bg-surface-2", className)}>
      <div className="flex items-center justify-between gap-2 border-b border-line px-2.5 py-1">
        <span className="truncate text-[11px] font-medium text-fg-muted">{title}</span>
        <span className="flex items-center gap-1">
          {actions}
          <CopyButton text={code} />
        </span>
      </div>
      {/* Long lines wrap (breaking inside a long token only when needed) rather
          than hiding past the block's edge; Copy still copies the original. */}
      <pre className={cn("mono overflow-auto px-3 py-2 text-[12px] leading-5 whitespace-pre-wrap text-fg [overflow-wrap:anywhere]", maxHeight)}>
        {code}
      </pre>
    </div>
  );
}

/** Tabs is a small tab strip for code samples and responses. */
export function Tabs<T extends string>({
  value,
  onChange,
  options,
  className,
}: {
  value: T;
  onChange: (v: T) => void;
  options: { value: T; label: ReactNode }[];
  className?: string;
}) {
  return (
    <div role="tablist" className={cn("flex gap-1 border-b border-line", className)}>
      {options.map((o) => (
        <button
          key={o.value}
          role="tab"
          type="button"
          aria-selected={o.value === value}
          onClick={() => onChange(o.value)}
          className={cn(
            "-mb-px border-b-2 px-2.5 py-1.5 text-xs font-medium transition-colors",
            o.value === value ? "border-accent text-fg" : "border-transparent text-fg-muted hover:text-fg",
          )}
        >
          {o.label}
        </button>
      ))}
    </div>
  );
}

/** DocsSwitch moves between the guides and the API reference. */
export function DocsSwitch() {
  const router = useRouter();
  const pathname = useRouterState({ select: (s) => s.location.pathname });
  const inApi = pathname.startsWith("/docs/api");
  const item = (href: string, label: string, active: boolean) => (
    <a
      href={href}
      onClick={(e) => {
        if (e.metaKey || e.ctrlKey || e.shiftKey || e.button !== 0) return;
        e.preventDefault();
        void router.navigate({ href });
      }}
      aria-current={active ? "page" : undefined}
      className={cn(
        "inline-flex h-7 items-center rounded px-3 text-xs font-medium whitespace-nowrap transition-colors",
        active ? "bg-surface text-fg shadow-xs" : "text-fg-muted hover:text-fg",
      )}
    >
      {label}
    </a>
  );
  return (
    <nav aria-label="Documentation" className="inline-flex rounded-md border border-line bg-surface-2 p-0.5">
      {item("/docs", "Guides", !inApi)}
      {item("/docs/api", "API reference", inApi)}
    </nav>
  );
}

/* ---------- In-memory stores (never persisted) ---------- */

function store<T>(initial: T) {
  let value = initial;
  const subs = new Set<() => void>();
  return {
    get: () => value,
    set(v: T) {
      value = v;
      subs.forEach((f) => f());
    },
    subscribe(f: () => void) {
      subs.add(f);
      return () => {
        subs.delete(f);
      };
    },
  };
}

// A pasted API token lives only in this module: it is gone on reload and
// is never written to localStorage, sessionStorage or the URL.
const tokenStore = store("");

export function useApiToken(): [string, (v: string) => void] {
  const t = useSyncExternalStore(tokenStore.subscribe, tokenStore.get);
  return [t, tokenStore.set];
}

// The navigation's search and open groups survive moving between pages.
const navStore = store<{ q: string; open: string[] }>({ q: "", open: [] });

export function useNavState(): [{ q: string; open: string[] }, (v: { q: string; open: string[] }) => void] {
  const v = useSyncExternalStore(navStore.subscribe, navStore.get);
  return [v, navStore.set];
}

export interface HistoryEntry {
  id: number;
  opId: string;
  method: string;
  /** The path with parameters filled in. */
  path: string;
  pathParams: Record<string, string>;
  query: Record<string, string>;
  /** The request body with secret values masked. */
  body: string;
  status: number;
  ms: number;
  at: Date;
  viaToken: boolean;
}

// Recent try-it requests, newest first, in memory only.
const historyStore = store<HistoryEntry[]>([]);
let historySeq = 0;

export function useHistory(): HistoryEntry[] {
  return useSyncExternalStore(historyStore.subscribe, historyStore.get);
}

export function addHistory(e: Omit<HistoryEntry, "id">) {
  historyStore.set([{ ...e, id: ++historySeq }, ...historyStore.get()].slice(0, 25));
}

export function clearHistory() {
  historyStore.set([]);
}

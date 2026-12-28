import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { ArrowDown, Copy, Download, Regex, Search, X } from "lucide-react";
import { errorMessage } from "@/lib/api";
import { socket } from "@/lib/ws";
import { logsFetch } from "@/lib/logsapi";
import { useCluster } from "@/components/cluster/useCluster";
import {
  PRODUCTS,
  WINDOW,
  activeCount,
  addLive,
  addOlder,
  atBottom,
  chipTone,
  detailRows,
  emptyFilter,
  entryJSON,
  exportUrl,
  filterToTopic,
  fmtClock,
  fmtDay,
  isHistory,
  liveFrame,
  pageQuery,
  pausedLabel,
  rangePresets,
  rowText,
  severityName,
  severityOptions,
  severityShort,
  severityText,
  severityTone,
  sourceLabel,
  visibleRange,
  type Facets,
  type LogEntry,
  type LogFilter,
  type LogPage,
} from "@/lib/logs";
import { Badge, Button, Card, Dialog, Empty, ErrorBox, Input, Menu, MenuItem, Select, Spinner } from "@/components/ui";
import { cn } from "@/lib/utils";

const ROW_H = 22;
const PAGE = 300;

/** useRoles maps "ims-a" to "active" or "standby" from the cluster's pairs. */
function useRoles(): (e: LogEntry) => string | undefined {
  const c = useCluster();
  const map = useMemo(() => {
    const m = new Map<string, string>();
    for (const p of (c.data as { pairs?: { kind: string; active: string; paired: boolean }[] | null } | undefined)?.pairs ?? []) {
      if (!p.paired || !p.active) continue;
      for (const n of ["a", "b"]) m.set(`${p.kind}-${n}`, n === p.active ? "active" : "standby");
    }
    return m;
  }, [c.data]);
  return (e) => map.get(sourceLabel(e));
}

/** useDebounced follows a value after it has rested for ms. */
function useDebounced<T>(v: T, ms: number): T {
  const [d, setD] = useState(v);
  useEffect(() => {
    const t = setTimeout(() => setD(v), ms);
    return () => clearTimeout(t);
  }, [v, ms]);
  return d;
}

/** The Live tab: a log viewer that follows the merged stream and goes back in time. */
export function LiveTab() {
  const [draft, setDraft] = useState<LogFilter>(emptyFilter);
  const filter = useDebounced(draft, 350);
  const history = isHistory(filter);
  const roleOf = useRoles();
  const facets = useQuery({ queryKey: ["logs", "facets"], queryFn: () => logsFetch<Facets>("/logs/central/facets"), staleTime: 60_000, retry: false });

  const [lines, setLines] = useState<LogEntry[]>([]);
  const [older, setOlder] = useState<string | undefined>();
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<unknown>();
  const [skipped, setSkipped] = useState(0);
  const [paused, setPaused] = useState(0);
  const [following, setFollowing] = useState(true);
  const [open, setOpen] = useState<LogEntry | undefined>();
  const [live, setLive] = useState(true);
  const [truncated, setTruncated] = useState(false);

  const box = useRef<HTMLDivElement>(null);
  const followRef = useRef(true);
  const prepend = useRef(0);
  const gen = useRef(0);
  const [scroll, setScroll] = useState({ top: 0, h: 480 });

  const setFollow = useCallback((v: boolean) => {
    followRef.current = v;
    setFollowing(v);
    if (v) setPaused(0);
  }, []);

  // Load the newest page whenever the filter changes.
  useEffect(() => {
    const g = ++gen.current;
    setLoading(true);
    setError(undefined);
    setSkipped(0);
    setFollow(true);
    logsFetch<LogPage>("/logs/central?" + pageQuery(filter, { limit: PAGE }))
      .then((p) => {
        if (g !== gen.current) return;
        setLines(p.entries ?? []);
        setOlder(p.older_cursor);
        setTruncated(!!p.truncated);
      })
      .catch((e) => g === gen.current && setError(e))
      .finally(() => g === gen.current && setLoading(false));
  }, [filter, setFollow]);

  // The live topic, with the same filter (no range).
  const topic = filterToTopic(filter);
  useEffect(() => {
    if (history || !live) return;
    return socket.subscribe(topic, (ev) => {
      const f = liveFrame(ev.data);
      if (f.skipped) setSkipped((n) => n + f.skipped);
      if (!f.lines.length) return;
      setLines((cur) => addLive(cur, f.lines).lines);
      if (!followRef.current) setPaused((n) => n + f.lines.length);
    });
  }, [topic, history, live]);

  // Follow the end; keep the view still when older lines are added above.
  useLayoutEffect(() => {
    const el = box.current;
    if (!el) return;
    if (prepend.current) {
      el.scrollTop += prepend.current * ROW_H;
      prepend.current = 0;
    } else if (followRef.current) {
      el.scrollTop = el.scrollHeight;
    }
  }, [lines]);

  useEffect(() => {
    const el = box.current;
    if (!el) return;
    const ro = new ResizeObserver(() => setScroll((s) => ({ ...s, h: el.clientHeight })));
    ro.observe(el);
    return () => ro.disconnect();
  }, []);

  const loadOlder = useCallback(() => {
    if (!older || loading) return;
    const g = gen.current;
    setLoading(true);
    logsFetch<LogPage>("/logs/central?" + pageQuery(filter, { limit: PAGE, before: older }))
      .then((p) => {
        if (g !== gen.current) return;
        const got = p.entries ?? [];
        prepend.current = got.length;
        setLines((cur) => addOlder(cur, got));
        setOlder(p.older_cursor);
      })
      .catch((e) => toast.error(errorMessage(e)))
      .finally(() => setLoading(false));
  }, [older, loading, filter]);

  function onScroll() {
    const el = box.current;
    if (!el) return;
    setScroll({ top: el.scrollTop, h: el.clientHeight });
    const end = atBottom(el.scrollTop, el.clientHeight, el.scrollHeight);
    if (end !== followRef.current && !(prepend.current && end)) setFollow(end);
    if (el.scrollTop < ROW_H * 6) loadOlder();
  }

  function toEnd() {
    const el = box.current;
    if (el) el.scrollTop = el.scrollHeight;
    setFollow(true);
  }

  const { from, to } = visibleRange(scroll.top, scroll.h, ROW_H, lines.length);
  const set = (p: Partial<LogFilter>) => setDraft((d) => ({ ...d, ...p }));
  const multiDay = lines.length > 1 && fmtDay(lines[0].time) !== fmtDay(lines[lines.length - 1].time);

  return (
    <div className="space-y-3">
      <FilterBar f={draft} set={set} clear={() => setDraft(emptyFilter)} history={history} facets={facets.data} />
      <Card className="overflow-hidden">
        <div className="flex flex-wrap items-center justify-between gap-2 border-b border-line px-4 py-2">
          <div className="flex flex-wrap items-center gap-2 text-xs text-fg-muted">
            {history ? <Badge tone="violet">History</Badge> : <Badge tone={live ? "ok" : "neutral"}>{live ? "Live" : "Stopped"}</Badge>}
            <span>Lines: {lines.length.toLocaleString("en-US")}{lines.length >= WINDOW ? ` (the newest ${WINDOW.toLocaleString("en-US")} are kept)` : ""}</span>
            {skipped > 0 && <Badge tone="warn">Skipped: {skipped.toLocaleString("en-US")} (too fast to show)</Badge>}
            {loading && <Spinner />}
          </div>
          <div className="flex items-center gap-2">
            {!history && (
              <Button size="sm" onClick={() => setLive(!live)}>
                {live ? "Stop Live Updates" : "Resume Live Updates"}
              </Button>
            )}
            <Menu
              trigger={
                <Button size="sm">
                  <Download className="size-3.5" /> Export
                </Button>
              }
            >
              <MenuItem onSelect={() => window.open(exportUrl(filter, "jsonl"), "_blank")}>JSON Lines</MenuItem>
              <MenuItem onSelect={() => window.open(exportUrl(filter, "syslog"), "_blank")}>Syslog Text</MenuItem>
            </Menu>
          </div>
        </div>
        <ErrorBox error={error} className="m-3" />
        {truncated && <p className="border-b border-line px-4 py-1.5 text-xs text-warn">The search stopped at its limit before the page was full. Narrow the filter or the time range.</p>}
        <div className="relative">
          <div
            ref={box}
            onScroll={onScroll}
            className="mono h-[calc(100dvh-26rem)] min-h-80 overflow-auto bg-surface-2 text-[12px]"
            role="log"
            aria-live="off"
          >
            {lines.length === 0 && !loading && !error ? (
              <Empty icon={<Search className="size-6" />} title="No Log Lines">
                {history || activeCount(filter) ? "Nothing matches this filter and range." : "Nothing has arrived yet. New lines show here the moment they are shipped."}
              </Empty>
            ) : (
              <div style={{ height: lines.length * ROW_H, position: "relative" }}>
                {older && (
                  <button className="absolute top-0 right-3 z-10 text-[11px] text-accent hover:underline" onClick={loadOlder}>
                    Load Older
                  </button>
                )}
                <div style={{ position: "absolute", top: from * ROW_H, left: 0, right: 0 }}>
                  {lines.slice(from, to).map((e) => (
                    <Row key={e.id} e={e} role={roleOf(e)} day={multiDay} onOpen={() => setOpen(e)} />
                  ))}
                </div>
              </div>
            )}
          </div>
          {!following && (
            <button
              onClick={toEnd}
              className="absolute bottom-3 left-1/2 flex -translate-x-1/2 items-center gap-1.5 rounded-full border border-accent bg-accent px-3 py-1 text-xs font-medium text-accent-fg shadow-md hover:bg-accent-strong"
            >
              <ArrowDown className="size-3.5" />
              {history ? "Jump to Newest" : paused > 0 ? pausedLabel(paused) : "Paused"}
            </button>
          )}
        </div>
      </Card>
      {open && <Details e={open} role={roleOf(open)} onClose={() => setOpen(undefined)} />}
    </div>
  );
}

function Row({ e, role, day, onOpen }: { e: LogEntry; role?: string; day: boolean; onOpen: () => void }) {
  return (
    <div
      onClick={onOpen}
      title={rowText(e)}
      className={cn("flex cursor-pointer items-center gap-2 px-3 whitespace-nowrap hover:bg-surface-3", severityText(e.priority))}
      style={{ height: ROW_H }}
    >
      <span className="w-[5.5rem] shrink-0 text-fg-muted" title={e.time}>
        {day && <span className="mr-1 text-fg-subtle">{fmtDay(e.time).slice(5)}</span>}
        {fmtClock(e.time)}
      </span>
      <Badge tone={chipTone(role)} className="w-24 shrink-0 justify-center overflow-hidden px-1 py-0 text-[11px]">
        {sourceLabel(e)}
      </Badge>
      <span className="w-32 shrink-0 truncate text-fg-muted">{e.unit || e.function || ""}</span>
      <span className={cn("w-9 shrink-0 text-[11px] font-semibold")}>{severityShort(e.priority)}</span>
      <span className="min-w-0 flex-1 truncate text-fg">{e.message}</span>
    </div>
  );
}

function Details({ e, role, onClose }: { e: LogEntry; role?: string; onClose: () => void }) {
  const copy = (t: string) => navigator.clipboard.writeText(t).then(() => toast.success("Copied"), () => toast.error("Copy failed"));
  return (
    <Dialog
      open
      wide
      onOpenChange={(v) => !v && onClose()}
      title="Log Line"
      footer={
        <>
          <Button onClick={() => copy(rowText(e))}>
            <Copy className="size-3.5" /> Copy Line
          </Button>
          <Button onClick={() => copy(entryJSON(e))}>
            <Copy className="size-3.5" /> Copy as JSON
          </Button>
          <Button variant="primary" onClick={onClose}>
            Close
          </Button>
        </>
      }
    >
      <div className="space-y-3">
        <div className="flex flex-wrap items-center gap-2">
          <Badge tone={chipTone(role)}>{sourceLabel(e)}</Badge>
          {role && <Badge tone={chipTone(role)}>{role === "active" ? "Active" : "Standby"}</Badge>}
          <Badge tone={severityTone(e.priority)}>{severityName(e.priority)}</Badge>
        </div>
        <pre className="mono max-h-56 overflow-auto rounded-md border border-line bg-surface-2 p-3 text-[12px] break-words whitespace-pre-wrap">{e.message}</pre>
        <dl className="grid grid-cols-[9rem_1fr] gap-x-3 gap-y-1 text-sm">
          {detailRows(e).map(([k, v]) => (
            <div key={k} className="contents">
              <dt className="text-fg-muted">{k}:</dt>
              <dd className="mono min-w-0 text-[12px] break-words">{v}</dd>
            </div>
          ))}
          <dt className="text-fg-muted">Entry ID:</dt>
          <dd className="mono min-w-0 text-[12px] break-all">{e.id}</dd>
        </dl>
      </div>
    </Dialog>
  );
}

function FilterBar({ f, set, clear, history, facets }: { facets?: Facets; f: LogFilter; set: (p: Partial<LogFilter>) => void; clear: () => void; history: boolean }) {
  const range = rangePresets.some((r) => r.value === f.since) && !f.until ? f.since : f.since || f.until ? "custom" : "";
  return (
    <Card className="space-y-3 p-3">
      <div className="flex flex-wrap items-center gap-1.5">
        <span className="text-xs font-medium text-fg-muted">Product:</span>
        {PRODUCTS.map((p) => {
          const on = f.products.includes(p.value);
          return (
            <button
              key={p.value}
              onClick={() => set({ products: on ? f.products.filter((x) => x !== p.value) : [...f.products, p.value] })}
              className={cn(
                "rounded-full border px-2.5 py-0.5 text-xs font-medium transition-colors",
                on ? "border-accent bg-accent-soft text-accent" : "border-line text-fg-muted hover:text-fg",
              )}
            >
              {p.label}
            </button>
          );
        })}
        {(f.products.length > 0 || activeCount(f) > 0) && (
          <Button size="sm" variant="ghost" onClick={clear}>
            <X className="size-3.5" /> Clear Filters
          </Button>
        )}
      </div>
      <div className="grid gap-2 md:grid-cols-3 xl:grid-cols-6">
        <Select aria-label="Node" value={f.node} onChange={(e) => set({ node: e.target.value })}>
          <option value="">Node: Any</option>
          <option value="a">Node: A</option>
          <option value="b">Node: B</option>
        </Select>
        <Input aria-label="Unit" placeholder="Unit (kamailio)" list="logs-units" value={f.unit} onChange={(e) => set({ unit: e.target.value })} />
        <Input aria-label="Function" placeholder="Function (pcscf)" list="logs-functions" value={f.fn} onChange={(e) => set({ fn: e.target.value })} />
        <datalist id="logs-units">{(facets?.units ?? []).map((u) => <option key={u} value={u} />)}</datalist>
        <datalist id="logs-functions">{(facets?.functions ?? []).map((u) => <option key={u} value={u} />)}</datalist>
        <Select aria-label="Severity" value={f.prio} onChange={(e) => set({ prio: e.target.value })}>
          {severityOptions.map((o) => (
            <option key={o.value} value={o.value}>
              {o.value ? `Severity: ${o.label}` : "Severity: Everything"}
            </option>
          ))}
        </Select>
        <div className="flex gap-1 md:col-span-2">
          <Input aria-label="Text" placeholder={f.re ? "Regular expression" : "Search text"} value={f.q} onChange={(e) => set({ q: e.target.value })} />
          <Button size="icon" variant={f.re ? "primary" : "secondary"} title="Treat the text as a regular expression" aria-pressed={f.re} onClick={() => set({ re: !f.re })}>
            <Regex className="size-4" />
          </Button>
        </div>
      </div>
      <div className="grid gap-2 md:grid-cols-3 xl:grid-cols-6">
        <Input aria-label="Call-ID" placeholder="Call-ID" value={f.callid} onChange={(e) => set({ callid: e.target.value })} />
        <Input aria-label="Subscriber" placeholder="Subscriber (IMSI, MSISDN)" value={f.sub} onChange={(e) => set({ sub: e.target.value })} />
        <Input aria-label="IP Address" placeholder="IP Address" value={f.ip} onChange={(e) => set({ ip: e.target.value })} />
        <Select
          aria-label="Time Range"
          value={range}
          onChange={(e) => {
            const v = e.target.value;
            if (!v) set({ since: "", until: "" });
            else if (v === "custom") set({ since: new Date(Date.now() - 3600_000).toISOString(), until: "" });
            else set({ since: v, until: "" });
          }}
        >
          <option value="">Time: Live</option>
          {rangePresets.map((r) => (
            <option key={r.value} value={r.value}>
              Time: {r.label}
            </option>
          ))}
          <option value="custom">Time: Custom Range</option>
        </Select>
        {range === "custom" && (
          <>
            <Input aria-label="From" type="datetime-local" value={isoToLocal(f.since)} onChange={(e) => set({ since: localToIso(e.target.value) })} />
            <Input aria-label="To" type="datetime-local" value={isoToLocal(f.until)} onChange={(e) => set({ until: localToIso(e.target.value) })} />
          </>
        )}
      </div>
      {history && <p className="text-xs text-fg-muted">History: scroll up to go further back. Live updates are off until Time is set back to Live.</p>}
    </Card>
  );
}

function isoToLocal(iso: string): string {
  const d = new Date(iso);
  if (!iso || isNaN(d.getTime())) return "";
  const p = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}T${p(d.getHours())}:${p(d.getMinutes())}`;
}
function localToIso(v: string): string {
  const d = new Date(v);
  return v && !isNaN(d.getTime()) ? d.toISOString() : "";
}


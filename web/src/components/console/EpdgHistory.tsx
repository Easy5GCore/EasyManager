// The ePDG History page: which node and SWu address held each phone (Sessions), each call with who called whom and how
// it ended (Calls, matched with EasyIMS's call records), every bucket event (Moves), and one subscriber's timeline.
// EasyManager pulls both nodes' event feeds every second and keeps them in its own database; new rows arrive on the
// websocket topic epdg-history:rows. Filters, paging and a CSV download are on every list.
import { useEffect, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { Download, History as HistoryIcon, Search } from "lucide-react";
import { api, unwrap } from "@/lib/api";
import { socket } from "@/lib/ws";
import { useSocketUp } from "@/lib/useSocketUp";
import { useCan } from "@/lib/auth";
import { CLUSTER_CONTROL } from "@/lib/permissions";
import { ageWords } from "@/lib/cluster";
import { useNow } from "@/components/cluster/useCluster";
import {
  EMPTY_FILTER, causeWords, correlationWords, exportUrl, feedWords, gapLost, lengthWords, mbWords, moveWords, normCall, normList, normMove, normSession, normStatus, normTimeline, queryOf,
  resultWords, timelineLanes, type HFilter, type HStatus,
} from "@/lib/epdghistory";
import { Badge, Button, Card, CardHeader, Empty, ErrorBox, Field, Input, Segmented, Spinner, Table, Td, Th } from "@/components/ui";

type Tab = "sessions" | "calls" | "moves" | "timeline";
const PAGE = 50;
const root = ["epdg-history"];

function useHistoryPush() {
  const qc = useQueryClient();
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null);
  useEffect(() => {
    const off = socket.subscribe("epdg-history:rows", () => {
      if (timer.current) return;
      timer.current = setTimeout(() => {
        timer.current = null;
        void qc.invalidateQueries({ queryKey: root });
      }, 500);
    });
    return () => {
      off();
      if (timer.current) clearTimeout(timer.current);
    };
  }, [qc]);
}

export function HistoryPage() {
  const [tab, setTab] = useState<Tab>("sessions");
  const [f, setF] = useState<HFilter>(EMPTY_FILTER);
  const [applied, setApplied] = useState<HFilter>(EMPTY_FILTER);
  const [offset, setOffset] = useState(0);
  const [who, setWho] = useState<{ imsi: string; msisdn: string }>({ imsi: "", msisdn: "" });
  useHistoryPush();
  const showTimeline = (imsi: string) => {
    setWho({ imsi, msisdn: "" });
    setTab("timeline");
  };
  return (
    <div className="space-y-4" data-testid="epdg-history">
      <div className="flex justify-center">
        <Segmented
          value={tab}
          onChange={(t) => {
            setTab(t);
            setOffset(0);
          }}
          options={[{ value: "sessions", label: "Sessions" }, { value: "calls", label: "Calls" }, { value: "moves", label: "Moves" }, { value: "timeline", label: "Timeline" }]}
        />
      </div>
      {tab !== "timeline" && (
        <FilterBar
          tab={tab}
          f={f}
          setF={setF}
          onApply={() => {
            setApplied(f);
            setOffset(0);
          }}
          onClear={() => {
            setF(EMPTY_FILTER);
            setApplied(EMPTY_FILTER);
            setOffset(0);
          }}
        />
      )}
      {tab === "sessions" && <SessionsList f={applied} offset={offset} setOffset={setOffset} onWho={showTimeline} />}
      {tab === "calls" && <CallsList f={applied} offset={offset} setOffset={setOffset} onWho={showTimeline} />}
      {tab === "moves" && <MovesList f={applied} offset={offset} setOffset={setOffset} />}
      {tab === "timeline" && <TimelineView who={who} setWho={setWho} />}
      <StoragePanel />
    </div>
  );
}

function FilterBar({ tab, f, setF, onApply, onClear }: { tab: Exclude<Tab, "timeline">; f: HFilter; setF: (f: HFilter) => void; onApply: () => void; onClear: () => void }) {
  const set = (p: Partial<HFilter>) => setF({ ...f, ...p });
  const key = (e: React.KeyboardEvent) => e.key === "Enter" && onApply();
  return (
    <Card>
      <div className="grid gap-3 px-4 py-3 md:grid-cols-3 lg:grid-cols-4" onKeyDown={key}>
        {tab !== "moves" && (
          <>
            <Field label="IMSI">
              <Input className="mono" value={f.imsi} onChange={(e) => set({ imsi: e.target.value })} placeholder="001010000000001" />
            </Field>
            <Field label="MSISDN">
              <Input className="mono" value={f.msisdn} onChange={(e) => set({ msisdn: e.target.value })} placeholder="15550100" />
            </Field>
          </>
        )}
        <Field label="Node">
          <select className="w-full rounded-md border border-line bg-surface px-2 py-1.5 text-sm" value={f.node} onChange={(e) => set({ node: e.target.value })} aria-label="Node">
            <option value="">Both Nodes</option>
            <option value="a">Node A</option>
            <option value="b">Node B</option>
          </select>
        </Field>
        <Field label="Address">
          <Input className="mono" value={f.address} onChange={(e) => set({ address: e.target.value })} placeholder="192.0.2.30" />
        </Field>
        <Field label="From">
          <Input type="datetime-local" value={f.from} onChange={(e) => set({ from: e.target.value })} />
        </Field>
        <Field label="To">
          <Input type="datetime-local" value={f.to} onChange={(e) => set({ to: e.target.value })} />
        </Field>
        {tab === "calls" && (
          <Field label="Result">
            <select className="w-full rounded-md border border-line bg-surface px-2 py-1.5 text-sm" value={f.result} onChange={(e) => set({ result: e.target.value })} aria-label="Result">
              <option value="">Any Result</option>
              {["answered", "busy", "no_answer", "cancelled", "declined", "unreachable", "failed"].map((r) => (
                <option key={r} value={r}>{resultWords(r).word}</option>
              ))}
            </select>
          </Field>
        )}
        {tab === "moves" && (
          <>
            <Field label="Type">
              <select className="w-full rounded-md border border-line bg-surface px-2 py-1.5 text-sm" value={f.type} onChange={(e) => set({ type: e.target.value })} aria-label="Type">
                <option value="">Any Type</option>
                {["bucket_adopt", "bucket_release", "bucket_move", "conflict", "pinned", "weight_change", "gap"].map((t) => (
                  <option key={t} value={t}>{moveWords({ id: 0, at: "", node: "", type: t, address: "", from: "", to: "", reason: "", released: 0, skipped_calls: 0, duration_ms: 0, detail: "" })}</option>
                ))}
              </select>
            </Field>
            <Field label="Reason">
              <select className="w-full rounded-md border border-line bg-surface px-2 py-1.5 text-sm" value={f.reason} onChange={(e) => set({ reason: e.target.value })} aria-label="Reason">
                <option value="">Any Reason</option>
                {["handback", "operator", "drain", "failover", "restart", "rebalance"].map((r) => (
                  <option key={r} value={r}>{r === "handback" ? "Hand Back" : r[0].toUpperCase() + r.slice(1)}</option>
                ))}
              </select>
            </Field>
          </>
        )}
        {tab !== "moves" && (
          <label className="flex items-end gap-2 pb-2 text-sm">
            <input type="checkbox" checked={f.open} onChange={(e) => set({ open: e.target.checked })} /> {tab === "sessions" ? "Only Tunnels Up Now" : "Only Calls In Progress"}
          </label>
        )}
      </div>
      <div className="flex flex-wrap items-center justify-end gap-2 border-t border-line px-4 py-2">
        <Button onClick={onClear}>Clear</Button>
        <a href={exportUrl(tab, { ...f, from: f.from, to: f.to })} download>
          <Button type="button"><Download className="size-4" /> Download CSV</Button>
        </a>
        <Button variant="primary" onClick={onApply}><Search className="size-4" /> Search</Button>
      </div>
    </Card>
  );
}

function useList<T>(tab: "sessions" | "calls" | "moves", f: HFilter, offset: number, norm: (x: unknown) => T) {
  const up = useSocketUp();
  const query = queryOf(tab, f, offset, PAGE);
  return useQuery({
    queryKey: [...root, tab, query],
    queryFn: async () => normList(await unwrap(api.GET(`/epdg/history/${tab}` as "/epdg/history/sessions", { params: { query: query as never } })), norm),
    refetchInterval: up ? false : 5000,
    placeholderData: (p) => p,
    retry: false,
  });
}

function Pager({ total, offset, setOffset, shown }: { total: number; offset: number; setOffset: (n: number) => void; shown: number }) {
  return (
    <div className="flex items-center justify-between border-t border-line px-4 py-2 text-[13px] text-fg-muted">
      <span>{total === 0 ? "No Rows" : `Rows ${offset + 1} to ${offset + shown} of ${total}`}</span>
      <span className="flex gap-2">
        <Button disabled={offset === 0} onClick={() => setOffset(Math.max(0, offset - PAGE))}>Newer</Button>
        <Button disabled={offset + shown >= total} onClick={() => setOffset(offset + PAGE)}>Older</Button>
      </span>
    </div>
  );
}

const when = (iso: string) => (iso ? new Date(iso).toLocaleString() : "");
const who = (imsi: string, msisdn: string) => (msisdn ? `${msisdn} (${imsi})` : imsi);

function ImsiLink({ imsi, msisdn, onWho }: { imsi: string; msisdn: string; onWho: (imsi: string) => void }) {
  return (
    <button className="mono text-left text-accent hover:underline" onClick={() => onWho(imsi)} title="Show this subscriber's timeline">
      {who(imsi, msisdn)}
    </button>
  );
}

function SessionsList({ f, offset, setOffset, onWho }: { f: HFilter; offset: number; setOffset: (n: number) => void; onWho: (imsi: string) => void }) {
  const q = useList("sessions", f, offset, normSession);
  const rows = q.data?.items ?? [];
  return (
    <Card>
      <CardHeader title="Sessions" description="One row per tunnel: the node and the SWu address the phone connected to, from the tunnel's start to its end." />
      <ErrorBox error={q.error ?? undefined} />
      {q.isLoading ? <Spinner className="m-6" /> : rows.length === 0 ? (
        <Empty icon={<HistoryIcon className="size-6" />} title="No Sessions">No tunnel matches. The history starts when EasyManager first reads the nodes' event feeds.</Empty>
      ) : (
        <Table>
          <thead>
            <tr><Th>Started</Th><Th>Ended</Th><Th>Length</Th><Th>Subscriber</Th><Th>Node</Th><Th>Address</Th><Th>Inner IP</Th><Th>Result</Th></tr>
          </thead>
          <tbody>
            {rows.map((s) => (
              <tr key={s.id}>
                <Td>{when(s.up_at)}</Td>
                <Td>{s.down_at ? when(s.down_at) : <Badge tone="ok">Up</Badge>}</Td>
                <Td>{lengthWords(s.duration_s)}</Td>
                <Td><ImsiLink imsi={s.imsi} msisdn={s.msisdn} onWho={onWho} /></Td>
                <Td><Badge tone={s.node === "a" ? "accent" : "info"}>Node {s.node.toUpperCase()}</Badge></Td>
                <Td className="mono">{s.address}</Td>
                <Td className="mono">{s.inner_ip}</Td>
                <Td>{causeWords(s.cause, s.inferred)}</Td>
              </tr>
            ))}
          </tbody>
        </Table>
      )}
      <Pager total={q.data?.total ?? 0} offset={offset} setOffset={setOffset} shown={rows.length} />
    </Card>
  );
}

function CallsList({ f, offset, setOffset, onWho }: { f: HFilter; offset: number; setOffset: (n: number) => void; onWho: (imsi: string) => void }) {
  const q = useList("calls", f, offset, normCall);
  const rows = q.data?.items ?? [];
  return (
    <Card>
      <CardHeader title="Calls" description="One row per voice or video bearer, with who called whom and how it ended from EasyIMS's call record. A call runs on the node that holds the phone's tunnel." />
      <ErrorBox error={q.error ?? undefined} />
      {q.isLoading ? <Spinner className="m-6" /> : rows.length === 0 ? (
        <Empty icon={<HistoryIcon className="size-6" />} title="No Calls">No call matches.</Empty>
      ) : (
        <Table>
          <thead>
            <tr><Th>Started</Th><Th>Length</Th><Th>Kind</Th><Th>Subscriber</Th><Th>From</Th><Th>To</Th><Th>Result</Th><Th>Node</Th><Th>Address</Th></tr>
          </thead>
          <tbody>
            {rows.map((c) => {
              const r = resultWords(c.result);
              const k = correlationWords(c.correlated);
              return (
                <tr key={c.id}>
                  <Td>{when(c.start_at)}</Td>
                  <Td>{c.end_at ? lengthWords(c.duration_s) : <Badge tone="ok">In Progress</Badge>}</Td>
                  <Td title={c.detected === "media" ? "Found by its media: the call ran on the default bearer (Wi-Fi QoS off in EasyIMS)" : `QCI ${c.qci} bearer`}>
                    {c.kind === "video" ? "Video" : "Voice"}
                    {c.detected === "media" && <span className="text-fg-muted"> (No Bearer)</span>}
                  </Td>
                  <Td><ImsiLink imsi={c.imsi} msisdn={c.msisdn} onWho={onWho} /></Td>
                  <Td className="mono">{c.from}</Td>
                  <Td className="mono">{c.to}</Td>
                  <Td>{c.result ? <Badge tone={r.tone}>{r.word}</Badge> : c.end_at ? <Badge tone={k.tone}>{k.word}</Badge> : ""}</Td>
                  <Td><Badge tone={c.node === "a" ? "accent" : "info"}>Node {c.node.toUpperCase()}</Badge></Td>
                  <Td className="mono">{c.address}</Td>
                </tr>
              );
            })}
          </tbody>
        </Table>
      )}
      <Pager total={q.data?.total ?? 0} offset={offset} setOffset={setOffset} shown={rows.length} />
    </Card>
  );
}

function MovesList({ f, offset, setOffset }: { f: HFilter; offset: number; setOffset: (n: number) => void }) {
  const q = useList("moves", f, offset, normMove);
  const rows = q.data?.items ?? [];
  return (
    <Card>
      <CardHeader title="Moves" description="Every bucket event the controllers report: adopt, release, move, conflict, pin and weight change. A gap row says a node's ring overwrote events before they were read." />
      <ErrorBox error={q.error ?? undefined} />
      {q.isLoading ? <Spinner className="m-6" /> : rows.length === 0 ? (
        <Empty icon={<HistoryIcon className="size-6" />} title="No Moves">No bucket event matches.</Empty>
      ) : (
        <Table>
          <thead>
            <tr><Th>When</Th><Th>Event</Th><Th>Address</Th><Th>Reported By</Th><Th>Tunnels Released</Th><Th>Calls Skipped</Th><Th>Took</Th></tr>
          </thead>
          <tbody>
            {rows.map((m) => (
              <tr key={m.id}>
                <Td>{when(m.at)}</Td>
                <Td>{m.type === "gap" ? <Badge tone="warn">{`Node ${m.node.toUpperCase()}: ${gapLost(m)} Events Lost`}</Badge> : moveWords(m)}</Td>
                <Td className="mono">{m.address}</Td>
                <Td>Node {m.node.toUpperCase()}</Td>
                <Td>{m.type === "bucket_move" ? m.released : ""}</Td>
                <Td>{m.skipped_calls || ""}</Td>
                <Td>{m.duration_ms ? `${m.duration_ms} ms` : ""}</Td>
              </tr>
            ))}
          </tbody>
        </Table>
      )}
      <Pager total={q.data?.total ?? 0} offset={offset} setOffset={setOffset} shown={rows.length} />
    </Card>
  );
}

const RANGES: { label: string; hours: number }[] = [{ label: "Last Hour", hours: 1 }, { label: "Last 24 Hours", hours: 24 }, { label: "Last 7 Days", hours: 168 }];

function TimelineView({ who: w, setWho }: { who: { imsi: string; msisdn: string }; setWho: (w: { imsi: string; msisdn: string }) => void }) {
  const [draft, setDraft] = useState(w);
  const [hours, setHours] = useState(24);
  const now = useNow();
  useEffect(() => setDraft(w), [w]);
  const ready = !!(w.imsi || w.msisdn);
  const q = useQuery({
    queryKey: [...root, "timeline", w, hours],
    enabled: ready,
    queryFn: async () => {
      const to = new Date();
      const query: Record<string, string> = { from: new Date(to.getTime() - hours * 3600e3).toISOString(), to: new Date(to.getTime() + 60e3).toISOString() };
      if (w.imsi) query.imsi = w.imsi;
      else query.msisdn = w.msisdn;
      return normTimeline(await unwrap(api.GET("/epdg/history/timeline", { params: { query: query as never } })));
    },
    retry: false,
    refetchInterval: 5000,
  });
  const lanes = q.data ? timelineLanes(q.data, now) : [];
  return (
    <Card>
      <CardHeader title="Subscriber Timeline" description="Which node and SWu address held the phone, and when it was on a call. Each bar is one tunnel; the marks inside are calls." />
      <div className="flex flex-wrap items-end gap-3 px-4 py-3" onKeyDown={(e) => e.key === "Enter" && setWho({ imsi: draft.imsi.trim(), msisdn: draft.msisdn.trim() })}>
        <Field label="IMSI"><Input className="mono" value={draft.imsi} onChange={(e) => setDraft({ imsi: e.target.value, msisdn: "" })} placeholder="001010000000001" /></Field>
        <Field label="Or MSISDN"><Input className="mono" value={draft.msisdn} onChange={(e) => setDraft({ imsi: "", msisdn: e.target.value })} placeholder="15550100" /></Field>
        <Segmented value={String(hours)} onChange={(v) => setHours(Number(v))} options={RANGES.map((r) => ({ value: String(r.hours), label: r.label }))} />
        <Button variant="primary" onClick={() => setWho({ imsi: draft.imsi.trim(), msisdn: draft.msisdn.trim() })}><Search className="size-4" /> Show</Button>
      </div>
      <ErrorBox error={q.error ?? undefined} />
      {!ready && <Empty icon={<HistoryIcon className="size-6" />} title="Pick a Subscriber">Type an IMSI or MSISDN, or choose a subscriber in Sessions or Calls.</Empty>}
      {q.isLoading && ready && <Spinner className="m-6" />}
      {q.data && (
        <div className="space-y-3 px-4 pb-4" data-testid="timeline">
          <p className="text-[13px] text-fg-muted">{who(q.data.imsi, q.data.msisdn)}: {q.data.sessions.length} {q.data.sessions.length === 1 ? "Tunnel" : "Tunnels"}, {q.data.calls.length} {q.data.calls.length === 1 ? "Call" : "Calls"}</p>
          {lanes.length === 0 && <p className="text-sm text-fg-muted">This subscriber had no tunnel on the ePDG in this period.</p>}
          {lanes.map((l) => (
            <div key={l.node} className="flex items-center gap-3">
              <span className="w-16 shrink-0 text-[13px] font-medium">Node {l.node.toUpperCase()}</span>
              <div className="relative h-8 flex-1 rounded-md bg-surface-3" role="img" aria-label={`Node ${l.node.toUpperCase()} timeline`}>
                {l.sessions.map((s, i) => (
                  <div key={i} className={`absolute inset-y-1 rounded ${l.node === "a" ? "bg-accent/60" : "bg-info/60"} ${s.inferred ? "opacity-60" : ""}`} style={{ left: `${s.left}%`, width: `${s.width}%` }} title={s.title} />
                ))}
                {l.calls.map((c, i) => (
                  <div key={`c${i}`} className="absolute inset-y-2.5 rounded bg-ok" style={{ left: `${c.left}%`, width: `${c.width}%` }} title={c.title} />
                ))}
              </div>
            </div>
          ))}
          <div className="flex justify-between pl-[76px] text-xs text-fg-muted"><span>{when(q.data.from)}</span><span>{when(q.data.to)}</span></div>
          <div className="flex flex-wrap gap-x-5 gap-y-1 pl-[76px] text-xs text-fg-muted">
            <span><span className="mr-1 inline-block size-2 rounded-full bg-accent" />Node A Tunnel</span>
            <span><span className="mr-1 inline-block size-2 rounded-full bg-info" />Node B Tunnel</span>
            <span><span className="mr-1 inline-block size-2 rounded-full bg-ok" />Call</span>
          </div>
          {q.data.sessions.length > 0 && (
            <Table>
              <thead><tr><Th>Started</Th><Th>Ended</Th><Th>Node</Th><Th>Address</Th><Th>Result</Th></tr></thead>
              <tbody>
                {q.data.sessions.map((s) => (
                  <tr key={s.id}><Td>{when(s.up_at)}</Td><Td>{s.down_at ? when(s.down_at) : <Badge tone="ok">Up</Badge>}</Td><Td>Node {s.node.toUpperCase()}</Td><Td className="mono">{s.address}</Td><Td>{causeWords(s.cause, s.inferred)}</Td></tr>
                ))}
              </tbody>
            </Table>
          )}
        </div>
      )}
    </Card>
  );
}

function StoragePanel() {
  const can = useCan()(CLUSTER_CONTROL);
  const qc = useQueryClient();
  const now = useNow();
  const q = useQuery({ queryKey: [...root, "status"], queryFn: async (): Promise<HStatus> => normStatus(await unwrap(api.GET("/epdg/history/status"))), refetchInterval: 5000, retry: false });
  const [mb, setMb] = useState("");
  const [days, setDays] = useState("");
  const save = useMutation({
    mutationFn: async () => normStatus(await unwrap(api.PUT("/epdg/history/settings", { body: { max_mb: Number(mb || q.data?.retention.max_mb), days: Number(days || q.data?.retention.days) } }))),
    onSuccess: (s) => {
      qc.setQueryData([...root, "status"], s);
      setMb("");
      setDays("");
      toast.success("History retention saved.");
    },
  });
  const s = q.data;
  return (
    <Card>
      <CardHeader title="History Storage" description="EasyManager keeps this history in its own database; the nodes keep only a short in-memory ring. The oldest rows go first when a limit is passed." />
      <ErrorBox error={q.error ?? save.error ?? undefined} />
      {s && (
        <div className="space-y-3 px-4 py-3 text-[13px]">
          <div className="flex flex-wrap gap-x-6 gap-y-1">
            <span>Sessions: <b className="mono">{s.counts.sessions}</b></span>
            <span>Calls: <b className="mono">{s.counts.calls}</b></span>
            <span>Moves: <b className="mono">{s.counts.moves}</b></span>
            <span>Size: <b className="mono">{mbWords(s.bytes)}</b> of {s.retention.max_mb} MB</span>
            <span>Oldest: <b>{s.oldest ? ageWords(s.oldest, now) : "None"}</b></span>
          </div>
          <div className="flex flex-wrap gap-2">
            {s.feeds.map((f) => {
              const w = feedWords(f);
              return (
                <Badge key={`${f.node}${f.feed}`} tone={w.tone} title={f.error}>
                  {`Node ${f.node.toUpperCase()} ${f.feed === "tunnel" ? "Tunnels" : "Buckets"}: ${w.word}`}
                </Badge>
              );
            })}
          </div>
          <div className="flex flex-wrap items-end gap-3">
            <Field label="Keep Days"><Input className="mono w-24" type="number" min={1} max={3650} value={days || String(s.retention.days)} disabled={!can} onChange={(e) => setDays(e.target.value)} /></Field>
            <Field label="Size Limit (MB)"><Input className="mono w-28" type="number" min={10} max={20000} value={mb || String(s.retention.max_mb)} disabled={!can} onChange={(e) => setMb(e.target.value)} /></Field>
            <Button variant="primary" disabled={!can || (!mb && !days)} loading={save.isPending} onClick={() => save.mutate()}>Save Retention</Button>
          </div>
        </div>
      )}
    </Card>
  );
}

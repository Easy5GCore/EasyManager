// The ePDG history (GET /epdg/history/*): sessions, calls and bucket moves that EasyManager pulls from both nodes and keeps.
// Pure and tested in epdghistory.test.ts: normalizers (no list is null), the words for causes and results, the filter
// query, the CSV link, and the per-subscriber timeline layout (which node held the phone when, as percent of the window).

export type Letter = "a" | "b";
export type Tone = "ok" | "warn" | "err" | "info" | "neutral";

export interface HSession {
  id: number;
  node: string;
  imsi: string;
  msisdn: string;
  address: string;
  inner_ip: string;
  apn: string;
  up_at: string;
  down_at: string;
  cause: string;
  duration_s: number | null;
  inferred: boolean;
}
export interface HCall {
  id: number;
  node: string;
  imsi: string;
  msisdn: string;
  address: string;
  ebi: number;
  qci: number;
  kind: string;
  /** bearer: a QCI 1 or 2 bearer; media: voice media on the default bearer (no QoS on Wi-Fi) */
  detected: string;
  start_at: string;
  end_at: string;
  duration_s: number | null;
  cause: string;
  inferred: boolean;
  from: string;
  to: string;
  result: string;
  ims_call_id: string;
  correlated: string;
}
export interface HMove {
  id: number;
  at: string;
  node: string;
  type: string;
  address: string;
  from: string;
  to: string;
  reason: string;
  released: number;
  skipped_calls: number;
  duration_ms: number;
  detail: string;
}
export interface HFeed {
  node: string;
  feed: string;
  state: string;
  error: string;
  last_ok: string;
  next: number;
  events: number;
}
export interface HStatus {
  retention: { max_mb: number; days: number };
  counts: { sessions: number; calls: number; moves: number };
  bytes: number;
  oldest: string;
  feeds: HFeed[];
}
export interface HTimeline {
  imsi: string;
  msisdn: string;
  from: string;
  to: string;
  sessions: HSession[];
  calls: HCall[];
}

const str = (x: unknown): string => (typeof x === "string" ? x : "");
const num = (x: unknown): number => (typeof x === "number" && Number.isFinite(x) ? x : 0);
const numOrNull = (x: unknown): number | null => (typeof x === "number" && Number.isFinite(x) ? x : null);
const rec = (x: unknown): Record<string, unknown> => (x !== null && typeof x === "object" && !Array.isArray(x) ? (x as Record<string, unknown>) : {});
const arr = (x: unknown): unknown[] => (Array.isArray(x) ? x : []);

export function normSession(x: unknown): HSession {
  const o = rec(x);
  return { id: num(o.id), node: str(o.node), imsi: str(o.imsi), msisdn: str(o.msisdn), address: str(o.address), inner_ip: str(o.inner_ip), apn: str(o.apn), up_at: str(o.up_at), down_at: str(o.down_at), cause: str(o.cause), duration_s: numOrNull(o.duration_s), inferred: o.inferred === true };
}
export function normCall(x: unknown): HCall {
  const o = rec(x);
  return {
    id: num(o.id), node: str(o.node), imsi: str(o.imsi), msisdn: str(o.msisdn), address: str(o.address), ebi: num(o.ebi), qci: num(o.qci), kind: str(o.kind) || (num(o.qci) === 2 ? "video" : "voice"),
    detected: str(o.detected) || (num(o.ebi) === 0 ? "media" : "bearer"),
    start_at: str(o.start_at), end_at: str(o.end_at), duration_s: numOrNull(o.duration_s), cause: str(o.cause), inferred: o.inferred === true, from: str(o.from), to: str(o.to),
    result: str(o.result), ims_call_id: str(o.ims_call_id), correlated: str(o.correlated) || "pending",
  };
}
export function normMove(x: unknown): HMove {
  const o = rec(x);
  return { id: num(o.id), at: str(o.at), node: str(o.node), type: str(o.type), address: str(o.address), from: str(o.from), to: str(o.to), reason: str(o.reason), released: num(o.released), skipped_calls: num(o.skipped_calls), duration_ms: num(o.duration_ms), detail: str(o.detail) };
}
export function normList<T>(x: unknown, f: (y: unknown) => T): { items: T[]; total: number } {
  const o = rec(x);
  return { items: arr(o.items).map(f), total: num(o.total) };
}
export function normStatus(x: unknown): HStatus {
  const o = rec(x);
  const r = rec(o.retention);
  const c = rec(o.counts);
  return {
    retention: { max_mb: num(r.max_mb) || 200, days: num(r.days) || 30 },
    counts: { sessions: num(c.sessions), calls: num(c.calls), moves: num(c.moves) },
    bytes: num(o.bytes),
    oldest: str(o.oldest),
    feeds: arr(o.feeds).map((f) => {
      const p = rec(f);
      return { node: str(p.node), feed: str(p.feed), state: str(p.state), error: str(p.error), last_ok: str(p.last_ok), next: num(p.next), events: num(p.events) };
    }),
  };
}
export function normTimeline(x: unknown): HTimeline {
  const o = rec(x);
  return { imsi: str(o.imsi), msisdn: str(o.msisdn), from: str(o.from), to: str(o.to), sessions: arr(o.sessions).map(normSession), calls: arr(o.calls).map(normCall) };
}

const title = (s: string): string => s.replace(/[_-]+/g, " ").replace(/\b\w/g, (c) => c.toUpperCase());

/** causeWords: why a tunnel or call ended, in words ("" while it has not). */
export function causeWords(cause: string, inferred = false): string {
  if (!cause) return "";
  const m: Record<string, string> = {
    ue: "Phone Left", dpd: "Phone Stopped Answering", epdg: "ePDG Released", release: "Released By Operator", move: "Bucket Moved", failover: "Failover", restart: "ePDG Restarted",
    pgw: "Bearer Released", tunnel_down: "Tunnel Ended", media_end: "Media Stopped", bearer: "Bearer Took Over",
  };
  if (cause.includes("(inferred)")) return cause.startsWith("node failure") ? "Node Failure (Inferred)" : "Restart (Inferred)";
  return (m[cause] ?? title(cause)) + (inferred ? " (Inferred)" : "");
}

/** resultWords: the IMS call record's result. */
export function resultWords(r: string): { word: string; tone: Tone } {
  switch (r) {
    case "answered":
      return { word: "Answered", tone: "ok" };
    case "busy":
    case "no_answer":
    case "cancelled":
    case "declined":
      return { word: title(r), tone: "warn" };
    case "unreachable":
    case "failed":
      return { word: title(r), tone: "err" };
  }
  return { word: r ? title(r) : "", tone: "neutral" };
}

export function correlationWords(c: string): { word: string; tone: Tone } {
  if (c === "matched") return { word: "Matched", tone: "ok" };
  if (c === "none") return { word: "No IMS Record", tone: "neutral" };
  return { word: "Looking Up", tone: "info" };
}

/** moveWords: "Bucket Move: Node A to Node B (Hand Back)". */
export function moveWords(m: HMove): string {
  const type = ({ bucket_adopt: "Adopt", bucket_release: "Release", bucket_move: "Move", conflict: "Conflict", pinned: "Pinned", weight_change: "Weight Change", gap: "Events Lost" } as Record<string, string>)[m.type] ?? title(m.type);
  const who = m.from && m.to ? `Node ${m.from.toUpperCase()} to Node ${m.to.toUpperCase()}` : m.to ? `Node ${m.to.toUpperCase()}` : m.from ? `Node ${m.from.toUpperCase()}` : "";
  const why = m.type === "gap" ? "" : m.reason ? ` (${m.reason === "handback" ? "Hand Back" : title(m.reason)})` : "";
  return `${type}${who ? `: ${who}` : ""}${why}`;
}

/** gapLost: the number of events a gap row says were lost. */
export function gapLost(m: HMove): number {
  try {
    return num(rec(JSON.parse(m.detail || "{}")).lost);
  } catch {
    return 0;
  }
}

/** seconds: a length as "45 s", "3 Min 5 s", "1 h 20 Min". */
export function lengthWords(sec: number | null): string {
  if (sec === null || sec < 0) return "";
  if (sec < 60) return `${Math.round(sec)} s`;
  if (sec < 3600) return `${Math.floor(sec / 60)} Min${sec % 60 ? ` ${Math.round(sec % 60)} s` : ""}`;
  return `${Math.floor(sec / 3600)} h${Math.floor((sec % 3600) / 60) ? ` ${Math.floor((sec % 3600) / 60)} Min` : ""}`;
}

export interface HFilter {
  imsi: string;
  msisdn: string;
  node: string;
  address: string;
  from: string;
  to: string;
  result: string;
  type: string;
  reason: string;
  open: boolean;
}
export const EMPTY_FILTER: HFilter = { imsi: "", msisdn: "", node: "", address: "", from: "", to: "", result: "", type: "", reason: "", open: false };

/** localToIso: a datetime-local value (the browser's zone) as an RFC 3339 instant ("" stays ""). */
export function localToIso(v: string): string {
  if (!v) return "";
  const d = new Date(v);
  return Number.isNaN(d.getTime()) ? "" : d.toISOString();
}

/** queryOf: the list's query for a tab (only the filters that tab has). */
export function queryOf(tab: "sessions" | "calls" | "moves", f: HFilter, offset = 0, limit = 50): Record<string, string | number | boolean> {
  const q: Record<string, string | number | boolean> = { offset, limit };
  const put = (k: string, v: string) => v.trim() && (q[k] = v.trim());
  if (tab !== "moves") {
    put("imsi", f.imsi);
    put("msisdn", f.msisdn);
  }
  put("node", f.node);
  put("address", f.address);
  put("from", localToIso(f.from));
  put("to", localToIso(f.to));
  if (tab === "calls") put("result", f.result);
  if (tab === "moves") {
    put("type", f.type);
    put("reason", f.reason);
  }
  if (tab !== "moves" && f.open) q.open = true;
  return q;
}

/** exportUrl: the CSV download of a tab with the filter (no paging). */
export function exportUrl(tab: "sessions" | "calls" | "moves", f: HFilter): string {
  const q = queryOf(tab, f);
  delete q.offset;
  delete q.limit;
  const p = new URLSearchParams();
  for (const [k, v] of Object.entries(q)) p.set(k, String(v));
  const s = p.toString();
  return `/api/v1/epdg/history/${tab}/export${s ? `?${s}` : ""}`;
}

export interface Seg {
  /** Percent of the window from the left edge. */
  left: number;
  width: number;
  node: string;
  address: string;
  open: boolean;
  inferred: boolean;
  title: string;
}
export interface Lane {
  node: string;
  sessions: Seg[];
  calls: Seg[];
}

/** timelineLanes: one lane per node with the tunnel and call bars clipped to the window [from, to]. */
export function timelineLanes(t: HTimeline, nowMs: number): Lane[] {
  const from = Date.parse(t.from);
  const to = Math.max(Date.parse(t.to), from + 1);
  const span = to - from;
  const seg = (start: string, end: string, node: string, address: string, inferred: boolean, label: string): Seg | null => {
    const s = Date.parse(start);
    const open = !end;
    const e = open ? Math.min(nowMs, to) : Date.parse(end);
    if (!Number.isFinite(s) || !Number.isFinite(e) || e < from || s > to) return null;
    const l = Math.max(s, from);
    const r = Math.min(Math.max(e, l), to);
    return { left: ((l - from) / span) * 100, width: Math.max(((r - l) / span) * 100, 0.4), node, address, open, inferred, title: label };
  };
  const lanes = new Map<string, Lane>();
  const lane = (n: string): Lane => {
    if (!lanes.has(n)) lanes.set(n, { node: n, sessions: [], calls: [] });
    return lanes.get(n)!;
  };
  for (const s of t.sessions) {
    const g = seg(s.up_at, s.down_at, s.node, s.address, s.inferred, `Node ${s.node.toUpperCase()}, ${s.address}, ${s.down_at ? causeWords(s.cause, s.inferred) : "Up"}`);
    if (g) lane(s.node).sessions.push(g);
  }
  for (const c of t.calls) {
    const g = seg(c.start_at, c.end_at, c.node, c.address, c.inferred, `${c.kind === "video" ? "Video" : "Voice"} Call on Node ${c.node.toUpperCase()}${c.to ? `, to ${c.to}` : ""}`);
    if (g) lane(c.node).calls.push(g);
  }
  return [...lanes.values()].sort((p, q) => p.node.localeCompare(q.node));
}

/** feedWords: a feed's state for the status row. */
export function feedWords(f: HFeed): { word: string; tone: Tone } {
  switch (f.state) {
    case "ok":
      return { word: "Reading", tone: "ok" };
    case "standby":
      return { word: "No Daemon (Standby)", tone: "neutral" };
    case "unsupported":
      return { word: "Kit Too Old", tone: "warn" };
    case "unowned":
      return { word: "Node Not Owned", tone: "warn" };
    case "down":
    case "unreachable":
    case "error":
      return { word: "Not Answering", tone: "err" };
  }
  return { word: "Starting", tone: "info" };
}

export const mbWords = (bytes: number): string => (bytes < 1 << 20 ? `${Math.max(1, Math.round(bytes / 1024))} KB` : `${(bytes / (1 << 20)).toFixed(1)} MB`);

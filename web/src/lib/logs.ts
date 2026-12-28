// The central log page's pure helpers: the filter and its query string, the
// live topic, severity names and colours, row formatting and the capped
// in-memory window. Types are hand-declared from the contract until the
// generated ones are used.

export type Tone = "neutral" | "ok" | "warn" | "err" | "info" | "accent" | "violet";

/** LogEntry is one stored line (GET /logs/central, and the live topic). */
export interface LogEntry {
  /** The cursor of this line: ids order by arrival. */
  id: string;
  time: string;
  received?: string;
  product: string;
  node?: string;
  host?: string;
  function?: string;
  unit?: string;
  priority: number;
  message: string;
  fields?: Record<string, string> | null;
}

/** LogPage is one page of GET /logs/central, oldest first. */
export interface LogPage {
  entries: LogEntry[] | null;
  older_cursor?: string;
  newer_cursor?: string;
  more?: boolean;
  /** The search stopped at its scan or time limit before the page was full. */
  truncated?: boolean;
  scanned?: number;
}

/** LogFilter is everything the filter bar sets. */
export interface LogFilter {
  products: string[];
  node: string;
  host: string;
  unit: string;
  fn: string;
  /** The least severe priority shown ("" all, "0" to "7"). */
  prio: string;
  q: string;
  re: boolean;
  callid: string;
  sub: string;
  ip: string;
  /** History range (ISO or relative like 1h); empty means live. */
  since: string;
  until: string;
}

export const emptyFilter: LogFilter = {
  products: [],
  node: "",
  host: "",
  unit: "",
  fn: "",
  prio: "",
  q: "",
  re: false,
  callid: "",
  sub: "",
  ip: "",
  since: "",
  until: "",
};

export const PRODUCTS: { value: string; label: string }[] = [
  { value: "core", label: "Packet Core" },
  { value: "ims", label: "EasyIMS" },
  { value: "dns", label: "EasyDNS" },
  { value: "epdg", label: "ePDG" },
  { value: "easymanager", label: "EasyManager" },
];

/** productLabel names a product id; unknown ids show as they are. */
export function productLabel(p: string): string {
  return PRODUCTS.find((x) => x.value === p)?.label ?? p;
}

/** The keys that narrow a stream; since and until only make sense for history. */
const KEYS: [keyof LogFilter, string][] = [
  ["node", "node"],
  ["host", "host"],
  ["unit", "unit"],
  ["fn", "fn"],
  ["prio", "prio"],
  ["q", "q"],
  ["callid", "callid"],
  ["sub", "sub"],
  ["ip", "ip"],
];

/** filterToParams: the filter as query parameters; since and until only when withRange. */
export function filterToParams(f: LogFilter, withRange = true): URLSearchParams {
  const p = new URLSearchParams();
  if (f.products.length) p.set("product", [...f.products].sort().join(","));
  for (const [k, name] of KEYS) {
    const v = (f[k] as string).trim();
    if (v) p.set(name, v);
  }
  if (f.re && f.q.trim()) p.set("re", "1");
  if (withRange) {
    if (f.since.trim()) p.set("since", f.since.trim());
    if (f.until.trim()) p.set("until", f.until.trim());
  }
  return p;
}

/** filterToQuery is filterToParams as a string ("" when nothing narrows). */
export function filterToQuery(f: LogFilter, withRange = true): string {
  return filterToParams(f, withRange).toString();
}

/** queryToFilter reads a query string (with or without the ?) back into a filter. */
export function queryToFilter(qs: string): LogFilter {
  const p = new URLSearchParams(qs.startsWith("?") ? qs.slice(1) : qs);
  const f: LogFilter = { ...emptyFilter, products: [] };
  f.products = (p.get("product") ?? "").split(",").map((s) => s.trim()).filter(Boolean);
  for (const [k, name] of KEYS) (f as unknown as Record<string, string>)[k] = p.get(name) ?? "";
  f.re = p.get("re") === "1" && f.q !== "";
  f.since = p.get("since") ?? "";
  f.until = p.get("until") ?? "";
  return f;
}

/** filterToTopic is the live topic of a filter: the range never goes in. */
export function filterToTopic(f: LogFilter): string {
  return "logs.central:?" + filterToQuery(f, false);
}

/** isHistory: a time range is set, so the view is not the live tail. */
export function isHistory(f: LogFilter): boolean {
  return f.since.trim() !== "" || f.until.trim() !== "";
}

/** activeCount is how many things narrow the stream (for the Clear button). */
export function activeCount(f: LogFilter): number {
  return [...filterToParams(f).keys()].filter((k) => k !== "re").length;
}

/** pageQuery builds a history request: the filter, a page size and one cursor. */
export function pageQuery(f: LogFilter, o: { limit?: number; before?: string; after?: string } = {}): string {
  const p = filterToParams(f);
  p.set("limit", String(o.limit ?? 200));
  if (o.before) p.set("before", o.before);
  if (o.after) p.set("after", o.after);
  return p.toString();
}

/* ---------- severity ---------- */

const NAMES = ["Emergency", "Alert", "Critical", "Error", "Warning", "Notice", "Info", "Debug"];
const SHORT = ["EMRG", "ALRT", "CRIT", "ERR", "WARN", "NOTE", "INFO", "DBG"];

/** clampPrio keeps a priority within 0 to 7 (anything odd reads as info). */
export function clampPrio(p: number): number {
  return Number.isInteger(p) && p >= 0 && p <= 7 ? p : 6;
}
export function severityName(p: number): string {
  return NAMES[clampPrio(p)];
}
export function severityShort(p: number): string {
  return SHORT[clampPrio(p)];
}
/** severityTone: red for error and worse, amber for warning, plain for the rest. */
export function severityTone(p: number): Tone {
  const c = clampPrio(p);
  if (c <= 3) return "err";
  if (c === 4) return "warn";
  if (c === 5) return "info";
  return "neutral";
}
/** severityText is the text colour class of a row's severity. */
export function severityText(p: number): string {
  const c = clampPrio(p);
  if (c <= 3) return "text-err";
  if (c === 4) return "text-warn";
  if (c === 5) return "text-info";
  if (c === 7) return "text-fg-subtle";
  return "text-fg-muted";
}
/** severityOptions is the Severity filter: choosing one shows it and everything worse. */
export const severityOptions: { value: string; label: string }[] = [
  { value: "", label: "Everything" },
  { value: "6", label: "Info and Worse" },
  { value: "5", label: "Notice and Worse" },
  { value: "4", label: "Warning and Worse" },
  { value: "3", label: "Error and Worse" },
  { value: "2", label: "Critical and Worse" },
];

/* ---------- rows ---------- */

/** fmtClock is the row time: HH:MM:SS.mmm in the browser's zone ("--" when unreadable). */
export function fmtClock(ts: string): string {
  const d = new Date(ts);
  if (isNaN(d.getTime())) return "--";
  const p = (n: number, w = 2) => String(n).padStart(w, "0");
  return `${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}.${p(d.getMilliseconds(), 3)}`;
}
/** fmtDay is the date of a row, shown when a window spans days. */
export function fmtDay(ts: string): string {
  const d = new Date(ts);
  if (isNaN(d.getTime())) return "";
  const p = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`;
}

/** sourceLabel names where a line came from: "ims-a", or "easymanager". */
export function sourceLabel(e: Pick<LogEntry, "product" | "node">): string {
  return e.node ? `${e.product}-${e.node}` : e.product;
}

/** chipTone: active green, standby blue, otherwise neutral. */
export function chipTone(role: string | undefined): Tone {
  return role === "active" ? "ok" : role === "standby" ? "info" : "neutral";
}

/** rowText is one line as plain text, for the copy button and the plain export. */
export function rowText(e: LogEntry): string {
  const where = [sourceLabel(e), e.unit].filter(Boolean).join(" ");
  return `${e.time} ${where} ${severityShort(e.priority)} ${e.message}`;
}

/** entryJSON is the full entry as indented JSON, for the details copy. */
export function entryJSON(e: LogEntry): string {
  return JSON.stringify(e, null, 2);
}

/** detailRows are the label and value pairs the details dialog lists. */
export function detailRows(e: LogEntry): [string, string][] {
  const r: [string, string | undefined][] = [
    ["Time", e.time],
    ["Received", e.received],
    ["Product", productLabel(e.product)],
    ["Node", e.node ? e.node.toUpperCase() : undefined],
    ["Host", e.host],
    ["Function", e.function],
    ["Unit", e.unit],
    ["Severity", `${severityName(e.priority)} (${clampPrio(e.priority)})`],
  ];
  for (const [k, v] of Object.entries(e.fields ?? {})) r.push([k, v]);
  return r.filter((x): x is [string, string] => !!x[1]);
}

/* ---------- the window ---------- */

export const WINDOW = 5000;

/** orderLines sorts oldest first by time, then id, dropping repeated ids. */
export function orderLines(a: LogEntry[]): LogEntry[] {
  const seen = new Set<string>();
  const out: LogEntry[] = [];
  for (const e of a) {
    if (seen.has(e.id)) continue;
    seen.add(e.id);
    out.push(e);
  }
  return out.sort((x, y) => (x.time < y.time ? -1 : x.time > y.time ? 1 : x.id < y.id ? -1 : x.id > y.id ? 1 : 0));
}

/**
 * addLive adds live lines to the window, keeping the newest `cap`; trimmed
 * says how many older lines fell off the top.
 */
export function addLive(cur: LogEntry[], add: LogEntry[], cap = WINDOW): { lines: LogEntry[]; trimmed: number } {
  if (add.length === 0) return { lines: cur, trimmed: 0 };
  const have = new Set(cur.map((e) => e.id));
  const fresh = add.filter((e) => !have.has(e.id));
  if (fresh.length === 0) return { lines: cur, trimmed: 0 };
  let next = cur.concat(fresh);
  // Live lines normally arrive in order; sort only when one is out of place.
  for (let i = cur.length; i < next.length; i++) {
    if (i > 0 && next[i].time < next[i - 1].time) {
      next = orderLines(next);
      break;
    }
  }
  const trimmed = Math.max(0, next.length - cap);
  return { lines: trimmed ? next.slice(trimmed) : next, trimmed };
}

/** addOlder puts a page of older lines above the window; the window then keeps the oldest `cap` (scrolling back, the newest fall off). */
export function addOlder(cur: LogEntry[], older: LogEntry[], cap = WINDOW): LogEntry[] {
  const all = orderLines(older.concat(cur));
  return all.length > cap ? all.slice(0, cap) : all;
}

/** liveFrame reads one ws frame: the lines and how many the server skipped. */
export function liveFrame(data: unknown): { lines: LogEntry[]; skipped: number } {
  if (Array.isArray(data)) return { lines: data.filter(isEntry), skipped: 0 };
  const d = data as { entries?: unknown; entry?: unknown; skipped?: unknown } | null;
  if (!d || typeof d !== "object") return { lines: [], skipped: 0 };
  const list = Array.isArray(d.entries) ? d.entries : d.entry ? [d.entry] : isEntry(d) ? [d] : [];
  return { lines: list.filter(isEntry), skipped: typeof d.skipped === "number" ? d.skipped : 0 };
}
function isEntry(x: unknown): x is LogEntry {
  const e = x as LogEntry;
  return !!e && typeof e === "object" && typeof e.id === "string" && typeof e.message === "string" && typeof e.time === "string";
}

/** pausedLabel is the follow control's words while the user is scrolled up. */
export function pausedLabel(n: number): string {
  return `Paused, ${n.toLocaleString("en-US")} New`;
}

/** visibleRange is the rows to draw for a scroll position (a simple fixed-height window). */
export function visibleRange(scrollTop: number, viewport: number, rowH: number, total: number, overscan = 20): { from: number; to: number } {
  const from = Math.max(0, Math.floor(scrollTop / rowH) - overscan);
  const to = Math.min(total, Math.ceil((scrollTop + viewport) / rowH) + overscan);
  return { from, to };
}

/** atBottom: the view is at the end (within a small slack). */
export function atBottom(scrollTop: number, viewport: number, height: number, slack = 24): boolean {
  return height - (scrollTop + viewport) <= slack;
}

/** rangePresets are the History quick ranges (relative since values). */
export const rangePresets: { value: string; label: string }[] = [
  { value: "15m", label: "Last 15 Minutes" },
  { value: "1h", label: "Last Hour" },
  { value: "6h", label: "Last 6 Hours" },
  { value: "24h", label: "Last 24 Hours" },
  { value: "7d", label: "Last 7 Days" },
];

/** exportUrl is the download address for the current filter. */
export function exportUrl(f: LogFilter, format: "jsonl" | "syslog"): string {
  const p = filterToParams(f);
  p.set("format", format);
  return "/api/v1/logs/central/export?" + p.toString();
}

/* ---------- sources, shipping, settings ---------- */

export interface LogSource {
  id?: string;
  product: string;
  node?: string;
  hostname?: string;
  address?: string;
  /** active, standby, single, ... as the cluster view last showed it */
  role?: string;
  /** api, syslog or journal */
  method?: string;
  /** receiving, silent, error or pending */
  state?: string;
  connected?: boolean;
  last_message_at?: string | null;
  last_contact_at?: string | null;
  rate_per_minute?: number;
  received?: number;
  dropped?: number;
  rejected?: number;
  last_error?: string;
  note?: string;
}

/** sourceOk: a source is Receiving when the server says so. */
export function sourceOk(s: LogSource): boolean {
  return s.state === "receiving";
}
/** sourceStateLabel is the status word; silent and error read red, pending neutral. */
export function sourceStateLabel(s: LogSource): string {
  switch (s.state) {
    case "receiving":
      return "Receiving";
    case "silent":
      return "Silent";
    case "error":
      return "Error";
    default:
      return "Pending";
  }
}
export function sourceTone(s: LogSource): Tone {
  return s.state === "receiving" ? "ok" : s.state === "pending" || !s.state ? "neutral" : "err";
}
export function methodLabel(m: string | undefined): string {
  return m === "api" ? "Product API" : m === "syslog" ? "Syslog" : m === "journal" ? "Own Journal" : "";
}

export interface ShipDest {
  id: string;
  name: string;
  host: string;
  port: number;
  transport: "udp" | "tcp" | "tls";
  format: "rfc5424" | "rfc3164" | "json";
  facility: number;
  app_name?: string;
  hostname?: string;
  products?: string[] | null;
  nodes?: string[] | null;
  max_priority: number;
  max_backlog: number;
  tls_server_name?: string;
  tls_verify: boolean;
  enabled: boolean;
  has_ca?: boolean;
  has_client_cert?: boolean;
  status?: {
    state: string;
    connected?: boolean;
    sent?: number;
    dropped?: number;
    backlog?: number;
    last_success_at?: string | null;
    last_error?: string;
  };
}

/** ShipTest is the answer of a test send. */
export interface ShipTest {
  ok: boolean;
  error?: string;
  latency_ms: number;
  message: string;
}

export interface ShipForm {
  name: string;
  host: string;
  port: string;
  transport: "udp" | "tcp" | "tls";
  format: "rfc5424" | "rfc3164" | "json";
  facility: string;
  products: string[];
  max_priority: string;
  max_backlog: string;
  tls_server_name: string;
  tls_verify: boolean;
  enabled: boolean;
  ca_pem: string;
  client_cert_pem: string;
  client_key_pem: string;
  clear_ca: boolean;
  clear_client_cert: boolean;
}

export const emptyShip: ShipForm = {
  name: "",
  host: "",
  port: "514",
  transport: "tcp",
  format: "rfc5424",
  facility: "-1",
  products: [],
  max_priority: "7",
  max_backlog: "200000",
  tls_server_name: "",
  tls_verify: true,
  enabled: true,
  ca_pem: "",
  client_cert_pem: "",
  client_key_pem: "",
  clear_ca: false,
  clear_client_cert: false,
};

/** shipToForm opens a stored destination for editing: PEM fields start empty (empty keeps what is stored). */
export function shipToForm(d: ShipDest): ShipForm {
  return {
    ...emptyShip,
    name: d.name,
    host: d.host,
    port: String(d.port),
    transport: d.transport,
    format: d.format,
    facility: String(d.facility),
    products: d.products ?? [],
    max_priority: String(d.max_priority),
    max_backlog: String(d.max_backlog),
    tls_server_name: d.tls_server_name ?? "",
    tls_verify: d.tls_verify,
    enabled: d.enabled,
  };
}

/** shipBody is the request body; PEM fields go only when typed or cleared (empty keeps the stored). */
export function shipBody(f: ShipForm): Record<string, unknown> {
  const b: Record<string, unknown> = {
    name: f.name.trim(),
    host: f.host.trim(),
    port: Number(f.port),
    transport: f.transport,
    format: f.format,
    facility: Number(f.facility),
    products: f.products,
    max_priority: Number(f.max_priority),
    max_backlog: Number(f.max_backlog),
    tls_server_name: f.tls_server_name.trim(),
    tls_verify: f.tls_verify,
    enabled: f.enabled,
  };
  if (f.transport === "tls") {
    if (f.ca_pem.trim()) b.ca_pem = f.ca_pem.trim();
    if (f.client_cert_pem.trim()) b.client_cert_pem = f.client_cert_pem.trim();
    if (f.client_key_pem.trim()) b.client_key_pem = f.client_key_pem.trim();
    if (f.clear_ca) b.clear_ca = true;
    if (f.clear_client_cert) b.clear_client_cert = true;
  }
  return b;
}

/** shipProblem is what is wrong with the form, "" when it can be saved. */
export function shipProblem(f: ShipForm): string {
  if (!f.name.trim()) return "Give the destination a name.";
  if (!f.host.trim()) return "Enter the server's address.";
  const port = Number(f.port);
  if (!Number.isInteger(port) || port < 1 || port > 65535) return "The port is a number from 1 to 65535.";
  if (f.transport === "tls") {
    if (!!f.client_cert_pem.trim() !== !!f.client_key_pem.trim()) return "A client certificate needs its key, and a key its certificate.";
  }
  const backlog = Number(f.max_backlog);
  if (!Number.isInteger(backlog) || backlog < 1000) return "The backlog is at least 1000 lines.";
  return "";
}

export function shipTone(d: ShipDest): Tone {
  if (!d.enabled) return "neutral";
  const s = d.status?.state;
  return s === "ok" ? "ok" : s === "error" ? "err" : "warn";
}
export function shipStateLabel(d: ShipDest): string {
  if (!d.enabled) return "Disabled";
  switch (d.status?.state) {
    case "ok":
      return "Connected";
    case "error":
      return "Failing";
    case "pending":
      return "Connecting";
    default:
      return d.status?.state ? d.status.state[0].toUpperCase() + d.status.state.slice(1) : "Unknown";
  }
}

export interface LogSettings {
  max_size_mb: number;
  max_age_days: number;
  effective_max_size_mb?: number;
  max_allowed_mb?: number;
  used_bytes?: number;
  file_bytes?: number;
  entries?: number;
  oldest?: string | null;
  newest?: string | null;
  disk_total_bytes?: number;
  disk_free_bytes?: number;
  reserve_bytes?: number;
  writing?: boolean;
  note?: string;
}

/** settingsProblem: refuses a size the disk cannot hold (the server checks again). */
export function settingsProblem(gib: string, days: string, s: Pick<LogSettings, "max_allowed_mb">): string {
  const g = Number(gib);
  const d = Number(days);
  if (!(g > 0)) return "The size limit is more than 0 GiB.";
  if (g * 1024 < 64) return "The size limit is at least 64 MiB (0.0625 GiB).";
  if (!Number.isInteger(d) || d < 1 || d > 3650) return "Keep the logs for 1 to 3650 days.";
  if (s.max_allowed_mb !== undefined && g * 1024 > s.max_allowed_mb) {
    return `This disk allows at most ${Math.floor((s.max_allowed_mb / 1024) * 100) / 100} GiB for the logs.`;
  }
  return "";
}

/** mibToGiB shows a size in MiB as GiB text; gibToMiB reads it back. */
export function mibToGiB(n: number): string {
  return String(Math.round((n / 1024) * 100) / 100);
}
export function gibToMiB(g: string): number {
  return Math.round(Number(g) * 1024);
}

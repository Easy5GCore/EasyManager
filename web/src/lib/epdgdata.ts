// The ePDG's admin-API views: the shapes the live topics carry (status:epdg-clients, -sessions, -stats, -health) and
// the pure helpers the Subscribers, Sessions and Data Plane pages use (tested in epdgdata.test.ts).
// The shapes are the ePDG's own (internal/api/models.go of EasyCore-ePDG).

export interface ClientSummary {
  imsi: string;
  ue_ip: string;
  outer_ip: string;
  apn: string;
  state: string;
}
export interface SessionDetail extends ClientSummary {
  ike_sa: { spi_i: string; spi_r: string };
  child_sa: { esp_spi_in: string; esp_spi_out: string };
  s2b?: { pgw: string; control_teid: number; data_teid: number } | null;
}
export interface BearerDiag {
  ebi: number;
  local_teid: number;
  pgw_teid: number;
  qci: number;
  uplink_packets: number;
  uplink_bytes: number;
  downlink_packets: number;
  downlink_bytes: number;
  last_uplink_packet?: string;
  last_downlink_packet?: string;
}
export interface ClientDiag {
  imsi: string;
  ue_ip: string;
  outer_ip: string;
  apn: string;
  state: string;
  ike_spi_i: string;
  ike_spi_r: string;
  esp_spi_in: string;
  esp_spi_out: string;
  pgw_control_ip?: string;
  pgw_control_teid?: number;
  default_bearer?: BearerDiag | null;
  dedicated_bearers: BearerDiag[] | null;
  last_activity: string;
}

export interface ClientsLive {
  node: string;
  clients: ClientSummary[] | null;
}
export interface SessionsLive {
  node: string;
  sessions: SessionDetail[] | null;
}
export interface HealthLive {
  node: string;
  health: { status: string };
  status: { version: string; build_date: string; uptime_seconds: number; active_clients: number };
}
export interface StatsLive {
  node: string;
  sampled_at: string;
  stats: { active_clients: number; active_ike_sas: number; active_child_sas: number; active_bearers: number };
  bpf: { xdp_downlink: Record<string, number>; tc_uplink: Record<string, number>; map_occupancy: Record<string, number> };
  gtpu: Record<string, number>;
  ipsec: { active_ike_sas: number; active_child_sas: number; esp_packets_in: number; esp_packets_out: number; esp_bytes_in: number; esp_bytes_out: number };
}

// ---------------------------------------------------------------- the subscribers table

export interface ClientRow extends ClientSummary {
  pgw: string;
  childSAs: number;
  espIn: string;
  espOut: string;
}

/** joinClients adds what the sessions know (the PGW, the child SA) to each connected client, sorted by IMSI. */
export function joinClients(clients: ClientSummary[] | null | undefined, sessions: SessionDetail[] | null | undefined): ClientRow[] {
  const byImsi = new Map((sessions ?? []).map((s) => [s.imsi, s]));
  return (clients ?? [])
    .map((c) => {
      const s = byImsi.get(c.imsi);
      const hasChild = !!(s?.child_sa?.esp_spi_in || s?.child_sa?.esp_spi_out);
      return { ...c, pgw: s?.s2b?.pgw ?? "", childSAs: hasChild ? 1 : 0, espIn: s?.child_sa?.esp_spi_in ?? "", espOut: s?.child_sa?.esp_spi_out ?? "" };
    })
    .sort((a, b) => (a.imsi < b.imsi ? -1 : a.imsi > b.imsi ? 1 : 0));
}

export interface ClientFilter {
  q: string;
  state: string; // "" = all
  apn: string; // "" = all
}

/** filterClients keeps the rows that match the search text (IMSI, either address, APN, PGW) and both filters. */
export function filterClients(rows: ClientRow[], f: ClientFilter): ClientRow[] {
  const q = f.q.trim().toLowerCase();
  return rows.filter((r) => {
    if (f.state && r.state !== f.state) return false;
    if (f.apn && r.apn !== f.apn) return false;
    if (!q) return true;
    return [r.imsi, r.ue_ip, r.outer_ip, r.apn, r.pgw].some((v) => v.toLowerCase().includes(q));
  });
}

/** distinctValues lists a column's values for a filter's options, sorted. */
export function distinctValues(rows: ClientRow[], key: "state" | "apn"): string[] {
  return [...new Set(rows.map((r) => r[key]).filter(Boolean))].sort();
}

/** stateTone colours an IKE/session state chip: active green; anything on its way up or down amber; failures red. */
export function stateTone(state: string): "ok" | "warn" | "err" | "neutral" {
  const s = state.toLowerCase();
  if (s === "active" || s === "established") return "ok";
  if (/(fail|error|dead|expired|lost)/.test(s)) return "err";
  if (/(init|auth|creat|connect|pending|delet|releas|clos|terminat|rekey)/.test(s)) return "warn";
  return "neutral";
}

export function clientCountText(shown: number, total: number): string {
  return shown === total ? `${total} Connected` : `${shown} Of ${total} Connected`;
}

// ---------------------------------------------------------------- the diagnostics, as sections

export interface DiagSection {
  title: string;
  rows: [string, string][];
}

export function fmtBytes(n: number | undefined | null): string {
  if (n === undefined || n === null || !Number.isFinite(n)) return "—";
  const u = ["B", "KB", "MB", "GB", "TB"];
  let v = Math.abs(n);
  let i = 0;
  while (v >= 1024 && i < u.length - 1) {
    v /= 1024;
    i++;
  }
  return `${i === 0 ? v : v.toFixed(v >= 100 ? 0 : v >= 10 ? 1 : 2)} ${u[i]}`;
}

export function fmtCount(n: number | undefined | null): string {
  return n === undefined || n === null || !Number.isFinite(n) ? "—" : Math.round(n).toLocaleString("en-US");
}

/** fmtRate: a per-second rate with a unit ("1.2 MB/s", "340 /s"). */
export function fmtRate(r: number | null | undefined, kind: "bytes" | "count"): string {
  if (r === null || r === undefined || !Number.isFinite(r)) return "—";
  return kind === "bytes" ? `${fmtBytes(r)}/s` : `${r >= 100 ? Math.round(r) : r.toFixed(1)} /s`;
}

const hexOr = (s: string | undefined) => (s ? s : "—");

/** diagSections turns the ePDG's /diag answer into readable sections: the subscriber, the IKE SA, the child SA, the PGW and the activity. */
export function diagSections(d: ClientDiag): DiagSection[] {
  const out: DiagSection[] = [
    { title: "Subscriber", rows: [["IMSI", d.imsi], ["State", d.state], ["APN", d.apn || "—"], ["UE Inner IP", d.ue_ip || "—"], ["Outer IP", d.outer_ip || "—"]] },
    { title: "IKE SA", rows: [["SPI Initiator", hexOr(d.ike_spi_i)], ["SPI Responder", hexOr(d.ike_spi_r)]] },
    { title: "Child SA (ESP)", rows: [["SPI In", hexOr(d.esp_spi_in)], ["SPI Out", hexOr(d.esp_spi_out)]] },
    { title: "PGW (S2b)", rows: [["Control IP", d.pgw_control_ip || "—"], ["Control TEID", d.pgw_control_teid ? hex32(d.pgw_control_teid) : "—"]] },
  ];
  const all = bearersOf(d);
  const up = all.reduce((a, b) => a + b.uplink_bytes, 0);
  const down = all.reduce((a, b) => a + b.downlink_bytes, 0);
  out.push({ title: "Traffic", rows: [["Bearers", String(all.length)], ["Bytes Up", fmtBytes(up)], ["Bytes Down", fmtBytes(down)], ["Last Activity", d.last_activity && !d.last_activity.startsWith("0001") ? d.last_activity : "—"]] });
  return out;
}

export function bearersOf(d: ClientDiag): BearerDiag[] {
  return [...(d.default_bearer ? [d.default_bearer] : []), ...(d.dedicated_bearers ?? [])];
}

export function hex32(n: number): string {
  return "0x" + (n >>> 0).toString(16).padStart(8, "0");
}

// ---------------------------------------------------------------- rates and sparklines

export interface CounterSample {
  t: number; // ms
  v: Record<string, number>;
}

/** flattenStats lists every counter of a stats sample under one key each (xdp_downlink.passed, gtpu.uplink_rx_packets, ipsec.esp_bytes_in). */
export function flattenStats(s: StatsLive): Record<string, number> {
  const out: Record<string, number> = {};
  const put = (prefix: string, o: Record<string, number> | undefined) => {
    for (const [k, v] of Object.entries(o ?? {})) if (typeof v === "number") out[`${prefix}.${k}`] = v;
  };
  put("xdp_downlink", s.bpf?.xdp_downlink);
  put("tc_uplink", s.bpf?.tc_uplink);
  put("map", s.bpf?.map_occupancy);
  put("gtpu", s.gtpu);
  put("ipsec", s.ipsec as unknown as Record<string, number>);
  put("stats", s.stats as unknown as Record<string, number>);
  return out;
}

/** counterRate is the per-second change between two samples of a counter; a reset (the counter went down: the ePDG restarted) is 0, not negative. */
export function counterRate(prev: number | undefined, cur: number | undefined, dtMs: number): number | null {
  if (prev === undefined || cur === undefined || dtMs <= 0) return null;
  if (cur < prev) return 0;
  return ((cur - prev) * 1000) / dtMs;
}

export const HISTORY_LEN = 60;

/** pushSample appends a sample to the history (newest last, at most HISTORY_LEN); a sample not newer than the last is ignored. */
export function pushSample(hist: CounterSample[], s: CounterSample, max = HISTORY_LEN): CounterSample[] {
  const last = hist[hist.length - 1];
  if (last && s.t <= last.t) return hist;
  const next = [...hist, s];
  return next.length > max ? next.slice(next.length - max) : next;
}

/** rateSeries is the rate of one counter between each pair of successive samples (one fewer than the samples). */
export function rateSeries(hist: CounterSample[], key: string): number[] {
  const out: number[] = [];
  for (let i = 1; i < hist.length; i++) {
    const r = counterRate(hist[i - 1].v[key], hist[i].v[key], hist[i].t - hist[i - 1].t);
    out.push(r ?? 0);
  }
  return out;
}

/** latestRate is the newest rate of a counter, null until there are two samples. */
export function latestRate(hist: CounterSample[], key: string): number | null {
  if (hist.length < 2) return null;
  const s = rateSeries(hist, key);
  return s[s.length - 1] ?? null;
}

/** sparkPoints is the points= of an SVG polyline for a series, scaled into w by h (flat zero stays on the baseline). */
export function sparkPoints(series: number[], w: number, h: number): string {
  if (series.length < 2) return "";
  const max = Math.max(...series, 1e-9);
  const pad = 2;
  return series
    .map((v, i) => `${((i / (series.length - 1)) * w).toFixed(1)},${(h - pad - (v / max) * (h - 2 * pad)).toFixed(1)}`)
    .join(" ");
}

/** sampleTime reads the sample's own time (the stats carry it) and falls back to the arrival time. */
export function sampleTime(s: { sampled_at?: string }, fallback: number): number {
  const t = s.sampled_at ? Date.parse(s.sampled_at) : NaN;
  return Number.isNaN(t) ? fallback : t;
}

// ---------------------------------------------------------------- the stack settings (ePDG and AAA configuration)

export interface StackField {
  key: string;
  group: string;
  kind: string;
  label: string;
  help: string;
  enum?: string[];
  min?: number;
  max?: number;
  builtin_default: string;
  required?: boolean;
  optional?: boolean;
  derived?: boolean;
  default: string;
  value: string;
  overridden: boolean;
  changed: boolean;
}
export interface StackView {
  kind: string;
  fields: StackField[];
  overrides_text: string;
  hash: string;
  applied_hash: string;
  pending_apply: boolean;
  effective_text: string;
  baseline_text: string;
  validation: string[];
  restart_note: string;
  overrides_path: string;
}

/** stackGroups lists the groups in the catalogue's order. */
export function stackGroups(fields: StackField[]): { group: string; fields: StackField[] }[] {
  const out: { group: string; fields: StackField[] }[] = [];
  for (const f of fields) {
    let g = out.find((x) => x.group === f.group);
    if (!g) out.push((g = { group: f.group, fields: [] }));
    g.fields.push(f);
  }
  return out;
}

/** stackEdits is what the form changes: the keys whose edited value differs from the effective one. */
export function stackEdits(fields: StackField[], edit: Record<string, string>): Record<string, string> {
  const out: Record<string, string> = {};
  for (const f of fields) if (f.key in edit && edit[f.key] !== f.value) out[f.key] = edit[f.key];
  return out;
}

/** stackMismatch lists the settings that differ between the two nodes (an empty list: the same on both). */
export function stackMismatch(a: StackField[] | undefined, b: StackField[] | undefined): string[] {
  if (!a || !b) return [];
  const bv = new Map(b.map((f) => [f.key, f.value]));
  return a.filter((f) => bv.has(f.key) && bv.get(f.key) !== f.value).map((f) => f.key);
}

export function overriddenCount(fields: StackField[]): number {
  return fields.filter((f) => f.overridden).length;
}

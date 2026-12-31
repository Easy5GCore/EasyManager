// Pure helpers of the Wi-Fi gateway's Monitoring pages (tested in agwmonitor.test.ts). No React, no API calls.
import { rate } from "./agwdata.ts";

export interface AgwSession {
  id: string;
  imsi?: string;
  msisdn?: string;
  mac?: string;
  ip?: string;
  state: string;
  ssid?: string;
  wifi_mode?: string;
  access_mode?: string;
  ap?: string;
  nas_ip?: string;
  apn?: string;
  age_seconds?: number;
  created_at?: string;
}

export interface AgwDm {
  ack?: number;
  nak?: number;
  timeout?: number;
  error?: number;
  last_kind?: string;
  last_result?: string;
  last_at?: string;
}

export interface AgwAp {
  source_ip: string;
  name?: string;
  nas_ip?: string;
  nas_identifier?: string;
  ssid?: string;
  bssid?: string;
  first_seen?: string;
  last_seen?: string;
  auth_requests?: number;
  accounting_requests?: number;
  auth_ok?: number;
  auth_fail?: number;
  auth_challenges?: number;
  sessions?: number;
  dm?: AgwDm | null;
}

export interface AgwTunnel {
  ap_address: string;
  interface?: string;
  first_seen?: string;
  last_seen?: string;
  idle_seconds?: number;
  rx_packets?: number;
  tx_packets?: number;
  rx_bytes?: number;
  tx_bytes?: number;
  keepalives?: number;
  sessions?: number;
}

export interface AgwEventRow {
  id?: number;
  time?: string;
  type?: string;
  result?: string;
  cause?: string;
  imsi?: string;
  msisdn?: string;
  mac?: string;
  ip?: string;
  ssid?: string;
  ap?: string;
  apn?: string;
  detail?: string;
}

/** listOf finds the array in a live view's passed-through answer: {node, <key>: [..]} or {node, <key>: {<key>: [..]}}. */
export function listOf<T>(view: unknown, key: string, inner = key): T[] {
  const v = (view as Record<string, unknown> | null | undefined)?.[key];
  if (Array.isArray(v)) return v as T[];
  const w = (v as Record<string, unknown> | null | undefined)?.[inner];
  return Array.isArray(w) ? (w as T[]) : [];
}

/** tunnelsEnabled reads the tunnels answer's enabled flag (undefined when the view has none yet). */
export function tunnelsEnabled(view: unknown): boolean | undefined {
  const e = ((view as Record<string, unknown> | null | undefined)?.tunnels as Record<string, unknown> | undefined)?.enabled;
  return typeof e === "boolean" ? e : undefined;
}

/** sessionMatches is the sessions page's text search (any of the identifying fields, case-insensitive). */
export function sessionMatches(s: AgwSession, q: string): boolean {
  const n = q.trim().toLowerCase();
  if (!n) return true;
  return [s.imsi, s.msisdn, s.mac, s.ip, s.ssid, s.ap, s.apn, s.nas_ip].some((x) => (x ?? "").toLowerCase().includes(n));
}

/** filterSessions applies the access-mode filter ("all" keeps everything) and the search. */
export function filterSessions(list: AgwSession[], mode: string, q: string): AgwSession[] {
  return list.filter((s) => (mode === "all" || s.access_mode === mode) && sessionMatches(s, q));
}

/** modeCounts counts the sessions per access mode. */
export function modeCounts(list: AgwSession[]): Record<string, number> {
  const out: Record<string, number> = {};
  for (const s of list) {
    const m = s.access_mode || "vlan";
    out[m] = (out[m] ?? 0) + 1;
  }
  return out;
}

/** sessionTone colours a session state: active green, failed red, anything on its way amber. */
export function sessionTone(state: string): "ok" | "warn" | "err" | "neutral" {
  if (state === "active") return "ok";
  if (state === "failed") return "err";
  if (state === "terminated") return "neutral";
  return "warn";
}

/** agoWords says how long ago an RFC 3339 time was ("12 s ago"); "-" without a time. */
export function agoWords(t: string | undefined, now: number): string {
  if (!t) return "-";
  const ms = Date.parse(t);
  if (!Number.isFinite(ms)) return "-";
  return durationWords(Math.max(0, Math.round((now - ms) / 1000))) + " ago";
}

/** durationWords formats seconds as "3 d 4 h", "5 m 2 s", "12 s". */
export function durationWords(sec: number): string {
  if (!Number.isFinite(sec) || sec < 0) return "-";
  const d = Math.floor(sec / 86400);
  const h = Math.floor((sec % 86400) / 3600);
  const m = Math.floor((sec % 3600) / 60);
  const s = Math.floor(sec % 60);
  if (d > 0) return `${d} d ${h} h`;
  if (h > 0) return `${h} h ${m} m`;
  if (m > 0) return `${m} m ${s} s`;
  return `${s} s`;
}

/** eapSuccessRate is success over success plus failure ("-" before any exchange ended). */
export function eapSuccessRate(eap: Record<string, number> | undefined): string {
  const ok = eap?.success ?? 0;
  const bad = eap?.failure ?? 0;
  if (ok + bad <= 0) return "-";
  return `${Math.round((ok * 1000) / (ok + bad)) / 10}%`;
}

/** failureRate is the share of an AP's answered requests that were rejects ("-" without answers). */
export function failureRate(a: { accept: number; reject: number }): string {
  const t = a.accept + a.reject;
  if (t <= 0) return "-";
  return `${Math.round((a.reject * 1000) / t) / 10}%`;
}

/** echoWords names the gtp echo state (1 healthy, 0 unhealthy, anything else unknown). */
export function echoWords(v: number | undefined): "Healthy" | "Unhealthy" | "Unknown" {
  if (v === 1) return "Healthy";
  if (v === 0) return "Unhealthy";
  return "Unknown";
}

/** dmRows turns the "kind/result" counters into rows. */
export function dmRows(dm: Record<string, number> | undefined): { kind: string; result: string; count: number }[] {
  return Object.entries(dm ?? {})
    .map(([k, count]) => {
      const [kind, result] = k.split("/");
      return { kind: kind || "-", result: result || "-", count };
    })
    .sort((a, b) => a.kind.localeCompare(b.kind) || a.result.localeCompare(b.result));
}

export interface IfaceCounters {
  device: string;
  rx_bytes: number;
  tx_bytes: number;
  rx_packets: number;
  tx_packets: number;
  rx_errs: number;
  tx_errs: number;
  rx_drop: number;
  tx_drop: number;
}
export interface IfaceRate {
  device: string;
  rxBytes: number;
  txBytes: number;
  rxPackets: number;
  txPackets: number;
}

/** ifaceRates is the per-second growth of each interface between two samples (zeros without a previous sample). */
export function ifaceRates(prev: Record<string, IfaceCounters> | undefined, cur: IfaceCounters[], seconds: number): IfaceRate[] {
  return cur.map((c) => {
    const p = prev?.[c.device];
    return {
      device: c.device,
      rxBytes: rate(p?.rx_bytes, c.rx_bytes, seconds),
      txBytes: rate(p?.tx_bytes, c.tx_bytes, seconds),
      rxPackets: rate(p?.rx_packets, c.rx_packets, seconds),
      txPackets: rate(p?.tx_packets, c.tx_packets, seconds),
    };
  });
}

/** historyQuery builds the history list's query string (empty values left out, the time window as RFC 3339). */
export function historyQuery(f: { type?: string; result?: string; subscriber?: string; node?: string; windowHours?: number; limit?: number; offset?: number }, now: number): string {
  const p = new URLSearchParams();
  if (f.type) p.set("type", f.type);
  if (f.result?.trim()) p.set("result", f.result.trim());
  if (f.subscriber?.trim()) p.set("subscriber", f.subscriber.trim());
  if (f.node) p.set("node", f.node);
  if (f.windowHours && f.windowHours > 0) p.set("from", new Date(now - f.windowHours * 3600_000).toISOString());
  if (f.limit) p.set("limit", String(f.limit));
  if (f.offset) p.set("offset", String(f.offset));
  return p.toString();
}

/** eventTone colours an event's result: success green, failure and rejects red. */
export function eventTone(result: string | undefined): "ok" | "err" | "neutral" {
  const r = (result ?? "").toLowerCase();
  if (["success", "ok", "accepted", "accept", "active"].includes(r)) return "ok";
  if (["failure", "fail", "failed", "error", "reject", "rejected", "timeout"].includes(r)) return "err";
  return "neutral";
}

/** subscriberOf is the identifier an event row offers for the timeline (IMSI, else MSISDN, else MAC). */
export function subscriberOf(e: { imsi?: string; msisdn?: string; mac?: string }): string {
  return e.imsi || e.msisdn || e.mac || "";
}

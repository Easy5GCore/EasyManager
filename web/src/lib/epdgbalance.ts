// The ePDG pair's load-balancing settings (GET and PUT /epdg/balance): the weights, the hand-back and move limits, the
// call detection and the per-bucket preferred overrides, as the kit's site keys. Pure and tested in epdgbalance.test.ts:
// the normalizer, the kit's bucket split (so the page shows how many buckets each node will prefer before anything is
// saved), validation, and the review's list of changes.

export type Letter = "a" | "b";

export interface BalanceSettings {
  weight_a: number;
  weight_b: number;
  auto_handback: boolean;
  hold_down_min: number;
  max_moves_per_10m: number;
  call_quiet_sec: number;
  call_rtp_bps: number;
  preferred: Record<string, string>;
}
export interface BalanceView {
  supported: boolean;
  buckets: string[];
  settings: BalanceSettings;
  in_sync: boolean;
  differs: string[];
}

export const DEFAULTS: BalanceSettings = { weight_a: 50, weight_b: 50, auto_handback: true, hold_down_min: 10, max_moves_per_10m: 6, call_quiet_sec: 30, call_rtp_bps: 8000, preferred: {} };

const num = (x: unknown, d: number): number => (typeof x === "number" && Number.isFinite(x) ? x : d);
const rec = (x: unknown): Record<string, unknown> => (x !== null && typeof x === "object" && !Array.isArray(x) ? (x as Record<string, unknown>) : {});

export function normBalance(x: unknown): BalanceView {
  const o = rec(x);
  const s = rec(o.settings);
  const pref: Record<string, string> = {};
  for (const [k, v] of Object.entries(rec(s.preferred))) if (v === "a" || v === "b") pref[k] = v;
  return {
    supported: o.supported === true,
    buckets: Array.isArray(o.buckets) ? o.buckets.filter((b): b is string => typeof b === "string") : [],
    settings: {
      weight_a: num(s.weight_a, 50),
      weight_b: num(s.weight_b, 50),
      auto_handback: s.auto_handback !== false,
      hold_down_min: num(s.hold_down_min, 10),
      max_moves_per_10m: num(s.max_moves_per_10m, 6),
      call_quiet_sec: num(s.call_quiet_sec, 30),
      call_rtp_bps: num(s.call_rtp_bps, 8000),
      preferred: pref,
    },
    in_sync: o.in_sync !== false,
    differs: Array.isArray(o.differs) ? o.differs.filter((d): d is string => typeof d === "string") : [],
  };
}

/** split is the kit's bucket_split: node A prefers round(K*wA/(wA+wB)) of the K buckets, at least one per node with a
 * weight, none for a weight of 0, alternating while both have buckets left. */
export function split(k: number, wa: number, wb: number): Letter[] {
  if (k <= 0) return [];
  let na: number;
  if (wa + wb === 0) na = Math.floor(k / 2);
  else if (wa === 0) na = 0;
  else if (wb === 0) na = k;
  else {
    na = Math.floor((2 * k * wa + wa + wb) / (2 * (wa + wb)));
    if (na < 1) na = 1;
    if (na > k - 1) na = k - 1;
  }
  let ra = na;
  let rb = k - na;
  const out: Letter[] = [];
  for (let i = 0; i < k; i++) {
    if (ra > 0 && (i % 2 === 0 || rb === 0)) {
      out.push("a");
      ra--;
    } else if (rb > 0) {
      out.push("b");
      rb--;
    } else {
      out.push("a");
      ra--;
    }
  }
  return out;
}

export interface Preview {
  /** The preferred node per bucket, in bucket order. */
  prefs: Letter[];
  a: number;
  b: number;
  /** Share of the buckets in percent. */
  pctA: number;
  pctB: number;
  overridden: boolean;
}

/** preview: how the buckets split with these settings (the overrides win when every bucket has one). */
export function preview(s: BalanceSettings, buckets: string[]): Preview {
  const over = buckets.length > 0 && buckets.every((a) => s.preferred[a] === "a" || s.preferred[a] === "b");
  const prefs = over ? buckets.map((a) => s.preferred[a] as Letter) : split(buckets.length, s.weight_a, s.weight_b);
  const a = prefs.filter((p) => p === "a").length;
  const b = prefs.length - a;
  const pctA = prefs.length ? Math.round((a / prefs.length) * 100) : 0;
  return { prefs, a, b, pctA, pctB: prefs.length ? 100 - pctA : 0, overridden: over };
}

/** problems: what the kit would refuse (empty: fine). */
export function problems(s: BalanceSettings, buckets: string[]): string[] {
  const p: string[] = [];
  const int = (n: number) => Number.isInteger(n);
  if (!int(s.weight_a) || !int(s.weight_b) || s.weight_a < 0 || s.weight_a > 100 || s.weight_b < 0 || s.weight_b > 100) p.push("The weights are whole numbers from 0 to 100.");
  else if (s.weight_a + s.weight_b === 0) p.push("The weights must not both be 0: no node would take a bucket.");
  if (!int(s.hold_down_min) || s.hold_down_min < 1 || s.hold_down_min > 1440) p.push("Hold-Down is 1 minute to 24 hours (1 to 1440 minutes).");
  if (!int(s.max_moves_per_10m) || s.max_moves_per_10m < 1 || s.max_moves_per_10m > 100) p.push("Max Moves Per 10 Min is 1 to 100.");
  if (!int(s.call_quiet_sec) || s.call_quiet_sec < 1 || s.call_quiet_sec > 3600) p.push("Call Quiet Window is 1 to 3600 seconds.");
  if (!int(s.call_rtp_bps) || s.call_rtp_bps < 1 || s.call_rtp_bps > 10000000) p.push("Call Media Threshold is 1 to 10000000 bytes per second.");
  const set = buckets.filter((a) => s.preferred[a] === "a" || s.preferred[a] === "b").length;
  if (set !== 0 && set !== buckets.length) p.push("Set the preferred node for every bucket, or for none.");
  return p;
}

export const holdDownWords = (min: number): string => (min % 60 === 0 ? `${min / 60} ${min === 60 ? "Hour" : "Hours"}` : `${min} ${min === 1 ? "Minute" : "Minutes"}`);

/** changes: the review's lines, one per setting that differs ("Weight Node A: 50 to 70"). */
export function changes(from: BalanceSettings, to: BalanceSettings, buckets: string[]): string[] {
  const out: string[] = [];
  const row = (label: string, a: string | number, b: string | number) => {
    if (a !== b) out.push(`${label}: ${a} to ${b}`);
  };
  row("Weight Node A", from.weight_a, to.weight_a);
  row("Weight Node B", from.weight_b, to.weight_b);
  row("Auto Hand-Back", from.auto_handback ? "On" : "Off", to.auto_handback ? "On" : "Off");
  row("Hold-Down", holdDownWords(from.hold_down_min), holdDownWords(to.hold_down_min));
  row("Max Moves Per 10 Min", from.max_moves_per_10m, to.max_moves_per_10m);
  row("Call Quiet Window", `${from.call_quiet_sec} s`, `${to.call_quiet_sec} s`);
  row("Call Media Threshold", `${from.call_rtp_bps} B/s`, `${to.call_rtp_bps} B/s`);
  const pf = (s: BalanceSettings, a: string) => (s.preferred[a] ? `Node ${s.preferred[a].toUpperCase()}` : "By Weight");
  for (const a of buckets) row(`Preferred ${a}`, pf(from, a), pf(to, a));
  return out;
}

/** balanceWords: "Target 50 Percent, Actual 62 Percent" for a node's card. */
export const shareWords = (target: number, actual: number): string => `Target ${Math.round(target)}%, Actual ${Math.round(actual)}%`;

/** deviationView: the pair balance's word and tone (under 10 points is fine, under 25 a warning). */
export function deviationView(d: number): { word: string; tone: "ok" | "warn" | "err" } {
  if (d < 10) return { word: `Within ${Math.max(1, Math.ceil(d))} Points`, tone: "ok" };
  if (d < 25) return { word: `${Math.round(d)} Points Off`, tone: "warn" };
  return { word: `${Math.round(d)} Points Off`, tone: "err" };
}

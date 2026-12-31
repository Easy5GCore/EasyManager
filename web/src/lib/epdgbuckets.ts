// The ePDG pair in dual-active mode: its SWu address "buckets" as the Buckets page and the diagram read them. The
// state is the kit's GET /api/v1/buckets through EasyManager (GET /epdg/buckets, the topic status:epdg-buckets).
// Everything here is pure (tested in epdgbuckets.test.ts): normalizers (no list is null), the words and tones, which
// actions are offered and why not, the balance bar, the Switch Mode dialog's offer and its written rollback.

export type Letter = "a" | "b";
export type Tone = "ok" | "warn" | "err" | "info" | "neutral";

export const MODE_DUAL = "dual-active";
export const MODE_AS = "active-standby";
/** The word an operator types to force a move or a drain (it drops calls). */
export const FORCE_WORD = "FORCE";

export interface BucketServing {
  ready: boolean;
  sessions: number;
  calls: number;
  /** Calls that started on the node in the last 24 hours (call history; 0 when not known). */
  calls_24h: number;
  held: number;
  draining: boolean;
  /** Load balancing: the node's weight and its target and actual share of the sessions, in percent. */
  weight: number;
  target_share: number;
  actual_share: number;
}
export interface PairBalance {
  target: Partial<Record<Letter, number>>;
  actual: Partial<Record<Letter, number>>;
  deviation_pct: number;
}
export interface BucketMove {
  at?: string;
  from?: string;
  to?: string;
  reason?: string;
}
export interface Bucket {
  index: number;
  address: string;
  preferred: string;
  holder: string;
  state: string;
  sessions: number;
  calls: number;
  /** Calls that started on the bucket's address in the last 24 hours. */
  calls_24h: number;
  last_move?: BucketMove;
}
export interface EpdgState {
  mode: string;
  control_active: string;
  serving: Partial<Record<Letter, BucketServing>>;
  buckets: Bucket[];
  balance?: PairBalance;
}
export interface BucketsLive {
  node: string;
  supported: boolean;
  epdg: EpdgState;
  term: number;
  hold_down_until: Record<string, string>;
  alerts: string[];
}

/** The hints of the two call counts (Title Case labels, one place for the card and the table). */
export const CALLS_NOW_HINT = "Wi-Fi calls in progress: a voice bearer, or voice-rate media in the last 30 s.";
export const CALLS_24H_HINT = "Wi-Fi calls that started on this node in the last 24 hours, from the call history (media bursts with no IMS call are left out).";

const str = (x: unknown): string => (typeof x === "string" ? x : "");
const num = (x: unknown): number => (typeof x === "number" && Number.isFinite(x) ? x : 0);
const rec = (x: unknown): Record<string, unknown> => (x !== null && typeof x === "object" && !Array.isArray(x) ? (x as Record<string, unknown>) : {});
const arr = (x: unknown): unknown[] => (Array.isArray(x) ? x : []);

function normServing(x: unknown): BucketServing {
  const o = rec(x);
  return { ready: o.ready === true, sessions: num(o.sessions), calls: num(o.calls), calls_24h: num(o.calls_24h), held: num(o.held), draining: o.draining === true, weight: num(o.weight), target_share: num(o.target_share), actual_share: num(o.actual_share) };
}

/** normEpdgState reads the model's pair.epdg (or the live view's epdg): any piece may be missing. */
export function normEpdgState(x: unknown): EpdgState {
  const o = rec(x);
  const sv = rec(o.serving);
  const serving: EpdgState["serving"] = {};
  for (const l of ["a", "b"] as Letter[]) if (sv[l] !== undefined && sv[l] !== null) serving[l] = normServing(sv[l]);
  const buckets = arr(o.buckets).map((b) => {
    const r = rec(b);
    const m = rec(r.last_move);
    const bk: Bucket = { index: num(r.index), address: str(r.address), preferred: str(r.preferred), holder: str(r.holder), state: str(r.state), sessions: num(r.sessions), calls: num(r.calls), calls_24h: num(r.calls_24h) };
    if (m.at || m.to) bk.last_move = { at: str(m.at), from: str(m.from), to: str(m.to), reason: str(m.reason) };
    return bk;
  });
  buckets.sort((p, q) => p.index - q.index);
  const out: EpdgState = { mode: str(o.mode) || MODE_AS, control_active: str(o.control_active), serving, buckets };
  const bo = rec(o.balance);
  if (Object.keys(bo).length > 0) {
    const side = (x: unknown): Partial<Record<Letter, number>> => ({ a: num(rec(x).a), b: num(rec(x).b) });
    out.balance = { target: side(bo.target), actual: side(bo.actual), deviation_pct: num(bo.deviation_pct) };
  }
  return out;
}

export function normBucketsLive(x: unknown): BucketsLive {
  const o = rec(x);
  const hd: Record<string, string> = {};
  for (const [k, v] of Object.entries(rec(o.hold_down_until))) hd[k] = str(v);
  return { node: str(o.node), supported: o.supported === true, epdg: normEpdgState(o.epdg), term: num(o.term), hold_down_until: hd, alerts: arr(o.alerts).map(str) };
}

/** isDual: the pair runs in dual-active mode (a missing or active-standby mode: no, exactly as before buckets). */
export function isDual(s: { mode?: string } | null | undefined): boolean {
  return s?.mode === MODE_DUAL;
}

export const modeWord = (mode: string): string => (mode === MODE_DUAL ? "Dual-Active" : "Active-Standby");
export const nodeWord = (l: string): string => (l ? `Node ${l.toUpperCase()}` : "None");
export const otherNode = (l: string): Letter => (l === "a" ? "b" : "a");

/** stateView: a bucket's state in words and tone. */
export function stateView(state: string): { word: string; tone: Tone } {
  switch (state) {
    case "held":
      return { word: "Held", tone: "ok" };
    case "adopting":
      return { word: "Adopting", tone: "info" };
    case "releasing":
      return { word: "Releasing", tone: "warn" };
    case "moving":
      return { word: "Moving", tone: "warn" };
    case "free":
      return { word: "Free", tone: "err" };
    case "conflict":
      return { word: "Conflict", tone: "err" };
    case "pinned":
      return { word: "Pinned", tone: "warn" };
  }
  return { word: state ? state[0].toUpperCase() + state.slice(1) : "Unknown", tone: "neutral" };
}

export interface Balance {
  total: number;
  a: number;
  b: number;
  none: number;
  /** Buckets at their preferred node. */
  atPreferred: number;
  balanced: boolean;
  /** Share of each node in percent (0 to 100, summing to 100 when there are buckets). */
  pctA: number;
  pctB: number;
  word: string;
  tone: Tone;
}

/** balance: who holds how many buckets and whether each is at its preferred node. */
export function balance(buckets: Bucket[]): Balance {
  const total = buckets.length;
  const a = buckets.filter((b) => b.holder === "a").length;
  const b = buckets.filter((x) => x.holder === "b").length;
  const none = total - a - b;
  const atPreferred = buckets.filter((x) => x.holder !== "" && x.holder === x.preferred).length;
  const balanced = total > 0 && none === 0 && atPreferred === total;
  const pctA = total ? Math.round((a / total) * 100) : 0;
  const pctB = total ? (none ? Math.round((b / total) * 100) : 100 - pctA) : 0;
  let word = "Balanced";
  let tone: Tone = "ok";
  if (total === 0) {
    word = "No Buckets";
    tone = "neutral";
  } else if (none > 0) {
    word = `${none} Without a Holder`;
    tone = "err";
  } else if (!balanced) {
    word = `${total - atPreferred} Away From Preferred`;
    tone = "warn";
  }
  return { total, a, b, none, atPreferred, balanced, pctA, pctB, word, tone };
}

/** lastMoveWords: "Hand-Back, Node B to Node A, 4 Min Ago" ("None" without a move). */
export function lastMoveWords(m: BucketMove | undefined, nowMs: number, age: (iso: string, nowMs: number) => string): string {
  if (!m || (!m.at && !m.to)) return "None";
  const reason = m.reason ? m.reason.replace(/-/g, " ").replace(/\b\w/g, (c) => c.toUpperCase()) : "Move";
  const path = m.from && m.to ? `${nodeWord(m.from)} to ${nodeWord(m.to)}` : m.to ? `To ${nodeWord(m.to)}` : "";
  const when = m.at ? age(m.at, nowMs) : "";
  return [reason, path, when].filter(Boolean).join(", ");
}

/** Which nodes can serve: a node that is not ready or draining takes no bucket. */
export function nodeServes(s: EpdgState, l: Letter): boolean {
  const sv = s.serving[l];
  return !!sv && sv.ready && !sv.draining;
}

export interface Offer {
  can: boolean;
  /** Why not (empty when it can). */
  why: string;
}

const no = (why: string): Offer => ({ can: false, why });
const yes: Offer = { can: true, why: "" };

/** rowMoveOffer: whether the table's Move button of a bucket is on. */
export function rowMoveOffer(s: EpdgState, b: Bucket, canControl: boolean, busy: boolean): Offer {
  if (!canControl) return no("Moving a bucket needs the cluster control permission.");
  if (busy) return no("An ePDG mode switch or upgrade is running.");
  if (!isDual(s)) return no("The pair is not in dual-active mode.");
  if (b.holder !== "a" && b.holder !== "b") return no("No node holds this bucket.");
  if (b.state !== "held") return no(`The bucket is ${stateView(b.state).word.toLowerCase()}: wait until it is held.`);
  const to = otherNode(b.holder);
  if (!nodeServes(s, to)) return no(`${nodeWord(to)} is not serving or is drained.`);
  return yes;
}

/** nodeActionOffer: Drain, Undrain and Restart of a node. */
export function nodeActionOffer(s: EpdgState, kind: "drain" | "undrain" | "restart", l: Letter, canControl: boolean, busy: boolean): Offer {
  if (!canControl) return no("This needs the cluster control permission.");
  if (busy) return no("An ePDG mode switch or upgrade is running.");
  if (kind === "restart") return yes; // allowed in either mode: dual-active restarts it drained
  if (!isDual(s)) return no("The pair is not in dual-active mode.");
  const sv = s.serving[l];
  if (!sv) return no(`${nodeWord(l)} is not serving.`);
  if (kind === "drain") {
    if (sv.draining) return no(`${nodeWord(l)} is drained already.`);
    if (!nodeServes(s, otherNode(l))) return no(`${nodeWord(otherNode(l))} cannot take the buckets: it is not serving or is drained.`);
    return yes;
  }
  return sv.draining ? yes : no(`${nodeWord(l)} is not drained.`);
}

/** pairActionOffer: Hand Back Now and Rebalance Now. */
export function pairActionOffer(s: EpdgState, canControl: boolean, busy: boolean): Offer {
  if (!canControl) return no("This needs the cluster control permission.");
  if (busy) return no("An ePDG mode switch or upgrade is running.");
  if (!isDual(s)) return no("The pair is not in dual-active mode.");
  return balance(s.buckets).balanced ? no("Every bucket is at its preferred node.") : yes;
}

/** forceReady: the typed confirm of a forced action. */
export const forceReady = (typed: string): boolean => typed === FORCE_WORD;

/** answerWords: what the kit's answer to an action says, for the toast. */
export function answerWords(a: { accepted: boolean; reason?: string; moved: string[]; skipped_calls: string[] }): { tone: "ok" | "warn" | "err"; text: string } {
  if (!a.accepted) return { tone: "err", text: a.reason ? `Refused: ${a.reason}` : "Refused." };
  const parts: string[] = [];
  if (a.moved.length) parts.push(`${a.moved.length} ${a.moved.length === 1 ? "bucket" : "buckets"} moved`);
  if (a.skipped_calls.length) parts.push(`${a.skipped_calls.length} left in place because of calls (${a.skipped_calls.join(", ")}): use Force to move them`);
  if (!parts.length) parts.push("Done");
  return { tone: a.skipped_calls.length ? "warn" : "ok", text: parts.join("; ") + "." };
}

// ---------------------------------------------------------------- Switch Mode

export interface ModeNode {
  node: string;
  supported: boolean;
  mode: string;
  role: string;
  commit: string;
  swu_buckets: string;
  epdg_ip: string;
  healthy: boolean;
  held: number;
  error: string;
  /** The node's HA controller version and the mode its controller last heard from its peer. */
  controller: string;
  controller_stale: boolean;
  peer_mode: string;
}
export interface ModeView {
  mode: string;
  nodes: ModeNode[];
  buckets: string[];
  can_dual_active: boolean;
  why_dual_active: string;
  can_active_standby: boolean;
  why_active_standby: string;
  running_job: number;
}

export function normModeView(x: unknown): ModeView {
  const o = rec(x);
  return {
    mode: str(o.mode) || MODE_AS,
    nodes: arr(o.nodes).map((n) => {
      const r = rec(n);
      return { node: str(r.node), supported: r.supported === true, mode: str(r.mode) || MODE_AS, role: str(r.role), commit: str(r.commit), swu_buckets: str(r.swu_buckets), epdg_ip: str(r.epdg_ip), healthy: r.healthy === true, held: num(r.held), error: str(r.error), controller: str(r.controller), controller_stale: r.controller_stale === true, peer_mode: str(r.peer_mode) };
    }),
    buckets: arr(o.buckets).map(str),
    can_dual_active: o.can_dual_active === true,
    why_dual_active: str(o.why_dual_active),
    can_active_standby: o.can_active_standby === true,
    why_active_standby: str(o.why_active_standby),
    running_job: num(o.running_job),
  };
}

/** modeTarget: the mode the Switch Mode button switches to from the current one. */
export const modeTarget = (mode: string): string => (mode === MODE_DUAL ? MODE_AS : MODE_DUAL);

/** modeOffer: whether the switch to the other mode can start, and why not. */
export function modeOffer(v: ModeView | undefined, canControl: boolean): Offer & { target: string } {
  if (!v) return { ...no("Reading the nodes."), target: MODE_DUAL };
  const target = modeTarget(v.mode === "mixed" ? MODE_AS : v.mode);
  if (!canControl) return { ...no("Switching the mode needs the cluster control permission."), target };
  if (v.running_job) return { ...no("A mode switch, upgrade or pairing job is running."), target };
  if (v.mode === "mixed") return { ...no("The two nodes run in different modes: a switch was cut short. Switch the node that is dual-active back to active-standby by hand, or finish the switch."), target };
  const ok = target === MODE_DUAL ? v.can_dual_active : v.can_active_standby;
  const why = target === MODE_DUAL ? v.why_dual_active : v.why_active_standby;
  return ok ? { ...yes, target } : { ...no(why || "Not available."), target };
}

/** modeSteps: the steps the job runs, as the dialog lists them before it starts (the job's own step names). */
export function modeSteps(target: string, noCore: boolean): string[] {
  if (target === MODE_DUAL) {
    const s = [
      "Check both nodes and the bucket addresses",
      "Render dual-active on the control standby",
      "Make Active: the control role moves to the new serving node",
      "Wait for the buckets to be held",
      "Render dual-active on the old control node",
      "Hand back each bucket to its preferred node",
    ];
    if (!noCore) s.push("Core plan: DNS answers every bucket address");
    return [...s, "Final checks on both nodes"];
  }
  const s = ["Check both nodes"];
  if (!noCore) s.push("Core plan: DNS answers the ePDG address only", "Wait for DNS caches");
  return [...s, "Drain the node that is not the control node", "Render active-standby on the drained node", "Make Active: the control role moves to the drained node", "Render active-standby on the old control node", "Final checks on both nodes"];
}

/** rollbackText: what happens when a step fails (written, shown before the switch starts). */
export function rollbackText(target: string): string {
  return target === MODE_DUAL
    ? "If a step fails the job stops and undoes the steps already done, last first: the core plan goes back to what it was, the old control node is rendered active-standby again, the control role goes back to it, and the other node is rendered active-standby again. A failed Make Active also moves the control role back. The tunnels reconnect once for each control move."
    : "If a step fails the job stops and undoes the steps already done, last first: the old control node is rendered dual-active again, the control role moves back, the drained node is rendered dual-active again and undrained, and the core plan gets its extra addresses back. The tunnels reconnect once for each control move.";
}

/** modeOutcome: the words for a finished or failed mode job. */
export function modeOutcome(status: string | undefined, error: string | undefined, target: string): { tone: "ok" | "err" | "info"; text: string } {
  switch (status) {
    case "succeeded":
      return { tone: "ok", text: target === MODE_DUAL ? "The pair runs in dual-active mode: both nodes serve." : "The pair runs in active-standby mode." };
    case "rolled_back":
      return { tone: "err", text: `Stopped and rolled back: ${error || "a step failed"}. The pair is back in ${target === MODE_DUAL ? "active-standby" : "dual-active"} mode.` };
    case "partial":
      return { tone: "err", text: `Stopped, and a rollback step failed: ${error || "a step failed"}. Check both nodes on this page and in the job log before doing anything else.` };
    case "failed":
      return { tone: "err", text: error ? `Stopped: ${error}` : "Stopped at the first step." };
  }
  return { tone: "info", text: "Running." };
}

/** serveWord: a node's card on the diagram and on this page when dual-active: Serving (green) or why not. */
export function serveWord(sv: BucketServing | undefined): { word: string; tone: Tone } {
  if (!sv) return { word: "Not Serving", tone: "err" };
  if (!sv.ready) return { word: "Not Ready", tone: "err" };
  if (sv.draining) return { word: "Draining", tone: "warn" };
  return { word: "Serving", tone: "ok" };
}

/** pairModeWords: the pair's mode as a warning line ("" when both nodes agree): the nodes run different modes while a switch runs or after one failed. */
export function pairModeWarning(v: Pick<ModeView, "mode" | "nodes"> | undefined): string {
  if (!v || v.mode !== "mixed") return "";
  return `Pair Mode: Mixed (${v.nodes.map((n) => `Node ${n.node.toUpperCase()}: ${modeWord(n.mode)}`).join(", ")}). Normal while Switch Mode runs; otherwise finish or undo the switch.`;
}

/** controllerWords: "Node A: v0.6.0-aa.2" with a stale marker; "Not Reported" for a kit that does not say. */
export function controllerWords(n: Pick<ModeNode, "node" | "controller" | "controller_stale">): string {
  return `Node ${n.node.toUpperCase()}: ${n.controller || "Not Reported"}${n.controller_stale ? " (Restart Needed)" : ""}`;
}

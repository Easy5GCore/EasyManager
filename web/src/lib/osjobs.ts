// OS settings: the jobs behind every change. EasyManager's own node and the
// ePDG nodes answer a change with a job (they differ in the field names), and
// these pure helpers bring both to one shape, word the states and work out
// the confirm countdown and the new-address link. Tested in osjobs.test.ts.
import { countdownWords, secondsLeft } from "./network.ts";

export type JobState = "queued" | "running" | "awaiting_confirm" | "succeeded" | "failed" | "reverted" | "canceled";

/** OsJob is one job as the panels read it. */
export interface OsJob {
  id: string;
  kind: string;
  state: JobState;
  progress: number;
  step: string;
  error: string;
  log_tail: string[];
  /** Seconds left to confirm, as the server said at the fetch (0 outside awaiting_confirm). */
  seconds_left: number;
  confirm_on: string[];
  result?: unknown;
}

/** JobRef is what a change answers: the job to follow and what it waits for. */
export interface JobRef {
  job_id: string;
  kind: string;
  state: string;
  confirm_required: boolean;
  confirm_seconds: number;
  confirm_on: string[];
}

type Obj = Record<string, unknown>;
const obj = (v: unknown): Obj => (v && typeof v === "object" && !Array.isArray(v) ? (v as Obj) : {});
const str = (v: unknown): string => (typeof v === "string" ? v : typeof v === "number" ? String(v) : "");
const num = (v: unknown): number => (typeof v === "number" && Number.isFinite(v) ? v : 0);
const strs = (v: unknown): string[] => (Array.isArray(v) ? v.map(str).filter(Boolean) : typeof v === "string" && v ? [v] : []);

const STATES: JobState[] = ["queued", "running", "awaiting_confirm", "succeeded", "failed", "reverted", "canceled"];

/** jobState reads a state word of either node API ("done" is the ePDG's "succeeded"). */
export function jobState(s: unknown): JobState {
  const w = str(s);
  if (w === "done" || w === "ok") return "succeeded";
  if (w === "ended") return "failed";
  return (STATES as string[]).includes(w) ? (w as JobState) : "queued";
}

/** jobStateLabel is the Title Case word of a state. */
export function jobStateLabel(s: JobState): string {
  switch (s) {
    case "queued":
      return "Queued";
    case "running":
      return "Running";
    case "awaiting_confirm":
      return "Waiting for Confirm";
    case "succeeded":
      return "Done";
    case "failed":
      return "Failed";
    case "reverted":
      return "Reverted";
    case "canceled":
      return "Canceled";
  }
}

export type JobTone = "ok" | "warn" | "err" | "info" | "neutral";

/** jobStateTone: green good, red bad, amber while it waits for you. */
export function jobStateTone(s: JobState): JobTone {
  switch (s) {
    case "succeeded":
      return "ok";
    case "failed":
      return "err";
    case "awaiting_confirm":
    case "reverted":
      return "warn";
    case "running":
      return "info";
    default:
      return "neutral";
  }
}

/** isFinished: the job will not change any more. */
export function isFinished(s: JobState): boolean {
  return s === "succeeded" || s === "failed" || s === "reverted" || s === "canceled";
}

/** normalizeJob reads a job of EasyManager (HostJobView) or of an ePDG node (id, state, log, confirm_deadline). */
export function normalizeJob(raw: unknown, nowMs: number = Date.now()): OsJob {
  const o = obj(raw);
  const state = jobState(o.state);
  let left = num(o.seconds_left);
  const dl = str(o.confirm_deadline) || str(o.deadline);
  if (!left && dl && state === "awaiting_confirm") {
    const t = Date.parse(dl);
    if (Number.isFinite(t)) left = Math.max(0, Math.ceil((t - nowMs) / 1000));
  }
  return {
    id: str(o.id) || str(o.job_id),
    kind: str(o.kind),
    state,
    progress: num(o.progress),
    step: str(o.step),
    error: str(o.error),
    log_tail: strs(o.log_tail).length ? strs(o.log_tail) : strs(o.log),
    seconds_left: state === "awaiting_confirm" ? left : 0,
    confirm_on: strs(o.confirm_on),
    result: o.result,
  };
}

/** normalizeRef reads the answer of a change (EasyManager's HostJobRef, or the ePDG's job_id, state and confirm_deadline). */
export function normalizeRef(raw: unknown, kind = ""): JobRef {
  const o = obj(raw);
  const state = jobState(o.state);
  return {
    job_id: str(o.job_id),
    kind: str(o.kind) || kind,
    state: str(o.state),
    confirm_required: o.confirm_required === true || state === "awaiting_confirm" || !!o.confirm_deadline,
    confirm_seconds: num(o.confirm_seconds) || num(o.window_seconds),
    confirm_on: strs(o.confirm_on),
  };
}

/** confirmWords is the countdown line: "Reverting in 1:05". */
export function confirmWords(job: OsJob, fetchedAtMs: number, nowMs: number): string {
  return countdownWords(secondsLeft(job.seconds_left, fetchedAtMs, nowMs));
}

/** hostOf strips a port, brackets and a prefix length from an address a confirm names. */
export function hostOf(addr: string): string {
  let a = addr.trim().replace(/\/\d+$/, "");
  const br = /^\[([^\]]+)\](:\d+)?$/.exec(a);
  if (br) return br[1];
  if ((a.match(/:/g) ?? []).length === 1) a = a.split(":")[0];
  return a;
}

/** portOf is the port a confirm address names ("" when none). */
export function portOf(addr: string): string {
  const a = addr.trim().replace(/\/\d+$/, "");
  const br = /^\[[^\]]+\]:(\d+)$/.exec(a);
  if (br) return br[1];
  const m = /^[^:]+:(\d+)$/.exec(a);
  return m ? m[1] : "";
}

/** confirmHere: the browser is on one of the addresses the confirm must arrive on (or none is demanded). */
export function confirmHere(confirmOn: string[], pageHost: string): boolean {
  if (confirmOn.length === 0) return true;
  const here = pageHost.replace(/^\[|\]$/g, "");
  return confirmOn.some((a) => hostOf(a) === here);
}

/** newAddressUrl is the link to the same page on a new address: https://<address>:<port>/system?tab=network. */
export function newAddressUrl(addr: string, pagePort: string, path = "/system?tab=network"): string {
  const h = hostOf(addr);
  const host = h.includes(":") ? `[${h}]` : h;
  const port = portOf(addr) || pagePort;
  return `https://${host}${port && port !== "443" ? `:${port}` : ""}${path}`;
}

/** The change kinds that wait for a confirm, as pending() looks them up. */
export type ConfirmKind = "access" | "firewall" | "management";

/** kindMatches: a job's kind belongs to a confirm kind ("os.access", "os.firewall", "net.mgmt" or "os.management"). */
export function kindMatches(kind: string, want: ConfirmKind): boolean {
  switch (want) {
    case "access":
      return kind === "os.access";
    case "firewall":
      return kind === "os.firewall";
    case "management":
      return kind === "net.mgmt" || kind === "os.management";
  }
}

/** errorCode is the problem code of a failed call ("os.active": the node is the active one of a pair); "" when none. */
export function errorCode(e: unknown): string {
  return e && typeof e === "object" && typeof (e as { code?: unknown }).code === "string" ? (e as { code: string }).code : "";
}

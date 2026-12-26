// The unified cluster backup page's logic: what a part is called, how a backup and its parts are toned, what the
// restore wizard lets through. Pure (tested in backups.test.ts).

export const RESTORE_WORD = "RESTORE";
export const MIN_PASSPHRASE = 12;

export interface PartLike {
  kind: string;
  product?: string;
  node?: string;
  status: string;
  error?: string;
  size?: number;
  product_version?: string;
}

export interface HintLike {
  kind: string;
  product: string;
  restorable: boolean;
  reason?: string;
  impact: string;
  warning?: string;
  version_note?: string;
  current_version?: string;
  order: number;
}

export type Tone = "ok" | "warn" | "err" | "info" | "neutral";

const PART_NAMES: Record<string, string> = {
  dns: "EasyDNS",
  core: "Packet Core (EasyOpen5GS)",
  ims: "EasyIMS",
  "epdg-a": "ePDG, Node A",
  "epdg-b": "ePDG, Node B",
  easymanager: "EasyManager Database",
};

/** partName is a part's name as the page shows it. */
export function partName(kind: string): string {
  return PART_NAMES[kind] ?? kind;
}

/** partTone: ok green, a part left out because the product was not there or not owned amber, a failed one red. */
export function partTone(status: string): Tone {
  return status === "ok" ? "ok" : status === "skipped" ? "warn" : status === "failed" ? "err" : "neutral";
}

export function partStatusLabel(status: string): string {
  return status === "ok" ? "In the Backup" : status === "skipped" ? "Not Included" : status === "failed" ? "Failed" : status;
}

/** backupTone: a complete backup is green, a partial one amber. */
export function backupTone(status: string): Tone {
  return status === "complete" ? "ok" : status === "partial" ? "warn" : "neutral";
}

export function backupStatusLabel(status: string): string {
  return status === "complete" ? "Complete" : status === "partial" ? "Partial" : status;
}

/** partsSummary says "5 of 6 parts" and names what is missing. */
export function partsSummary(parts: PartLike[]): string {
  const ok = parts.filter((p) => p.status === "ok").length;
  const missing = parts.filter((p) => p.status !== "ok").map((p) => partName(p.kind));
  return missing.length ? `${ok} of ${parts.length} Parts; Missing: ${missing.join(", ")}` : `${ok} of ${parts.length} Parts`;
}

export function fmtBytes(n: number | undefined): string {
  if (n === undefined || n === null) return "—";
  if (n >= 2 ** 30) return `${(n / 2 ** 30).toFixed(1)} GB`;
  if (n >= 2 ** 20) return `${(n / 2 ** 20).toFixed(1)} MB`;
  if (n >= 2 ** 10) return `${(n / 2 ** 10).toFixed(1)} KB`;
  return `${n} bytes`;
}

/** passphraseProblem checks a new passphrase and its confirmation; "" when fine. */
export function passphraseProblem(pass: string, confirm: string): string {
  if ([...pass].length < MIN_PASSPHRASE) return `At least ${MIN_PASSPHRASE} characters.`;
  if (pass !== confirm) return "The two passphrases do not match.";
  return "";
}

export interface JobStepLike {
  seq: number;
  name: string;
  status: string;
  detail?: string;
  error?: string;
}

export interface StepRow {
  seq: number;
  name: string;
  tone: Tone;
  state: string;
  note: string;
}

/** stepRows turns a backup or restore job's steps into the progress card's rows. A backup step that did not fail the job
 * but left a part out says so in its detail ("Not included: ..." or "Failed: ..."): those rows are amber and red. */
export function stepRows(steps: JobStepLike[] | undefined): StepRow[] {
  return (steps ?? []).map((s) => {
    const d = s.detail ?? "";
    let tone: Tone = "neutral";
    let state = "Waiting";
    if (s.status === "running") [tone, state] = ["info", "Running"];
    else if (s.status === "failed") [tone, state] = ["err", "Failed"];
    else if (s.status === "skipped") [tone, state] = ["warn", "Not Included"];
    else if (s.status === "succeeded") {
      if (d.startsWith("Not included: ")) [tone, state] = ["warn", "Not Included"];
      else if (d.startsWith("Failed: ")) [tone, state] = ["err", "Failed"];
      else [tone, state] = ["ok", "Done"];
    } else if (s.status === "compensated" || s.status === "rolled_back") [tone, state] = ["warn", "Rolled Back"];
    return { seq: s.seq, name: s.name, tone, state, note: s.error || d };
  });
}

export interface WizardState {
  passphrase: string;
  inspected: boolean;
  parts: string[];
  confirm: string;
}

export type WizardStep = "open" | "parts" | "confirm";

/** canAdvance says whether the wizard may leave a step. */
export function canAdvance(step: WizardStep, st: WizardState): boolean {
  switch (step) {
    case "open":
      return st.passphrase.length > 0 && st.inspected;
    case "parts":
      return st.parts.length > 0;
    case "confirm":
      return st.parts.length > 0 && st.confirm === RESTORE_WORD;
  }
}

/** defaultParts selects every part that can be restored now. */
export function defaultParts(hints: HintLike[]): string[] {
  return hints.filter((h) => h.restorable).map((h) => h.kind);
}

/** orderedParts puts the chosen parts in the order they will run in. */
export function orderedParts(hints: HintLike[], chosen: string[]): HintLike[] {
  return hints.filter((h) => chosen.includes(h.kind)).sort((a, b) => a.order - b.order);
}

/** restoreWarnings are the warnings to read before typing the word: those of the chosen parts, each once. */
export function restoreWarnings(hints: HintLike[], chosen: string[]): string[] {
  const out: string[] = [];
  for (const h of orderedParts(hints, chosen)) if (h.warning && !out.includes(h.warning)) out.push(h.warning);
  return out;
}

export interface ScheduleLike {
  enabled: boolean;
  frequency: string;
  time: string;
  weekday: number;
  keep: number;
  recipient: string;
}

const DAYS = ["Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"];

export function weekdayName(n: number): string {
  return DAYS[n] ?? "";
}

/** scheduleProblem mirrors the server's checks; "" when the settings are valid. */
export function scheduleProblem(s: ScheduleLike): string {
  if (!/^([01][0-9]|2[0-3]):[0-5][0-9]$/.test(s.time)) return "The time is HH:MM (UTC).";
  if (!Number.isInteger(s.keep) || s.keep < 1 || s.keep > 365) return "Keep is 1 to 365.";
  if (s.recipient && !/^age1[0-9a-z]{58,}$/.test(s.recipient.trim())) return "The key is not an age public key (age1... from age-keygen).";
  if (s.enabled && !s.recipient.trim()) return "A scheduled backup needs an age public key, so no passphrase is kept on EasyManager.";
  return "";
}

/** scheduleWords describes a schedule in one line. */
export function scheduleWords(s: ScheduleLike): string {
  if (!s.enabled) return "Off";
  const when = s.frequency === "weekly" ? `Every ${weekdayName(s.weekday)} at ${s.time} UTC` : `Every day at ${s.time} UTC`;
  return `${when}, Keeping ${s.keep}`;
}

// The Overview's Radio and Voice card (GET /overview/service): how a feature's
// state becomes a colour and a word, which product page a tile opens, and the
// "Label: Value" lines under its number. Pure (tested in servicecard.test.ts).
import { consoleTo } from "./console.ts";

export type ServiceState = "ok" | "degraded" | "down" | "unknown";
export type ServiceTone = "ok" | "warn" | "err" | "neutral";

export interface ServiceHintLike {
  label: string;
  value: string;
  tone: string;
}

export interface ServiceFeatureLike {
  key: string;
  label: string;
  state: string;
  value?: number | null;
  unit: string;
  hints: ServiceHintLike[] | null;
  note: string;
  radios: string[] | null;
}

/** serviceTone: green good, amber degraded, red bad, grey unknown. */
export function serviceTone(state: string): ServiceTone {
  switch (state) {
    case "ok":
      return "ok";
    case "degraded":
      return "warn";
    case "down":
      return "err";
  }
  return "neutral";
}

/** serviceWord is the state in words. */
export function serviceWord(state: string): string {
  switch (state) {
    case "ok":
      return "Up";
    case "degraded":
      return "Degraded";
    case "down":
      return "Down";
  }
  return "Unknown";
}

/** serviceNumber is the tile's big number; "-" when the product reported none (never a made-up figure). */
export function serviceNumber(f: ServiceFeatureLike): string {
  return typeof f.value === "number" ? f.value.toLocaleString("en-US") : "-";
}

/** servicePath is the product page inside EasyManager's console a tile opens. */
export function servicePath(key: string): string {
  switch (key) {
    case "4g":
    case "5g":
      return consoleTo("core", "/ran");
    case "data":
      return consoleTo("core", "/dnn");
    case "volte":
    case "vonr":
      return consoleTo("ims", "/subscribers");
    case "vowifi":
      return consoleTo("ims", "/wifi");
    case "sms":
      return consoleTo("ims", "/sms");
  }
  return "/";
}

/** hintLine is one "Label: Value" line (just the value when there is no label). */
export function hintLine(h: ServiceHintLike): string {
  return h.label ? `${h.label}: ${h.value}` : h.value;
}

/** hintTone maps a hint's tone to the card's tones. */
export function hintTone(t: string): ServiceTone {
  return t === "ok" || t === "err" || t === "warn" ? t : "neutral";
}

export interface ServiceSummary {
  ok: number;
  degraded: number;
  down: number;
  unknown: number;
  tone: ServiceTone;
  text: string;
}

/** serviceSummary counts the features by state for the card's badge: red when any is down, amber when any is degraded, grey when none is known, else green. */
export function serviceSummary(fs: ServiceFeatureLike[]): ServiceSummary {
  const s = { ok: 0, degraded: 0, down: 0, unknown: 0 };
  for (const f of fs) {
    if (f.state === "ok") s.ok++;
    else if (f.state === "degraded") s.degraded++;
    else if (f.state === "down") s.down++;
    else s.unknown++;
  }
  const tone: ServiceTone = s.down ? "err" : s.degraded ? "warn" : s.ok ? "ok" : "neutral";
  const text = !fs.length
    ? "Nothing Reported"
    : s.down
      ? `Down: ${s.down}`
      : s.degraded
        ? `Degraded: ${s.degraded}`
        : s.ok
          ? s.unknown
            ? `All Reported Up (Unknown: ${s.unknown})`
            : "All Up"
          : "Unknown";
  return { ...s, tone, text };
}

/** serviceTip is a tile's hover text: what it counts, the radios and why it is not ok. */
export function serviceTip(f: ServiceFeatureLike): string {
  const parts: string[] = [];
  if (f.unit) parts.push(`The number counts ${f.unit.toLowerCase()}.`);
  if (f.radios && f.radios.length) parts.push(`Radios: ${f.radios.join(", ")}.`);
  if (f.note) parts.push(f.note + (f.note.endsWith(".") ? "" : "."));
  return parts.join(" ") || "Reported by the product.";
}

/** serviceAge is the seconds since the products were read (0 when unknown or in the future). */
export function serviceAge(checkedAt: string | null | undefined, nowMs: number): number {
  if (!checkedAt) return 0;
  const t = Date.parse(checkedAt);
  return Number.isNaN(t) ? 0 : Math.max(0, Math.floor((nowMs - t) / 1000));
}

/** serviceStale: the data is older than three read intervals (the tiles grey out). */
export function serviceStale(ageSeconds: number, intervalSeconds: number): boolean {
  return intervalSeconds > 0 && ageSeconds > 3 * intervalSeconds;
}

/** serviceUpdated is "Updated: N s Ago" (minutes from 120 s). */
export function serviceUpdated(ageSeconds: number): string {
  return ageSeconds < 120 ? `Updated: ${ageSeconds} s Ago` : `Updated: ${Math.floor(ageSeconds / 60)} min Ago`;
}

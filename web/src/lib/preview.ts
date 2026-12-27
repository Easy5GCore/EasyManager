// The mock restore view's logic: how an item's status is toned and named, which items the table shows, and the part
// headers' count chips. Pure (tested in preview.test.ts).

export type ItemStatus = "changed" | "added" | "removed" | "kept" | "unchanged";
export type ChipTone = "ok" | "warn" | "err" | "neutral";

export interface PreviewItemLike {
  id: string;
  group: string;
  kind: string;
  name: string;
  status: string;
  diffable: boolean;
  summary: string;
}

export interface CountsLike {
  changed: number;
  added: number;
  removed: number;
  kept: number;
  unchanged: number;
}

/** The order the chips and the status filter list the statuses in. */
export const STATUS_ORDER: ItemStatus[] = ["changed", "added", "removed", "kept", "unchanged"];

/** Added is green, removed red, changed amber; kept and unchanged are grey (the diff editor's colours). */
export function statusTone(status: string): ChipTone {
  switch (status) {
    case "added":
      return "ok";
    case "removed":
      return "err";
    case "changed":
      return "warn";
    default:
      return "neutral";
  }
}

export function statusLabel(status: string): string {
  return status ? status[0].toUpperCase() + status.slice(1) : "";
}

/** The part header's chips: "Changed: 3", "Added: 1", ... in a fixed order. */
export function countChips(c: CountsLike | undefined): { status: ItemStatus; label: string; n: number; tone: ChipTone }[] {
  return STATUS_ORDER.map((s) => ({ status: s, label: `${statusLabel(s)}: ${c?.[s] ?? 0}`, n: c?.[s] ?? 0, tone: statusTone(s) }));
}

/** A change is anything a restore would alter (changed, added or removed). */
export function isChange(status: string): boolean {
  return status === "changed" || status === "added" || status === "removed";
}

/**
 * filterItems is what the table shows: by default only the changes; showAll adds kept and unchanged items. The text
 * matches the name, kind, group, summary and status (case does not matter; every word must match).
 */
export function filterItems<T extends PreviewItemLike>(items: T[], opts: { showAll: boolean; text: string }): T[] {
  const words = opts.text.toLowerCase().split(/\s+/).filter(Boolean);
  return items.filter((it) => {
    if (!opts.showAll && !isChange(it.status)) return false;
    if (!words.length) return true;
    const hay = `${it.name} ${it.kind} ${it.group} ${it.summary} ${it.status}`.toLowerCase();
    return words.every((w) => hay.includes(w));
  });
}

/** How many items the filter hides, for "Show All (n more)". */
export function hiddenCount(items: PreviewItemLike[]): number {
  return items.filter((it) => !isChange(it.status)).length;
}

/** The Monaco language of an item ("text" is Monaco's plaintext). */
export function monacoLanguage(lang: string | undefined): string {
  switch (lang) {
    case "yaml":
    case "json":
    case "ini":
    case "xml":
    case "sql":
      return lang;
    case "shell":
      return "shell";
    default:
      return "plaintext";
  }
}

/** The part's state as a badge. */
export function partStateLabel(status: string): { label: string; tone: "ok" | "warn" | "err" | "info" | "neutral" } {
  switch (status) {
    case "ok":
      return { label: "Compared", tone: "ok" };
    case "running":
      return { label: "Comparing", tone: "info" };
    case "pending":
      return { label: "Waiting", tone: "neutral" };
    case "unsupported":
      return { label: "Not Supported", tone: "warn" };
    default:
      return { label: "Failed", tone: "err" };
  }
}

/** The total of changes over every part, for the page's summary line. */
export function totalChanges(parts: { counts: CountsLike }[]): number {
  return parts.reduce((n, p) => n + p.counts.changed + p.counts.added + p.counts.removed, 0);
}

/** The item's URL path part: ids hold slashes and colons. */
export function itemPathId(id: string): string {
  return encodeURIComponent(id);
}

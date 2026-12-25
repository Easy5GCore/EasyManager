// The cluster's alerts as the Alerts page and the Overview list them
// (GET /cluster/alerts). Pure (tested in alerts.test.ts).

export type AlertSeverity = "critical" | "warning" | "info";

/** AlertLike is one alert as the API serves it. */
export interface AlertLike {
  key: string;
  severity: AlertSeverity;
  product: string;
  pair: string;
  node: string;
  text: string;
  source: "core" | "cluster" | "manager";
  since: string;
  url: string;
}

/** AlertsLike is GET /cluster/alerts. */
export interface AlertsLike {
  items: AlertLike[];
  polled_at?: string | null;
  adopted: boolean;
  telegram: string;
}

export const SEVERITY_WORDS: Record<AlertSeverity, string> = { critical: "Critical", warning: "Warning", info: "Info" };
export const SEVERITY_TONES: Record<AlertSeverity, "err" | "warn" | "info"> = { critical: "err", warning: "warn", info: "info" };

/** alertCounts counts the alerts per severity. */
export function alertCounts(a: AlertsLike | null | undefined): Record<AlertSeverity, number> & { total: number } {
  const c = { critical: 0, warning: 0, info: 0, total: 0 };
  for (const x of a?.items ?? []) {
    c[x.severity] = (c[x.severity] ?? 0) + 1;
    c.total++;
  }
  return c;
}

/** alertNode is "Core Node A", "EasyIMS Pair", or "EasyManager". */
export function alertNode(x: AlertLike): string {
  if (!x.pair) return x.product;
  return x.node ? `${x.product} Node ${x.node.toUpperCase()}` : `${x.product} Pair`;
}

/** alertLink is where the alert's "Open" goes: an EasyManager path stays in the app, a product's page opens in a new tab. */
export function alertLink(x: AlertLike): { href: string; external: boolean; label: string } | null {
  if (!x.url) return null;
  if (x.url.startsWith("/")) return { href: x.url, external: false, label: "Open Cluster" };
  if (!/^https?:\/\//.test(x.url)) return null;
  return { href: x.url, external: true, label: `Open ${x.product}` };
}

/** sinceWords is how long an alert has stood: "12 s", "5 m", "3 h", "2 d". */
export function sinceWords(since: string, nowMs: number): string {
  const t = Date.parse(since);
  if (Number.isNaN(t)) return "—";
  const s = Math.max(0, Math.round((nowMs - t) / 1000));
  if (s < 90) return `${s} s`;
  if (s < 5400) return `${Math.round(s / 60)} m`;
  if (s < 129600) return `${Math.round(s / 3600)} h`;
  return `${Math.round(s / 86400)} d`;
}

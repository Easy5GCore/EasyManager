// The Cluster's Dashboards page: every product's Grafana dashboards in one
// place. Each product (Packet Core, IMS, EasyDNS) runs its own Grafana behind
// its own web UI at /grafana/; EasyManager reaches it through its product
// proxy (/p/<product>-<a|b>/grafana/...), signed in as the user, so nothing
// here talks to Grafana directly and nothing is exposed outside the proxy.
// The ePDG and EasyManager have no Grafana of their own: their host metrics
// are pushed into the packet core's Prometheus. Pure (tested in
// dashboards.test.ts); it never imports the app's "@/" aliases.
import { nodeRows, type FleetViewLike, type NodeRow } from "./fleet.ts";
import { ownedFor } from "./console.ts";

export type GrafanaProduct = "core" | "ims" | "dns";

/** The products that run a Grafana, in the order the page lists them. */
export const GRAFANA_PRODUCTS: { key: GrafanaProduct; title: string }[] = [
  { key: "core", title: "Packet Core" },
  { key: "ims", title: "IMS" },
  { key: "dns", title: "DNS" },
];

/** The cluster members that have no Grafana: what the page says about them. */
export const NO_GRAFANA: { key: string; title: string; note: string }[] = [
  { key: "epdg", title: "ePDG", note: "The ePDG nodes have no Grafana of their own. Their host metrics are pushed into the packet core's Prometheus (job cluster_hosts)." },
  { key: "manager", title: "EasyManager", note: "EasyManager has no Grafana of its own. Its host metrics are pushed into the packet core's Prometheus (job cluster_hosts)." },
];

/** DashHit is one dashboard of a Grafana search. */
export interface DashHit {
  uid: string;
  title: string;
  /** The Grafana folder; "General" for none. */
  folder: string;
  tags: string[];
}

/** GENERAL is the folder of a dashboard that has none. */
export const GENERAL = "General";

/** safeUid accepts a Grafana dashboard uid: letters, digits, dash and underscore. */
export function safeUid(u: unknown): u is string {
  return typeof u === "string" && /^[A-Za-z0-9_-]{1,64}$/.test(u);
}

/** parseSearch reads Grafana's /api/search?type=dash-db answer; entries that are not dashboards or have no usable uid are left out. */
export function parseSearch(x: unknown): DashHit[] {
  if (!Array.isArray(x)) return [];
  const out: DashHit[] = [];
  const seen = new Set<string>();
  for (const e of x) {
    if (!e || typeof e !== "object") continue;
    const r = e as Record<string, unknown>;
    if (r.type !== undefined && r.type !== "dash-db") continue;
    if (!safeUid(r.uid) || typeof r.title !== "string" || !r.title.trim() || seen.has(r.uid)) continue;
    seen.add(r.uid);
    out.push({
      uid: r.uid,
      title: r.title.slice(0, 200),
      folder: typeof r.folderTitle === "string" && r.folderTitle.trim() ? r.folderTitle.slice(0, 120) : GENERAL,
      tags: Array.isArray(r.tags) ? r.tags.filter((t): t is string => typeof t === "string").slice(0, 30) : [],
    });
  }
  return out;
}

/** FolderGroup is one Grafana folder's dashboards. */
export interface FolderGroup {
  folder: string;
  hits: DashHit[];
}

/** groupByFolder groups dashboards by folder (General last, others by name), each folder's dashboards by title. */
export function groupByFolder(hits: DashHit[]): FolderGroup[] {
  const by = new Map<string, DashHit[]>();
  for (const h of hits) by.set(h.folder, [...(by.get(h.folder) ?? []), h]);
  return [...by.entries()]
    .sort(([a], [b]) => (a === GENERAL ? 1 : 0) - (b === GENERAL ? 1 : 0) || a.localeCompare(b))
    .map(([folder, hs]) => ({ folder, hits: [...hs].sort((x, y) => x.title.localeCompare(y.title)) }));
}

/** filterHits keeps the dashboards whose title, folder or tags contain every word of the query (case does not matter). */
export function filterHits(hits: DashHit[], query: string): DashHit[] {
  const words = query.toLowerCase().split(/\s+/).filter(Boolean);
  if (words.length === 0) return hits;
  return hits.filter((h) => {
    const hay = `${h.title} ${h.folder} ${h.tags.join(" ")}`.toLowerCase();
    return words.every((w) => hay.includes(w));
  });
}

/** mainDashboard is the dashboard that stands for a product in the Overview: its overview or home one, else the first by title. */
export function mainDashboard(hits: DashHit[]): DashHit | undefined {
  const sorted = [...hits].sort((a, b) => a.title.localeCompare(b.title));
  return sorted.find((h) => /(^|-)overview$/.test(h.uid) || h.tags.includes("overview")) ?? sorted.find((h) => /-host$/.test(h.uid)) ?? sorted[0];
}

/** A node of a product, as the page offers it. */
export interface NodeTarget {
  letter: "a" | "b";
  /** The proxy segment: core-a, ims-b. */
  seg: string;
  hostname: string;
  role: string;
  roleWord: string;
  /** false: the node serves no Grafana now (a standby, or a node that does not answer). */
  available: boolean;
  /** Why not (when it is not available). */
  why: string;
}

/** ProductTarget is a product's Grafana as the page reaches it. */
export interface ProductTarget {
  key: GrafanaProduct;
  title: string;
  /** EasyManager owns the product (its pages open through the proxy). */
  owned: boolean;
  nodes: NodeTarget[];
}

/** nodeTarget maps a node row to what the page offers: only the active (or single) node serves Grafana; a standby serves no pages. */
export function nodeTarget(r: NodeRow): NodeTarget {
  const standby = r.role === "standby";
  const down = r.roleWord === "Down";
  const available = !standby && !down;
  return {
    letter: r.letter,
    seg: `${r.kind}-${r.letter}`,
    hostname: r.hostname,
    role: r.role,
    roleWord: r.roleWord,
    available,
    why: standby
      ? `Node ${r.letter.toUpperCase()} is the standby: a standby serves no pages, so its Grafana is not reachable until it is made active.`
      : down
        ? `Node ${r.letter.toUpperCase()} does not answer.`
        : "",
  };
}

/** productTargets lists each Grafana product with its nodes (a single node cluster has one node per product). */
export function productTargets(v: FleetViewLike | null | undefined): ProductTarget[] {
  const rows = nodeRows(v);
  return GRAFANA_PRODUCTS.map((p) => ({
    key: p.key,
    title: p.title,
    owned: !!v?.adopted && ownedFor(v.ownership, p.key),
    nodes: rows.filter((r) => r.kind === p.key).map(nodeTarget),
  }));
}

/** defaultNode is the node shown first: the active (or single) one, else the first that serves, else the first. */
export function defaultNode(t: ProductTarget): NodeTarget | undefined {
  return t.nodes.find((n) => n.available && (n.role === "active" || n.role === "single")) ?? t.nodes.find((n) => n.available) ?? t.nodes[0];
}

/** pickNode is the node for ?n=: the named one when it exists, else the default. */
export function pickNode(t: ProductTarget | undefined, letter: string | undefined): NodeTarget | undefined {
  if (!t) return undefined;
  return t.nodes.find((n) => n.letter === letter) ?? defaultNode(t);
}

/** How a product's Grafana is doing, from the page's last reads. */
export type GrafanaState =
  | { state: "ok"; count: number }
  | { state: "loading" }
  | { state: "not-owned" }
  | { state: "no-nodes" }
  | { state: "no-active"; why: string }
  | { state: "error"; why: string };

/** The state words and the badge tones of the page (green good, red bad, blue standby). */
export function stateView(s: GrafanaState): { word: string; tone: "ok" | "err" | "info" | "neutral" } {
  switch (s.state) {
    case "ok":
      return { word: "Live", tone: "ok" };
    case "loading":
      return { word: "Reading", tone: "neutral" };
    case "not-owned":
      return { word: "Not Owned", tone: "neutral" };
    case "no-nodes":
      return { word: "Not in the Cluster", tone: "neutral" };
    case "no-active":
      return { word: "No Active Node", tone: "err" };
    case "error":
      return { word: "Unreachable", tone: "err" };
  }
}

/** The time ranges offered, as Grafana's from and to. */
export const RANGES: { value: string; label: string; from: string }[] = [
  { value: "15m", label: "15 Minutes", from: "now-15m" },
  { value: "1h", label: "1 Hour", from: "now-1h" },
  { value: "6h", label: "6 Hours", from: "now-6h" },
  { value: "24h", label: "24 Hours", from: "now-24h" },
  { value: "7d", label: "7 Days", from: "now-7d" },
  { value: "30d", label: "30 Days", from: "now-30d" },
];
export const DEFAULT_RANGE = "6h";

/** rangeFrom is Grafana's from for a range value (the default for an unknown one). */
export function rangeFrom(range: string | undefined): string {
  return (RANGES.find((r) => r.value === range) ?? RANGES.find((r) => r.value === DEFAULT_RANGE)!).from;
}

/** The names a dashboard variable has when it chooses a node or host. A variable named instance chooses a network function's instance in these dashboards, not a node, so it is left alone. */
const NODE_VARS = new Set(["node", "host", "hostname", "nodename", "node_name", "server"]);

/** templatingVars reads the variable names of a dashboard's JSON (GET /api/dashboards/uid/<uid>). */
export function templatingVars(x: unknown): string[] {
  const list = (x as { dashboard?: { templating?: { list?: unknown } } } | null)?.dashboard?.templating?.list;
  if (!Array.isArray(list)) return [];
  return list.map((v) => (v && typeof v === "object" ? (v as { name?: unknown }).name : undefined)).filter((n): n is string => typeof n === "string" && /^[A-Za-z0-9_]{1,40}$/.test(n));
}

/** nodeVars maps the chosen node onto the dashboard's variables: var-<name> for each variable that chooses a node or host, set to the node's host name (Node A or Node B when it has none). */
export function nodeVars(names: string[], node: Pick<NodeTarget, "letter" | "hostname"> | undefined): Record<string, string> {
  if (!node) return {};
  const value = node.hostname || `Node ${node.letter.toUpperCase()}`;
  const out: Record<string, string> = {};
  for (const n of names) if (NODE_VARS.has(n.toLowerCase())) out[`var-${n}`] = value;
  return out;
}

export interface FrameOptions {
  range?: string;
  vars?: Record<string, string>;
  theme: "dark" | "light";
  /** Kiosk hides Grafana's own menu and top bar; the page has its own range control. */
  kiosk: boolean;
  refresh?: string;
}

/** dashboardPath is a dashboard's address behind the proxy, without the query. */
export function dashboardPath(seg: string, uid: string): string {
  return `/p/${seg}/grafana/d/${encodeURIComponent(uid)}`;
}

/** dashboardUrl is the address of a dashboard through the proxy: time range, theme, variables and (for the embedded view) kiosk mode. */
export function dashboardUrl(seg: string, uid: string, o: FrameOptions): string {
  const q = new URLSearchParams();
  q.set("orgId", "1");
  q.set("from", rangeFrom(o.range));
  q.set("to", "now");
  q.set("theme", o.theme);
  q.set("refresh", o.refresh ?? "30s");
  for (const [k, v] of Object.entries(o.vars ?? {})) if (/^var-[A-Za-z0-9_]{1,40}$/.test(k)) q.set(k, v);
  return `${dashboardPath(seg, uid)}?${q.toString()}${o.kiosk ? "&kiosk" : ""}`;
}

/** searchUrl is the dashboard search of a node's Grafana through the proxy. */
export function searchUrl(seg: string): string {
  return `/p/${seg}/grafana/api/search?type=dash-db&limit=5000`;
}

/** dashboardMetaUrl is the dashboard's JSON (its variables) through the proxy. */
export function dashboardMetaUrl(seg: string, uid: string): string {
  return `/p/${seg}/grafana/api/dashboards/uid/${encodeURIComponent(uid)}`;
}

export { validateDashSearch, type DashSearch } from "./routesearch.ts";

/** problemDetail reads the detail of a problem document (the proxy's and the product's errors), else the status. */
export function problemDetail(status: number, body: unknown): string {
  const d = (body as { detail?: unknown } | null)?.detail;
  return typeof d === "string" && d ? d : `HTTP ${status}`;
}

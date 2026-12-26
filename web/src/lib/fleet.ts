// The adopted cluster as EasyManager's pages count and list it: the
// Overview's stat cards, the Cluster page's node list and cards, and the
// Adopt page's checks. Pure (tested in fleet.test.ts). It reads the shared
// cluster model's types (lib/cluster.ts) and never changes that file.
import { CLUSTER_KINDS, CLUSTER_PRODUCTS, CLUSTER_TITLES, nodeHealth, roleView, type ClusterKind, type ClusterManager, type ClusterManagerNode, type ClusterModel, type ClusterNode, type ClusterTone } from "./cluster.ts";

/** FleetNodeLike is the stored node (GET /cluster pairs[].nodes[]). */
export interface FleetNodeLike {
  letter: string;
  hostname: string;
  management: string;
  transit: string;
  loopback: string;
  link: string;
  version: string;
  role: string;
  api_url: string;
  cert_pin: string;
  last_seen?: string | null;
}

/** FleetPairLike is the stored pair (GET /cluster pairs[]). */
export interface FleetPairLike {
  kind: string;
  product: string;
  name: string;
  state: string;
  paired: boolean;
  active: string;
  degraded: boolean;
  nodes: FleetNodeLike[] | null;
  updated_at: string;
}

/** FleetViewLike is what GET /cluster answers, as far as these helpers read it. */
export interface FleetViewLike {
  adopted: boolean;
  pairs: FleetPairLike[] | null;
  live: { model?: ClusterModel | null; ok: boolean; polled_at?: string | null; error?: string; failures: number; interval_seconds: number };
  manager: {
    hostname: string;
    management: string;
    transit?: string;
    address?: string;
    /** EasyManager's pair, when it runs in cluster mode (two entries, a then b: role, addresses and health of each); absent for a single EasyManager. */
    nodes?: ClusterManagerNode[] | null;
    version: string;
    uptime_seconds?: number;
    db_ok?: boolean;
    last_poll_ok?: boolean;
    last_poll_at?: string | null;
  };
  /** The packet core's two nodes as EasyManager reaches them (absent in an older server). */
  core?: FleetCoreAccess;
  /** Per pair, in the order core, ims, epdg, dns (absent in an older server). */
  ownership?: OwnershipLike[] | null;
}

/** OwnershipLike is one pair's ownership (GET /cluster ownership[]). */
export interface OwnershipLike {
  product: string;
  state: string;
  label: string;
  since?: string | null;
  token_prefix?: string;
  node?: string;
  record_ok: boolean;
  record_at?: string | null;
  record_error?: string;
  peer_note?: string;
  /** The ePDG: each node's claim (an ePDG node is claimed with its own code). */
  nodes?: { letter: string; owned: boolean; node?: string; token_prefix?: string; since?: string | null; record_ok: boolean; record_error?: string }[] | null;
}

/** FleetCoreEndpoint is one core node's API as EasyManager uses it (GET /cluster core.nodes[]). */
export interface FleetCoreEndpoint {
  letter: string;
  hostname: string;
  url: string;
  adopted: boolean;
  pinned: boolean;
  fingerprint: string;
  reading: boolean;
  role: string;
}

/** FleetCoreAccess is GET /cluster's core. */
export interface FleetCoreAccess {
  nodes: FleetCoreEndpoint[];
  reading: string;
  waiting: boolean;
}

/** readingWords is which core node EasyManager reads from, in words ("Core Node B (Active)"), "" when not known. */
export function readingWords(v: FleetViewLike | null | undefined): string {
  const n = v?.core?.nodes.find((x) => x.reading);
  if (!n) return "";
  const who = n.letter ? `Core Node ${n.letter.toUpperCase()}` : "The Adopted Core Node";
  const role = n.role ? ` (${n.role.charAt(0).toUpperCase()}${n.role.slice(1)})` : "";
  return who + role;
}

/** unconfirmedCoreNode is the core node whose certificate still has to be confirmed (undefined: none waits). */
export function unconfirmedCoreNode(v: FleetViewLike | null | undefined): FleetCoreEndpoint | undefined {
  return v?.core?.nodes.find((x) => !x.pinned && x.letter);
}

/** uptimeWords is a duration in its two largest units: "3 d 4 h", "5 m 10 s". */
export function uptimeWords(seconds: number | undefined): string {
  if (seconds === undefined || seconds < 0) return "—";
  const d = Math.floor(seconds / 86400);
  const h = Math.floor((seconds % 86400) / 3600);
  const m = Math.floor((seconds % 3600) / 60);
  const sec = Math.floor(seconds % 60);
  if (d > 0) return `${d} d ${h} h`;
  if (h > 0) return `${h} h ${m} m`;
  if (m > 0) return `${m} m ${sec} s`;
  return `${sec} s`;
}

/** NodeRow is one node of the cluster: the stored facts, with the live ones over them when the core's view has the node. */
export interface NodeRow {
  /** "core-a", "dns-b": the Cluster page's ?node=. */
  key: string;
  kind: ClusterKind;
  letter: "a" | "b";
  /** "Packet Core Node A". */
  title: string;
  product: string;
  hostname: string;
  management: string;
  transit: string;
  loopback: string;
  link: string;
  version: string;
  role: string;
  roleWord: string;
  roleTone: ClusterTone | "standby";
  /** OK, Failing or Not Known, as the diagram's chip says it. */
  health: { word: string; tone: ClusterTone; why: string };
  apiUrl: string;
  certPin: string;
  lastSeen: string;
  /** The live view has this node (false: only what was stored at adoption or the last good poll). */
  live: boolean;
}

const isKind = (k: string): k is ClusterKind => (CLUSTER_KINDS as string[]).includes(k);

/** livePair is a pair of the core's last view (undefined when the view lacks it). */
function livePair(v: FleetViewLike, kind: string) {
  return (v.live.model?.pairs ?? []).find((p) => p.kind === kind);
}

/** nodeRows lists every node, pair by pair in the model's order, A before B. */
export function nodeRows(v: FleetViewLike | null | undefined): NodeRow[] {
  if (!v?.adopted) return [];
  const out: NodeRow[] = [];
  for (const kind of CLUSTER_KINDS) {
    const stored = (v.pairs ?? []).find((p) => p.kind === kind);
    const lp = livePair(v, kind);
    const known = !!lp && lp.state !== "unknown" && lp.state !== "absent";
    for (const letter of ["a", "b"] as const) {
      const s = (stored?.nodes ?? []).find((n) => n.letter === letter);
      const l: ClusterNode | undefined = (lp?.nodes ?? []).find((n) => n.id === letter);
      if (!s && !l) continue;
      const role = l?.role || s?.role || "unknown";
      const rv = roleView(role, l?.answering);
      const h = l ? nodeHealth(l, known) : { word: "Not Known", tone: "neutral" as ClusterTone, why: "Not in the Core's Last View" };
      out.push({
        key: `${kind}-${letter}`,
        kind,
        letter,
        title: `${CLUSTER_TITLES[kind]} Node ${letter.toUpperCase()}`,
        product: stored?.product || lp?.product || CLUSTER_PRODUCTS[kind],
        hostname: l?.hostname || s?.hostname || "",
        management: l?.management || s?.management || "",
        transit: l?.transit || s?.transit || "",
        loopback: l?.loopback || s?.loopback || "",
        link: l?.link || s?.link || "",
        version: l?.version || s?.version || "",
        role,
        roleWord: rv.word,
        roleTone: rv.tone,
        health: h,
        apiUrl: s?.api_url ?? "",
        certPin: s?.cert_pin ?? "",
        lastSeen: l?.last_heard || s?.last_seen || "",
        live: !!l,
      });
    }
  }
  return out;
}

/** FleetStats are the Overview's figures. */
export interface FleetStats {
  /** Pairs whose state is OK, of the pairs in the stack (absent ones are not counted). */
  pairsHealthy: number;
  pairsTotal: number;
  /** The pairs not OK, as "EasyIMS: Degraded". */
  pairsNotOk: string[];
  /** Nodes whose health is OK, of every node listed. */
  nodesUp: number;
  nodesTotal: number;
  /** The nodes not OK, by title. */
  nodesNotOk: string[];
  /** Each pair's versions, distinct, in node order ("EasyOpen5GS: v1.4.0"). */
  versions: { kind: ClusterKind; product: string; versions: string[] }[];
  /** Pairs whose two nodes run different versions. */
  mixed: string[];
}

const STATE_WORDS: Record<string, string> = { ok: "OK", degraded: "Degraded", down: "Down", unknown: "Unknown", absent: "Not Set Up" };

/** fleetStats counts the cluster for the Overview: the live view when there is one, the stored pairs otherwise. */
export function fleetStats(v: FleetViewLike | null | undefined): FleetStats {
  const st: FleetStats = { pairsHealthy: 0, pairsTotal: 0, pairsNotOk: [], nodesUp: 0, nodesTotal: 0, nodesNotOk: [], versions: [], mixed: [] };
  if (!v?.adopted) return st;
  for (const kind of CLUSTER_KINDS) {
    const stored = (v.pairs ?? []).find((p) => p.kind === kind);
    const lp = livePair(v, kind);
    const state = lp?.state ?? (v.live.model ? "unknown" : stored?.state) ?? "absent";
    if (!stored && !lp) continue;
    if (state === "absent") continue;
    st.pairsTotal++;
    if (state === "ok") st.pairsHealthy++;
    else st.pairsNotOk.push(`${CLUSTER_TITLES[kind]}: ${STATE_WORDS[state] ?? state}`);
  }
  const rows = nodeRows(v);
  for (const r of rows) {
    st.nodesTotal++;
    if (r.health.word === "OK") st.nodesUp++;
    else st.nodesNotOk.push(r.title);
  }
  for (const kind of CLUSTER_KINDS) {
    const vs = rows.filter((r) => r.kind === kind).map((r) => r.version || "Not Known");
    if (vs.length === 0) continue;
    const distinct = [...new Set(vs)];
    st.versions.push({ kind, product: rows.find((r) => r.kind === kind)!.product, versions: distinct });
    if (distinct.length > 1) st.mixed.push(CLUSTER_TITLES[kind]);
  }
  return st;
}

/** liveWords is the live view's state in a few words and a tone: "Live: 4 s Ago", "Core Not Answering: 3 Polls". */
export function liveWords(v: FleetViewLike | null | undefined, nowMs: number): { text: string; tone: ClusterTone } {
  if (!v?.adopted) return { text: "No Cluster Adopted", tone: "neutral" };
  const at = v.live.polled_at ? Date.parse(v.live.polled_at) : NaN;
  const age = Number.isNaN(at) ? "" : `${Math.max(0, Math.round((nowMs - at) / 1000))} s Ago`;
  if (v.live.ok) {
    const stale = !Number.isNaN(at) && nowMs - at > 3 * v.live.interval_seconds * 1000;
    return { text: age ? `Live: Polled ${age}` : "Live", tone: stale ? "warn" : "ok" };
  }
  if (v.live.failures > 0) return { text: `Core Not Answering: ${v.live.failures} ${v.live.failures === 1 ? "Poll" : "Polls"}`, tone: "err" };
  return { text: "Waiting for the First Poll", tone: "neutral" };
}

/** isKindKey checks a ?node= key against the listed nodes. */
export function findNode(rows: NodeRow[], key: string | undefined): NodeRow | undefined {
  return key ? rows.find((r) => r.key === key) : undefined;
}

export { isKind };

/**
 * managerCard is EasyManager's own card for the shared diagram: name, version
 * and the three addresses (management, transit, service /32) as GET /cluster
 * reports them; in cluster mode its nodes (role, addresses, health), which
 * make the diagram draw the pair.
 */
export function managerCard(m: FleetViewLike["manager"]): ClusterManager {
  return {
    name: m.hostname,
    version: m.version,
    management: m.management,
    transit: m.transit || undefined,
    address: m.address || undefined,
    health: m.db_ok && m.last_poll_ok ? "ok" : "failing",
    nodes: m.nodes && m.nodes.length >= 2 ? m.nodes : undefined,
  };
}

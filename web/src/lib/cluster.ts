/*
 * The EasyCore cluster diagram's model: the cluster view (schema
 * easycore.cluster/v1, as the packet core publishes it in GET /ha/cluster
 * and in its link manifests, and EasyManager in its cluster API) turned into
 * what the diagram draws, for every product's HA page alike.
 *
 * The pairs: the packet core, EasyIMS, the ePDG and EasyDNS are always drawn
 * (Not Set Up, or Unknown, when the model says so or lacks them); the Wi-Fi
 * gateway (EasyAGW, kind agw) only when the model carries it and it is part
 * of the stack, so a cluster without one is drawn exactly as before.
 *
 * SHARED FILE: byte-identical in EasyOpen5GS, EasyIMS, EasyDNS and EasyManager
 * (web/src/lib/cluster.ts), with clusterlayout.ts, ClusterDiagram.tsx and the
 * tests listed in cluster.shared.json. Change it in the core first, copy it to the other two
 * and update the hashes there (clustershared.test.ts fails on any drift).
 * Nothing here may depend on one product: the only per-product inputs are
 * which node the page is served from (ClusterHere) and, for each card's Make
 * Active button, the product's wiring (ClusterActions: the user's
 * permission, its own pair's HA status, and its call to its own backend's
 * POST /ha/cluster/switchover, which switches any pair).
 */

export type ClusterKind = "core" | "ims" | "epdg" | "dns" | "agw";
export type ClusterTone = "ok" | "warn" | "err" | "info" | "neutral";

/** The model's version. */
export const CLUSTER_SCHEMA = "easycore.cluster/v1";

/** Every pair kind, in the model's order (the diagram's columns, left to right, are clusterlayout.ts's DRAW_ORDER). */
export const CLUSTER_KINDS: ClusterKind[] = ["core", "ims", "epdg", "dns", "agw"];

/** The pairs every drawing has, whether set up or not; any other kind (the Wi-Fi gateway) is drawn only when the model carries it and it is part of the stack. */
export const ALWAYS_DRAWN: ClusterKind[] = ["core", "ims", "epdg", "dns"];

export interface ClusterAddress {
  address: string;
  purpose: string;
  holder?: string;
}

export interface ClusterHealth {
  link_up?: boolean | null;
  heartbeat_up?: boolean | null;
  replication_ok?: boolean | null;
  replication_lag_seconds?: number | null;
  last_pulse?: string | null;
}

export interface ClusterNode {
  id: string;
  hostname?: string;
  management?: string;
  transit?: string;
  loopback?: string;
  link?: string;
  ns_name?: string;
  role: string;
  answering?: boolean | null;
  version?: string;
  last_heard?: string | null;
  detail?: string;
}

export interface ClusterPair {
  kind: string;
  product: string;
  name?: string;
  state: string;
  paired: boolean;
  active?: string;
  degraded: boolean;
  reason?: string;
  floating?: ClusterAddress[] | null;
  nodes?: ClusterNode[] | null;
  health?: ClusterHealth | null;
  source: string;
  at?: string | null;
  /** Whether the host serving this view can switch the pair over now (POST /ha/cluster/switchover); absent from an older backend: Not Known, so nothing switches. */
  switch?: ClusterSwitchPath | null;
  /** The ePDG pair only (additive; EasyManager adds it): its mode and, in dual-active mode, who holds the control role and every SWu address bucket. Absent: a plain active/standby pair, drawn exactly as before. */
  epdg?: ClusterEpdgState | null;
  /** The Wi-Fi gateway pair only (additive): what its active node serves now (sessions by access mode, STa to the AAA, S2a to the core). Absent (an older producer, or none read): Not Known. */
  agw?: ClusterAgwState | null;
}

/**
 * ClusterAgwState is the Wi-Fi gateway's service as its active node reports
 * it: its sessions, by access mode (auth_only: authentication only, the
 * default; tunnel: GRE from the access points; vlan), its tunnels, its STa
 * (Diameter) to the AAA and its S2a (GTP) path to the core's SMF and UPF.
 * Every field may be missing: not known.
 */
export interface ClusterAgwState {
  sessions?: number | null;
  by_access_mode?: { auth_only?: number | null; tunnel?: number | null; vlan?: number | null } | null;
  default_mode?: string | null;
  tunnels?: number | null;
  /** STa: the AAA it talks to and whether the Diameter connection is up. */
  aaa?: { address?: string | null; connected?: boolean | null } | null;
  /** S2a: the core's GTP-C peer and its echo: healthy, down (or another word: down), unknown. */
  s2a?: { peer?: string | null; echo?: string | null } | null;
  radsec?: boolean | null;
}

/** ClusterEpdgState is the ePDG pair's mode and buckets (dual-active mode: both nodes serve, each holding some SWu addresses). */
export interface ClusterEpdgState {
  mode: string;
  control_active?: string;
  serving?: Record<string, { ready: boolean; sessions?: number; calls?: number; held: number; draining: boolean }> | null;
  buckets?: { index: number; address: string; preferred: string; holder?: string; state: string }[] | null;
}

/** dualActive: the pair runs the ePDG in dual-active mode (a missing or other mode: no, nothing changes). */
const dualActive = (kind: ClusterKind, p: ClusterPair): boolean => kind === "epdg" && p.epdg?.mode === "dual-active";

/** ClusterSwitchPath is whether this host has a working path to switch a pair over now: available, or the reason it has none (the link down, the pair not set up; empty when available). */
export interface ClusterSwitchPath {
  available: boolean;
  reason?: string;
}

/** One end of a BGP session: the pair's kind and its node. */
export interface ClusterBGPEnd {
  pair: string;
  node: string;
}

/** One BGP session from a core node to a node of another pair, as that core node's FRR reads it. */
export interface ClusterBGPSession {
  from: ClusterBGPEnd;
  to: ClusterBGPEnd;
  /** The neighbor address the core node peers with. */
  address?: string;
  /** FRR's word: Established, Active, Connect, OpenSent, OpenConfirm, Idle. */
  state: string;
  up_since?: string | null;
  prefixes_sent?: number | null;
  prefixes_received?: number | null;
}

/**
 * ClusterManager is the cluster's EasyManager, when it has one: a single VM
 * on the management network and the L3 transit, with its own service /32, or
 * (with two nodes) an active/standby pair like the products', the /32 floating
 * between them. The diagram draws a single VM as one more node, attached to
 * the top tube only, and a pair as a column of two cards, Node A to the top
 * tube and Node B to the bottom one, with the heartbeat between them. It comes from the model's optional `manager` (a core that reports one),
 * or from the page that is EasyManager itself (the diagram's `manager` input,
 * which wins); absent, the drawing is exactly the cluster of pairs.
 */
export interface ClusterManagerNode {
  id: "a" | "b";
  name: string;
  /** The node's role in the manager pair; "unknown" when the reporter cannot tell (the core's owner record carries no role). */
  role: "active" | "standby" | "unknown";
  management?: string;
  transit?: string;
  loopback?: string;
  health: "ok" | "failing" | "unknown";
  /** When the pair last heard this node (the heartbeat line's end label). */
  last_heard?: string | null;
  /** Where to open this node's own web UI. */
  url?: string;
}

export interface ClusterManager {
  name: string;
  version?: string;
  management?: string;
  transit?: string;
  /** The service /32 (with two nodes: the floating address, held by the active node). */
  address?: string;
  health: "ok" | "failing" | "unknown";
  /** The manager's nodes when it runs as an active/standby pair (two entries, a then b); with none or one, it is drawn as the single node it is. */
  nodes?: ClusterManagerNode[] | null;
  seen_at?: string | null;
  /** Where to open EasyManager (a link on its card when set). */
  url?: string;
}

export interface ClusterModel {
  schema: string;
  at: string;
  reporter: string;
  pairs?: ClusterPair[] | null;
  /** The cluster's EasyManager, when it has one; absent from a core that does not report it. */
  manager?: ClusterManager | null;
  /** Every BGP session of the core nodes with the other pairs' nodes; absent from an older core (not reported). */
  bgp?: ClusterBGPSession[] | null;
}

/** ClusterHere is the node this page is served from: its pair's kind and the node (a or b). */
export interface ClusterHere {
  kind: ClusterKind;
  node: string;
}

/** The pair titles, as the diagram heads each column. */
export const CLUSTER_TITLES: Record<ClusterKind, string> = { core: "Packet Core", ims: "EasyIMS", epdg: "ePDG", dns: "EasyDNS", agw: "Wi-Fi Gateway" };

/** The pairs that take the UE pools from the core over eBGP: a line per session, each core node with each of their nodes, "Not Configured" until sessions exist. */
export const BGP_KINDS: ClusterKind[] = ["ims", "dns"];

/** Why a pair has no BGP, on its header (shown while it has no sessions). */
export const BGP_NONE_NOTE: Partial<Record<ClusterKind, string>> = { epdg: "BGP: None Needed, User Plane in GTP to the UPF", agw: "BGP: None Needed, User Plane in GTP to the UPF" };

/** The pairs' short names on a BGP session's label ("Core A → IMS B"). */
export const CHIP_NAMES: Record<ClusterKind, string> = { core: "Core", ims: "IMS", epdg: "ePDG", dns: "DNS", agw: "AGW" };

/** The products' names when the model gives none. */
export const CLUSTER_PRODUCTS: Record<ClusterKind, string> = { core: "EasyOpen5GS", ims: "EasyIMS", epdg: "EasyCore-ePDG", dns: "EasyDNS", agw: "EasyAGW" };

/** The node's own /32 row label: the core and EasyIMS peer over BGP from it; EasyDNS serves its name server on it; the Wi-Fi gateway sends S2a and STa from it. */
const LOOPBACK_LABEL: Record<ClusterKind, string> = { core: "BGP /32", ims: "BGP /32", epdg: "Loopback", dns: "NS /32", agw: "Loopback" };

/** Purpose words of the floating addresses. */
export const PURPOSE_WORDS: Record<string, string> = {
  "core-nf": "Core NF",
  ims: "IMS",
  epdg: "SWu",
  aaa: "AAA",
  "epdg-service": "ePDG",
  "dns-auth": "Authoritative",
  "dns-recursive": "Recursive",
  agw: "RADIUS",
  "agw-tunnel": "Tunnel",
  "agw-service": "AGW",
};

/** Where an entry was read from, in words. */
export const SOURCE_WORDS: Record<string, string> = {
  local: "Its Own HA Controller",
  link: "The Link Heartbeat",
  owner: "The EasyDNS API",
  poll: "Each Node's Role",
  none: "Nothing to Read",
};

/** The pair states in words and tones. */
export const STATE_VIEW: Record<string, { word: string; tone: ClusterTone }> = {
  ok: { word: "OK", tone: "ok" },
  degraded: { word: "Degraded", tone: "warn" },
  down: { word: "Down", tone: "err" },
  unknown: { word: "Unknown", tone: "neutral" },
  absent: { word: "Not Set Up", tone: "neutral" },
};

/** Two-column pills show at most this many floating addresses; single-column ones three. */
export const PILLS_TWO_COL = 6;
export const PILLS_ONE_COL = 3;

export const capFirst = (s: string) => (s ? s[0].toUpperCase() + s.slice(1) : s);
export const nodeTitle = (id: string) => `Node ${id.toUpperCase()}`;

/** ageWords is how long ago an instant was: "Now", "4 s Ago", "3 Min Ago", "2 h Ago"; "" when unknown. */
export function ageWords(iso: string | null | undefined, nowMs: number): string {
  if (!iso) return "";
  const t = Date.parse(iso);
  if (Number.isNaN(t) || t <= 0) return "";
  const s = Math.max(0, Math.round((nowMs - t) / 1000));
  if (s < 2) return "Now";
  if (s < 120) return `${s} s Ago`;
  if (s < 7200) return `${Math.round(s / 60)} Min Ago`;
  if (s < 172800) return `${Math.round(s / 3600)} h Ago`;
  return `${Math.round(s / 86400)} Days Ago`;
}

/** durationWords: "0.4 s", "12 s", "3 Min". */
export function durationWords(sec: number): string {
  if (sec < 10) return `${Math.round(sec * 10) / 10} s`;
  if (sec < 120) return `${Math.round(sec)} s`;
  return `${Math.round(sec / 60)} Min`;
}

/** upWords is a session's uptime: "40 s", "12 Min", "5 h 3 Min", "2 d 21 h". */
export function upWords(sec: number): string {
  const s = Math.max(0, Math.floor(sec));
  if (s < 60) return `${s} s`;
  if (s < 3600) return `${Math.floor(s / 60)} Min`;
  if (s < 86400) return `${Math.floor(s / 3600)} h ${Math.floor((s % 3600) / 60)} Min`;
  return `${Math.floor(s / 86400)} d ${Math.floor((s % 86400) / 3600)} h`;
}

/** roleView: a node's role as the diagram writes and colours it. */
export function roleView(role: string, answering?: boolean | null): { word: string; tone: ClusterTone | "standby" } {
  if (answering === false) return { word: "Down", tone: "err" };
  switch (role) {
    case "active":
      return { word: "Active", tone: "ok" };
    case "standby":
      return { word: "Standby", tone: "standby" };
    case "single":
      return { word: "Single", tone: "ok" };
    case "promoting":
      return { word: "Promoting", tone: "warn" };
    case "demoting":
      return { word: "Demoting", tone: "warn" };
    case "fault":
      return { word: "Fault", tone: "err" };
    default:
      return { word: "Unknown", tone: "neutral" };
  }
}

export interface ClusterRow {
  k: string;
  v: string;
  mono: boolean;
  tone?: ClusterTone;
}

export interface ClusterPill {
  address: string;
  purpose: string;
}

export interface ClusterNodeView {
  id: "a" | "b";
  title: string;
  /** The host name (mono), or what is known instead. */
  subtitle: string;
  subtitleMono: boolean;
  role: string;
  roleWord: string;
  roleTone: ClusterTone | "standby";
  /** The node is not known (the pair is unknown or not set up, or the node is missing): drawn grey. */
  greyed: boolean;
  /** There is no such node: a single node's empty B slot. */
  empty: boolean;
  rows: ClusterRow[];
  /** The node holds the pair's floating addresses (and announces them). */
  holds: boolean;
  pills: ClusterPill[];
  pillsMore: number;
  /** What the pill area says when the node holds none. */
  pillNote: string;
  pillTone: ClusterTone;
  floatCount: number;
  here: boolean;
  /** The node's path to the transit: up, down (it does not answer) or not known. */
  attach: "up" | "down" | "unknown";
  /** The ePDG in dual-active mode: the node serves (its ePDG is ready and not drained), whichever its control role: drawn like an active node's port. */
  serving?: boolean;
  /** The node's own health, the chip beside its role in its card (word "" for an empty slot: no chip). */
  health: ClusterHealthView;
}

/** ClusterHealthView is one node's own health: OK (green), Failing (red: it does not answer, is in fault or reports a fault) or Not Known (grey); why says what it rests on. */
export interface ClusterHealthView {
  word: "" | "OK" | "Failing" | "Not Known";
  tone: ClusterTone;
  why: string;
}

export interface ClusterLineView {
  key: "link" | "heartbeat" | "replication";
  title: string;
  detail: string;
  tone: ClusterTone;
  dashed: boolean;
  /** The replication's arrow: down (A to B), up (B to A), none. */
  arrow: "down" | "up" | "";
  /** Changes on every new heartbeat: the line glows once per change. */
  pulseKey: string;
  /** What each end of the line says (Node A's end, then Node B's): the node's ha0 address, when the pair last heard it, whether it sends or receives the copy; "—" when not known. */
  ends: [string, string];
  /** The ends are addresses (drawn mono). */
  endsMono: boolean;
}

export interface ClusterPairView {
  kind: ClusterKind;
  title: string;
  product: string;
  name: string;
  state: string;
  stateWord: string;
  stateTone: ClusterTone;
  reason: string;
  /** "Read: The Link Heartbeat, 4 s Ago". */
  source: string;
  greyed: boolean;
  active: string;
  holder: string;
  paired: boolean;
  /** Floating pills: two per row (one purpose) or one per row with the purpose. */
  twoCol: boolean;
  /** The pair's state in its header when it is not simply OK ("State: Degraded", in its tone); null when the pair is OK with both nodes. */
  stateLine: ClusterNote | null;
  /** The lines under the pair's header: its BGP with the core, its other link to the core, or why it has no BGP. */
  notes: ClusterNote[];
  nodes: [ClusterNodeView, ClusterNodeView];
  lines: ClusterLineView[];
  /** Why this host cannot switch the pair over now (the model's switch; Not Known when it lacks one); null: it can. */
  switchNo: ClusterNo | null;
  /** The Wi-Fi gateway pair only: the model's agw block (null: not reported). */
  agw?: ClusterAgwState | null;
}

/** ClusterNote is one line under a pair's header, in its tone ("BGP: 4 of 4 Established", green). */
export interface ClusterNote {
  text: string;
  tone: ClusterTone;
}

/** ClusterSessionView is one BGP session, drawn as its own line from its core node to the other pair's node. */
export interface ClusterSessionView {
  /** The core node's id and the other node's: "ab" is Core A with the pair's Node B. */
  key: string;
  from: "a" | "b";
  to: "a" | "b";
  /** "Core A → IMS B". */
  title: string;
  /** The state: "Established: Up 2 d 21 h", "Down: Active", "Not Configured", "Not Known". */
  detail: string;
  /** The prefixes the core node sends and receives: "Sent: 3, Received: 1" ("" when not reported). */
  figures: string;
  tone: ClusterTone;
  dashed: boolean;
  /** Established. */
  up: boolean;
  /** The active core node's session with the pair's active node, Established: it carries the routes now (it flows). */
  live: boolean;
  /** The hover text: every figure of the session. */
  tip: string;
  /** The end labels: the core node's end, then the other pair's node's. */
  ends: [ClusterEnd, ClusterEnd];
}

/**
 * ClusterEnd is one end of a BGP session as its end label says it: the core
 * node's end names the session ("Core A → IMS B") and gives the state as that
 * node's FRR reads it; the other end names its node and the address the core
 * peers with ("IMS B: 192.0.2.10") and the state as it follows from that.
 * figure: the routes that end announces ("Announces: 3", "" when not
 * reported).
 */
export interface ClusterEnd {
  title: string;
  state: string;
  figure: string;
}

export interface ClusterLinkView {
  /** "bgp:ims", "bgp:dns" (a BGP bundle) or the pair's service link: "epdg", "dns", "agw:s2a" (the Wi-Fi gateway's to the core), "agw:sta" (its to the ePDG's AAA). */
  key: string;
  bgp: boolean;
  from: ClusterKind;
  to: ClusterKind;
  title: string;
  lines: string[];
  tone: ClusterTone;
  dashed: boolean;
  /** Working: both ends serve (BGP: a session is Established). */
  up: boolean;
  /** BGP: the live session (the active core node's with the pair's active node) is Established. */
  live: boolean;
  /** BGP: every session, a line each, core node a first, then the pair's node a first (none when the pair is not set up). */
  sessions: ClusterSessionView[];
  /** The line under the other pair's header that says how this link is. */
  note: ClusterNote;
  pulseKey: string;
}

/**
 * ClusterManagerPairView is the EasyManager's pair as the diagram draws it:
 * the same shape the products' pairs have where the drawing and Make Active
 * read them (kind "manager": its own action kind, its call is the host app's).
 */
export interface ClusterManagerPairView {
  kind: "manager";
  title: string;
  twoCol: false;
  active: "" | "a" | "b";
  nodes: [ClusterNodeView, ClusterNodeView];
  lines: ClusterLineView[];
  switchNo: ClusterNo | null;
  greyed: boolean;
}

/** ClusterManagerView is the EasyManager as the diagram draws it: one node (always Node A's row, so its drop goes up to the top tube) or its pair, its header words and its link. */
export interface ClusterManagerView {
  title: string;
  /** The manager's name (its card's host name line and its header). */
  name: string;
  /** "Seen: 3 s Ago", or "" when not reported. */
  seen: string;
  /** The card's node: the same shape as every node's, so the card's header is laid out alike (with a pair: Node A's). */
  node: ClusterNodeView;
  /** The pair (two nodes, a heartbeat between them), or null: the single node above. */
  pair: ClusterManagerPairView | null;
  /** Where "Open EasyManager" goes; "" when not set. */
  url: string;
}

export interface ClusterView {
  pairs: ClusterPairView[];
  /** The cluster's EasyManager, or null (the drawing has no such node). */
  manager: ClusterManagerView | null;
  links: ClusterLinkView[];
  reporter: string;
  at: string;
  /** "Cluster View: From Core Node B, 3 s Ago". */
  footer: string;
  /** The transit's title: L3 when any node has a transit address. */
  transit: string;
  /** The whole picture in words, for screen readers. */
  summary: string;
  here: ClusterHere | null;
}

/** managerHealth words a manager's (or a manager node's) health. */
function managerHealth(h: string | undefined): ClusterHealthView {
  return h === "ok" ? { word: "OK", tone: "ok", why: "Reports Itself Healthy" } : h === "failing" ? { word: "Failing", tone: "err", why: "Reports a Fault" } : { word: "Not Known", tone: "neutral", why: "Not Known" };
}

/** managerPair is the EasyManager's pair as the diagram draws it, from its two nodes (the first two of m.nodes, a then b). */
function managerPair(m: ClusterManager, nodes: ClusterManagerNode[], nowMs: number): ClusterManagerPairView {
  const [na, nb] = [nodes[0], nodes[1]];
  const active: "" | "a" | "b" = na.role === "active" && nb.role !== "active" ? "a" : nb.role === "active" && na.role !== "active" ? "b" : "";
  const row = (k: string, v: string | undefined): ClusterRow => ({ k, v: v || "\u2014", mono: !!v });
  const view = (n: ClusterManagerNode, id: "a" | "b"): ClusterNodeView => {
    const health = managerHealth(n.health);
    const rv = roleView(n.role || "unknown", n.health === "failing" ? false : undefined);
    const holds = active === id && !!m.address;
    const other = active && active !== id ? nodeTitle(active) : "";
    return {
      id,
      title: nodeTitle(id),
      subtitle: n.name || m.name || "Host Name Not Known",
      subtitleMono: !!(n.name || m.name),
      role: n.role || "unknown",
      roleWord: rv.word,
      roleTone: rv.tone,
      greyed: n.health === "unknown" && rv.tone === "neutral",
      empty: false,
      rows: [row("MGMT", n.management), row("Transit", n.transit), row("Loopback", n.loopback), row("Version", m.version)],
      holds,
      pills: holds ? [{ address: m.address as string, purpose: "Service" }] : [],
      pillsMore: 0,
      pillNote: !m.address ? "None" : other ? `None: ${other} Holds It` : "None: No Node Holds It",
      pillTone: !m.address || other ? "neutral" : "warn",
      floatCount: holds ? 1 : 0,
      here: false,
      attach: n.health === "failing" ? "down" : n.health === "ok" ? "up" : "unknown",
      health,
    };
  };
  const known = nodes.slice(0, 2).some((n) => n.health !== "unknown");
  const up = nodes[0].health === "failing" || nodes[1].health === "failing" ? false : nodes[0].health === "ok" && nodes[1].health === "ok" ? true : null;
  const heard = (n: ClusterManagerNode): string => `Heard: ${ageWords(n.last_heard, nowMs) || NO_END}`;
  const nv: [ClusterNodeView, ClusterNodeView] = [view(na, "a"), view(nb, "b")];
  return {
    kind: "manager",
    title: "EasyManager",
    twoCol: false,
    active,
    nodes: nv,
    lines: [lineOf("heartbeat", "Heartbeat", up, m.seen_at ?? "", known, [heard(na), heard(nb)])],
    switchNo: null,
    greyed: !known,
  };
}

/** managerView is the EasyManager as the diagram draws it (null: none, or not a manager). */
export function managerView(m: ClusterManager | null | undefined, nowMs: number): ClusterManagerView | null {
  if (!m || typeof m !== "object" || typeof m.name !== "string") return null;
  const health = managerHealth(m.health);
  const age = ageWords(m.seen_at, nowMs);
  const url = typeof m.url === "string" ? m.url : "";
  const nodes = Array.isArray(m.nodes) ? m.nodes.filter((n) => n && typeof n === "object") : [];
  if (nodes.length >= 2) {
    const pair = managerPair(m, nodes, nowMs);
    return { title: "EasyManager", name: m.name, seen: age ? `Seen: ${age}` : "", node: pair.nodes[0], pair, url };
  }
  const row = (k: string, v: string | undefined): ClusterRow => ({ k, v: v || "\u2014", mono: !!v });
  const node: ClusterNodeView = {
    id: "a",
    title: "Node",
    subtitle: m.name || "Name Not Known",
    subtitleMono: !!m.name,
    role: "single",
    roleWord: "Single Node",
    roleTone: health.tone === "err" ? "err" : health.tone === "ok" ? "ok" : "neutral",
    greyed: health.word === "Not Known",
    empty: false,
    rows: [row("MGMT", m.management), row("Transit", m.transit), row("Service /32", m.address), row("Version", m.version)],
    holds: false,
    pills: [],
    pillsMore: 0,
    pillNote: "",
    pillTone: "neutral",
    floatCount: 0,
    here: false,
    attach: m.health === "failing" ? "down" : m.health === "ok" ? "up" : "unknown",
    health,
  };
  return { title: "EasyManager", name: m.name, seen: age ? `Seen: ${age}` : "", node, pair: null, url };
}

const isKind = (k: string): k is ClusterKind => (CLUSTER_KINDS as string[]).includes(k);
const serving = (p: ClusterPairView) => p.state === "ok" || p.state === "degraded";

/** unknownPair is the entry of a kind the model does not carry. */
function unknownPair(kind: ClusterKind, reason: string): ClusterPair {
  return { kind, product: CLUSTER_PRODUCTS[kind], state: "unknown", paired: false, degraded: false, reason, floating: [], nodes: [], source: "none" };
}

/**
 * pairsOf is the model's pairs, in order, one per kind: the four drawn
 * always (ALWAYS_DRAWN; a kind the model lacks is unknown), then the Wi-Fi
 * gateway only when the model carries it and it is part of the stack (not
 * absent).
 */
export function pairsOf(m: ClusterModel | null | undefined): ClusterPair[] {
  const got = new Map<string, ClusterPair>();
  for (const p of m?.pairs ?? []) if (p && isKind(p.kind) && !got.has(p.kind)) got.set(p.kind, p);
  const why = !m ? "the cluster view is not available" : m.schema && m.schema !== CLUSTER_SCHEMA ? `the cluster view is in an unknown schema (${m.schema})` : "the cluster view does not carry this pair";
  return CLUSTER_KINDS.flatMap((k) => {
    const p = got.get(k);
    if (ALWAYS_DRAWN.includes(k)) return [p ?? unknownPair(k, why)];
    return p && p.state !== "absent" ? [p] : [];
  });
}

/** NO_END is what a line's end says when there is nothing known to say, as a card's empty row. */
const NO_END = "—";

function lineOf(key: "link" | "heartbeat", title: string, up: boolean | null | undefined, pulse: string, known: boolean, ends: [string, string]): ClusterLineView {
  const e = { ends, endsMono: key === "link" };
  if (!known) return { key, title, detail: "Not Known", tone: "neutral", dashed: true, arrow: "", pulseKey: "", ...e };
  if (up == null) return { key, title, detail: "Not Reported", tone: "neutral", dashed: true, arrow: "", pulseKey: "", ...e };
  return up ? { key, title, detail: "Up", tone: "ok", dashed: false, arrow: "", pulseKey: pulse, ...e } : { key, title, detail: key === "heartbeat" ? "Lost" : "Down", tone: "err", dashed: true, arrow: "", pulseKey: "", ...e };
}

/**
 * pairLines are the lines between a pair's two nodes: the pair link (ha0),
 * the heartbeat and, where the pair has databases to copy or reports it,
 * the replication from the active node. A single node has no pair link.
 * Each line's ends say what is at that end: the node's ha0 address, when
 * the pair last heard the node, whether it sends or receives the copy.
 */
export function pairLines(p: ClusterPair, kind: ClusterKind, known: boolean, nowMs = Date.now()): ClusterLineView[] {
  const nodeOf = (id: "a" | "b") => (p.nodes ?? []).find((x) => x.id === id);
  const both = (f: (n: ClusterNode | undefined) => string): [string, string] => (known ? [f(nodeOf("a")), f(nodeOf("b"))] : [NO_END, NO_END]);
  const addr = both((n) => n?.link || NO_END);
  if (known && !p.paired) return [{ key: "link", title: "ha0 Link", detail: "Single Node", tone: "neutral", dashed: true, arrow: "", pulseKey: "", ends: [addr[0], NO_END], endsMono: true }];
  const h = p.health ?? null;
  const pulse = h?.last_pulse ?? "";
  const heard = both((n) => `Heard: ${ageWords(n?.last_heard, nowMs) || NO_END}`);
  const out = [lineOf("link", "ha0 Link", h?.link_up, pulse, known, addr), lineOf("heartbeat", "Heartbeat", h?.heartbeat_up, pulse, known, heard)];
  const reported = h != null && (h.replication_ok != null || h.replication_lag_seconds != null);
  if (reported || kind === "core" || kind === "ims") {
    const from = p.active === "a" || p.active === "b" ? p.active : "";
    const roles: [string, string] = known && reported && from ? (from === "a" ? ["Sends", "Receives"] : ["Receives", "Sends"]) : [NO_END, NO_END];
    const e = { ends: roles, endsMono: false };
    let l: ClusterLineView;
    if (!known) l = { key: "replication", title: "Replication", detail: "Not Known", tone: "neutral", dashed: true, arrow: "", pulseKey: "", ...e };
    else if (!reported) l = { key: "replication", title: "Replication", detail: "Not Reported", tone: "neutral", dashed: true, arrow: "", pulseKey: "", ...e };
    else {
      const lag = h?.replication_lag_seconds;
      const dir = from === "a" ? "A -> B" : from === "b" ? "A <- B" : "No Active Node";
      const ok = h?.replication_ok;
      const state = ok === false ? (lag != null && lag > 0 ? `${durationWords(lag)} Behind` : "Not Following") : ok == null ? "Not Reported" : lag != null && lag >= 1 ? `${durationWords(lag)} Apart` : "In Step";
      const tone: ClusterTone = ok === false || !from ? "err" : ok ? "ok" : "neutral";
      l = { key: "replication", title: "Replication", detail: from ? `${dir}, ${state}` : dir, tone, dashed: tone !== "ok", arrow: tone === "ok" ? (from === "a" ? "down" : "up") : "", pulseKey: tone === "ok" ? pulse : "", ...e };
    }
    out.push(l);
  }
  return out;
}

/**
 * nodeHealth is a node's own health from what the model says of it: Failing
 * when it does not answer, is in fault or reports a fault (its detail); Not
 * Known when its pair or its role is not known; else OK (it answers, or its
 * pair reports its role).
 */
export function nodeHealth(n: ClusterNode | undefined, pairKnown: boolean): ClusterHealthView {
  const notKnown: ClusterHealthView = { word: "Not Known", tone: "neutral", why: "Not Known" };
  if (!n || !pairKnown) return notKnown;
  if (n.answering === false) return { word: "Failing", tone: "err", why: n.detail ? `Not Answering: ${capFirst(n.detail)}` : "Not Answering" };
  if (n.role === "fault") return { word: "Failing", tone: "err", why: n.detail ? `In Fault: ${capFirst(n.detail)}` : "In Fault" };
  if (n.detail) return { word: "Failing", tone: "err", why: capFirst(n.detail) };
  if (roleView(n.role || "unknown").tone === "neutral") return notKnown;
  return { word: "OK", tone: "ok", why: n.answering ? "Answering" : "Its Pair Reports Its Role" };
}

function nodeView(kind: ClusterKind, p: ClusterPair, id: "a" | "b", pairKnown: boolean, holder: string, twoCol: boolean, here: ClusterHere | null): ClusterNodeView {
  const n = (p.nodes ?? []).find((x) => x.id === id);
  const floats = (p.floating ?? []).filter((f) => (f.holder || holder) === id);
  const all = p.floating ?? [];
  const isHere = !!here && here.kind === kind && (here.node || "a") === id;
  const max = twoCol ? PILLS_TWO_COL : PILLS_ONE_COL;
  const base: ClusterNodeView = {
    id,
    title: nodeTitle(id),
    subtitle: "",
    subtitleMono: false,
    role: n?.role ?? "unknown",
    roleWord: "Unknown",
    roleTone: "neutral",
    greyed: true,
    empty: false,
    rows: [],
    holds: false,
    pills: [],
    pillsMore: 0,
    pillNote: "Unknown",
    pillTone: "neutral",
    floatCount: 0,
    here: isHere,
    attach: "unknown",
    health: nodeHealth(n, pairKnown),
  };
  const rowsFor = (x: ClusterNode | undefined): ClusterRow[] => {
    const r: ClusterRow[] = [
      { k: "MGMT", v: x?.management || "—", mono: !!x?.management },
      { k: "Transit", v: x?.transit || "—", mono: !!x?.transit },
      { k: LOOPBACK_LABEL[kind], v: x?.loopback || "—", mono: !!x?.loopback },
      { k: "ha0 Link", v: x?.link || "—", mono: !!x?.link },
    ];
    if (kind === "dns") r.push({ k: "NS Name", v: x?.ns_name || "—", mono: !!x?.ns_name });
    if (kind === "agw") r.push(...agwRows(p, x, pairKnown));
    if (dualActive(kind, p) && x) {
      const sv = p.epdg?.serving?.[id];
      const w = !sv ? { w: "Not Serving", t: "err" as ClusterTone } : !sv.ready ? { w: "Not Ready", t: "err" as ClusterTone } : sv.draining ? { w: "Draining", t: "warn" as ClusterTone } : { w: "Serving", t: "ok" as ClusterTone };
      r.push({ k: "Buckets", v: `${sv?.held ?? 0} Held, ${w.w}`, mono: false, tone: w.t });
    }
    r.push({ k: "Version", v: x?.version || "—", mono: !!x?.version });
    if (x?.detail) r.push({ k: "Detail", v: capFirst(x.detail), mono: false, tone: "err" });
    return r;
  };
  if (!n) {
    // No such node: a single node's B slot, or a pair whose nodes are not known.
    const single = pairKnown && !p.paired && (p.nodes ?? []).length > 0;
    return {
      ...base,
      empty: single,
      subtitle: single ? "No Standby: Single Node" : p.state === "absent" ? "Not Part of This Stack" : "Not Known",
      rows: rowsFor(undefined),
      pillNote: single ? "None: No Pair" : "Unknown",
      health: single ? { word: "", tone: "neutral", why: "" } : base.health,
    };
  }
  let rv = roleView(n.role || "unknown", n.answering);
  // Dual-active ePDG: both nodes serve. The control node keeps its Active badge (it holds the AAA); the other shows Serving.
  let serving = false;
  if (dualActive(kind, p) && pairKnown && n.answering !== false && (n.role === "active" || n.role === "standby")) {
    const sv = p.epdg?.serving?.[id];
    serving = !!sv && sv.ready && !sv.draining;
    if (n.role === "standby") rv = !sv ? { word: "Not Serving", tone: "err" } : !sv.ready ? { word: "Not Ready", tone: "err" } : sv.draining ? { word: "Draining", tone: "warn" } : { word: "Serving", tone: "ok" };
  }
  const holds = pairKnown && holder === id && all.length > 0;
  return {
    ...base,
    serving,
    subtitle: n.hostname || "Host Name Not Known",
    subtitleMono: !!n.hostname,
    role: n.role || "unknown",
    roleWord: rv.word,
    roleTone: rv.tone,
    greyed: !pairKnown || (rv.tone === "neutral" && !n.hostname && !n.management),
    rows: rowsFor(n),
    holds,
    pills: holds ? floats.slice(0, max).map((f) => ({ address: f.address, purpose: PURPOSE_WORDS[f.purpose] ?? capFirst(f.purpose) })) : [],
    pillsMore: holds ? Math.max(0, floats.length - max) : 0,
    floatCount: holds ? floats.length : 0,
    pillNote: !pairKnown ? "Unknown" : all.length === 0 ? "None" : holder && holder !== id ? `None: ${nodeTitle(holder)} Holds Them` : "None: No Node Holds Them",
    pillTone: !pairKnown || all.length === 0 || (holder && holder !== id) ? "neutral" : "warn",
    attach: n.answering === false ? "down" : pairKnown ? "up" : "unknown",
  };
}

/** AGW_MODES are the Wi-Fi gateway's access modes, in its words, in the order its card lists them. */
export const AGW_MODES: [key: "auth_only" | "tunnel" | "vlan", word: string][] = [
  ["auth_only", "Auth Only"],
  ["tunnel", "Tunnel"],
  ["vlan", "VLAN"],
];

/** agwModesWords is the Access Modes row: each mode in use with its sessions ("Auth Only: 10, Tunnel: 2"); none in use, the default mode ("Default: Auth Only", or "None"). */
export function agwModesWords(a: ClusterAgwState): string {
  const by = a.by_access_mode ?? {};
  const used = AGW_MODES.filter(([k]) => (by[k] ?? 0) > 0).map(([k, w]) => `${w}: ${by[k]}`);
  if (used.length) return used.join(", ");
  const d = AGW_MODES.find(([k]) => k === a.default_mode);
  return d ? `Default: ${d[1]}` : a.default_mode ? `Default: ${capFirst(a.default_mode)}` : "None";
}

/** agwStaView is the Wi-Fi gateway's STa to the AAA: Connected (green), Down (red) or Not Known (grey). */
export function agwStaView(a: ClusterAgwState | null | undefined): { word: "Connected" | "Down" | "Not Known"; tone: ClusterTone } {
  const c = a?.aaa?.connected;
  return c === true ? { word: "Connected", tone: "ok" } : c === false ? { word: "Down", tone: "err" } : { word: "Not Known", tone: "neutral" };
}

/** agwS2aView is the Wi-Fi gateway's S2a path to the core (its GTP echo): Healthy (green), Down (red: any other word but unknown) or Not Known (grey). */
export function agwS2aView(a: ClusterAgwState | null | undefined): { word: "Healthy" | "Down" | "Not Known"; tone: ClusterTone } {
  const e = (a?.s2a?.echo ?? "").trim().toLowerCase();
  return e === "healthy" ? { word: "Healthy", tone: "ok" } : e && e !== "unknown" ? { word: "Down", tone: "err" } : { word: "Not Known", tone: "neutral" };
}

/**
 * agwRows are a Wi-Fi gateway node's own rows (after its addresses, before
 * its Version): Sessions, Access Modes, STa and S2a, from the pair's agw
 * block, on the node that serves (active, or a single node); a standby runs
 * no gateway, so its rows are empty; Not Known while the block is not
 * reported or the node does not answer.
 */
function agwRows(p: ClusterPair, x: ClusterNode | undefined, pairKnown: boolean): ClusterRow[] {
  const keys = ["Sessions", "Access Modes", "STa", "S2a"];
  const serves = !!x && pairKnown && (x.role === "active" || x.role === "single");
  if (!serves) return keys.map((k) => ({ k, v: "—", mono: false }));
  const a = x?.answering === false ? null : (p.agw ?? null);
  if (!a) return keys.map((k) => ({ k, v: "Not Known", mono: false, tone: "neutral" as ClusterTone }));
  const sta = agwStaView(a);
  const s2a = agwS2aView(a);
  return [
    typeof a.sessions === "number" ? { k: "Sessions", v: String(a.sessions), mono: false } : { k: "Sessions", v: "Not Known", mono: false, tone: "neutral" },
    { k: "Access Modes", v: agwModesWords(a), mono: false },
    { k: "STa", v: sta.word, mono: false, tone: sta.tone },
    { k: "S2a", v: s2a.word, mono: false, tone: s2a.tone },
  ];
}

/** pairView is one pair as the diagram draws it: always both nodes, A and B. */
export function pairView(p: ClusterPair, nowMs: number, here: ClusterHere | null): ClusterPairView {
  const kind = isKind(p.kind) ? p.kind : "core";
  const st = STATE_VIEW[p.state] ?? STATE_VIEW.unknown;
  const known = p.state !== "unknown" && p.state !== "absent";
  const active = p.active === "a" || p.active === "b" ? p.active : "";
  const holder = (p.floating ?? []).find((f) => f.holder === "a" || f.holder === "b")?.holder ?? active;
  const purposes = new Set((p.floating ?? []).map((f) => f.purpose));
  const twoCol = purposes.size <= 1 && (p.floating ?? []).length > 2;
  const age = ageWords(p.at, nowMs);
  const src = SOURCE_WORDS[p.source] ?? capFirst(p.source || "none");
  // The pair's state in its header: only when it says more than its nodes' chips (not OK, or one node only).
  const stateLine: ClusterNote | null = p.state !== "ok" ? { text: `State: ${st.word}`, tone: st.tone } : !p.paired && known ? { text: "State: Single Node", tone: "neutral" } : null;
  return {
    kind,
    title: CLUSTER_TITLES[kind],
    product: p.product || CLUSTER_PRODUCTS[kind],
    name: p.name ?? "",
    state: p.state,
    stateWord: st.word,
    stateTone: st.tone,
    reason: p.reason ? capFirst(p.reason) : "",
    source: `Read: ${src}${age && p.source !== "none" ? `, ${age}` : ""}`,
    greyed: !known,
    active,
    holder,
    paired: p.paired,
    twoCol,
    stateLine,
    notes: [],
    nodes: [nodeView(kind, p, "a", known, holder, twoCol, here), nodeView(kind, p, "b", known, holder, twoCol, here)],
    lines: pairLines(p, kind, known, nowMs),
    switchNo: switchNo(p.switch),
    ...(kind === "agw" ? { agw: p.agw ?? null } : {}),
  };
}

const isUp = (state: string) => state.toLowerCase() === "established";

/**
 * bgpLink is the core's BGP with one pair: a session per core node and node
 * of the pair (loopback to loopback), each drawn as its own line, green
 * Established, red down, grey when not configured or not known. sessions is
 * the model's bgp (undefined: an older core that leaves it out).
 */
function bgpLink(core: ClusterPairView, other: ClusterPairView, sessions: ClusterBGPSession[] | undefined, nowMs: number, atMs: number): ClusterLinkView {
  const kind = other.kind;
  const base = { key: `bgp:${kind}`, bgp: true, from: "core" as ClusterKind, to: kind, title: `BGP: Packet Core To ${other.title}`, pulseKey: "" };
  if (other.state === "absent") return { ...base, lines: [`Not Set Up: No ${other.title} Linked`], tone: "neutral", dashed: true, up: false, live: false, sessions: [], note: { text: "BGP: Not Set Up", tone: "neutral" } };
  const mine = (sessions ?? []).filter((x) => x.from.pair === "core" && x.to.pair === kind);
  // Not known: an older core that leaves the sessions out, or either pair not known (no sessions to show).
  const unknown = sessions === undefined || (mine.length === 0 && (core.greyed || other.greyed));
  const none = !unknown && mine.length === 0;
  // The core nodes whose sessions were read: a missing session of theirs is not configured, of another not known.
  const read = new Set((sessions ?? []).filter((x) => x.from.pair === "core").map((x) => x.from.node));
  const ids = (ns: ClusterNodeView[], extra: string[]) => [...new Set([...ns.filter((n) => !n.empty).map((n) => n.id), ...extra])].filter((id): id is "a" | "b" => id === "a" || id === "b").sort();
  const froms = ids(core.nodes, mine.map((x) => x.from.node));
  const tos = ids(other.nodes, mine.map((x) => x.to.node));
  const out: ClusterSessionView[] = [];
  let established = 0;
  let live = false;
  const activeOf = (p: ClusterPairView) => p.active || (p.nodes[0].role === "single" ? "a" : "");
  for (const f of froms)
    for (const t of tos) {
      const x = mine.find((m) => m.from.node === f && m.to.node === t);
      const title = `Core ${f.toUpperCase()} \u2192 ${CHIP_NAMES[kind]} ${t.toUpperCase()}`;
      const far = `${CHIP_NAMES[kind]} ${t.toUpperCase()}`;
      const s0 = { key: f + t, from: f, to: t, title, figures: "", up: false, live: false };
      if (!x) {
        const word = unknown ? "Not Known" : none || read.has(f) ? "Not Configured" : "Not Known";
        out.push({ ...s0, detail: word, tone: "neutral", dashed: true, tip: `${title}: ${word}`, ends: [{ title, state: word, figure: "" }, { title: far, state: word, figure: "" }] });
        continue;
      }
      const sent = x.prefixes_sent ?? null;
      const recv = x.prefixes_received ?? null;
      // Each end: what it announces (the core node's sent prefixes, the other node's received ones); the far end named with the address the core peers with.
      const ends = (state: string, farState: string): [ClusterEnd, ClusterEnd] => [
        { title, state, figure: sent !== null ? `Announces: ${sent}` : "" },
        { title: x.address ? `${far}: ${x.address}` : far, state: farState, figure: recv !== null ? `Announces: ${recv}` : "" },
      ];
      const figures = [sent !== null ? `Sent: ${sent}` : "", recv !== null ? `Received: ${recv}` : ""].filter(Boolean).join(", ");
      const tipFigures = `${sent !== null ? `, Prefixes Sent: ${sent}` : ""}${recv !== null ? `, Received: ${recv}` : ""}${x.address ? `, Neighbor: ${x.address}` : ""}`;
      if (isUp(x.state)) {
        established++;
        const since = x.up_since ? Date.parse(x.up_since) : NaN;
        const up = Number.isNaN(since) ? "" : upWords((Math.max(nowMs, atMs) - since) / 1000);
        const isLive = f === activeOf(core) && t === activeOf(other);
        live = live || isLive;
        const detail = up ? `Established: Up ${up}` : "Established";
        out.push({ ...s0, detail, figures, tone: "ok", dashed: false, up: true, live: isLive, tip: `${title}: Established${up ? `, Up ${up}` : ""}${tipFigures}`, ends: ends(detail, "Established") });
      } else {
        const word = x.state ? capFirst(x.state) : "Not Known";
        out.push({ ...s0, detail: `Down: ${word}`, figures, tone: "err", dashed: false, tip: `${title}: ${word}${tipFigures}`, ends: ends(`Down: ${word}`, "Down") });
      }
    }
  const total = out.length;
  if (unknown) return { ...base, lines: ["Not Known: The Sessions Are Not Reported"], tone: "neutral", dashed: true, up: false, live: false, sessions: out, note: { text: "BGP: Not Known", tone: "neutral" } };
  if (none) return { ...base, lines: ["Not Configured: No Sessions, the UE Pools Are Not Announced"], tone: "neutral", dashed: true, up: false, live: false, sessions: out, note: { text: "BGP: Not Configured", tone: "neutral" } };
  const tone: ClusterTone = established > 0 ? "ok" : "err";
  return {
    ...base,
    lines: [`eBGP, Loopback To Loopback: ${established} of ${total} Established`],
    tone,
    dashed: established === 0,
    up: established > 0,
    live,
    sessions: out,
    note: { text: `BGP: ${established} of ${total} Established`, tone },
  };
}

/**
 * links are the pairs' links to each other (each pair's BGP, then its
 * service links): the BGP sessions with every pair that takes the UE pools
 * (BGP_KINDS, or any pair the model has sessions for), the ePDG's S2b and
 * SWx, the core's ownership of EasyDNS (its API) with the zone feed EasyDNS
 * reads (GET /link/dns), and the Wi-Fi gateway's S2a to the core and STa to
 * the AAA (the ePDG's). A service link is working when both of its pairs
 * serve; the Wi-Fi gateway's say what its active node reports instead, when
 * it reports it (the agw block). The diagram writes each under the pair's
 * header.
 */
export function clusterLinks(pairs: ClusterPairView[], sessions?: ClusterBGPSession[] | null, nowMs = Date.now(), atMs = 0): ClusterLinkView[] {
  const by = Object.fromEntries(pairs.map((p) => [p.kind, p])) as Record<ClusterKind, ClusterPairView>;
  const core = by.core;
  const ss = sessions === null || sessions === undefined ? undefined : sessions;
  const tone = (other: ClusterPairView): { tone: ClusterTone; dashed: boolean; up: boolean } => {
    if (other.state === "down" || core.state === "down") return { tone: "err", dashed: true, up: false };
    if (serving(other) && serving(core)) return { tone: "ok", dashed: false, up: true };
    return { tone: "neutral", dashed: true, up: false };
  };
  const service = (key: string, to: ClusterKind, title: string, lines: string[], note: string, t: { tone: ClusterTone; dashed: boolean; up: boolean }): ClusterLinkView => ({
    key,
    bgp: false,
    from: "core",
    to,
    title,
    lines,
    ...t,
    live: false,
    sessions: [],
    note: { text: note, tone: t.tone },
    pulseKey: "",
  });
  const out: ClusterLinkView[] = [];
  for (const kind of CLUSTER_KINDS) {
    if (kind === "core") continue;
    const other = by[kind];
    // A kind that is not drawn (the Wi-Fi gateway when the stack has none) has no links.
    if (!other) continue;
    if (BGP_KINDS.includes(kind) || (ss ?? []).some((x) => x.from.pair === "core" && x.to.pair === kind)) out.push(bgpLink(core, other, ss, nowMs, atMs));
    const t = tone(other);
    const state = t.up ? "Up" : t.tone === "err" ? "Down" : "Not Known";
    const absent = other.state === "absent";
    if (kind === "epdg")
      out.push(
        absent
          ? service("epdg", "epdg", "ePDG: Not Set Up", ["Wi-Fi Calling Needs an ePDG"], "Wi-Fi Calling Needs an ePDG", t)
          : service("epdg", "epdg", "ePDG: S2b and SWx To the Core", ["S2b: GTP To the SMF and UPF", `SWx: AAA To the HSS${t.up ? "" : ` (${state})`}`], `S2b and SWx To the Core: ${state}`, t),
      );
    if (kind === "dns")
      out.push(
        absent
          ? service("dns", "dns", "EasyDNS: Not Set Up", ["The Core Serves Its Own Names"], "The Core Serves Its Own Names", t)
          : service("dns", "dns", "EasyDNS: Owned and Fed by the Core", ["Owner: The Core Drives Its API", `Feed: Zones From GET /link/dns${t.up ? "" : ` (${state})`}`], `Owned and Fed by the Core: ${state}`, t),
      );
    if (kind === "agw" && !absent) out.push(...agwLinks(other, by.epdg, t));
  }
  return out;
}

/** lookOf is a link's look from its word's tone: solid and working when good, dashed otherwise. */
const lookOf = (tone: ClusterTone): { tone: ClusterTone; dashed: boolean; up: boolean } => (tone === "ok" ? { tone, dashed: false, up: true } : { tone: tone === "err" ? "err" : "neutral", dashed: true, up: false });

/**
 * agwLinks are the Wi-Fi gateway's two links: S2a (GTP) to the core's SMF and
 * UPF, and STa (Diameter) to the AAA, the ePDG's when the stack has one. Each
 * says what the gateway's active node reports (S2a: Healthy or Down; STa:
 * Connected or Down); while it reports nothing (no agw block), S2a is Up when
 * the gateway and the core both serve and STa when the gateway and the ePDG
 * do, Down when either is down, else Not Known.
 */
function agwLinks(agw: ClusterPairView, epdg: ClusterPairView | undefined, coreLook: { tone: ClusterTone; dashed: boolean; up: boolean }): ClusterLinkView[] {
  const a = agw.agw ?? null;
  const base = { bgp: false, to: "agw" as ClusterKind, live: false, sessions: [] as ClusterSessionView[], pulseKey: "" };
  const pairWord = (t: { tone: ClusterTone; up: boolean }) => (t.up ? "Up" : t.tone === "err" ? "Down" : "Not Known");
  const down = agw.state === "down";
  // S2a: the gateway's own echo, else both pairs serving.
  const s2 = agwS2aView(a);
  const s2Look = down ? lookOf("err") : s2.word !== "Not Known" ? lookOf(s2.tone) : coreLook;
  const s2Word = down ? "Down" : s2.word !== "Not Known" ? s2.word : pairWord(coreLook);
  // STa: the gateway's own connection, else the gateway and the ePDG serving (Not Known without an ePDG).
  const hasEpdg = !!epdg && epdg.state !== "absent";
  const aaa = hasEpdg ? "the ePDG's AAA" : "the AAA";
  const st = agwStaView(a);
  const epLook = !hasEpdg ? lookOf("neutral") : agw.state === "down" || epdg!.state === "down" ? lookOf("err") : serving(agw) && serving(epdg!) ? lookOf("ok") : lookOf("neutral");
  const stLook = down ? lookOf("err") : st.word !== "Not Known" ? lookOf(st.tone) : epLook;
  const stWord = down ? "Down" : st.word !== "Not Known" ? st.word : pairWord(epLook);
  const addr = a?.aaa?.address ? `: ${a.aaa.address}` : "";
  return [
    { ...base, key: "agw:s2a", from: "core", title: "Wi-Fi Gateway: S2a To the Core", lines: ["S2a: GTP To the SMF and UPF", `State: ${s2Word}`], ...s2Look, note: { text: `S2a To the Core: ${s2Word}`, tone: s2Look.tone } },
    { ...base, key: "agw:sta", from: "epdg", title: `Wi-Fi Gateway: STa To ${aaa}`, lines: [`STa: Diameter To ${aaa}${addr}`, `State: ${stWord}`], ...stLook, note: { text: `STa To ${aaa}: ${stWord}`, tone: stLook.tone } },
  ];
}

/** clusterView is the whole diagram's model: the pairs (the four always, the Wi-Fi gateway when the stack has one), their links and the words around them. */
export function clusterView(m: ClusterModel | null | undefined, nowMs: number, here?: ClusterHere | null, manager?: ClusterManager | null): ClusterView {
  const h = here ?? null;
  const raw = pairsOf(m);
  const pairs = raw.map((p) => pairView(p, nowMs, h));
  // Each pair's pulse key: its own last pulse, else when it was read.
  raw.forEach((p, i) => {
    for (const l of pairs[i].lines) if (l.pulseKey === "" && l.tone === "ok") l.pulseKey = p.at ?? "";
  });
  const atMs = m?.at ? Date.parse(m.at) || 0 : 0;
  const links = clusterLinks(pairs, m ? m.bgp : null, nowMs, atMs);
  for (const l of links) {
    if (l.bgp) continue;
    const p = raw.find((x) => x.kind === l.to);
    l.pulseKey = l.up ? (p?.health?.last_pulse ?? p?.at ?? "") : "";
  }
  // Under each pair's header: its BGP with the core (or why it has none), then its other link to the core.
  for (const p of pairs) {
    const mine = links.filter((l) => l.to === p.kind);
    const none = BGP_NONE_NOTE[p.kind];
    p.notes = [...(none && !mine.some((l) => l.bgp) ? [{ text: none, tone: "neutral" as ClusterTone }] : []), ...mine.map((l) => l.note)];
  }
  // The ePDG in dual-active mode says so under its header, with who holds the control role (the AAA); active-standby adds nothing.
  raw.forEach((r, i) => {
    if (!dualActive(pairs[i].kind, r)) return;
    const c = r.epdg?.control_active;
    pairs[i].notes.unshift({ text: `Mode: Dual-Active${c === "a" || c === "b" ? `, Control: ${nodeTitle(c)}` : ""}`, tone: "ok" });
  });
  const reporter = m?.reporter === "a" || m?.reporter === "b" ? m.reporter : "";
  const age = ageWords(m?.at, nowMs);
  const fromCore = raw[0].source !== "none";
  const footer = !m
    ? "Cluster View: Not Available"
    : fromCore
      ? `Cluster View: From ${reporter ? `Core ${nodeTitle(reporter)}` : "the Packet Core"}${age ? `, ${age}` : ""}`
      : `Cluster View: This Node Only${age ? `, ${age}` : ""}`;
  const l3 = raw.some((p) => (p.nodes ?? []).some((n) => !!n.transit));
  const mgr = managerView(manager ?? m?.manager, nowMs);
  const summary = `The EasyCore cluster: ${pairs
    .map((p) => `${p.title} ${p.stateWord}${p.reason ? ` (${p.reason})` : ""}: ${p.nodes.map((n) => `${n.title} ${n.empty ? "none" : n.roleWord}${n.holds ? " holding the floating addresses" : ""}${n.here ? " (this host)" : ""}`).join(", ")}`)
    .join("; ")}${mgr ? (mgr.pair ? `; EasyManager ${mgr.name}: ${mgr.pair.nodes.map((n) => `${n.title} ${n.roleWord}, Health: ${n.health.word}`).join("; ")}` : `; EasyManager ${mgr.name}: ${mgr.node.roleWord}, Health: ${mgr.node.health.word}`) : ""}. ${links.map((l) => `${l.title}: ${l.bgp ? `${l.lines[0]}${l.sessions.length ? ` (${l.sessions.map((c) => `${c.title} ${c.detail}`).join(", ")})` : ""}` : l.up ? "working" : l.tone === "err" ? "down" : "not known"}`).join("; ")}.`;
  return { pairs, manager: mgr, links, reporter, at: m?.at ?? "", footer, transit: l3 ? "L3 Transit: OSPF" : "Service Network", summary, here: h };
}

// ------------------------------------------------------------ Make Active

/** ClusterNo is why a node cannot be made active from this page: a few words on the card, and a sentence that explains them (its tooltip). */
export interface ClusterNo {
  word: string;
  why: string;
}

/**
 * ClusterSwitch is what stands against one pair's switchover in this
 * product, besides the pair's own switch path (the model's switch): denied,
 * the permission the call needs and the user lacks; block, the product's own
 * rule against it now (its own pair's HA status: the standby not healthy,
 * attached or eligible). null: nothing against; the pair decides in the end
 * (the call answers accepted or refused).
 */
export interface ClusterSwitch {
  denied: ClusterNo | null;
  block: ClusterNo | null;
}

/** ClusterSwitchResult is what the switchover call answers: accepted, or refused with the pair's reason. */
export interface ClusterSwitchResult {
  accepted: boolean;
  reason?: string;
}

/** ClusterActions are a product's Make Active wiring: what stands against each pair's switchover, and the call that asks a pair to make a node active. */
export interface ClusterActions {
  caps: Partial<Record<ClusterKind | "manager", ClusterSwitch>>;
  onMakeActive: (kind: ClusterKind, node: "a" | "b") => Promise<ClusterSwitchResult>;
  /**
   * Make Active on the EasyManager pair's cards (its own action kind, "manager"):
   * the host app decides the call (EasyManager asks its own POST /api/v1/ha/switchover).
   * Absent (the products): the manager pair's buttons are not drawn.
   */
  onMakeActiveManager?: (node: "a" | "b") => Promise<ClusterSwitchResult>;
}

/**
 * CLUSTER_SWITCHOVER is the call every product's backend serves for Make
 * Active (under /api/v1), whatever the pair: the body names the pair and the
 * node to make active; it needs ha.write; the backend forwards it to the
 * pair (its own controller, or the pair's product over the link) and answers
 * accepted or refused with the pair's reason; an error is a problem with
 * the code ha.cluster_switchover.
 */
export const CLUSTER_SWITCHOVER = "/ha/cluster/switchover";

/** ClusterSwitchBody is CLUSTER_SWITCHOVER's body: the pair, and the node to make active. */
export interface ClusterSwitchBody {
  pair: ClusterKind;
  node: "a" | "b";
}

/** The pairs' names in a Make Active question ("Make Core Node B Active?"). */
export const SWITCH_NAMES: Record<ClusterKind | "manager", string> = { core: "Core", ims: "IMS", epdg: "ePDG", dns: "EasyDNS", agw: "Wi-Fi Gateway", manager: "EasyManager" };

/** What a switchover does to each pair's users, in plain words (the confirm says it before anything happens). */
export const SWITCH_EFFECT: Record<ClusterKind | "manager", string> = {
  core: "Every UE re-attaches, and the radios reconnect to the new active node (a 5G gNB can take about 4 minutes).",
  ims: "Calls in progress may drop; phones re-register with the new active node.",
  epdg: "Wi-Fi calling tunnels drop and are set up again on the new active node.",
  dns: "DNS queries move to the other node: the floating DNS addresses pause for some seconds; ns1 and ns2 keep answering.",
  agw: "Trusted Wi-Fi sessions drop: the access points reach RADIUS on the new active node at the same floating address, and phones authenticate again and get a new S2a session.",
  manager: "The web UI and the API move to the other node: the service address pauses for some seconds, sessions may need a new sign-in, and the cluster keeps running meanwhile.",
};

/** The reasons the shared rule itself gives, each explained. */
export const SWITCH_NO: Record<"here" | "path" | "admin" | "known" | "answer" | "fault" | "failing" | "moving" | "standby" | "behind", ClusterNo> = {
  here: { word: "Not Switchable Here", why: "This page has no way to switch this pair." },
  path: { word: "Not Known", why: "This host does not say whether it can switch this pair over (its backend may be older): Make Active stays off until it does." },
  admin: { word: "Needs the Admin Role", why: "Make Active needs the admin role (the ha.write permission)." },
  known: { word: "Node Not Known", why: "The pair or this node is not known now: nothing to switch to." },
  answer: { word: "Node Not Answering", why: "This node does not answer: it cannot take over." },
  fault: { word: "Node in Fault", why: "This node is in fault: it cannot take over." },
  failing: { word: "Node Failing", why: "This node reports a fault: it cannot take over." },
  moving: { word: "Switching Now", why: "The pair is switching over now: wait for it to settle." },
  standby: { word: "Not a Standby", why: "Only a standby can be made active." },
  behind: { word: "Not Caught Up", why: "The standby's copy of the data is behind: the pair refuses a switchover until it is in step." },
};

/** switchNo is why this host cannot switch a pair over now, from the model's switch (null: it can; absent: Not Known). */
export function switchNo(sw: ClusterSwitchPath | null | undefined): ClusterNo | null {
  if (!sw) return SWITCH_NO.path;
  if (sw.available) return null;
  const reason = capFirst((sw.reason ?? "").trim().replace(/\.$/, ""));
  return reason ? { word: reason, why: `This host cannot switch this pair over now: ${reason}.` } : { word: "Not Available", why: "This host cannot switch this pair over now (its backend gives no reason)." };
}

/** The minimum of a product's HA status (GET /ha/status) the Make Active rule reads: this node's role, and its peer's as it last heard it. */
export interface ClusterHAStatusLike {
  role: string;
  node?: string;
  peer: { role: string; node?: string; health: { ok: boolean }; attached: boolean; eligible: boolean };
}

/** peerBlock is the API's own rule on the standby, as the pair's active node reads it: healthy, attached to the upstream router, eligible (null: allowed, or this node is not the active one; the controller checks again). */
export function peerBlock(s: ClusterHAStatusLike | null | undefined): ClusterNo | null {
  if (!s || s.role !== "active") return null;
  const p = s.peer;
  if (p.role !== "standby") return { word: "Not a Standby", why: `The other node is not a standby (its role: ${roleView(p.role || "unknown").word}).` };
  if (!p.health.ok) return { word: "Standby Not Healthy", why: "The standby is not healthy: it cannot take over." };
  if (!p.attached) return { word: "Standby Not Attached", why: "The standby is not attached to the upstream router (OSPF): it could not announce the floating addresses." };
  if (!p.eligible) return { word: "Standby Not Eligible", why: "The standby cannot take over yet (not eligible: data, identity or routing)." };
  return null;
}

/**
 * clusterSwitchCaps is what stands against each pair's switchover on a
 * product's page: every pair switches from every host (through
 * CLUSTER_SWITCHOVER), the user needs ha.write, and on the product's own
 * pair its HA status adds the standby's rule (peerBlock: status is this
 * node's HA status, null on a single node).
 */
export function clusterSwitchCaps(own: ClusterKind, status: ClusterHAStatusLike | null | undefined, canHA: boolean): Record<ClusterKind, ClusterSwitch> {
  const denied = canHA ? null : SWITCH_NO.admin;
  return Object.fromEntries(CLUSTER_KINDS.map((k) => [k, { denied, block: k === own ? peerBlock(status) : null }])) as Record<ClusterKind, ClusterSwitch>;
}

/** clusterSwitchCall is Make Active's call, through a product's own POST (its API client: CLUSTER_SWITCHOVER with the pair and the node). */
export function clusterSwitchCall(post: (path: string, body: ClusterSwitchBody) => Promise<ClusterSwitchResult>): ClusterActions["onMakeActive"] {
  return (pair, node) => post(CLUSTER_SWITCHOVER, { pair, node });
}

/** ClusterMakeActive is a card's Make Active button: drawn or not, enabled or not, its label, and why (word on the card, why in its tooltip). */
export interface ClusterMakeActive {
  show: boolean;
  enabled: boolean;
  label: "Make Active" | "Active Now";
  word: string;
  why: string;
}

/**
 * managerMakeActive is a manager pair node's Make Active button: not drawn at
 * all when the host app gives no call for it (cap null: the products), else
 * the same rule as every pair's (makeActiveState).
 */
export function managerMakeActive(p: ClusterManagerPairView, n: ClusterNodeView, cap: ClusterSwitch | null | undefined): ClusterMakeActive {
  if (!cap) return { show: false, enabled: false, label: "Make Active", word: "", why: "" };
  return makeActiveState(p, n, cap);
}

/**
 * makeActiveState is a node card's Make Active button, in this order: none
 * on an empty slot; Active Now (disabled) on the active node or a single
 * node; then disabled when the page has no wiring, the pair is not known,
 * this host cannot switch the pair now (its switch path), the user may not
 * (denied), the node is not known, not answering, in fault or failing, the pair is switching now, the
 * node is not a standby, its copy of the data is behind, or the product's
 * own rule says not now (block); otherwise enabled.
 */
export function makeActiveState(p: ClusterPairView | ClusterManagerPairView, n: ClusterNodeView, cap: ClusterSwitch | null | undefined): ClusterMakeActive {
  const name = `${SWITCH_NAMES[p.kind]} ${n.title}`;
  const no = (x: ClusterNo): ClusterMakeActive => ({ show: true, enabled: false, label: "Make Active", word: x.word, why: x.why });
  if (n.empty) return { show: false, enabled: false, label: "Make Active", word: "", why: "" };
  if (n.role === "active" || n.role === "single")
    return { show: true, enabled: false, label: "Active Now", word: n.role === "single" ? "Single Node" : "", why: n.role === "single" ? `${name} is a single node: it is always the active one.` : `${name} is the active node now.` };
  if (!cap) return no(SWITCH_NO.here);
  if (n.greyed) return no(SWITCH_NO.known);
  if (p.switchNo) return no(p.switchNo);
  if (cap.denied) return no(cap.denied);
  if (n.health.word === "Not Known") return no(SWITCH_NO.known);
  if (n.health.word === "Failing") {
    const base = n.attach === "down" ? SWITCH_NO.answer : n.role === "fault" ? SWITCH_NO.fault : SWITCH_NO.failing;
    return no({ word: base.word, why: `${base.why} (${n.health.why})` });
  }
  if (n.role === "promoting" || n.role === "demoting") return no(SWITCH_NO.moving);
  if (n.role !== "standby") return no(SWITCH_NO.standby);
  const rep = p.lines.find((l) => l.key === "replication");
  if (rep && rep.tone === "err" && /Behind|Not Following/.test(rep.detail)) return no({ word: SWITCH_NO.behind.word, why: `${SWITCH_NO.behind.why} (Replication: ${rep.detail})` });
  if (cap.block) return no(cap.block);
  return { show: true, enabled: true, label: "Make Active", word: "", why: `Make ${name} the active node: the other node steps down to standby.` };
}

/** makeActiveConfirm is the question before a switchover: its title, what it does to users, what the pair does, and the confirm button's label. */
export function makeActiveConfirm(p: ClusterPairView | ClusterManagerPairView, n: ClusterNodeView): { title: string; effect: string; what: string; confirm: string } {
  const name = SWITCH_NAMES[p.kind];
  const other = p.nodes.find((x) => x.id !== n.id);
  return {
    title: `Make ${name} ${n.title} Active?`,
    effect: SWITCH_EFFECT[p.kind],
    what: `${name} ${other ? other.title : "The active node"} steps down and becomes the standby; ${n.title} takes over. The pair decides in the end: it refuses when ${n.title} cannot take over.`,
    confirm: "Make Active",
  };
}

/** How long Make Active waits for the node to report active before it calls it timed out (the switchover itself takes some seconds). */
export const SWITCH_WAIT_S = 90;

/** ClusterSwitchPhase is where a Make Active stands: asked, refused, failed (the call's error), waiting for the node to report active, done, or timed out (not active after SWITCH_WAIT_S). */
export type ClusterSwitchPhase = "sending" | "refused" | "failed" | "waiting" | "done" | "timeout";

/** makeActiveProgress words a Make Active's phase for its dialog (reason: the pair's answer; waited: seconds since it was accepted). */
export function makeActiveProgress(phase: ClusterSwitchPhase, p: ClusterPairView | ClusterManagerPairView, n: ClusterNodeView, reason = "", waited = 0): { text: string; tone: ClusterTone } {
  const name = `${SWITCH_NAMES[p.kind]} ${n.title}`;
  switch (phase) {
    case "sending":
      return { text: "Asking the Pair to Switch Over", tone: "info" };
    case "refused":
      return { text: `Refused${reason ? `: ${capFirst(reason)}` : ""}`, tone: "err" };
    case "failed":
      return { text: "The Switchover Could Not Be Asked For", tone: "err" };
    case "waiting":
      return { text: `Switching: Waiting for ${name} to Report Active${waited > 0 ? ` (${waited} s)` : ""}`, tone: "info" };
    case "done":
      return { text: `${name} Is Active${p.kind === "core" ? ": the Radios Reconnect Now (a 5G gNB Can Take About 4 Minutes)" : ""}`, tone: "ok" };
    case "timeout":
      return { text: `Timed Out: ${name} Has Not Reported Active in ${SWITCH_WAIT_S} s (the Pair May Still Be Switching: Watch It in the Diagram)`, tone: "err" };
  }
}

// One place that turns what the ePDG's APIs send into what the pages read. Go marshals a nil slice as null, and a
// page that reads .length or .map on it crashes ("Cannot read properties of null"). The management API sends [] now,
// but the pages must not depend on that, and the admin API behind it (a different program) never promised it. So
// every response passes through a typed normalizer at the fetch layer (epdgFetch, the live views): each list becomes
// an array, each map an object, and each object the pages dot into an object, whatever came. Pure (epdgnorm.test.ts).
import type { SettingsField } from "./epdg.ts";
import type { BearerDiag, ClientDiag, ClientSummary, ClientsLive, HealthLive, SessionDetail, SessionsLive, StackField, StackView, StatsLive } from "./epdgdata.ts";

/** list is x when it is an array, [] otherwise (null, undefined, an object). */
export function list<T>(x: unknown): T[] {
  return Array.isArray(x) ? (x as T[]) : [];
}
/** rec is x when it is a plain object, {} otherwise. */
export function rec<T extends object = Record<string, never>>(x: unknown): T {
  return x !== null && typeof x === "object" && !Array.isArray(x) ? (x as T) : ({} as T);
}
const str = (x: unknown): string => (typeof x === "string" ? x : "");
const num = (x: unknown): number => (typeof x === "number" && Number.isFinite(x) ? x : 0);
const bool = (x: unknown): boolean => x === true;

// ---------------------------------------------------------------- the management API's views

export interface JobView {
  id: string;
  title: string;
  state: "queued" | "running" | "done" | "failed";
  error?: string;
  log: string[];
  result?: Record<string, unknown>;
}
export function normJob(x: unknown): JobView {
  const o = rec<Partial<JobView>>(x);
  return { ...o, id: str(o.id), title: str(o.title), state: (o.state ?? "queued") as JobView["state"], log: list<string>(o.log) };
}

export interface NodeStatus {
  node: { letter: string; name: string; management: string; installed: boolean };
  role: string;
  kit: { commit: string; dirty: boolean; describe: string };
  api: string;
  units: { name: string; active: string; sub: string; enabled: string }[];
  owner: { manager_name: string; manager_url: string; claimed_at: string };
  stack?: Record<string, unknown>;
  stack_error?: string;
  pending?: { seconds_left: number } | null;
}
export function normStatus(x: unknown): NodeStatus {
  const o = rec<Partial<NodeStatus>>(x);
  const n = rec<Partial<NodeStatus["node"]>>(o.node);
  const k = rec<Partial<NodeStatus["kit"]>>(o.kit);
  const w = rec<Partial<NodeStatus["owner"]>>(o.owner);
  return {
    ...o,
    node: { letter: str(n.letter), name: str(n.name), management: str(n.management), installed: bool(n.installed) },
    role: str(o.role),
    kit: { commit: str(k.commit), dirty: bool(k.dirty), describe: str(k.describe) },
    api: str(o.api),
    units: list<NodeStatus["units"][number]>(o.units),
    owner: { manager_name: str(w.manager_name), manager_url: str(w.manager_url), claimed_at: str(w.claimed_at) },
    pending: o.pending ? { seconds_left: num(o.pending.seconds_left) } : null,
  };
}

export interface SettingsView {
  fields: SettingsField[];
  values: Record<string, string>;
  hash: string;
  hand_edited: string[];
  validation: string[];
  kept_new_files: string[];
  pending_confirm: { seconds_left: number } | null;
  applied_differs: boolean;
}
function normSettingsField(f: unknown): SettingsField {
  const o = rec<SettingsField>(f);
  return { ...o, enum: o.enum === undefined || o.enum === null ? undefined : list<string>(o.enum) };
}
export function normSettings(x: unknown): SettingsView {
  const o = rec<Partial<SettingsView>>(x);
  return {
    ...o,
    fields: list<unknown>(o.fields).map(normSettingsField),
    values: rec<Record<string, string>>(o.values),
    hash: str(o.hash),
    hand_edited: list<string>(o.hand_edited),
    validation: list<string>(o.validation),
    kept_new_files: list<string>(o.kept_new_files),
    pending_confirm: o.pending_confirm ? { seconds_left: num(o.pending_confirm.seconds_left) } : null,
    applied_differs: bool(o.applied_differs),
  };
}

export interface ServicesView {
  units: { name: string; active: string; sub: string; enabled: string; since?: string }[];
  containers: { name: string; image: string; state: string; status: string }[];
}
export function normServices(x: unknown): ServicesView {
  const o = rec<Partial<ServicesView>>(x);
  return { ...o, units: list<ServicesView["units"][number]>(o.units), containers: list<ServicesView["containers"][number]>(o.containers) };
}

export interface HAView {
  paired: boolean;
  node: string;
  status?: { role?: string; maintenance?: boolean; eligible?: boolean; not_eligible?: string; term?: number; detail?: string };
  check: { ok: boolean; output: string };
  link: string;
  pair_status: string;
}
export function normHA(x: unknown): HAView {
  const o = rec<Partial<HAView>>(x);
  const c = rec<Partial<HAView["check"]>>(o.check);
  return { ...o, paired: bool(o.paired), node: str(o.node), status: o.status ? rec(o.status) : undefined, check: { ok: bool(c.ok), output: str(c.output) }, link: str(o.link), pair_status: str(o.pair_status) };
}

export interface CertInfo {
  file: string;
  subject: string;
  issuer: string;
  not_after: string;
  days_left: number;
  expiring: boolean;
  is_ca: boolean;
  digital_signature: boolean;
  sha256: string;
  dns_names: string[];
}
export interface CertsView {
  fqdn: string;
  certificates: CertInfo[];
}
export function normCerts(x: unknown): CertsView {
  const o = rec<Partial<CertsView>>(x);
  return { ...o, fqdn: str(o.fqdn), certificates: list<CertInfo>(o.certificates).map((c) => ({ ...rec<CertInfo>(c), dns_names: list<string>(rec<CertInfo>(c).dns_names) })) };
}

export interface VersionView {
  api: string;
  kit: { commit: string; dirty: boolean; describe: string };
  easycore_ha_pinned: string;
  easycore_ha_installed: string;
}
export function normVersion(x: unknown): VersionView {
  const o = rec<Partial<VersionView>>(x);
  const k = rec<Partial<VersionView["kit"]>>(o.kit);
  return { ...o, api: str(o.api), kit: { commit: str(k.commit), dirty: bool(k.dirty), describe: str(k.describe) }, easycore_ha_pinned: str(o.easycore_ha_pinned), easycore_ha_installed: str(o.easycore_ha_installed) };
}

// ---------------------------------------------------------------- the stack settings and the admin API's views

export function normStack(x: unknown): StackView {
  const o = rec<Partial<StackView>>(x);
  return {
    ...o,
    kind: str(o.kind),
    fields: list<StackField>(o.fields).map((f) => ({ ...rec<StackField>(f), enum: rec<StackField>(f).enum === undefined || rec<StackField>(f).enum === null ? undefined : list<string>(rec<StackField>(f).enum) })),
    overrides_text: str(o.overrides_text),
    hash: str(o.hash),
    applied_hash: str(o.applied_hash),
    pending_apply: bool(o.pending_apply),
    effective_text: str(o.effective_text),
    baseline_text: str(o.baseline_text),
    validation: list<string>(o.validation),
    restart_note: str(o.restart_note),
    overrides_path: str(o.overrides_path),
  };
}

export function normClientList(x: unknown): ClientSummary[] {
  return list<ClientSummary>(x);
}
export function normSessionList(x: unknown): SessionDetail[] {
  return list<SessionDetail>(x);
}
export function normClientsLive(x: unknown): ClientsLive {
  const o = rec<Partial<ClientsLive>>(x);
  return { ...o, node: str(o.node), clients: normClientList(o.clients) };
}
export function normSessionsLive(x: unknown): SessionsLive {
  const o = rec<Partial<SessionsLive>>(x);
  return { ...o, node: str(o.node), sessions: normSessionList(o.sessions) };
}
export function normHealthLive(x: unknown): HealthLive {
  const o = rec<Partial<HealthLive>>(x);
  const s = rec<Partial<HealthLive["status"]>>(o.status);
  return {
    ...o,
    node: str(o.node),
    health: { status: str(rec<{ status?: string }>(o.health).status) },
    status: { version: str(s.version), build_date: str(s.build_date), uptime_seconds: num(s.uptime_seconds), active_clients: num(s.active_clients) },
  };
}
export function normStatsLive(x: unknown): StatsLive {
  const o = rec<Partial<StatsLive>>(x);
  const b = rec<Partial<StatsLive["bpf"]>>(o.bpf);
  const st = rec<Partial<StatsLive["stats"]>>(o.stats);
  const ip = rec<Partial<StatsLive["ipsec"]>>(o.ipsec);
  return {
    ...o,
    node: str(o.node),
    sampled_at: str(o.sampled_at),
    stats: { active_clients: num(st.active_clients), active_ike_sas: num(st.active_ike_sas), active_child_sas: num(st.active_child_sas), active_bearers: num(st.active_bearers) },
    bpf: { xdp_downlink: rec<Record<string, number>>(b.xdp_downlink), tc_uplink: rec<Record<string, number>>(b.tc_uplink), map_occupancy: rec<Record<string, number>>(b.map_occupancy) },
    gtpu: rec<Record<string, number>>(o.gtpu),
    ipsec: { active_ike_sas: num(ip.active_ike_sas), active_child_sas: num(ip.active_child_sas), esp_packets_in: num(ip.esp_packets_in), esp_packets_out: num(ip.esp_packets_out), esp_bytes_in: num(ip.esp_bytes_in), esp_bytes_out: num(ip.esp_bytes_out) },
  };
}
export function normDiag(x: unknown): ClientDiag {
  const o = rec<Partial<ClientDiag>>(x);
  const def = o.default_bearer ? rec<BearerDiag>(o.default_bearer) : null;
  return { ...o, imsi: str(o.imsi), ue_ip: str(o.ue_ip), outer_ip: str(o.outer_ip), apn: str(o.apn), state: str(o.state), ike_spi_i: str(o.ike_spi_i), ike_spi_r: str(o.ike_spi_r), esp_spi_in: str(o.esp_spi_in), esp_spi_out: str(o.esp_spi_out), last_activity: str(o.last_activity), default_bearer: def, dedicated_bearers: list<BearerDiag>(o.dedicated_bearers) };
}

/** Upgrade view of the pair (GET /epdg/upgrade). */
export interface UpgradeNode {
  node: string;
  role?: string;
  commit?: string;
  dirty?: boolean;
  error?: string;
}
export interface PairUpgradeView {
  nodes: UpgradeNode[];
  latest: string;
  latest_error?: string;
  repo: string;
  clients: number;
  clients_known: boolean;
  up_to_date: boolean;
  /** One ePDG node by design: upgraded in place, Wi-Fi Calling is down during it. */
  single: boolean;
  /** The pair runs in dual-active mode: each node is drained, upgraded and undrained in turn. */
  dual_active?: boolean;
  running_job?: number;
}
export function normPairUpgrade(x: unknown): PairUpgradeView {
  const o = rec<Partial<PairUpgradeView>>(x);
  return { ...o, nodes: list<UpgradeNode>(o.nodes), latest: str(o.latest), repo: str(o.repo), clients: num(o.clients), clients_known: bool(o.clients_known), up_to_date: bool(o.up_to_date), single: bool(o.single), dual_active: bool(o.dual_active) };
}

// ---------------------------------------------------------------- the live views

export type LiveWhat = "clients" | "sessions" | "stats" | "health";
interface LiveTypes {
  clients: ClientsLive;
  sessions: SessionsLive;
  stats: StatsLive;
  health: HealthLive;
}
const LIVE_NORM: { [K in LiveWhat]: (x: unknown) => LiveTypes[K] } = { clients: normClientsLive, sessions: normSessionsLive, stats: normStatsLive, health: normHealthLive };

/** normalizeLive passes a live view (the REST read or a pushed update) through its typed normalizer: no list on a page is null. */
export function normalizeLive<K extends LiveWhat>(what: K, data: unknown): LiveTypes[K] {
  return LIVE_NORM[what](data);
}

// ---------------------------------------------------------------- by request path

/** NORMALIZERS: the node API path (without the /api/v1/ prefix and the query) and its normalizer, first match wins. */
const NORMALIZERS: [RegExp, (x: unknown) => unknown][] = [
  [/^status$/, normStatus],
  [/^version$/, normVersion],
  [/^settings$/, normSettings],
  [/^settings\/(epdg|aaa)$/, normStack],
  [/^services$/, normServices],
  [/^ha$/, normHA],
  [/^certs$/, normCerts],
  [/^jobs\/[^/]+$/, normJob],
  [/^epdg\/clients$/, normClientList],
  [/^epdg\/sessions$/, normSessionList],
  [/^epdg\/clients\/[^/]+\/diag$/, normDiag],
];

/** normalizeEpdg runs the normalizer of a node API path over its answer; a path without one is returned as it is. */
export function normalizeEpdg<T>(path: string, data: unknown): T {
  const p = path.split(/[?#]/)[0].replace(/^\/+/, "").replace(/^api\/v1\//, "");
  for (const [re, f] of NORMALIZERS) if (re.test(p)) return f(data) as T;
  return data as T;
}

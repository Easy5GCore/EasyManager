// OS settings: the client the panels talk to. EasyManager's own node and the
// ePDG nodes (through EasyManager at /api/v1/epdg/{a|b}/api/v1) expose the same
// settings with slightly different field names; each client here prefixes the
// paths and brings the answers to one set of models, so the same panels serve
// both. The normalizers are pure and tested (osclient.test.ts).
import { ApiError, appHeaders } from "./api.ts";
import { normalizeJob, normalizeRef, kindMatches, type ConfirmKind, type JobRef, type OsJob } from "./osjobs.ts";
import type { AccessForm, FirewallForm, FirewallRule } from "./osvalidate.ts";

type Obj = Record<string, unknown>;
const obj = (v: unknown): Obj => (v && typeof v === "object" && !Array.isArray(v) ? (v as Obj) : {});
const str = (v: unknown): string => (typeof v === "string" ? v : typeof v === "number" ? String(v) : "");
const num = (v: unknown): number => {
  const n = typeof v === "string" ? Number(v) : v;
  return typeof n === "number" && Number.isFinite(n) ? n : 0;
};
const strs = (v: unknown): string[] => (Array.isArray(v) ? v.map(str).filter(Boolean) : []);
const arr = (v: unknown): Obj[] => (Array.isArray(v) ? v.map(obj) : []);

/* ---------- models ---------- */

export interface HostEntry {
  address: string;
  names: string[];
}
export interface OsHostModel {
  hostname: string;
  domain: string;
  fqdn: string;
  timezone: string;
  hosts: HostEntry[];
}
export interface TimeServer {
  host: string;
  pool?: boolean;
  nts?: boolean;
  prefer?: boolean;
}
export interface TimeSettings {
  zone: string;
  ubuntu_pools: boolean;
  servers: TimeServer[];
  allow: string[];
  local_stratum: number;
}
export interface OsTimeModel {
  settings: TimeSettings;
  now: string;
  zone: string;
  synchronized: boolean;
  ntp_service: boolean;
  /** Offset to the reference in milliseconds (null: not known). */
  offset_ms: number | null;
  source: string;
}
export interface OsUpdatesModel {
  upgradable: number;
  packages: string[];
  security: string[];
  held: string[];
  reboot_required: boolean;
  outdated_services: string[];
  security_auto: boolean;
}
export interface DiskModel {
  path: string;
  device: string;
  total_mb: number;
  free_mb: number;
}
export interface GrowModel {
  disk: string;
  part: number;
  device: string;
  fstype: string;
  mount: string;
}
export interface OsStorageModel {
  disks: DiskModel[];
  grow: GrowModel | null;
  plan: string[];
  note: string;
}
export interface SwapSettings {
  enabled: boolean;
  size_mb: number;
  swappiness: number | null;
}
export interface OsSwapModel {
  settings: SwapSettings;
  live_mb: number;
  used_mb: number | null;
  current_swappiness: number | null;
}
export interface OsSysctlModel {
  values: Record<string, string>;
  fixed_file: string;
}
export interface OsAccessModel extends AccessForm {
  managed: boolean;
}
export interface BaseRule extends FirewallRule {
  iface?: string;
  management?: boolean;
}
export interface OsFirewallModel {
  firewall: FirewallForm;
  base: BaseRule[];
}
export interface MgmtNic {
  interface: string;
  mac: string;
  addresses: string[];
  gateway: string;
  gateway_on_link: boolean;
  mtu: number;
  dhcp: boolean;
}
export interface Resolvers {
  servers: string[];
  search: string[];
  fallback: string[];
}
export interface OsMgmtModel {
  management: MgmtNic;
  resolvers: Resolvers;
  /** Whether the answer knows the search list (EasyManager's lists the servers only). */
  resolvers_full: boolean;
  listen: string;
  pending_id: string;
}
export interface LogDestination {
  name: string;
  host: string;
  port: number;
  proto: string;
}

/* ---------- normalizers (pure) ---------- */

export function normHost(raw: unknown): OsHostModel {
  const o = obj(raw);
  const inner = obj(o.host);
  const src = Object.keys(inner).length ? inner : o;
  const hostname = str(src.hostname) || str(o.hostname);
  const domain = str(src.domain) || str(o.domain);
  return {
    hostname,
    domain,
    fqdn: str(o.fqdn) || (domain ? `${hostname}.${domain}` : hostname),
    timezone: str(o.timezone),
    hosts: arr(src.hosts).map((h) => ({ address: str(h.address), names: strs(h.names) })),
  };
}

function normTimeSettings(raw: unknown): TimeSettings {
  const s = obj(raw);
  return {
    zone: str(s.zone),
    ubuntu_pools: s.ubuntu_pools === true,
    servers: arr(s.servers).map((x) => ({ host: str(x.host), pool: x.pool === true, nts: x.nts === true, prefer: x.prefer === true })),
    allow: strs(s.allow),
    local_stratum: num(s.local_stratum),
  };
}

export function normTime(raw: unknown): OsTimeModel {
  const o = obj(raw);
  const st = obj(o.state);
  const settings = normTimeSettings(o.settings);
  const off = o.offset_ms !== undefined ? num(o.offset_ms) : st.offset_seconds !== undefined ? num(st.offset_seconds) * 1000 : null;
  return {
    settings,
    now: str(o.now) || str(st.time),
    zone: str(o.zone) || str(st.timezone) || settings.zone,
    synchronized: o.synchronized === true || st.synchronised === true,
    ntp_service: o.ntp_service !== false,
    offset_ms: off,
    source: str(o.source) || str(st.reference),
  };
}

export function normUpdates(raw: unknown): OsUpdatesModel {
  const o = obj(raw);
  const packages = strs(o.packages).length ? strs(o.packages) : Array.isArray(o.upgradable) ? strs(o.upgradable) : [];
  return {
    upgradable: Array.isArray(o.upgradable) ? o.upgradable.length : num(o.upgradable),
    packages,
    security: strs(o.security),
    held: strs(o.held),
    reboot_required: o.reboot_required === true,
    outdated_services: strs(o.outdated_services),
    security_auto: obj(o.policy).security_auto === true,
  };
}

const MB = 1024 * 1024;

export function normStorage(raw: unknown): OsStorageModel {
  const o = obj(raw);
  let disks: DiskModel[] = arr(o.disks).map((d) => ({ path: str(d.path), device: str(d.device), total_mb: num(d.total_mb), free_mb: num(d.free_mb) }));
  const root = obj(o.root);
  if (disks.length === 0 && Object.keys(root).length) {
    disks = [{ path: str(root.mount) || "/", device: str(root.device), total_mb: Math.round(num(root.size_bytes) / MB), free_mb: Math.round(num(root.avail_bytes) / MB) }];
  }
  const g = obj(o.grow);
  const plan = strs(o.grow_plan);
  let grow: GrowModel | null = null;
  if (Object.keys(g).length && str(g.device)) {
    grow = { disk: str(g.disk), part: num(g.part), device: str(g.device), fstype: str(g.fstype), mount: str(g.mount) || "/" };
  } else if (plan.length && disks[0]) {
    // an ePDG node works the plan out itself: the request carries no body it reads
    grow = { disk: "", part: 0, device: str(root.device), fstype: str(root.fstype), mount: str(root.mount) || "/" };
  }
  return { disks, grow, plan, note: str(o.grow_note) };
}

export function normSwap(raw: unknown): OsSwapModel {
  const o = obj(raw);
  const s = Object.keys(obj(o.settings)).length ? obj(o.settings) : o;
  const sw = s.swappiness;
  const live = o.live_mb !== undefined ? num(o.live_mb) : s.enabled === true ? num(s.size_mb) : 0;
  return {
    settings: { enabled: s.enabled === true, size_mb: num(s.size_mb), swappiness: typeof sw === "number" ? sw : null },
    live_mb: live,
    used_mb: o.used_mb !== undefined ? num(o.used_mb) : null,
    current_swappiness: typeof o.current_swappiness === "number" ? o.current_swappiness : null,
  };
}

export function normSysctl(raw: unknown): OsSysctlModel {
  const o = obj(raw);
  const values: Record<string, string> = {};
  for (const [k, v] of Object.entries(obj(o.values))) values[k] = str(v);
  return { values, fixed_file: str(o.fixed_file) };
}

export function normAccess(raw: unknown): OsAccessModel {
  const o = obj(raw);
  const ssh = obj(o.ssh);
  return {
    ssh: { password_auth: ssh.password_auth === true, root_login: str(ssh.root_login) || "prohibit-password", port: num(ssh.port) || 22 },
    users: arr(o.users).map((u) => ({ name: str(u.name), sudo: u.sudo === true, keys: strs(u.keys), locked: u.locked === true })),
    managed: o.managed !== false,
  };
}

function normRule(r: Obj): BaseRule {
  return { name: str(r.name), proto: str(r.proto) || "tcp", ports: strs(r.ports), from: strs(r.from), iface: str(r.iface) || undefined, management: r.management === true };
}

export function normFirewall(raw: unknown): OsFirewallModel {
  const o = obj(raw);
  const f = Object.keys(obj(o.firewall)).length ? obj(o.firewall) : o;
  const mode = str(f.mode);
  return {
    firewall: {
      mode: mode === "appliance" || mode === "scoped" ? mode : "off",
      management_from: strs(f.management_from),
      open: arr(f.open).map(normRule),
    },
    base: arr(o.base).map(normRule),
  };
}

export function normMgmt(raw: unknown): OsMgmtModel {
  const o = obj(raw);
  const m = obj(o.management);
  const rs = o.resolvers;
  const full = !!rs && !Array.isArray(rs) && typeof rs === "object";
  const r = obj(rs);
  const pend = obj(o.pending ?? o.pending_confirm);
  return {
    management: {
      interface: str(m.interface),
      mac: str(m.mac),
      addresses: strs(m.addresses),
      gateway: str(m.gateway),
      gateway_on_link: m.gateway_on_link === true,
      mtu: num(m.mtu),
      dhcp: m.dhcp === true,
    },
    resolvers: { servers: full ? strs(r.servers) : strs(rs), search: full ? strs(r.search) : [], fallback: full ? strs(r.fallback) : [] },
    resolvers_full: full,
    listen: str(o.listen),
    pending_id: str(pend.id) || str(pend.job_id),
  };
}

export function normDestinations(raw: unknown): LogDestination[] {
  return arr(obj(raw).destinations).map((d) => ({ name: str(d.name), host: str(d.host), port: num(d.port) || 514, proto: str(d.proto) || "udp" }));
}

/* ---------- transport ---------- */

/** osFetch calls a node API under a prefix; JSON in, JSON out; a problem becomes an ApiError. */
export async function osFetch<T = unknown>(prefix: string, path: string, init?: { method?: string; body?: unknown; text?: boolean }): Promise<T> {
  const method = init?.method ?? "GET";
  const headers = new Headers({ Accept: init?.text ? "text/plain" : "application/json" });
  appHeaders(method, headers);
  let body: BodyInit | undefined;
  if (init?.body !== undefined) {
    headers.set("Content-Type", "application/json");
    body = JSON.stringify(init.body);
  }
  const r = await fetch(`${prefix}${path}`, { method, headers, body, credentials: "same-origin" });
  if (!r.ok) {
    let detail = r.statusText || `HTTP ${r.status}`;
    let code = "";
    try {
      const p = (await r.json()) as { detail?: string; code?: string };
      detail = p.detail || detail;
      code = p.code ?? "";
    } catch {
      /* not JSON */
    }
    throw new ApiError(r.status, detail, code);
  }
  if (init?.text) return (await r.text()) as T;
  const text = await r.text();
  return (text ? JSON.parse(text) : {}) as T;
}

/* ---------- the client ---------- */

export interface PowerOptions {
  switch_first: boolean;
  force: boolean;
}
export interface MgmtChange {
  management: { interface: string; mac: string; dhcp: boolean; addresses: string[]; gateway: string; gateway_on_link: boolean; mtu: number };
  /** null keeps the host's resolvers. */
  resolvers: Resolvers | null;
}

/** OsClient is everything the OS settings panels call. */
export interface OsClient {
  /** A cache key: panels of different nodes never share data. */
  id: string;
  /** "manager" is EasyManager's own node; "epdg" is an ePDG node through EasyManager. */
  scope: "manager" | "epdg" | "agw";
  /** The ePDG's confirm of a re-addressing travels through EasyManager, so the browser may stay where it is. */
  confirmFromHere: boolean;
  host(): Promise<OsHostModel>;
  putHost(h: { hostname: string; domain: string; timezone: string; hosts: HostEntry[] }): Promise<JobRef>;
  time(): Promise<OsTimeModel>;
  putTime(s: TimeSettings): Promise<JobRef>;
  setTime(iso: string): Promise<JobRef>;
  syncTime(): Promise<JobRef>;
  updates(): Promise<OsUpdatesModel>;
  applyUpdates(): Promise<JobRef>;
  restartOutdated(): Promise<JobRef>;
  putPolicy(securityAuto: boolean): Promise<JobRef>;
  reboot(o: PowerOptions): Promise<JobRef>;
  shutdown(o: PowerOptions): Promise<JobRef>;
  storage(): Promise<OsStorageModel>;
  grow(g: GrowModel): Promise<JobRef>;
  swap(): Promise<OsSwapModel>;
  putSwap(s: SwapSettings): Promise<JobRef>;
  sysctl(): Promise<OsSysctlModel>;
  putSysctl(values: Record<string, string>): Promise<JobRef>;
  access(): Promise<OsAccessModel>;
  putAccess(a: AccessForm): Promise<JobRef>;
  firewall(): Promise<OsFirewallModel>;
  putFirewall(f: FirewallForm): Promise<JobRef>;
  management(): Promise<OsMgmtModel>;
  putManagement(c: MgmtChange): Promise<JobRef>;
  destinations(): Promise<LogDestination[]>;
  putDestinations(d: LogDestination[]): Promise<JobRef>;
  job(id: string): Promise<OsJob>;
  /** The change of this kind that waits for its confirm, if any. */
  pending(kind: ConfirmKind): Promise<OsJob | null>;
  confirm(job: OsJob): Promise<void>;
  revert(job: OsJob): Promise<void>;
  cancel(job: OsJob): Promise<void>;
}

const noEmpty = <T,>(v: T[] | undefined): T[] => v ?? [];

/** emClient is EasyManager's own node: /api/v1/system/... */
export function emClient(): OsClient {
  const f = <T = unknown,>(path: string, init?: { method?: string; body?: unknown }) => osFetch<T>("/api/v1", path, init);
  const change = async (path: string, method: string, body?: unknown, kind = ""): Promise<JobRef> => normalizeRef(await f(path, { method, body }), kind);
  return {
    id: "em",
    scope: "manager",
    confirmFromHere: false,
    host: async () => normHost(await f("/system/host")),
    putHost: (h) => change("/system/host", "PUT", h, "os.host"),
    time: async () => normTime(await f("/system/time")),
    putTime: (s) => change("/system/time", "PUT", s, "os.time"),
    setTime: (iso) => change("/system/time/set", "POST", { time: iso }, "os.time.set"),
    syncTime: () => change("/system/time/sync", "POST", undefined, "os.time.sync"),
    updates: async () => normUpdates(await f("/system/os-updates")),
    applyUpdates: () => change("/system/os-updates/apply", "POST", undefined, "os.updates.apply"),
    restartOutdated: () => change("/system/os-updates/restart", "POST", undefined, "os.updates.restart"),
    putPolicy: (b) => change("/system/os-updates/policy", "PUT", { security_auto: b }, "os.updates.policy"),
    reboot: (o) => change("/system/reboot", "POST", o, "os.reboot"),
    shutdown: (o) => change("/system/shutdown", "POST", o, "os.shutdown"),
    storage: async () => normStorage(await f("/system/storage")),
    grow: (g) => change("/system/storage/grow", "POST", g, "storage.grow"),
    swap: async () => normSwap(await f("/system/swap")),
    putSwap: (s) => change("/system/swap", "PUT", s.swappiness === null ? { enabled: s.enabled, size_mb: s.size_mb } : s, "os.swap"),
    sysctl: async () => normSysctl(await f("/system/sysctl")),
    putSysctl: (values) => change("/system/sysctl", "PUT", { values }, "os.sysctl"),
    access: async () => normAccess(await f("/system/access")),
    putAccess: (a) => change("/system/access", "PUT", a, "os.access"),
    firewall: async () => normFirewall(await f("/system/firewall")),
    putFirewall: (fw) => change("/system/firewall", "PUT", fw, "os.firewall"),
    management: async () => normMgmt(await f("/system/network/management")),
    putManagement: (c) => change("/system/network/management", "PUT", c.resolvers ? { management: c.management, resolvers: c.resolvers } : { management: c.management }, "net.mgmt"),
    destinations: async () => normDestinations(await f("/logs/destinations")),
    putDestinations: (d) => change("/logs/destinations", "PUT", { destinations: d }, "os.logship"),
    job: async (id) => normalizeJob(await f(`/system/hostjobs/${encodeURIComponent(id)}`)),
    pending: async (kind) => {
      const all = (await f<unknown[]>("/system/hostjobs")) ?? [];
      const j = noEmpty(all).map((x) => normalizeJob(x)).find((x) => x.state === "awaiting_confirm" && kindMatches(x.kind, kind));
      return j ?? null;
    },
    confirm: async (j) => void (await f(`/system/hostjobs/${encodeURIComponent(j.id)}/confirm`, { method: "POST" })),
    revert: async (j) => void (await f(`/system/hostjobs/${encodeURIComponent(j.id)}/revert`, { method: "POST" })),
    cancel: async (j) => void (await f(`/system/hostjobs/${encodeURIComponent(j.id)}/cancel`, { method: "POST" })),
  };
}

const CONFIRM_PATH: Record<ConfirmKind, string> = {
  access: "/system/access",
  firewall: "/system/firewall",
  management: "/system/network/management",
};

function kindOfJob(kind: string): ConfirmKind | null {
  for (const k of ["access", "firewall", "management"] as ConfirmKind[]) if (kindMatches(kind, k)) return k;
  return null;
}

/** epdgOsClient is one ePDG node: /api/v1/epdg/{node}/api/v1/system/... */
export function epdgOsClient(node: "a" | "b"): OsClient {
  return kitOsClient("epdg", node);
}

/** kitOsClient is one node of a kit-based product EasyManager forwards to (the ePDG, the Wi-Fi gateway): the same
 * management API shape under /api/v1/<product>/{node}/api/v1/system/... */
export function kitOsClient(product: "epdg" | "agw", node: "a" | "b"): OsClient {
  const f = <T = unknown,>(path: string, init?: { method?: string; body?: unknown }) => osFetch<T>(`/api/v1/${product}/${node}/api/v1`, path, init);
  const change = async (path: string, method: string, body?: unknown, kind = ""): Promise<JobRef> => normalizeRef(await f(path, { method, body }), kind);
  const pendingOf = async (kind: ConfirmKind): Promise<OsJob | null> => {
    const v = obj(await f(CONFIRM_PATH[kind]));
    const p = obj(v.pending_confirm);
    const id = str(p.job_id);
    return id ? await client.job(id) : null;
  };
  const client: OsClient = {
    id: `${product}-${node}`,
    scope: product,
    confirmFromHere: true,
    host: async () => normHost(await f("/system/host")),
    putHost: (h) => change("/system/host", "PUT", h, "os.host"),
    time: async () => normTime(await f("/system/time")),
    putTime: (s) => change("/system/time", "PUT", s, "os.time"),
    setTime: (iso) => change("/system/time/set", "POST", { time: iso }, "os.time-set"),
    syncTime: () => change("/system/time/sync", "POST", undefined, "os.time-sync"),
    updates: async () => normUpdates(await f("/system/os-updates")),
    applyUpdates: () => change("/system/os-updates/apply", "POST", undefined, "os.updates-apply"),
    restartOutdated: () => change("/system/os-updates/restart", "POST", undefined, "os.updates-restart"),
    putPolicy: (b) => change("/system/os-updates/policy", "PUT", { security_auto: b }, "os.updates-policy"),
    reboot: (o) => change("/system/reboot", "POST", o, "os.power"),
    shutdown: (o) => change("/system/shutdown", "POST", o, "os.power"),
    storage: async () => normStorage(await f("/system/storage")),
    grow: (g) => change("/system/storage/grow", "POST", g, "os.storage-grow"),
    swap: async () => normSwap(await f("/system/swap")),
    putSwap: (s) => change("/system/swap", "PUT", s.swappiness === null ? { enabled: s.enabled, size_mb: s.size_mb } : s, "os.swap"),
    sysctl: async () => normSysctl(await f("/system/sysctl")),
    putSysctl: (values) => change("/system/sysctl", "PUT", { values }, "os.sysctl"),
    access: async () => normAccess(await f("/system/access")),
    putAccess: (a) => change("/system/access", "PUT", a, "os.access"),
    firewall: async () => normFirewall(await f("/system/firewall")),
    putFirewall: (fw) => change("/system/firewall", "PUT", fw, "os.firewall"),
    management: async () => normMgmt(await f("/system/network/management")),
    putManagement: (c) => {
      // the ePDG node takes the NIC's fields at the top of the body, with the resolvers beside them
      const m = c.management;
      return change("/system/network/management", "PUT", { ...m, ...(c.resolvers ? { resolvers: c.resolvers } : {}) }, "os.management");
    },
    destinations: async () => normDestinations(await f("/logs/destinations")),
    putDestinations: (d) => change("/logs/destinations", "PUT", { destinations: d }, "os.logship"),
    job: async (id) => normalizeJob(await f(`/jobs/${encodeURIComponent(id)}`)),
    pending: pendingOf,
    confirm: async (j) => {
      const k = kindOfJob(j.kind);
      if (!k) throw new ApiError(422, "This job does not wait for a confirm.");
      await f(`${CONFIRM_PATH[k]}/confirm`, { method: "POST" });
    },
    revert: async (j) => {
      const k = kindOfJob(j.kind);
      if (!k) throw new ApiError(422, "This job does not wait for a confirm.");
      await f(`${CONFIRM_PATH[k]}/revert`, { method: "POST" });
    },
    cancel: async (j) => {
      const k = kindOfJob(j.kind);
      if (k) await f(`${CONFIRM_PATH[k]}/revert`, { method: "POST" });
    },
  };
  return client;
}

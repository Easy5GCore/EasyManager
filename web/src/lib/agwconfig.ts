// The Wi-Fi gateway Configuration pages' pure helpers (tested in agwconfig.test.ts): draft diffing, validation in the
// pages' words, the site-key forms of the Tunnel and RadSec pages. No React, no API calls.

export interface AgwClientRow {
  name: string;
  source: string;
  /** Write only: empty keeps the secret the node has. */
  secret?: string;
  secret_set?: boolean;
  access_mode: string;
}

export interface AgwSsidRow {
  ssid: string;
  apn: string;
  wifi_mode: string;
  vlan_id: number;
  access_mode: string;
  ambr_uplink_kbps: number;
  ambr_downlink_kbps: number;
}

export interface AgwEchoRow {
  enabled: boolean;
  interval_seconds: number;
  timeout_seconds: number;
  max_failures: number;
}

export interface AgwTimersRow {
  s2a: { control_echo: AgwEchoRow; user_echo: AgwEchoRow };
}

export interface AgwLiveModel {
  level: string;
  pcscf_option_120: boolean;
  clients: AgwClientRow[];
  ssids: AgwSsidRow[];
  timers?: AgwTimersRow | null;
}

export const LOG_LEVELS = ["debug", "info", "warn", "error"] as const;

export const WIFI_MODES: { value: string; label: string; hint: string }[] = [
  { value: "internet_via_epdg", label: "Internet Via ePDG", hint: "Internet on the Wi-Fi network; VoWiFi goes through the ePDG." },
  { value: "native_ims", label: "Native IMS", hint: "The IMS APN over S2a, straight to the core." },
];

export function wifiModeLabel(v: string): string {
  return WIFI_MODES.find((m) => m.value === v)?.label ?? (v || "Not Set");
}

/** modelOf copies the editable model out of a view (the draft starts as this). */
export function modelOf(v: AgwLiveModel): AgwLiveModel {
  return JSON.parse(JSON.stringify({ level: v.level, pcscf_option_120: v.pcscf_option_120, clients: v.clients ?? [], ssids: v.ssids ?? [], timers: v.timers ?? undefined })) as AgwLiveModel;
}

/** reviewBody is what POST /agw/config/review gets: the timers only when the serving node has the typed API. Secrets
 * stay as typed (empty keeps), the read-only flag is dropped. */
export function reviewBody(d: AgwLiveModel, typed: boolean): AgwLiveModel {
  const out: AgwLiveModel = {
    level: d.level,
    pcscf_option_120: d.pcscf_option_120,
    clients: d.clients.map((c) => ({ name: c.name.trim(), source: c.source.trim(), secret: c.secret ?? "", access_mode: c.access_mode })),
    ssids: d.ssids.map((s) => ({ ...s, ssid: s.ssid.trim(), apn: s.apn.trim(), vlan_id: num(s.vlan_id), ambr_uplink_kbps: num(s.ambr_uplink_kbps), ambr_downlink_kbps: num(s.ambr_downlink_kbps) })),
  };
  if (typed && d.timers) out.timers = d.timers;
  return out;
}

function num(n: unknown): number {
  const v = Math.trunc(Number(n));
  return Number.isFinite(v) ? v : 0;
}

/** isDirty compares the draft with the loaded model (a typed secret counts as a change). */
export function isDirty(base: AgwLiveModel | null | undefined, draft: AgwLiveModel | null | undefined, typed: boolean): boolean {
  if (!base || !draft) return false;
  return JSON.stringify(reviewBody(withoutSecretFlag(base), typed)) !== JSON.stringify(reviewBody(withoutSecretFlag(draft), typed));
}

function withoutSecretFlag(m: AgwLiveModel): AgwLiveModel {
  return { ...m, clients: m.clients.map((c) => ({ ...c, secret: c.secret ?? "" })) };
}

/** changeCount counts the edited rows and settings, for the save bar. */
export function changeCount(base: AgwLiveModel | null | undefined, draft: AgwLiveModel | null | undefined, typed: boolean): number {
  if (!base || !draft) return 0;
  let n = 0;
  if (base.level !== draft.level) n++;
  if (base.pcscf_option_120 !== draft.pcscf_option_120) n++;
  if (typed && JSON.stringify(base.timers ?? null) !== JSON.stringify(draft.timers ?? null)) n++;
  n += rowsChanged(base.clients.map((c) => ({ ...c, secret: "" })), draft.clients.map((c) => ({ ...c, secret: "" })));
  n += draft.clients.filter((c) => (c.secret ?? "") !== "").length;
  n += rowsChanged(base.ssids, draft.ssids);
  return n;
}

function rowsChanged(a: unknown[], b: unknown[]): number {
  let n = Math.abs(a.length - b.length);
  for (let i = 0; i < Math.min(a.length, b.length); i++) if (JSON.stringify(a[i]) !== JSON.stringify(b[i])) n++;
  return n;
}

/** moveItem moves an item up (-1) or down (+1); out of range returns the list unchanged. */
export function moveItem<T>(list: T[], i: number, dir: -1 | 1): T[] {
  const j = i + dir;
  if (i < 0 || i >= list.length || j < 0 || j >= list.length) return list;
  const out = list.slice();
  [out[i], out[j]] = [out[j], out[i]];
  return out;
}

// ---- validation

const ipv4 = /^(25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)(\.(25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)){3}$/;
const ipv6 = /^[0-9a-fA-F:]+$/;

/** isIPv4 is a dotted quad. */
export function isIPv4(s: string): boolean {
  return ipv4.test(s);
}

/** isIPOrCIDR accepts an IPv4 or IPv6 address, or a network with its prefix length. */
export function isIPOrCIDR(s: string): boolean {
  const t = s.trim();
  if (!t) return false;
  const [addr, pfx, extra] = t.split("/");
  if (extra !== undefined) return false;
  const v4 = ipv4.test(addr);
  const v6 = !v4 && addr.includes(":") && ipv6.test(addr) && addr.split(":").length <= 8;
  if (!v4 && !v6) return false;
  if (pfx === undefined) return true;
  if (!/^\d{1,3}$/.test(pfx)) return false;
  return Number(pfx) <= (v4 ? 32 : 128);
}

export interface RowErrors {
  [field: string]: string | undefined;
}

/** ssidErrors lists each row's errors: an empty or duplicate SSID, an empty APN, VLAN and AMBR ranges. */
export function ssidErrors(rows: AgwSsidRow[]): RowErrors[] {
  const seen = new Map<string, number>();
  return rows.map((r, i) => {
    const e: RowErrors = {};
    const name = r.ssid.trim();
    if (!name) e.ssid = "Enter the SSID, or * for every other SSID.";
    else if (seen.has(name)) e.ssid = `This SSID is already in row ${seen.get(name)! + 1}.`;
    else seen.set(name, i);
    if (name.length > 32) e.ssid = "An SSID is at most 32 characters.";
    if (!r.apn.trim()) e.apn = "Enter the APN the sessions get.";
    const v = Number(r.vlan_id);
    if (!Number.isInteger(v) || v < 0 || v > 4094) e.vlan_id = "A VLAN ID is 0 to 4094.";
    for (const k of ["ambr_uplink_kbps", "ambr_downlink_kbps"] as const) {
      const a = Number(r[k]);
      if (!Number.isInteger(a) || a < 0) e[k] = "Enter 0 or a whole number of kbps.";
    }
    return e;
  });
}

/** clientErrors lists each AP group's errors; a group the node does not have yet needs a secret. */
export function clientErrors(rows: AgwClientRow[], existing: AgwClientRow[]): RowErrors[] {
  const known = new Set(existing.map((c) => c.name));
  const seen = new Map<string, number>();
  return rows.map((r, i) => {
    const e: RowErrors = {};
    const name = r.name.trim();
    if (!name) e.name = "Enter a name for these access points.";
    else if (seen.has(name)) e.name = `This name is already in row ${seen.get(name)! + 1}.`;
    else seen.set(name, i);
    if (!r.source.trim()) e.source = "Enter an address or a network (CIDR).";
    else if (!isIPOrCIDR(r.source)) e.source = "Not an IP address or a CIDR network.";
    if (!(r.secret ?? "").trim() && !(known.has(name) && r.secret_set)) e.secret = "A new group needs a secret.";
    return e;
  });
}

/** hasErrors tells whether any row has an error. */
export function hasErrors(...lists: RowErrors[][]): boolean {
  return lists.some((l) => l.some((e) => Object.values(e).some(Boolean)));
}

/** timerErrors checks the echo timers the way the daemon does: positive interval, timeout below it, failures >= 1. */
export function timerErrors(t: AgwTimersRow | null | undefined): string[] {
  if (!t) return [];
  const out: string[] = [];
  for (const [name, e] of [["Control", t.s2a.control_echo], ["User", t.s2a.user_echo]] as const) {
    if (!e.enabled) continue;
    if (!(e.interval_seconds > 0)) out.push(`${name} Echo: the interval must be above 0 seconds.`);
    if (!(e.timeout_seconds > 0)) out.push(`${name} Echo: the timeout must be above 0 seconds.`);
    else if (e.timeout_seconds > e.interval_seconds) out.push(`${name} Echo: the timeout must not be longer than the interval.`);
    if (!(e.max_failures >= 1)) out.push(`${name} Echo: allow at least 1 failure.`);
  }
  return out;
}

/** newClient and newSsid are the rows the Add buttons make. */
export function newClient(): AgwClientRow {
  return { name: "", source: "", secret: "", secret_set: false, access_mode: "" };
}
export function newSsid(): AgwSsidRow {
  return { ssid: "", apn: "", wifi_mode: "internet_via_epdg", vlan_id: 0, access_mode: "", ambr_uplink_kbps: 0, ambr_downlink_kbps: 0 };
}

/** maskDiff hides anything that looks like a secret value in a unified diff line (the nodes mask them already; this
 * is the second line of defence). */
export function maskDiff(diff: string): string {
  return diff.replace(/^([+-]\s*(?:secret|password|key)\s*:\s*)(\S.*)$/gim, (_m, p: string, v: string) => (/^["']?\*+["']?$|^["']?•+/.test(v.trim()) ? p + v : p + "********"));
}

// ---- site keys (the forms of the Access Mode, Tunnel and RadSec pages)

export type SiteKeyKind = "text" | "number" | "yes_no" | "enum" | "list";

export interface SiteKeyForm {
  key: string;
  label: string;
  hint: string;
  kind: SiteKeyKind;
  enum?: string[];
  /** The kit's default shown as the placeholder. */
  def?: string;
  min?: number;
  max?: number;
  /** A value that differs per node is not saved on all nodes. */
  perNode?: boolean;
}

export const ACCESS_MODE_KEY: SiteKeyForm = {
  key: "ACCESS_MODE",
  label: "Gateway Default Access Mode",
  hint: "The mode every session gets unless its SSID or its AP group names another. A change restarts the daemon.",
  kind: "enum",
  enum: ["auth_only", "tunnel", "vlan"],
  def: "auth_only",
};

export const TUNNEL_KEYS: SiteKeyForm[] = [
  { key: "TUNNEL_ENABLED", label: "Accept Tunnels", hint: "Yes accepts SoftGRE and EoGRE tunnels also while the default mode is not Tunnel (an SSID or an AP group uses it). Automatic when the default mode is Tunnel. The gateway tells SoftGRE and EoGRE apart by itself.", kind: "yes_no" },
  { key: "TUNNEL_LOCAL_IP", label: "Tunnel Endpoint Address", hint: "The address the access points send GRE to. It must answer ping: a /32 on the dummy interface that OSPF announces. Empty: the gateway's floating service address, so a pair fails over by itself.", kind: "text" },
  { key: "TUNNEL_ALLOWED_SOURCES", label: "Allowed Tunnel Sources", hint: "The outer source networks a tunnel may be learned from, separated by spaces. Required. GRE has no authentication: keep it tight.", kind: "list" },
  { key: "TUNNEL_IDLE_TIMEOUT", label: "Idle Timeout (Seconds)", hint: "Seconds without traffic before a tunnel is removed; 0 never removes it.", kind: "number", def: "300", min: 0 },
  { key: "TUNNEL_INNER_VLAN", label: "Inner VLAN", hint: "Accept only this 802.1Q tag inside the tunnel and strip it; 0 means untagged inside.", kind: "number", def: "0", min: 0, max: 4094 },
  { key: "TUNNEL_GRE_KEY", label: "GRE Key", hint: "Every tunnel must carry this GRE key; 0 means keyless.", kind: "number", def: "0", min: 0, max: 4294967295 },
  { key: "TUNNEL_MTU", label: "Tunnel MTU", hint: "576 to 9000. The 1500 outer path minus IP (20), GRE (4) and Ethernet (14) gives 1462.", kind: "number", def: "1462", min: 576, max: 9000 },
  { key: "TUNNEL_MANAGE_BRIDGE", label: "Gateway Owns The Bridge", hint: "Yes: the daemon makes the access bridge and the network scripts make no access interface. No: the network scripts make it and the daemon only uses it.", kind: "yes_no", def: "yes" },
  { key: "TUNNEL_PORT_ISOLATION", label: "Port Isolation", hint: "Yes keeps phones on different access points from reaching each other through the bridge.", kind: "yes_no", def: "yes" },
  { key: "TUNNEL_REFLECT_KEEPALIVE", label: "Answer GRE Keepalives", hint: "Yes answers Cisco style GRE-in-GRE keepalives.", kind: "yes_no", def: "yes" },
];

export const ACCESS_SIDE_KEYS: SiteKeyForm[] = [
  { key: "ACCESS_IF", label: "Access Interface Or Bridge", hint: "VLAN mode: the NIC (per node). Tunnel mode: the bridge's name (default br-agw; it is no NIC).", kind: "text", perNode: true },
  { key: "ACCESS_VLAN", label: "Access VLAN", hint: "VLAN mode: the VLAN ID of the sub-interface made on the access NIC. Leave empty in Tunnel mode.", kind: "number", min: 1, max: 4094 },
  { key: "ACCESS_GATEWAY_IP", label: "Client Gateway Address", hint: "The gateway's address on the clients' network (the DHCP router). Required when the site has an access side.", kind: "text" },
  { key: "ACCESS_NETMASK", label: "Client Netmask", hint: "The netmask of the clients' network, for example 255.255.255.0.", kind: "text" },
  { key: "WIFI_POOL", label: "Client Pool", hint: "The network the phones' addresses come from (CIDR). OSPF never installs it from a neighbour.", kind: "text" },
  { key: "ACCESS_DNS", label: "Fallback DNS Servers", hint: "Separated by spaces. DHCP hands out the DNS servers the packet core returns and uses these only as the fallback.", kind: "list" },
  { key: "DHCP_LEASE_SEC", label: "DHCP Lease (Seconds)", hint: "How long a phone's address lease lasts.", kind: "number", def: "600", min: 30 },
  { key: "DHCP_INTERFACE_MTU", label: "DHCP Interface MTU", hint: "The MTU handed out to the phones in DHCP.", kind: "number", def: "1400", min: 576, max: 9000 },
];

export const RADSEC_KEYS: SiteKeyForm[] = [
  { key: "RADSEC_ENABLED", label: "RadSec Enabled", hint: "Yes serves RADIUS over TLS (TCP 2083) to the access points next to plain RADIUS. The client CA must be in place first.", kind: "yes_no" },
  { key: "RADSEC_LISTEN", label: "RadSec Listen Address", hint: "The address and port RadSec listens on.", kind: "text", def: "0.0.0.0:2083" },
  { key: "RADSEC_REQUIRE_CLIENT_CERT", label: "Require Client Certificates", hint: "Yes: only access points whose certificate the client CA signed may connect. No accepts any TLS client (a lab only).", kind: "yes_no", def: "yes" },
];

/** validateSiteKey checks one value in the page's words ("" is always fine: the key is left out). */
export function validateSiteKey(f: SiteKeyForm, value: string): string | undefined {
  const v = value.trim();
  if (!v) return undefined;
  switch (f.kind) {
    case "yes_no":
      return v === "yes" || v === "no" ? undefined : "Choose Yes or No.";
    case "enum":
      return f.enum?.includes(v) ? undefined : `Choose one of: ${f.enum?.join(", ")}.`;
    case "number": {
      if (!/^\d+$/.test(v)) return "Enter a whole number.";
      const n = Number(v);
      if (f.min !== undefined && n < f.min) return `At least ${f.min}.`;
      if (f.max !== undefined && n > f.max) return `At most ${f.max}.`;
      return undefined;
    }
    case "list":
      return f.key === "TUNNEL_ALLOWED_SOURCES" || f.key === "ACCESS_DNS" ? (v.split(/[\s,]+/).every(isIPOrCIDR) ? undefined : "Every item must be an IP address or a CIDR network.") : undefined;
    default:
      if (f.key === "TUNNEL_LOCAL_IP" || f.key === "ACCESS_GATEWAY_IP" || f.key === "ACCESS_NETMASK") return isIPv4(v) ? undefined : "Not an IPv4 address.";
      if (f.key === "WIFI_POOL") return isIPOrCIDR(v) && v.includes("/") ? undefined : "Enter a network with its prefix length, for example 10.10.60.0/24.";
      if (f.key === "RADSEC_LISTEN") return /^(\[[0-9a-fA-F:]+\]|[0-9.]+|):\d{1,5}$/.test(v) && Number(v.slice(v.lastIndexOf(":") + 1)) <= 65535 ? undefined : "Use address:port, for example 0.0.0.0:2083.";
      return undefined;
  }
}

/** siteChanges is what differs between the node's values and the edits (an unchanged edit is dropped). */
export function siteChanges(values: Record<string, string>, edit: Record<string, string>): Record<string, string> {
  const out: Record<string, string> = {};
  for (const [k, v] of Object.entries(edit)) if ((values[k] ?? "") !== v) out[k] = v;
  return out;
}

/** siteErrors validates the edited keys of a form list. */
export function siteErrors(forms: SiteKeyForm[], values: Record<string, string>): Record<string, string> {
  const out: Record<string, string> = {};
  for (const f of forms) {
    const e = validateSiteKey(f, values[f.key] ?? "");
    if (e) out[f.key] = e;
  }
  return out;
}

/** agwNodeName is "Node A" for "a". */
export function agwNodeName(n: string): string {
  return `Node ${n.toUpperCase()}`;
}

/** applyOrder puts the non-serving nodes first (the standby takes a change before the node in use). */
export function applyOrder<T extends string>(nodes: T[], serving: T | undefined): T[] {
  return [...nodes].sort((a, b) => Number(a === serving) - Number(b === serving));
}

/** pemKind says what a pasted block looks like, so a certificate pasted into the key field is caught. */
export function pemKind(pem: string): "certificate" | "key" | "none" {
  if (/-----BEGIN (?:[A-Z]+ )?PRIVATE KEY-----/.test(pem)) return "key";
  if (/-----BEGIN CERTIFICATE-----/.test(pem)) return "certificate";
  return "none";
}

/** uploadErrors checks an upload's two PEM boxes before they are sent. */
export function uploadErrors(cert: string, key: string): string[] {
  const out: string[] = [];
  if (pemKind(cert) !== "certificate") out.push("The certificate box needs a PEM certificate (BEGIN CERTIFICATE).");
  if (pemKind(key) !== "key") out.push("The key box needs a PEM private key (BEGIN PRIVATE KEY).");
  return out;
}

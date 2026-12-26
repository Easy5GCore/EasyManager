// OS settings: the client-side checks that keep a change from locking the
// operator out (the node checks again and refuses the same things), and the
// small parsers of the forms. Pure; tested in osvalidate.test.ts.
import { cidr, ipv4, splitList } from "./network.ts";

export type Errors<T extends string = string> = Partial<Record<T, string>>;

/** isAddrOrCidr: an IPv4 address, or one with a prefix length, or an IPv6 literal. */
export function isAddrOrCidr(s: string): boolean {
  const v = s.trim();
  if (!v) return false;
  if (v.includes(":")) return /^[0-9a-fA-F:]+(\/\d{1,3})?$/.test(v) && (v.match(/:/g) ?? []).length >= 2;
  return v.includes("/") ? cidr(v) !== null : ipv4(v) !== null;
}

/** isHostName: a DNS name or an address. */
export function isHostName(s: string): boolean {
  const v = s.trim();
  if (!v) return false;
  if (isAddrOrCidr(v)) return !v.includes("/");
  return /^(?=.{1,253}$)([A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?)(\.[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?)*$/.test(v);
}

/* ---------- SSH access ---------- */

export interface AccessUser {
  name: string;
  sudo: boolean;
  keys: string[];
  locked: boolean;
}
export interface AccessForm {
  ssh: { password_auth: boolean; root_login: string; port: number };
  users: AccessUser[];
}

export const ROOT_LOGIN = ["prohibit-password", "no", "yes", "forced-commands-only"];
const KEY = /^(ssh-(rsa|ed25519|dss)|ecdsa-sha2-nistp(256|384|521)|sk-ssh-ed25519@openssh\.com|sk-ecdsa-sha2-nistp256@openssh\.com) [A-Za-z0-9+/=]+( .*)?$/;

/** validKey: one line of an authorized_keys file. */
export function validKey(k: string): boolean {
  return KEY.test(k.trim());
}

/** parseKeys reads a textarea of keys, one per line; blank lines and comments go. */
export function parseKeys(s: string): string[] {
  return s.split("\n").map((l) => l.trim()).filter((l) => l && !l.startsWith("#"));
}

/** hasLoginKey: some account that is not locked can log in with a key. */
export function hasLoginKey(a: AccessForm): boolean {
  return a.users.some((u) => !u.locked && u.keys.length > 0);
}

/** validateAccess: what stops the Save. Password login off with no key anywhere would lock everyone out. */
export function validateAccess(a: AccessForm): string[] {
  const out: string[] = [];
  if (!a.ssh.password_auth && !hasLoginKey(a)) {
    out.push("Password login is off and no account has an SSH key: nobody could log in. Add a key first, or keep password login on.");
  }
  if (!Number.isInteger(a.ssh.port) || a.ssh.port < 1 || a.ssh.port > 65535) out.push("The SSH port is 1 to 65535.");
  if (!ROOT_LOGIN.includes(a.ssh.root_login)) out.push("Root login is one of prohibit-password, no, yes or forced-commands-only.");
  const seen = new Set<string>();
  for (const u of a.users) {
    if (!/^[a-z_][a-z0-9_-]{0,31}$/.test(u.name)) out.push(`"${u.name}" is not a user name (lower case letters, digits, - and _).`);
    if (seen.has(u.name)) out.push(`The account ${u.name} is listed twice.`);
    seen.add(u.name);
    for (const k of u.keys) if (!validKey(k)) out.push(`${u.name}: "${k.slice(0, 24)}" is not an SSH public key line.`);
  }
  return out;
}

/* ---------- Firewall ---------- */

export type FirewallMode = "off" | "appliance" | "scoped";
export interface FirewallRule {
  name?: string;
  proto: string;
  ports?: string[];
  from?: string[];
}
export interface FirewallForm {
  mode: FirewallMode;
  management_from: string[];
  open: FirewallRule[];
}

export const RULE_PROTOS = ["tcp", "udp", "icmp", "esp", "ospf", "gre"];

/** validPort: 80, or a range 1000-2000. */
export function validPort(p: string): boolean {
  const m = /^(\d{1,5})(?:-(\d{1,5}))?$/.exec(p.trim());
  if (!m) return false;
  const a = Number(m[1]);
  const b = m[2] === undefined ? a : Number(m[2]);
  return a >= 1 && b <= 65535 && a <= b;
}

/** validateFirewall: a scoped mode with no management network would block the API and SSH for everyone. */
export function validateFirewall(f: FirewallForm): string[] {
  const out: string[] = [];
  if (f.mode === "scoped" && f.management_from.length === 0) {
    out.push("Scoped mode needs at least one management network: without one, the management API and SSH would answer nobody.");
  }
  for (const m of f.management_from) if (!isAddrOrCidr(m)) out.push(`"${m}" is not an address or network (like 192.0.2.0/24).`);
  f.open.forEach((r, i) => {
    const n = r.name || `Rule ${i + 1}`;
    if (!RULE_PROTOS.includes(r.proto)) out.push(`${n}: the protocol is one of ${RULE_PROTOS.join(", ")}.`);
    const ports = r.ports ?? [];
    if (r.proto === "tcp" || r.proto === "udp") {
      if (ports.length === 0) out.push(`${n}: a ${r.proto} rule needs at least one port.`);
      for (const p of ports) if (!validPort(p)) out.push(`${n}: "${p}" is not a port or range.`);
    } else if (ports.length > 0) out.push(`${n}: ${r.proto} has no ports.`);
    for (const a of r.from ?? []) if (!isAddrOrCidr(a)) out.push(`${n}: "${a}" is not an address or network.`);
  });
  return out;
}

/* ---------- Management NIC ---------- */

export interface MgmtForm {
  dhcp: boolean;
  addresses: string;
  gateway: string;
  mtu: string;
  dns: string;
  search: string;
}

/** validateManagement: the same rules the node applies, so a typo shows before Save. */
export function validateManagement(f: MgmtForm): Errors<keyof MgmtForm> {
  const e: Errors<keyof MgmtForm> = {};
  const addrs = splitList(f.addresses);
  if (!f.dhcp) {
    if (addrs.length === 0) e.addresses = "At least one address with its prefix length, like 192.0.2.10/24.";
    for (const a of addrs) if (cidr(a) === null && !(a.includes(":") && isAddrOrCidr(a))) e.addresses = `"${a}" is not an address with a prefix length.`;
    if (f.gateway.trim() && !isAddrOrCidr(f.gateway)) e.gateway = "Not an address.";
  }
  if (f.mtu.trim()) {
    const n = Number(f.mtu);
    if (!Number.isInteger(n) || n < 576 || n > 9216) e.mtu = "576 to 9216, or empty to keep it.";
  }
  for (const d of splitList(f.dns)) if (!isAddrOrCidr(d) || d.includes("/")) e.dns = `"${d}" is not a resolver address.`;
  return e;
}

/** addressChange: the new addresses (those the management NIC did not have), which the confirm must come on. */
export function addressesAdded(before: string[], after: string[]): string[] {
  const had = new Set(before.map((a) => a.replace(/\/\d+$/, "")));
  return after.map((a) => a.replace(/\/\d+$/, "")).filter((a) => !had.has(a));
}

/* ---------- Host name, time, swap, sysctl, power ---------- */

/** validHostLabel: one DNS label, as a host name. */
export function validHostLabel(s: string): boolean {
  return /^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$/.test(s.trim());
}

/** validDomain: a DNS domain, or empty. */
export function validDomain(s: string): boolean {
  const v = s.trim();
  return v === "" || (v.length <= 253 && v.split(".").every(validHostLabel));
}

export interface HostEntryForm {
  address: string;
  names: string;
}

/** validateHost checks the host name form. */
export function validateHost(h: { hostname: string; domain: string; hosts: HostEntryForm[] }): string[] {
  const out: string[] = [];
  if (!validHostLabel(h.hostname)) out.push("The host name is one DNS label: letters, digits and -, not starting or ending with -.");
  if (!validDomain(h.domain)) out.push("The domain is a DNS domain like example.net, or empty.");
  for (const e of h.hosts) {
    if (!isAddrOrCidr(e.address) || e.address.includes("/")) out.push(`"${e.address}" is not an address.`);
    else if (splitList(e.names).length === 0) out.push(`${e.address} needs at least one name.`);
  }
  return out;
}

/** validateSwap checks the swap form. */
export function validateSwap(s: { enabled: boolean; size_mb: number; swappiness: number | null }): string[] {
  const out: string[] = [];
  if (s.enabled && (!Number.isInteger(s.size_mb) || s.size_mb < 64)) out.push("The swap file is at least 64 MB.");
  if (s.swappiness !== null && (!Number.isInteger(s.swappiness) || s.swappiness < 0 || s.swappiness > 100)) out.push("Swappiness is 0 to 100.");
  return out;
}

/** validSysctlKey: a dotted kernel parameter name. */
export function validSysctlKey(k: string): boolean {
  return /^[a-z0-9_]+([./-][A-Za-z0-9_-]+)+$/.test(k.trim());
}

/** shutdownConfirmed: a shutdown is only offered once the host name is typed (the node can only be started again by its hypervisor). */
export function shutdownConfirmed(typed: string, hostname: string): boolean {
  return hostname !== "" && typed.trim() === hostname;
}

/** powerBody is the body of a reboot or shutdown. */
export function powerBody(switchFirst: boolean, force: boolean): { switch_first: boolean; force: boolean } {
  return { switch_first: switchFirst, force };
}

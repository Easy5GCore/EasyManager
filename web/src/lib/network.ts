// System > Network: the form's logic, kept out of the page so it is tested
// (lib/network.test.ts): the settings form and its checks (the same rules as
// the API's, so a mistake shows before Save), the cut-off warning and the
// countdown of the confirm dialog.

import type { Schemas } from "@/lib/api";

export type NetworkSettings = Schemas["Network"];
export type NetworkView = Schemas["NetworkView"];
export type NetworkMode = "l3" | "management-only";

/** The form's fields as text (an empty MTU means leave it). */
export interface NetworkForm {
  mode: NetworkMode;
  iface: string;
  address: string;
  gateway: string;
  mtu: string;
  service: string;
  networks: string;
  area: string;
  /** The OSPF MD5 key ("********" is a saved one; sending it back keeps it; empty turns authentication off). */
  authKey: string;
  /** The transit interface's OSPF timers in seconds and cost; empty is the default. */
  hello: string;
  dead: string;
  cost: string;
}

/** OSPF_KEY_MASK is what the API shows for a saved OSPF key. */
export const OSPF_KEY_MASK = "********";

export const emptyForm: NetworkForm = {
  mode: "management-only",
  iface: "",
  address: "",
  gateway: "",
  mtu: "",
  service: "",
  networks: "",
  area: "0.0.0.0",
  authKey: "",
  hello: "",
  dead: "",
  cost: "",
};

/** formFrom reads the saved settings into the form. */
export function formFrom(s: NetworkSettings | undefined): NetworkForm {
  if (!s) return { ...emptyForm };
  return {
    mode: s.mode === "l3" ? "l3" : "management-only",
    iface: s.transit?.interface ?? "",
    address: s.transit?.address ?? "",
    gateway: s.transit?.gateway ?? "",
    mtu: s.transit?.mtu ? String(s.transit.mtu) : "",
    service: s.service_address ?? "",
    networks: (s.service_networks ?? []).join("\n"),
    area: s.ospf?.area || "0.0.0.0",
    authKey: s.ospf?.auth_key ?? "",
    hello: s.ospf?.hello ? String(s.ospf.hello) : "",
    dead: s.ospf?.dead ? String(s.ospf.dead) : "",
    cost: s.ospf?.cost ? String(s.ospf.cost) : "",
  };
}

/** splitList splits a list typed one per line or separated by commas or spaces. */
export function splitList(s: string): string[] {
  return s.split(/[\s,]+/).filter(Boolean);
}

/** settingsFrom turns the form into the body of PUT /system/network. */
export function settingsFrom(f: NetworkForm): NetworkSettings {
  const mtu = Number.parseInt(f.mtu, 10);
  return {
    mode: f.mode,
    transit: { interface: f.iface.trim(), address: f.address.trim(), gateway: f.gateway.trim(), mtu: Number.isFinite(mtu) ? mtu : 0 },
    service_address: f.service.trim(),
    service_networks: splitList(f.networks),
    ospf: {
      area: f.area.trim() || "0.0.0.0",
      ...(f.authKey.trim() ? { auth_key: f.authKey.trim() } : {}),
      ...(Number.parseInt(f.hello, 10) > 0 ? { hello: Number.parseInt(f.hello, 10) } : {}),
      ...(Number.parseInt(f.dead, 10) > 0 ? { dead: Number.parseInt(f.dead, 10) } : {}),
      ...(Number.parseInt(f.cost, 10) > 0 ? { cost: Number.parseInt(f.cost, 10) } : {}),
    },
  };
}

/** sameSettings: the form says what the saved settings say (the Save button is off). */
export function sameSettings(f: NetworkForm, s: NetworkSettings | undefined): boolean {
  return JSON.stringify(settingsFrom(f)) === JSON.stringify(settingsFrom(formFrom(s)));
}

/* ---------- IPv4 ---------- */

/** ipv4 parses a dotted address into a number (null: not an address). */
export function ipv4(s: string): number | null {
  const m = /^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/.exec(s.trim());
  if (!m) return null;
  let n = 0;
  for (let i = 1; i <= 4; i++) {
    const o = Number(m[i]);
    if (o > 255) return null;
    n = n * 256 + o;
  }
  return n;
}

/** cidr parses a/b: the address, the prefix length and the network (null: not valid). */
export function cidr(s: string): { addr: number; bits: number; net: number; mask: number } | null {
  const [a, b, ...rest] = s.trim().split("/");
  if (rest.length || b === undefined || !/^\d{1,2}$/.test(b)) return null;
  const addr = ipv4(a);
  const bits = Number(b);
  if (addr === null || bits > 32) return null;
  const mask = bits === 0 ? 0 : (0xffffffff << (32 - bits)) >>> 0;
  return { addr, bits, mask, net: (addr & mask) >>> 0 };
}

function inside(net: { net: number; mask: number }, addr: number): boolean {
  return ((addr & net.mask) >>> 0) === net.net;
}

function overlap(a: { net: number; mask: number }, b: { net: number; mask: number }): boolean {
  return inside(a, b.net) || inside(b, a.net);
}

export type FormErrors = Partial<Record<keyof NetworkForm, string>>;

const AREA = /^\d+(\.\d+){0,3}$/;
const IFACE = /^[A-Za-z0-9_.-]{1,15}$/;

/**
 * checkForm checks the form like the API does (management: the host's
 * management prefixes, which the service address and networks must stay
 * outside). No errors for management-only.
 */
export function checkForm(f: NetworkForm, management: string[] = []): FormErrors {
  const e: FormErrors = {};
  if (f.mode !== "l3") return e;
  if (!IFACE.test(f.iface.trim())) e.iface = "Pick the transit interface.";
  const t = cidr(f.address);
  if (!t) e.address = "Use an IPv4 address with its prefix, like 198.51.100.2/24.";
  else if (t.bits < 8 || t.bits > 30) e.address = "The prefix length must be 8 to 30.";
  const gw = ipv4(f.gateway);
  if (gw === null) e.gateway = "Use an IPv4 address, like 198.51.100.1.";
  else if (t && !inside(t, gw)) e.gateway = "The gateway must be inside the transit network.";
  else if (t && gw === t.addr) e.gateway = "The gateway is the transit address itself.";
  if (f.mtu.trim() !== "") {
    const m = Number(f.mtu);
    if (!Number.isInteger(m) || m < 576 || m > 9216) e.mtu = "Use 576 to 9216, or leave it empty.";
  }
  if (!AREA.test(f.area.trim() || "0.0.0.0")) e.area = "Use an area number or a dotted area id, like 0.0.0.0.";
  if (f.authKey.trim() !== "" && f.authKey.trim() !== OSPF_KEY_MASK && !/^[A-Za-z0-9._-]{1,16}$/.test(f.authKey.trim())) e.authKey = "Use 1 to 16 letters, digits, dots, dashes or underscores.";
  const timer = (v: string) => (v.trim() === "" ? 0 : /^\d{1,5}$/.test(v.trim()) ? Number(v) : -1);
  const [hello, dead, cost] = [timer(f.hello), timer(f.dead), timer(f.cost)];
  if (hello < 0 || hello > 65535) e.hello = "Use 1 to 65535 seconds, or leave it empty for 10.";
  if (dead < 0 || dead > 65535 || (dead === 1)) e.dead = "Use 2 to 65535 seconds, or leave it empty for 40.";
  else if (hello > 0 && dead > 0 && dead <= hello) e.dead = "The dead interval must be larger than hello.";
  if (cost < 0 || cost > 65535) e.cost = "Use 1 to 65535, or leave it empty for the default.";
  const mg = management.map(cidr).filter((x): x is NonNullable<ReturnType<typeof cidr>> => !!x);
  const sv = cidr(f.service.includes("/") ? f.service : f.service.trim() + "/32");
  if (!sv || sv.bits !== 32) e.service = "Use an IPv4 address, like 203.0.113.30 (a /32).";
  else if (t && inside(t, sv.addr)) e.service = "The service address must be outside the transit network.";
  else if (mg.some((m) => inside(m, sv.addr))) e.service = "The service address must be outside the management network.";
  const nets = splitList(f.networks);
  if (nets.length === 0) e.networks = "List at least one network to import /32s from.";
  for (const n of nets) {
    const c = cidr(n);
    if (!c) {
      e.networks = `${n} is not an IPv4 network in CIDR form.`;
      break;
    }
    if (c.bits < 8 || c.bits > 30) {
      e.networks = `${n}: the prefix length must be 8 to 30 (never a default route).`;
      break;
    }
    if (t && overlap(c, t)) {
      e.networks = `${n} overlaps the transit network.`;
      break;
    }
    if (mg.some((m) => overlap(c, m))) {
      e.networks = `${n} overlaps the management network.`;
      break;
    }
  }
  return e;
}

/* ---------- Live state ---------- */

export type Tone = "ok" | "warn" | "err" | "neutral";

/** neighborTone: Full is good, anything else short of Full is a warning. */
export function neighborTone(state: string): Tone {
  return state === "Full" ? "ok" : state === "Down" ? "err" : "warn";
}

/** adjacency summarises the neighbours: how many are Full. */
export function adjacency(ns: { state: string }[]): { text: string; tone: Tone } {
  if (ns.length === 0) return { text: "No Neighbours", tone: "err" };
  const full = ns.filter((n) => n.state === "Full").length;
  return { text: `${full} of ${ns.length} Full`, tone: full === ns.length ? "ok" : full > 0 ? "warn" : "err" };
}

/* ---------- Cut-off warning ---------- */

/**
 * cutOffRisk words why an apply could cut the browser off, or "" when it
 * cannot. host is the address in the browser's location. The network changes
 * the transit interface, its address, the gateway and the service /32; a
 * browser that reaches EasyManager through one of them (or through the
 * transit at all) loses the page while the files change and the OSPF
 * adjacency re-forms.
 */
export function cutOffRisk(applied: NetworkSettings | undefined, next: NetworkSettings, host: string): string {
  const addrs = [applied?.transit?.address, applied?.service_address, next.transit?.address, next.service_address]
    .filter((x): x is string => !!x)
    .map((x) => x.split("/")[0]);
  if (host && addrs.includes(host)) {
    return `You are connected through ${host}, an address this change touches. The page will stop answering while it applies; reconnect on the management address. If you cannot confirm, the previous network is restored on its own.`;
  }
  const a = applied?.mode === "l3";
  const n = next.mode === "l3";
  if (a !== n || (a && n && (applied?.transit?.interface !== next.transit?.interface || applied?.transit?.address !== next.transit?.address || applied?.transit?.gateway !== next.transit?.gateway))) {
    return "This restarts FRR and re-reads the network files: the OSPF adjacency drops for a few seconds. The management address is not touched, but if you reach this page through the transit it can stop answering. If you cannot confirm, the previous network is restored on its own.";
  }
  return "";
}

/* ---------- Countdown ---------- */

/**
 * secondsLeft is the confirm window's remaining seconds: what the server said
 * at the fetch, less the time since (the browser's clock is never compared with
 * the server's).
 */
export function secondsLeft(atFetch: number, fetchedAtMs: number, nowMs: number): number {
  return Math.max(0, Math.ceil(atFetch - (nowMs - fetchedAtMs) / 1000));
}

/** countdownWords is the dialog's line: "Reverting in 1:05". */
export function countdownWords(s: number): string {
  if (s <= 0) return "Reverting now";
  const m = Math.floor(s / 60);
  return `Reverting in ${m}:${String(s % 60).padStart(2, "0")}`;
}

/** applyOutcome words the helper's last result for the page. */
export function resultWords(r: Schemas["Result"] | undefined | null): { text: string; tone: Tone } {
  if (!r) return { text: "Nothing Applied Yet", tone: "neutral" };
  switch (r.status) {
    case "pending_confirm":
      return { text: "Waiting for Confirm", tone: "warn" };
    case "applied":
    case "confirmed":
      return { text: r.status === "applied" ? "Applied" : "Confirmed", tone: "ok" };
    case "reverted":
      return { text: "Reverted", tone: "warn" };
    default:
      return { text: "Failed", tone: "err" };
  }
}

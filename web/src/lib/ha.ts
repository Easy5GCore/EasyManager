// System > High Availability: the logic of the page, kept out of the component
// so it is tested (lib/ha.test.ts): the Add Second Node form and its checks
// (the same rules as the API's, so a mistake shows before the pairing starts),
// the roles in words and colours, and the progress of a pairing.

import type { Schemas } from "@/lib/api";

export type HAStatus = Schemas["HAStatusView"];
export type HADefaults = Schemas["HADefaults"];
export type HANode = Schemas["HANodeView"];
export type HAProgress = Schemas["Progress"];
export type PairBody = Schemas["PairRequest"];

type Tone = "neutral" | "ok" | "warn" | "err" | "info";

/** roleTone colours a role: active green, standby blue, in transition amber, fault red. */
export function roleTone(role: string): Tone {
  switch (role) {
    case "active":
      return "ok";
    case "standby":
      return "info";
    case "promoting":
    case "demoting":
    case "unknown":
      return "warn";
    case "fault":
      return "err";
    default:
      return "neutral";
  }
}

/** roleWords names a role for a badge. */
export function roleWords(role: string): string {
  switch (role) {
    case "single":
      return "Single Node";
    case "active":
      return "Active";
    case "standby":
      return "Standby";
    case "promoting":
      return "Taking Over";
    case "demoting":
      return "Handing Over";
    case "fault":
      return "Fault";
    default:
      return "Not Heard";
  }
}

/** The Add Second Node form's fields, as text. */
export interface PairForm {
  peerAddress: string;
  code: string;
  ownLoopback: string;
  peerTransit: string;
  peerLoopback: string;
  upstream: string;
  ownTransit: string;
  ownManagement: string;
  ownLink: string;
  peerLink: string;
  peerPort: string;
}

export const emptyPairForm: PairForm = {
  peerAddress: "",
  code: "",
  ownLoopback: "",
  peerTransit: "",
  peerLoopback: "",
  upstream: "",
  ownTransit: "",
  ownManagement: "",
  ownLink: "",
  peerLink: "",
  peerPort: "",
};

/** pairFormFrom fills the form with the node's own suggestions. */
export function pairFormFrom(d: HADefaults | undefined): PairForm {
  if (!d) return { ...emptyPairForm };
  return {
    ...emptyPairForm,
    ownTransit: d.transit ?? "",
    ownManagement: d.management ?? "",
    ownLink: d.link,
    peerLink: d.peer_link,
    upstream: d.upstream ?? "",
  };
}

/** ipv4 reports whether s is a dotted IPv4 address. */
export function ipv4(s: string): boolean {
  const m = /^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/.exec(s.trim());
  return !!m && m.slice(1).every((o) => Number(o) <= 255 && String(Number(o)) === o);
}

function toInt(s: string): number {
  return s
    .trim()
    .split(".")
    .reduce((a, o) => a * 256 + Number(o), 0);
}

/** normalizeCode strips the dashes and spaces and upper-cases a join code. */
export function normalizeCode(s: string): string {
  return s.replace(/[\s-]/g, "").toUpperCase();
}

/** The form's complaints by field (empty: it can be checked and started). */
export type PairErrors = Partial<Record<keyof PairForm, string>>;

/**
 * checkPairForm applies the API's rules: every address is IPv4, the new node
 * is on this node's transit network (same /prefix), the loopbacks differ from
 * each other, from the service /32 and from the transit addresses, the two
 * pair-link addresses differ, and the code has its 20 characters.
 */
export function checkPairForm(f: PairForm, d: HADefaults | undefined): PairErrors {
  const e: PairErrors = {};
  const need = (k: keyof PairForm, what: string) => {
    if (!f[k].trim()) e[k] = `Enter ${what}.`;
    else if (!ipv4(f[k])) e[k] = "Enter an IPv4 address like 192.0.2.10.";
  };
  need("peerAddress", "the new node's management address");
  need("ownLoopback", "this node's loopback");
  need("peerLoopback", "the new node's loopback");
  need("peerTransit", "the new node's transit address");
  need("upstream", "the upstream router's ID");
  need("ownTransit", "this node's transit address");
  need("ownManagement", "this node's management address");
  need("ownLink", "this node's pair-link address");
  need("peerLink", "the new node's pair-link address");
  if (normalizeCode(f.code).length !== 20) e.code = "The join code has 20 letters and digits, shown on the new node.";
  else if (!/^[A-Z2-7]+$/.test(normalizeCode(f.code))) e.code = "The join code uses the letters A to Z and the digits 2 to 7.";
  if (f.peerPort.trim() && !/^\d{1,5}$/.test(f.peerPort.trim())) e.peerPort = "Enter a port number.";
  const svc = d?.service ?? "";
  if (!e.ownLoopback && f.ownLoopback.trim() === svc) e.ownLoopback = "That is the service /32, which floats. Use a different address for this node.";
  if (!e.peerLoopback && f.peerLoopback.trim() === svc) e.peerLoopback = "That is the service /32, which floats. Use a different address for the new node.";
  if (!e.peerLoopback && !e.ownLoopback && f.peerLoopback.trim() === f.ownLoopback.trim()) e.peerLoopback = "The two nodes need different loopbacks.";
  if (!e.peerTransit && !e.ownTransit && f.peerTransit.trim() === f.ownTransit.trim()) e.peerTransit = "The two nodes need different transit addresses.";
  if (!e.peerLink && !e.ownLink && f.peerLink.trim() === f.ownLink.trim()) e.peerLink = "The two nodes need different pair-link addresses.";
  if (!e.peerAddress && !e.ownManagement && f.peerAddress.trim() === f.ownManagement.trim()) e.peerAddress = "That is this node's own management address.";
  if (!e.upstream && !e.peerTransit && !e.ownTransit && [f.peerTransit, f.ownTransit].includes(f.upstream.trim()))
    e.upstream = "The upstream router is another router, not one of the two nodes.";
  // The new node's transit address must be inside this node's transit network.
  const tp = d?.transit_network ?? "";
  if (tp && !e.peerTransit) {
    const [net, bits] = tp.split("/");
    const mask = bits ? (0xffffffff << (32 - Number(bits))) >>> 0 : 0xffffffff;
    if ((toInt(net) & mask) >>> 0 !== (toInt(f.peerTransit) & mask) >>> 0) e.peerTransit = `The new node sits on the same transit network (${tp}).`;
  }
  return e;
}

/** pairBody turns the form into the body of POST /ha/pair (empty fields are left to the API's defaults). */
export function pairBody(f: PairForm): PairBody {
  const port = Number.parseInt(f.peerPort, 10);
  const opt = (s: string) => (s.trim() ? s.trim() : undefined);
  return {
    peer_address: f.peerAddress.trim(),
    code: normalizeCode(f.code),
    own_loopback: f.ownLoopback.trim(),
    peer_transit: f.peerTransit.trim(),
    peer_loopback: f.peerLoopback.trim(),
    upstream_rid: f.upstream.trim(),
    own_transit: opt(f.ownTransit),
    own_management: opt(f.ownManagement),
    own_link: opt(f.ownLink),
    peer_link: opt(f.peerLink),
    peer_port: Number.isFinite(port) && port > 0 ? port : undefined,
  };
}

/** progressWords sums up a pairing, join or leave: "Step 4 of 9: Database for the pair". */
export function progressWords(p: HAProgress | undefined): { text: string; tone: Tone; done: number; total: number } {
  if (!p) return { text: "Nothing has run yet", tone: "neutral", done: 0, total: 0 };
  const steps = p.steps ?? [];
  const done = steps.filter((s) => s.state === "done").length;
  const total = steps.length;
  if (p.state === "failed") {
    const f = steps.find((s) => s.state === "failed");
    return { text: f ? `Failed at Step ${steps.indexOf(f) + 1} of ${total}: ${f.name}` : "Failed", tone: "err", done, total };
  }
  if (p.state === "done") return { text: `Finished: ${total} of ${total} Steps`, tone: "ok", done, total };
  const cur = steps.find((s) => s.state === "running");
  return { text: cur ? `Step ${steps.indexOf(cur) + 1} of ${total}: ${cur.name}` : "Starting", tone: "info", done, total };
}

/** kindWords names a progress' kind. */
export function kindWords(kind: string): string {
  return kind === "pair" ? "Adding the Second Node" : kind === "join" ? "Joining the Pair" : kind === "leave" ? "Leaving the Pair" : kind;
}

/**
 * switchover says whether "Make Active" is offered for the other node, and why
 * not: the controller refuses a switchover to a standby that is not seeded,
 * not caught up, not attached or in maintenance mode, and the page says so
 * before the click.
 */
export function switchover(s: HAStatus): { allowed: boolean; why: string } {
  if (!s.paired) return { allowed: false, why: "This node is not part of a pair." };
  if (s.role !== "active") return { allowed: false, why: "Only the active node hands over: open the active node." };
  if (s.maintenance) return { allowed: false, why: "The pair is in maintenance mode: turn it off first." };
  if (s.peer_lost) return { allowed: false, why: "The other node is not heard." };
  const peer = s.nodes.find((n) => !n.self);
  if (peer && peer.role !== "standby") return { allowed: false, why: `The other node is ${peer.role === "unknown" ? "not heard" : peer.role}.` };
  return { allowed: true, why: "" };
}

/** joinCodeWords words the state of this node's own join code. */
export function joinCodeWords(c: HAStatus["join_code"], now: number): { text: string; tone: Tone } {
  if (!c.active) return { text: "No Join Code", tone: "neutral" };
  const left = Math.max(0, Math.round((Date.parse(c.expires ?? "") - now) / 1000));
  if (left <= 0) return { text: "Join Code Expired", tone: "err" };
  const m = Math.floor(left / 60);
  return { text: `Join Code Valid for ${m} min ${String(left % 60).padStart(2, "0")} s`, tone: "ok" };
}

/** nodeLabel is "Node A (manager-a)". */
export function nodeLabel(n: HANode): string {
  return `Node ${n.id.toUpperCase()}${n.hostname ? ` (${n.hostname})` : ""}`;
}

/** The standby page's words for a node that is not the active one. */
export function standbyWords(role: { role: string; peer_management?: string }): string {
  const peer = role.peer_management ? ` at ${role.peer_management}` : "";
  return role.role === "standby"
    ? `This node is the standby of the pair. Sign in on the active node${peer}: it serves EasyManager. This node takes over by itself if the active node stops.`
    : `This node is ${roleWords(role.role).toLowerCase()}. The active node${peer} serves EasyManager.`;
}

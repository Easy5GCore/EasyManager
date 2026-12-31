// Add Product: Wi-Fi Gateway. The form model, the site keys with their labels and hints, the validation and the
// request body of POST /cluster/pairs/agw/setup. Pure (tested in agwsetup.test.ts). Addresses in hints are
// documentation addresses only.

export type SiteKey = {
  key: string;
  label: string;
  hint: string;
  /** Required before the setup runs (AgwProfile MustHave in internal/fleet/agwjobs.go). */
  must?: boolean;
  /** password: a secret input. choice: a select. */
  kind?: "text" | "password" | "choice";
  choices?: { value: string; label: string }[];
  placeholder?: string;
};

/** AGW_MUST_HAVE mirrors AgwProfile.MustHave. */
export const AGW_MUST_HAVE = ["NODE_NAME", "MGMT_IP", "TRANSIT_IF", "TRANSIT_IP", "TRANSIT_GW", "TWAG_IP", "AAA_IP", "PGW_GTPC_IP", "MCC", "MNC"];

/** AGW_NODE_ONLY mirrors agwNodeOnlyKeys: refused in the common settings. */
export const AGW_NODE_ONLY = ["NODE_NAME", "MGMT_IP", "TRANSIT_IP", "NODE_LOOPBACK", "NODE_ID", "PEER_NODE_NAME", "PEER_MGMT_IP", "PEER_TRANSIT_IP", "PEER_LOOPBACK"];

/** AGW_COMMON_KEYS are the site keys both nodes share (the site file is the same on a pair). */
export const AGW_COMMON_KEYS: SiteKey[] = [
  { key: "TWAG_IP", label: "Gateway Service Address (TWAG_IP)", must: true, placeholder: "203.0.113.50", hint: "The floating RADIUS address the access points send to (UDP 1812 and 1813) and the source of the CoA and Disconnect to them. On a pair the active node holds it." },
  { key: "AAA_IP", label: "AAA Address (AAA_IP)", must: true, placeholder: "203.0.113.11", hint: "The Diameter address of the AAA over STa (TCP 3868 unless the port says otherwise): the ePDG pair's AAA." },
  { key: "AAA_PORT", label: "AAA Port (AAA_PORT)", placeholder: "3868", hint: "Optional. The AAA's Diameter port. Empty: 3868." },
  { key: "PGW_GTPC_IP", label: "Core S2a GTP-C Address (PGW_GTPC_IP)", must: true, placeholder: "198.51.100.37", hint: "The packet core's SMF/PGW-C address for S2a GTP-C." },
  { key: "PGW_GTPU_IP", label: "Core S2a GTP-U Address (PGW_GTPU_IP)", placeholder: "198.51.100.37", hint: "Optional. The core's GTP-U address on S2a. Empty: the same as the GTP-C address." },
  { key: "MCC", label: "Mobile Country Code (MCC)", must: true, placeholder: "001", hint: "The home PLMN's country code, 3 digits. Keep the leading zeros." },
  { key: "MNC", label: "Mobile Network Code (MNC)", must: true, placeholder: "01", hint: "The home PLMN's network code, 2 or 3 digits. The length is explicit: 01 is two digits. Keep the leading zero." },
  { key: "DEFAULT_APN", label: "Default APN (DEFAULT_APN)", placeholder: "wifi", hint: "Optional. The APN a Wi-Fi session gets when no SSID policy names one. Empty: the daemon's default." },
  {
    key: "ACCESS_MODE", label: "Access Mode (ACCESS_MODE)", kind: "choice",
    choices: [{ value: "auth_only", label: "Authentication Only" }, { value: "tunnel", label: "Tunnel" }, { value: "vlan", label: "VLAN" }],
    hint: "How the Wi-Fi reaches the gateway. Authentication Only is the default; the mode of an SSID or an AP group wins over this default.",
  },
  { key: "RADIUS_SECRET", label: "RADIUS Shared Secret (RADIUS_SECRET)", kind: "password", hint: "The shared secret for access points without a secret of their own, 8 to 128 characters. Stored on the nodes; EasyManager does not keep it." },
  { key: "AP_SUBNETS", label: "Access Point Networks (AP_SUBNETS)", placeholder: "192.0.2.0/24", hint: "The networks the access points (and, for RadSec, their controllers) send from, space separated. Only these may reach RADIUS." },
  {
    key: "S2A_SOURCE", label: "S2a Source (S2A_SOURCE)", kind: "choice",
    choices: [{ value: "", label: "Default (Node)" }, { value: "node", label: "Node" }, { value: "service", label: "Service" }],
    hint: "Node (default): S2a GTP-C and GTP-U leave from each node's loopback, so each node is its own GTP peer of the SMF (the core must accept the node addresses). Service: they leave from the service address.",
  },
  {
    key: "STA_IDENTITY", label: "STa Identity (STA_IDENTITY)", kind: "choice",
    choices: [{ value: "", label: "Default (Node)" }, { value: "node", label: "Node" }, { value: "shared", label: "Shared" }],
    hint: "Node (default): each node has its own Diameter Origin-Host and is its own peer of the AAA. Shared: one Origin-Host for the pair.",
  },
  { key: "WIFI_POOL", label: "Wi-Fi UE Pool (WIFI_POOL)", placeholder: "10.10.60.0/24", hint: "Optional, tunnel and VLAN modes. The pool the core assigns phone addresses from (CIDR). Never imported from OSPF here." },
  { key: "ACCESS_GATEWAY_IP", label: "Virtual Gateway Address (ACCESS_GATEWAY_IP)", placeholder: "10.10.60.1", hint: "Optional, tunnel and VLAN modes. The gateway address the phones get from DHCP; it must be inside the pool." },
  { key: "ACCESS_NETMASK", label: "Access Netmask (ACCESS_NETMASK)", placeholder: "255.255.255.0", hint: "Optional, tunnel and VLAN modes. The netmask the phones get from DHCP. Required when the site has an access side." },
  { key: "ACCESS_VLAN", label: "Access VLAN (ACCESS_VLAN)", placeholder: "60", hint: "Optional, VLAN mode only. The VLAN id on the access interface. Empty: untagged. Leave empty in tunnel mode." },
  { key: "TUNNEL_ALLOWED_SOURCES", label: "Tunnel Allowed Sources (TUNNEL_ALLOWED_SOURCES)", placeholder: "192.0.2.0/24", hint: "Tunnel mode only, required there. The outer source networks a GRE tunnel may be learned from, space separated. GRE has no authentication: keep it tight." },
  { key: "OSPF_AREA", label: "OSPF Area (OSPF_AREA)", placeholder: "0.0.0.0", hint: "Optional. The OSPF area of the transit interface. Empty: 0.0.0.0." },
  { key: "OSPF_IMPORT_NETS", label: "OSPF Import Networks (OSPF_IMPORT_NETS)", placeholder: "203.0.113.0/24 198.51.100.0/24", hint: "Optional. The networks whose /32s OSPF may install on the nodes (the service addresses of the core, the AAA and this gateway), space separated." },
];

/** AGW_NODE_KEYS are the keys that differ per node. */
export const AGW_NODE_KEYS: SiteKey[] = [
  { key: "NODE_NAME", label: "Node Name (NODE_NAME)", must: true, placeholder: "EASYAGW-00101", hint: "The host name. It carries the PLMN: the first node is EASYAGW-00101 and the second is the same name with -B, EASYAGW-00101-B." },
  { key: "MGMT_IP", label: "Management Address (MGMT_IP)", must: true, placeholder: "192.0.2.101", hint: "The address the node's management API listens on (HTTPS 8443): the management NIC's address. EasyManager reaches the node here." },
  { key: "TRANSIT_IF", label: "Transit Interface (TRANSIT_IF)", must: true, placeholder: "ens19", hint: "The second NIC, towards the routed network. The management NIC stays with the host's own network settings." },
  { key: "TRANSIT_IP", label: "Transit Address (TRANSIT_IP)", must: true, placeholder: "192.0.2.21", hint: "This node's address on the transit interface." },
  { key: "TRANSIT_GW", label: "Transit Gateway (TRANSIT_GW)", must: true, placeholder: "192.0.2.1", hint: "The next hop on the transit network, the upstream router." },
  { key: "NODE_LOOPBACK", label: "Node Loopback (NODE_LOOPBACK)", placeholder: "203.0.113.52", hint: "This node's own /32, announced into OSPF: the source of S2a and the Diameter identity of the node. Required unless S2a Source is Service and STa Identity is Shared." },
  { key: "ACCESS_IF", label: "Access Interface (ACCESS_IF)", placeholder: "ens20", hint: "Optional. Tunnel mode: the bridge's name (default br-agw). VLAN mode: the NIC. Leave empty in Authentication Only mode." },
];

export type NodeLetter = "a" | "b";
export type NodeForm = { settings: Record<string, string> };
export type PairNodeForm = { loopback: string; link_ip: string; upstream_rid: string; wg_port: string };

export type AgwForm = {
  two: boolean;
  common: Record<string, string>;
  nodes: { a: Record<string, string>; b: Record<string, string> };
  ref: string;
  commit: string;
  pair: { a: PairNodeForm; b: PairNodeForm };
  core: boolean;
  acknowledge: boolean;
};

export const emptyPairNode = (): PairNodeForm => ({ loopback: "", link_ip: "", upstream_rid: "", wg_port: "51820" });

export function emptyForm(coreOwned = false): AgwForm {
  return {
    two: false,
    common: { ACCESS_MODE: "auth_only" },
    nodes: { a: {}, b: {} },
    ref: "",
    commit: "",
    pair: { a: emptyPairNode(), b: emptyPairNode() },
    core: coreOwned,
    acknowledge: false,
  };
}

export const ipv4 = (s: string): boolean => /^(25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)(\.(25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)){3}$/.test(s.trim());
export const FULL_COMMIT = /^[0-9a-f]{40}$/;

/** AGW_OWNER_PREFIX is the start of a gateway node's owner code. */
export const AGW_OWNER_PREFIX = "eagw-owner1:";

/** agwCodeProblem checks a pasted owner code's prefix ("" when it fits or is empty). */
export function agwCodeProblem(code: string): string {
  const c = code.replace(/\s+/g, "");
  if (c === "") return "";
  return c.startsWith(AGW_OWNER_PREFIX) ? "" : `A Wi-Fi gateway owner code starts with ${AGW_OWNER_PREFIX}`;
}

const trimmed = (m: Record<string, string>): Record<string, string> => {
  const o: Record<string, string> = {};
  for (const [k, v] of Object.entries(m)) if (v.trim() !== "") o[k] = v.trim();
  return o;
};

/** letters are the nodes in the form. */
export const letters = (f: AgwForm): NodeLetter[] => (f.two ? ["a", "b"] : ["a"]);

/** nodeKeys is a node's keys: the per-node ones plus the common ones; the must-have keys are checked on that merge. */
function merged(f: AgwForm, l: NodeLetter): Record<string, string> {
  return { ...trimmed(f.common), ...trimmed(f.nodes[l]) };
}

/** validateAgw lists what is wrong before the setup runs (empty: ready). Mirrors checkAgwSetup and AgwProfile. */
export function validateAgw(f: AgwForm): string[] {
  const out: string[] = [];
  for (const k of Object.keys(f.common)) if (AGW_NODE_ONLY.includes(k) && f.common[k].trim() !== "") out.push(`${k} is set per node, not for every node`);
  for (const l of letters(f)) {
    const m = merged(f, l);
    for (const k of AGW_MUST_HAVE) if (!m[k]) out.push(`Node ${l.toUpperCase()}: ${k} is required`);
    for (const k of ["MGMT_IP", "TRANSIT_IP", "TRANSIT_GW", "NODE_LOOPBACK"]) if (m[k] && !ipv4(m[k])) out.push(`Node ${l.toUpperCase()}: ${k} is an IPv4 address`);
    for (const k of ["TWAG_IP", "AAA_IP", "PGW_GTPC_IP", "PGW_GTPU_IP"]) if (m[k] && !ipv4(m[k])) out.push(`${k} is an IPv4 address`);
    if (m.MCC && !/^\d{3}$/.test(m.MCC)) out.push("MCC is 3 digits");
    if (m.MNC && !/^\d{2,3}$/.test(m.MNC)) out.push("MNC is 2 or 3 digits");
    if (m.RADIUS_SECRET && (m.RADIUS_SECRET.length < 8 || m.RADIUS_SECRET.length > 128)) out.push("RADIUS_SECRET is 8 to 128 characters");
    if (!m.NODE_LOOPBACK && !(m.S2A_SOURCE === "service" && m.STA_IDENTITY === "shared")) out.push(`Node ${l.toUpperCase()}: NODE_LOOPBACK is required unless S2A_SOURCE is service and STA_IDENTITY is shared`);
    if (m.ACCESS_MODE === "tunnel" && !m.TUNNEL_ALLOWED_SOURCES) out.push("TUNNEL_ALLOWED_SOURCES is required in tunnel mode");
  }
  if (f.two) {
    for (const k of ["NODE_NAME", "MGMT_IP"]) {
      const a = f.nodes.a[k]?.trim();
      if (a && a === f.nodes.b[k]?.trim()) out.push(`Both nodes have the same ${k} (${a}): they must differ`);
    }
  }
  if (f.commit.trim() !== "" && !FULL_COMMIT.test(f.commit.trim())) out.push("The expected commit is the full 40 hex characters (lower case)");
  if (f.two) {
    for (const l of ["a", "b"] as const) {
      const p = f.pair[l];
      for (const [k, v] of [["Loopback", p.loopback], ["Pair Link Address", p.link_ip], ["Upstream Router ID", p.upstream_rid]] as const)
        if (!ipv4(v)) out.push(`Pair, Node ${l.toUpperCase()}: ${k} is an IPv4 address`);
      const w = p.wg_port.trim();
      if (w !== "" && !(/^\d+$/.test(w) && Number(w) <= 65535)) out.push(`Pair, Node ${l.toUpperCase()}: the WireGuard port is 0 to 65535`);
    }
    const { a, b } = f.pair;
    if (a.loopback && a.loopback === b.loopback) out.push("The two nodes need different loopbacks");
    if (a.link_ip && a.link_ip === b.link_ip) out.push("The two nodes need different pair link addresses");
    const all = [a.loopback, a.link_ip, b.loopback, b.link_ip].filter(Boolean);
    if (new Set(all).size !== all.length && a.loopback !== b.loopback && a.link_ip !== b.link_ip) out.push("A loopback and a pair link address must be different addresses");
  }
  if (f.core && !f.acknowledge) out.push("Acknowledge the core's risks, or leave the core step off");
  return out;
}

export type AgwSetupPayload = {
  common: Record<string, string>;
  nodes: { node: NodeLetter; settings: Record<string, string> }[];
  ref?: string;
  commit?: string;
  pair?: { a: { loopback: string; link_ip: string; upstream_rid: string; wg_port?: number }; b: { loopback: string; link_ip: string; upstream_rid: string; wg_port?: number } };
  core: boolean;
  acknowledge_core_risks?: boolean;
};

/** buildAgwSetup is the POST /cluster/pairs/agw/setup body: node-only keys never in common, empty values left out. */
export function buildAgwSetup(f: AgwForm): AgwSetupPayload {
  const common = trimmed(f.common);
  for (const k of AGW_NODE_ONLY) delete common[k];
  const pn = (p: PairNodeForm) => ({ loopback: p.loopback.trim(), link_ip: p.link_ip.trim(), upstream_rid: p.upstream_rid.trim(), ...(p.wg_port.trim() !== "" ? { wg_port: Number(p.wg_port) } : {}) });
  const body: AgwSetupPayload = {
    common,
    nodes: letters(f).map((l) => ({ node: l, settings: trimmed(f.nodes[l]) })),
    core: f.core,
  };
  if (f.ref.trim()) body.ref = f.ref.trim();
  if (f.commit.trim()) body.commit = f.commit.trim();
  if (f.two) body.pair = { a: pn(f.pair.a), b: pn(f.pair.b) };
  if (f.core && f.acknowledge) body.acknowledge_core_risks = true;
  return body;
}

/** claimState is what the wizard shows for a node: Owned, Not Claimed, or Error. */
export function claimState(owned: boolean | undefined, error: string | undefined): { text: string; tone: "ok" | "err" | "neutral" } {
  if (error) return { text: "Error", tone: "err" };
  return owned ? { text: "Owned", tone: "ok" } : { text: "Not Claimed", tone: "neutral" };
}

/** installCommand is the line the operator runs on a node installed with a preseed (the answers file holds the preseed). */
export function installCommand(answersPath = "/root/agw-preseed.json"): string {
  return `./deploy/install.sh --owner-preseed ${answersPath}`;
}

/** ownerCodeCommand is the command that prints a node's owner code (as root on the node, or through the hypervisor's guest agent). */
export const OWNER_CODE_COMMAND = "easyagw-api owner-code -json";

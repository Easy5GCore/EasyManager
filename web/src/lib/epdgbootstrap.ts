// The ePDG High Availability page's pair actions: the form of the pair bootstrap (what it needs besides the nodes' own
// settings) and the order of a pair rekey. Pure (tested in epdgbootstrap.test.ts).

export interface BootstrapNodeForm {
  loopback: string;
  link_ip: string;
  upstream_rid: string;
  wg_port: string;
}

export interface BootstrapForm {
  a: BootstrapNodeForm;
  b: BootstrapNodeForm;
  no_core: boolean;
}

export const emptyBootstrapForm = (): BootstrapForm => ({
  a: { loopback: "", link_ip: "", upstream_rid: "", wg_port: "" },
  b: { loopback: "", link_ip: "", upstream_rid: "", wg_port: "" },
  no_core: false,
});

const v4 = /^(25[0-5]|2[0-4]\d|1?\d?\d)(\.(25[0-5]|2[0-4]\d|1?\d?\d)){3}$/;

/** bootstrapProblem says what is wrong with the form, or "" when it can be sent. */
export function bootstrapProblem(f: BootstrapForm): string {
  for (const [l, n] of [["A", f.a], ["B", f.b]] as const) {
    for (const [label, val] of [["Loopback", n.loopback], ["Pair Link Address", n.link_ip], ["Upstream Router ID", n.upstream_rid]] as const) {
      if (!v4.test(val.trim())) return `Node ${l}: ${label} is an IPv4 address.`;
    }
    if (n.wg_port.trim() !== "" && !(/^\d+$/.test(n.wg_port.trim()) && Number(n.wg_port) <= 65535)) return `Node ${l}: WireGuard Port is a port number.`;
  }
  if (f.a.loopback.trim() === f.b.loopback.trim() || f.a.link_ip.trim() === f.b.link_ip.trim()) return "The two nodes need different loopbacks and different pair link addresses.";
  const all = [f.a.loopback, f.a.link_ip, f.b.loopback, f.b.link_ip].map((x) => x.trim());
  if (new Set(all).size !== 4) return "A loopback and a pair link address must be different addresses.";
  return "";
}

/** bootstrapBody is the POST body of /cluster/pairs/epdg/bootstrap. */
export function bootstrapBody(f: BootstrapForm) {
  const n = (x: BootstrapNodeForm) => ({ loopback: x.loopback.trim(), link_ip: x.link_ip.trim(), upstream_rid: x.upstream_rid.trim(), ...(x.wg_port.trim() ? { wg_port: Number(x.wg_port) } : {}) });
  return { a: n(f.a), b: n(f.b), no_core: f.no_core, confirm: true };
}

export interface RekeyStep {
  node: "active" | "standby";
  call: string;
}

/**
 * rekeySteps is the order of a pair rekey (kit: pair.sh keys --rotate, then init --force and a restart on both nodes,
 * the standby first so the active node never loses its peer to a half-changed pair): the active node makes the new key
 * for the standby's one-use recipient, the standby takes it, then each node takes it and restarts.
 */
export const rekeySteps: RekeyStep[] = [
  { node: "standby", call: "recipient" },
  { node: "active", call: "keys-rotate" },
  { node: "standby", call: "key-rotate" },
  { node: "standby", call: "rekey" },
  { node: "active", call: "rekey" },
];

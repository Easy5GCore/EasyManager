// The System page's History: its changes as the audit log records them (the
// GUI's certificate). These settings have no versioned store, so the history
// reads the audit log and has no rollback.

/** A History filter: its label and the audit actions (prefixes) it covers. */
export interface AuditGroup {
  key: string;
  label: string;
  actions: string[];
}

export const systemHistoryGroups: AuditGroup[] = [
  { key: "network", label: "Network", actions: ["network."] },
  { key: "ha", label: "High Availability", actions: ["ha."] },
  { key: "tls", label: "Certificate", actions: ["tls."] },
  { key: "os", label: "OS Settings", actions: ["system."] },
];

/** The audit record fields the history reads. */
export interface AuditEntry {
  action: string;
  target_id?: string;
  details?: unknown;
}

type Obj = Record<string, unknown>;
const obj = (v: unknown): Obj => (v && typeof v === "object" && !Array.isArray(v) ? (v as Obj) : {});
const str = (v: unknown): string => (typeof v === "string" ? v : typeof v === "number" ? String(v) : "");
const list = (v: unknown): string[] => (Array.isArray(v) ? v.map(str).filter(Boolean) : []);

/** describeSystemChange words an audit record: what was done, and to what. */
export function describeSystemChange(r: AuditEntry): { what: string; detail: string } {
  const d = obj(r.details);
  switch (r.action) {
    case "tls.issue":
      return {
        what: "Issued a certificate from the EasyManager CA",
        detail: [...list(d.dns_names), ...list(d.ips)].join(", "),
      };
    case "tls.upload":
      return { what: "Installed an uploaded certificate", detail: str(d.subject) };
    case "ha.pair":
      return { what: "Started adding the second node", detail: [str(d.peer), str(d.peer_transit)].filter(Boolean).join(", ") };
    case "ha.join":
      return { what: "Joined this node to a pair as the second node", detail: str(d.peer) };
    case "ha.join_code":
      return { what: "Made a join code", detail: "" };
    case "ha.join_code_revoke":
      return { what: "Revoked the join code", detail: "" };
    case "ha.switchover":
      return { what: d.accepted === true ? "Switched over: the standby takes over" : "Switchover refused", detail: str(d.reason) };
    case "ha.maintenance":
      return { what: d.on === true ? "Turned maintenance mode on" : "Turned maintenance mode off", detail: "" };
    case "ha.leave":
      return { what: "Left the pair", detail: d.force === true ? "forced" : "" };
    case "network.save":
      return {
        what: "Saved the network settings",
        detail: [str(d.mode), str(d.transit_interface), str(d.transit_address), str(d.service_address)].filter(Boolean).join(", "),
      };
    case "network.apply":
      return { what: "Applied the network (with an automatic revert)", detail: str(r.target_id) };
    case "network.confirm":
      return { what: "Kept the applied network", detail: str(r.target_id) };
    case "network.revert":
      return { what: "Reverted the network", detail: str(r.target_id) };
    default:
      return { what: r.action, detail: str(r.target_id) };
  }
}

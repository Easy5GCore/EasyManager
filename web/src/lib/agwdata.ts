// The Wi-Fi gateway pages' pure helpers (tested in agw.test.ts); lib/agw.ts re-exports them with the API calls.

export type AccessMode = "auth_only" | "tunnel" | "vlan";

/** The three access modes, in the pages' words. */
export const ACCESS_MODES: { value: AccessMode; label: string; hint: string }[] = [
  {
    value: "auth_only",
    label: "Authentication Only",
    hint: "The default. The access points authenticate phones against the gateway over RADIUS (or RadSec) and keep the traffic on their own network: no VLAN, no tunnel, nothing to change on the switches.",
  },
  {
    value: "tunnel",
    label: "Tunnel",
    hint: "The access points send the phones' traffic to the gateway in SoftGRE or EoGRE tunnels; the gateway hands out the addresses and carries the traffic to the core over S2a.",
  },
  {
    value: "vlan",
    label: "VLAN",
    hint: "The access points put the phones on a VLAN that reaches the gateway's access interface; the gateway hands out the addresses and carries the traffic to the core over S2a.",
  },
];

/** accessModeLabel is the Title Case name of an access mode ("" or unknown: the default's, as "Default"). */
export function accessModeLabel(m: string | null | undefined): string {
  return ACCESS_MODES.find((x) => x.value === m)?.label ?? (m ? m : "Default");
}

/** effectiveAccessMode is the mode a session on the SSID from the AP group gets: the SSID's own, else the group's, else
 * the gateway's default (the daemon's order). */
export function effectiveAccessMode(ssidMode: string | undefined, groupMode: string | undefined, defaultMode: string): AccessMode {
  const pick = [ssidMode, groupMode, defaultMode].find((m) => m === "auth_only" || m === "tunnel" || m === "vlan");
  return (pick as AccessMode) ?? "auth_only";
}

/** stateTone colours a pair or node state: green good, red bad, amber degraded. */
export function stateTone(s: string | null | undefined): "ok" | "warn" | "err" | "neutral" {
  switch (s) {
    case "ok":
    case "healthy":
    case "up":
    case "open":
      return "ok";
    case "degraded":
    case "unknown":
      return "warn";
    case "down":
    case "unhealthy":
    case "closed":
      return "err";
  }
  return "neutral";
}

/** roleTone colours a role: active green, standby blue. */
export function roleTone(r: string | null | undefined): "ok" | "info" | "warn" | "neutral" {
  if (r === "active" || r === "single") return "ok";
  if (r === "standby") return "info";
  if (r === "fault" || r === "unknown") return "warn";
  return "neutral";
}

/** titleWord turns a snake_case word into Title Case ("aaa_rejected" -> "Aaa Rejected", known words kept). */
export function titleWord(s: string): string {
  const known: Record<string, string> = { aaa: "AAA", sta: "STa", s2a: "S2a", eap: "EAP", ap: "AP", gtp: "GTP", gtpu: "GTP-U", gtpc: "GTP-C", ims: "IMS", epdg: "ePDG", dhcp: "DHCP", coa: "CoA", dm: "DM", apn: "APN", ssid: "SSID", ok: "OK" };
  return s
    .split(/[_\s-]+/)
    .filter(Boolean)
    .map((w) => known[w.toLowerCase()] ?? w.charAt(0).toUpperCase() + w.slice(1))
    .join(" ");
}

/** rate is per-second growth between two counter samples (0 when the counter fell: a restart). */
export function rate(prev: number | undefined, cur: number, seconds: number): number {
  if (prev === undefined || seconds <= 0 || cur < prev) return 0;
  return (cur - prev) / seconds;
}

/** percent formats a share ("—" without a total). */
export function percent(part: number, total: number): string {
  if (!total) return "—";
  return `${Math.round((part * 1000) / total) / 10}%`;
}

/** bytesWords formats a byte count. */
export function bytesWords(n: number): string {
  if (!Number.isFinite(n) || n < 0) return "—";
  const u = ["B", "KiB", "MiB", "GiB", "TiB"];
  let i = 0;
  let v = n;
  while (v >= 1024 && i < u.length - 1) {
    v /= 1024;
    i++;
  }
  return `${i === 0 ? v : v.toFixed(1)} ${u[i]}`;
}

/** splitList reads a comma, space or newline separated list (empty items dropped). */
export function splitList(s: string): string[] {
  return s
    .split(/[\s,]+/)
    .map((x) => x.trim())
    .filter(Boolean);
}

/** maskSecret shows that a secret is set without showing it. */
export function maskSecret(set: boolean): string {
  return set ? "••••••••" : "Not Set";
}

/** daysTone colours a certificate's days left. */
export function daysTone(days: number | null | undefined): "ok" | "warn" | "err" | "neutral" {
  if (days === null || days === undefined) return "neutral";
  if (days < 7) return "err";
  if (days < 30) return "warn";
  return "ok";
}

// ---- the live status view (GET /api/v1/agw-live/status, topic status:agw)

/** AgwDaemonStatus is the gateway daemon's own status, inside a node's status. */
export interface AgwDaemonStatus {
  build?: { version?: string; commit?: string };
  role?: string;
  sessions?: { total?: number; active_by_access_mode?: Record<string, number> };
  sta?: { origin_host?: string; peer_addr?: string; state?: string; cer_complete?: boolean; last_error?: string };
  s2a?: { local_ip?: string; peer_ip?: string; echo?: string; consecutive_failures?: number };
  gtp0?: { name?: string; up?: boolean };
  tunnels?: { enabled?: boolean; count?: number };
}

/** AgwNodeStatus is a node's GET /api/v1/status. */
export interface AgwNodeStatus {
  node?: { letter?: string; name?: string; management?: string; installed?: boolean };
  kit?: { commit?: string; describe?: string; dirty?: boolean };
  version?: string;
  paired?: boolean;
  role?: string;
  floating?: { address?: string; present?: boolean };
  access?: { default_mode?: string; radsec?: boolean; active_by_access_mode?: Record<string, number>; tunnels?: { enabled?: boolean; count?: number } };
  twag?: AgwDaemonStatus | null;
  twag_error?: string;
  units?: { name: string; active: string; sub: string; enabled: string }[];
}

/** AgwNodeLive is one node in the status view. */
export interface AgwNodeLive {
  node: "a" | "b";
  ok: boolean;
  error?: string;
  status?: AgwNodeStatus;
  ha?: { paired?: boolean; role?: string; link?: string; status?: { role?: string; eligible?: boolean; not_eligible?: string; maintenance?: boolean } };
  health?: unknown;
}

/** AgwBlock is the cluster model's agw block of the pair. */
export interface AgwBlock {
  sessions?: number;
  by_access_mode?: Record<string, number>;
  default_mode?: string;
  tunnels?: number;
  aaa?: { address?: string; connected?: boolean };
  s2a?: { peer?: string; echo?: string };
  radsec?: boolean;
}

/** AgwPairLike is the cluster model's agw pair, read loosely (the shared diagram's types may not list agw yet). */
export interface AgwPairLike {
  kind: string;
  state?: string;
  reason?: string;
  paired?: boolean;
  active?: string;
  nodes?: { id?: string; letter?: string; hostname?: string; management?: string; transit?: string; loopback?: string; role?: string; version?: string; answering?: boolean | null }[];
  floating?: { address: string; purpose: string; holder?: string }[];
  switch?: { available?: boolean; reason?: string };
  agw?: AgwBlock | null;
}

/** AgwStatusLive is the status view: every held node, the pair EasyManager built, and the serving node. */
export interface AgwStatusLive {
  nodes: AgwNodeLive[];
  pair?: AgwPairLike | null;
  active?: string;
}

/** servingNode is the node the pair-wide pages act through: the active one, else the first that answers. */
export function servingNode(s: AgwStatusLive | undefined, held: ("a" | "b")[]): "a" | "b" | undefined {
  const a = s?.active;
  if ((a === "a" || a === "b") && held.includes(a)) return a;
  return s?.nodes.find((n) => n.ok)?.node ?? held[0];
}

/** byModeRows lists the three access modes with their session counts (0 when absent). */
export function byModeRows(m: Record<string, number> | null | undefined): { mode: AccessMode; label: string; count: number }[] {
  return ACCESS_MODES.map((x) => ({ mode: x.value, label: x.label, count: m?.[x.value] ?? 0 }));
}

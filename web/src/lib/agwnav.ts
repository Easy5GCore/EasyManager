// The Wi-Fi gateway's (EasyAGW) built-in nav manifest. The gateway has no node UI: EasyManager owns its nodes through
// their management API, so its menu is written here in the shape the products serve from GET /api/v1/ui/nav and the
// same ProductTree draws it. Pure (tested in agwnav.test.ts).
import type { NavItem, NavManifest } from "@/lib/console";

/** The page keys behind each menu item. */
export type AgwPageKey =
  | "overview" | "sessions" | "aps" | "auth" | "tunnels-live" | "dataplane" | "history" | "logs"
  | "gateway-settings" | "access-mode" | "ssids" | "ap-secrets" | "radsec" | "tunnels" | "passpoint" | "files" | "settings" | "certs"
  | "services" | "backups" | "ha" | "upgrade"
  | "os-host" | "os-updates" | "os-storage" | "os-access" | "os-firewall" | "os-network" | "os-logs"
  | "sta" | "twag";

export interface AgwItemDef {
  key: AgwPageKey;
  label: string;
  path: string;
  scope: "node" | "pair";
  /** An EasyManager route outside /c/agw (the Related items). */
  to?: string;
  description: string;
}

export const AGW_ITEMS: AgwItemDef[] = [
  { key: "overview", label: "Overview", path: "/", scope: "pair", description: "The Wi-Fi gateway at a glance: the pair, both nodes, STa to the AAA, S2a to the core, sessions by access mode, and Make Active." },
  { key: "sessions", label: "Sessions", path: "/sessions", scope: "pair", description: "The phones attached through the gateway right now, filtered by access mode, with Release and Disconnect." },
  { key: "aps", label: "Access Points", path: "/access-points", scope: "pair", description: "The access points talking RADIUS to the gateway: their requests, accepts and rejects, and Change of Authorization or Disconnect." },
  { key: "auth", label: "Authentication", path: "/authentication", scope: "pair", description: "EAP-AKA and EAP-AKA' results, failure causes, STa round trips to the AAA, and the latest authentication events." },
  { key: "tunnels-live", label: "Tunnels", path: "/tunnels-live", scope: "pair", description: "The SoftGRE and EoGRE tunnels from the access points, with their peers and counters (Tunnel access mode)." },
  { key: "dataplane", label: "Data Plane", path: "/data-plane", scope: "pair", description: "S2a to the packet core: GTP echo, session creation and its causes, DHCP, and the traffic on the gateway's interfaces." },
  { key: "history", label: "History", path: "/history", scope: "pair", description: "Every authentication, attach and detach the nodes reported, kept by EasyManager, with a timeline per subscriber." },
  { key: "logs", label: "Logs", path: "/logs", scope: "node", description: "The gateway's service logs of one node, read and followed through its management API." },
  { key: "gateway-settings", label: "Gateway Settings", path: "/gateway-settings", scope: "pair", description: "The gateway daemon's own file: reviewed by each node first, then applied on both, the standby first." },
  { key: "access-mode", label: "Access Mode", path: "/access-mode", scope: "pair", description: "How phones reach the core: Authentication Only (the default), Tunnel or VLAN; the default, per AP group and per SSID." },
  { key: "ssids", label: "SSIDs and Policy", path: "/ssids", scope: "pair", description: "Each SSID's APN, Wi-Fi mode, access mode, VLAN and AMBR, with a catch-all for the rest." },
  { key: "ap-secrets", label: "AP Secrets", path: "/ap-secrets", scope: "pair", description: "The access points allowed to talk RADIUS to the gateway (AP groups by source network) and their shared secrets, masked." },
  { key: "radsec", label: "RadSec", path: "/radsec", scope: "node", description: "RADIUS over TLS for the access points: the server certificate (issue or upload), the client CAs, stage and activate." },
  { key: "tunnels", label: "Tunnels", path: "/tunnels", scope: "pair", description: "The Tunnel access mode's settings: SoftGRE or EoGRE, the local address and key, the client pool and the MTU." },
  { key: "passpoint", label: "Passpoint Profiles", path: "/passpoint", scope: "pair", description: "One Hotspot 2.0 profile, written out for UniFi, Cisco 9800, hostapd, iOS, Android and as a QR code." },
  { key: "files", label: "Managed Files", path: "/managed-files", scope: "node", description: "The files the kit wrote on one node: read them, hand edit the safe ones, and resolve a newer version the kit kept." },
  { key: "settings", label: "Site Settings", path: "/site-settings", scope: "node", description: "The host's own settings from the kit's site.env: addresses, PLMN, the AAA and the core's S2a address." },
  { key: "certs", label: "Certificates", path: "/certificates", scope: "node", description: "The management API's TLS certificate of one node: stage, check and activate." },
  { key: "services", label: "Services", path: "/services", scope: "node", description: "The gateway's services on one node: status, start, stop and restart." },
  { key: "backups", label: "Backups", path: "/backups", scope: "node", description: "A full backup of one node (encrypted), download and restore." },
  { key: "ha", label: "High Availability", path: "/ha", scope: "pair", description: "The cluster diagram, the gateway pair's roles and health, Make Active, and pairing two nodes." },
  { key: "upgrade", label: "Upgrade", path: "/upgrade", scope: "pair", description: "Upgrade the gateway kit on both nodes by Git ref, standby first, with rollback." },
  { key: "os-host", label: "Host Name and Time", path: "/host-name-and-time", scope: "node", description: "The node's host name, domain, time zone, extra hosts and NTP servers; set the clock or sync it now." },
  { key: "os-updates", label: "Updates and Power", path: "/updates-and-power", scope: "node", description: "Operating system updates and their policy, reboot and shutdown of one node." },
  { key: "os-storage", label: "Storage", path: "/storage", scope: "node", description: "Disks and growing the root file system, swap, and kernel parameters of one node." },
  { key: "os-access", label: "SSH Access", path: "/ssh-access", scope: "node", description: "SSH password and root login, the port, and the accounts with their keys. Changes revert on their own unless kept." },
  { key: "os-firewall", label: "Firewall", path: "/firewall", scope: "node", description: "The node's host firewall: off, appliance or scoped to the management networks. Changes revert on their own unless kept." },
  { key: "os-network", label: "Management Network", path: "/management-network", scope: "node", description: "The management NIC's addresses, gateway, MTU and resolvers. Changes revert on their own unless kept." },
  { key: "os-logs", label: "Log Destinations", path: "/log-destinations", scope: "node", description: "Where the node ships its logs." },
  { key: "sta", label: "STa (ePDG AAA Settings)", path: "/related/sta", scope: "pair", to: "/c/epdg/aaa-settings", description: "The AAA's settings on the ePDG pages: the STa application and the gateway nodes as its peers." },
  { key: "twag", label: "TWAG (Packet Core)", path: "/related/twag", scope: "pair", description: "The packet core's trusted Wi-Fi section: the gateway nodes it accepts S2a from and the Wi-Fi DNN, filled in from here." },
];

const item = (k: AgwPageKey): NavItem => {
  const d = AGW_ITEMS.find((i) => i.key === k)!;
  return { path: d.path, label: d.label, scope: d.scope, to: d.to };
};

/** The manifest, in the products' shape. */
export const AGW_MANIFEST: NavManifest = {
  product: "agw",
  sections: [
    { id: "monitoring", title: "Monitoring", items: (["overview", "sessions", "aps", "auth", "tunnels-live", "dataplane", "history", "logs"] as AgwPageKey[]).map(item) },
    { id: "configuration", title: "Configuration", items: (["gateway-settings", "access-mode", "ssids", "ap-secrets", "radsec", "tunnels", "passpoint", "files", "settings", "certs"] as AgwPageKey[]).map(item) },
    { id: "system", title: "System", items: (["services", "backups", "ha", "upgrade"] as AgwPageKey[]).map(item) },
    { id: "os", title: "Operating System", items: (["os-host", "os-updates", "os-storage", "os-access", "os-firewall", "os-network", "os-logs"] as AgwPageKey[]).map(item) },
    { id: "related", title: "Related", items: (["sta", "twag"] as AgwPageKey[]).map(item) },
  ],
};

/** agwPageFor is the item of a path under /c/agw ("/" is the overview). */
export function agwPageFor(path: string): AgwItemDef | undefined {
  const p = path.split(/[?#]/)[0].replace(/\/+$/, "") || "/";
  return AGW_ITEMS.find((i) => i.path === p);
}

/** agwRoute is where an item goes: its own route, or the page it links to. */
export function agwRoute(path: string): string {
  const d = agwPageFor(path);
  if (d?.to) return d.to;
  return path === "/" ? "/c/agw" : `/c/agw${path}`;
}

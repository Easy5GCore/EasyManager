// The ePDG's built-in nav manifest. The ePDG is native to EasyManager (it has
// no node UI), so its menu is written here in exactly the shape the other
// products serve from GET /api/v1/ui/nav, and the same ProductTree draws it.
// Pure (tested in epdgnav.test.ts).
import type { NavItem, NavManifest } from "@/lib/console";

/** The page keys behind each menu item. */
export type EpdgPageKey =
  | "overview" | "subscribers" | "sessions" | "dataplane" | "buckets" | "balance" | "history" | "logs"
  | "epdg-settings" | "aaa-settings" | "files" | "settings" | "certs"
  | "services" | "backups" | "ha" | "upgrade" | "pair" | "wifi"
  | "os-host" | "os-updates" | "os-storage" | "os-access" | "os-firewall" | "os-network" | "os-logs";

interface EpdgItemDef {
  key: EpdgPageKey;
  label: string;
  path: string;
  scope: "node" | "pair";
  /** An EasyManager route outside /c/epdg (the Related items). */
  to?: string;
  description: string;
}

export const EPDG_ITEMS: EpdgItemDef[] = [
  { key: "overview", label: "Overview", path: "/", scope: "pair", description: "The ePDG pair at a glance: state, floating addresses, health of both nodes, and Make Active." },
  { key: "subscribers", label: "Subscribers", path: "/subscribers", scope: "pair", description: "The devices registered through the ePDG right now, as the active node reports them." },
  { key: "sessions", label: "Sessions", path: "/sessions", scope: "pair", description: "The live IKEv2 and tunnel sessions on the ePDG, with their addresses and counters." },
  { key: "dataplane", label: "Data Plane", path: "/data-plane", scope: "pair", description: "Traffic through the ePDG's tunnels: throughput, packets and errors, live." },
  { key: "buckets", label: "Buckets", path: "/buckets", scope: "pair", description: "Dual-active mode: the SWu address buckets, which node holds each, the balance between the nodes, and Switch Mode." },
  { key: "balance", label: "Load Balancing", path: "/load-balancing", scope: "pair", description: "Dual-active mode: how the SWu buckets are weighted between the nodes, the hand-back and move limits, and the call detection." },
  { key: "history", label: "History", path: "/history", scope: "pair", description: "Which node and address served each phone and each call, when buckets moved, and a timeline per subscriber." },
  { key: "logs", label: "Logs", path: "/logs", scope: "node", description: "The ePDG and AAA service logs of one node, read through its management API." },
  { key: "epdg-settings", label: "ePDG Settings", path: "/epdg-settings", scope: "pair", description: "Every key of the ePDG's own configuration, saved on both nodes and applied after review." },
  { key: "aaa-settings", label: "AAA Settings", path: "/aaa-settings", scope: "pair", description: "Every key of the AAA's own configuration, saved on both nodes and applied after review." },
  { key: "files", label: "Managed Files", path: "/managed-files", scope: "node", description: "The files the kit wrote on one node: read them, hand edit the safe ones, and resolve a newer version the kit kept." },
  { key: "settings", label: "Site Settings", path: "/site-settings", scope: "node", description: "The host's own settings from the kit's site.env: addresses, PLMN and interface." },
  { key: "certs", label: "Certificates", path: "/certificates", scope: "node", description: "The ePDG's IKEv2 certificate and the CA chain it presents to devices." },
  { key: "services", label: "Services", path: "/services", scope: "node", description: "The ePDG's services on one node: status, restart, and recent failures." },
  { key: "backups", label: "Backups", path: "/backups", scope: "node", description: "Configuration backups of one node: take, download and restore." },
  { key: "ha", label: "High Availability", path: "/ha", scope: "node", description: "One node's view of the ePDG pair: role, peer link and keepalive." },
  { key: "upgrade", label: "Upgrade", path: "/upgrade", scope: "node", description: "Upgrade the ePDG kit on a node, with a check first." },
  { key: "os-host", label: "Host Name and Time", path: "/host-name-and-time", scope: "node", description: "The node's host name, domain, time zone, extra hosts and NTP servers; set the clock or sync it now." },
  { key: "os-updates", label: "Updates and Power", path: "/updates-and-power", scope: "node", description: "Operating system updates and their policy, reboot and shutdown of one node." },
  { key: "os-storage", label: "Storage", path: "/storage", scope: "node", description: "Disks and growing the root file system, swap, and kernel parameters of one node." },
  { key: "os-access", label: "SSH Access", path: "/ssh-access", scope: "node", description: "SSH password and root login, the port, and the accounts with their keys. Changes revert on their own unless kept." },
  { key: "os-firewall", label: "Firewall", path: "/firewall", scope: "node", description: "The node's host firewall: off, appliance or scoped to the management networks. Changes revert on their own unless kept." },
  { key: "os-network", label: "Management Network", path: "/management-network", scope: "node", description: "The management NIC's addresses, gateway, MTU and resolvers. Changes revert on their own unless kept." },
  { key: "os-logs", label: "Log Destinations", path: "/log-destinations", scope: "node", description: "Where the node ships its logs, and its build and audit log files." },
  { key: "pair", label: "Pair (Packet Core)", path: "/related/pair", scope: "pair", to: "/c/core/ha", description: "The pair diagram on the packet core's High Availability page." },
  { key: "wifi", label: "Wi-Fi Calling (IMS)", path: "/related/wifi", scope: "pair", to: "/c/ims/wifi", description: "IMS's Wi-Fi Calling page." },
];

const item = (k: EpdgPageKey): NavItem => {
  const d = EPDG_ITEMS.find((i) => i.key === k)!;
  return { path: d.path, label: d.label, scope: d.scope, to: d.to };
};

/** The manifest, in the products' shape. */
export const EPDG_MANIFEST: NavManifest = {
  product: "epdg",
  sections: [
    { id: "monitoring", title: "Monitoring", items: (["overview", "subscribers", "sessions", "dataplane", "buckets", "balance", "history", "logs"] as EpdgPageKey[]).map(item) },
    { id: "configuration", title: "Configuration", items: (["epdg-settings", "aaa-settings", "files", "settings", "certs"] as EpdgPageKey[]).map(item) },
    { id: "system", title: "System", items: (["services", "backups", "ha", "upgrade"] as EpdgPageKey[]).map(item) },
    { id: "os", title: "Operating System", items: (["os-host", "os-updates", "os-storage", "os-access", "os-firewall", "os-network", "os-logs"] as EpdgPageKey[]).map(item) },
    { id: "related", title: "Related", items: (["pair", "wifi"] as EpdgPageKey[]).map(item) },
  ],
};

/** epdgPageFor is the page key of a path under /c/epdg ("/" is the overview). */
export function epdgPageFor(path: string): EpdgItemDef | undefined {
  const p = path.split(/[?#]/)[0].replace(/\/+$/, "") || "/";
  return EPDG_ITEMS.find((i) => i.path === p);
}

/** The old ?tab= values and the route each now lives at. */
const LEGACY: Record<string, string> = {
  subscribers: "/subscribers",
  sessions: "/sessions",
  dataplane: "/data-plane",
  config: "/epdg-settings",
  settings: "/site-settings",
  host: "/site-settings",
  services: "/services",
  logs: "/logs",
  backups: "/backups",
  ha: "/ha",
  certs: "/certificates",
  upgrade: "/upgrade",
};

/** legacyEpdgPath maps an old /c/epdg?tab=<x> to the item's route ("" when it is not a known tab). */
export function legacyEpdgPath(tab: unknown): string {
  if (tab === "pair") return "/c/core/ha";
  if (tab === "wifi") return "/c/ims/wifi";
  return typeof tab === "string" && LEGACY[tab] ? `/c/epdg${LEGACY[tab]}` : "";
}

/** epdgRoute is where an item goes: its own route, or the product page it links to. */
export function epdgRoute(path: string): string {
  const d = epdgPageFor(path);
  if (d?.to) return d.to;
  return path === "/" ? "/c/epdg" : `/c/epdg${path}`;
}

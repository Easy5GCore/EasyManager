// The URL search validators the router needs up front. They live here, not
// in the pages, so that the router can load every page lazily (the pages
// pull in Monaco and other large modules) and still check ?tab=
// synchronously.

/* ---------- System ---------- */

export type SystemTab = 'host' | 'network' | 'ha' | 'tls' | 'about'
export const SYSTEM_TABS: SystemTab[] = ['host', 'network', 'ha', 'tls', 'about']

/** validateSystemSearch keeps a known tab (/system?tab=tls), so docs and other pages can link to it. */
export function validateSystemSearch(s: Record<string, unknown>): {
  tab?: SystemTab
} {
  return typeof s.tab === 'string' && SYSTEM_TABS.includes(s.tab as SystemTab) ? { tab: s.tab as SystemTab } : {}
}

/* ---------- Cluster ---------- */

/** validateClusterSearch keeps the node whose card is open (/cluster?node=core-b, or manager). */
export function validateClusterSearch(s: Record<string, unknown>): { node?: string } {
  return typeof s.node === 'string' && /^((core|ims|epdg|dns)-[ab]|manager)$/.test(s.node) ? { node: s.node } : {}
}

/** validateEpdgSearch reads the ePDG page's ?tab= (the overview is the default and has none). */
export const EPDG_SEARCH_TABS = ["subscribers", "sessions", "dataplane", "config", "settings", "services", "logs", "backups", "ha", "certs", "upgrade", "pair", "wifi"] as const;
export type EpdgSearchTab = (typeof EPDG_SEARCH_TABS)[number];
export function validateEpdgSearch(s: Record<string, unknown>): { tab?: EpdgSearchTab } {
  // "host" is the old Host Settings tab: it is Settings now
  if (s.tab === "host") return { tab: "settings" };
  return (EPDG_SEARCH_TABS as readonly string[]).includes(s.tab as string) ? { tab: s.tab as EpdgSearchTab } : {};
}

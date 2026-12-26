// The URL search validators the router needs up front. They live here, not
// in the pages, so that the router can load every page lazily (the pages
// pull in Monaco and other large modules) and still check ?tab=
// synchronously.

/* ---------- System ---------- */

export type SystemTab =
  | 'host'
  | 'identity'
  | 'updates'
  | 'storage'
  | 'access'
  | 'firewall'
  | 'network'
  | 'services'
  | 'ha'
  | 'tls'
  | 'settings'
  | 'about'
/** The tabs in the order the System page shows them. */
export const SYSTEM_TABS: SystemTab[] = ['host', 'identity', 'updates', 'storage', 'access', 'firewall', 'network', 'services', 'ha', 'tls', 'settings', 'about']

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

/** validateEpdgSearch reads the ePDG page's ?node= and the old ?tab= (the router redirects a tab to its route). */
export function validateEpdgSearch(s: Record<string, unknown>): { tab?: string; node?: "a" | "b" } {
  const out: { tab?: string; node?: "a" | "b" } = {}
  if (typeof s.tab === 'string') out.tab = s.tab
  if (s.node === 'a' || s.node === 'b') out.node = s.node
  return out
}

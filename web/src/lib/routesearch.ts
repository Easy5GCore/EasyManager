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

/** The Dashboards page's URL state (?p=core&n=a&d=<uid>&range=6h&view=overview). */
export interface DashSearch {
  p?: 'core' | 'ims' | 'dns'
  n?: 'a' | 'b'
  d?: string
  range?: string
  view?: 'overview'
}

/** The time ranges of the Dashboards page (lib/dashboards.ts RANGES has the same values). */
export const DASH_RANGE_VALUES = ['15m', '1h', '6h', '24h', '7d', '30d']

/** validateDashSearch keeps only what the Dashboards page understands (a Grafana uid is letters, digits, dash and underscore). */
export function validateDashSearch(s: Record<string, unknown>): DashSearch {
  const out: DashSearch = {}
  if (s.p === 'core' || s.p === 'ims' || s.p === 'dns') out.p = s.p
  if (s.n === 'a' || s.n === 'b') out.n = s.n
  if (typeof s.d === 'string' && /^[A-Za-z0-9_-]{1,64}$/.test(s.d)) out.d = s.d
  if (typeof s.range === 'string' && DASH_RANGE_VALUES.includes(s.range)) out.range = s.range
  if (s.view === 'overview') out.view = 'overview'
  return out
}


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

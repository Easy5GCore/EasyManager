// Human words for raw identifiers the API passes through: audit actors and
// kernel route origins. Pure (tested in labels.test.ts).

/** actorLabel names who did something: users, service accounts and the
 * system keep their names; nobody reads as empty. */
export function actorLabel(name?: string | null): string {
  return name ?? ''
}

const ORIGINS: Record<string, { label: string; what: string }> = {
  kernel: { label: 'Connected', what: 'added by the kernel for the subnet of an address on this interface' },
  connected: { label: 'Connected', what: 'the subnet of an address on this interface' },
  local: { label: 'Local', what: 'an address of this host' },
  static: { label: 'Static', what: 'set in the network settings' },
  boot: { label: 'Boot', what: 'added while the host started' },
  dhcp: { label: 'DHCP', what: 'from a DHCP server' },
  ra: { label: 'Router advertisement', what: 'from an IPv6 router advertisement (RA)' },
  ospf: { label: 'OSPF', what: 'learned over OSPF (Open Shortest Path First) from a neighbour' },
  bgp: { label: 'BGP', what: 'learned over BGP (Border Gateway Protocol) from a neighbour' },
  zebra: { label: 'FRR', what: 'installed by FRR, the routing daemon' },
  redirect: { label: 'ICMP redirect', what: 'from an ICMP redirect' },
}

// In FRR's routing table "kernel" is a route FRR found in the kernel, put
// there by something else (the network settings), not a connected subnet.
const FRR_ORIGINS: Record<string, { label: string; what: string }> = {
  kernel: { label: 'Kernel', what: 'a route FRR found in the kernel, set outside FRR (such as the default gateway)' },
}

/** routeOrigin is a route's origin as shown: "ospf" → OSPF, "kernel" →
 * Connected (in the kernel's table; FRR's own "kernel" reads Kernel); tip
 * says where it came from, with the raw protocol. */
export function routeOrigin(protocol?: string | null, table: 'kernel' | 'frr' = 'kernel'): { label: string; tip: string } {
  const p = (protocol ?? '').trim()
  const o = (table === 'frr' ? FRR_ORIGINS[p.toLowerCase()] : undefined) ?? ORIGINS[p.toLowerCase()]
  if (!o) return { label: p ? p[0].toUpperCase() + p.slice(1) : '—', tip: p ? `Route protocol "${p}"` : '' }
  return { label: o.label, tip: `${o.label}: ${o.what} (route protocol "${p}")` }
}

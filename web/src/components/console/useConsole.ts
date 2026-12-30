// The product trees of the single console: each product's nav manifest read
// through EasyManager's proxy, cached, refreshed when the window gets focus.
import { useQuery } from "@tanstack/react-query";
import { useMe } from "@/lib/auth";
import { CLUSTER_READ } from "@/lib/permissions";
import { useCan } from "@/lib/auth";
import { withRawFiles } from "@/lib/rawfiles";
import { withMMTel } from "@/lib/mmtel";
import { CONSOLE_PRODUCTS, filterManifest, mappedRole, nodeSeg, ownedFor, parseManifest, type NavManifest, type NavSection, type ProductKey } from "@/lib/console";
import type { FleetViewLike } from "@/lib/fleet";
import { useCluster } from "@/components/cluster/useCluster";

/** fetchManifest reads GET /p/<product>/api/v1/ui/nav through the proxy. */
async function fetchManifest(seg: string): Promise<NavManifest> {
  const r = await fetch(`/p/${seg}/api/v1/ui/nav`, { credentials: "same-origin", headers: { Accept: "application/json" } });
  if (!r.ok) {
    let detail = `${r.status}`;
    try {
      const j = (await r.json()) as { detail?: string };
      if (j.detail) detail = j.detail;
    } catch {
      /* not JSON */
    }
    throw new Error(detail);
  }
  const m = parseManifest(await r.json());
  if (!m) throw new Error("the product's navigation manifest is not in the expected shape");
  return m;
}

/** useProductNav is one product's tree for the signed-in user's mapped role: [] while loading or when it cannot be read. */
export function useProductNav(key: ProductKey, node: "a" | "b" | "" = "") {
  const can = useCan();
  const { data: me } = useMe();
  const cluster = useCluster();
  const v = cluster.data as FleetViewLike | undefined;
  const enabled = can(CLUSTER_READ) && !!v?.adopted && ownedFor(v?.ownership, key);
  const q = useQuery({
    queryKey: ["console", "nav", nodeSeg(key, node)],
    queryFn: () => fetchManifest(nodeSeg(key, node)),
    enabled,
    staleTime: 5 * 60_000,
    refetchOnWindowFocus: true,
    retry: 1,
  });
  const role = mappedRole(me?.roles);
  const own = filterManifest(q.data, role);
  // EasyManager's own raw view of the node's rendered files, next to the product's pages (once its tree is known)
  // EasyManager's own MMTel Server page joins the IMS tree
  const withPages = key === "ims" && own.length > 0 ? withMMTel(own) : own;
  const sections: NavSection[] = withPages.length > 0 ? withRawFiles(withPages) : withPages;
  return { sections, manifest: q.data, loading: q.isLoading, error: q.error as Error | null, owned: enabled, role, v };
}

export { CONSOLE_PRODUCTS };

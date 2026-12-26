// The permissions the web interface checks before it shows a page or a
// control. The server enforces them on every operation (internal/auth);
// these only hide what a user can't do. Pure (tested in
// permissions.test.ts).

/** See the cluster: its pairs, nodes, roles, versions and the live view. */
export const CLUSTER_READ = "cluster.read";
/** Adopt a cluster (pin the core's certificate, store its token) and forget it. */
export const CLUSTER_WRITE = "cluster.write";

/** Control the cluster: make a node of any pair active (admin and operator). */
export const CLUSTER_CONTROL = "cluster.control";

/** Change product settings through the API forwarder (/products/...): for automation tokens (admin holds it). */
export const PRODUCTS_WRITE = "products.write";

/** Make, download, inspect, schedule and restore the unified cluster backup (admin only by default). */
export const BACKUP_FULL = "backup.full";

export const CLUSTER_PERMISSIONS = [CLUSTER_READ, CLUSTER_WRITE, CLUSTER_CONTROL] as const;

/** What a user may do with the cluster. */
export interface ClusterAccess {
  /** See the Overview's cluster cards and the Cluster page. */
  read: boolean;
  /** Adopt and forget. */
  write: boolean;
  /** Make Active (switchover). */
  control: boolean;
}

/** clusterAccess reads a user's permissions; writing without reading is nothing. */
export function clusterAccess(perms: readonly string[] | null | undefined): ClusterAccess {
  const has = new Set(perms ?? []);
  const read = has.has(CLUSTER_READ);
  return { read, write: read && has.has(CLUSTER_WRITE), control: read && has.has(CLUSTER_CONTROL) };
}

/** adoptBlocked is why the Adopt and Forget controls are off ("" when they are on). */
export function adoptBlocked(a: ClusterAccess): string {
  if (!a.read) return `You need the ${CLUSTER_READ} permission to see the cluster.`;
  if (!a.write) return `You need the ${CLUSTER_WRITE} permission to adopt or forget a cluster.`;
  return "";
}

/** The permission each page needs ("" when any signed-in user may open it). */
export const PAGE_PERMS: Record<string, string> = {
  "/cluster": CLUSTER_READ,
  "/adopt": CLUSTER_WRITE,
  "/alerts": CLUSTER_READ,
};

/** pagePermission is the permission a path needs. */
export function pagePermission(path: string): string {
  for (const [p, perm] of Object.entries(PAGE_PERMS)) {
    if (path === p || path.startsWith(p + "/")) return perm;
  }
  return "";
}

// Diagnostics of any node: which API prefix reaches a node's /diag and /support/bundle. EasyManager's own node is
// reached directly; a product node through the forwarder with EasyManager's owner token (a standby through the
// standby scope, which serves the diagnostics too); an ePDG node through its node client.
import type { NodeRow } from "./fleet.ts";

export interface DiagTarget {
  /** manager, core-a, ims-b, dns-a, epdg-b ... */
  key: string;
  label: string;
  /** What is put before a node API path (/diag/ping): "" for EasyManager's own node. */
  prefix: string;
}

export const MANAGER_TARGET: DiagTarget = { key: "manager", label: "EasyManager", prefix: "/api/v1" };

/** prefixOf is the path in front of /diag for one node row. */
export function prefixOf(row: Pick<NodeRow, "kind" | "letter" | "role">): string {
  if (row.kind === "epdg") return `/api/v1/epdg/${row.letter}/api/v1`;
  if (row.role === "standby") return `/api/v1/standby/${row.kind}/${row.letter}/api/v1`;
  return `/api/v1/products/${row.kind}-${row.letter}/api/v1`;
}

/** diagTargets lists EasyManager first, then every node of the cluster in the cluster's order. */
export function diagTargets(rows: readonly NodeRow[]): DiagTarget[] {
  return [MANAGER_TARGET, ...rows.map((r) => ({ key: r.key, label: r.title, prefix: prefixOf(r) }))];
}

/** A cluster bundle part's tone. */
export function partTone(status: string): "ok" | "err" | "neutral" {
  return status === "ok" ? "ok" : status === "failed" ? "err" : "neutral";
}

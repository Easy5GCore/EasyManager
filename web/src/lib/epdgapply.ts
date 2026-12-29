// The order in which the ePDG's own configuration (epdg.yaml, aaa.config) is applied on the pair.
//
// Active-standby: the standby first (it only takes the files), then the active node (it restarts); the two jobs may run
// together. Dual-active, the ePDG's epdg.yaml: each node renders its own file (it is not synced) and an apply with
// restart ["epdg"] is that node's drained restart (its buckets move to the peer, the ePDG restarts, they come back). The
// two must never run together, or both nodes would drain at once: one node, then the other once its job has ended.

export type ApplyNode = "a" | "b";
export type JobEnd = { state: "done" | "failed"; error?: string };

export interface ApplyDeps {
  /** post starts the apply on one node and answers its kit job id. */
  post: (node: ApplyNode) => Promise<string>;
  /** wait follows one node's kit job until it ends. */
  wait: (node: ApplyNode, id: string) => Promise<JobEnd>;
  /** started is told about each job as soon as it is queued, for the page to follow it. */
  started?: (node: ApplyNode, id: string) => void;
}

/** applySequential says whether the nodes must be applied one after the other. */
export function applySequential(kind: "epdg" | "aaa", dual: boolean): boolean {
  return dual && kind === "epdg";
}

/** applyOrder: the standby (the node that is not active) first, then the active node. */
export function applyOrder(nodes: ApplyNode[], active: ApplyNode | undefined): ApplyNode[] {
  return [...nodes.filter((n) => n !== active), ...nodes.filter((n) => n === active)];
}

/** applyStack runs the apply on every node in order and answers the jobs started. In the sequential case a failed job
 * stops it: the next node keeps its old configuration and the error names the node that failed. */
export async function applyStack(nodes: ApplyNode[], active: ApplyNode | undefined, sequential: boolean, d: ApplyDeps): Promise<{ node: ApplyNode; id: string }[]> {
  const out: { node: ApplyNode; id: string }[] = [];
  for (const n of applyOrder(nodes, active)) {
    const id = await d.post(n);
    out.push({ node: n, id });
    d.started?.(n, id);
    if (sequential) {
      const end = await d.wait(n, id);
      if (end.state === "failed") {
        throw new Error(`Node ${n.toUpperCase()}: the apply failed${end.error ? ` (${end.error})` : ""}; the other node was not changed`);
      }
    }
  }
  return out;
}

// The Upgrade page's pair upgrade: what the version view says (which nodes are behind, whether to offer the upgrade)
// and the warning the confirm shows. Pure (tested in epdgupgrade.test.ts).
import { kitCommitShort } from "./epdg.ts";
import type { PairUpgradeView } from "./epdgnorm.ts";

export const KIT_REPO_URL = "https://github.com/Easy5GCore/EasyCore-ePDG";

export interface UpgradeOffer {
  /** The button can be pressed. */
  can: boolean;
  /** Why it cannot, or what it does. */
  why: string;
  /** Nodes whose kit commit is not the latest. */
  behind: string[];
}

/** upgradeOffer: whether the pair can be upgraded to the latest commit of the kit's main branch right now. */
export function upgradeOffer(v: PairUpgradeView | undefined, canControl: boolean): UpgradeOffer {
  if (!v) return { can: false, why: "Reading the nodes.", behind: [] };
  const behind = v.nodes.filter((n) => n.commit !== v.latest).map((n) => n.node);
  if (v.running_job) return { can: false, why: "A pair upgrade is running.", behind };
  if (!canControl) return { can: false, why: "Upgrading needs the cluster control permission.", behind };
  if (!v.latest) return { can: false, why: v.latest_error || "The latest commit is not known.", behind };
  if (v.nodes.length !== (v.single ? 1 : 2)) return { can: false, why: v.single ? "EasyManager must own the ePDG node to upgrade it." : "EasyManager must own both ePDG nodes to upgrade the pair.", behind };
  const bad = v.nodes.find((n) => n.error);
  if (bad) return { can: false, why: `Node ${bad.node.toUpperCase()} cannot be read: ${bad.error}`, behind };
  if (v.nodes.some((n) => n.dirty)) return { can: false, why: "A node's kit checkout has local changes.", behind };
  const roles = v.nodes.map((n) => n.role).sort().join();
  if (!v.single && roles !== "active,standby") return { can: false, why: "The pair needs one active and one standby node.", behind };
  if (behind.length === 0) return { can: false, why: v.single ? "The node runs the latest commit." : "Both nodes run the latest commit.", behind };
  return { can: true, why: v.single ? `Upgrade the node in place to ${kitCommitShort(v.latest)}.` : `Upgrade both nodes to ${kitCommitShort(v.latest)}.`, behind };
}

/** switchoverWarning is the confirm text: the switchover drops the Wi-Fi Calling tunnels, which reconnect. */
export function switchoverWarning(clients: number, known: boolean): string {
  const who = known ? `${clients} ${clients === 1 ? "client is" : "clients are"} connected now and ${clients === 1 ? "drops" : "drop"}` : "The clients connected now drop";
  return `${who} their Wi-Fi Calling tunnels when the standby takes over; the phones reconnect on their own, usually within a minute.`;
}

/** singleWarning is the single node's outage text: with no standby, Wi-Fi Calling is down for the whole upgrade. */
export function singleWarning(clients: number, known: boolean): string {
  const who = known ? `${clients} ${clients === 1 ? "client is" : "clients are"} connected now` : "The clients connected now";
  return `Single Node: Wi-Fi Calling is down during the upgrade. ${who} and lose${known && clients === 1 ? "s" : ""} their tunnels until the node is back; the phones then reconnect on their own, usually within a minute.`;
}

/** The steps the job shows, as the page words them for a finished or failed job. */
export function upgradeOutcome(status: string | undefined, error?: string, single = false): { tone: "ok" | "err" | "info"; text: string } {
  switch (status) {
    case "succeeded":
      return { tone: "ok", text: single ? "The node is upgraded." : "Both nodes are upgraded." };
    case "failed":
    case "partial":
    case "rolled_back":
      return { tone: "err", text: error ? `Stopped: ${error}` : "Stopped at a failed step." };
  }
  return { tone: "info", text: "Running." };
}

/** dualUpgradeText: what the confirm says for a dual-active pair: no whole-service switchover, each node drains in turn. */
export function dualUpgradeWarning(clients: number, known: boolean): string {
  const who = known ? `${clients} ${clients === 1 ? "client is" : "clients are"} connected now` : "The clients connected now";
  return `Dual-Active: each node in turn moves its buckets to the other node (only buckets without calls move), upgrades, and takes its buckets back. ${who}; the phones on the bucket being moved reconnect within seconds, and the control role moves once.`;
}

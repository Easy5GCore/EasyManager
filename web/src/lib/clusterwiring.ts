/*
 * EasyManager's Make Active wiring for the shared cluster diagram. Every pair
 * switches from here (the core, EasyIMS, the ePDG, EasyDNS): the button asks
 * EasyManager's own backend (POST /cluster/switchover with the pair and the
 * node, needs cluster.control), which forwards it once to the packet core
 * with the stored token. Each pair's switch path is in the cluster view (the
 * core's own: whether it can reach the pair now).
 */
import { CLUSTER_KINDS, type ClusterActions, type ClusterKind, type ClusterSwitch, type ClusterSwitchResult } from "./cluster.ts";

/** NEEDS_CONTROL is why Make Active is off for a user without cluster.control. */
export const NEEDS_CONTROL = {
  word: "Needs Cluster Control",
  why: "Make Active needs the cluster.control permission (the admin and operator roles have it).",
};

/** switchCaps is what stands against each pair's switchover on EasyManager's page: only the user's permission (the pair and the core decide the rest). */
export function switchCaps(canControl: boolean): Record<ClusterKind, ClusterSwitch> {
  return Object.fromEntries(CLUSTER_KINDS.map((k) => [k, { denied: canControl ? null : NEEDS_CONTROL, block: null }])) as Record<ClusterKind, ClusterSwitch>;
}

/** switchCall is Make Active's call: post asks POST /cluster/switchover (it throws the server's error; a refusal is an answer with accepted false). */
export function switchCall(post: (body: { pair: ClusterKind; node: "a" | "b" }) => Promise<ClusterSwitchResult>): ClusterActions["onMakeActive"] {
  return (pair, node) => post({ pair, node });
}

/** managerCaps is Make Active on the EasyManager pair's own cards: only the user's permission (the pair's controller decides the rest). */
export function managerCaps(canControl: boolean): ClusterSwitch {
  return { denied: canControl ? null : NEEDS_CONTROL, block: null };
}

/**
 * managerSwitchCall is Make Active on a node of the EasyManager pair: post is
 * POST /ha/switchover (this pair's own controller: the standby takes over; it
 * throws the server's error, a refusal comes back as an HTTP 409 that post
 * turns into accepted false). The call takes no node: only the standby has the
 * button, so the one switchover always makes the clicked node active; a click
 * on the node that is active already is answered without a call.
 */
export function managerSwitchCall(
  post: () => Promise<ClusterSwitchResult>,
  roleOf: (node: "a" | "b") => string | undefined,
): NonNullable<ClusterActions["onMakeActiveManager"]> {
  return async (node) => {
    if (roleOf(node) === "active") return { accepted: false, reason: "That EasyManager node is the active one already." };
    return post();
  };
}

/** FOLLOW_MS is how long the page reads the cluster fast after an accepted switchover. */
export const FOLLOW_MS = 100_000;
/** FAST_POLL_MS and SLOW_POLL_MS are the page's refresh intervals while following a switchover and otherwise. */
export const FAST_POLL_MS = 2_000;
export const SLOW_POLL_MS = 5_000;

/** pollInterval is the cluster query's refresh: fast until followUntil (epoch ms); after that none while the live socket is up (the server pushes every change), else every 5 s. */
export function pollInterval(followUntil: number, now: number, socketUp = false): number | false {
  if (now < followUntil) return FAST_POLL_MS;
  return socketUp ? false : SLOW_POLL_MS;
}

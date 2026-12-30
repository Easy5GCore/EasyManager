// The MMTel Server page of the IMS console: EasyManager's own item in the IMS tree, and the pure parts of the page
// (what the Upgrade and Rollback buttons offer, how a tag is worded, what the job's outcome says). Tested in mmtel.test.ts.
import type { NavSection } from "./console.ts";

/** The path of EasyManager's MMTel Server page in the IMS tree (a path the IMS does not serve). */
export const MMTEL_PATH = "/em/mmtel-server";
export const MMTEL_REPO_URL = "https://github.com/Easy5GCore/EasyCore-MMTel";

/** withMMTel adds the MMTel Server page to the IMS tree, once, in its System section (or a section of its own). */
export function withMMTel(sections: NavSection[]): NavSection[] {
  if (sections.some((s) => s.items.some((i) => i.path === MMTEL_PATH))) return sections;
  const item = { path: MMTEL_PATH, label: "MMTel Server", scope: "pair" as const };
  const i = sections.findIndex((s) => s.id.toLowerCase() === "system" || s.title.toLowerCase() === "system");
  if (i >= 0) return sections.map((s, j) => (j === i ? { ...s, items: [...s.items, item] } : s));
  return [...sections, { id: "em-system", title: "System", items: [item] }];
}

export interface Build { tag: string; commit: string; schema: number; built_at?: string }
export interface NodeRead {
  node: string;
  role: string;
  installed?: Build | null;
  previous?: Build | null;
  pinned?: { repo: string; tag: string; commit: string; schema: number } | null;
  running?: { version: string; commit: string } | null;
  service?: string;
  job?: { id: string; kind: string; state: string } | null;
  error?: string;
}
export interface TagRead { tag: string; commit: string; schema: number; compatible: boolean }
export interface MMTelRead {
  nodes: NodeRead[];
  single: boolean;
  tags?: { repo?: string; tags: TagRead[] | null } | null;
  tags_error?: string;
  running_job?: number;
}

/** shortCommit is the first 12 characters of a commit ("—" when there is none). */
export function shortCommit(c?: string | null): string {
  return c ? c.slice(0, 12) : "—";
}

/** buildText is "v0.1.0 (0123456789ab)" for a build. */
export function buildText(b?: Build | null): string {
  return b ? `${b.tag} (${shortCommit(b.commit)})` : "—";
}

/** A tag in the picker: compatible ones can be chosen, the others are shown disabled with the reason. */
export interface TagOption { tag: string; commit: string; label: string; disabled: boolean }

export function tagOptions(v: MMTelRead | undefined): TagOption[] {
  return (v?.tags?.tags ?? []).map((t) => ({
    tag: t.tag,
    commit: t.commit,
    disabled: !t.compatible,
    label: t.compatible ? `${t.tag} (${shortCommit(t.commit)})` : `${t.tag} (Needs EasyIMS Upgrade)`,
  }));
}

/** serviceTone: the service is active (green) or it is not (red). */
export function serviceTone(s?: string): "ok" | "err" | "neutral" {
  if (!s) return "neutral";
  return s === "active" ? "ok" : "err";
}

/** roleTone: active green, standby blue. */
export function roleTone(role: string): "ok" | "info" | "neutral" {
  return role === "active" ? "ok" : role === "standby" ? "info" : "neutral";
}

export function roleText(role: string): string {
  return role === "single" ? "Single Node" : role ? role[0].toUpperCase() + role.slice(1) : "Unknown";
}

export interface Offer { can: boolean; why: string }

function nodeBlock(v: MMTelRead): string {
  if (v.nodes.length === 0) return "EasyManager owns no IMS node: claim it on Adopt and Own.";
  const bad = v.nodes.find((n) => n.error);
  if (bad) return `Node ${bad.node.toUpperCase()} cannot be read: ${bad.error}`;
  const busy = v.nodes.find((n) => n.job && ["pending", "running", "queued"].includes(n.job.state));
  if (busy) return `Node ${busy.node.toUpperCase()} has an MMTel Server job running.`;
  if (v.running_job) return "An MMTel Server job is running.";
  if (!v.single) {
    const roles = v.nodes.map((n) => n.role).sort().join();
    if (v.nodes.length !== 2 || roles !== "active,standby") return "The IMS pair needs one active and one standby node.";
  }
  return "";
}

/** upgradeOffer: whether the chosen tag can be installed right now. */
export function upgradeOffer(v: MMTelRead | undefined, tag: string, canControl: boolean): Offer {
  if (!v) return { can: false, why: "Reading the nodes." };
  if (!canControl) return { can: false, why: "Upgrading needs the cluster control permission." };
  const blocked = nodeBlock(v);
  if (blocked) return { can: false, why: blocked };
  const opt = tagOptions(v).find((o) => o.tag === tag);
  if (!tag || !opt) return { can: false, why: v.tags_error || "Choose a tag." };
  if (opt.disabled) return { can: false, why: "That tag needs a newer EasyIMS release." };
  if (v.nodes.every((n) => n.running?.commit === opt.commit)) return { can: false, why: "Every node runs that tag already." };
  return { can: true, why: v.single ? `Upgrade the node to ${opt.tag}.` : `Upgrade the standby node, then the active node, to ${opt.tag}.` };
}

/** rollbackOffer: every node needs a previous build. */
export function rollbackOffer(v: MMTelRead | undefined, canControl: boolean): Offer {
  if (!v) return { can: false, why: "Reading the nodes." };
  if (!canControl) return { can: false, why: "Rolling back needs the cluster control permission." };
  const blocked = nodeBlock(v);
  if (blocked) return { can: false, why: blocked };
  const none = v.nodes.find((n) => !n.previous);
  if (none) return { can: false, why: `Node ${none.node.toUpperCase()} has no previous build to go back to.` };
  return { can: true, why: "Each node goes back to the build it had before its last upgrade." };
}

/** jobOutcome words a finished job. */
export function jobOutcome(status: string | undefined, error: string | undefined, rollback: boolean): { tone: "ok" | "err" | "info"; text: string } {
  switch (status) {
    case "succeeded":
      return { tone: "ok", text: rollback ? "The previous build runs on every node." : "Every node runs the new build." };
    case "failed":
    case "partial":
    case "rolled_back":
      return { tone: "err", text: error ? `Stopped: ${error}` : "Stopped at a failed step." };
  }
  return { tone: "info", text: "Running." };
}

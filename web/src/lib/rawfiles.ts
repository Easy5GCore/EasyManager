// The raw views of a product node (core, IMS, DNS): every file its plan in force renders, set against the live file,
// and what an admin added on top (Advanced drafts, hand edits, sysctl, extra FRR lines). Read only: the node serves
// GET /config/rendered, /config/rendered/file and /config/overrides in its standby scope too, and EasyManager forwards
// them with the product's owner token (lib/standby.ts). The pure parts are tested in rawfiles.test.ts.

import type { NavSection } from "./console.ts";

export type RenderedState = "in_sync" | "hand_edited" | "conflict" | "render_pending" | "missing" | "removed";

/** One rendered file as GET /config/rendered lists it (texts only when asked for). */
export interface RenderedFile {
  path: string;
  component?: string;
  kind: string;
  language: string;
  state: RenderedState;
  drift: boolean;
  rendered_sha256: string;
  live_sha256?: string;
  live_exists: boolean;
  size: number;
  rendered?: string;
  live?: string;
  conflicts?: string[];
  notes?: string[];
  edit: "component_draft" | "plan" | "read_only";
}

export interface RenderedView {
  deployed: boolean;
  files: RenderedFile[];
}

/** One override as GET /config/overrides lists it. */
export interface ConfigOverride {
  kind: "component_draft" | "hand_edit" | "sysctl" | "routing_advanced";
  target: string;
  files?: string[];
  summary: string;
  stale?: boolean;
  edit_via: string[];
  read_only: boolean;
  read_only_why?: string;
}

export type Tone = "ok" | "warn" | "err" | "info" | "neutral";

const STATES: Record<RenderedState, { label: string; tone: Tone }> = {
  in_sync: { label: "In Sync", tone: "ok" },
  hand_edited: { label: "Hand Edited", tone: "warn" },
  conflict: { label: "Conflict", tone: "err" },
  render_pending: { label: "Render Pending", tone: "info" },
  missing: { label: "Missing", tone: "err" },
  removed: { label: "Removed", tone: "neutral" },
};

/** stateBadge is the label and tone of a state; an unknown state from a newer node is shown as it is. */
export function stateBadge(s: string): { label: string; tone: Tone } {
  return STATES[s as RenderedState] ?? { label: s, tone: "neutral" };
}

/** monacoLanguage maps a node's language name to one Monaco knows (the node says shell for nftables files). */
export function monacoLanguage(l: string): string {
  switch (l) {
    case "yaml":
    case "json":
    case "ini":
    case "shell":
    case "xml":
      return l;
    case "erlang":
      return "eterm";
    default:
      return "plaintext";
  }
}

/** driftCount is how many files differ from the plan in force. */
export function driftCount(files: RenderedFile[]): number {
  return files.filter((f) => f.drift).length;
}

/** editHint says how a rendered file is changed (the node offers no raw write for the rest). */
export function editHint(e: RenderedFile["edit"]): string {
  switch (e) {
    case "component_draft":
      return "Advanced draft of its component";
    case "plan":
      return "Change the plan or the network, then deploy";
    default:
      return "Read only";
  }
}

/** groupFiles groups the files by component (host files together), the groups and their files in path order. */
export function groupFiles(files: RenderedFile[]): { name: string; files: RenderedFile[] }[] {
  const by = new Map<string, RenderedFile[]>();
  for (const f of [...files].sort((a, b) => a.path.localeCompare(b.path))) {
    const k = f.component || (f.kind === "network" ? "Host Network" : "Host Files");
    by.set(k, [...(by.get(k) ?? []), f]);
  }
  return [...by.entries()].map(([name, fs]) => ({ name, files: fs })).sort((a, b) => a.name.localeCompare(b.name));
}

/** The path of EasyManager's own raw view in a product's tree (a path no product serves). */
export const RAW_FILES_PATH = "/em/raw-files";

/**
 * withRawFiles adds EasyManager's Raw Files page to a product's tree, in its own section after the product's own,
 * once: the product's pages come from its manifest, this one is the console's (it reads the node through the
 * forwarder, so it works on a standby too).
 */
export function withRawFiles(sections: NavSection[]): NavSection[] {
  if (sections.some((s) => s.items.some((i) => i.path === RAW_FILES_PATH))) return sections;
  return [...sections, { id: "em-advanced", title: "Advanced", items: [{ path: RAW_FILES_PATH, label: "Raw Files", scope: "node" }] }];
}

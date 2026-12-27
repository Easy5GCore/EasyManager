// The ePDG kit's managed files (GET /api/v1/files on a node, through EasyManager's /api/v1/epdg/{node}/ forwarder):
// the files the kit wrote, which of them were edited by hand, the newer rendering the kit kept next to an edited
// file (<path>.new), and the answers that resolve it. Pure helpers, tested in epdgfiles.test.ts.

export interface EpdgFile {
  path: string;
  kind: string;
  language: string;
  exists: boolean;
  size: number;
  mode?: string;
  sha256: string;
  tracked: boolean;
  base_sha256?: string;
  state: "in_sync" | "hand_edited" | "untracked" | "missing";
  new_pending: boolean;
  new_sha256?: string;
  writable: boolean;
  applies?: string;
}

export interface EpdgFileContent extends EpdgFile {
  content: string;
  base?: string;
  new?: string;
}

export interface EpdgFileList {
  files: EpdgFile[];
  kept_new_files: string[];
}

/** filePath is the forwarder path of a file ("/opt/epdg/compose.yml" is /api/v1/files/opt/epdg/compose.yml). */
export function filePath(abs: string): string {
  return `/api/v1/files/${abs.replace(/^\/+/, "").split("/").map(encodeURIComponent).join("/")}`;
}

/** keptPath is where a kept .new file is resolved. */
export function keptPath(abs: string): string {
  return `/api/v1/settings/kept/${abs.replace(/^\/+/, "").split("/").map(encodeURIComponent).join("/")}`;
}

const STATE: Record<EpdgFile["state"], { label: string; tone: "ok" | "warn" | "neutral" | "err" }> = {
  in_sync: { label: "As The Kit Wrote It", tone: "ok" },
  hand_edited: { label: "Hand Edited", tone: "warn" },
  untracked: { label: "Not Written By The Kit", tone: "neutral" },
  missing: { label: "Missing", tone: "err" },
};

export function fileState(s: string): { label: string; tone: "ok" | "warn" | "neutral" | "err" } {
  return STATE[s as EpdgFile["state"]] ?? { label: s, tone: "neutral" };
}

/** stackFile is the file that holds a stack's rendered configuration (its path ends the same on every kit). */
export function stackFile(files: EpdgFile[], kind: "epdg" | "aaa"): EpdgFile | undefined {
  const tail = kind === "epdg" ? "/epdg/epdg.yaml" : "/aaa/aaa.config";
  return files.find((f) => f.kind === "stack" && f.path.endsWith(tail));
}

/** keptCount is how many files have a newer rendering waiting. */
export function keptCount(files: EpdgFile[]): number {
  return files.filter((f) => f.new_pending).length;
}

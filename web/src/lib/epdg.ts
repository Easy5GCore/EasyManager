// The ePDG's owned pages: calls to the node APIs through EasyManager
// (/api/v1/epdg/{node}/...) and the pure helpers the pages use (tested in epdg.test.ts).
import { ApiError, appHeaders } from "./api.ts";
import { normalizeEpdg } from "./epdgnorm.ts";

export type EpdgNode = "a" | "b";

/** KitProduct is a product built from a kit EasyManager forwards to node by node: the ePDG, the Wi-Fi gateway (EasyAGW). */
export type KitProduct = "epdg" | "agw";

/** epdgFetch calls an ePDG node's management API through EasyManager. JSON in, JSON out; a problem becomes an ApiError. */
export function epdgFetch<T>(node: EpdgNode, path: string, init?: { method?: string; body?: unknown; form?: FormData; text?: boolean }): Promise<T> {
  return kitFetch<T>("epdg", node, path, init);
}

/** kitFetch calls a kit node's management API through EasyManager (/api/v1/<product>/{node}/...); the kits share the
 * API's shape, so a read passes through the same typed normalizer. */
export async function kitFetch<T>(product: KitProduct, node: EpdgNode, path: string, init?: { method?: string; body?: unknown; form?: FormData; text?: boolean }): Promise<T> {
  const method = init?.method ?? "GET";
  const headers = new Headers({ Accept: init?.text ? "text/plain" : "application/json" });
  appHeaders(method, headers);
  let body: BodyInit | undefined;
  if (init?.form) body = init.form;
  else if (init?.body !== undefined) {
    headers.set("Content-Type", "application/json");
    body = JSON.stringify(init.body);
  }
  const r = await fetch(`/api/v1/${product}/${node}/${path.replace(/^\//, "")}`, { method, headers, body, credentials: "same-origin" });
  if (!r.ok) {
    let detail = r.statusText || `HTTP ${r.status}`;
    let code = "";
    try {
      const p = (await r.json()) as { detail?: string; code?: string };
      detail = p.detail || detail;
      code = p.code ?? "";
    } catch {
      /* not JSON */
    }
    throw new ApiError(r.status, detail, code);
  }
  if (init?.text) return (await r.text()) as T;
  const data: unknown = await r.json();
  // a read passes through its typed normalizer: a list is never null on a page
  return method === "GET" ? normalizeEpdg<T>(path, data) : (data as T);
}

/** epdgDownload runs a POST that answers a file and hands it to the browser; it returns the file's name and sha256. */
export function epdgDownload(node: EpdgNode, path: string, body: unknown): Promise<{ name: string; sha256: string; bytes: number }> {
  return kitDownload("epdg", node, path, body);
}

/** kitDownload is epdgDownload for any kit product. */
export async function kitDownload(product: KitProduct, node: EpdgNode, path: string, body: unknown): Promise<{ name: string; sha256: string; bytes: number }> {
  const headers = new Headers({ "Content-Type": "application/json" });
  appHeaders("POST", headers);
  const r = await fetch(`/api/v1/${product}/${node}/${path.replace(/^\//, "")}`, { method: "POST", headers, body: JSON.stringify(body), credentials: "same-origin" });
  if (!r.ok) {
    let detail = r.statusText;
    try {
      detail = ((await r.json()) as { detail?: string }).detail || detail;
    } catch {
      /* not JSON */
    }
    throw new ApiError(r.status, detail);
  }
  const blob = await r.blob();
  const name = /filename="([^"]+)"/.exec(r.headers.get("Content-Disposition") ?? "")?.[1] ?? `${product === "agw" ? "easyagw" : "epdg"}-backup.age`;
  const a = document.createElement("a");
  a.href = URL.createObjectURL(blob);
  a.download = name;
  a.click();
  URL.revokeObjectURL(a.href);
  return { name, sha256: r.headers.get("X-Backup-SHA256") ?? "", bytes: blob.size };
}

export interface SettingsField {
  key: string;
  group: string;
  kind: string;
  label: string;
  help: string;
  required: boolean;
  per_node: boolean;
  network: boolean;
  secret: boolean;
  enum?: string[];
  default?: string;
}

/** groupFields lists the settings groups in the file's order, each with its fields. */
export function groupFields(fields: SettingsField[]): { group: string; fields: SettingsField[] }[] {
  const out: { group: string; fields: SettingsField[] }[] = [];
  for (const f of fields) {
    let g = out.find((x) => x.group === f.group);
    if (!g) out.push((g = { group: f.group, fields: [] }));
    g.fields.push(f);
  }
  return out;
}

export const GROUP_TITLES: Record<string, string> = {
  service: "Service Addresses",
  plmn: "Home PLMN",
  "data plane": "Data Plane",
  network: "Host Network",
  pair: "HA Pair",
};

/** changedValues is what differs between the node's values and the form's (empty: nothing to save). */
export function changedValues(orig: Record<string, string>, edit: Record<string, string>): Record<string, string> {
  const out: Record<string, string> = {};
  for (const k of Object.keys(edit)) if ((orig[k] ?? "") !== (edit[k] ?? "")) out[k] = edit[k] ?? "";
  return out;
}

/** touchesNetwork: a changed key that changes the host's network (applying it arms the confirm). */
export function touchesNetwork(fields: SettingsField[], changed: Record<string, string>): boolean {
  return Object.keys(changed).some((k) => fields.find((f) => f.key === k)?.network);
}

export interface OwnedNodeLike {
  letter: string;
  owned: boolean;
  record_ok?: boolean;
}

/** epdgChip is the sidebar chip of the ePDG: Owned green, Partly Owned amber, Through Core blue. */
export function epdgChip(o: { state: string; nodes?: OwnedNodeLike[] | null } | undefined): { text: string; tone: "ok" | "warn" | "info" } {
  if (o?.state === "owned") return { text: "Owned", tone: "ok" };
  if (o?.state === "partly_owned") return { text: "Partly Owned", tone: "warn" };
  return { text: "Through Core", tone: "info" };
}

/** ownedLetters are the ePDG nodes EasyManager holds, a before b. */
export function ownedLetters(o: { nodes?: OwnedNodeLike[] | null } | undefined): EpdgNode[] {
  return (o?.nodes ?? []).filter((n) => n.owned && (n.letter === "a" || n.letter === "b")).map((n) => n.letter as EpdgNode);
}

/** secondsLeft is the confirm window's rest. */
export function secondsLeft(p: { seconds_left?: number } | null | undefined): number {
  return Math.max(0, p?.seconds_left ?? 0);
}

/** looksLikeCommit: a full commit id the upgrade pins a ref to. */
export function looksLikeCommit(s: string): boolean {
  return /^[0-9a-f]{40}$/.test(s.trim());
}

/** kitCommitShort shows a commit the way git does. */
export function kitCommitShort(c: string | undefined): string {
  return c ? c.slice(0, 12) : "—";
}

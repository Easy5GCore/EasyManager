// The Upgrades page: what a product's row says and whether its upgrade can start. Pure (tested in upgrades.test.ts).

export interface UpNode {
  node: string;
  role?: string;
  version?: string;
  error?: string;
}

export interface UpLoad {
  sessions: number;
  calls: number;
  known: boolean;
  note?: string;
}

export interface UpProduct {
  product: string;
  name: string;
  owned: boolean;
  single: boolean;
  nodes: UpNode[];
  load: UpLoad;
  warning: string;
  releases: string[];
}

export interface UpRelease {
  id: string;
  product: string;
  version: string;
}

export interface UpOffer {
  can: boolean;
  /** Why not, or what pressing the button does. */
  why: string;
}

/** The release id's version: ids are "<kind>-<version>". */
export function versionOf(id: string): string {
  const i = id.indexOf("-");
  return i < 0 ? id : id.slice(i + 1);
}

/** upgradeOffer: whether the chosen release can be started on the product right now. */
export function upgradeOffer(p: UpProduct, release: string | undefined, canControl: boolean, running: boolean): UpOffer {
  if (running) return { can: false, why: "An upgrade is running." };
  if (!canControl) return { can: false, why: "Upgrading needs the cluster control permission." };
  if (!p.owned) return { can: false, why: `EasyManager does not own ${p.name} yet: adopt and own it first.` };
  if (!release) return { can: false, why: `Upload or pick a ${p.name} release first.` };
  const bad = p.nodes.find((n) => n.error);
  if (bad) return { can: false, why: `Node ${bad.node.toUpperCase()} cannot be read: ${bad.error}` };
  const want = versionOf(release);
  if (p.nodes.length > 0 && p.nodes.every((n) => n.version === want)) return { can: false, why: "Every node runs this release already." };
  return { can: true, why: p.single ? `Upgrade the node in place to ${want}.` : `Upgrade both nodes to ${want}, the standby first.` };
}

/** loadText: the live service in words (the quiet-moment check). */
export function loadText(l: UpLoad, product: string): string {
  if (!l.known) return "Not known";
  const what = product === "core" ? "sessions" : product === "epdg" ? "tunnels" : "registrations";
  const parts = [`${l.sessions} ${what}`];
  if (l.calls > 0) parts.push(`${l.calls} ${l.calls === 1 ? "call" : "calls"}`);
  return parts.join(", ");
}

/** isQuiet: nothing is attached now (an upgrade can go ahead without a warning). */
export function isQuiet(l: UpLoad): boolean {
  return l.known && l.sessions === 0 && l.calls === 0;
}

/** confirmText: what the confirm says about the live service. */
export function confirmText(p: UpProduct): string {
  const l = p.load;
  const now = !l.known ? "The live load cannot be read." : isQuiet(l) ? "Nothing is attached now." : `${loadText(l, p.product)} ${l.sessions + l.calls === 1 ? "is" : "are"} up now.`;
  return `${p.warning}. ${now}`;
}

/** Releases of the product, newest first as the API lists them. */
export function releasesOf(all: UpRelease[], product: string): UpRelease[] {
  return all.filter((r) => r.product === product);
}

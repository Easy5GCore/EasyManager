// The single console (design section 10): each product's own pages shown in
// EasyManager's shell through its proxy (/p/<product>), with the product's
// nav tree read from its manifest. Pure (tested in console.test.ts).

export type ProductKey = "core" | "ims" | "dns" | "epdg";
export type NavScope = "pair" | "node";

/** The three products with a node UI, in sidebar order. */
export const CONSOLE_PRODUCTS: { key: ProductKey; title: string; owner: "core" | "ims"; kind: "core" | "ims" | "dns" }[] = [
  { key: "core", title: "Packet Core", owner: "core", kind: "core" },
  { key: "ims", title: "IMS", owner: "ims", kind: "ims" },
  { key: "dns", title: "DNS", owner: "core", kind: "dns" },
];

/** NavItem is one entry of a product's nav manifest (GET /api/v1/ui/nav). */
export interface NavItem {
  path: string;
  label: string;
  icon?: string;
  permission?: string;
  scope?: NavScope;
  /** An EasyManager route this item opens instead of /c/<product><path> (the ePDG's Related items). */
  to?: string;
  /** false: the product says this user's role lacks it. */
  allowed?: boolean;
  children?: NavItem[];
}

export interface NavSection {
  id: string;
  title: string;
  items: NavItem[];
}

export interface NavManifest {
  product: string;
  sections: NavSection[];
}

/** isManifest accepts the product's answer when its shape is what EasyManager reads. */
export function parseManifest(x: unknown): NavManifest | null {
  if (!x || typeof x !== "object") return null;
  const m = x as { product?: unknown; sections?: unknown };
  if (typeof m.product !== "string" || !Array.isArray(m.sections)) return null;
  const item = (i: unknown): NavItem | null => {
    if (!i || typeof i !== "object") return null;
    const r = i as Record<string, unknown>;
    if (typeof r.path !== "string" || typeof r.label !== "string") return null;
    const kids = Array.isArray(r.children) ? r.children.map(item).filter((k): k is NavItem => !!k) : undefined;
    // A group with no page of its own (path "") is kept only for its children.
    if (r.path === "" ? !kids?.length : !safePath(r.path)) return null;
    return {
      path: r.path,
      label: r.label,
      icon: typeof r.icon === "string" ? r.icon : undefined,
      permission: typeof r.permission === "string" ? r.permission : undefined,
      scope: r.scope === "node" ? "node" : "pair",
      allowed: r.allowed === false ? false : undefined,
      children: kids,
    };
  };
  const sections = m.sections
    .map((s): NavSection | null => {
      if (!s || typeof s !== "object") return null;
      const r = s as Record<string, unknown>;
      if (typeof r.id !== "string" || typeof r.title !== "string" || !Array.isArray(r.items)) return null;
      return { id: r.id, title: r.title, items: r.items.map(item).filter((i): i is NavItem => !!i) };
    })
    .filter((s): s is NavSection => !!s);
  return { product: m.product, sections };
}

/** roleCan: whether a product role may see an item that needs a permission. The product enforces its own permissions; this only hides what the mapped role plainly lacks (a viewer: nothing that writes, controls or manages; an operator: nothing that manages). */
export function roleCan(role: string, permission: string | undefined): boolean {
  if (!permission || role === "admin") return true;
  if (/\.(write|manage|control|admin)$/.test(permission)) return role === "operator" ? !/\.manage$/.test(permission) && !/\.admin$/.test(permission) : false;
  return true;
}

/** filterManifest hides the items the user's mapped role lacks, and sections left empty. */
export function filterManifest(m: NavManifest | null | undefined, role: string): NavSection[] {
  if (!m) return [];
  const keep = (i: NavItem): NavItem | null => {
    if (i.allowed === false || !roleCan(role, i.permission)) return null;
    const kids = i.children?.map(keep).filter((k): k is NavItem => !!k);
    if (i.children && !kids?.length && !i.path) return null;
    return { ...i, children: kids };
  };
  return m.sections.map((s) => ({ ...s, items: s.items.map(keep).filter((i): i is NavItem => !!i) })).filter((s) => s.items.length > 0);
}

/** flatItems lists every item, children after their parent. */
export function flatItems(sections: NavSection[]): NavItem[] {
  const out: NavItem[] = [];
  const walk = (i: NavItem) => {
    out.push(i);
    i.children?.forEach(walk);
  };
  sections.forEach((s) => s.items.forEach(walk));
  return out;
}

/** itemTarget is the page an item opens: its own, or for a group with no page (path "") its first child's. */
export function itemTarget(i: NavItem): string | undefined {
  if (i.path) return i.path;
  for (const c of i.children ?? []) {
    const t = itemTarget(c);
    if (t) return t;
  }
  return undefined;
}

/** holds says whether item i is x or has x among its children, at any depth. */
export function holds(i: NavItem, x: NavItem | undefined): boolean {
  return !!x && (i === x || (i.children ?? []).some((c) => holds(c, x)));
}

const bare = (p: string) => p.split(/[?#]/)[0] || "/";

const queryOf = (p: string) => new URLSearchParams(p.includes("?") ? p.slice(p.indexOf("?") + 1).split("#")[0] : "");

/**
 * itemFor is the item a product path belongs to. An item matches when its bare path is the path or a parent of it and
 * every query parameter its own path carries (a page's section: /system?tab=tls) is in the path with the same value.
 * Among matches: the longest bare path, then the most matching query parameters, then the deeper item (a child over
 * its parent). So "/system" is the first child (bare path), "/system?tab=tls" the TLS child, and an unknown tab the
 * first child too. A product that sends paths without a query still lands on the page's first child.
 */
export function itemFor(sections: NavSection[], path: string): NavItem | undefined {
  const p = bare(path);
  const want = queryOf(path);
  let best: NavItem | undefined;
  let bestKey: [number, number, number] = [-1, -1, -1];
  const walk = (i: NavItem, depth: number) => {
    if (i.path !== "") {
      const ip = bare(i.path);
      if (ip === p || (ip !== "/" && p.startsWith(ip + "/"))) {
        const q = queryOf(i.path);
        let ok = true;
        let n = 0;
        q.forEach((v, k) => {
          if (want.get(k) === v) n++;
          else ok = false;
        });
        if (ok) {
          const key: [number, number, number] = [ip.length, n, depth];
          if (key[0] > bestKey[0] || (key[0] === bestKey[0] && (key[1] > bestKey[1] || (key[1] === bestKey[1] && key[2] > bestKey[2])))) {
            best = i;
            bestKey = key;
          }
        }
      }
    }
    i.children?.forEach((c) => walk(c, depth + 1));
  };
  sections.forEach((s) => s.items.forEach((i) => walk(i, 0)));
  return best;
}

/** crumbFor is the breadcrumb's items for the active item: the page (its parent, when the item is a section child) then the item. */
export function crumbFor(sections: NavSection[], item: NavItem | undefined): NavItem[] {
  if (!item) return [];
  const chain = (list: NavItem[], trail: NavItem[]): NavItem[] | undefined => {
    for (const i of list) {
      const t = [...trail, i];
      if (i === item) return t;
      const r = i.children && chain(i.children, t);
      if (r) return r;
    }
    return undefined;
  };
  for (const s of sections) {
    const c = chain(s.items, []);
    if (c) return c.filter((i) => i.path !== "" || i === item);
  }
  return [item];
}

/** coversParent: a parent whose own path is its first child's path is the same row as that child: only the child shows as current. */
export function coversParent(i: NavItem): boolean {
  const c = i.children?.[0];
  return !!c && i.path !== "" && c.path === i.path;
}

/** sectionFor is the section holding the item for a path. */
export function sectionFor(sections: NavSection[], path: string): NavSection | undefined {
  const it = itemFor(sections, path);
  return it ? sections.find((s) => flatItems([{ ...s, items: s.items }]).includes(it)) : undefined;
}

/** safePath accepts a path on the product: absolute, no scheme, no host, no control characters. */
export function safePath(p: string): boolean {
  return p.startsWith("/") && !p.startsWith("//") && !/[\\\s\u0000-\u001f]/.test(p) && !p.includes("://") && p.length <= 512;
}

/** consoleTo is EasyManager's route for a product path: /c/<product><path>. */
export function consoleTo(product: string, path: string): string {
  return `/c/${product}${path === "/" ? "" : path}`;
}

/** productPathOf reads the product path out of an EasyManager pathname (/c/ims/wifi -> /wifi) and drops EasyManager's own ?node. */
export function productPathOf(pathname: string, search: string): { product: string; path: string; node: "a" | "b" | "" } | null {
  const m = /^\/c\/([a-z0-9-]+)(\/.*)?$/.exec(pathname);
  if (!m) return null;
  const q = new URLSearchParams(search.startsWith("?") ? search : search ? `?${search}` : "");
  const node = q.get("node");
  q.delete("node");
  const qs = q.toString();
  return { product: m[1], path: (m[2] ?? "/") + (qs ? `?${qs}` : ""), node: node === "a" || node === "b" ? node : "" };
}

/** nodeSeg is the proxy segment: the product, or product-a / product-b. */
export function nodeSeg(product: string, node: "a" | "b" | ""): string {
  return node ? `${product}-${node}` : product;
}

/** proxySrc is the iframe address of a product path. */
export function proxySrc(product: string, node: "a" | "b" | "", path: string): string {
  return `/p/${nodeSeg(product, node)}${path === "" ? "/" : path}`;
}

/** The product's messages to EasyManager. */
export interface ProductMessage {
  type: "ready" | "route" | "auth";
  path: string;
  title: string;
}

/**
 * parseProductMessage reads a message from the framed product: only from this
 * origin and from the product's frame, only the three known types, a path on
 * the product, and a bounded title. Anything else is nothing.
 */
export function parseProductMessage(ev: { origin: string; source: unknown; data: unknown }, selfOrigin: string, frame: unknown): ProductMessage | null {
  if (ev.origin !== selfOrigin || !frame || ev.source !== frame) return null;
  const d = ev.data as Record<string, unknown> | null;
  if (!d || typeof d !== "object" || d.source !== "easy-app") return null;
  if (d.type !== "ready" && d.type !== "route" && d.type !== "auth") return null;
  const path = typeof d.path === "string" ? d.path : "/";
  if (d.type === "route" && !safePath(path)) return null;
  const title = typeof d.title === "string" ? d.title.slice(0, 200) : "";
  return { type: d.type, path: safePath(path) ? path : "/", title };
}

/** navigateMessage is what EasyManager tells the product to open. */
export function navigateMessage(path: string): { source: "easymanager"; type: "navigate"; path: string } {
  return { source: "easymanager", type: "navigate", path: safePath(path) ? path : "/" };
}

/** pageTitle is the browser tab's title for a product page. */
export function pageTitle(productTitle: string, pageTitle: string): string {
  const t = pageTitle.replace(/\s*[-|·]\s*Easy[A-Za-z0-9]+\s*$/, "").trim();
  return t ? `${t} - ${productTitle} - EasyManager` : `${productTitle} - EasyManager`;
}

/** ownedFor: whether EasyManager may open a product (EasyDNS: its own owner token, else the core's relay). */
export function ownedFor(ownership: { product: string; state: string }[] | null | undefined, key: ProductKey): boolean {
  const need = key === "dns" ? ["dns", "core"] : [key];
  return (ownership ?? []).some((o) => need.includes(o.product) && o.state === "owned");
}

/** mappedRole is the product role an EasyManager user's roles map to (the server's rule: admin, operator, else viewer). */
export function mappedRole(roles: readonly string[] | null | undefined): "admin" | "operator" | "viewer" {
  let best: "admin" | "operator" | "viewer" = "viewer";
  for (const r of roles ?? []) {
    if (r === "admin") return "admin";
    if (r === "operator") best = "operator";
  }
  return best;
}

interface PairLike {
  kind: string;
  nodes?: { letter: string; role: string }[] | null;
}

/** nodeRoleOf is a node's role in the stored pair ("" when not known). */
export function nodeRoleOf(pairs: PairLike[] | null | undefined, kind: string, letter: string): string {
  return (pairs ?? []).find((p) => p.kind === kind)?.nodes?.find((n) => n.letter === letter)?.role ?? "";
}

/** nodeOptions are the Node A / Node B switch's options: a standby says so, because it serves no pages. */
export function nodeOptions(pairs: PairLike[] | null | undefined, kind: string): { value: "a" | "b"; label: string }[] {
  return (["a", "b"] as const).map((l) => ({ value: l, label: `Node ${l.toUpperCase()}${nodeRoleOf(pairs, kind, l) === "standby" ? " (Standby)" : ""}` }));
}

/** standbyText is what the card says instead of a standby node's page. */
export function standbyText(letter: string): string {
  return `Node ${letter.toUpperCase()} is the standby. A standby serves no product pages of its own: EasyManager shows its status, services, time, host name and certificate here and can reboot it. The active node's pages show the pair (High Availability, Health), and Make Active switches the pair over.`;
}

/** The main sidebar's subsystem entries: one each, with an ownership chip, linking to the console. */
export interface SubsystemEntry {
  key: "core" | "ims" | "dns" | "epdg";
  title: string;
  to: string;
  chip: { text: string; tone: "ok" | "neutral" | "info" | "warn" };
}

export function subsystemEntries(ownership: { product: string; state: string }[] | null | undefined): SubsystemEntry[] {
  const epdg = (ownership ?? []).find((o) => o.product === "epdg");
  const epdgChip: SubsystemEntry["chip"] =
    epdg?.state === "owned" ? { text: "Owned", tone: "ok" } : epdg?.state === "partly_owned" ? { text: "Partly Owned", tone: "warn" } : { text: "Through Core", tone: "info" };
  const owned = (k: "core" | "ims" | "dns") => (ownership ?? []).some((o) => o.product === k && o.state === "owned");
  const chip = (ok: boolean): SubsystemEntry["chip"] => (ok ? { text: "Owned", tone: "ok" } : { text: "Not Owned", tone: "neutral" });
  return [
    { key: "core", title: "Packet Core", to: "/c/core", chip: chip(owned("core")) },
    { key: "ims", title: "IMS", to: "/c/ims", chip: chip(owned("ims")) },
    // EasyDNS: Owned once EasyManager claimed it; until then the core's relay opens it.
    { key: "dns", title: "DNS", to: "/c/dns", chip: owned("dns") ? chip(true) : owned("core") ? { text: "Through Core", tone: "info" } : chip(false) },
    { key: "epdg", title: "ePDG", to: "/c/epdg", chip: epdgChip },
  ];
}

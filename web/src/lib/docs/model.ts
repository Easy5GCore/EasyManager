// The documentation model: pages and sections from web/src/docs, heading
// anchors, the plain text the search indexes, and the lookups that link the
// rest of the GUI to the pages (settings keys, app routes). Pure, so the
// tests run it under Node.

import {
  pageMeta,
  parseFrontMatter,
  sectionMeta,
  type PageMeta,
  type SectionMeta,
} from "./frontmatter.ts";

export type Heading = { depth: number; text: string; id: string };

export type DocPage = PageMeta & {
  section: string;
  slug: string;
  /** "/docs/<section>/<slug>" */
  path: string;
  body: string;
  headings: Heading[];
};

export type DocSection = SectionMeta & { id: string; pages: DocPage[] };

export type DocSite = {
  sections: DocSection[];
  /** All pages in reading order (section order, then page order). */
  pages: DocPage[];
  byPath: Map<string, DocPage>;
};

/* ---------- Anchors ---------- */

/** The anchor id of a heading text (GitHub style, whitespace runs to "-"). */
export function slugify(text: string): string {
  return text
    .toLowerCase()
    .trim()
    .replace(/[^\p{L}\p{N}\s_-]/gu, "")
    .replace(/\s+/g, "-");
}

/** Hands out unique anchor ids within one page: "a", "a-1", "a-2". */
export function slugger() {
  const seen = new Map<string, number>();
  return (text: string) => {
    const base = slugify(text) || "section";
    const n = seen.get(base);
    seen.set(base, (n ?? -1) + 1);
    return n === undefined ? base : `${base}-${n + 1}`;
  };
}

/** Inline markdown to plain text: code spans, links, emphasis, HTML. */
export function plainInline(md: string): string {
  return md
    .replace(/<!--[\s\S]*?-->/g, "")
    .replace(/!\[([^\]]*)\]\([^)]*\)/g, "$1")
    .replace(/\[([^\]]*)\]\([^)]*\)/g, "$1")
    .replace(/`+([^`]*)`+/g, "$1")
    .replace(/<[^>]+>/g, "")
    .replace(/(\*\*|__)(?=\S)([\s\S]*?\S)\1/g, "$2")
    .replace(/(^|[^\w*])\*(?=\S)([^*]*?\S)\*(?!\w)/g, "$1$2")
    .replace(/(^|[^\w])_(?=\S)([^_]*?\S)_(?!\w)/g, "$1$2")
    .replace(/~~([^~]+)~~/g, "$1")
    .trim();
}

const FENCE_OPEN = /^\s{0,3}(`{3,}|~{3,})/;

/** Lines of a markdown body with fenced code marked. */
function lines(body: string): { text: string; code: boolean; fence: boolean }[] {
  const out: { text: string; code: boolean; fence: boolean }[] = [];
  let fence: string | null = null;
  for (const text of body.split(/\r?\n/)) {
    const m = FENCE_OPEN.exec(text);
    if (fence) {
      if (m && m[1][0] === fence[0] && m[1].length >= fence.length && !text.trim().slice(m[1].length).trim()) {
        fence = null;
        out.push({ text, code: false, fence: true });
      } else {
        out.push({ text, code: true, fence: false });
      }
    } else if (m) {
      fence = m[1];
      out.push({ text, code: false, fence: true });
    } else {
      out.push({ text, code: false, fence: false });
    }
  }
  return out;
}

const ATX = /^\s{0,3}(#{1,6})\s+(.*?)(?:\s+#+)?\s*$/;
const TABLE_RULE = /^\s*\|?\s*:?-{3,}:?\s*(\|\s*:?-{3,}:?\s*)*\|?\s*$/;

/** The headings of a body, with the anchors the viewer gives them. */
export function extractHeadings(body: string): Heading[] {
  const slug = slugger();
  const out: Heading[] = [];
  for (const l of lines(stripComments(body))) {
    if (l.code || l.fence) continue;
    const m = ATX.exec(l.text);
    if (!m) continue;
    const text = plainInline(m[2]);
    out.push({ depth: m[1].length, text, id: slug(text) });
  }
  return out;
}

/** Removes HTML comments (the "verify" notes) outside code. */
export function stripComments(body: string): string {
  return body.replace(/<!--[\s\S]*?-->/g, "");
}

/** A piece of a page for the search: the text under one heading. */
export type TextSection = { heading?: Heading; text: string };

/** The body as plain text, split at its headings. */
export function textSections(body: string): TextSection[] {
  const heads = extractHeadings(body);
  const out: TextSection[] = [{ text: "" }];
  let h = 0;
  let lastAdded = "";
  for (const l of lines(stripComments(body))) {
    if (l.fence) continue;
    if (!l.code && l.text.includes("|") && TABLE_RULE.test(l.text)) {
      // The table's header row says little on its own: drop it.
      const cur = out[out.length - 1];
      if (lastAdded && cur.text.endsWith(lastAdded)) {
        cur.text = cur.text.slice(0, cur.text.length - lastAdded.length).trimEnd();
      }
      lastAdded = "";
      continue;
    }
    if (!l.code && ATX.test(l.text)) {
      out.push({ heading: heads[h++], text: "" });
      continue;
    }
    const t = l.code
      ? l.text
      : plainInline(
          l.text
            .replace(/^\s{0,3}>\s?/, "")
            .replace(/^\s*\[!(NOTE|TIP|IMPORTANT|WARNING|CAUTION)\]\s*/i, "")
            .replace(/^\s*([-*+]|\d+\.)\s+(\[[ xX]\]\s+)?/, "")
            .replace(/\|/g, " "),
        );
    const clean = (l.code ? t : t.replace(/\s+/g, " ")).trim();
    lastAdded = clean;
    if (clean) out[out.length - 1].text += (out[out.length - 1].text ? " " : "") + clean;
  }
  return out.filter((s, i) => i > 0 || s.text);
}

/* ---------- Site ---------- */

/** "…/docs/network/routing.md" to ["network", "routing"]. */
export function splitDocPath(file: string): [string, string] | null {
  const m = /(?:^|\/)docs\/([^/]+)\/([^/]+)\.md$/.exec(file.replace(/\\/g, "/"));
  return m ? [m[1], m[2]] : null;
}

/**
 * Builds the site from the raw files, keyed by path (as import.meta.glob
 * gives them): "<section>/_section.md" for the sections, the rest pages.
 */
export function buildSite(files: Record<string, string>): DocSite {
  const sections = new Map<string, DocSection>();
  const section = (id: string) => {
    let s = sections.get(id);
    if (!s) {
      s = { ...sectionMeta({}, id), id, pages: [] };
      sections.set(id, s);
    }
    return s;
  };
  for (const [file, raw] of Object.entries(files)) {
    const parts = splitDocPath(file);
    if (!parts) continue;
    const [sec, slug] = parts;
    const { data, body } = parseFrontMatter(raw);
    if (slug === "_section") {
      Object.assign(section(sec), sectionMeta(data, sec));
      continue;
    }
    if (slug.startsWith("_") || slug.toUpperCase() === "README") continue;
    section(sec).pages.push({
      ...pageMeta(data),
      section: sec,
      slug,
      path: `/docs/${sec}/${slug}`,
      body,
      headings: extractHeadings(body),
    });
  }
  const ordered = [...sections.values()]
    .filter((s) => s.pages.length > 0)
    .sort((a, b) => a.order - b.order || a.id.localeCompare(b.id));
  for (const s of ordered) {
    s.pages.sort((a, b) => a.order - b.order || a.title.localeCompare(b.title));
  }
  const pages = ordered.flatMap((s) => s.pages);
  return {
    sections: ordered,
    pages,
    byPath: new Map(pages.map((p) => [p.path, p])),
  };
}

/** The file name an image link points at ("img/x.svg", "../img/x.svg"). */
export function imageName(src: string): string | null {
  const m = /(?:^|\/)img\/([^/?#]+\.svg)$/.exec(src.trim());
  return m ? m[1] : null;
}

/* ---------- Lookups from the rest of the GUI ---------- */

/** The light index entry the GUI needs to link to a page. */
export type DocRef = {
  path: string;
  title: string;
  section: string;
  order: number;
  sectionOrder?: number;
  settings: string[];
  routes: string[];
};

const SEP = /[:./_-]/;

/**
 * How well a settings glob matches a key: 0 for no match, otherwise the
 * number of literal characters, so the most specific page wins. A glob is a
 * key ("define:WITH_IPSEC"), a key prefix ending at a separator
 * ("yaml:global.scrape" matches "yaml:global.scrape.interval"),
 * or a pattern where "*" stands for any characters ("ini:transport-*").
 */
export function settingMatch(glob: string, key: string): number {
  const g = glob.trim();
  if (!g) return 0;
  const k = key.trim();
  if (g.includes("*")) {
    const re = new RegExp(
      "^" + g.split("*").map(escapeRe).join(".*") + "$",
      "i",
    );
    return re.test(k) ? g.replace(/\*/g, "").length : 0;
  }
  if (g.toLowerCase() === k.toLowerCase()) return g.length + 1;
  if (
    k.toLowerCase().startsWith(g.toLowerCase()) &&
    (SEP.test(g[g.length - 1]) || SEP.test(k[g.length]))
  ) {
    return g.length;
  }
  return 0;
}

const escapeRe = (s: string) => s.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");

/** The pages that explain a setting key, the most specific first. */
export function docsForSetting<T extends DocRef>(refs: T[], key: string): T[] {
  return rankBy(refs, (r) => Math.max(0, ...r.settings.map((g) => settingMatch(g, key))));
}

/**
 * How well a page's route matches an app path: an exact path, or a pattern
 * with "$param" segments or a trailing "*". 0 for no match.
 */
export function routeMatch(pattern: string, path: string): number {
  const norm = (p: string) => p.replace(/\/+$/, "") || "/";
  const pat = norm(pattern.trim());
  const cur = norm(path.split(/[?#]/)[0]);
  if (pat === cur) return 1000 + pat.length;
  const ps = pat.split("/");
  const cs = cur.split("/");
  let score = 0;
  for (let i = 0; i < ps.length; i++) {
    const p = ps[i];
    if (p === "*" && i === ps.length - 1) return cs.length >= ps.length ? score + 1 : 0;
    if (i >= cs.length) return 0;
    if (p.startsWith("$")) {
      if (!cs[i]) return 0;
      score += 2;
    } else if (p === cs[i]) {
      score += 10;
    } else {
      return 0;
    }
  }
  return ps.length === cs.length ? score : 0;
}

/** The pages that explain an app route, the most specific first. */
export function docsForRoute<T extends DocRef>(refs: T[], path: string): T[] {
  return rankBy(refs, (r) => Math.max(0, ...r.routes.map((p) => routeMatch(p, path))));
}

function rankBy<T extends DocRef>(refs: T[], score: (r: T) => number): T[] {
  return refs
    .map((r) => ({ r, s: score(r) }))
    .filter((x) => x.s > 0)
    .sort(
      (a, b) =>
        b.s - a.s ||
        (a.r.sectionOrder ?? 0) - (b.r.sectionOrder ?? 0) ||
        a.r.order - b.r.order ||
        a.r.path.localeCompare(b.r.path),
    )
    .map((x) => x.r);
}

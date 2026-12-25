// Run: npm --prefix web test   (node --test; Node strips the TS types)
import { test } from "node:test";
import assert from "node:assert/strict";
import { readdirSync, readFileSync, existsSync } from "node:fs";
import { fromMarkdown } from "mdast-util-from-markdown";
import { parseFrontMatter, pageMeta } from "./frontmatter.ts";
import {
  buildSite,
  docsForRoute,
  docsForSetting,
  extractHeadings,
  imageName,
  routeMatch,
  settingMatch,
  slugger,
  textSections,
  type DocRef,
} from "./model.ts";
import { buildIndex, search, terms } from "./search.ts";
import { highlight } from "./highlight.ts";
import { DOC_ICONS } from "./icon-names.ts";
import { headingText } from "../../components/docs/remark.ts";

/* ---------- Front matter ---------- */

test("front matter: scalars, quotes, inline and block lists, comments", () => {
  const raw = [
    "---",
    "title: Zone transfers and security",
    'summary: "TSIG, ACLs: and notify" # a comment',
    "order: 2",
    "settings: [options:allow-transfer, \"options:transfer-*\", 'ini:a, b']",
    "routes: [/network]",
    "tags:",
    "  - tsig",
    "  - axfr # trailing",
    "empty:",
    "---",
    "# Body",
    "",
    "Text.",
  ].join("\r\n");
  const { data, body } = parseFrontMatter(raw);
  assert.equal(data.title, "Zone transfers and security");
  assert.equal(data.summary, "TSIG, ACLs: and notify");
  assert.equal(data.order, 2);
  assert.deepEqual(data.settings, ["options:allow-transfer", "options:transfer-*", "ini:a, b"]);
  assert.deepEqual(data.routes, ["/network"]);
  assert.deepEqual(data.tags, ["tsig", "axfr"]);
  assert.equal(data.empty, "");
  assert.ok(body.startsWith("# Body"));
  const m = pageMeta(data);
  assert.equal(m.order, 2);
  assert.deepEqual(m.routes, ["/network"]);
});

test("front matter: absent, and defaults", () => {
  const { data, body } = parseFrontMatter("# Just markdown\n");
  assert.deepEqual(data, {});
  assert.equal(body, "# Just markdown\n");
  const m = pageMeta({ title: "T" });
  assert.equal(m.order, 1000);
  assert.deepEqual(m.settings, []);
  assert.deepEqual(m.tags, []);
});

/* ---------- Headings and text ---------- */

test("headings: anchors, duplicates, inline markup, code fences skipped", () => {
  const body = [
    "## The `allow-transfer` option",
    "```sh",
    "## not a heading",
    "```",
    "### OSPF vs BGP: which one?",
    "## The `allow-transfer` option",
    "## [Linked](/docs/network/routing) **bold**",
  ].join("\n");
  const hs = extractHeadings(body);
  assert.deepEqual(
    hs.map((h) => h.id),
    ["the-allow-transfer-option", "ospf-vs-bgp-which-one", "the-allow-transfer-option-1", "linked-bold"],
  );
  assert.equal(hs[1].depth, 3);
});

test("text sections: split at headings, callout markers and comments dropped", () => {
  const secs = textSections(
    "Intro text.\n\n## First\n\n> [!NOTE]\n> Hidden <!-- verify: x --> note.\n\n| a | b |\n|---|---|\n| 1 | 2 |\n",
  );
  assert.equal(secs[0].text, "Intro text.");
  assert.equal(secs[1].heading?.id, "first");
  assert.equal(secs[1].text, "Hidden note. 1 2");
});

/* ---------- Search ---------- */

const page = (section: string, slug: string, fm: string, body: string) => [
  `docs/${section}/${slug}.md`,
  `---\n${fm}\n---\n${body}`,
];

const sample = buildSite(
  Object.fromEntries([
    ["docs/a/_section.md", "---\ntitle: A\norder: 1\n---\n"],
    ["docs/b/_section.md", "---\ntitle: B\norder: 2\n---\n"],
    page("a", "transfers", "title: Zone transfers and TSIG\nsummary: Protecting AXFR.\norder: 1\ntags: [hmac]", "Intro.\n\n## Ports\n\nSecondaries are allowed with `allow-transfer`.\n"),
    page("a", "queries", "title: Queries and recursion\norder: 2", "Clients ask the resolver.\n\n## Security\n\nTSIG covers transfers only; queries are not protected by tsig.\n"),
    page("b", "records", "title: Records\norder: 1\ntags: [naptr]", "Records.\n\n## SRV and NAPTR\n\nThe zone has SRV records.\n"),
  ]),
);
const index = buildIndex(sample.pages);

test("search: a title match outranks a text match", () => {
  const r = search(index, "tsig");
  assert.deepEqual(r.map((x) => x.page.slug), ["transfers", "queries"]);
  assert.equal(r[0].href, "/docs/a/transfers");
});

test("search: every word must match; results link to the matching heading", () => {
  const r = search(index, "queries protected");
  assert.equal(r.length, 1);
  assert.equal(r[0].page.slug, "queries");
  assert.equal(r[0].href, "/docs/a/queries#security");
  assert.ok(r[0].marks.length >= 2);
  const [a, b] = r[0].marks[0];
  assert.match(r[0].snippet.slice(a, b).toLowerCase(), /queries|protected/);
});

test("search: tags, setting keys and no match", () => {
  assert.equal(search(index, "naptr")[0].page.slug, "records");
  assert.equal(search(index, "hmac")[0].page.slug, "transfers");
  assert.equal(search(index, "allow-transfer")[0].href, "/docs/a/transfers#ports");
  assert.deepEqual(search(index, "nothing-like-this"), []);
  assert.deepEqual(terms(' "OSPF,  BGP" '), ["ospf", "bgp"]);
});

test("site: sections and pages ordered, prev/next order", () => {
  assert.deepEqual(sample.sections.map((s) => s.id), ["a", "b"]);
  assert.deepEqual(sample.pages.map((p) => p.slug), ["transfers", "queries", "records"]);
});

/* ---------- Settings and routes ---------- */

test("settings globs: exact, wildcard, prefix at a separator", () => {
  assert.ok(settingMatch("options:allow-transfer", "options:allow-transfer") > 0);
  assert.ok(settingMatch("options:transfer-*", "options:transfer-source") > 0);
  assert.equal(settingMatch("options:transfer-*", "options:allow-transfer"), 0);
  assert.ok(settingMatch("zone:example.net", "zone:example.net:type") > 0);
  assert.equal(settingMatch("zone:example.net", "zone:example.netx:a"), 0);
  assert.ok(settingMatch("ini:server.", "ini:server.http_port") > 0);
  assert.ok(settingMatch("scrape_configs.*", "scrape_configs.0.job_name") > 0);
  assert.equal(settingMatch("", "x"), 0);
});

const refs: DocRef[] = [
  { path: "/docs/x/general", title: "General", section: "x", order: 1, sectionOrder: 1, settings: ["options:*"], routes: ["/network"] },
  { path: "/docs/x/transfers", title: "Transfers", section: "x", order: 2, sectionOrder: 1, settings: ["options:transfer-*", "options:allow-transfer"], routes: ["/network"] },
  { path: "/docs/y/jobs", title: "Jobs", section: "y", order: 1, sectionOrder: 2, settings: [], routes: ["/jobs", "/jobs/$id"] },
];

test("settings lookup: the most specific page first", () => {
  assert.deepEqual(docsForSetting(refs, "options:allow-transfer").map((r) => r.title), ["Transfers", "General"]);
  assert.deepEqual(docsForSetting(refs, "options:recursion").map((r) => r.title), ["General"]);
  assert.deepEqual(docsForSetting(refs, "zone:type"), []);
});

test("routes: exact, params and order", () => {
  assert.ok(routeMatch("/jobs/$id", "/jobs/42") > 0);
  assert.equal(routeMatch("/jobs/$id", "/jobs"), 0);
  assert.ok(routeMatch("/config/*", "/config/dns") > 0);
  assert.equal(routeMatch("/network", "/networkx"), 0);
  assert.deepEqual(docsForRoute(refs, "/network/").map((r) => r.title), ["General", "Transfers"]);
  assert.deepEqual(docsForRoute(refs, "/jobs/42").map((r) => r.title), ["Jobs"]);
});

test("highlighter: keeps the text, marks comments and keys", () => {
  const code = "# comment\nglobal:\n  scrape_interval: 15s # x\n";
  const toks = highlight(code, "yaml");
  assert.equal(toks.map((t) => t.text).join(""), code);
  assert.ok(toks.some((t) => t.kind === "comment" && t.text === "# comment"));
  assert.ok(toks.some((t) => t.kind === "key" && t.text.trim() === "scrape_interval"));
  assert.deepEqual(highlight("plain", "nope"), [{ text: "plain" }]);
});

/* ---------- The real pages ---------- */

const docsDir = new URL("../../docs/", import.meta.url);
const sections = readdirSync(docsDir, { withFileTypes: true })
  .filter((d) => d.isDirectory() && d.name !== "img")
  .map((d) => d.name);
const files: Record<string, string> = {};
for (const s of sections) {
  for (const f of readdirSync(new URL(`${s}/`, docsDir))) {
    if (f.endsWith(".md")) files[`docs/${s}/${f}`] = readFileSync(new URL(`${s}/${f}`, docsDir), "utf8");
  }
}
const site = buildSite(files);
const imgDir = new URL("img/", docsDir);
const svgs = existsSync(imgDir) ? readdirSync(imgDir).filter((f) => f.endsWith(".svg")) : [];

// App routes, from the router (path: "/x" and route("/x", ...)).
const routerSrc = readFileSync(new URL("../../router.tsx", import.meta.url), "utf8");
const appRoutes = [
  ...routerSrc.matchAll(/(?:path:\s*|route\(\s*)"(\/[^"]*)"/g),
].map((m) => m[1]);

/** Links in a body, outside code: [text](href) and ![alt](src). */
function links(body: string): { href: string; image: boolean }[] {
  const out: { href: string; image: boolean }[] = [];
  let code = false;
  for (const line of body.split("\n")) {
    if (/^\s{0,3}(```|~~~)/.test(line)) {
      code = !code;
      continue;
    }
    if (code) continue;
    const clean = line.replace(/`[^`]*`/g, "");
    for (const m of clean.matchAll(/(!?)\[[^\]]*\]\(\s*([^)\s]+)(?:\s+"[^"]*")?\s*\)/g)) {
      out.push({ href: m[2], image: m[1] === "!" });
    }
  }
  return out;
}

test("docs: every section has metadata and a known icon", () => {
  assert.ok(site.pages.length > 0, "no pages found");
  for (const s of sections) {
    const meta = files[`docs/${s}/_section.md`];
    assert.ok(meta, `${s}: no _section.md`);
    const { data } = parseFrontMatter(meta);
    assert.equal(typeof data.title, "string", `${s}: _section.md has no title`);
    assert.equal(typeof data.order, "number", `${s}: _section.md has no order`);
    if (data.icon !== undefined) {
      assert.ok((DOC_ICONS as readonly string[]).includes(String(data.icon)), `${s}: unknown icon ${data.icon}`);
    }
  }
});

test("docs: sections and the pages in each have unique orders", () => {
  const dup = <T>(items: T[], key: (x: T) => number, name: (x: T) => string) => {
    const seen = new Map<number, string>();
    const out: string[] = [];
    for (const x of items) {
      const prev = seen.get(key(x));
      if (prev !== undefined) out.push(`${prev} and ${name(x)}: order ${key(x)}`);
      else seen.set(key(x), name(x));
    }
    return out;
  };
  const problems = dup(site.sections, (s) => s.order, (s) => s.id);
  for (const s of site.sections) problems.push(...dup(s.pages, (p) => p.order, (p) => p.path));
  assert.deepEqual(problems, []);
});

test("docs: every page has a title and a summary", () => {
  for (const p of site.pages) {
    assert.ok(p.title.trim(), `${p.path}: no title`);
    assert.ok(p.summary?.trim(), `${p.path}: no summary`);
  }
});

test("docs: every image and /docs link resolves", () => {
  const problems: string[] = [];
  for (const p of site.pages) {
    for (const { href, image } of links(p.body)) {
      if (image) {
        const name = imageName(href);
        if (!name || !svgs.includes(name)) problems.push(`${p.path}: image ${href}`);
        continue;
      }
      if (/^(https?:|mailto:)/.test(href)) continue;
      const [path, anchor] = href.split("#");
      if (!path) {
        if (!p.headings.some((h) => h.id === anchor)) problems.push(`${p.path}: anchor #${anchor}`);
        continue;
      }
      if (path === "/docs" || path === "/docs/api" || path.startsWith("/docs/api/")) continue;
      if (path.startsWith("/docs/")) {
        const target = site.byPath.get(path.replace(/\/$/, ""));
        if (!target) problems.push(`${p.path}: link ${href}`);
        else if (anchor && !target.headings.some((h) => h.id === anchor)) {
          problems.push(`${p.path}: anchor ${href}`);
        }
        continue;
      }
      if (path.startsWith("/")) {
        if (!appRoutes.some((r) => routeMatch(r, path) > 0)) problems.push(`${p.path}: app route ${href}`);
        continue;
      }
      problems.push(`${p.path}: relative link ${href} (use /docs/<section>/<slug>)`);
    }
    for (const r of p.routes) {
      if (!appRoutes.some((a) => a === r || routeMatch(r, a.replace(/\$[^/]+/g, "x")) > 0)) {
        problems.push(`${p.path}: front matter route ${r} is not an app route`);
      }
    }
  }
  assert.deepEqual(problems, []);
});

test("docs: every signed-in page has a guide", () => {
  // Pages outside the app shell (sign-in, first run, restore progress) and
  // the documentation itself are explained elsewhere.
  const outside = new Set(["/login", "/setup", "/security-setup", "/restore"]);
  const missing = appRoutes
    .filter((r) => !outside.has(r) && r !== "/docs" && !r.startsWith("/docs/"))
    .filter((r) => docsForRoute(site.pages, r.replace(/\$[^/]+/g, "x")).length === 0);
  assert.deepEqual(missing, [], "add these routes to a page's front matter");
});

test("docs: the viewer's heading anchors match the table of contents", () => {
  for (const p of site.pages) {
    const tree = fromMarkdown(p.body.replace(/<!--[\s\S]*?-->/g, ""));
    const slug = slugger();
    const ids: string[] = [];
    const walk = (n: { type: string; children?: unknown[] }) => {
      if (n.type === "heading") ids.push(slug(headingText(n as never).trim()));
      for (const c of n.children ?? []) walk(c as { type: string; children?: unknown[] });
    };
    walk(tree as never);
    assert.deepEqual(p.headings.map((h) => h.id), ids, p.path);
  }
});

test("diagrams: style guide rules", () => {
  for (const f of svgs) {
    const svg = readFileSync(new URL(f, imgDir), "utf8");
    const base = f.replace(/\.svg$/, "");
    const root = /<svg\b[^>]*>/.exec(svg)?.[0] ?? "";
    assert.match(root, /viewBox="/, `${f}: no viewBox`);
    assert.doesNotMatch(root, /\s(width|height)="/, `${f}: width or height on <svg>`);
    assert.match(svg, /<title[\s>]/, `${f}: no <title>`);
    assert.match(svg, /<desc[\s>]/, `${f}: no <desc>`);
    assert.doesNotMatch(svg, /#[0-9a-fA-F]{3,8}\b(?![\w-])/, `${f}: hex colour`);
    assert.doesNotMatch(svg, /<(image|script|foreignObject)\b/, `${f}: forbidden element`);
    for (const m of svg.matchAll(/\bid="([^"]+)"/g)) {
      assert.ok(m[1].startsWith(`${base}-`), `${f}: id ${m[1]} not prefixed with ${base}-`);
    }
  }
});

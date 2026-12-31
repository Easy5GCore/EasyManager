# Writing the built-in documentation

The pages in this folder are the guides shown in the web interface at `/docs` (the book icon in the
top bar). They are bundled at build time into the lazy `/docs` chunk; nothing is fetched at run
time, and EasyManager works offline. The API reference at `/docs/api` is generated separately and
is not written here.

- Viewer: `web/src/routes/docs.tsx` and `web/src/components/docs/`.
- Parsing, search and lookups: `web/src/lib/docs/` (pure TypeScript, tested with `npm test`).
- Light index of the front matter for the rest of the GUI: `web/src/lib/docs/meta.ts`, built by
  the Vite plugin `web/docs-meta-plugin.ts`.

Run `npm test` in `web/` after every change: it checks every page, link, anchor and diagram against
the rules below.

## Where

- Pages: `web/src/docs/<section>/<slug>.md`, served at `/docs/<section>/<slug>`.
- Sections, in order (directory = section id), each with its pages in order:
  - `getting-started` (order 1): overview, install, first-setup, deployment
  - `cluster` (order 2): adopt-a-cluster, cluster-view, control, ownership, console, dashboards
  - `operations` (order 3): jobs, users-roles-and-tokens, audit, security-best-practices, network,
    high-availability
- Section metadata: `web/src/docs/<section>/_section.md`, front matter only: `title`, `order`,
  `icon` (a lucide-react icon name from `web/src/lib/docs/icon-names.ts`; add new ones there and in
  `web/src/components/docs/icons.tsx`).
- Diagrams: `web/src/docs/img/<name>.svg`.

## Front matter

A YAML subset: `key: value` lines, lists as `[a, b]` (or `- item` lines), quotes allowed.

| Key | Required | Meaning |
|---|---|---|
| `title` | yes | The page title. |
| `summary` | yes (checked) | One sentence, shown in lists and search results. |
| `order` | | Position within the section; unique within it (checked). A section's `order` in `_section.md` is unique among sections. |
| `routes` | | App routes this page explains (`/cluster`, `/jobs/$id`). A book icon beside that page's title links here; several matching pages show as a menu. Routes must exist in `web/src/router.tsx`. |
| `tags` | | Extra search terms. |

```yaml
---
title: Adopt a cluster
summary: How EasyManager reads an existing cluster through its packet core.
order: 1
routes: [/adopt]
tags: [adopt, certificate, fingerprint]
---
```

## Markdown

- GitHub-flavoured: tables, fenced code with a language (`sh`, `yaml`, `ini`, `json`, `sql`,
  `http` are highlighted), task lists.
- Callouts: `> [!NOTE]`, `> [!TIP]`, `> [!IMPORTANT]`, `> [!WARNING]`, `> [!CAUTION]`.
- Links: other pages as `/docs/<section>/<slug>` or `/docs/<section>/<slug>#anchor`; app pages as
  their route (`/cluster`, `/adopt`, `/system?tab=tls`); the API as `/docs/api` or
  `/docs/api/<operationId>`. No relative links.
- Headings get anchors: lower case, punctuation removed, spaces as `-`
  (`## OSPF vs BGP: which one?` becomes `#ospf-vs-bgp-which-one`). A repeated heading gets `-1`, `-2`.
  The page title is the front matter `title`; start the body with text or `##`.
- Images: `![Alt text](img/<name>.svg "Caption")`, on a line of their own. The viewer inlines the
  SVG so it follows the light and dark theme, and offers an enlarged view.
- Settings, files and commands in `inline code`. Never real secrets, real cluster data or real
  credentials. Use documentation addresses (`192.0.2.0/24`, `198.51.100.0/24`,
  `203.0.113.0/24`, `2001:db8::/32`), ASNs 64512 and 64513, the domain `example.net` and, for
  telecom names, the test PLMN 001/01.

## Diagrams

- Hand-authored SVG, `viewBox` only (no `width` or `height` on `<svg>`), about 960 units wide,
  `font-family="inherit"`; text 13 to 15 units, labels 11 to 12.
- Colours only through the theme's CSS variables, never hex values:
  - surfaces `var(--color-surface)`, page `var(--color-bg)`;
  - lines `var(--color-line)`, `var(--color-line-strong)`;
  - text `var(--color-fg)`, `var(--color-fg-muted)`, `var(--color-fg-subtle)`.
- Component families (stroke with the strong colour, fill with its `-soft` variant):
  - operators and their browsers or scripts: `--color-info`
  - EasyManager itself (web UI, API, poller): `--color-accent`
  - the cluster's products (EasyOpen5GS, EasyIMS, EasyCore-ePDG, EasyDNS): `--color-violet`
  - external peers (routers, the hypervisor): `--color-pink`
  - data stores (MariaDB): `--color-ok`
  - network, firewall and routing: `--color-warn`
  - errors and refused paths: `--color-err`
- Rounded rectangles (`rx` 8), `stroke-width` 1.5, one arrowhead `<marker>` style per file, dashed
  lines for optional or control paths, numbered circle badges for steps. Sequence diagrams: boxes on
  top, dashed lifelines, labelled arrows, time going down.
- Every `<svg>` has `<title>` and `<desc>`. Every `id` starts with the file name
  (`id="cluster-adopt-arrow"`), because all diagrams are inlined into one page.
- No external fonts, raster images, scripts or screenshots.

## Content

- Describe what EasyManager actually does: read the code (`internal/...`, the web routes) and the
  architecture docs. Where they
  disagree, the code wins. Never invent options.
- Each page covers, in this order:
  1. concepts: what it is and why it matters for the cluster;
  2. how EasyManager does it;
  3. every option the GUI exposes for it: what it does, the default, when to change it;
  4. best practices and common mistakes;
  5. "See also".
- Tone: clear and direct, for a network engineer who knows mobile cores. No marketing language.
- For features still being built, document the concept and the intended behaviour, and put an HTML
  comment `<!-- verify: ... -->` next to each UI-specific claim so it can be checked once the
  feature lands. Comments are not rendered or searched.

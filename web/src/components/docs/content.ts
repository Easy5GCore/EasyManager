// The documentation pages and diagrams, bundled at build time into the lazy
// /docs chunk (web/src/docs). Only repository files are read.

import { buildSite, type DocSite } from "@/lib/docs/model";
import { buildIndex, type SearchIndex } from "@/lib/docs/search";

const pages = import.meta.glob<string>("../../docs/*/*.md", {
  query: "?raw",
  import: "default",
  eager: true,
});

const svgs = import.meta.glob<string>("../../docs/img/*.svg", {
  query: "?raw",
  import: "default",
  eager: true,
});

export const site: DocSite = buildSite(pages);

/** Diagrams by file name, cleaned for inlining. */
export const images = new Map(
  Object.entries(svgs).map(([file, svg]) => [
    file.slice(file.lastIndexOf("/") + 1),
    cleanSvg(svg),
  ]),
);

let index: SearchIndex | null = null;
/** The search index, built on first use. */
export const searchIndex = () => (index ??= buildIndex(site.pages));

/**
 * The diagrams are repository files, but are cleaned anyway before they go
 * into the page: no XML prolog or comments, no scripts, event handlers,
 * foreign objects or javascript: links.
 */
function cleanSvg(svg: string): string {
  return svg
    .replace(/<\?xml[\s\S]*?\?>/g, "")
    .replace(/<!DOCTYPE[\s\S]*?>/gi, "")
    .replace(/<!--[\s\S]*?-->/g, "")
    .replace(/<script[\s\S]*?<\/script\s*>/gi, "")
    .replace(/<foreignObject[\s\S]*?<\/foreignObject\s*>/gi, "")
    .replace(/\son[a-z]+\s*=\s*("[^"]*"|'[^']*'|[^\s>]+)/gi, "")
    .replace(/(href\s*=\s*["'])\s*javascript:[^"']*/gi, "$1#")
    .trim();
}

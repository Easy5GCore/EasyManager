import { readFile } from "node:fs/promises";
import type { Plugin } from "vite";
import { parseFrontMatter } from "./src/lib/docs/frontmatter.ts";

/**
 * Serves "<page>.md?docmeta" as the page's front matter only, so the main
 * bundle can link settings and routes to the documentation without carrying
 * the pages (web/src/lib/docs/meta.ts). The pages themselves load with the
 * lazy documentation route.
 */
export function docsMeta(): Plugin {
  const suffix = "?docmeta";
  return {
    name: "easymanager-docs-meta",
    enforce: "pre",
    async load(id) {
      if (!id.endsWith(suffix)) return null;
      const file = id.slice(0, -suffix.length);
      this.addWatchFile(file);
      const { data } = parseFrontMatter(await readFile(file, "utf8"));
      return `export default ${JSON.stringify(data)};`;
    },
  };
}

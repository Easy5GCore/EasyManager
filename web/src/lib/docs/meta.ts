// The light documentation index the whole GUI carries: each page's front
// matter only (the "?docmeta" imports are served by docs-meta-plugin.ts).
// The pages themselves load with the lazy /docs route.

import { useRouterState } from "@tanstack/react-router";
import { pageMeta, sectionMeta, type FrontMatter } from "./frontmatter.ts";
import {
  docsForRoute,
  docsForSetting,
  splitDocPath,
  type DocRef,
} from "./model.ts";

const files = import.meta.glob<FrontMatter>("../../docs/*/*.md", {
  query: "?docmeta",
  import: "default",
  eager: true,
});

function buildRefs(): DocRef[] {
  const sectionOrder = new Map<string, number>();
  const refs: DocRef[] = [];
  for (const [file, data] of Object.entries(files)) {
    const parts = splitDocPath(file);
    if (!parts) continue;
    const [section, slug] = parts;
    if (slug === "_section") {
      sectionOrder.set(section, sectionMeta(data, section).order);
      continue;
    }
    if (slug.startsWith("_") || slug.toUpperCase() === "README") continue;
    const m = pageMeta(data);
    refs.push({
      path: `/docs/${section}/${slug}`,
      title: m.title,
      section,
      order: m.order,
      settings: m.settings,
      routes: m.routes,
    });
  }
  for (const r of refs) r.sectionOrder = sectionOrder.get(r.section) ?? 1000;
  return refs;
}

export const docRefs: DocRef[] = buildRefs();

/** The pages that explain a setting key (as the Configuration views name it). */
export const docsForSettingKey = (key: string) => docsForSetting(docRefs, key);

/** The pages that explain an app route, the most specific first. */
export function useDocsForRoute(path?: string): DocRef[] {
  const current = useRouterState({ select: (s) => s.location.pathname });
  const p = path ?? current;
  if (p === "/docs" || p.startsWith("/docs/")) return [];
  return docsForRoute(docRefs, p);
}

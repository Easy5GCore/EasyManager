// A page's current section from the URL (?tab=<id>) and the way to move to another one (lib/sectionnav.ts).
import { useNavigate, useSearch } from "@tanstack/react-router";
import { pickSection, type SectionItem } from "@/lib/sectionnav";

/** useSection: [current, select]. The default section has no ?tab; an unknown or hidden ?tab falls back to it. */
export function useSection<T extends string>(path: string, items: SectionItem<T>[], dflt: T): [T, (id: T) => void] {
  const search = useSearch({ strict: false }) as { tab?: string };
  const navigate = useNavigate();
  const current = pickSection(items, search.tab, dflt) ?? dflt;
  const select = (id: T) => void navigate({ to: path as never, search: (id === dflt ? {} : { tab: id }) as never, replace: true });
  return [current, select];
}

import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useState,
  type ReactNode,
} from "react";
import { useParams, useRouter, useRouterState } from "@tanstack/react-router";
import {
  ArrowRight,
  ArrowUp,
  BookOpen,
  ChevronDown,
  ChevronLeft,
  ChevronRight,
  Code2,
  ExternalLink,
  ListTree,
  Menu as MenuIcon,
  PanelLeftClose,
  PanelLeftOpen,
  PanelRightClose,
  PanelRightOpen,
  Printer,
  X,
} from "lucide-react";
import { cn } from "@/lib/utils";
import type { DocPage, Heading } from "@/lib/docs/model";
import { site } from "@/components/docs/content";
import { DocMarkdown, scrollToId } from "@/components/docs/Markdown";
import { DocsSearch } from "@/components/docs/Search";
import { SectionIcon } from "@/components/docs/icons";
import "@/components/docs/docs.css";

/* ---------- Links ---------- */

/** A link to an app path that navigates in place (any path, typed or not). */
export function AppLink({
  href,
  className,
  children,
  onClick,
  ...rest
}: {
  href: string;
  className?: string;
  children: ReactNode;
  onClick?: () => void;
  title?: string;
  "aria-current"?: "page" | undefined;
}) {
  const router = useRouter();
  return (
    <a
      href={href}
      className={className}
      onClick={(e) => {
        if (e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
        e.preventDefault();
        onClick?.();
        router.navigate({ href });
      }}
      {...rest}
    >
      {children}
    </a>
  );
}

/** The "Guides | API reference" switch at the top of the documentation. */
export function DocsSwitch({ current }: { current: "guides" | "api" }) {
  const item = (key: "guides" | "api", href: string, label: string, icon: ReactNode) => (
    <AppLink
      href={href}
      aria-current={current === key ? "page" : undefined}
      className={cn(
        "inline-flex h-7 flex-1 items-center justify-center gap-1.5 rounded-md px-2.5 text-xs font-medium whitespace-nowrap transition-colors",
        current === key ? "bg-surface text-fg shadow-xs" : "text-fg-muted hover:text-fg",
      )}
    >
      {icon}
      {label}
    </AppLink>
  );
  return (
    <nav aria-label="Documentation" className="flex rounded-lg border border-line bg-surface-2 p-0.5">
      {item("guides", "/docs", "Guides", <BookOpen className="size-3.5" aria-hidden />)}
      {item("api", "/docs/api", "API reference", <Code2 className="size-3.5" aria-hidden />)}
    </nav>
  );
}

/* ---------- Page ---------- */

export function DocsPage() {
  const params = useParams({ strict: false }) as { section?: string; slug?: string };
  const hash = useRouterState({ select: (s) => s.location.hash });
  const path = params.section && params.slug ? `/docs/${params.section}/${params.slug}` : "/docs";
  const page = site.byPath.get(path);
  const [menu, setMenu] = useState(false);
  // The page list and the "On this page" column can be put away to give
  // the reading column room; the choice is kept in this browser. The
  // column only fits beside the page from 1536 px: below that, "On this
  // page" is a collapsible list at the top of the article.
  const [navOpen, setNavOpen] = usePersistedFlag("easymanager.docs.nav", true);
  const [tocOpen, setTocOpen] = usePersistedFlag("easymanager.docs.toc", true);

  useEffect(() => {
    document.title = page ? `${page.title}: EasyManager Docs` : "Documentation: EasyManager";
    return () => {
      document.title = "EasyManager";
    };
  }, [page]);

  // A new page starts at the top, or at its anchor.
  useLayoutEffect(() => {
    setMenu(false);
    if (hash) {
      const el = document.getElementById(decodeURIComponent(hash));
      if (el) {
        el.scrollIntoView({ block: "start" });
        return;
      }
    }
    document.getElementById("main")?.scrollTo({ top: 0 });
  }, [path, hash]);

  return (
    <div className="docs-root mx-auto flex w-full max-w-[1500px] gap-6 px-4 sm:px-6 xl:gap-8 xl:px-8">
      {navOpen ? (
        <aside
          className="docs-noprint sticky top-0 z-30 hidden h-[calc(100dvh-3.5rem)] w-60 shrink-0 flex-col gap-4 pt-6 lg:flex"
          aria-label="Documentation pages"
        >
          <DocsSwitch current="guides" />
          <div className="flex items-center gap-1.5">
            <DocsSearch className="min-w-0 flex-1" />
            <PanelToggle label="Hide the page list" onClick={() => setNavOpen(false)}>
              <PanelLeftClose className="size-4" aria-hidden />
            </PanelToggle>
          </div>
          <div className="-mx-2 min-h-0 flex-1 overflow-y-auto px-2">
            <DocsNav current={path} />
          </div>
        </aside>
      ) : (
        <div className="docs-noprint sticky top-0 hidden h-[calc(100dvh-3.5rem)] shrink-0 pt-6 lg:block">
          <PanelToggle label="Show the page list" onClick={() => setNavOpen(true)}>
            <PanelLeftOpen className="size-4" aria-hidden />
          </PanelToggle>
        </div>
      )}

      <div className="min-w-0 flex-1">
        <div className="docs-noprint sticky top-0 z-20 -mx-4 flex items-center gap-2 border-b border-line bg-bg/90 px-4 py-2 backdrop-blur sm:-mx-6 sm:px-6 lg:hidden">
          <button
            type="button"
            onClick={() => setMenu((m) => !m)}
            className="inline-flex h-8 items-center gap-1.5 rounded-md border border-line bg-surface px-2.5 text-[13px] text-fg"
            aria-expanded={menu}
          >
            {menu ? <X className="size-4" aria-hidden /> : <MenuIcon className="size-4" aria-hidden />}
            Pages
          </button>
          <div className="min-w-0 flex-1">
            <DocsSwitch current="guides" />
          </div>
        </div>
        {menu && (
          <div className="docs-noprint grid gap-4 border-b border-line py-4 lg:hidden">
            <DocsSearch onNavigate={() => setMenu(false)} />
            <DocsNav current={path} onNavigate={() => setMenu(false)} />
          </div>
        )}

        {path === "/docs" ? (
          <DocsHome />
        ) : page ? (
          <Article
            page={page}
            toc={
              <TocInline
                headings={page.headings}
                pinned={tocOpen}
                onPin={() => setTocOpen(true)}
              />
            }
          />
        ) : (
          <NotFound path={path} />
        )}
      </div>

      {page && (
        <Toc
          headings={page.headings}
          pinned={tocOpen}
          onUnpin={() => setTocOpen(false)}
        />
      )}
    </div>
  );
}

/** usePersistedFlag is a boolean kept in this browser's localStorage. */
function usePersistedFlag(key: string, initial: boolean): [boolean, (v: boolean) => void] {
  const [v, setV] = useState(() => {
    try {
      const s = localStorage.getItem(key);
      return s === null ? initial : s === "1";
    } catch {
      return initial;
    }
  });
  const set = useCallback(
    (n: boolean) => {
      setV(n);
      try {
        localStorage.setItem(key, n ? "1" : "0");
      } catch {
        /* storage blocked: this page only */
      }
    },
    [key],
  );
  return [v, set];
}

function PanelToggle({ label, onClick, children }: { label: string; onClick: () => void; children: ReactNode }) {
  return (
    <button
      type="button"
      onClick={onClick}
      aria-label={label}
      title={label}
      className="inline-grid size-8 shrink-0 place-items-center rounded-md border border-line bg-surface text-fg-muted shadow-xs transition-colors hover:border-line-strong hover:text-fg"
    >
      {children}
    </button>
  );
}

/* ---------- Navigation ---------- */

function DocsNav({ current, onNavigate }: { current: string; onNavigate?: () => void }) {
  return (
    <nav className="grid gap-5 pb-6 text-[13px]">
      {site.sections.map((s) => (
        <div key={s.id}>
          <div className="mb-1.5 flex items-center gap-2 px-2 text-[11px] font-semibold tracking-wide text-fg-subtle uppercase">
            <SectionIcon name={s.icon} className="size-3.5" />
            {s.title}
          </div>
          <ul className="grid gap-px border-l border-line">
            {s.pages.map((p) => {
              const on = p.path === current;
              return (
                <li key={p.path}>
                  <AppLink
                    href={p.path}
                    onClick={onNavigate}
                    aria-current={on ? "page" : undefined}
                    className={cn(
                      "-ml-px block border-l-2 py-1 pr-2 pl-3 leading-snug transition-colors",
                      on
                        ? "border-accent font-medium text-accent"
                        : "border-transparent text-fg-muted hover:border-line-strong hover:text-fg",
                    )}
                  >
                    {p.title}
                  </AppLink>
                </li>
              );
            })}
          </ul>
        </div>
      ))}
    </nav>
  );
}

function tocItems(headings: Heading[]) {
  return headings.filter((h) => h.depth === 2 || h.depth === 3);
}

function jumpTo(id: string) {
  scrollToId(id);
  history.replaceState(history.state, "", `#${id}`);
}

/**
 * TocInline is "On this page" at the top of the article, collapsed, where
 * the column beside the page doesn't fit (below 1536 px) or was put away.
 */
function TocInline({ headings, pinned, onPin }: { headings: Heading[]; pinned: boolean; onPin: () => void }) {
  const items = useMemo(() => tocItems(headings), [headings]);
  if (!items.length) return null;
  return (
    <details className={cn("docs-noprint group mt-6 rounded-lg border border-line bg-surface", pinned && "2xl:hidden")}>
      <summary className="flex cursor-pointer list-none items-center gap-2 rounded-lg px-3 py-2 text-[13px] font-medium text-fg hover:bg-surface-2 [&::-webkit-details-marker]:hidden">
        <ListTree className="size-4 text-fg-muted" aria-hidden />
        On this page
        <span className="font-normal text-fg-muted">
          {items.length} {items.length === 1 ? "section" : "sections"}
        </span>
        <ChevronDown className="ml-auto size-4 text-fg-muted transition-transform group-open:rotate-180" aria-hidden />
      </summary>
      <ul className="border-t border-line px-3 py-2 text-[13px] sm:columns-2 sm:gap-x-6">
        {items.map((h) => (
          <li key={h.id} className={cn("break-inside-avoid", h.depth === 3 && "pl-4")}>
            <a
              href={`#${h.id}`}
              onClick={(e) => {
                e.preventDefault();
                jumpTo(h.id);
              }}
              className="block rounded py-1 leading-snug text-fg-muted hover:text-accent"
            >
              {h.text}
            </a>
          </li>
        ))}
      </ul>
      <div className="flex flex-wrap items-center gap-x-4 gap-y-1 border-t border-line px-3 py-2 text-[12.5px]">
        <button
          type="button"
          onClick={() => window.print()}
          className="inline-flex items-center gap-1.5 text-fg-muted hover:text-fg"
        >
          <Printer className="size-3.5" aria-hidden /> Print this page
        </button>
        <button
          type="button"
          onClick={onPin}
          className="hidden items-center gap-1.5 text-fg-muted hover:text-fg 2xl:inline-flex"
        >
          <PanelRightOpen className="size-3.5" aria-hidden /> Show beside the page
        </button>
      </div>
    </details>
  );
}

function Toc({ headings, pinned, onUnpin }: { headings: Heading[]; pinned: boolean; onUnpin: () => void }) {
  const items = useMemo(() => tocItems(headings), [headings]);
  const [active, setActive] = useState<string | null>(items[0]?.id ?? null);

  useEffect(() => {
    const main = document.getElementById("main");
    if (!main) return;
    let frame = 0;
    const update = () => {
      frame = 0;
      let cur: string | null = items[0]?.id ?? null;
      for (const h of items) {
        const el = document.getElementById(h.id);
        if (el && el.getBoundingClientRect().top < 140) cur = h.id;
      }
      // At the very bottom, the last section is the current one.
      if (main.scrollTop + main.clientHeight >= main.scrollHeight - 4 && items.length) {
        cur = items[items.length - 1].id;
      }
      setActive(cur);
    };
    const onScroll = () => {
      if (!frame) frame = requestAnimationFrame(update);
    };
    update();
    main.addEventListener("scroll", onScroll, { passive: true });
    return () => {
      main.removeEventListener("scroll", onScroll);
      if (frame) cancelAnimationFrame(frame);
    };
  }, [items]);

  return (
    <aside
      className={cn(
        "docs-noprint sticky top-0 hidden h-[calc(100dvh-3.5rem)] w-52 shrink-0 overflow-y-auto py-8",
        pinned && "2xl:block",
      )}
      aria-label="On this page"
    >
      {items.length > 0 && (
        <>
          <div className="mb-2 flex items-center gap-2">
            <span className="text-[11px] font-semibold tracking-wide text-fg-subtle uppercase">On this page</span>
            <button
              type="button"
              onClick={onUnpin}
              aria-label="Hide this column"
              title="Hide this column (On this page moves to the top of the article)"
              className="ml-auto rounded p-1 text-fg-muted hover:bg-surface-3 hover:text-fg"
            >
              <PanelRightClose className="size-3.5" aria-hidden />
            </button>
          </div>
          <ul className="grid gap-px border-l border-line text-[12.5px]">
            {items.map((h) => (
              <li key={h.id}>
                <a
                  href={`#${h.id}`}
                  onClick={(e) => {
                    e.preventDefault();
                    jumpTo(h.id);
                    setActive(h.id);
                  }}
                  className={cn(
                    "-ml-px block border-l-2 py-1 pr-1 leading-snug transition-colors",
                    h.depth === 3 ? "pl-6" : "pl-3",
                    active === h.id
                      ? "border-accent text-accent"
                      : "border-transparent text-fg-muted hover:text-fg",
                  )}
                >
                  {h.text}
                </a>
              </li>
            ))}
          </ul>
        </>
      )}
      <div className="mt-5 grid gap-1 border-t border-line pt-4 text-[12.5px]">
        <button
          type="button"
          onClick={() => document.getElementById("main")?.scrollTo({ top: 0, behavior: "smooth" })}
          className="inline-flex items-center gap-1.5 text-left text-fg-muted hover:text-fg"
        >
          <ArrowUp className="size-3.5" aria-hidden /> Back to top
        </button>
        <button
          type="button"
          onClick={() => window.print()}
          className="inline-flex items-center gap-1.5 text-left text-fg-muted hover:text-fg"
        >
          <Printer className="size-3.5" aria-hidden /> Print this page
        </button>
      </div>
    </aside>
  );
}

/* ---------- Article ---------- */

function Article({ page, toc }: { page: DocPage; toc?: ReactNode }) {
  const section = site.sections.find((s) => s.id === page.section);
  const i = site.pages.indexOf(page);
  const prev = i > 0 ? site.pages[i - 1] : undefined;
  const next = i >= 0 && i < site.pages.length - 1 ? site.pages[i + 1] : undefined;
  const appRoutes = page.routes.filter((r) => !r.includes("$") && !r.includes("*"));
  return (
    <article className="mx-auto max-w-[780px] pt-8 pb-16">
      <div className="mb-3 flex items-center gap-1.5 text-[12.5px] text-fg-subtle">
        <AppLink href="/docs" className="hover:text-fg">
          Documentation
        </AppLink>
        <ChevronRight className="size-3.5" aria-hidden />
        <span className="inline-flex items-center gap-1.5 text-fg-muted">
          <SectionIcon name={section?.icon} className="size-3.5" />
          {section?.title ?? page.section}
        </span>
      </div>
      <h1 className="text-[2rem] leading-tight font-semibold tracking-tight text-fg">{page.title}</h1>
      {page.summary && (
        <p className="mt-3 text-[16.5px] leading-relaxed text-fg-muted">{page.summary}</p>
      )}
      {appRoutes.length > 0 && (
        <div className="docs-noprint mt-4 flex flex-wrap gap-2">
          {appRoutes.map((r) => (
            <AppLink
              key={r}
              href={r}
              className="inline-flex items-center gap-1.5 rounded-full border border-line bg-surface px-3 py-1 text-[12px] text-fg-muted shadow-xs hover:border-accent hover:text-accent"
            >
              <ExternalLink className="size-3" aria-hidden />
              Open <span className="mono">{r}</span>
            </AppLink>
          ))}
        </div>
      )}
      {toc}
      <div className="mt-8">
        <DocMarkdown body={page.body} path={page.path} />
      </div>
      <nav className="docs-noprint mt-14 grid gap-3 border-t border-line pt-6 sm:grid-cols-2" aria-label="Previous and next">
        {prev ? <PageCard page={prev} dir="prev" /> : <span />}
        {next && <PageCard page={next} dir="next" />}
      </nav>
    </article>
  );
}

function PageCard({ page, dir }: { page: DocPage; dir: "prev" | "next" }) {
  const section = site.sections.find((s) => s.id === page.section);
  return (
    <AppLink
      href={page.path}
      className={cn(
        "group rounded-xl border border-line bg-surface px-4 py-3 shadow-xs transition-colors hover:border-accent",
        dir === "next" && "text-right sm:col-start-2",
      )}
    >
      <div className={cn("flex items-center gap-1 text-[11.5px] text-fg-subtle", dir === "next" && "justify-end")}>
        {dir === "prev" && <ChevronLeft className="size-3.5" aria-hidden />}
        {dir === "prev" ? "Previous" : "Next"}
        {section ? ` · ${section.title}` : ""}
        {dir === "next" && <ChevronRight className="size-3.5" aria-hidden />}
      </div>
      <div className="mt-0.5 text-[14.5px] font-medium text-fg group-hover:text-accent">{page.title}</div>
    </AppLink>
  );
}

function NotFound({ path }: { path: string }) {
  return (
    <div className="mx-auto max-w-[780px] py-16 text-center">
      <h1 className="text-xl font-semibold text-fg">No page at {path}</h1>
      <p className="mt-2 text-fg-muted">It may have moved. Search above, or start from the overview.</p>
      <AppLink href="/docs" className="mt-4 inline-flex items-center gap-1.5 text-accent hover:underline">
        Documentation home <ArrowRight className="size-4" aria-hidden />
      </AppLink>
    </div>
  );
}

/* ---------- Home ---------- */

function DocsHome() {
  const first = site.pages[0];
  return (
    <div className="mx-auto max-w-[980px] pt-10 pb-16">
      <div className="max-w-[680px]">
        <div className="mb-3 inline-flex items-center gap-2 rounded-full border border-line bg-surface px-3 py-1 text-[12px] text-fg-muted shadow-xs">
          <BookOpen className="size-3.5 text-accent" aria-hidden />
          Built-in documentation
        </div>
        <h1 className="text-[2.1rem] leading-tight font-semibold tracking-tight text-fg">
          Run your Easy5GCore cluster with EasyManager
        </h1>
        <p className="mt-3 text-[16px] leading-relaxed text-fg-muted">
          What each page does, the concepts behind it and the practices that keep the manager
          healthy: from the install and the first administrator to adopting a cluster and daily
          operations.
        </p>
        <DocsSearch big className="mt-6 lg:hidden" />
        {first && (
          <AppLink
            href={first.path}
            className="mt-6 inline-flex items-center gap-2 rounded-lg bg-accent px-4 py-2 text-[13.5px] font-medium text-accent-fg shadow-xs hover:bg-accent-strong"
          >
            Start reading: {first.title} <ArrowRight className="size-4" aria-hidden />
          </AppLink>
        )}
      </div>

      <div className="mt-10 grid items-start gap-4 md:grid-cols-2">
        {site.sections.map((s) => (
          <section key={s.id} className="rounded-xl border border-line bg-surface p-5 shadow-xs">
            <div className="flex items-center gap-2.5">
              <div className="grid size-8 place-items-center rounded-lg bg-accent-soft text-accent">
                <SectionIcon name={s.icon} className="size-4" />
              </div>
              <h2 className="text-[15px] font-semibold text-fg">{s.title}</h2>
              <span className="ml-auto text-[11.5px] text-fg-subtle">
                {s.pages.length} {s.pages.length === 1 ? "page" : "pages"}
              </span>
            </div>
            <ul className="mt-3 grid gap-0.5">
              {s.pages.map((p) => (
                <li key={p.path}>
                  <AppLink href={p.path} className="group block rounded-lg px-2.5 py-1.5 hover:bg-surface-2">
                    <div className="text-[13.5px] font-medium text-fg group-hover:text-accent">{p.title}</div>
                    {p.summary && (
                      <div className="line-clamp-2 text-[12.5px] leading-relaxed text-fg-muted">{p.summary}</div>
                    )}
                  </AppLink>
                </li>
              ))}
            </ul>
          </section>
        ))}
        <section className="rounded-xl border border-dashed border-line-strong bg-surface-2 p-5">
          <div className="flex items-center gap-2.5">
            <div className="grid size-8 place-items-center rounded-lg bg-violet-soft text-violet">
              <Code2 className="size-4" aria-hidden />
            </div>
            <h2 className="text-[15px] font-semibold text-fg">API reference</h2>
          </div>
          <p className="mt-3 text-[13px] leading-relaxed text-fg-muted">
            Every endpoint of the management API, with its parameters, responses and a console to
            try requests against this EasyManager.
          </p>
          <AppLink
            href="/docs/api"
            className="mt-3 inline-flex items-center gap-1.5 text-[13px] font-medium text-accent hover:underline"
          >
            Open the API reference <ArrowRight className="size-3.5" aria-hidden />
          </AppLink>
        </section>
      </div>
    </div>
  );
}

import { useEffect, useState, type ReactNode } from "react";
import { Link, useRouterState } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import {
  Activity,
  ArrowUpCircle,
  BellRing,
  BookOpen,
  ChevronDown,
  Gauge,
  ListChecks,
  LogOut,
  Menu as MenuIcon,
  Moon,
  Network,
  Settings2,
  ShieldCheck,
  Sun,
  UserCircle,
  X,
  UserRound,
  Bot,
  Waypoints,
  DatabaseBackup,
  Stethoscope,
  ScrollText,
} from "lucide-react";
import { CLUSTER_READ, CLUSTER_WRITE } from "@/lib/permissions";
import { api, unwrap } from "@/lib/api";
import { useCan, useLogout, useMe } from "@/lib/auth";
import { useTheme } from "@/lib/theme";
import { socket, type SocketState } from "@/lib/ws";
import { cn } from "@/lib/utils";
import { Badge, Dot, Tip } from "@/components/ui";
import { subsystemEntries } from "@/lib/console";
import type { FleetViewLike } from "@/lib/fleet";
import { useCluster } from "@/components/cluster/useCluster";
import { useEngineAlerts } from "@/components/alerts/useEngine";
import { badgeText, badgeTone, engineCounts } from "@/lib/alertengine";

type NavItem = {
  to: string;
  label: string;
  icon: ReactNode;
  perm?: string;
  exact?: boolean;
};

/**
 * Logo mark plus wordmark, as in EasyRMM. The sidebar is dark in both themes, so it passes `onDark`; elsewhere the
 * wordmark switches to its light-background variant in the light theme.
 */
export function Logo({
  className,
  onDark = false,
  large = false,
}: {
  className?: string;
  onDark?: boolean;
  large?: boolean;
}) {
  const mark = large ? "size-12" : "size-8";
  const word = cn("w-auto", large ? "h-10" : "h-7");
  return (
    <span className={cn("inline-flex items-center gap-2", className)}>
      <img src="/logo.svg" alt="" className={cn("shrink-0", mark)} />
      {onDark ? (
        <img src="/wordmark.svg" alt="EasyManager" className={word} />
      ) : (
        <>
          <img
            src="/wordmark.svg"
            alt="EasyManager"
            className={cn("hidden dark:block", word)}
          />
          <img
            src="/wordmark-light.svg"
            alt="EasyManager"
            className={cn("dark:hidden", word)}
          />
        </>
      )}
    </span>
  );
}

export function ThemeToggle({ className }: { className?: string }) {
  const [theme, toggle] = useTheme();
  return (
    <button
      type="button"
      onClick={toggle}
      aria-label={
        theme === "dark" ? "Switch to light theme" : "Switch to dark theme"
      }
      title={theme === "dark" ? "Light theme" : "Dark theme"}
      className={cn(
        "inline-flex size-8 items-center justify-center rounded-md text-fg-muted hover:bg-surface-3 hover:text-fg",
        className,
      )}
    >
      {theme === "dark" ? (
        <Sun className="size-4" aria-hidden />
      ) : (
        <Moon className="size-4" aria-hidden />
      )}
    </button>
  );
}

const navItemClasses = (active: boolean) =>
  cn(
    "flex items-center gap-2.5 rounded-md px-3 py-2 text-sm transition-colors",
    active
      ? "bg-sidebar-active font-medium text-white"
      : "hover:bg-sidebar-active/60 hover:text-white",
  );

const isActive = (item: NavItem, path: string) =>
  item.exact
    ? path === item.to
    : path === item.to || path.startsWith(item.to + "/");

/** The sidebar's sections, in order; items are listed by path. An item no
 * section lists still shows, in a section of its own at the end. */
// The groups of the architecture's UI plan (docs/design/architecture.md):
// Monitoring, Cluster, System, Administration.
const navSections: { key: string; title?: string; items: string[]; custom?: "subsystems" }[] = [
  {
    key: "cluster",
    title: "Cluster",
    items: ["/", "/cluster", "/alerts", "/logs", "/jobs", "/diagnostics"],
  },
  // The single console (design section 10): one entry per subsystem; its
  // whole menu is beside the page.
  { key: "subsystems", title: "Subsystems", items: [], custom: "subsystems" },
  {
    key: "manager",
    title: "EasyManager",
    items: ["/adopt", "/backups", "/upgrades", "/system", "/users", "/service-accounts", "/audit"],
  },
];

const collapsedKey = "easymanager.nav.collapsed";

/** Which sidebar sections are folded, remembered in this browser. */
function useCollapsedSections() {
  const [collapsed, setCollapsed] = useState<Set<string>>(() => {
    try {
      const v: unknown = JSON.parse(localStorage.getItem(collapsedKey) ?? "[]");
      return new Set(Array.isArray(v) ? v.map(String) : []);
    } catch {
      return new Set();
    }
  });
  const toggle = (key: string) =>
    setCollapsed((prev) => {
      const next = new Set(prev);
      if (next.has(key)) next.delete(key);
      else next.add(key);
      try {
        localStorage.setItem(collapsedKey, JSON.stringify([...next]));
      } catch {
        // Private mode: the choice lasts for this page only.
      }
      return next;
    });
  return [collapsed, toggle] as const;
}

/** A titled sidebar section that folds; the one holding the current page
 * stays open. */
function NavGroup({
  title,
  open,
  onToggle,
  nested = false,
  children,
}: {
  title: string;
  open: boolean;
  onToggle: () => void;
  /** A section inside another one: closer to its neighbours. */
  nested?: boolean;
  children: ReactNode;
}) {
  return (
    <div className={nested ? "mt-1.5" : "mt-3"}>
      <button
        type="button"
        onClick={onToggle}
        aria-expanded={open}
        className="mb-1 flex w-full items-center gap-1 rounded px-3 py-0.5 text-[11px] font-semibold tracking-wide text-sidebar-fg/60 uppercase hover:text-sidebar-fg"
      >
        <span className="flex-1 text-left">{title}</span>
        <ChevronDown
          className={cn("size-3 transition-transform", !open && "-rotate-90")}
          aria-hidden
        />
      </button>
      {open && <div className="space-y-0.5">{children}</div>}
    </div>
  );
}

function NavLink({ item }: { item: NavItem }) {
  const path = useRouterState({ select: (s) => s.location.pathname });
  const active = isActive(item, path);
  return (
    <Link to={item.to} className={navItemClasses(active)}>
      <span className="shrink-0">{item.icon}</span>
      <span className="min-w-0 flex-1 truncate">{item.label}</span>
      {item.to === "/alerts" && <AlertsBadge />}
    </Link>
  );
}

/** AlertsBadge is the live count of alerts firing and not silenced, coloured by the worst severity. */
function AlertsBadge() {
  const q = useEngineAlerts();
  const c = engineCounts(q.data);
  const text = badgeText(c);
  if (!text) return null;
  return (
    <span
      data-alerts-badge
      aria-label={`${c.loud} active alerts`}
      className={cn(
        "shrink-0 rounded-full px-1.5 py-px text-[10px] font-semibold",
        badgeTone(c) === "err" ? "bg-err-soft text-err" : badgeTone(c) === "warn" ? "bg-warn-soft text-warn" : "bg-info-soft text-info",
      )}
    >
      {text}
    </span>
  );
}

/** SubsystemGroup lists the four subsystems, one entry each with its ownership chip; a click opens the console, whose own side list holds the whole menu. */
function SubsystemGroup({ title, open, onToggle }: { title: string; open: boolean; onToggle: () => void }) {
  const path = useRouterState({ select: (s) => s.location.pathname });
  const cluster = useCluster();
  const entries = subsystemEntries((cluster.data as FleetViewLike | undefined)?.ownership);
  return (
    <NavGroup title={title} open={open || path.startsWith("/c/")} onToggle={onToggle}>
      {entries.map((e) => (
        <Link key={e.key} to={e.to as "/c/core"} className={navItemClasses(path === e.to || path.startsWith(e.to + "/"))} data-subsystem={e.key}>
          <span className="min-w-0 flex-1 truncate">{e.title}</span>
          <span
            className={cn(
              "shrink-0 rounded px-1.5 py-px text-[10px] font-medium",
              e.chip.tone === "ok" ? "bg-ok/20 text-ok" : e.chip.tone === "warn" ? "bg-warn/20 text-warn" : e.chip.tone === "info" ? "bg-info/20 text-info" : "bg-white/10 text-sidebar-fg/70",
            )}
          >
            {e.chip.text}
          </span>
        </Link>
      ))}
    </NavGroup>
  );
}

function SocketStatus() {
  const [state, setState] = useState<SocketState>(socket.state);
  useEffect(() => {
    // The header's own subscription keeps the shared socket open while the
    // app is open (pages subscribe only to their own topics). "jobs" is
    // allowed to anyone who may read jobs; for anyone else the hub answers
    // "forbidden" on that topic and leaves the socket open, so the dot still
    // shows the link.
    const offTopic = socket.subscribe("jobs", () => {});
    const off = socket.onState(setState);
    setState(socket.state);
    return () => {
      off();
      offTopic();
    };
  }, []);
  const view = {
    idle: { tone: "neutral", tip: "Live updates are off: the page is not connected to EasyManager" },
    connecting: { tone: "neutral", tip: "Connecting to live updates" },
    up: { tone: "ok", tip: "Live updates connected: job progress and the cluster view arrive as they happen" },
    reconnecting: { tone: "warn", tip: "Live updates dropped; reconnecting. Pages still refresh on their own timers" },
  }[state] as { tone: "neutral" | "ok" | "warn"; tip: string };
  return (
    <Tip content={view.tip} side="bottom">
      <span className="flex items-center gap-1.5 text-xs text-fg-muted" data-socket-state={state}>
        <Dot tone={view.tone} pulse={state === "reconnecting"} />
        live
      </span>
    </Tip>
  );
}

/** Opens the built-in documentation (/docs), next to the live indicator. */
function DocsButton({ active }: { active: boolean }) {
  return (
    <Tip content="Documentation" side="bottom">
      <Link
        to="/docs"
        aria-label="Documentation"
        aria-current={active ? "page" : undefined}
        className={cn(
          "inline-flex size-8 items-center justify-center rounded-md hover:bg-surface-3 hover:text-fg",
          active ? "bg-surface-3 text-accent" : "text-fg-muted",
        )}
      >
        <BookOpen className="size-4" aria-hidden />
      </Link>
    </Tip>
  );
}

export function AppShell({ children }: { children: ReactNode }) {
  const { data: me } = useMe();
  const can = useCan();
  const logout = useLogout();
  const path = useRouterState({ select: (s) => s.location.pathname });
  const [collapsed, toggleSection] = useCollapsedSections();
  const [mobileOpen, setMobileOpen] = useState(false);
  useEffect(() => setMobileOpen(false), [path]);
  const { data: sys } = useQuery({
    queryKey: ["system"],
    queryFn: () => unwrap(api.GET("/system")),
    enabled: can("system.read"),
    refetchInterval: 30_000,
  });

  const nav: NavItem[] = [
    {
      to: "/",
      label: "Overview",
      icon: <Gauge className="size-4" />,
      exact: true,
    },
    {
      to: "/cluster",
      label: "Cluster",
      icon: <Network className="size-4" />,
      perm: CLUSTER_READ,
    },
    {
      to: "/alerts",
      label: "Alerts",
      icon: <BellRing className="size-4" />,
      perm: CLUSTER_READ,
    },
    {
      to: "/logs",
      label: "Logs",
      icon: <ScrollText className="size-4" />,
      perm: "system.read",
    },
    {
      to: "/jobs",
      label: "Jobs",
      icon: <ListChecks className="size-4" />,
      perm: "jobs.read",
    },
    {
      to: "/diagnostics",
      label: "Diagnostics",
      icon: <Stethoscope className="size-4" />,
      perm: "diag.run",
    },
    {
      to: "/adopt",
      label: "Adopt and Own",
      icon: <Waypoints className="size-4" />,
      perm: CLUSTER_WRITE,
    },
    {
      to: "/backups",
      label: "Backups",
      icon: <DatabaseBackup className="size-4" />,
      perm: "backup.full",
    },
    {
      to: "/upgrades",
      label: "Upgrades",
      icon: <ArrowUpCircle className="size-4" />,
      perm: CLUSTER_READ,
    },
    {
      to: "/system",
      label: "System",
      icon: <Settings2 className="size-4" />,
      perm: "system.read",
    },
    {
      to: "/users",
      label: "Users",
      icon: <UserRound className="size-4" />,
      perm: "users.manage",
    },
    {
      to: "/service-accounts",
      label: "Service Accounts",
      icon: <Bot className="size-4" />,
      perm: "users.manage",
    },
    {
      to: "/audit",
      label: "Audit Log",
      icon: <ShieldCheck className="size-4" />,
      perm: "audit.read",
    },
  ];

  const visible = nav.filter((n) => !n.perm || can(n.perm));
  const listed = new Set(navSections.flatMap((s) => s.items));
  const showProducts = can(CLUSTER_READ);
  const sections = [
    ...navSections.map((s) => ({
      ...s,
      items: s.items.flatMap((to) => visible.filter((n) => n.to === to)),
    })),
    {
      key: "other",
      title: "Other",
      items: visible.filter((n) => !listed.has(n.to)),
      custom: undefined,
    },
  ].filter((s) => (s.custom ? showProducts : s.items.length > 0));

  const name = me?.display_name || me?.username;
  const sidebar = (
    <nav
      aria-label="Main"
      className="flex h-full flex-col bg-sidebar text-sidebar-fg"
    >
      <div className="flex h-14 shrink-0 items-center justify-between px-4 text-white">
        <Link to="/" aria-label="EasyManager overview">
          <Logo onDark />
        </Link>
        <button
          type="button"
          className="rounded p-1 lg:hidden"
          onClick={() => setMobileOpen(false)}
          aria-label="Close menu"
        >
          <X className="size-5" aria-hidden />
        </button>
      </div>
      <div className="min-h-0 flex-1 overflow-y-auto px-2 py-2">
        {sections.map((sec) =>
          sec.custom ? (
            <SubsystemGroup key={sec.key} title={sec.title ?? ""} open={!collapsed.has(sec.key)} onToggle={() => toggleSection(sec.key)} />
          ) : sec.title ? (
            <NavGroup
              key={sec.key}
              title={sec.title}
              open={
                !collapsed.has(sec.key) ||
                sec.items.some((n) => isActive(n, path))
              }
              onToggle={() => toggleSection(sec.key)}
            >
              {sec.items.map((n) => (
                <NavLink key={n.to} item={n} />
              ))}
            </NavGroup>
          ) : (
            <div key={sec.key} className="space-y-0.5">
              {sec.items.map((n) => (
                <NavLink key={n.to} item={n} />
              ))}
            </div>
          ),
        )}
      </div>
      <div className="border-t border-white/10 px-2 py-2">
        <Link
          to="/profile"
          title="Profile & security"
          className={navItemClasses(path === "/profile")}
        >
          <UserCircle className="size-4 shrink-0" aria-hidden />
          <span className="min-w-0 flex-1">
            <span className="block truncate">{name}</span>
            <span className="block truncate text-xs font-normal text-sidebar-fg/70">
              {me?.display_name ? me.username : "Profile & security"}
            </span>
          </span>
        </Link>
        <button
          type="button"
          onClick={logout}
          className="mt-0.5 flex w-full items-center gap-2.5 rounded-md px-3 py-2 text-sm hover:bg-sidebar-active/60 hover:text-white"
        >
          <LogOut className="size-4" aria-hidden />
          Sign out
        </button>
        {sys?.version && (
          <p className="mono truncate px-3 pt-1.5 text-[11px] text-sidebar-fg/50">
            {sys.version}
          </p>
        )}
      </div>
    </nav>
  );

  return (
    <div className="flex h-full">
      <a
        href="#main"
        className="sr-only focus:not-sr-only focus:fixed focus:top-2 focus:left-2 focus:z-50 focus:rounded focus:bg-surface focus:px-3 focus:py-2"
      >
        Skip to content
      </a>
      <aside className="hidden w-60 shrink-0 lg:block">{sidebar}</aside>
      {mobileOpen && (
        <div className="fixed inset-0 z-40 lg:hidden">
          <div
            className="absolute inset-0 bg-black/50"
            onClick={() => setMobileOpen(false)}
            aria-hidden
          />
          <aside className="relative h-full w-64 shadow-xl">{sidebar}</aside>
        </div>
      )}

      <div className="flex min-w-0 flex-1 flex-col">
        <header className="flex h-14 shrink-0 items-center gap-3 border-b border-line bg-surface px-4">
          <button
            type="button"
            className="rounded-md p-1.5 text-fg-muted hover:bg-surface-3 lg:hidden"
            onClick={() => setMobileOpen(true)}
            aria-label="Open menu"
          >
            <MenuIcon className="size-5" aria-hidden />
          </button>
          <div className="hidden sm:block lg:hidden">
            <Logo />
          </div>
          <div className="flex min-w-0 items-center gap-2.5 text-sm">
            <Activity className="size-4 shrink-0 text-fg-subtle" />
            <span className="truncate font-medium text-fg">
              {sys?.host?.hostname ?? "—"}
            </span>
            {sys?.host && (
              <span className="hidden truncate text-fg-muted md:inline">
                {sys.host.os}
              </span>
            )}
            {sys && !sys.db_ok && (
              <Badge tone="err">Database Unreachable</Badge>
            )}
          </div>
          <div className="flex-1" />
          <SocketStatus />
          <DocsButton active={path === "/docs" || path.startsWith("/docs/")} />
          <ThemeToggle />
        </header>
        <main id="main" className="min-h-0 flex-1 overflow-y-auto">
          {children}
        </main>
      </div>
    </div>
  );
}

export function Page({
  children,
  wide,
  className,
}: {
  children: ReactNode;
  wide?: boolean;
  className?: string;
}) {
  return (
    <div
      className={cn(
        "mx-auto px-4 py-5 sm:px-6 lg:px-8",
        wide ? "max-w-none" : "max-w-[1440px]",
        className,
      )}
    >
      {children}
    </div>
  );
}

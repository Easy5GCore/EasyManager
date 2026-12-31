// The Cluster's second vertical navbar: its pages (the cluster view and the
// unified Dashboards) listed beside the page, in the shared side nav.
import { Link, useRouterState } from "@tanstack/react-router";
import { LayoutDashboard, Network } from "lucide-react";
import { cn } from "@/lib/utils";
import { SideNav, SideNavLabel } from "@/components/layout/SidePanel";

const SECTIONS = [
  { to: "/cluster", label: "Cluster View", icon: Network, exact: true },
  { to: "/cluster/dashboards", label: "Dashboards", icon: LayoutDashboard, exact: false },
] as const;

/** ClusterSections frames a Cluster page with the section list. fill: the page takes the whole height (an embedded view), else it scrolls with the shell. */
export function ClusterSections({ children, fill }: { children: React.ReactNode; fill?: boolean }) {
  const path = useRouterState({ select: (s) => s.location.pathname });
  const active = SECTIONS.find((s) => (s.exact ? path === s.to : path === s.to || path.startsWith(s.to + "/")));
  return (
    <div className={cn("flex min-h-0", fill ? "h-[calc(100vh-3.5rem)]" : "min-h-[calc(100vh-3.5rem)]")}>
      <SideNav id="cluster.sections" title="Cluster" count={SECTIONS.length} label="cluster pages" className="border-r border-line bg-surface-2/40">
        <ul className="space-y-0.5 p-1.5">
          {SECTIONS.map((s) => (
            <li key={s.to}>
              <Link
                to={s.to}
                aria-current={active === s ? "page" : undefined}
                className={cn(
                  "flex items-center gap-2 rounded-md border px-2 py-1.5 text-[13px]",
                  active === s ? "border-accent/40 bg-accent-soft" : "border-transparent hover:bg-surface-3",
                )}
              >
                <s.icon className="size-3.5 shrink-0 text-fg-muted" aria-hidden />
                <SideNavLabel name={s.label} />
              </Link>
            </li>
          ))}
        </ul>
      </SideNav>
      <div className={cn("min-w-0 flex-1", fill ? "flex min-h-0 flex-col" : "")}>{children}</div>
    </div>
  );
}

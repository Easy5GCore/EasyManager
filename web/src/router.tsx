import { lazy, Suspense, useEffect, useRef } from "react";
import { useQueryClient } from "@tanstack/react-query";
import {
  createRootRoute,
  createRoute,
  createRouter,
  Outlet,
  redirect,
} from "@tanstack/react-router";
import type { QueryClient } from "@tanstack/react-query";
import { AppShell } from "@/components/layout/AppShell";
import { Spinner } from "@/components/ui";
import { fetchMe, meKey } from "@/lib/auth";
import { api } from "@/lib/api";
import { LoginPage } from "@/routes/login";
import { StandbyPage, useRole } from "@/routes/standby";
import { SetupPage } from "@/routes/setup";
import { SecuritySetupPage } from "@/routes/security-setup";
import { legacyEpdgPath } from "@/lib/epdgnav";
import { validateClusterSearch, validateDashSearch, validateEpdgSearch, validateSystemSearch } from "@/lib/routesearch";

// Every signed-in page loads on demand (the app shell's Suspense shows a
// spinner meanwhile): several pull in Monaco or other large modules, and the
// first page load should fetch only the shell and the page it opens. Search
// validators come from lib/routesearch so the router needn't load a page to
// check its URL.
const page = <M,>(load: () => Promise<M>, pick: (m: M) => React.ComponentType) =>
  lazy(() => load().then((m) => ({ default: pick(m) })));
const OverviewPage = page(() => import("@/routes/overview"), (m) => m.OverviewPage);
const ClusterPage = page(() => import("@/routes/cluster"), (m) => m.ClusterPage);
const ClusterDashboardsPage = page(() => import("@/routes/cluster-dashboards"), (m) => m.ClusterDashboardsPage);
const AlertsPage = page(() => import("@/routes/alerts"), (m) => m.AlertsPage);
const ConsolePage = page(() => import("@/components/console/ConsolePage"), (m) => m.ConsolePage);
const EpdgPage = page(() => import("@/components/console/EpdgPage"), (m) => m.EpdgPage);
const AgwPage = page(() => import("@/components/console/AgwPage"), (m) => m.AgwPage);
const AdoptPage = page(() => import("@/routes/adopt"), (m) => m.AdoptPage);
const JobsPage = page(() => import("@/routes/jobs"), (m) => m.JobsPage);
const JobPage = page(() => import("@/routes/jobs"), (m) => m.JobPage);
const AuditPage = page(() => import("@/routes/audit"), (m) => m.AuditPage);
const UsersPage = page(() => import("@/routes/users"), (m) => m.UsersPage);
const ServiceAccountsPage = page(() => import("@/routes/service-accounts"), (m) => m.ServiceAccountsPage);
const ProfilePage = page(() => import("@/routes/profile"), (m) => m.ProfilePage);
const SystemPage = page(() => import("@/routes/system"), (m) => m.SystemPage);
const UpgradesPage = page(() => import("@/routes/upgrades"), (m) => m.UpgradesPage);
const DiagnosticsPage = page(() => import("@/routes/diagnostics"), (m) => m.DiagnosticsPage);
const LogsPage = page(() => import("@/routes/logs"), (m) => m.LogsPage);
const BackupsPage = page(() => import("@/routes/backups"), (m) => m.BackupsPage);

// The built-in documentation carries its pages and diagrams; load on demand.
const DocsPage = lazy(() =>
  import("@/routes/docs").then((m) => ({ default: m.DocsPage })),
);

// The API reference reads the live OpenAPI document and bundles the
// try-it console's JSON editor; load on demand.
const ApiDocsPage = lazy(() =>
  import("@/routes/api-docs").then((m) => ({ default: m.ApiDocsPage })),
);
const ApiOperationPage = lazy(() =>
  import("@/routes/api-docs").then((m) => ({ default: m.ApiOperationPage })),
);

/**
 * RootGate shows the standby page on the standby node of a pair (its API
 * answers only the pair's status) and the app everywhere else. When the role
 * changes, everything fetched under the old one is fetched again.
 */
function RootGate() {
  const qc = useQueryClient();
  const role = useRole();
  const standby = role.data?.paired === true && role.data.role !== "active" && role.data.role !== "single";
  const was = useRef<string | undefined>(undefined);
  useEffect(() => {
    const r = role.data?.role;
    if (was.current !== undefined && r !== was.current) void qc.invalidateQueries();
    was.current = r;
  }, [role.data?.role, qc]);
  if (standby && role.data) return <StandbyPage role={role.data.role} peer={role.data.peer_management} />;
  return <Outlet />;
}

export function makeRouter(qc: QueryClient) {
  const root = createRootRoute({ component: RootGate });

  const login = createRoute({
    getParentRoute: () => root,
    path: "/login",
    component: LoginPage,
    validateSearch: (s: Record<string, unknown>): { next?: string } =>
      typeof s.next === "string" ? { next: s.next } : {},
  });
  const setup = createRoute({
    getParentRoute: () => root,
    path: "/setup",
    component: SetupPage,
  });
  const securitySetup = createRoute({
    getParentRoute: () => root,
    path: "/security-setup",
    component: SecuritySetupPage,
    beforeLoad: async () => {
      const me = await qc.fetchQuery({
        queryKey: meKey,
        queryFn: fetchMe,
        staleTime: 0,
      });
      if (!me) throw redirect({ to: "/login" });
      if (!me.mfa_setup_required) throw redirect({ to: "/" });
    },
  });

  const app = createRoute({
    getParentRoute: () => root,
    id: "app",
    beforeLoad: async ({ location }) => {
      const me = await qc.fetchQuery({
        queryKey: meKey,
        queryFn: fetchMe,
        staleTime: 60_000,
      });
      if (!me) {
        const { data } = await api.GET("/setup/status");
        if (data?.needs_setup) throw redirect({ to: "/setup" });
        throw redirect({
          href: `/login?next=${encodeURIComponent(location.href)}`,
        });
      }
      if (me.mfa_setup_required) throw redirect({ to: "/security-setup" });
      return { me };
    },
    component: () => (
      <AppShell>
        <Suspense
          fallback={
            <div className="grid h-64 place-items-center">
              <Spinner />
            </div>
          }
        >
          <Outlet />
        </Suspense>
      </AppShell>
    ),
  });

  const route = <P extends string>(path: P, component: () => React.ReactNode) =>
    createRoute({ getParentRoute: () => app, path, component });

  const tree = root.addChildren([
    login,
    setup,
    securitySetup,
    app.addChildren([
      route("/", () => <OverviewPage />),
      createRoute({
        getParentRoute: () => app,
        path: "/cluster",
        component: () => <ClusterPage />,
        validateSearch: validateClusterSearch,
      }),
      createRoute({
        getParentRoute: () => app,
        path: "/cluster/dashboards",
        component: () => <ClusterDashboardsPage />,
        validateSearch: validateDashSearch,
      }),
      route("/alerts", () => <AlertsPage />),
      route("/adopt", () => <AdoptPage />),
      // The single console: a product's own pages (design section 10).
      // /c/epdg and /c/epdg/<page> (the splat also matches the bare /c/epdg)
      createRoute({
        getParentRoute: () => app,
        path: "/c/epdg/$",
        component: () => <EpdgPage />,
        validateSearch: validateEpdgSearch,
        // the old tab URLs: /c/epdg?tab=logs -> /c/epdg/logs
        beforeLoad: ({ search }) => {
          const to = legacyEpdgPath(search.tab);
          if (to) throw redirect({ to, search: (search.node ? { node: search.node } : {}) as never, replace: true });
        },
      }),
      // /c/agw and /c/agw/<page>: the Wi-Fi gateway (EasyAGW), native like the ePDG
      createRoute({
        getParentRoute: () => app,
        path: "/c/agw/$",
        component: () => <AgwPage />,
        validateSearch: validateEpdgSearch,
      }),
      route("/backups", () => <BackupsPage />),
      route("/logs", () => <LogsPage />),
      route("/upgrades", () => <UpgradesPage />),
      route("/diagnostics", () => <DiagnosticsPage />),
      route("/c/$product", () => <ConsolePage />),
      route("/c/$product/$", () => <ConsolePage />),
      createRoute({
        getParentRoute: () => app,
        path: "/system",
        component: () => <SystemPage />,
        validateSearch: validateSystemSearch,
      }),
      route("/jobs", () => <JobsPage />),
      route("/jobs/$id", () => <JobPage />),
      route("/audit", () => <AuditPage />),
      route("/users", () => <UsersPage />),
      route("/service-accounts", () => <ServiceAccountsPage />),
      route("/profile", () => <ProfilePage />),
      route("/docs", () => <DocsPage />),
      route("/docs/$section/$slug", () => <DocsPage />),
      // Static "api" segment: ranks above /docs/$section/$slug.
      route("/docs/api", () => <ApiDocsPage />),
      route("/docs/api/$operationId", () => <ApiOperationPage />),
    ]),
  ]);

  return createRouter({
    routeTree: tree,
    defaultPreload: "intent",
    context: {},
  });
}

declare module "@tanstack/react-router" {
  interface Register {
    router: ReturnType<typeof makeRouter>;
  }
}

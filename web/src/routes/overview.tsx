import { Link } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import { BellRing, Boxes, CheckCircle2, Gauge, Layers, ListChecks, Server, Tag, Waypoints } from "lucide-react";
import { api, unwrap } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { CLUSTER_READ, CLUSTER_WRITE } from "@/lib/permissions";
import { fleetStats, liveWords, type FleetViewLike } from "@/lib/fleet";
import { fmtRelative } from "@/lib/utils";
import { Page } from "@/components/layout/AppShell";
import { Badge, Button, Card, CardHeader, Empty, PageHeader } from "@/components/ui";
import { jobStatusLabel, jobTone } from "@/components/config/JobProgress";
import { HostCard } from "@/components/overview/HostCard";
import { ServiceCard } from "@/components/overview/ServiceCard";
import { Cell, KpiCard, Split, SplitCard, drill } from "@/components/overview/parts";
import { AlertTable } from "@/components/cluster/AlertList";
import { alertCounts, type AlertsLike } from "@/lib/alerts";
import { useAlerts, useCluster, useNow } from "@/components/cluster/useCluster";

export function OverviewPage() {
  const can = useCan();
  return (
    <Page>
      <PageHeader
        icon={<Gauge className="size-4.5" />}
        title="Overview"
        description="The cluster EasyManager owns at a glance: its pairs, nodes and versions, then this host and the latest jobs."
      />
      {can(CLUSTER_READ) && <ClusterCards />}
      <HostCard />
      <RecentJobs />
    </Page>
  );
}

/** ClusterCards are the cluster's stat cards and versions, or the way to adopt one. */
function ClusterCards() {
  const can = useCan();
  const q = useCluster();
  const alerts = useAlerts();
  const now = useNow();
  const v = q.data as FleetViewLike | undefined;
  if (!v) return null;
  if (!v.adopted) {
    return (
      <Card className="mb-4">
        <Empty icon={<Waypoints className="size-6" />} title="No Cluster Adopted Yet">
          Read an existing Easy5GCore cluster through its packet core: its address, an API token and the core's certificate
          are all it takes. Nothing on the cluster changes.
          {can(CLUSTER_WRITE) && (
            <div className="mt-4">
              <Link to="/adopt">
                <Button variant="primary">Adopt a Cluster</Button>
              </Link>
            </div>
          )}
        </Empty>
      </Card>
    );
  }
  const s = fleetStats(v);
  const live = liveWords(v, now);
  const al = alerts.data as AlertsLike | undefined;
  const ac = alertCounts(al);
  const products = s.versions.length;
  return (
    <>
      <div className="mb-4 grid gap-4 sm:grid-cols-2 xl:grid-cols-5">
        <KpiCard
          label="Pairs Healthy"
          value={
            <span>
              {s.pairsHealthy}
              <span className="text-fg-subtle">/{s.pairsTotal}</span>
            </span>
          }
          sub={s.pairsNotOk.length ? s.pairsNotOk.join(", ") : "Every Pair OK"}
          tip="Pairs whose state is OK as the core reports it, of the pairs in the stack (a pair not set up is not counted)."
          icon={<Layers />}
          tone={s.pairsTotal && s.pairsHealthy === s.pairsTotal ? "ok" : "warn"}
          to="/cluster"
        />
        <KpiCard
          label="Nodes Up"
          value={
            <span>
              {s.nodesUp}
              <span className="text-fg-subtle">/{s.nodesTotal}</span>
            </span>
          }
          sub={s.nodesNotOk.length ? `Not OK: ${s.nodesNotOk.join(", ")}` : "Every Node OK"}
          tip="Nodes whose health is OK in the core's live view: answering, not in fault, reporting no fault. Without a live view nothing is counted as up."
          icon={<Server />}
          tone={s.nodesTotal && s.nodesUp === s.nodesTotal ? "ok" : s.nodesUp === 0 ? "err" : "warn"}
          to="/cluster"
        />
        <KpiCard
          label="Versions"
          value={s.mixed.length ? `${s.mixed.length} Mixed` : "In Step"}
          sub={s.mixed.length ? `Mixed: ${s.mixed.join(", ")}` : `Both Nodes Alike in ${products} ${products === 1 ? "Pair" : "Pairs"}`}
          tip="Whether the two nodes of each pair run the same version. A pair mid-upgrade shows here as mixed."
          icon={<Tag />}
          tone={s.mixed.length ? "warn" : "ok"}
        />
        <KpiCard
          label="Active Alerts"
          value={ac.total}
          sub={ac.total ? `Critical: ${ac.critical}, Warning: ${ac.warning}, Info: ${ac.info}` : "Nothing Needs Attention"}
          tip="Alerts the packet core's nodes raise plus what the cluster view shows: a pair degraded or down, a node in fault or silent, a BGP session not up."
          icon={<BellRing />}
          tone={ac.critical ? "err" : ac.warning ? "warn" : "ok"}
          to="/alerts"
        />
        <KpiCard
          label="Live View"
          value={v.live.ok ? "Live" : v.live.failures ? "Stale" : "Waiting"}
          sub={live.text.replace(/^Live: /, "")}
          tip={`EasyManager polls the packet core's cluster view every ${v.live.interval_seconds} seconds (GET only); the cards fall back to what it stored at the last good poll.`}
          icon={<Boxes />}
          tone={live.tone === "neutral" ? "neutral" : live.tone}
        />
      </div>
      <ServiceCard />
      <Card className="mb-4">
        <CardHeader
          title={
            <span className="flex flex-wrap items-center gap-2">
              <BellRing className="size-4 text-fg-subtle" aria-hidden />
              Active Alerts
              <Badge tone={ac.critical ? "err" : ac.warning ? "warn" : ac.total ? "info" : "ok"}>{ac.total ? `${ac.total} Active` : "None Active"}</Badge>
            </span>
          }
          description="What the core's nodes raise and what the cluster view shows. Open takes you to the product's own page. Channels and rules are on the Alerts page."
          actions={
            <Link to="/alerts" className="text-[12.5px] text-accent hover:underline">
              All Alerts
            </Link>
          }
        />
        {al && al.items.length > 0 ? (
          <AlertTable items={al.items.slice(0, 5)} now={now} />
        ) : (
          <Empty icon={<CheckCircle2 className="size-6 text-ok" />} title="No Active Alerts" />
        )}
      </Card>
      <SplitCard
        className="mb-4"
        icon={<Tag />}
        title="Versions"
        link={
          <Link to="/cluster" className={drill}>
            Cluster
          </Link>
        }
      >
        <Split className="grid-cols-2 xl:grid-cols-4">
          {s.versions.map((x) => (
            <Cell
              key={x.kind}
              label={x.product}
              value={<span className="mono text-[17px]">{x.versions.join(", ")}</span>}
              tone={x.versions.length > 1 ? "warn" : "neutral"}
              sub={x.versions.length > 1 ? "Mixed: Nodes Differ" : "Both Nodes"}
              tip={`The version each node of the ${x.product} pair reports.`}
            />
          ))}
        </Split>
      </SplitCard>
    </>
  );
}

/** RecentJobs is the latest jobs. */
function RecentJobs() {
  const can = useCan();
  const jobs = useQuery({
    queryKey: ["jobs", "recent"],
    queryFn: () => unwrap(api.GET("/jobs", { params: { query: { limit: 8 } } })),
    enabled: can("jobs.read"),
    refetchInterval: 10_000,
  });
  if (!can("jobs.read")) return null;
  return (
    <Card>
      <CardHeader
        title="Recent Jobs"
        actions={
          <Link to="/jobs" className="text-[12.5px] text-accent hover:underline">
            All Jobs
          </Link>
        }
      />
      <ul className="divide-y divide-line/70">
        {(jobs.data ?? []).map((j) => (
          <li key={j.id}>
            <Link to="/jobs/$id" params={{ id: String(j.id) }} className="flex items-center gap-3 px-4 py-2 hover:bg-surface-2/60">
              <ListChecks className="size-3.5 shrink-0 text-fg-subtle" />
              <span className="min-w-0 flex-1 truncate text-[13px]">{j.title}</span>
              <Badge tone={jobTone(j.status)}>{jobStatusLabel[j.status] ?? j.status}</Badge>
              <span className="w-16 shrink-0 text-right text-[11.5px] text-fg-subtle">{fmtRelative(j.created_at)}</span>
            </Link>
          </li>
        ))}
        {jobs.data?.length === 0 && <Empty title="No Jobs Yet" />}
      </ul>
    </Card>
  );
}

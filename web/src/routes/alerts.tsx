import { Link } from "@tanstack/react-router";
import { BellRing, CheckCircle2, Waypoints } from "lucide-react";
import { alertCounts, type AlertsLike } from "@/lib/alerts";
import { fmtTime } from "@/lib/utils";
import { useCan } from "@/lib/auth";
import { CLUSTER_WRITE } from "@/lib/permissions";
import { Page } from "@/components/layout/AppShell";
import { Badge, Button, Callout, Card, CardHeader, Empty, ErrorBox, PageHeader, Spinner } from "@/components/ui";
import { AlertTable } from "@/components/cluster/AlertList";
import { useAlerts, useNow } from "@/components/cluster/useCluster";

/** The Alerts page: what needs attention in the cluster, read-only, refreshed with the poller. */
export function AlertsPage() {
  const q = useAlerts();
  const now = useNow();
  const can = useCan();
  const a = q.data as AlertsLike | undefined;
  const c = alertCounts(a);
  return (
    <Page wide>
      <PageHeader
        icon={<BellRing className="size-4.5" />}
        title="Alerts"
        description="Everything that needs attention in the cluster: the alerts the packet core's nodes raise, and what the cluster view shows (a pair degraded or down, a node in fault or silent, a BGP session not up), refreshed with the poller every 10 seconds."
        actions={a?.adopted ? <Badge tone={c.critical ? "err" : c.warning ? "warn" : c.total ? "info" : "ok"}>{c.total ? `${c.total} Active` : "None Active"}</Badge> : undefined}
      />
      <ErrorBox error={q.error} className="mb-4" />
      {q.isLoading && <Spinner className="m-6" />}
      <Callout tone="info" className="mb-4" title="Telegram Stays Per Product">
        {a?.telegram || "Telegram and other notification channels stay per product in this release: set them up in each product's own settings."} This page lists the alerts; each product still sends its own.
      </Callout>
      {a && !a.adopted && (
        <Card>
          <Empty icon={<Waypoints className="size-6" />} title="No Cluster Adopted">
            There is nothing to watch until a cluster is adopted.
            {can(CLUSTER_WRITE) && (
              <div className="mt-4">
                <Link to="/adopt">
                  <Button variant="primary">Adopt a Cluster</Button>
                </Link>
              </div>
            )}
          </Empty>
        </Card>
      )}
      {a?.adopted && (
        <Card>
          <CardHeader
            title="Active Alerts"
            description={
              <>
                Critical: {c.critical}, Warning: {c.warning}, Info: {c.info}
                {a.polled_at ? `. Worked out at ${fmtTime(a.polled_at)}.` : "."} Open takes you to the product's own page for it.
              </>
            }
          />
          {a.items.length === 0 ? (
            <Empty icon={<CheckCircle2 className="size-6 text-ok" />} title="No Active Alerts">
              Every pair reports healthy and no core node raises an alert.
            </Empty>
          ) : (
            <AlertTable items={a.items} now={now} />
          )}
        </Card>
      )}
    </Page>
  );
}

import { useMemo } from "react";
import { Link, useNavigate, useSearch } from "@tanstack/react-router";
import { Network, Waypoints } from "lucide-react";
import { CLUSTER_KINDS, CLUSTER_TITLES, type ClusterActions, type ClusterKind, type ClusterModel } from "@/lib/cluster";
import { findNode, liveWords, nodeRows, type FleetViewLike } from "@/lib/fleet";
import { useCan } from "@/lib/auth";
import { CLUSTER_WRITE } from "@/lib/permissions";
import { cn, fmtTime } from "@/lib/utils";
import { Page } from "@/components/layout/AppShell";
import { SideNav, SideNavLabel } from "@/components/layout/SidePanel";
import { Badge, Button, Callout, Card, CardHeader, Empty, ErrorBox, PageHeader, Spinner } from "@/components/ui";
import { ClusterDiagram } from "@/components/ha/ClusterDiagram";
import { CONTROL_LATER, ManagerCard, NodeCard, NodeListIcon } from "@/components/cluster/NodeCards";
import { useCluster, useNow } from "@/components/cluster/useCluster";

/** Make Active stays off on every pair while EasyManager reads the cluster only (the shared rule's denied reason). */
const READ_ONLY: ClusterActions = {
  caps: Object.fromEntries(
    CLUSTER_KINDS.map((k) => [k, { denied: { word: "Coming in Control", why: CONTROL_LATER }, block: null }]),
  ) as Record<ClusterKind, { denied: { word: string; why: string }; block: null }>,
  onMakeActive: async () => ({ accepted: false, reason: "coming in Control" }),
};

export function ClusterPage() {
  const q = useCluster();
  const now = useNow();
  const can = useCan();
  const search = useSearch({ strict: false }) as { node?: string };
  const navigate = useNavigate();
  const v = q.data as FleetViewLike | undefined;
  const rows = useMemo(() => nodeRows(v), [v]);
  const picked = search.node === "manager" ? undefined : findNode(rows, search.node);
  const pick = (key: string) => void navigate({ to: "/cluster", search: key === "core-a" ? {} : { node: key }, replace: true });
  const selected = search.node === "manager" ? "manager" : (picked?.key ?? rows[0]?.key ?? "manager");
  const shown = selected === "manager" ? undefined : (picked ?? rows[0]);
  const live = liveWords(v, now);

  return (
    <Page wide>
      <PageHeader
        icon={<Network className="size-4.5" />}
        title="Cluster"
        description="Every pair of the stack as the packet core reports it, refreshed every 10 seconds, and EasyManager beside them as its own single node. Read-only in this release: Make Active comes with Control."
        actions={
          v?.adopted ? (
            <Badge tone={live.tone}>{live.text}</Badge>
          ) : undefined
        }
      />
      <ErrorBox error={q.error} className="mb-4" />
      {q.isLoading && <Spinner className="m-6" />}
      {v && !v.adopted && (
        <Card>
          <Empty icon={<Waypoints className="size-6" />} title="No Cluster Adopted">
            EasyManager reads an existing cluster through its packet core: give it the core's address and an API token, confirm
            the core's certificate, and every pair shows here.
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
      {v?.adopted && (
        <div className="space-y-4">
          {!v.live.ok && v.live.failures > 0 && (
            <Callout tone="warn" title={live.text}>
              {v.live.error || "The core did not answer."} The cards show what EasyManager stored at the last good poll.
            </Callout>
          )}
          <Card>
            <CardHeader
              title="The Cluster at a Glance"
              description={
                <>
                  Every pair of the stack: the packet core, EasyIMS, the ePDG and EasyDNS, each node with its role and addresses, as the
                  core reads them{v.live.polled_at ? ` (polled ${fmtTime(v.live.polled_at)})` : ""}. EasyManager stands beside them as its
                  own single node, in no pair.
                </>
              }
            />
            <div className="p-4">
              {v.live.model ? (
                <ClusterDiagram model={v.live.model as ClusterModel} now={now} here={null} actions={READ_ONLY} manager={{ name: v.manager.hostname, version: v.manager.version, management: v.manager.management, health: "ok" }} />
              ) : (
                <Empty title="Waiting for the Core's First View" />
              )}
            </div>
          </Card>
          <div className="flex min-h-[26rem] overflow-hidden rounded-lg border border-line bg-surface">
            <SideNav id="cluster.nodes" title="Nodes" count={rows.length + 1} label="node list" className="border-r border-line bg-surface-2/40">
              <ul className="space-y-0.5 p-1.5">
                <NodeItem active={selected === "manager"} onClick={() => pick("manager")} name="EasyManager" sub="Single Node" tone="ok" />
                {CLUSTER_KINDS.map((k) => {
                  const of = rows.filter((r) => r.kind === k);
                  if (!of.length) return null;
                  return (
                    <li key={k} className="pt-2">
                      <p className="label-caps px-2 pb-1">{CLUSTER_TITLES[k]}</p>
                      <ul className="space-y-0.5">
                        {of.map((r) => (
                          <NodeItem key={r.key} active={selected === r.key} onClick={() => pick(r.key)} name={r.hostname || r.title} sub={`Node ${r.letter.toUpperCase()}: ${r.roleWord}`} tone={r.roleTone} />
                        ))}
                      </ul>
                    </li>
                  );
                })}
              </ul>
            </SideNav>
            <div className="min-w-0 flex-1 p-4">
              {shown ? <NodeCard n={shown} now={now} /> : <ManagerCard v={v} />}
            </div>
          </div>
        </div>
      )}
    </Page>
  );
}

function NodeItem({ active, onClick, name, sub, tone }: { active: boolean; onClick: () => void; name: string; sub: string; tone: string }) {
  return (
    <li>
      <button
        type="button"
        onClick={onClick}
        aria-current={active ? "true" : undefined}
        className={cn(
          "flex w-full items-center gap-2 rounded-md border px-2 py-1.5 text-left text-[13px]",
          active ? "border-accent/40 bg-accent-soft" : "border-transparent hover:bg-surface-3",
        )}
      >
        <NodeListIcon tone={tone} />
        <span className="flex min-w-0 flex-1 flex-col">
          <SideNavLabel name={name} className="mono text-[12.5px]" />
          <span className="truncate text-[11.5px] text-fg-muted">{sub}</span>
        </span>
      </button>
    </li>
  );
}

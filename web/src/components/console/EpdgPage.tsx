// The ePDG group (design 10.4). The ePDG has no node UI, so EasyManager
// gathers what exists: a native overview of the pair (from the core's cluster
// view: Make Active, floating addresses, node health), the core's own HA page
// (where the ePDG pair is drawn), IMS's Wi-Fi Calling page, and a placeholder
// for the kit's host settings, which come with deploy (P4).
import { useState } from "react";
import { Link, useNavigate, useSearch } from "@tanstack/react-router";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { Radio, Waypoints } from "lucide-react";
import { api, errorMessage, unwrap } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { CLUSTER_CONTROL } from "@/lib/permissions";
import { nodeRows, type FleetViewLike, type NodeRow } from "@/lib/fleet";
import type { ClusterModel } from "@/lib/cluster";
import { ageWords } from "@/lib/cluster";
import { ownedFor } from "@/lib/console";
import { Page } from "@/components/layout/AppShell";
import { Badge, Button, Callout, Card, CardHeader, Confirm, Empty, ErrorBox, PageHeader, Segmented, Spinner, Tip } from "@/components/ui";
import { clusterKey, followSwitchover, useCluster, useNow } from "@/components/cluster/useCluster";
import { roleBadgeTone } from "@/components/cluster/NodeCards";

export type EpdgTab = "overview" | "pair" | "wifi" | "host";
export const EPDG_TABS: { value: EpdgTab; label: string }[] = [
  { value: "overview", label: "Overview" },
  { value: "pair", label: "Pair (Packet Core)" },
  { value: "wifi", label: "Wi-Fi Calling (IMS)" },
  { value: "host", label: "Host Settings" },
];

/** Framed is a product page in a same-origin iframe, without a tree of its own. */
function Framed({ src, title }: { src: string; title: string }) {
  return <iframe title={title} src={src} className="h-[calc(100vh-14rem)] min-h-[28rem] w-full rounded-lg border border-line bg-surface" />;
}

export function EpdgPage() {
  const q = useCluster();
  const v = q.data as FleetViewLike | undefined;
  const search = useSearch({ strict: false }) as { tab?: EpdgTab };
  const navigate = useNavigate();
  const tab: EpdgTab = search.tab ?? "overview";
  const setTab = (t: EpdgTab) => void navigate({ to: "/c/epdg", search: t === "overview" ? {} : { tab: t }, replace: true });
  const needCore = tab === "pair" && v && !ownedFor(v.ownership, "core");
  const needIms = tab === "wifi" && v && !ownedFor(v.ownership, "ims");
  return (
    <Page wide>
      <PageHeader
        icon={<Radio className="size-4.5" />}
        title="ePDG"
        description="The ePDG pair for Wi-Fi calling. It has no web UI of its own: this page gathers what exists, the pair from the cluster view, the packet core's HA page and IMS's Wi-Fi Calling page."
      />
      <div className="mb-4 flex justify-center">
        <Segmented value={tab} onChange={setTab} options={EPDG_TABS} />
      </div>
      <ErrorBox error={q.error} className="mb-4" />
      {q.isLoading && <Spinner className="m-6" />}
      {v && !v.adopted && (
        <Card>
          <Empty icon={<Waypoints className="size-6" />} title="No Cluster Adopted">
            <Link to="/adopt">
              <Button variant="primary">Adopt a Cluster</Button>
            </Link>
          </Empty>
        </Card>
      )}
      {v?.adopted && tab === "overview" && <Overview v={v} />}
      {v?.adopted && tab === "pair" &&
        (needCore ? <NeedOwner what="the packet core" /> : <Framed src="/p/core/ha" title="The packet core's HA page" />)}
      {v?.adopted && tab === "wifi" &&
        (needIms ? <NeedOwner what="EasyIMS" /> : <Framed src="/p/ims/wifi" title="IMS Wi-Fi Calling" />)}
      {v?.adopted && tab === "host" && (
        <Card>
          <CardHeader title="Host Settings" description="The ePDG kit's own settings: site.env, network and the pair." />
          <div className="px-4 py-4">
            <Callout tone="info" title="Comes With Deploy">
              The kit's host settings are changed over SSH, which EasyManager gains when it deploys clusters (phase P4). Until then they stay on the ePDG hosts.
            </Callout>
          </div>
        </Card>
      )}
    </Page>
  );
}

function NeedOwner({ what }: { what: string }) {
  return (
    <Card>
      <Empty icon={<Waypoints className="size-6" />} title={`EasyManager Does Not Own ${what} Yet`}>
        Take ownership on Adopt and Own to open this page here.
        <div className="mt-4">
          <Link to="/adopt">
            <Button variant="primary">Adopt and Own</Button>
          </Link>
        </div>
      </Empty>
    </Card>
  );
}

function Overview({ v }: { v: FleetViewLike }) {
  const now = useNow();
  const can = useCan();
  const qc = useQueryClient();
  const rows = nodeRows(v).filter((r) => r.kind === "epdg");
  const pair = (v.live.model as ClusterModel | null | undefined)?.pairs?.find((p) => p.kind === "epdg");
  const [ask, setAsk] = useState<NodeRow | null>(null);
  const sw = useMutation({
    mutationFn: (n: NodeRow) => unwrap(api.POST("/cluster/switchover", { body: { pair: "epdg", node: n.letter } })),
    onSuccess: (r) => {
      setAsk(null);
      if (r.accepted) {
        followSwitchover();
        void qc.invalidateQueries({ queryKey: clusterKey });
        toast.success("Switchover started");
      } else toast.error(r.reason || "The pair refused the switchover");
    },
  });
  if (rows.length === 0) {
    return (
      <Card>
        <Empty title="No ePDG Pair In This Cluster">The packet core does not report an ePDG pair.</Empty>
      </Card>
    );
  }
  const state = pair?.state ?? v.pairs?.find((p) => p.kind === "epdg")?.state ?? "unknown";
  return (
    <div className="space-y-4">
      <Card>
        <CardHeader
          title={
            <span className="flex flex-wrap items-center gap-2">
              ePDG Pair
              <Badge tone={state === "ok" ? "ok" : state === "degraded" ? "warn" : state === "down" ? "err" : "neutral"}>State: {state}</Badge>
              <Badge tone="info">Controlled Through the Core</Badge>
            </span>
          }
          description={pair?.reason || "Make Active asks the packet core to switch the pair over with the ePDG's switchover key, then follows it until the node reports active."}
        />
        <div className="px-4 py-3 text-[13px]">
          <p className="label-caps pb-1">Floating Addresses</p>
          {pair?.floating && pair.floating.length > 0 ? (
            <ul className="flex flex-wrap gap-2">
              {pair.floating.map((f) => (
                <li key={f.address + f.purpose} className="rounded-md border border-line bg-surface-2 px-2 py-1">
                  <span className="mono">{f.address}</span> <span className="text-fg-muted">{f.purpose}</span>
                  {f.holder && <span className="text-fg-muted">: Node {f.holder.toUpperCase()}</span>}
                </li>
              ))}
            </ul>
          ) : (
            <p className="text-fg-muted">None reported.</p>
          )}
        </div>
      </Card>
      <div className="grid gap-4 lg:grid-cols-2">
        {rows.map((n) => (
          <Card key={n.key} data-node={n.key}>
            <CardHeader
              title={
                <span className="flex flex-wrap items-center gap-2">
                  {n.title}
                  <Badge tone={roleBadgeTone(n.roleTone)}>Role: {n.roleWord}</Badge>
                  <Tip content={n.health.why}>
                    <span>
                      <Badge tone={n.health.tone}>Health: {n.health.word}</Badge>
                    </span>
                  </Tip>
                </span>
              }
              description={<span className="mono">{n.hostname || "Host Name Not Known"}</span>}
              actions={
                n.role !== "active" && can(CLUSTER_CONTROL) ? (
                  <Button size="sm" onClick={() => setAsk(n)}>
                    Make Active
                  </Button>
                ) : undefined
              }
            />
            <dl className="divide-y divide-line/70 text-[13px]">
              {[
                ["MGMT", n.management],
                ["Transit", n.transit],
                ["Loopback", n.loopback],
                ["Version", n.version],
                ["Last Heard", ageWords(n.lastSeen, now)],
              ].map(([k, val]) => (
                <div key={k} className="grid grid-cols-[8rem_1fr] gap-3 px-4 py-1.5">
                  <dt className="text-fg-muted">{k}</dt>
                  <dd className="mono min-w-0 break-words">{val || "—"}</dd>
                </div>
              ))}
            </dl>
          </Card>
        ))}
      </div>
      <Confirm
        open={!!ask}
        onOpenChange={(o) => !o && setAsk(null)}
        title={`Make ${ask?.title ?? "This Node"} Active?`}
        confirmLabel="Make Active"
        loading={sw.isPending}
        onConfirm={() => ask && sw.mutate(ask)}
      >
        The ePDG pair switches over through the packet core: Wi-Fi calling sessions on the current node reconnect. The pair checks the target first and says why when it refuses.
        <ErrorBox error={sw.error ? errorMessage(sw.error) : undefined} className="mt-3" />
      </Confirm>
    </div>
  );
}

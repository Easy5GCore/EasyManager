// The ePDG group (design 10.4). EasyManager owns the ePDG through its
// management API, so its pages are native; the menu is a built-in manifest in the
// products' shape (lib/epdgnav.ts) drawn by the same ProductTree.
import { useMemo, useState } from "react";
import { Link, useNavigate, useRouterState } from "@tanstack/react-router";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { FileText, Activity, Archive, ArrowUpCircle, Boxes, ChevronRight, Cable, Clock, Layers, Scale, History, Flame, GitMerge, HardDrive, KeyRound, Network, Power, Radio, ScrollText, Server, Settings2, ShieldCheck, Users, Waypoints, Wifi, type LucideIcon } from "lucide-react";
import { api, errorMessage, unwrap } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { CLUSTER_CONTROL } from "@/lib/permissions";
import { nodeRows, type FleetViewLike, type NodeRow } from "@/lib/fleet";
import type { ClusterModel } from "@/lib/cluster";
import { ageWords } from "@/lib/cluster";
import { ownedFor, productPathOf } from "@/lib/console";
import { EPDG_MANIFEST, epdgPageFor, epdgRoute, type EpdgPageKey } from "@/lib/epdgnav";
import { SideNav } from "@/components/layout/SidePanel";
import { ProductTree } from "@/components/console/ConsolePage";
import { Page } from "@/components/layout/AppShell";
import { Badge, Button, Callout, Card, CardHeader, Confirm, Empty, ErrorBox, PageHeader, Segmented, Spinner, Tip } from "@/components/ui";
import { clusterKey, followSwitchover, useCluster, useNow } from "@/components/cluster/useCluster";
import { ownedLetters, type EpdgNode } from "@/lib/epdg";
import { BackupsTab, CertsTab, HATab, LogsTab, OwnedOverview, ServicesTab, SettingsTab, UpgradeTab } from "@/components/console/EpdgOwned";
import { FilesTab } from "@/components/console/EpdgFiles";
import { BucketsPage } from "@/components/console/EpdgBuckets";
import { BalancePage } from "@/components/console/EpdgBalance";
import { HistoryPage } from "@/components/console/EpdgHistory";
import { ConfigTab, HealthTiles, DataPlaneTab, SessionsTab, SubscribersTab } from "@/components/console/EpdgViews";
import { AccessPanel } from "@/components/os/AccessPanel";
import { EpdgLogFiles } from "@/components/os/EpdgLogFiles";
import { FirewallPanel } from "@/components/os/FirewallPanel";
import { HostTimePanel } from "@/components/os/HostTimePanel";
import { LogDestinationsPanel } from "@/components/os/LogDestinationsPanel";
import { ManagementPanel } from "@/components/os/ManagementPanel";
import { StoragePanel } from "@/components/os/StoragePanel";
import { UpdatesPowerPanel } from "@/components/os/UpdatesPowerPanel";
import { epdgOsClient } from "@/lib/osclient";
import { SYSTEM_POWER, SYSTEM_WRITE } from "@/lib/permissions";
import { roleBadgeTone } from "@/components/cluster/NodeCards";

const PAGE_ICONS: Record<EpdgPageKey, LucideIcon> = {
  overview: Radio, subscribers: Users, sessions: Network, dataplane: Activity, buckets: Layers, balance: Scale, history: History, logs: ScrollText,
  "epdg-settings": Settings2, "aaa-settings": KeyRound, files: FileText, settings: Server, certs: ShieldCheck,
  services: Boxes, backups: Archive, ha: GitMerge, upgrade: ArrowUpCircle, pair: GitMerge, wifi: Wifi,
  "os-host": Clock, "os-updates": Power, "os-storage": HardDrive, "os-access": KeyRound, "os-firewall": Flame, "os-network": Cable, "os-logs": ScrollText,
};

/** EpdgPage is /c/epdg and /c/epdg/<page>: the same console layout as the products (tree column, breadcrumb bar, Node A/B switch), with the ePDG's built-in manifest. */
export function EpdgPage() {
  const q = useCluster();
  const v = q.data as FleetViewLike | undefined;
  const loc = useRouterState({ select: (s) => ({ pathname: s.location.pathname, search: s.location.searchStr }) });
  const navigate = useNavigate();
  const parsed = productPathOf(loc.pathname, loc.search);
  const urlNode = parsed?.node ?? "";
  const path = (parsed?.path ?? "/").split("?")[0];
  const def = epdgPageFor(path);
  const key: EpdgPageKey = def?.key ?? "overview";
  const own = v?.ownership?.find((o) => o.product === "epdg");
  const nodes = ownedLetters(own);
  const node: EpdgNode = urlNode && nodes.includes(urlNode) ? urlNode : (nodes[0] ?? "a");
  const can = useCan();
  const osClient = useMemo(() => epdgOsClient(node), [node]);
  const osWrite = can(SYSTEM_WRITE);
  const osPower = can(SYSTEM_POWER);
  const nodeScoped = def?.scope === "node" && nodes.length > 1;
  const setNode = (n: EpdgNode) => void navigate({ to: epdgRoute(path), search: (n === nodes[0] ? {} : { node: n }) as never, replace: true });
  const ownedPage = !["overview", "pair", "wifi"].includes(key);
  const needCore = key === "pair" && v && !ownedFor(v.ownership, "core");
  const needIms = key === "wifi" && v && !ownedFor(v.ownership, "ims");
  const Icon = PAGE_ICONS[key];
  const count = EPDG_MANIFEST.sections.reduce((n, s) => n + s.items.length, 0);
  return (
    <div className="flex h-[calc(100vh-3.5rem)] min-h-0">
      <SideNav id="console.epdg" title="ePDG" count={count} label="ePDG pages" className="border-r border-line bg-surface-2/40">
        <ProductTree product="epdg" sections={EPDG_MANIFEST.sections} current={path} />
      </SideNav>
      <div className="flex min-w-0 flex-1 flex-col">
        <div className="flex h-10 shrink-0 items-center gap-2 border-b border-line bg-surface px-4 text-[13px]">
          <span className="font-medium">ePDG</span>
          {def && (
            <>
              <ChevronRight className="size-3.5 text-fg-subtle" aria-hidden />
              <span className="text-fg-muted">{def.label}</span>
            </>
          )}
          <span className="flex-1" />
          {nodeScoped ? (
            <Segmented value={node} onChange={setNode} options={nodes.map((n) => ({ value: n, label: `Node ${n.toUpperCase()}` }))} />
          ) : (
            def && <Badge tone="info">Pair: Active Node</Badge>
          )}
        </div>
        <div className="min-h-0 flex-1 overflow-auto">
          <Page wide>
            {def && key !== "pair" && key !== "wifi" && <PageHeader icon={<Icon className="size-4.5" />} title={def.label} description={def.description} />}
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
            {v?.adopted && key === "overview" && <Overview v={v} />}
            {key === "overview" && nodes.length > 0 && (
              <div className="mt-4 space-y-4">
                <HealthTiles />
                {nodes.map((n) => (
                  <OwnedOverview key={n} node={n} />
                ))}
              </div>
            )}
            {v?.adopted && key === "pair" && (needCore ? <NeedOwner what="the packet core" /> : <Framed src="/p/core/ha" title="The packet core's HA page" />)}
            {v?.adopted && key === "wifi" && (needIms ? <NeedOwner what="EasyIMS" /> : <Framed src="/p/ims/wifi" title="IMS Wi-Fi Calling" />)}
            {ownedPage &&
              (nodes.length === 0 ? (
                <NeedOwner what="an ePDG node" />
              ) : (
                <>
                  {own?.state === "partly_owned" && <Callout tone="warn" className="mb-3" title="Partly Owned">EasyManager owns node {nodes[0].toUpperCase()} only. Claim the other node on Adopt and Own to manage the whole pair.</Callout>}
                  {key === "subscribers" && <SubscribersTab />}
                  {key === "sessions" && <SessionsTab />}
                  {key === "dataplane" && <DataPlaneTab />}
                  {key === "buckets" && <BucketsPage />}
                  {key === "balance" && <BalancePage />}
                  {key === "history" && <HistoryPage />}
                  {key === "epdg-settings" && <ConfigTab nodes={nodes} kind="epdg" />}
                  {key === "aaa-settings" && <ConfigTab nodes={nodes} kind="aaa" />}
                  {key === "files" && <FilesTab node={node} />}
                  {key === "settings" && <SettingsTab node={node} />}
                  {key === "services" && <ServicesTab node={node} />}
                  {key === "logs" && <LogsTab node={node} />}
                  {key === "backups" && <BackupsTab node={node} />}
                  {key === "ha" && <HATab node={node} nodes={nodes} />}
                  {key === "certs" && <CertsTab node={node} />}
                  {key === "upgrade" && <UpgradeTab node={node} nodes={nodes} />}
                  {key === "os-host" && <HostTimePanel client={osClient} write={osWrite} />}
                  {key === "os-updates" && <UpdatesPowerPanel client={osClient} write={osWrite} power={osPower} />}
                  {key === "os-storage" && <StoragePanel client={osClient} write={osWrite} />}
                  {key === "os-access" && <AccessPanel client={osClient} write={osWrite} />}
                  {key === "os-firewall" && <FirewallPanel client={osClient} write={osWrite} />}
                  {key === "os-network" && <ManagementPanel client={osClient} write={osWrite} />}
                  {key === "os-logs" && (
                    <div className="space-y-5">
                      <LogDestinationsPanel client={osClient} write={osWrite} />
                      <EpdgLogFiles node={node} />
                    </div>
                  )}
                </>
              ))}
          </Page>
        </div>
      </div>
    </div>
  );
}

/** Framed is a product page in a same-origin iframe, without a tree of its own. */
function Framed({ src, title }: { src: string; title: string }) {
  return <iframe title={title} src={src} className="h-[calc(100vh-14rem)] min-h-[28rem] w-full rounded-lg border border-line bg-surface" />;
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
        <Empty title="No ePDG In This Cluster">The packet core does not report an ePDG.</Empty>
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
              <Badge tone={v.ownership?.find((o) => o.product === "epdg")?.state === "owned" ? "ok" : v.ownership?.find((o) => o.product === "epdg")?.state === "partly_owned" ? "warn" : "info"}>{v.ownership?.find((o) => o.product === "epdg")?.label ?? "Through Core"}</Badge>
            </span>
          }
          description={pair?.reason || "Make Active runs the active node's own switchover when EasyManager owns it, and otherwise asks the packet core to switch the pair over with the ePDG's switchover key; either way it follows until the node reports active."}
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
        The ePDG pair switches over: Wi-Fi calling sessions on the current node reconnect. The pair checks the target first and says why when it refuses.
        <ErrorBox error={sw.error ? errorMessage(sw.error) : undefined} className="mt-3" />
      </Confirm>
    </div>
  );
}

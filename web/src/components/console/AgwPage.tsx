// The Wi-Fi Gateway group (EasyAGW, Hotspot 2.0 / trusted Wi-Fi access). EasyManager owns the gateway's nodes through
// their management API, so every page is native; the menu is a built-in manifest in the products' shape
// (lib/agwnav.ts) drawn by the same ProductTree. The kit pages the ePDG and the gateway share (site settings, services,
// logs, backups, managed files) are the ePDG's, pointed at the gateway by KitContext.
import { useMemo, useState } from "react";
import { Link, useNavigate, useRouterState } from "@tanstack/react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import {
  Activity, Archive, ArrowUpCircle, Boxes, Cable, ChevronRight, Clock, FileText, Flame, GitMerge, HardDrive, History, KeyRound, Lock, Network, Power,
  QrCode, Radio, Router, ScrollText, Server, Settings2, ShieldCheck, SlidersHorizontal, Waypoints, Wifi, type LucideIcon,
} from "lucide-react";
import { api, ApiError, errorMessage, unwrap } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { CLUSTER_CONTROL, SYSTEM_POWER, SYSTEM_WRITE } from "@/lib/permissions";
import type { FleetViewLike } from "@/lib/fleet";
import { productPathOf } from "@/lib/console";
import { ownedLetters } from "@/lib/epdg";
import { kitOsClient } from "@/lib/osclient";
import { AGW_MANIFEST, agwPageFor, agwRoute, type AgwPageKey } from "@/lib/agwnav";
import { accessModeLabel, agwFetch, byModeRows, roleTone, stateTone, useAgwLive, type AgwNode, type AgwNodeLive, type AgwPairLike, type AgwStatusLive } from "@/lib/agw";
import { SideNav } from "@/components/layout/SidePanel";
import { Page } from "@/components/layout/AppShell";
import { ProductTree } from "@/components/console/ConsolePage";
import { Badge, Button, Callout, Card, CardHeader, Confirm, Empty, ErrorBox, PageHeader, Segmented, Spinner } from "@/components/ui";
import { clusterKey, followSwitchover, useCluster } from "@/components/cluster/useCluster";
import { KitContext } from "@/components/console/KitContext";
import { BackupsTab, LogsTab, ServicesTab, SettingsTab } from "@/components/console/EpdgOwned";
import { FilesTab } from "@/components/console/EpdgFiles";
import { PasspointPage } from "@/components/console/AgwPasspoint";
import { AgwAccessPointsPage, AgwAuthPage, AgwDataPlanePage, AgwHealthTiles, AgwHistoryPage, AgwSessionsPage, AgwTunnelsLivePage } from "@/components/console/AgwMonitor";
import { AgwAccessModePage, AgwApSecretsPage, AgwCertificatesPage, AgwGatewaySettingsPage, AgwRadSecPage, AgwSsidsPage, AgwTunnelSettingsPage } from "@/components/console/AgwConfig";
import { AgwCoreTwagPage, AgwHAPage, AgwUpgradePage } from "@/components/console/AgwSystem";
import { AccessPanel } from "@/components/os/AccessPanel";
import { FirewallPanel } from "@/components/os/FirewallPanel";
import { HostTimePanel } from "@/components/os/HostTimePanel";
import { LogDestinationsPanel } from "@/components/os/LogDestinationsPanel";
import { ManagementPanel } from "@/components/os/ManagementPanel";
import { StoragePanel } from "@/components/os/StoragePanel";
import { UpdatesPowerPanel } from "@/components/os/UpdatesPowerPanel";

const PAGE_ICONS: Record<AgwPageKey, LucideIcon> = {
  overview: Wifi, sessions: Network, aps: Router, auth: KeyRound, "tunnels-live": Cable, dataplane: Activity, history: History, logs: ScrollText,
  "gateway-settings": Settings2, "access-mode": SlidersHorizontal, ssids: Radio, "ap-secrets": Lock, radsec: ShieldCheck, tunnels: Cable, passpoint: QrCode,
  files: FileText, settings: Server, certs: ShieldCheck,
  services: Boxes, backups: Archive, ha: GitMerge, upgrade: ArrowUpCircle,
  "os-host": Clock, "os-updates": Power, "os-storage": HardDrive, "os-access": KeyRound, "os-firewall": Flame, "os-network": Cable, "os-logs": ScrollText,
  sta: KeyRound, twag: Waypoints,
};

/** Pages that act on one node (a Node A/B switch on a pair); the rest are pair-wide. */
const OS_KEYS: AgwPageKey[] = ["os-host", "os-updates", "os-storage", "os-access", "os-firewall", "os-network", "os-logs"];

/** AgwPage is /c/agw and /c/agw/<page>. */
export function AgwPage() {
  const q = useCluster();
  const v = q.data as FleetViewLike | undefined;
  const loc = useRouterState({ select: (s) => ({ pathname: s.location.pathname, search: s.location.searchStr }) });
  const navigate = useNavigate();
  const parsed = productPathOf(loc.pathname, loc.search);
  const urlNode = parsed?.node ?? "";
  const path = (parsed?.path ?? "/").split("?")[0];
  const def = agwPageFor(path);
  const key: AgwPageKey = def?.key ?? "overview";
  const own = v?.ownership?.find((o) => o.product === "agw");
  const nodes = ownedLetters(own) as AgwNode[];
  const node: AgwNode = urlNode && nodes.includes(urlNode) ? urlNode : (nodes[0] ?? "a");
  const can = useCan();
  const osClient = useMemo(() => kitOsClient("agw", node), [node]);
  const osWrite = can(SYSTEM_WRITE);
  const osPower = can(SYSTEM_POWER);
  const nodeScoped = def?.scope === "node" && nodes.length > 1;
  const setNode = (n: AgwNode) => void navigate({ to: agwRoute(path), search: (n === nodes[0] ? {} : { node: n }) as never, replace: true });
  const Icon = PAGE_ICONS[key];
  const count = AGW_MANIFEST.sections.reduce((n, s) => n + s.items.length, 0);
  return (
    <KitContext.Provider value="agw">
      <div className="flex h-[calc(100vh-3.5rem)] min-h-0">
        <SideNav id="console.agw" title="Wi-Fi Gateway" count={count} label="Wi-Fi Gateway pages" className="border-r border-line bg-surface-2/40">
          <ProductTree product="agw" sections={AGW_MANIFEST.sections} current={path} />
        </SideNav>
        <div className="flex min-w-0 flex-1 flex-col">
          <div className="flex h-10 shrink-0 items-center gap-2 border-b border-line bg-surface px-4 text-[13px]">
            <span className="font-medium">Wi-Fi Gateway</span>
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
              def && nodes.length > 0 && <Badge tone="info">Pair: Active Node</Badge>
            )}
          </div>
          <div className="min-h-0 flex-1 overflow-auto">
            <Page wide>
              {def && <PageHeader icon={<Icon className="size-4.5" />} title={def.label} description={def.description} />}
              <ErrorBox error={q.error} className="mb-4" />
              {q.isLoading && <Spinner className="m-6" />}
              {v && nodes.length === 0 ? (
                <NotOwned />
              ) : (
                v && (
                  <>
                    {own?.state === "partly_owned" && (
                      <Callout tone="warn" className="mb-3" title="Partly Owned">
                        EasyManager owns node {nodes[0].toUpperCase()} only. Claim the other node on Adopt and Own to manage the whole pair.
                      </Callout>
                    )}
                    {key === "overview" && <AgwOverview nodes={nodes} />}
                    {key === "sessions" && <AgwSessionsPage />}
                    {key === "aps" && <AgwAccessPointsPage />}
                    {key === "auth" && <AgwAuthPage />}
                    {key === "tunnels-live" && <AgwTunnelsLivePage />}
                    {key === "dataplane" && <AgwDataPlanePage />}
                    {key === "history" && <AgwHistoryPage />}
                    {key === "logs" && <LogsTab node={node} />}
                    {key === "gateway-settings" && <AgwGatewaySettingsPage />}
                    {key === "access-mode" && <AgwAccessModePage nodes={nodes} />}
                    {key === "ssids" && <AgwSsidsPage />}
                    {key === "ap-secrets" && <AgwApSecretsPage />}
                    {key === "radsec" && <AgwRadSecPage node={node} nodes={nodes} />}
                    {key === "tunnels" && <AgwTunnelSettingsPage nodes={nodes} />}
                    {key === "passpoint" && <PasspointPage />}
                    {key === "files" && <FilesTab node={node} />}
                    {key === "settings" && <SettingsTab node={node} />}
                    {key === "certs" && <AgwCertificatesPage node={node} />}
                    {key === "services" && <ServicesTab node={node} />}
                    {key === "backups" && <BackupsTab node={node} />}
                    {key === "ha" && <AgwHAPage nodes={nodes} />}
                    {key === "upgrade" && <AgwUpgradePage nodes={nodes} />}
                    {key === "twag" && <AgwCoreTwagPage />}
                    {OS_KEYS.includes(key) && (
                      <KitOS node={node}>
                        {key === "os-host" && <HostTimePanel client={osClient} write={osWrite} />}
                        {key === "os-updates" && <UpdatesPowerPanel client={osClient} write={osWrite} power={osPower} />}
                        {key === "os-storage" && <StoragePanel client={osClient} write={osWrite} />}
                        {key === "os-access" && <AccessPanel client={osClient} write={osWrite} />}
                        {key === "os-firewall" && <FirewallPanel client={osClient} write={osWrite} />}
                        {key === "os-network" && <ManagementPanel client={osClient} write={osWrite} />}
                        {key === "os-logs" && <LogDestinationsPanel client={osClient} write={osWrite} />}
                      </KitOS>
                    )}
                  </>
                )
              )}
            </Page>
          </div>
        </div>
      </div>
    </KitContext.Provider>
  );
}

/** KitOS shows the operating system panels when the node's kit has the operating system API, and says so otherwise. */
function KitOS({ node, children }: { node: AgwNode; children: React.ReactNode }) {
  const probe = useQuery({
    queryKey: ["agw-os-probe", node],
    queryFn: async () => {
      try {
        await agwFetch(node, "/api/v1/system/host");
        return true;
      } catch (e) {
        if (e instanceof ApiError && (e.status === 404 || e.status === 405)) return false;
        throw e;
      }
    },
    retry: false,
    staleTime: 60_000,
  });
  if (probe.isLoading) return <Spinner className="m-4" />;
  if (probe.data === false) {
    return (
      <Callout tone="info" title="Not In This Gateway Kit Yet">
        Node {node.toUpperCase()}'s gateway kit has no operating system API yet (the ePDG kit's /api/v1/system calls). Upgrade the kit on the Upgrade page
        once a release has it: this page then manages the host name and time, updates and power, storage, SSH access, the firewall, the management
        network and the log destinations, like the ePDG's.
      </Callout>
    );
  }
  return (
    <>
      <ErrorBox error={probe.error} className="mb-3" />
      {children}
    </>
  );
}

function NotOwned() {
  return (
    <Card>
      <Empty icon={<Wifi className="size-6" />} title="EasyManager Does Not Own A Wi-Fi Gateway Yet">
        Add the gateway on Adopt and Own (Add Product: Wi-Fi Gateway): one or two hosts, each claimed with its owner code, the kit installed by Git
        ref, the site settings written and the pair made, all through the gateway's management API.
        <div className="mt-4">
          <Link to="/adopt">
            <Button variant="primary">Adopt and Own</Button>
          </Link>
        </div>
      </Empty>
    </Card>
  );
}

// ---------------------------------------------------------------- overview

function AgwOverview({ nodes }: { nodes: AgwNode[] }) {
  const live = useAgwLive<AgwStatusLive>("status");
  const s = live.data;
  const pair = s?.pair ?? null;
  return (
    <div className="space-y-4">
      <ErrorBox error={live.error ?? undefined} />
      {!s && live.isLoading && <Spinner className="m-6" />}
      {s && <PairCard pair={pair} />}
      <AgwHealthTiles />
      {s && (
        <div className="grid gap-4 lg:grid-cols-2">
          {nodes.map((n) => (
            <NodeCard key={n} n={s.nodes.find((x) => x.node === n) ?? { node: n, ok: false, error: "No answer yet" }} pair={pair} paired={nodes.length > 1} />
          ))}
        </div>
      )}
      <RelatedCard />
    </div>
  );
}

function Row({ k, children }: { k: string; children: React.ReactNode }) {
  return (
    <div className="grid grid-cols-[10rem_1fr] gap-3 px-4 py-1.5">
      <dt className="text-fg-muted">{k}</dt>
      <dd className="min-w-0 break-words">{children}</dd>
    </div>
  );
}

function PairCard({ pair }: { pair: AgwPairLike | null }) {
  const a = pair?.agw;
  const state = pair?.state ?? "unknown";
  return (
    <Card>
      <CardHeader
        title={
          <span className="flex flex-wrap items-center gap-2">
            {pair?.paired ? "Wi-Fi Gateway Pair" : "Wi-Fi Gateway"}
            <Badge tone={stateTone(state)}>State: {state === "ok" ? "OK" : state.charAt(0).toUpperCase() + state.slice(1)}</Badge>
            {pair?.active && <Badge tone="ok">Active: Node {pair.active.toUpperCase()}</Badge>}
          </span>
        }
        description={pair?.reason || "The access points authenticate phones against the gateway's RADIUS address; the gateway asks the ePDG pair's AAA over STa and opens the phones' sessions on the packet core over S2a."}
      />
      <dl className="divide-y divide-line/70 text-[13px]">
        <Row k="Sessions">
          <span className="flex flex-wrap gap-2">
            <Badge tone="info">Total: {a?.sessions ?? 0}</Badge>
            {byModeRows(a?.by_access_mode).map((r) => (
              <Badge key={r.mode} tone="neutral">
                {r.label}: {r.count}
              </Badge>
            ))}
          </span>
        </Row>
        <Row k="Default Access Mode">{accessModeLabel(a?.default_mode)}</Row>
        <Row k="STa To The AAA">
          <Badge tone={a?.aaa?.connected ? "ok" : "err"}>{a?.aaa?.connected ? "Open" : "Closed"}</Badge> <span className="mono">{a?.aaa?.address || "—"}</span>
        </Row>
        <Row k="S2a To The Core">
          <Badge tone={stateTone(a?.s2a?.echo)}>Echo: {a?.s2a?.echo ? a.s2a.echo.charAt(0).toUpperCase() + a.s2a.echo.slice(1) : "Not Known"}</Badge> <span className="mono">{a?.s2a?.peer || "—"}</span>
        </Row>
        <Row k="Tunnels">{a?.tunnels ?? 0}</Row>
        <Row k="RadSec">
          <Badge tone={a?.radsec ? "ok" : "neutral"}>{a?.radsec ? "On" : "Off"}</Badge>
        </Row>
        <Row k="Floating Addresses">
          {pair?.floating && pair.floating.length > 0 ? (
            <span className="flex flex-wrap gap-2">
              {pair.floating.map((f) => (
                <span key={f.address + f.purpose} className="rounded-md border border-line bg-surface-2 px-2 py-0.5">
                  <span className="mono">{f.address}</span> <span className="text-fg-muted">{f.purpose === "radius" ? "RADIUS" : f.purpose}</span>
                  {f.holder && <span className="text-fg-muted">: Node {f.holder.toUpperCase()}</span>}
                </span>
              ))}
            </span>
          ) : (
            <span className="text-fg-muted">None Reported</span>
          )}
        </Row>
      </dl>
    </Card>
  );
}

function NodeCard({ n, pair, paired }: { n: AgwNodeLive; pair: AgwPairLike | null; paired: boolean }) {
  const can = useCan();
  const qc = useQueryClient();
  const [ask, setAsk] = useState(false);
  const st = n.status;
  const role = n.ha?.status?.role || st?.role || (paired ? "unknown" : "single");
  const d = st?.twag;
  const sw = useMutation({
    mutationFn: () => unwrap(api.POST("/cluster/switchover", { body: { pair: "agw", node: n.node } })),
    onSuccess: (r) => {
      setAsk(false);
      if (r.accepted) {
        followSwitchover();
        void qc.invalidateQueries({ queryKey: clusterKey });
        toast.success("Switchover started");
      } else toast.error(r.reason || "The pair refused the switchover");
    },
  });
  const pn = pair?.nodes?.find((x) => (x.letter ?? x.id) === n.node);
  return (
    <Card data-node={n.node}>
      <CardHeader
        title={
          <span className="flex flex-wrap items-center gap-2">
            Node {n.node.toUpperCase()}
            <Badge tone={roleTone(role)}>Role: {role.charAt(0).toUpperCase() + role.slice(1)}</Badge>
            <Badge tone={n.ok ? "ok" : "err"}>{n.ok ? "Answers" : "Does Not Answer"}</Badge>
          </span>
        }
        description={<span className="mono">{st?.node?.name || pn?.hostname || "Host Name Not Known"}</span>}
        actions={
          paired && role !== "active" && can(CLUSTER_CONTROL) ? (
            <Button size="sm" onClick={() => setAsk(true)} disabled={pair?.switch?.available === false} title={pair?.switch?.available === false ? pair?.switch?.reason : undefined}>
              Make Active
            </Button>
          ) : undefined
        }
      />
      {n.error && <ErrorBox error={n.error} className="mx-4 my-2" />}
      <dl className="divide-y divide-line/70 text-[13px]">
        <Row k="Management">
          <span className="mono">{st?.node?.management || pn?.management || "—"}</span>
        </Row>
        <Row k="Loopback">
          <span className="mono">{pn?.loopback || "—"}</span>
        </Row>
        <Row k="Kit">
          <span className="mono">{st?.kit?.describe || st?.kit?.commit?.slice(0, 12) || "—"}</span>
          {st?.kit?.dirty && (
            <Badge tone="warn" className="ml-2">
              Local Changes
            </Badge>
          )}
        </Row>
        <Row k="Daemon">
          {d ? (
            <span className="mono">{d.build?.version || "Running"}</span>
          ) : (
            <span className="text-fg-muted">{st?.twag_error || (role === "standby" ? "Stopped (Standby)" : "Not Known")}</span>
          )}
        </Row>
        <Row k="Sessions">{d?.sessions?.total ?? 0}</Row>
        <Row k="STa">
          <Badge tone={stateTone(d?.sta?.state)}>{d?.sta?.state ? d.sta.state.charAt(0).toUpperCase() + d.sta.state.slice(1) : "Not Known"}</Badge>
          {d?.sta?.last_error && <span className="ml-2 text-err">{d.sta.last_error}</span>}
        </Row>
        <Row k="S2a Echo">
          <Badge tone={stateTone(d?.s2a?.echo)}>{d?.s2a?.echo ? d.s2a.echo.charAt(0).toUpperCase() + d.s2a.echo.slice(1) : "Not Known"}</Badge>
        </Row>
        <Row k="GTP Device">
          <Badge tone={d?.gtp0?.up ? "ok" : d ? "err" : "neutral"}>{d?.gtp0?.up ? "Up" : d ? "Down" : "Not Known"}</Badge>
        </Row>
        <Row k="RADIUS Address">
          <span className="mono">{st?.floating?.address || "—"}</span>
          {st?.floating?.address && (
            <Badge tone={st.floating.present ? "ok" : "neutral"} className="ml-2">
              {st.floating.present ? "Held Here" : "Not Held Here"}
            </Badge>
          )}
        </Row>
      </dl>
      <Confirm open={ask} onOpenChange={setAsk} title={`Make Node ${n.node.toUpperCase()} Active?`} confirmLabel="Make Active" loading={sw.isPending} onConfirm={() => sw.mutate()}>
        The gateway pair switches over: the RADIUS address moves to node {n.node.toUpperCase()}, and the phones on the Wi-Fi authenticate again. The
        pair checks the target first and says why when it refuses.
        <ErrorBox error={sw.error ? errorMessage(sw.error) : undefined} className="mt-3" />
      </Confirm>
    </Card>
  );
}

function RelatedCard() {
  return (
    <Card>
      <CardHeader title="Related" description="The gateway works with two other pairs of the cluster: the ePDG pair's AAA answers its STa requests, and the packet core accepts its S2a sessions." />
      <div className="flex flex-wrap gap-2 px-4 py-3">
        <Link to="/c/epdg/aaa-settings">
          <Button size="sm">STa: ePDG AAA Settings</Button>
        </Link>
        <Link to={"/c/agw/related/twag" as "/c/agw/$"}>
          <Button size="sm">TWAG: Packet Core</Button>
        </Link>
        <Link to="/c/agw/ha">
          <Button size="sm">High Availability</Button>
        </Link>
      </div>
    </Card>
  );
}

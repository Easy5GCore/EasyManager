// Cluster > Dashboards: every Grafana dashboard of every product (Packet
// Core, IMS, DNS) and every node in one page, found live through each
// product's Grafana search and shown through EasyManager's product proxy,
// in kiosk mode, in EasyManager's theme. See lib/dashboards.ts.
import { useMemo, useState } from "react";
import { Link, useNavigate, useSearch } from "@tanstack/react-router";
import { useQueries, useQuery } from "@tanstack/react-query";
import { ExternalLink, LayoutDashboard, Search, Waypoints } from "lucide-react";
import { useCan } from "@/lib/auth";
import { CLUSTER_READ } from "@/lib/permissions";
import { useTheme } from "@/lib/theme";
import { cn } from "@/lib/utils";
import {
  RANGES,
  DEFAULT_RANGE,
  NO_GRAFANA,
  dashboardMetaUrl,
  dashboardUrl,
  filterHits,
  groupByFolder,
  mainDashboard,
  nodeVars,
  parseSearch,
  pickNode,
  problemDetail,
  productTargets,
  searchUrl,
  stateView,
  templatingVars,
  type DashHit,
  type DashSearch,
  type GrafanaState,
  type GrafanaProduct,
  type NodeTarget,
  type ProductTarget,
} from "@/lib/dashboards";
import type { FleetViewLike } from "@/lib/fleet";
import { SideNav, SideNavLabel } from "@/components/layout/SidePanel";
import { Badge, Button, Callout, Card, Empty, Input, Segmented, Spinner } from "@/components/ui";
import { ClusterSections } from "@/components/cluster/ClusterSections";
import { useCluster } from "@/components/cluster/useCluster";

/** The page's reads are refreshed this often, so a Grafana that stops answering turns red within it. */
const REFRESH_MS = 5000;

async function getJson(url: string): Promise<unknown> {
  const r = await fetch(url, { credentials: "same-origin", headers: { Accept: "application/json" } });
  let body: unknown = null;
  try {
    body = await r.json();
  } catch {
    /* not JSON: the status says it */
  }
  if (!r.ok) throw new Error(problemDetail(r.status, body));
  return body;
}

interface NodeRead {
  node: NodeTarget;
  hits: DashHit[];
  error: string;
  loading: boolean;
}

interface ProductRead {
  target: ProductTarget;
  reads: NodeRead[];
  /** The dashboards: the first node that answered has them (every node of a product ships the same set). */
  hits: DashHit[];
  state: GrafanaState;
}

/** useProductReads searches the Grafana of every node that serves one, every 5 seconds. */
function useProductReads(targets: ProductTarget[]): ProductRead[] {
  const jobs = targets.flatMap((t) => (t.owned ? t.nodes.filter((n) => n.available).map((n) => ({ t, n })) : []));
  const results = useQueries({
    queries: jobs.map(({ n }) => ({
      queryKey: ["cluster-dashboards", "search", n.seg],
      queryFn: async () => parseSearch(await getJson(searchUrl(n.seg))),
      refetchInterval: REFRESH_MS,
      retry: 0,
      staleTime: 0,
    })),
  });
  return targets.map((t): ProductRead => {
    const reads: NodeRead[] = t.nodes.map((n) => {
      const i = jobs.findIndex((j) => j.n.seg === n.seg);
      const r = i >= 0 ? results[i] : undefined;
      return { node: n, hits: r?.data ?? [], error: r?.isError ? (r.error as Error).message : "", loading: !!r && r.isLoading };
    });
    const answered = reads.find((r) => r.node.available && !r.error && !r.loading);
    const firstError = reads.find((r) => r.error);
    let state: GrafanaState;
    if (!t.owned) state = { state: "not-owned" };
    else if (t.nodes.length === 0) state = { state: "no-nodes" };
    else if (!t.nodes.some((n) => n.available)) state = { state: "no-active", why: t.nodes.map((n) => n.why).filter(Boolean).join(" ") };
    else if (answered) state = { state: "ok", count: answered.hits.length };
    else if (firstError) state = { state: "error", why: firstError.error };
    else state = { state: "loading" };
    return { target: t, reads, hits: answered?.hits ?? [], state };
  });
}

export function ClusterDashboardsPage() {
  const can = useCan();
  const cluster = useCluster();
  const v = cluster.data as FleetViewLike | undefined;
  const search = useSearch({ strict: false }) as DashSearch;
  const navigate = useNavigate();
  const [theme] = useTheme();
  const [query, setQuery] = useState("");
  const targets = useMemo(() => productTargets(v), [v]);
  const reads = useProductReads(targets);
  const overview = search.view === "overview";
  const range = search.range ?? DEFAULT_RANGE;

  // The selection: ?p, ?n, ?d, else the first product that has a dashboard and its main one.
  const firstLive = reads.find((r) => r.hits.length > 0);
  const selRead = reads.find((r) => r.target.key === search.p) ?? firstLive ?? reads[0];
  const selHit = selRead?.hits.find((h) => h.uid === search.d) ?? (selRead ? mainDashboard(selRead.hits) : undefined);
  const selNode = pickNode(selRead?.target, search.n);

  const go = (next: Partial<DashSearch>) =>
    void navigate({ to: "/cluster/dashboards", search: { ...search, ...next }, replace: true });
  const pickDash = (p: GrafanaProduct, d: string) => go({ p, d, view: undefined });

  if (!can(CLUSTER_READ)) {
    return (
      <ClusterSections>
        <div className="p-6">
          <Callout tone="warn">You need the {CLUSTER_READ} permission to see the cluster's dashboards.</Callout>
        </div>
      </ClusterSections>
    );
  }
  if (cluster.isLoading) {
    return (
      <ClusterSections>
        <Spinner className="m-6" />
      </ClusterSections>
    );
  }
  if (v && !v.adopted) {
    return (
      <ClusterSections>
        <div className="p-6">
          <Card>
            <Empty icon={<Waypoints className="size-6" />} title="No Cluster Adopted">
              The dashboards are read from the products of an adopted cluster.
              <div className="mt-4">
                <Link to="/adopt">
                  <Button variant="primary">Adopt a Cluster</Button>
                </Link>
              </div>
            </Empty>
          </Card>
        </div>
      </ClusterSections>
    );
  }

  const total = reads.reduce((n, r) => n + r.hits.length, 0);
  return (
    <ClusterSections fill>
      <div className="flex h-full min-h-0">
        <SideNav id="cluster.dashboards" title="Dashboards" count={total} label="dashboard list" className="border-r border-line bg-surface-2/40">
          <div className="p-1.5">
            <div className="relative">
              <Search className="pointer-events-none absolute top-2.5 left-2 size-3.5 text-fg-subtle" aria-hidden />
              <Input value={query} onChange={(e) => setQuery(e.target.value)} placeholder="Search Dashboards" aria-label="Search dashboards" className="pl-7" />
            </div>
          </div>
          <DashList reads={reads} query={query} selected={overview ? undefined : { p: selRead?.target.key, d: selHit?.uid }} onPick={pickDash} />
        </SideNav>
        <div className="flex min-w-0 flex-1 flex-col">
          <div className="flex min-h-10 shrink-0 flex-wrap items-center gap-2 border-b border-line bg-surface px-4 py-1 text-[13px]">
            <Segmented
              value={overview ? "overview" : "one"}
              onChange={(m) => go({ view: m === "overview" ? "overview" : undefined })}
              options={[
                { value: "one", label: "Dashboard" },
                { value: "overview", label: "Overview" },
              ]}
            />
            {!overview && selRead && selHit && (
              <span className="flex items-center gap-1.5">
                <span className="font-medium">{selRead.target.title}</span>
                <span className="text-fg-subtle">/</span>
                <span className="text-fg-muted">{selHit.folder}</span>
                <span className="text-fg-subtle">/</span>
                <span className="font-medium">{selHit.title}</span>
              </span>
            )}
            <span className="flex-1" />
            {!overview && selRead && selRead.target.nodes.length > 1 && (
              <Segmented
                value={(selNode?.letter ?? "a") as "a" | "b"}
                onChange={(n) => go({ n })}
                options={selRead.target.nodes.map((n) => ({
                  value: n.letter,
                  label: `Node ${n.letter.toUpperCase()}${n.role === "standby" ? " (Standby)" : ""}`,
                  disabled: !n.available,
                  title: n.why || `Node ${n.letter.toUpperCase()}: ${n.roleWord}`,
                }))}
              />
            )}
            {!overview && selRead && selRead.target.nodes.length === 1 && selNode && <Badge tone="ok">Node {selNode.letter.toUpperCase()}: {selNode.roleWord}</Badge>}
            <Segmented value={range} onChange={(r) => go({ range: r })} options={RANGES.map((r) => ({ value: r.value, label: r.label }))} />
            {!overview && selNode && selHit && selRead && (
              <a
                href={dashboardUrl(selNode.seg, selHit.uid, { range, theme, kiosk: false })}
                target="_blank"
                rel="noopener noreferrer"
                className="inline-flex items-center gap-1 rounded-md border border-line px-2 py-1 text-[12px] hover:bg-surface-3"
              >
                <ExternalLink className="size-3.5" aria-hidden /> Open in New Tab
              </a>
            )}
          </div>
          <div className="min-h-0 flex-1 overflow-auto">
            {overview ? (
              <OverviewGrid reads={reads} range={range} theme={theme} onOpen={(p, d, n) => go({ p, d, n, view: undefined })} />
            ) : (
              <SelectedView read={selRead} hit={selHit} node={selNode} range={range} theme={theme} onOverview={() => go({ view: "overview" })} />
            )}
          </div>
        </div>
      </div>
    </ClusterSections>
  );
}

/** DashList is the second column's tree: product, then Grafana folder, then dashboard; each product with how its Grafana is doing. */
function DashList({ reads, query, selected, onPick }: { reads: ProductRead[]; query: string; selected?: { p?: GrafanaProduct; d?: string }; onPick: (p: GrafanaProduct, d: string) => void }) {
  const anyMatch = reads.some((r) => filterHits(r.hits, query).length > 0);
  return (
    <ul className="space-y-0.5 p-1.5 pt-0">
      {reads.map((r) => {
        const sv = stateView(r.state);
        const shown = filterHits(r.hits, query);
        if (query && shown.length === 0) return null;
        return (
          <li key={r.target.key} className="pt-2" data-product={r.target.key} data-state={r.state.state}>
            <p className="flex items-center gap-1.5 px-2 pb-1">
              <span className="label-caps flex-1">{r.target.title}</span>
              <Badge tone={sv.tone}>{r.state.state === "ok" ? `${sv.word}: ${r.state.count}` : sv.word}</Badge>
            </p>
            {r.state.state === "error" && <p className="px-2 pb-1 text-[11.5px] text-err">{r.state.why}</p>}
            {r.state.state === "no-active" && <p className="px-2 pb-1 text-[11.5px] text-fg-muted">{r.state.why}</p>}
            {r.state.state === "not-owned" && (
              <p className="px-2 pb-1 text-[11.5px] text-fg-muted">
                EasyManager does not own {r.target.title} yet: <Link to="/adopt" className="underline">Adopt and Own</Link>.
              </p>
            )}
            {groupByFolder(shown).map((g) => (
              <div key={g.folder}>
                <p className="px-2 pt-1 pb-0.5 text-[12px] font-semibold text-fg-muted">{g.folder}</p>
                <ul className="space-y-0.5">
                  {g.hits.map((h) => {
                    const on = selected?.p === r.target.key && selected.d === h.uid;
                    return (
                      <li key={h.uid}>
                        <button
                          type="button"
                          onClick={() => onPick(r.target.key, h.uid)}
                          aria-current={on ? "page" : undefined}
                          className={cn("flex w-full items-center gap-2 rounded-md border px-2 py-1.5 text-left text-[13px]", on ? "border-accent/40 bg-accent-soft" : "border-transparent hover:bg-surface-3")}
                        >
                          <SideNavLabel name={h.title} />
                        </button>
                      </li>
                    );
                  })}
                </ul>
              </div>
            ))}
          </li>
        );
      })}
      {!query &&
        NO_GRAFANA.map((n) => (
          <li key={n.key} className="px-2 pt-2" title={n.note}>
            <p className="flex items-center gap-1.5 pb-0.5">
              <span className="label-caps flex-1">{n.title}</span>
              <Badge tone="neutral">No Grafana</Badge>
            </p>
            <p className="text-[11.5px] text-fg-muted">{n.note}</p>
          </li>
        ))}
      {query && !anyMatch && <li className="px-2 py-3 text-[12.5px] text-fg-muted">No dashboard matches &quot;{query}&quot;.</li>}
    </ul>
  );
}

/** Frame is a dashboard in kiosk mode through the proxy. */
function Frame({ seg, uid, range, theme, vars, className, title }: { seg: string; uid: string; range: string; theme: "dark" | "light"; vars?: Record<string, string>; className?: string; title: string }) {
  const src = dashboardUrl(seg, uid, { range, theme, vars, kiosk: true });
  // A new range, node, theme or variable makes a new address; the frame follows it.
  return <iframe key={src} title={title} src={src} className={cn("w-full border-0 bg-surface", className)} />;
}

/** SelectedView is the chosen dashboard at full size, or why there is none. */
function SelectedView({ read, hit, node, range, theme, onOverview }: { read?: ProductRead; hit?: DashHit; node?: NodeTarget; range: string; theme: "dark" | "light"; onOverview: () => void }) {
  const meta = useQuery({
    queryKey: ["cluster-dashboards", "meta", node?.seg, hit?.uid],
    queryFn: async () => templatingVars(await getJson(dashboardMetaUrl(node!.seg, hit!.uid))),
    enabled: !!node?.available && !!hit,
    staleTime: 5 * 60_000,
    retry: 0,
  });
  if (!read) return <Empty icon={<LayoutDashboard className="size-6" />} title="No Products" />;
  if (!node?.available) return <NodeNote read={read} node={node} />;
  if (read.state.state === "error") return <ProductDown read={read} />;
  if (!hit) {
    return read.state.state === "loading" ? (
      <Spinner className="m-6" />
    ) : (
      <Empty icon={<LayoutDashboard className="size-6" />} title="No Dashboards">
        {read.target.title} has no dashboard yet.{" "}
        <button type="button" className="underline" onClick={onOverview}>
          Open the Overview
        </button>
      </Empty>
    );
  }
  return <Frame seg={node.seg} uid={hit.uid} range={range} theme={theme} vars={nodeVars(meta.data ?? [], node)} className="h-full min-h-[28rem]" title={`${read.target.title} ${hit.title}`} />;
}

/** ProductDown is the red state of a product whose Grafana did not answer. */
function ProductDown({ read }: { read: ProductRead }) {
  return (
    <div className="p-6">
      <Callout tone="err" title={`${read.target.title}: Grafana Unreachable`}>
        {read.state.state === "error" ? read.state.why : "The product did not answer."} The page asks again every 5 seconds; the other products are not affected.
      </Callout>
    </div>
  );
}

/** NodeNote says why a node shows no dashboard: a standby (blue) serves none, a node that is down (red) answers none. */
function NodeNote({ read, node }: { read: ProductRead; node?: NodeTarget }) {
  if (!node) {
    const sv = stateView(read.state);
    return (
      <div className="p-6">
        <Callout tone={sv.tone === "err" ? "err" : "info"} title={`${read.target.title}: ${sv.word}`}>
          {read.state.state === "no-active" ? read.state.why : read.state.state === "not-owned" ? "EasyManager does not own this product yet. Take ownership on Adopt and Own to open its dashboards here." : "This product has no node in the cluster."}
        </Callout>
      </div>
    );
  }
  const standby = node.role === "standby";
  return (
    <div className="p-6">
      <Callout tone={standby ? "info" : "err"} title={`${read.target.title}: Node ${node.letter.toUpperCase()} (${node.roleWord})`}>
        {node.why} Its own metrics stay on the node; the active node's dashboards above show the pair.
      </Callout>
    </div>
  );
}

/** OverviewGrid shows each product's main dashboard on each of its nodes side by side; a standby or a Grafana that does not answer is a tile that says so. */
function OverviewGrid({ reads, range, theme, onOpen }: { reads: ProductRead[]; range: string; theme: "dark" | "light"; onOpen: (p: GrafanaProduct, d: string, n: "a" | "b") => void }) {
  const tiles = reads.flatMap((r) => {
    const main = mainDashboard(r.hits);
    if (r.target.nodes.length === 0) return [{ key: r.target.key, read: r, node: undefined as NodeTarget | undefined, main }];
    return r.target.nodes.map((n) => ({ key: `${r.target.key}-${n.letter}`, read: r, node: n as NodeTarget | undefined, main }));
  });
  return (
    <div className="grid grid-cols-1 gap-3 p-3 2xl:grid-cols-2" data-testid="dashboard-overview">
      {tiles.map(({ key, read, node, main }) => {
        const down = read.state.state === "error";
        const note = !node || !node.available;
        const hasFrame = !!node && node.available && !down && !!main;
        return (
          <Card key={key} className="overflow-hidden" data-tile={key}>
            <div className="flex items-center gap-2 border-b border-line px-3 py-2 text-[13px]">
              <span className="font-medium">{read.target.title}</span>
              {node && <span className="text-fg-muted">Node {node.letter.toUpperCase()}</span>}
              {main && hasFrame && <span className="truncate text-fg-muted">{main.title}</span>}
              <span className="flex-1" />
              {node?.role === "standby" ? <Badge tone="info">Standby</Badge> : down || node?.roleWord === "Down" ? <Badge tone="err">{down ? "Unreachable" : "Down"}</Badge> : hasFrame ? <Badge tone="ok">{node?.roleWord ?? "Live"}</Badge> : <Badge tone={stateView(read.state).tone}>{stateView(read.state).word}</Badge>}
              {hasFrame && main && node && (
                <Button onClick={() => onOpen(read.target.key, main.uid, node.letter)}>Open</Button>
              )}
            </div>
            {hasFrame && main && node ? (
              <Frame seg={node.seg} uid={main.uid} range={range} theme={theme} className="h-[22rem]" title={`${read.target.title} Node ${node.letter.toUpperCase()} ${main.title}`} />
            ) : (
              <div className="p-4 text-[13px] text-fg-muted">
                {down && read.state.state === "error"
                  ? read.state.why
                  : note && node
                    ? node.why || "This node serves no dashboards."
                    : read.state.state === "loading"
                      ? "Reading the dashboards."
                      : read.state.state === "not-owned"
                        ? "EasyManager does not own this product yet."
                        : "No dashboard to show."}
              </div>
            )}
          </Card>
        );
      })}
    </div>
  );
}


// The ePDG's own admin views, in the products' style: Subscribers, Sessions and Data Plane (the read-only admin API of
// the VectorCore ePDG, live over the websocket), and Configuration (every key of the ePDG's and the AAA's own settings).
import { useEffect, useMemo, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { Search } from "lucide-react";
import { ApiError, errorMessage } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { CLUSTER_CONTROL } from "@/lib/permissions";
import { epdgFetch, type EpdgNode } from "@/lib/epdg";
import { useEpdgLive, useStatsHistory } from "@/lib/epdglive";
import {
  bearersOf, clientCountText, diagSections, distinctValues, filterClients, fmtBytes, fmtCount, fmtRate, hex32, joinClients, latestRate, overriddenCount, rateSeries, sparkPoints, stackEdits, stackGroups,
  stackMismatch, stateTone, type ClientDiag, type ClientRow, type CounterSample, type SessionDetail, type StackView,
} from "@/lib/epdgdata";
import { Badge, Button, Callout, Card, CardHeader, Dialog, ErrorBox, Field, Input, PageActionBar, Select, Spinner, Switch, Table, Td, Textarea, Th } from "@/components/ui";
import { DiffViewer, RawEditor } from "@/components/monaco/editors";
import { rawLanguage } from "@/lib/rawedit";
import { JobTail } from "@/components/console/EpdgOwned";
import { applySequential, applyStack } from "@/lib/epdgapply";
import { useEpdgBuckets } from "@/lib/epdgbucketslive";
import { isDual } from "@/lib/epdgbuckets";
import type { JobView } from "@/lib/epdgnorm";
import { EpdgFileEditor } from "@/components/console/EpdgFiles";
import { Link } from "@tanstack/react-router";
import { useCluster } from "@/components/cluster/useCluster";
import { useAgwLive, type AgwStatusLive } from "@/lib/agw";
import type { FleetViewLike } from "@/lib/fleet";
import { stackFile, type EpdgFileList } from "@/lib/epdgfiles";

function Live({ up, error }: { up: boolean; error: string | null }) {
  if (error) return <Badge tone="err">Status: {error}</Badge>;
  return <Badge tone={up ? "ok" : "warn"}>{up ? "Live" : "Refreshing Every 3 s"}</Badge>;
}

function Box({ title, description, actions, children }: { title: React.ReactNode; description?: React.ReactNode; actions?: React.ReactNode; children: React.ReactNode }) {
  return (
    <Card>
      <CardHeader title={title} description={description} actions={actions} />
      <div className="px-4 py-3 text-[13px]">{children}</div>
    </Card>
  );
}

/** activeNodeOf names the node the live data came from. */
function FromNode({ node }: { node?: string }) {
  return node ? <span className="text-fg-muted">From Node {node.toUpperCase()} (Active)</span> : null;
}

// ---------------------------------------------------------------- health tiles (Overview)

export function Tile({ label, value, sub, tone }: { label: string; value: React.ReactNode; sub?: React.ReactNode; tone?: "ok" | "err" | "warn" }) {
  return (
    <div className="rounded-lg border border-line bg-surface px-4 py-3" data-tile={label}>
      <p className="label-caps">{label}</p>
      <p className={`mt-1 text-2xl font-semibold tabular-nums ${tone === "ok" ? "text-ok" : tone === "err" ? "text-err" : tone === "warn" ? "text-warn" : ""}`}>{value}</p>
      {sub && <p className="mt-0.5 text-xs text-fg-muted">{sub}</p>}
    </div>
  );
}

export function HealthTiles() {
  const health = useEpdgLive("health");
  const stats = useStatsHistory();
  const s = stats.data;
  const inRate = latestRate(stats.hist, "ipsec.esp_bytes_in");
  const outRate = latestRate(stats.hist, "ipsec.esp_bytes_out");
  const h = health.data;
  const ok = h?.health.status === "ok";
  const err = health.error ?? stats.error;
  return (
    <Box title={<span className="flex flex-wrap items-center gap-2">ePDG Health <Live up={health.live} error={err} /> {h && <Badge tone={ok ? "ok" : "err"}>Health: {h.health.status}</Badge>}</span>} description={<FromNode node={h?.node ?? s?.node} />}>
      {health.isLoading && !h ? (
        <Spinner className="m-2" />
      ) : (
        <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-5">
          <Tile label="Connected Subscribers" value={fmtCount(s?.stats.active_clients ?? h?.status.active_clients)} sub={h ? `Version: ${h.status.version}` : undefined} />
          <Tile label="IKE SAs" value={fmtCount(s?.stats.active_ike_sas)} />
          <Tile label="Child SAs" value={fmtCount(s?.stats.active_child_sas)} />
          <Tile label="S2b Sessions" value={fmtCount(s?.gtpu.active_tunnels)} sub={s ? `Bearers: ${fmtCount(s.stats.active_bearers)}` : undefined} />
          <Tile label="Throughput" value={fmtRate(inRate !== null && outRate !== null ? inRate + outRate : null, "bytes")} sub={inRate !== null && outRate !== null ? `In: ${fmtRate(inRate, "bytes")}, Out: ${fmtRate(outRate, "bytes")}` : "Measuring"} />
        </div>
      )}
    </Box>
  );
}

// ---------------------------------------------------------------- subscribers

/** Sections renders the diagnostics as readable cards. */
export function DiagView({ d }: { d: ClientDiag }) {
  const bearers = bearersOf(d);
  return (
    <div className="space-y-3" data-diag>
      <div className="grid gap-3 md:grid-cols-2">
        {diagSections(d).map((s) => (
          <div key={s.title} className="rounded-md border border-line bg-surface-2">
            <p className="label-caps border-b border-line px-3 py-1.5">{s.title}</p>
            <dl className="divide-y divide-line/70 text-[13px]">
              {s.rows.map(([k, v]) => (
                <div key={k} className="grid grid-cols-[8.5rem_1fr] gap-3 px-3 py-1.5">
                  <dt className="text-fg-muted">{k}</dt>
                  <dd className="mono min-w-0 break-words">{v}</dd>
                </div>
              ))}
            </dl>
          </div>
        ))}
      </div>
      {bearers.length > 0 && (
        <div className="rounded-md border border-line">
          <p className="label-caps border-b border-line bg-surface-2 px-3 py-1.5">Bearers</p>
          <Table>
            <thead>
              <tr>
                <Th>EBI</Th>
                <Th>QCI</Th>
                <Th>Local TEID</Th>
                <Th>PGW TEID</Th>
                <Th>Packets Up</Th>
                <Th>Bytes Up</Th>
                <Th>Packets Down</Th>
                <Th>Bytes Down</Th>
              </tr>
            </thead>
            <tbody>
              {bearers.map((b) => (
                <tr key={b.ebi}>
                  <Td className="mono">{b.ebi}</Td>
                  <Td className="mono">{b.qci}</Td>
                  <Td className="mono">{hex32(b.local_teid)}</Td>
                  <Td className="mono">{hex32(b.pgw_teid)}</Td>
                  <Td className="mono">{fmtCount(b.uplink_packets)}</Td>
                  <Td className="mono">{fmtBytes(b.uplink_bytes)}</Td>
                  <Td className="mono">{fmtCount(b.downlink_packets)}</Td>
                  <Td className="mono">{fmtBytes(b.downlink_bytes)}</Td>
                </tr>
              ))}
            </tbody>
          </Table>
        </div>
      )}
    </div>
  );
}

/** getFromNodes reads a path of the ePDG's admin API from the preferred node and falls back to the other on a 503. */
async function adminGet<T>(nodes: EpdgNode[], path: string): Promise<T> {
  let last: unknown;
  for (const n of nodes) {
    try {
      return await epdgFetch<T>(n, `/api/v1/epdg/${path}`);
    } catch (e) {
      last = e;
      if (!(e instanceof ApiError) || (e.status !== 503 && e.status !== 502)) throw e;
    }
  }
  throw last;
}

function ClientDialog({ row, session, nodes, onClose }: { row: ClientRow; session?: SessionDetail; nodes: EpdgNode[]; onClose: () => void }) {
  const [raw, setRaw] = useState(false);
  const q = useQuery({ queryKey: ["epdg-diag", row.imsi, nodes.join()], queryFn: () => adminGet<ClientDiag>(nodes, `clients/${row.imsi}/diag`), refetchInterval: 3000, retry: false });
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()} wide title={<span className="mono">{row.imsi}</span>} description={`State: ${row.state}. Read live from the ePDG.`}>
      <div className="space-y-3">
        <div className="flex flex-wrap items-center gap-2 text-[13px]">
          <Badge tone={stateTone(row.state)}>State: {row.state}</Badge>
          <Badge tone="neutral">APN: {row.apn || "—"}</Badge>
          <Badge tone="neutral">UE Inner IP: {row.ue_ip || "—"}</Badge>
          <Badge tone="neutral">Outer IP: {row.outer_ip || "—"}</Badge>
          {row.pgw && <Badge tone="neutral">PGW: {row.pgw}</Badge>}
        </div>
        {q.isLoading && <Spinner className="m-3" />}
        {q.error && <ErrorBox error={q.error} />}
        {q.data && <DiagView d={q.data} />}
        <label className="flex items-center gap-2 text-xs text-fg-muted">
          <Switch checked={raw} onCheckedChange={setRaw} /> Advanced: Show Raw JSON
        </label>
        {raw && <pre className="mono max-h-72 overflow-auto rounded-md border border-line bg-surface-2 p-3 text-[12px]">{JSON.stringify({ summary: row, session, diag: q.data }, null, 2)}</pre>}
      </div>
    </Dialog>
  );
}

export function SubscribersTab() {
  const clients = useEpdgLive("clients");
  const sessions = useEpdgLive("sessions");
  const [f, setF] = useState({ q: "", state: "", apn: "" });
  const [open, setOpen] = useState<string | null>(null);
  const rows = useMemo(() => joinClients(clients.data?.clients, sessions.data?.sessions), [clients.data, sessions.data]);
  const shown = useMemo(() => filterClients(rows, f), [rows, f]);
  const node = clients.data?.node;
  const nodes = (node === "b" ? ["b", "a"] : ["a", "b"]) as EpdgNode[];
  const sel = rows.find((r) => r.imsi === open);
  return (
    <Box
      title={<span className="flex flex-wrap items-center gap-2">Subscribers <Live up={clients.live} error={clients.error} /> <Badge tone="info" data-count>{clientCountText(shown.length, rows.length)}</Badge></span>}
      description={<>Wi-Fi Calling phones with an IKEv2 tunnel to the ePDG. <FromNode node={node} /></>}
    >
      <div className="mb-3 flex flex-wrap items-center gap-2">
        <div className="relative w-72 max-w-full">
          <Search className="pointer-events-none absolute top-2.5 left-2.5 size-4 text-fg-subtle" />
          <Input aria-label="Search subscribers" placeholder="Search IMSI, IP, APN, PGW" className="pl-8" value={f.q} onChange={(e) => setF({ ...f, q: e.target.value })} />
        </div>
        <Select aria-label="State filter" className="w-44" value={f.state} onChange={(e) => setF({ ...f, state: e.target.value })}>
          <option value="">All States</option>
          {distinctValues(rows, "state").map((s) => (
            <option key={s}>{s}</option>
          ))}
        </Select>
        <Select aria-label="APN filter" className="w-44" value={f.apn} onChange={(e) => setF({ ...f, apn: e.target.value })}>
          <option value="">All APNs</option>
          {distinctValues(rows, "apn").map((s) => (
            <option key={s}>{s}</option>
          ))}
        </Select>
        {(f.q || f.state || f.apn) && (
          <Button size="sm" onClick={() => setF({ q: "", state: "", apn: "" })}>
            Clear Filters
          </Button>
        )}
      </div>
      {clients.isLoading && !clients.data ? (
        <Spinner className="m-4" />
      ) : (
        <div className="overflow-hidden rounded-md border border-line">
          <Table>
            <thead>
              <tr>
                <Th>IMSI</Th>
                <Th>State</Th>
                <Th>UE Inner IP</Th>
                <Th>Outer IP</Th>
                <Th>APN</Th>
                <Th>PGW</Th>
                <Th>Child SAs</Th>
                <Th>ESP SPI In / Out</Th>
              </tr>
            </thead>
            <tbody>
              {shown.map((r) => (
                <tr key={r.imsi} className="cursor-pointer hover:bg-surface-2" onClick={() => setOpen(r.imsi)} data-imsi={r.imsi}>
                  <Td className="mono">{r.imsi}</Td>
                  <Td>
                    <Badge tone={stateTone(r.state)}>{r.state}</Badge>
                  </Td>
                  <Td className="mono">{r.ue_ip || "—"}</Td>
                  <Td className="mono">{r.outer_ip || "—"}</Td>
                  <Td>{r.apn || "—"}</Td>
                  <Td className="mono">{r.pgw || "—"}</Td>
                  <Td className="tabular-nums">{r.childSAs}</Td>
                  <Td className="mono">{r.espIn ? `${r.espIn} / ${r.espOut}` : "—"}</Td>
                </tr>
              ))}
              {shown.length === 0 && (
                <tr>
                  <Td colSpan={8} className="py-8 text-center text-fg-muted">
                    {rows.length === 0 ? "No Subscribers Connected" : "No Subscriber Matches The Filters"}
                  </Td>
                </tr>
              )}
            </tbody>
          </Table>
        </div>
      )}
      {sel && <ClientDialog row={sel} session={sessions.data?.sessions?.find((s) => s.imsi === sel.imsi)} nodes={nodes} onClose={() => setOpen(null)} />}
    </Box>
  );
}

// ---------------------------------------------------------------- sessions

export function SessionsTab() {
  const sessions = useEpdgLive("sessions");
  const [q, setQ] = useState("");
  const all = sessions.data?.sessions ?? [];
  const list = all.filter((s) => !q.trim() || [s.imsi, s.ue_ip, s.outer_ip, s.apn, s.s2b?.pgw ?? "", s.ike_sa.spi_i, s.child_sa.esp_spi_in].some((v) => v.toLowerCase().includes(q.trim().toLowerCase())));
  return (
    <div className="space-y-4">
      <Box
        title={<span className="flex flex-wrap items-center gap-2">Sessions <Live up={sessions.live} error={sessions.error} /> <Badge tone="info">{clientCountText(list.length, all.length).replace("Connected", "Sessions")}</Badge></span>}
        description={<>The IKE, IPsec and S2b state of every subscriber. <FromNode node={sessions.data?.node} /></>}
      >
        <div className="mb-3 relative w-72 max-w-full">
          <Search className="pointer-events-none absolute top-2.5 left-2.5 size-4 text-fg-subtle" />
          <Input aria-label="Search sessions" placeholder="Search IMSI, IP, SPI, PGW" className="pl-8" value={q} onChange={(e) => setQ(e.target.value)} />
        </div>
        {sessions.isLoading && !sessions.data ? (
          <Spinner className="m-4" />
        ) : (
          <div className="overflow-hidden rounded-md border border-line">
            <Table>
              <thead>
                <tr>
                  <Th>IMSI</Th>
                  <Th>State</Th>
                  <Th>IKE SPI Initiator</Th>
                  <Th>IKE SPI Responder</Th>
                  <Th>ESP SPI In</Th>
                  <Th>ESP SPI Out</Th>
                  <Th>S2b PGW</Th>
                  <Th>Control TEID</Th>
                  <Th>Data TEID</Th>
                </tr>
              </thead>
              <tbody>
                {list.map((s) => (
                  <tr key={s.imsi} data-session={s.imsi}>
                    <Td className="mono">{s.imsi}</Td>
                    <Td>
                      <Badge tone={stateTone(s.state)}>{s.state}</Badge>
                    </Td>
                    <Td className="mono">{s.ike_sa.spi_i || "—"}</Td>
                    <Td className="mono">{s.ike_sa.spi_r || "—"}</Td>
                    <Td className="mono">{s.child_sa.esp_spi_in || "—"}</Td>
                    <Td className="mono">{s.child_sa.esp_spi_out || "—"}</Td>
                    <Td className="mono">{s.s2b?.pgw || "—"}</Td>
                    <Td className="mono">{s.s2b ? hex32(s.s2b.control_teid) : "—"}</Td>
                    <Td className="mono">{s.s2b ? hex32(s.s2b.data_teid) : "—"}</Td>
                  </tr>
                ))}
                {list.length === 0 && (
                  <tr>
                    <Td colSpan={9} className="py-8 text-center text-fg-muted">
                      No Sessions
                    </Td>
                  </tr>
                )}
              </tbody>
            </Table>
          </div>
        )}
      </Box>
      <Callout tone="info" title="What The ePDG Reports">
        The ePDG's admin API reports the SPIs, TEIDs and the S2b peer of each session. The negotiated algorithms, lifetimes and rekey counts are not part of that API in this version.
      </Callout>
    </div>
  );
}

// ---------------------------------------------------------------- data plane

function Spark({ series, tone = "accent" }: { series: number[]; tone?: "accent" | "err" }) {
  const pts = sparkPoints(series, 96, 22);
  return (
    <svg width="96" height="22" viewBox="0 0 96 22" aria-hidden className="shrink-0">
      <line x1="0" y1="20" x2="96" y2="20" className="stroke-line" strokeWidth="1" />
      {pts && <polyline points={pts} fill="none" className={tone === "err" ? "stroke-err" : "stroke-accent"} strokeWidth="1.5" strokeLinejoin="round" />}
    </svg>
  );
}

const titleCase = (k: string) => k.replace(/_/g, " ").replace(/\b\w/g, (c) => c.toUpperCase()).replace(/\bBpf\b/, "BPF").replace(/\bTc\b/, "TC").replace(/\bXdp\b/, "XDP").replace(/\bEsp\b/, "ESP").replace(/\bGtpu\b/, "GTP-U").replace(/\bIke\b/, "IKE").replace(/\bSas\b/, "SAs").replace(/\bTeid\b/, "TEID");

function CounterTable({ title, prefix, keys, hist, bytes, current }: { title: string; prefix: string; keys: string[]; hist: CounterSample[]; bytes?: (k: string) => boolean; current: Record<string, number> | undefined }) {
  return (
    <Box title={title}>
      <Table>
        <thead>
          <tr>
            <Th>Counter</Th>
            <Th className="text-right">Total</Th>
            <Th className="text-right">Rate</Th>
            <Th>Last Minute</Th>
          </tr>
        </thead>
        <tbody>
          {keys.map((k) => {
            const key = `${prefix}.${k}`;
            const isBytes = bytes?.(k) ?? /bytes/.test(k);
            const rate = latestRate(hist, key);
            const drop = /^(dropped|error)/.test(k);
            return (
              <tr key={k} data-counter={key}>
                <Td>{titleCase(k)}</Td>
                <Td className={`mono text-right ${drop && (current?.[k] ?? 0) > 0 ? "text-err" : ""}`}>{isBytes ? fmtBytes(current?.[k]) : fmtCount(current?.[k])}</Td>
                <Td className={`mono text-right ${drop && (rate ?? 0) > 0 ? "text-err" : ""}`}>{fmtRate(rate, isBytes ? "bytes" : "count")}</Td>
                <Td>
                  <Spark series={rateSeries(hist, key)} tone={drop ? "err" : "accent"} />
                </Td>
              </tr>
            );
          })}
        </tbody>
      </Table>
    </Box>
  );
}

export function DataPlaneTab() {
  const st = useStatsHistory();
  const d = st.data;
  const ipsec = d?.ipsec as unknown as Record<string, number> | undefined;
  return (
    <div className="space-y-4">
      <Box title={<span className="flex flex-wrap items-center gap-2">Data Plane <Live up={st.live} error={st.error} /></span>} description={<>The ePDG's IPsec, GTP-U and BPF counters, with per-second rates from the last samples (2 s apart). <FromNode node={d?.node} /></>}>
        {st.isLoading && !d ? (
          <Spinner className="m-4" />
        ) : (
          <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
            <Tile label="Connected Subscribers" value={fmtCount(d?.stats.active_clients)} />
            <Tile label="IKE SAs" value={fmtCount(d?.stats.active_ike_sas)} />
            <Tile label="Child SAs" value={fmtCount(d?.stats.active_child_sas)} />
            <Tile label="Bearers" value={fmtCount(d?.stats.active_bearers)} />
          </div>
        )}
      </Box>
      {d && (
        <div className="grid gap-4 xl:grid-cols-2">
          <CounterTable title="IPsec (ESP)" prefix="ipsec" keys={["esp_packets_in", "esp_packets_out", "esp_bytes_in", "esp_bytes_out"]} hist={st.hist} current={ipsec} />
          <CounterTable title="GTP-U" prefix="gtpu" keys={Object.keys(d.gtpu).filter((k) => !/^active_/.test(k))} hist={st.hist} current={d.gtpu} />
          <CounterTable title="BPF: XDP Downlink" prefix="xdp_downlink" keys={Object.keys(d.bpf.xdp_downlink ?? {})} hist={st.hist} current={d.bpf.xdp_downlink} />
          <CounterTable title="BPF: TC Uplink" prefix="tc_uplink" keys={Object.keys(d.bpf.tc_uplink ?? {})} hist={st.hist} current={d.bpf.tc_uplink} />
          <Box title="BPF Map Occupancy">
            <dl className="divide-y divide-line/70">
              {Object.entries(d.bpf.map_occupancy ?? {}).map(([k, v]) => (
                <div key={k} className="grid grid-cols-[1fr_auto] gap-3 py-1.5">
                  <dt className="text-fg-muted">{titleCase(k)}</dt>
                  <dd className="mono">{fmtCount(v)}</dd>
                </div>
              ))}
            </dl>
          </Box>
        </div>
      )}
    </div>
  );
}

// ---------------------------------------------------------------- configuration (the ePDG's and the AAA's own settings)

export type Kind = "epdg" | "aaa";

function useStack(kind: Kind, nodes: EpdgNode[]) {
  return useQuery({
    queryKey: ["epdg-stack", kind, nodes.join()],
    queryFn: async () => {
      const out: Partial<Record<EpdgNode, StackView>> = {};
      await Promise.all(nodes.map(async (n) => void (out[n] = await epdgFetch<StackView>(n, `/api/v1/settings/${kind}`))));
      return out;
    },
    refetchInterval: 5000,
    retry: false,
  });
}

export function ConfigTab({ nodes, kind }: { nodes: EpdgNode[]; kind: Kind }) {
  const can = useCan()(CLUSTER_CONTROL);
  const qc = useQueryClient();
  const clients = useEpdgLive("clients");
  const health = useEpdgLive("health");
  const q = useStack(kind, nodes);
  const [edit, setEdit] = useState<Record<string, string>>({});
  const [advanced, setAdvanced] = useState(false);
  const [rawText, setRawText] = useState<string | null>(null);
  const [review, setReview] = useState(false);
  const [ack, setAck] = useState(false);
  const [jobs, setJobs] = useState<{ node: EpdgNode; id: string }[]>([]);
  const active = (health.data?.node as EpdgNode | undefined) ?? nodes[0];
  const primary = q.data?.[active] ?? q.data?.[nodes[0]];
  const primaryNode = q.data?.[active] ? active : nodes[0];
  useEffect(() => {
    setEdit({});
    setRawText(null);
    setJobs([]);
  }, [kind]); // eslint-disable-line react-hooks/exhaustive-deps
  const edits = primary ? stackEdits(primary.fields, edit) : {};
  const nEdits = Object.keys(edits).length;
  const mismatch = nodes.length > 1 ? stackMismatch(q.data?.[nodes[0]]?.fields, q.data?.[nodes[1]]?.fields) : [];
  const hashDiffers = nodes.length > 1 && q.data?.[nodes[0]] && q.data?.[nodes[1]] && q.data[nodes[0]]!.hash !== q.data[nodes[1]]!.hash;
  const pending = nodes.some((n) => q.data?.[n]?.pending_apply);
  const refresh = () => void qc.invalidateQueries({ queryKey: ["epdg-stack"] });
  const save = useMutation({
    mutationFn: async (body: { values?: Record<string, string>; reset?: string[]; overrides_text?: string }) => {
      // the node the page read first, with its hash; then the other node (same change, so a switchover keeps the settings)
      const order = [primaryNode, ...nodes.filter((n) => n !== primaryNode)];
      for (const n of order) await epdgFetch(n, `/api/v1/settings/${kind}`, { method: "PUT", body: { ...body, hash: n === primaryNode ? q.data?.[n]?.hash : undefined } });
    },
    onSuccess: () => {
      toast.success(`Saved on ${nodes.length > 1 ? "both nodes" : "the node"}: review and apply`);
      setEdit({});
      setRawText(null);
      refresh();
    },
  });
  const buckets = useEpdgBuckets();
  const sequential = applySequential(kind, isDual(buckets.data?.epdg));
  const apply = useMutation({
    // lib/epdgapply: the standby first, then the active node; in dual-active the ePDG's file is per node and each apply
    // is that node's drained restart, so the second node starts only once the first one's job has ended
    mutationFn: () =>
      applyStack(nodes, active, sequential, {
        post: async (n) => (await epdgFetch<{ job_id: string }>(n, "/api/v1/settings/apply", { method: "POST", body: { restart: [kind] } })).job_id,
        wait: async (n, id) => {
          for (;;) {
            const j = await epdgFetch<JobView>(n, `/api/v1/jobs/${id}`);
            if (j.state === "done" || j.state === "failed") return { state: j.state, error: j.error };
            await new Promise((r) => setTimeout(r, 1500));
          }
        },
        started: (n, id) => setJobs((js) => [...js.filter((j) => j.node !== n), { node: n, id }]),
      }),
    onMutate: () => setJobs([]),
    onSuccess: (j) => {
      setJobs(j);
      setReview(false);
      setAck(false);
    },
  });
  if (q.isLoading) return <Spinner className="m-4" />;
  if (q.error) return <ErrorBox error={q.error} />;
  if (!primary) return null;
  const subs = clients.data?.clients?.length ?? 0;
  const what = kind === "epdg" ? "the ePDG" : "the AAA";
  const diffBase = primary.baseline_text;
  return (
    <div className="space-y-4">
      {kind === "aaa" && <StaPeersCard />}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <span />
        <label className="flex items-center gap-2 text-xs text-fg-muted">
          <Switch checked={advanced} onCheckedChange={setAdvanced} /> Advanced: Raw View
        </label>
      </div>
      <Callout tone="info" title={kind === "epdg" ? "The ePDG's Own Configuration" : "The AAA's Own Configuration"}>
        Every key of the {kind === "epdg" ? "ePDG's epdg.yaml" : "AAA's aaa.config"}. What you change is kept apart from the kit's own values (in <span className="mono">{primary.overrides_path}</span>) and merged again on every render, so an upgrade or a re-install never loses it. The host's addresses, PLMN and interface stay in Site Settings.
      </Callout>
      {mismatch.length > 0 || hashDiffers ? (
        <Callout tone="warn" title="The Two Nodes Do Not Have The Same Settings">
          {mismatch.length > 0 ? `These differ: ${mismatch.join(", ")}. ` : "The overrides files differ. "}A switchover would change the behaviour. Save once to write the same overrides on both nodes, then apply.
        </Callout>
      ) : null}
      {pending && (
        <Callout tone="warn" title="Saved But Not Applied">
          The saved settings are not running yet. {primary.restart_note}
        </Callout>
      )}
      {primary.validation.length > 0 && <Callout tone="warn" title="Does Not Validate">{primary.validation.join("; ")}</Callout>}
      {advanced ? (
        <div className="space-y-3">
          <Box title="Overrides File" description={<>The raw overrides of {what} ({kind === "epdg" ? "YAML, section and key" : "section.key = value lines"}). Saving replaces the whole file on both nodes.</>}>
            <RawEditor label="Overrides file" language={rawLanguage(kind)} readOnly={!can} value={rawText ?? primary.overrides_text} onChange={setRawText} />
            {(rawText ?? primary.overrides_text) === "" && <p className="pt-2 text-[12px] text-fg-muted">Nothing is overridden: the kit's own values are in effect.</p>}
          </Box>
          <Box title="Kit Values Against Effective Values" description="Left: what the kit renders from its template and the site file. Right: what is rendered with your overrides merged in.">
            <div className="h-96 overflow-hidden rounded-md border border-line">
              <DiffViewer original={diffBase} modified={primary.effective_text} language={rawLanguage(kind)} path={`/epdg-config/${kind}`} />
            </div>
          </Box>
          <RenderedStackFile node={primaryNode} kind={kind} />
        </div>
      ) : (
        stackGroups(primary.fields).map((g) => (
          <Box key={g.group} title={g.group} description={`${g.fields.filter((f) => f.overridden).length} Changed From The Kit's Value`}>
            <div className="grid gap-4 md:grid-cols-2">
              {g.fields.map((f) => {
                const val = edit[f.key] ?? f.value;
                const set = (v: string) => setEdit({ ...edit, [f.key]: v });
                return (
                  <Field
                    key={f.key}
                    label={`${f.label}${f.required ? " *" : ""}`}
                    hint={
                      <>
                        <span className="mono">{f.key}</span>. {f.help} {f.min !== undefined && f.max !== undefined && <span>Range: {f.min} to {f.max}. </span>}
                        <span>Default: <span className="mono">{f.default === "" ? "Not Set" : f.default}</span>. </span>
                        {f.overridden ? <Badge tone="warn">Overridden</Badge> : val !== f.default ? <Badge tone="warn">Changed</Badge> : <Badge tone="neutral">Default</Badge>}
                        {f.derived && <span className="text-fg-muted"> From The Site File</span>}
                        {f.overridden && can && (
                          <button className="ml-2 text-accent underline" onClick={() => save.mutate({ reset: [f.key] })}>
                            Reset
                          </button>
                        )}
                      </>
                    }
                  >
                    {f.kind === "bool" ? (
                      <div className="flex h-8.5 items-center">
                        <Switch checked={val === "true"} disabled={!can} onCheckedChange={(v) => set(String(v))} />
                      </div>
                    ) : f.kind === "enum" ? (
                      <Select value={val} disabled={!can} onChange={(e) => set(e.target.value)}>
                        {f.enum?.map((o) => (
                          <option key={o}>{o}</option>
                        ))}
                      </Select>
                    ) : f.kind === "term" ? (
                      <Textarea rows={2} className="mono" value={val} disabled={!can} onChange={(e) => set(e.target.value)} />
                    ) : (
                      <Input className="mono" value={val} disabled={!can} placeholder={f.default} onChange={(e) => set(e.target.value)} />
                    )}
                  </Field>
                );
              })}
            </div>
          </Box>
        ))
      )}
      <ErrorBox error={save.error ? errorMessage(save.error) : apply.error ? errorMessage(apply.error) : undefined} />
      {jobs.length > 0 && (
        <Box title="Apply">
          <div className="space-y-4">
            {jobs.map((j) => (
              <div key={j.node}>
                <p className="label-caps pb-1">Node {j.node.toUpperCase()}{j.node === active ? " (Active)" : ""}</p>
                <JobTail node={j.node} id={j.id} onDone={refresh} />
              </div>
            ))}
          </div>
        </Box>
      )}
      <PageActionBar>
        <Badge tone="neutral">Overridden: {overriddenCount(primary.fields)}</Badge>
        {nEdits > 0 && <Badge tone="warn">Unsaved: {nEdits}</Badge>}
        <Button variant="primary" disabled={!can || (advanced ? rawText === null : nEdits === 0)} loading={save.isPending} onClick={() => save.mutate(advanced ? { overrides_text: rawText ?? "" } : { values: edits })}>
          Save
        </Button>
        <Button variant="primary" disabled={!can || nEdits > 0 || rawText !== null || !pending} onClick={() => setReview(true)}>
          Review and Apply
        </Button>
      </PageActionBar>
      <Dialog
        open={review}
        onOpenChange={setReview}
        title={`Apply The ${kind === "epdg" ? "ePDG" : "AAA"} Settings?`}
        footer={
          <>
            <Button onClick={() => setReview(false)}>Cancel</Button>
            <Button variant="danger" disabled={!ack} loading={apply.isPending} onClick={() => apply.mutate()}>
              Apply And Restart
            </Button>
          </>
        }
      >
        <div className="space-y-3 text-sm">
          <Callout tone="warn" title="Wi-Fi Calling Reconnects">
            Applying restarts {what}: connected Wi-Fi Calling phones reconnect.
          </Callout>
          <p>
            Subscribers connected now: <span className="font-semibold tabular-nums" data-subs>{subs}</span>. {subs > 0 ? "Their tunnels drop for a few seconds." : "None are connected."}
          </p>
          <p className="text-fg-muted">
            {sequential
              ? "Dual-active: one node at a time. Its buckets move to the other node, it restarts with the new file, and they come back; then the other node does the same. Phones on a moving bucket reconnect (a bucket with a call waits)."
              : nodes.length > 1
                ? "The standby takes the new files first; the active node then restarts. A switchover afterwards keeps the same settings."
                : "The node restarts the stack with the new files."}
          </p>
          <label className="flex items-center gap-2">
            <Switch checked={ack} onCheckedChange={setAck} /> I understand that {subs} connected phone{subs === 1 ? "" : "s"} will reconnect
          </label>
        </div>
      </Dialog>
    </div>
  );
}

/** RenderedStackFile is the Advanced raw view of the file on the node: the rendered epdg.yaml or aaa.config, editable as a hand edit. */
function RenderedStackFile({ node, kind }: { node: EpdgNode; kind: Kind }) {
  const q = useQuery({ queryKey: ["epdg-files", node], queryFn: () => epdgFetch<EpdgFileList>(node, "/api/v1/files"), retry: false });
  const f = q.data ? stackFile(q.data.files, kind) : undefined;
  if (q.isLoading) return <Spinner className="m-3" />;
  if (!f) return null;
  return <EpdgFileEditor node={node} path={f.path} />;
}

/** StaPeersCard lists the Wi-Fi gateway nodes that use this AAA over STa (shown only when EasyManager owns a gateway). */
function StaPeersCard() {
  const cluster = useCluster();
  const own = (cluster.data as FleetViewLike | undefined)?.ownership?.find((o) => o.product === "agw");
  const owned = own?.state === "owned" || own?.state === "partly_owned";
  const live = useAgwLive<AgwStatusLive>("status");
  if (!owned) return null;
  return (
    <Card>
      <CardHeader
        title="STa Peers: Wi-Fi Gateway"
        description={
          <>
            The AAA answers the gateway's STa (Diameter, the 3GPP STa application) requests for EAP-AKA and EAP-AKA' on trusted Wi-Fi. Each gateway node opens STa to the AAA address below.{" "}
            <Link to="/c/agw" className="text-accent hover:underline">Open the Wi-Fi Gateway</Link>
          </>
        }
      />
      <div className="px-4 py-3 text-[13px]">
        {live.error && <p className="text-err">{live.error}</p>}
        <Table>
          <thead>
            <tr>
              <Th>Node</Th>
              <Th>Host Name</Th>
              <Th>Management</Th>
              <Th>STa</Th>
              <Th>AAA Peer Address</Th>
              <Th>Origin Host</Th>
              <Th>Last Error</Th>
            </tr>
          </thead>
          <tbody>
            {(live.data?.nodes ?? []).map((n) => {
              const sta = n.status?.twag?.sta;
              const open = sta?.state === "open";
              return (
                <tr key={n.node}>
                  <Td>Node {n.node.toUpperCase()}</Td>
                  <Td className="mono">{n.status?.node?.name || "—"}</Td>
                  <Td className="mono">{n.status?.node?.management || "—"}</Td>
                  <Td><Badge tone={open ? "ok" : "err"}>STa: {open ? "Open" : "Closed"}</Badge></Td>
                  <Td className="mono">{sta?.peer_addr || "—"}</Td>
                  <Td className="mono">{sta?.origin_host || "—"}</Td>
                  <Td>{sta?.last_error || n.error || "—"}</Td>
                </tr>
              );
            })}
          </tbody>
        </Table>
      </div>
    </Card>
  );
}

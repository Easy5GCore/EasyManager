// The Wi-Fi gateway's Monitoring pages: health tiles, sessions, access points, authentication, tunnels, data plane and
// the history EasyManager keeps. Live views come from useAgwLive (pushed every 2 s); the history is read every 5 s.
import { useEffect, useMemo, useRef, useState } from "react";
import { Link } from "@tanstack/react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { errorMessage } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { CLUSTER_CONTROL, CLUSTER_WRITE } from "@/lib/permissions";
import { accessModeLabel, ACCESS_MODES, agwApi, agwFetch, bytesWords, byModeRows, percent, servingNode, stateTone, titleWord, useAgwLive, type AgwNode, type AgwStatusLive } from "@/lib/agw";
import {
  agoWords, dmRows, durationWords, eapSuccessRate, echoWords, eventTone, failureRate, filterSessions, historyQuery, ifaceRates, listOf, modeCounts, sessionTone, subscriberOf, tunnelsEnabled,
  type AgwAp, type AgwEventRow, type AgwSession, type AgwTunnel, type IfaceCounters, type IfaceRate,
} from "@/lib/agwmonitor";
import { Badge, Button, Callout, Card, CardHeader, Confirm, Dialog, Empty, ErrorBox, Field, Input, Segmented, Select, Spinner, Table, Td, Th } from "@/components/ui";

// ---- shared bits

const num = (n: number | undefined) => (n ?? 0).toLocaleString();
const dash = (s: string | number | undefined | null) => (s === undefined || s === null || s === "" ? "-" : String(s));

function useNow(everyMs = 1000): number {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const t = setInterval(() => setNow(Date.now()), everyMs);
    return () => clearInterval(t);
  }, [everyMs]);
  return now;
}

function Tile({ label, value, sub, tone }: { label: string; value: React.ReactNode; sub?: React.ReactNode; tone?: "ok" | "err" | "warn" | "info" | "neutral" }) {
  const c = tone === "ok" ? "text-ok" : tone === "err" ? "text-err" : tone === "warn" ? "text-warn" : tone === "info" ? "text-info" : "text-fg";
  return (
    <div className="rounded-md border border-line bg-surface-2 px-3 py-2">
      <p className="label-caps">{label}</p>
      <p className={`mt-0.5 text-xl font-semibold ${c}`}>{value}</p>
      {sub && <p className="mt-0.5 text-xs text-fg-muted">{sub}</p>}
    </div>
  );
}

function KV({ rows }: { rows: [string, React.ReactNode][] }) {
  return (
    <dl className="divide-y divide-line/70 text-[13px]">
      {rows.map(([k, v]) => (
        <div key={k} className="grid grid-cols-[10rem_1fr] gap-3 px-4 py-1.5">
          <dt className="text-fg-muted">{k}</dt>
          <dd className="min-w-0 break-words text-fg">{v}</dd>
        </div>
      ))}
    </dl>
  );
}

function CountRows({ m, empty }: { m: Record<string, number> | undefined; empty: string }) {
  const rows = Object.entries(m ?? {}).filter(([k]) => k !== "");
  if (rows.length === 0) return <p className="px-4 py-3 text-sm text-fg-muted">{empty}</p>;
  return <KV rows={rows.sort((a, b) => b[1] - a[1]).map(([k, v]) => [titleWord(k), num(v)])} />;
}

function Loading({ error, loading }: { error: string | null; loading: boolean }) {
  if (error) return <ErrorBox error={error} />;
  if (loading) return <div className="flex justify-center p-6"><Spinner /></div>;
  return null;
}

function useServing() {
  const status = useAgwLive<AgwStatusLive>("status");
  const held = (status.data?.nodes ?? []).map((n) => n.node as AgwNode);
  return { status, node: servingNode(status.data, held) };
}

// ---- Overview tiles

interface AuthView { eap?: Record<string, number>; sta_up?: boolean; aps?: ApAuth[]; node?: string }
interface ApAuth { ap: string; access_requests: number; accounting_requests: number; accept: number; reject: number; challenge: number }

/** AgwHealthTiles is the Overview's row of stat tiles. */
export function AgwHealthTiles() {
  const status = useAgwLive<AgwStatusLive>("status");
  const auth = useAgwLive<AuthView>("auth");
  const aps = useAgwLive<{ aps?: unknown }>("aps");
  const serving = useServing().node;
  const sn = status.data?.nodes.find((n) => n.node === serving);
  const st = sn?.status;
  const tw = st?.twag;
  const byMode = st?.access?.active_by_access_mode ?? tw?.sessions?.active_by_access_mode ?? status.data?.pair?.agw?.by_access_mode;
  const total: number = Object.values(byMode ?? {}).reduce((x: number, y: number) => x + y, 0) || tw?.sessions?.total || status.data?.pair?.agw?.sessions || 0;
  const sta = (tw?.sta?.state ?? (auth.data?.sta_up ? "open" : auth.data ? "closed" : "")).toLowerCase();
  const staOpen = sta === "open" || sta === "up" || sta === "connected" || sta === "ready";
  const echo = (tw?.s2a?.echo ?? status.data?.pair?.agw?.s2a?.echo ?? "").toLowerCase();
  const echoTone = echo === "healthy" ? "ok" : echo === "unhealthy" ? "err" : "warn";
  const tunnels = st?.access?.tunnels?.count ?? tw?.tunnels?.count ?? status.data?.pair?.agw?.tunnels;
  const apCount = listOf<AgwAp>(aps.data, "aps").length;
  const err = status.error ?? auth.error;
  return (
    <Card>
      <CardHeader title="Gateway Health" description={serving ? `Read from Node ${serving.toUpperCase()}, the serving node.` : "Waiting for a node to answer."} />
      <div className="p-3">
        {err && <ErrorBox error={err} className="mb-3" />}
        {status.isLoading && !status.data ? (
          <Spinner className="m-2" />
        ) : (
          <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-6">
            <Tile label="Sessions" value={num(total)} sub={byModeRows(byMode).map((r) => `${r.label}: ${r.count}`).join(", ")} />
            <Tile label="Auth Success" value={eapSuccessRate(auth.data?.eap)} sub="EAP success rate" tone={auth.data && (auth.data.eap?.failure ?? 0) > (auth.data.eap?.success ?? 0) ? "err" : "neutral"} />
            <Tile label="STa" value={sta ? (staOpen ? "Open" : "Closed") : "-"} tone={sta ? (staOpen ? "ok" : "err") : "neutral"} sub="Diameter to the AAA" />
            <Tile label="S2a Echo" value={echo ? titleWord(echo) : "Unknown"} tone={echoTone} sub="GTP-C to the PGW" />
            <Tile label="Access Points Seen" value={num(apCount)} sub="RADIUS clients that asked" />
            <Tile label="Tunnels" value={num(tunnels)} sub="SoftGRE and EoGRE" />
          </div>
        )}
      </div>
    </Card>
  );
}

// ---- Sessions

type ModeFilter = "all" | "auth_only" | "tunnel" | "vlan";

/** AgwSessionsPage lists the serving node's sessions, with Release and Disconnect. */
export function AgwSessionsPage() {
  const { node } = useServing();
  const live = useAgwLive<{ sessions?: unknown }>("sessions");
  const can = useCan()(CLUSTER_CONTROL);
  const [mode, setMode] = useState<ModeFilter>("all");
  const [q, setQ] = useState("");
  const [ask, setAsk] = useState<{ kind: "release" | "disconnect"; s: AgwSession } | null>(null);
  const qc = useQueryClient();
  const now = useNow(5000);
  const all = listOf<AgwSession>(live.data, "sessions");
  const rows = useMemo(() => filterSessions(all, mode, q), [all, mode, q]);
  const counts = modeCounts(all);
  const act = useMutation({
    mutationFn: (a: { kind: "release" | "disconnect"; s: AgwSession }) => {
      if (!node) throw new Error("No gateway node answers");
      const id = a.kind === "release" ? a.s.imsi : a.s.mac;
      if (!id) throw new Error(a.kind === "release" ? "The session has no IMSI" : "The session has no MAC address");
      return agwFetch(node, `twag/sessions/${encodeURIComponent(id)}/${a.kind}`, { method: "POST" });
    },
    onSuccess: (_d, a) => {
      toast.success(a.kind === "release" ? "Session released" : "Phone disconnected");
      setAsk(null);
      void qc.invalidateQueries({ queryKey: ["agw-live", "sessions"] });
    },
    onError: (e) => toast.error(errorMessage(e)),
  });
  const modeOptions: { value: ModeFilter; label: string }[] = [
    { value: "all", label: `All: ${all.length}` },
    ...ACCESS_MODES.map((m) => ({ value: m.value as ModeFilter, label: `${m.label}: ${counts[m.value] ?? 0}` })),
  ];
  return (
    <div className="space-y-3">
      <Card>
        <CardHeader
          title="Sessions"
          description={node ? `Phones attached through the gateway, read from Node ${node.toUpperCase()}, the serving node. Updates every 2 seconds.` : "Phones attached through the gateway."}
          actions={<Segmented value={mode} onChange={setMode} options={modeOptions} />}
        />
        <div className="grid gap-3 border-b border-line p-3 sm:grid-cols-[minmax(0,24rem)_1fr]">
          <Field label="Search" hint="Matches IMSI, MSISDN, MAC address, IP address, SSID, AP and APN.">
            <Input value={q} onChange={(e) => setQ(e.target.value)} placeholder="001010000000001" />
          </Field>
        </div>
        <Loading error={live.error} loading={live.isLoading && !live.data} />
        {live.data && rows.length === 0 ? (
          <Empty title={all.length === 0 ? "No sessions" : "No session matches"}>
            {all.length === 0 ? "No phone is attached right now. A session appears when a phone completes EAP authentication on an SSID that points at this gateway." : "No session fits the filter and the search. Clear them to see all sessions."}
          </Empty>
        ) : (
          rows.length > 0 && (
            <Table>
              <thead>
                <tr>
                  {["IMSI", "MSISDN", "MAC", "IP", "SSID", "AP", "APN", "Wi-Fi Mode", "Access Mode", "State", "Since"].map((h) => <Th key={h}>{h}</Th>)}
                  {can && <Th />}
                </tr>
              </thead>
              <tbody>
                {rows.map((s) => (
                  <tr key={s.id}>
                    <Td className="font-mono text-xs">{dash(s.imsi)}</Td>
                    <Td className="font-mono text-xs">{dash(s.msisdn)}</Td>
                    <Td className="font-mono text-xs">{dash(s.mac)}</Td>
                    <Td className="font-mono text-xs">{dash(s.ip)}</Td>
                    <Td>{dash(s.ssid)}</Td>
                    <Td>{dash(s.ap || s.nas_ip)}</Td>
                    <Td>{dash(s.apn)}</Td>
                    <Td>{s.wifi_mode ? titleWord(s.wifi_mode) : "-"}</Td>
                    <Td>{accessModeLabel(s.access_mode || "vlan")}</Td>
                    <Td><Badge tone={sessionTone(s.state)}>State: {titleWord(s.state)}</Badge></Td>
                    <Td className="whitespace-nowrap" title={s.created_at}>{s.age_seconds !== undefined ? durationWords(s.age_seconds) : agoWords(s.created_at, now)}</Td>
                    {can && (
                      <Td className="whitespace-nowrap text-right">
                        <Button size="sm" disabled={!s.imsi} onClick={() => setAsk({ kind: "release", s })}>Release</Button>{" "}
                        <Button size="sm" variant="danger" disabled={!s.mac} onClick={() => setAsk({ kind: "disconnect", s })}>Disconnect</Button>
                      </Td>
                    )}
                  </tr>
                ))}
              </tbody>
            </Table>
          )
        )}
        {!can && all.length > 0 && <p className="border-t border-line px-4 py-2 text-xs text-fg-muted">Release and Disconnect need the {CLUSTER_CONTROL} permission.</p>}
      </Card>
      <Confirm
        open={!!ask}
        onOpenChange={(v) => !v && setAsk(null)}
        title={ask?.kind === "release" ? "Release This Session" : "Disconnect This Phone"}
        confirmLabel={ask?.kind === "release" ? "Release" : "Disconnect"}
        danger
        loading={act.isPending}
        onConfirm={() => ask && act.mutate(ask)}
      >
        <p>
          {ask?.kind === "release" ? "Release" : "Disconnect"} the session of <b>{ask?.s.imsi || ask?.s.mac}</b>
          {ask?.s.ssid ? ` on ${ask.s.ssid}` : ""}?
        </p>
        <p className="mt-2 text-fg-muted">
          The gateway sends an S2a Delete Session to the PGW, drops the authentication cache entry and sends a RADIUS Disconnect-Request to the access point, so the phone loses Wi-Fi at once.
          {ask?.kind === "release" ? " The request is made by IMSI." : " The request is made by MAC address."} The phone can attach again by itself.
        </p>
      </Confirm>
    </div>
  );
}

// ---- Access points

/** AgwAccessPointsPage lists the gateway's RADIUS clients, with their counters. */
export function AgwAccessPointsPage() {
  const live = useAgwLive<{ aps?: unknown }>("aps");
  const auth = useAgwLive<AuthView>("auth");
  const now = useNow(5000);
  const list = listOf<AgwAp>(live.data, "aps");
  const fail = new Map((auth.data?.aps ?? []).map((a) => [a.ap, failureRate(a)]));
  return (
    <div className="space-y-3">
      <Card>
        <CardHeader
          title="Access Points"
          description="The access points are the gateway's RADIUS clients: an access point shows up here when it sends its first RADIUS request, grouped by the AP group whose source address matches. Updates every 2 seconds."
        />
        <Loading error={live.error} loading={live.isLoading && !live.data} />
        {live.data && list.length === 0 ? (
          <Empty title="No access points seen">No access point has sent a RADIUS request to this gateway yet. Point an access point at the gateway's RADIUS address with the shared secret of its AP group, then connect a phone.</Empty>
        ) : (
          list.length > 0 && (
            <Table>
              <thead>
                <tr>
                  {["AP Group", "Source IP", "NAS-IP", "NAS-Identifier", "SSID", "BSSID", "First Seen", "Last Seen", "Auth Requests", "Accepts", "Rejects", "Challenges", "Failure Rate", "Sessions", "Disconnect and CoA"].map((h) => <Th key={h}>{h}</Th>)}
                </tr>
              </thead>
              <tbody>
                {list.map((a) => (
                  <tr key={a.source_ip + (a.bssid ?? "")}>
                    <Td>{dash(a.name)}</Td>
                    <Td className="font-mono text-xs">{a.source_ip}</Td>
                    <Td className="font-mono text-xs">{dash(a.nas_ip)}</Td>
                    <Td className="font-mono text-xs">{dash(a.nas_identifier)}</Td>
                    <Td>{dash(a.ssid)}</Td>
                    <Td className="font-mono text-xs">{dash(a.bssid)}</Td>
                    <Td className="whitespace-nowrap" title={a.first_seen}>{agoWords(a.first_seen, now)}</Td>
                    <Td className="whitespace-nowrap" title={a.last_seen}>{agoWords(a.last_seen, now)}</Td>
                    <Td>{num(a.auth_requests)}</Td>
                    <Td className="text-ok">{num(a.auth_ok)}</Td>
                    <Td className={(a.auth_fail ?? 0) > 0 ? "text-err" : ""}>{num(a.auth_fail)}</Td>
                    <Td>{num(a.auth_challenges)}</Td>
                    <Td>{fail.get(a.name ?? "") ?? fail.get(a.source_ip) ?? "-"}</Td>
                    <Td>{num(a.sessions)}</Td>
                    <Td>
                      {a.dm ? (
                        <span className="flex flex-wrap gap-1">
                          <Badge tone="ok">Ack: {num(a.dm.ack)}</Badge>
                          <Badge tone={(a.dm.nak ?? 0) > 0 ? "err" : "neutral"}>Nak: {num(a.dm.nak)}</Badge>
                          <Badge tone={(a.dm.timeout ?? 0) > 0 ? "err" : "neutral"}>Timeout: {num(a.dm.timeout)}</Badge>
                          <Badge tone={(a.dm.error ?? 0) > 0 ? "err" : "neutral"}>Error: {num(a.dm.error)}</Badge>
                          {a.dm.last_result && <Badge tone={eventTone(a.dm.last_result)}>Last: {titleWord(a.dm.last_result)}</Badge>}
                        </span>
                      ) : (
                        <span className="text-fg-muted">None sent</span>
                      )}
                    </Td>
                  </tr>
                ))}
              </tbody>
            </Table>
          )
        )}
      </Card>
    </div>
  );
}

// ---- Authentication

interface AuthFull extends AuthView {
  failures?: Record<string, number>;
  attach_by_wifi_mode?: Record<string, number>;
  der?: Record<string, number>;
  der_latency?: { count: number; avg_ms: number; p50_ms: number; p95_ms: number };
  methods?: Record<string, number>;
  radius_dropped?: Record<string, number>;
  dm?: Record<string, number>;
  events?: { events?: AgwEventRow[] } | AgwEventRow[];
  metrics_error?: string;
}

const ms = (v: number | undefined) => (v === undefined ? "-" : `${v.toFixed(v < 10 ? 1 : 0)} ms`);

/** AgwAuthPage shows the EAP results and the STa link. */
export function AgwAuthPage() {
  const live = useAgwLive<AuthFull>("auth");
  const now = useNow(5000);
  const v = live.data;
  const events = Array.isArray(v?.events) ? v.events : (v?.events?.events ?? []);
  const lat = v?.der_latency;
  const dm = dmRows(v?.dm);
  return (
    <div className="space-y-3">
      <Loading error={live.error} loading={live.isLoading && !v} />
      {v?.metrics_error && <Callout tone="warn" title="The gateway's counters cannot be read">{v.metrics_error}</Callout>}
      {v && (
        <>
          <div className="grid gap-3 lg:grid-cols-3">
            <Card>
              <CardHeader title="EAP Results" description="Exchanges by how they ended since the daemon started." />
              <KV rows={[["Challenge", num(v.eap?.challenge)], ["Success", num(v.eap?.success)], ["Failure", num(v.eap?.failure)], ["Success Rate", eapSuccessRate(v.eap)]]} />
            </Card>
            <Card>
              <CardHeader title="Failures By Cause" description="Why the failed exchanges failed." />
              <CountRows m={v.failures} empty="No failed exchange yet." />
            </Card>
            <Card>
              <CardHeader title="Attach By Wi-Fi Mode" description="Attaches by the Wi-Fi mode the phone used." />
              <CountRows m={v.attach_by_wifi_mode} empty="No attach yet." />
            </Card>
          </div>
          <div className="grid gap-3 lg:grid-cols-3">
            <Card>
              <CardHeader title="STa" description="The Diameter link to the AAA that checks the SIM." actions={<Badge tone={stateTone(v.sta_up ? "open" : "closed")}>STa: {v.sta_up ? "Open" : "Closed"}</Badge>} />
              <KV rows={[["DER Ok", num(v.der?.ok)], ["DER Error", num(v.der?.error)], ["Latency Average", ms(lat?.avg_ms)], ["Latency P50", ms(lat?.p50_ms)], ["Latency P95", ms(lat?.p95_ms)]]} />
            </Card>
            <Card>
              <CardHeader title="EAP Methods" description="Seen in the latest authentication events." />
              <CountRows m={v.methods} empty="No method named in the latest events." />
            </Card>
            <Card>
              <CardHeader title="RADIUS Dropped" description="Requests the gateway dropped, by reason (an unknown client or a bad authenticator)." />
              <CountRows m={v.radius_dropped} empty="Nothing dropped." />
            </Card>
          </div>
          <Card>
            <CardHeader title="Disconnect and CoA" description="Requests the gateway sent to the access points, by kind and result." />
            {dm.length === 0 ? (
              <p className="px-4 py-3 text-sm text-fg-muted">No Disconnect or CoA request sent yet. They go out on Release, Disconnect and session recovery.</p>
            ) : (
              <KV rows={dm.map((r) => [`${titleWord(r.kind)}: ${titleWord(r.result)}`, num(r.count)])} />
            )}
          </Card>
          <Card>
            <CardHeader title="Latest Authentication Events" description="The newest authentication events from the serving node, newest first." />
            {events.length === 0 ? (
              <Empty title="No authentication events">No phone has tried to authenticate since the daemon started.</Empty>
            ) : (
              <Table>
                <thead><tr>{["Time", "Result", "Cause", "IMSI", "MAC", "SSID", "AP", "Detail"].map((h) => <Th key={h}>{h}</Th>)}</tr></thead>
                <tbody>
                  {events.map((e, i) => (
                    <tr key={e.id ?? i}>
                      <Td className="whitespace-nowrap" title={e.time}>{agoWords(e.time, now)}</Td>
                      <Td><Badge tone={eventTone(e.result)}>Result: {e.result ? titleWord(e.result) : "-"}</Badge></Td>
                      <Td>{e.cause ? titleWord(e.cause) : "-"}</Td>
                      <Td className="font-mono text-xs">{dash(e.imsi)}</Td>
                      <Td className="font-mono text-xs">{dash(e.mac)}</Td>
                      <Td>{dash(e.ssid)}</Td>
                      <Td>{dash(e.ap)}</Td>
                      <Td className="max-w-xs truncate" title={e.detail}>{dash(e.detail)}</Td>
                    </tr>
                  ))}
                </tbody>
              </Table>
            )}
          </Card>
        </>
      )}
    </div>
  );
}

// ---- Tunnels

/** AgwTunnelsLivePage lists the SoftGRE and EoGRE tunnels from the access points. */
export function AgwTunnelsLivePage() {
  const live = useAgwLive<{ tunnels?: unknown }>("tunnels");
  const now = useNow(5000);
  const list = listOf<AgwTunnel>(live.data, "tunnels");
  const enabled = tunnelsEnabled(live.data);
  return (
    <Card>
      <CardHeader title="Tunnels" description="One tunnel per access point in the Tunnel access mode, with its peer and counters. Updates every 2 seconds." />
      <Loading error={live.error} loading={live.isLoading && !live.data} />
      {live.data && enabled === false ? (
        <Empty title="The Tunnel access mode is off">
          Nothing listens for GRE, so there are no tunnels to show. Turn the mode on under <Link to="/c/agw/access-mode" className="text-accent underline">Access Mode</Link> and set the local address and the client pool under <Link to="/c/agw/tunnels" className="text-accent underline">Tunnel Settings</Link>.
        </Empty>
      ) : live.data && list.length === 0 ? (
        <Empty title="No tunnels up">The Tunnel access mode is on, but no access point has opened a tunnel yet. Point an access point's SoftGRE or EoGRE tunnel at the gateway's tunnel address.</Empty>
      ) : (
        list.length > 0 && (
          <Table>
            <thead><tr>{["Peer (AP)", "Interface", "First Seen", "Last Seen", "Idle", "Rx Packets", "Tx Packets", "Rx Bytes", "Tx Bytes", "Keepalives", "Sessions"].map((h) => <Th key={h}>{h}</Th>)}</tr></thead>
            <tbody>
              {list.map((t) => (
                <tr key={t.ap_address + (t.interface ?? "")}>
                  <Td className="font-mono text-xs">{t.ap_address}</Td>
                  <Td className="font-mono text-xs">{dash(t.interface)}</Td>
                  <Td className="whitespace-nowrap" title={t.first_seen}>{agoWords(t.first_seen, now)}</Td>
                  <Td className="whitespace-nowrap" title={t.last_seen}>{agoWords(t.last_seen, now)}</Td>
                  <Td>{t.idle_seconds !== undefined ? durationWords(t.idle_seconds) : "-"}</Td>
                  <Td>{num(t.rx_packets)}</Td>
                  <Td>{num(t.tx_packets)}</Td>
                  <Td>{bytesWords(t.rx_bytes ?? 0)}</Td>
                  <Td>{bytesWords(t.tx_bytes ?? 0)}</Td>
                  <Td>{num(t.keepalives)}</Td>
                  <Td>{num(t.sessions)}</Td>
                </tr>
              ))}
            </tbody>
          </Table>
        )
      )}
    </Card>
  );
}

// ---- Data plane

interface DataPlaneView {
  node?: string;
  sampled_at?: string;
  echo_up?: number;
  echo?: Record<string, number>;
  gtpu_error_indications?: number;
  s2a_create?: Record<string, number>;
  s2a_create_causes?: Record<string, number>;
  s2a_create_latency?: { count: number; avg_ms: number; p50_ms: number; p95_ms: number };
  s2a_delete?: Record<string, number>;
  dhcp?: Record<string, number>;
  tunnel_events?: Record<string, number>;
  interfaces?: IfaceCounters[];
  metrics_error?: string;
  node_metrics_error?: string;
}

/** AgwDataPlanePage shows the S2a and GTP counters and the interface rates. */
export function AgwDataPlanePage() {
  const live = useAgwLive<DataPlaneView>("dataplane");
  const v = live.data;
  const prev = useRef<{ at: number; by: Record<string, IfaceCounters> } | null>(null);
  const [rates, setRates] = useState<IfaceRate[]>([]);
  useEffect(() => {
    if (!v?.interfaces) return;
    const at = v.sampled_at ? Date.parse(v.sampled_at) : Date.now();
    const p = prev.current;
    if (p && at > p.at) setRates(ifaceRates(p.by, v.interfaces, (at - p.at) / 1000));
    else if (!p) setRates(ifaceRates(undefined, v.interfaces, 1));
    if (!p || at > p.at) prev.current = { at, by: Object.fromEntries(v.interfaces.map((i) => [i.device, i])) };
  }, [v?.sampled_at, v?.interfaces]);
  const echo = echoWords(v?.echo_up);
  const lat = v?.s2a_create_latency;
  const ok = v?.s2a_create?.ok ?? 0;
  const bad = Object.entries(v?.s2a_create ?? {}).filter(([k]) => k !== "ok").reduce((a, [, n]) => a + n, 0);
  return (
    <div className="space-y-3">
      <Loading error={live.error} loading={live.isLoading && !v} />
      {v?.metrics_error && <Callout tone="warn" title="The gateway's counters cannot be read">{v.metrics_error}</Callout>}
      {v && (
        <>
          <div className="grid gap-3 lg:grid-cols-3">
            <Card>
              <CardHeader title="GTP Echo" description="GTP-C echo requests to the PGW." actions={<Badge tone={stateTone(echo.toLowerCase())}>S2a Echo: {echo}</Badge>} />
              <KV rows={[...Object.entries(v.echo ?? {}).map(([k, n]) => [`Echo ${titleWord(k)}`, num(n)] as [string, string]), ["GTP-U Error Indications", <span key="e" className={(v.gtpu_error_indications ?? 0) > 0 ? "text-err" : ""}>{num(v.gtpu_error_indications)}</span>]]} />
            </Card>
            <Card>
              <CardHeader title="S2a Create Session" description="Session set-up toward the PGW." />
              <KV rows={[["Ok", num(ok)], ["Failed", <span key="f" className={bad > 0 ? "text-err" : ""}>{num(bad)}</span>], ["Success Rate", percent(ok, ok + bad)], ["Latency Average", ms(lat?.avg_ms)], ["Latency P50", ms(lat?.p50_ms)], ["Latency P95", ms(lat?.p95_ms)]]} />
            </Card>
            <Card>
              <CardHeader title="S2a Failures By Cause" description="The PGW's cause for each failed Create Session." />
              <CountRows m={v.s2a_create_causes} empty="No failed Create Session." />
            </Card>
          </div>
          <div className="grid gap-3 lg:grid-cols-3">
            <Card>
              <CardHeader title="S2a Delete Session" description="Session tear-down toward the PGW, by result." />
              <CountRows m={v.s2a_delete} empty="No delete yet." />
            </Card>
            <Card>
              <CardHeader title="DHCP" description="Messages the gateway's DHCP server handled, by type." />
              <CountRows m={v.dhcp} empty="No DHCP message yet. Only the Tunnel and VLAN access modes use DHCP." />
            </Card>
            <Card>
              <CardHeader title="Tunnel Events" description="Tunnels coming up, going down and timing out." />
              <CountRows m={v.tunnel_events} empty="No tunnel event yet." />
            </Card>
          </div>
          <Card>
            <CardHeader title="Interfaces" description="Counters of the gateway's data plane interfaces, with the rate since the previous update." />
            {v.node_metrics_error && <p className="px-4 py-2 text-xs text-warn">The host's interface counters cannot be read: {v.node_metrics_error}</p>}
            {(v.interfaces ?? []).length === 0 ? (
              <Empty title="No interfaces">The host exporter reports no gtp0, twag0, br-agw or gretap interface yet. They exist once the gateway runs.</Empty>
            ) : (
              <Table>
                <thead><tr>{["Interface", "Rx Rate", "Tx Rate", "Rx Packets Per Second", "Tx Packets Per Second", "Rx Bytes", "Tx Bytes", "Errors", "Drops"].map((h) => <Th key={h}>{h}</Th>)}</tr></thead>
                <tbody>
                  {(v.interfaces ?? []).map((i) => {
                    const r = rates.find((x) => x.device === i.device);
                    const errs = i.rx_errs + i.tx_errs;
                    const drops = i.rx_drop + i.tx_drop;
                    return (
                      <tr key={i.device}>
                        <Td className="font-mono text-xs">{i.device}</Td>
                        <Td>{bytesWords(r?.rxBytes ?? 0)}/s</Td>
                        <Td>{bytesWords(r?.txBytes ?? 0)}/s</Td>
                        <Td>{Math.round(r?.rxPackets ?? 0)}</Td>
                        <Td>{Math.round(r?.txPackets ?? 0)}</Td>
                        <Td>{bytesWords(i.rx_bytes)}</Td>
                        <Td>{bytesWords(i.tx_bytes)}</Td>
                        <Td className={errs > 0 ? "text-err" : ""}>{num(errs)}</Td>
                        <Td className={drops > 0 ? "text-err" : ""}>{num(drops)}</Td>
                      </tr>
                    );
                  })}
                </tbody>
              </Table>
            )}
          </Card>
        </>
      )}
    </div>
  );
}

// ---- History

interface HistEvent extends AgwEventRow { node?: string }
interface HistList { items: HistEvent[]; total: number }
interface Timeline { subscriber: string; imsi?: string; msisdn?: string; macs: string[]; aps: string[]; ssids: string[]; auths: number; auth_failures: number; attaches: number; detaches: number; events: HistEvent[] }
interface HistStatus { retention: { days: number; size_mb: number }; events: number; by_type?: Record<string, number>; bytes: number; oldest?: string; last_read?: string; last_error?: string }

const HIST_TYPES = ["", "auth", "attach", "detach", "recovery", "admin", "ha", "config"];
const WINDOWS: { value: string; label: string }[] = [
  { value: "0", label: "All Time" }, { value: "1", label: "Last Hour" }, { value: "24", label: "Last 24 Hours" }, { value: "168", label: "Last 7 Days" },
];

function HistRows({ rows, now, onSubscriber }: { rows: HistEvent[]; now: number; onSubscriber?: (s: string) => void }) {
  return (
    <Table>
      <thead><tr>{["Time", "Node", "Type", "Result", "Cause", "Subscriber", "MAC", "IP", "SSID", "AP", "Detail"].map((h) => <Th key={h}>{h}</Th>)}</tr></thead>
      <tbody>
        {rows.map((e, i) => {
          const sub = subscriberOf(e);
          return (
            <tr key={`${e.node}-${e.id}-${i}`}>
              <Td className="whitespace-nowrap" title={e.time}>{e.time ? new Date(e.time).toLocaleString() : "-"}<span className="ml-1 text-xs text-fg-subtle">{agoWords(e.time, now)}</span></Td>
              <Td>{e.node ? `Node ${e.node.toUpperCase()}` : "-"}</Td>
              <Td>{e.type ? titleWord(e.type) : "-"}</Td>
              <Td>{e.result ? <Badge tone={eventTone(e.result)}>Result: {titleWord(e.result)}</Badge> : "-"}</Td>
              <Td>{e.cause ? titleWord(e.cause) : "-"}</Td>
              <Td className="font-mono text-xs">
                {sub && onSubscriber ? <button className="text-accent underline" onClick={() => onSubscriber(sub)}>{sub}</button> : dash(sub)}
                {e.msisdn && e.imsi ? <span className="ml-1 text-fg-subtle">{e.msisdn}</span> : null}
              </Td>
              <Td className="font-mono text-xs">{dash(e.mac)}</Td>
              <Td className="font-mono text-xs">{dash(e.ip)}</Td>
              <Td>{dash(e.ssid)}</Td>
              <Td>{dash(e.ap)}</Td>
              <Td className="max-w-xs truncate" title={e.detail}>{dash(e.detail)}</Td>
            </tr>
          );
        })}
      </tbody>
    </Table>
  );
}

/** AgwHistoryPage shows the events EasyManager keeps, with filters, a subscriber timeline and the retention. */
export function AgwHistoryPage() {
  const can = useCan()(CLUSTER_WRITE);
  const qc = useQueryClient();
  const now = useNow(5000);
  const [f, setF] = useState({ type: "", result: "", subscriber: "", node: "", window: "24" });
  const [page, setPage] = useState(0);
  const [tl, setTl] = useState<string | null>(null);
  const limit = 100;
  const q = historyQuery({ type: f.type, result: f.result, subscriber: f.subscriber, node: f.node, windowHours: Number(f.window), limit, offset: page * limit }, Math.floor(now / 60000) * 60000);
  const events = useQuery({ queryKey: ["agw-history", q], queryFn: () => agwApi<HistList>(`agw/history/events?${q}`), refetchInterval: 5000, retry: false });
  const status = useQuery({ queryKey: ["agw-history-status"], queryFn: () => agwApi<HistStatus>("agw/history/status"), refetchInterval: 5000, retry: false });
  const timeline = useQuery({ queryKey: ["agw-history-timeline", tl], queryFn: () => agwApi<Timeline>(`agw/history/timeline?subscriber=${encodeURIComponent(tl ?? "")}`), enabled: !!tl, refetchInterval: 5000, retry: false });
  const set = (k: keyof typeof f) => (v: string) => { setF({ ...f, [k]: v }); setPage(0); };
  const total = events.data?.total ?? 0;
  const st = status.data;
  return (
    <div className="space-y-3">
      <Card>
        <CardHeader title="History Store" description="EasyManager reads both nodes' event feeds every 5 seconds and keeps them here, so the history survives a daemon restart and a switchover." />
        {status.error ? <ErrorBox error={status.error} className="m-3" /> : !st ? <div className="p-3"><Spinner /></div> : (
          <div className="grid gap-3 p-3 sm:grid-cols-2 lg:grid-cols-4">
            <Tile label="Events" value={num(st.events)} sub={Object.entries(st.by_type ?? {}).map(([k, n]) => `${titleWord(k)}: ${n}`).join(", ")} />
            <Tile label="Size" value={bytesWords(st.bytes)} sub={`Limit: ${st.retention.size_mb} MB`} />
            <Tile label="Oldest" value={st.oldest ? agoWords(st.oldest, now) : "-"} sub={st.oldest ? new Date(st.oldest).toLocaleString() : "Nothing stored yet"} />
            <Tile label="Last Error" value={st.last_error ? "Error" : "None"} tone={st.last_error ? "err" : "ok"} sub={st.last_error || (st.last_read ? `Last read ${agoWords(st.last_read, now)}` : undefined)} />
          </div>
        )}
      </Card>
      <Card>
        <CardHeader title="Events" description="Authentications, attaches, detaches, recoveries, administrator actions, role changes and configuration applies from both nodes, newest first." />
        <div className="grid gap-3 border-b border-line p-3 sm:grid-cols-2 lg:grid-cols-5">
          <Field label="Type" hint="The kind of event."><Select value={f.type} onChange={(e) => set("type")(e.target.value)}>{HIST_TYPES.map((t) => <option key={t} value={t}>{t ? titleWord(t) : "All Types"}</option>)}</Select></Field>
          <Field label="Result" hint="For example success or failure."><Input value={f.result} onChange={(e) => set("result")(e.target.value)} placeholder="failure" /></Field>
          <Field label="Subscriber" hint="An IMSI, MSISDN or MAC address."><Input value={f.subscriber} onChange={(e) => set("subscriber")(e.target.value)} placeholder="001010000000001" /></Field>
          <Field label="Node" hint="Which gateway node logged the event."><Select value={f.node} onChange={(e) => set("node")(e.target.value)}><option value="">Both Nodes</option><option value="a">Node A</option><option value="b">Node B</option></Select></Field>
          <Field label="Time Window" hint="How far back to look."><Select value={f.window} onChange={(e) => set("window")(e.target.value)}>{WINDOWS.map((w) => <option key={w.value} value={w.value}>{w.label}</option>)}</Select></Field>
        </div>
        {events.error ? <ErrorBox error={events.error} className="m-3" /> : events.isLoading ? <div className="p-6"><Spinner /></div> : (events.data?.items ?? []).length === 0 ? (
          <Empty title="No events">Nothing matches the filters, or the gateway has not logged an event in this window yet. Widen the time window or clear the filters.</Empty>
        ) : (
          <>
            <HistRows rows={events.data?.items ?? []} now={now} onSubscriber={setTl} />
            <div className="flex items-center justify-between border-t border-line px-4 py-2 text-xs text-fg-muted">
              <span>Showing {page * limit + 1} to {page * limit + (events.data?.items.length ?? 0)} of {num(total)}</span>
              <span className="flex gap-2"><Button size="sm" disabled={page === 0} onClick={() => setPage(page - 1)}>Previous</Button><Button size="sm" disabled={(page + 1) * limit >= total} onClick={() => setPage(page + 1)}>Next</Button></span>
            </div>
          </>
        )}
      </Card>
      {st && <RetentionCard key={`${st.retention.days}-${st.retention.size_mb}`} days={st.retention.days} sizeMB={st.retention.size_mb} can={can} onSaved={() => { void qc.invalidateQueries({ queryKey: ["agw-history-status"] }); }} />}
      <Dialog open={!!tl} onOpenChange={(v) => !v && setTl(null)} wide title={`Timeline: ${tl ?? ""}`} description="Every event of this subscriber, oldest first." footer={<Button onClick={() => setTl(null)}>Close</Button>}>
        {timeline.error ? <ErrorBox error={timeline.error} /> : !timeline.data ? <Spinner /> : (
          <div className="space-y-3">
            <div className="flex flex-wrap gap-2">
              <Badge>Authentications: {timeline.data.auths}</Badge>
              <Badge tone={timeline.data.auth_failures > 0 ? "err" : "ok"}>Failures: {timeline.data.auth_failures}</Badge>
              <Badge>Attaches: {timeline.data.attaches}</Badge>
              <Badge>Detaches: {timeline.data.detaches}</Badge>
            </div>
            <KV rows={[["IMSI", dash(timeline.data.imsi)], ["MSISDN", dash(timeline.data.msisdn)], ["MAC Addresses", dash(timeline.data.macs.join(", "))], ["Access Points", dash(timeline.data.aps.join(", "))], ["SSIDs", dash(timeline.data.ssids.join(", "))]]} />
            {timeline.data.events.length === 0 ? <Empty title="No events">No event of this subscriber is stored.</Empty> : <HistRows rows={timeline.data.events} now={now} />}
          </div>
        )}
      </Dialog>
    </div>
  );
}

function RetentionCard({ days, sizeMB, can, onSaved }: { days: number; sizeMB: number; can: boolean; onSaved: () => void }) {
  const [d, setD] = useState(String(days));
  const [s, setS] = useState(String(sizeMB));
  const save = useMutation({
    mutationFn: () => agwApi("agw/history/retention", { method: "PUT", body: { days: Number(d), size_mb: Number(s) } }),
    onSuccess: () => { toast.success("Retention saved"); onSaved(); },
    onError: (e) => toast.error(errorMessage(e)),
  });
  const dn = Number(d), sn = Number(s);
  const valid = Number.isInteger(dn) && dn >= 1 && dn <= 3650 && Number.isInteger(sn) && sn >= 16 && sn <= 65536;
  return (
    <Card>
      <CardHeader title="Retention" description="How long and how much history EasyManager keeps. Whichever limit is reached first drops the oldest events." />
      <div className="grid gap-3 p-3 sm:grid-cols-2 lg:grid-cols-4">
        <Field label="Days" hint="Events older than this are dropped. 1 to 3650."><Input type="number" min={1} max={3650} value={d} disabled={!can} onChange={(e) => setD(e.target.value)} /></Field>
        <Field label="Size Limit (MB)" hint="The history file's size limit. 16 to 65536."><Input type="number" min={16} max={65536} value={s} disabled={!can} onChange={(e) => setS(e.target.value)} /></Field>
        <div className="flex items-end"><Button variant="primary" disabled={!can || !valid || (dn === days && sn === sizeMB)} loading={save.isPending} onClick={() => save.mutate()}>Save Retention</Button></div>
      </div>
      {!can && <p className="border-t border-line px-4 py-2 text-xs text-fg-muted">Changing the retention needs the {CLUSTER_WRITE} permission.</p>}
    </Card>
  );
}

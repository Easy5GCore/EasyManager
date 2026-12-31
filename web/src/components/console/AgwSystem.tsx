// The Wi-Fi gateway's System pages: High Availability (the shared cluster diagram, a card per node, pairing), Upgrade
// (the kit on both nodes, in the kit's order, as one EasyManager job) and Core TWAG (the packet core's side of S2a).
import { useCallback, useState } from "react";
import { Link } from "@tanstack/react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowUpCircle, GitMerge, Waypoints } from "lucide-react";
import { api, ApiError, errorMessage, unwrap } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { CLUSTER_CONTROL } from "@/lib/permissions";
import { agwApi, agwFetch, roleTone, type AgwNode } from "@/lib/agw";
import { managerCard, type FleetViewLike } from "@/lib/fleet";
import type { ClusterModel } from "@/lib/cluster";
import { bootstrapProblem, emptyBootstrapForm, type BootstrapNodeForm } from "@/lib/epdgbootstrap";
import { isCommit, shortCommit, twagProblem, upgradeOrder, upgradeProblem } from "@/lib/agwsystem";
import { Badge, Button, Callout, Card, CardHeader, Confirm, ErrorBox, Field, Input, Spinner } from "@/components/ui";
import { JobSteps, JobSummary, useJob } from "@/components/config/JobProgress";
import { ClusterDiagram } from "@/components/ha/ClusterDiagram";
import { clusterKey, followSwitchover, useCluster, useNow } from "@/components/cluster/useCluster";
import { useClusterActions } from "@/routes/cluster";

interface AgwJobRef {
  job_id: number;
}

function JobBlock({ id, label }: { id: number | undefined; label: string }) {
  const job = useJob(id);
  if (!id) return null;
  return (
    <div className="space-y-2 border-t border-line pt-3" data-job={id}>
      <div className="flex items-center gap-2">
        <span className="font-medium">
          {label} {id}
        </span>
        {job.data && <JobSummary job={job.data} />}
      </div>
      {job.data && <JobSteps job={job.data} />}
    </div>
  );
}

// ---- High Availability

interface NodeHA {
  paired?: boolean;
  role?: string;
  link?: string;
  pair_status?: string;
  status?: { role?: string; eligible?: boolean; not_eligible?: string; maintenance?: boolean };
}

function NodeHACard({ node }: { node: AgwNode }) {
  const can = useCan()(CLUSTER_CONTROL);
  const qc = useQueryClient();
  const [ask, setAsk] = useState(false);
  const [refused, setRefused] = useState("");
  const L = node.toUpperCase();
  const q = useQuery({ queryKey: ["agw-ha", node], queryFn: () => agwFetch<NodeHA>(node, "/api/v1/ha"), refetchInterval: 5000, retry: false });
  const h = q.data;
  const role = h?.status?.role ?? h?.role ?? "";
  const switchover = useMutation({
    mutationFn: () => unwrap(api.POST("/cluster/switchover", { body: { pair: "agw", node } })),
    onSuccess: (r) => {
      setAsk(false);
      if (r.accepted) {
        setRefused("");
        followSwitchover();
        void qc.invalidateQueries({ queryKey: clusterKey });
        void qc.invalidateQueries({ queryKey: ["agw-ha"] });
      } else setRefused(r.reason || "The pair refused the switchover.");
    },
  });
  const maint = useMutation({
    mutationFn: (on: boolean) => agwFetch(node, "/api/v1/ha/maintenance", { method: "POST", body: { on } }),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ["agw-ha", node] }),
  });
  const noMaint = maint.error instanceof ApiError && maint.error.status === 404;
  return (
    <Card>
      <CardHeader
        title={
          <span className="flex flex-wrap items-center gap-2">
            Node {L}
            {role && <Badge tone={roleTone(role)}>Role: {role.charAt(0).toUpperCase() + role.slice(1)}</Badge>}
          </span>
        }
        description="This node's own view of the pair, read every 5 seconds."
      />
      <div className="space-y-3 px-4 py-3 text-[13px]">
        {q.isLoading && <Spinner className="m-2" />}
        <ErrorBox error={q.error} />
        {h && (
          <dl className="grid gap-x-6 gap-y-2 sm:grid-cols-2">
            <div>
              <dt className="text-fg-muted">Paired</dt>
              <dd><Badge tone={h.paired ? "ok" : "neutral"}>Paired: {h.paired ? "Yes" : "No"}</Badge></dd>
            </div>
            <div>
              <dt className="text-fg-muted">Pair Link</dt>
              <dd><Badge tone={h.link === "up" ? "ok" : h.link ? "err" : "neutral"}>Link: {h.link || "Unknown"}</Badge></dd>
            </div>
            <div>
              <dt className="text-fg-muted">Can Take Over</dt>
              <dd>
                <Badge tone={h.status?.eligible ? "ok" : "warn"}>Can Take Over: {h.status?.eligible ? "Yes" : "No"}</Badge>
                {!h.status?.eligible && h.status?.not_eligible && <span className="ml-2 text-fg-muted">{h.status.not_eligible}</span>}
              </dd>
            </div>
            <div>
              <dt className="text-fg-muted">Maintenance</dt>
              <dd><Badge tone={h.status?.maintenance ? "warn" : "neutral"}>Maintenance: {h.status?.maintenance ? "On" : "Off"}</Badge></dd>
            </div>
          </dl>
        )}
        <div className="flex flex-wrap gap-2">
          <Button size="sm" variant="primary" disabled={!can || role === "active" || !h?.paired} onClick={() => setAsk(true)}>
            Make Active
          </Button>
          <Button size="sm" disabled={!can || !h?.paired} loading={maint.isPending} onClick={() => maint.mutate(!h?.status?.maintenance)}>
            Maintenance {h?.status?.maintenance ? "Off" : "On"}
          </Button>
        </div>
        {refused && <Callout tone="warn" title="Switchover Refused">{refused}</Callout>}
        {noMaint && <p className="text-fg-muted">This gateway kit has no maintenance mode yet.</p>}
        {maint.error && !noMaint && <ErrorBox error={errorMessage(maint.error)} />}
        {!can && <p className="text-fg-muted">These actions need the cluster control permission.</p>}
      </div>
      <Confirm open={ask} onOpenChange={setAsk} title={`Make Node ${L} Active?`} confirmLabel="Make Active" danger loading={switchover.isPending} onConfirm={() => switchover.mutate()}>
        <p>Node {L} takes over the Wi-Fi gateway service. Phones re-authenticate while the sessions move; the pair refuses it when the node cannot take over.</p>
        <ErrorBox error={switchover.error ? errorMessage(switchover.error) : undefined} className="mt-3" />
      </Confirm>
    </Card>
  );
}

const bootKey = ["agw-bootstrap"];

interface BootView {
  nodes: { node: string; name?: string; management?: string; transit?: string; paired: boolean }[];
  can: boolean;
  why?: string;
  running_job?: number;
}

function BootInputs({ letter, v, set }: { letter: string; v: BootstrapNodeForm; set: (n: BootstrapNodeForm) => void }) {
  const f = (k: keyof BootstrapNodeForm, label: string, hint: string, ph: string) => (
    <Field label={`Node ${letter}: ${label}`} hint={hint}>
      <Input className="mono" value={v[k]} placeholder={ph} onChange={(e) => set({ ...v, [k]: e.target.value })} />
    </Field>
  );
  return (
    <div className="space-y-3">
      {f("loopback", "Loopback", "The node's own /32, announced into OSPF (NODE_LOOPBACK).", "10.10.0.11")}
      {f("link_ip", "Pair Link Address", "The node's /32 on the pair link ha0; never announced (LINK_IP).", "10.10.1.11")}
      {f("upstream_rid", "Upstream Router ID", "The OSPF router ID of the upstream router (UPSTREAM_RID).", "10.10.0.1")}
      {f("wg_port", "WireGuard Port", "UDP port of the pair link (WG_PORT). Empty: 51820.", "51820")}
    </div>
  );
}

function PairTheNodes() {
  const can = useCan()(CLUSTER_CONTROL);
  const qc = useQueryClient();
  const [form, setForm] = useState(emptyBootstrapForm);
  const [ask, setAsk] = useState(false);
  const [jobId, setJobId] = useState<number | undefined>();
  const q = useQuery({ queryKey: bootKey, queryFn: () => agwApi<BootView>("cluster/pairs/agw/bootstrap"), refetchInterval: 5000, retry: false });
  const v = q.data;
  const id = jobId ?? v?.running_job;
  const problem = bootstrapProblem(form);
  const start = useMutation({
    mutationFn: () => {
      const n = (x: BootstrapNodeForm) => ({ loopback: x.loopback.trim(), link_ip: x.link_ip.trim(), upstream_rid: x.upstream_rid.trim(), ...(x.wg_port.trim() ? { wg_port: Number(x.wg_port) } : {}) });
      return agwApi<AgwJobRef>("cluster/pairs/agw/bootstrap", { method: "POST", body: { a: n(form.a), b: n(form.b), confirm: true } });
    },
    onSuccess: (r) => {
      setAsk(false);
      setJobId(r.job_id);
      void qc.invalidateQueries({ queryKey: bootKey });
    },
  });
  if (v && !v.can && !id) return null;
  return (
    <Card>
      <CardHeader
        title={<span className="flex items-center gap-2">Pair The Nodes <Badge tone={v?.can ? "info" : "neutral"}>Status: {v?.can ? "Ready" : "Not Available"}</Badge></span>}
        description="Pairs the two single gateway nodes through their management APIs: the controller, the pair key (encrypted), the pair settings, the files, then Node A active and Node B standby. EasyManager switches the pair itself, so no key goes to the core."
      />
      <div className="space-y-3 px-4 py-3 text-[13px]">
        {q.isLoading && <Spinner className="m-2" />}
        <ErrorBox error={q.error} />
        {v?.can && (
          <>
            <div className="grid gap-6 md:grid-cols-2">
              {v.nodes.map((n) => (
                <div key={n.node} className="text-fg-muted">
                  Node {n.node.toUpperCase()}: <span className="mono text-fg">{n.name || "?"}</span> (management {n.management || "?"}, transit {n.transit || "?"})
                </div>
              ))}
            </div>
            <div className="grid gap-6 md:grid-cols-2">
              <BootInputs letter="A" v={form.a} set={(a) => setForm({ ...form, a })} />
              <BootInputs letter="B" v={form.b} set={(b) => setForm({ ...form, b })} />
            </div>
            {problem && <p className="text-fg-muted">{problem}</p>}
            <Button variant="primary" disabled={!can || !!problem} onClick={() => setAsk(true)}>
              <GitMerge className="size-4" aria-hidden /> Pair The Nodes
            </Button>
            {!can && <p className="text-fg-muted">Pairing needs the cluster control permission.</p>}
          </>
        )}
        <JobBlock id={id} label="Pair Job" />
      </div>
      <Confirm open={ask} onOpenChange={setAsk} title="Pair The Gateway Nodes?" confirmLabel="Pair The Nodes" danger loading={start.isPending} onConfirm={() => start.mutate()}>
        <p>The single-node gateways stop on both nodes and Wi-Fi access stops until the pair starts (a few minutes). Phones re-authenticate afterwards.</p>
        <ErrorBox error={start.error ? errorMessage(start.error) : undefined} className="mt-3" />
      </Confirm>
    </Card>
  );
}

export function AgwHAPage({ nodes }: { nodes: AgwNode[] }) {
  const q = useCluster();
  const now = useNow();
  const can = useCan();
  const v = q.data as FleetViewLike | undefined;
  const mgr = v?.manager.nodes;
  const managerRole = useCallback((node: "a" | "b") => mgr?.find((n) => n.id === node)?.role, [mgr]);
  const actions = useClusterActions(can(CLUSTER_CONTROL), managerRole);
  return (
    <div className="space-y-4">
      <Card>
        <CardHeader title="The Cluster at a Glance" description="Every pair of the stack, as the packet core reports it, live. Make Active on any node switches its pair over." />
        <div className="p-4">
          <ErrorBox error={q.error} />
          {q.isLoading && <Spinner className="m-2" />}
          {v?.live?.model && <ClusterDiagram model={v.live.model as ClusterModel} now={now} here={null} actions={actions} manager={managerCard(v.manager)} />}
        </div>
      </Card>
      <div className="grid gap-4 lg:grid-cols-2">
        {nodes.map((n) => (
          <NodeHACard key={n} node={n} />
        ))}
      </div>
      {nodes.length === 2 && <PairTheNodes />}
    </div>
  );
}

// ---- Upgrade

interface UpgradeView {
  nodes: { node: string; role?: string; commit?: string; describe?: string; dirty?: boolean; previous?: string; rollback_possible?: boolean; error?: string }[];
  latest?: string;
  latest_error?: string;
  repo?: string;
  up_to_date?: boolean;
  single?: boolean;
  sessions?: number;
  running_job?: number;
}

const upKey = ["agw-upgrade"];

export function AgwUpgradePage(_: { nodes: AgwNode[] }) {
  const can = useCan()(CLUSTER_CONTROL);
  const qc = useQueryClient();
  const [jobId, setJobId] = useState<number | undefined>();
  const [ask, setAsk] = useState<"upgrade" | "rollback" | null>(null);
  const [ref, setRef] = useState<string | null>(null);
  const [commit, setCommit] = useState<string | null>(null);
  const q = useQuery({
    queryKey: upKey,
    queryFn: () => agwApi<UpgradeView>("agw/upgrade"),
    refetchInterval: (query) => (jobId || query.state.data?.running_job ? 3000 : 5000),
    retry: false,
  });
  const v = q.data;
  const id = jobId ?? v?.running_job;
  const refVal = ref ?? v?.latest ?? "";
  const commitVal = commit ?? v?.latest ?? "";
  const problem = upgradeProblem(refVal, commitVal);
  const done = (r: AgwJobRef) => {
    setAsk(null);
    setJobId(r.job_id);
    void qc.invalidateQueries({ queryKey: upKey });
  };
  const upgrade = useMutation({ mutationFn: () => agwApi<AgwJobRef>("agw/upgrade", { method: "POST", body: { ref: refVal.trim() || undefined, commit: commitVal.trim() } }), onSuccess: done });
  const rollback = useMutation({ mutationFn: () => agwApi<AgwJobRef>("agw/upgrade/rollback", { method: "POST", body: { confirm: true } }), onSuccess: done });
  const rollbackOk = !!v && v.nodes.length > 0 && v.nodes.every((n) => n.rollback_possible);
  const busy = !!v?.running_job;
  return (
    <div className="space-y-4">
      {q.isLoading && <Spinner className="m-6" />}
      <ErrorBox error={q.error} />
      {v && (
        <>
          <div className="grid gap-4 lg:grid-cols-2">
            {v.nodes.map((n) => (
              <Card key={n.node}>
                <CardHeader
                  title={
                    <span className="flex flex-wrap items-center gap-2">
                      Node {n.node.toUpperCase()}
                      {n.role && <Badge tone={roleTone(n.role)}>Role: {n.role.charAt(0).toUpperCase() + n.role.slice(1)}</Badge>}
                      {n.error ? <Badge tone="err">Status: Cannot Be Read</Badge> : <Badge tone={n.commit === v.latest ? "ok" : "warn"}>Kit: {n.commit === v.latest ? "Latest" : "Behind"}</Badge>}
                    </span>
                  }
                />
                <dl className="grid gap-x-6 gap-y-2 px-4 py-3 text-[13px] sm:grid-cols-2">
                  <div><dt className="text-fg-muted">Commit</dt><dd className="mono">{shortCommit(n.commit)}</dd></div>
                  <div><dt className="text-fg-muted">Describe</dt><dd className="mono">{n.describe || "—"}</dd></div>
                  <div><dt className="text-fg-muted">Modified Files</dt><dd><Badge tone={n.dirty ? "warn" : "ok"}>Modified: {n.dirty ? "Yes" : "No"}</Badge></dd></div>
                  <div><dt className="text-fg-muted">Previous Kit</dt><dd className="mono">{shortCommit(n.previous)}</dd></div>
                  <div><dt className="text-fg-muted">Rollback</dt><dd><Badge tone={n.rollback_possible ? "info" : "neutral"}>Rollback: {n.rollback_possible ? "Possible" : "Not Possible"}</Badge></dd></div>
                  {n.error && <div className="sm:col-span-2 text-err">{n.error}</div>}
                </dl>
              </Card>
            ))}
          </div>
          <Card>
            <CardHeader
              title={
                <span className="flex flex-wrap items-center gap-2">
                  {v.single ? "Single-Node Upgrade" : "Pair Upgrade"}
                  <Badge tone={v.up_to_date ? "ok" : "info"}>{v.up_to_date ? "Up To Date" : "Update Available"}</Badge>
                </span>
              }
              description="Each node fetches the git ref and installs it only when it resolves to the expected commit."
            />
            <div className="space-y-3 px-4 py-3 text-[13px]">
              <dl className="grid gap-x-6 gap-y-2 sm:grid-cols-3">
                <div>
                  <dt className="text-fg-muted">Latest Release</dt>
                  <dd className="mono">{shortCommit(v.latest)} <span className="text-fg-muted">{v.repo}</span></dd>
                </div>
                <div>
                  <dt className="text-fg-muted">Sessions</dt>
                  <dd className="mono">{v.sessions ?? "—"}</dd>
                </div>
              </dl>
              {v.latest_error && <Callout tone="warn" title="The Latest Release Could Not Be Read">{v.latest_error}</Callout>}
              <Callout tone="info" title={v.single ? "Order: Single Node" : "Order of The Upgrade"}>
                <ol className="list-decimal pl-5">
                  {upgradeOrder(!!v.single).map((s) => (
                    <li key={s}>{s}</li>
                  ))}
                </ol>
                <p className="mt-1">Phones re-authenticate at the switchover{v.sessions !== undefined ? ` (${v.sessions} ${v.sessions === 1 ? "session is" : "sessions are"} connected now)` : ""}.</p>
              </Callout>
              <div className="grid gap-4 md:grid-cols-2">
                <Field label="Git Ref" hint="The tag or branch the nodes fetch. Empty: the commit itself.">
                  <Input className="mono" value={refVal} onChange={(e) => setRef(e.target.value)} placeholder="main" />
                </Field>
                <Field label="Expected Commit" hint="The full 40-character commit the ref must resolve to; a node refuses to install anything else.">
                  <Input className="mono" value={commitVal} onChange={(e) => setCommit(e.target.value)} placeholder="40 hex characters" />
                </Field>
              </div>
              {problem && !isCommit(commitVal) && <p className="text-fg-muted">{problem}</p>}
              <div className="flex flex-wrap gap-2">
                <Button variant="primary" disabled={!can || !!problem || busy} onClick={() => setAsk("upgrade")}>
                  <ArrowUpCircle className="size-4" aria-hidden /> {v.single ? "Upgrade Node" : "Upgrade Pair"}
                </Button>
                <Button variant="danger" disabled={!can || !rollbackOk || busy} onClick={() => setAsk("rollback")}>
                  Rollback
                </Button>
              </div>
              {!can && <p className="text-fg-muted">Upgrading needs the cluster control permission.</p>}
              <JobBlock id={id} label="Upgrade Job" />
            </div>
          </Card>
        </>
      )}
      <Confirm open={ask === "upgrade"} onOpenChange={(o) => !o && setAsk(null)} title={v?.single ? "Upgrade The Single Gateway Node?" : "Upgrade The Gateway Pair?"} confirmLabel="Upgrade" danger loading={upgrade.isPending} onConfirm={() => upgrade.mutate()}>
        <p>{v?.single ? "Wi-Fi access stops while the daemon restarts." : "The standby node goes first, then Make Active, then the other node. Phones re-authenticate at the switchover."} Target commit {shortCommit(commitVal)}.</p>
        <ErrorBox error={upgrade.error ? errorMessage(upgrade.error) : undefined} className="mt-3" />
      </Confirm>
      <Confirm open={ask === "rollback"} onOpenChange={(o) => !o && setAsk(null)} title="Roll Back The Gateway Kit?" confirmLabel="Rollback" danger loading={rollback.isPending} onConfirm={() => rollback.mutate()}>
        <p>Every node returns to its previous kit, the standby node first. Phones re-authenticate at the switchover.</p>
        <ErrorBox error={rollback.error ? errorMessage(rollback.error) : undefined} className="mt-3" />
      </Confirm>
    </div>
  );
}

// ---- Core TWAG

interface CoreTwagView {
  adopted: boolean;
  enabled: boolean;
  nodes: string[];
  wifi_dnn: boolean;
  missing: string[];
  error?: string;
}

const twagKey = ["agw-core-twag"];

export function AgwCoreTwagPage() {
  const can = useCan()(CLUSTER_CONTROL);
  const qc = useQueryClient();
  const [ask, setAsk] = useState(false);
  const [risks, setRisks] = useState(false);
  const [jobId, setJobId] = useState<number | undefined>();
  const q = useQuery({ queryKey: twagKey, queryFn: () => agwApi<CoreTwagView>("agw/core-twag"), refetchInterval: 5000, retry: false });
  const v = q.data;
  const fix = useMutation({
    mutationFn: () => agwApi<AgwJobRef>("agw/core-twag", { method: "POST", body: { acknowledge_risks: risks } }),
    onSuccess: (r) => {
      setAsk(false);
      setRisks(false);
      setJobId(r.job_id);
      void qc.invalidateQueries({ queryKey: twagKey });
    },
  });
  const problem = v ? twagProblem(v) : "";
  return (
    <div className="space-y-4">
      {q.isLoading && <Spinner className="m-6" />}
      <ErrorBox error={q.error} />
      {v && !v.adopted && (
        <Callout tone="warn" title="EasyManager Does Not Own The Packet Core Yet">
          The gateway's S2a sources are added to the core through EasyManager's own path to the packet core. <Link to="/adopt" className="text-accent hover:underline">Adopt the cluster</Link> first.
        </Callout>
      )}
      {v && (
        <Card>
          <CardHeader
            title={
              <span className="flex flex-wrap items-center gap-2">
                <Waypoints className="size-4" aria-hidden /> The Core's Trusted Wi-Fi Side
                <Badge tone={v.adopted ? "ok" : "warn"}>Core Owned: {v.adopted ? "Yes" : "No"}</Badge>
                <Badge tone={v.enabled ? "ok" : "err"}>TWAG: {v.enabled ? "Enabled" : "Disabled"}</Badge>
                <Badge tone={v.missing.length ? "err" : "ok"}>Gateway Addresses: {v.missing.length ? "Missing" : "Accepted"}</Badge>
              </span>
            }
            description="The packet core's TWAG (trusted Wi-Fi S2a) side accepts GTP-C from the gateway nodes' S2a source addresses. It must list every gateway node."
          />
          <div className="space-y-3 px-4 py-3 text-[13px]">
            <dl className="grid gap-x-6 gap-y-2 sm:grid-cols-2">
              <div>
                <dt className="text-fg-muted">Accepted S2a Sources</dt>
                <dd className="mono">{v.nodes.length ? v.nodes.join(", ") : "None"}</dd>
              </div>
              <div>
                <dt className="text-fg-muted">Missing Gateway Addresses</dt>
                <dd className="mono">{v.missing.length ? v.missing.join(", ") : "None"}</dd>
              </div>
              <div>
                <dt className="text-fg-muted">Wi-Fi DNN</dt>
                <dd><Badge tone={v.wifi_dnn ? "ok" : "warn"}>Wi-Fi DNN: {v.wifi_dnn ? "In The Plan" : "Not In The Plan"}</Badge></dd>
              </div>
            </dl>
            {v.error && <Callout tone="err" title="The Core Could Not Be Read">{v.error}</Callout>}
            {problem && !v.error && v.adopted && <p className="text-fg-muted">{problem}</p>}
            <div className="flex flex-wrap items-center gap-3">
              <Button variant="primary" disabled={!can || !v.adopted} onClick={() => setAsk(true)}>
                Add The Gateway Nodes To The Core
              </Button>
              <Link to="/c/core/ims" search={{ tab: "twag" } as never} className="text-accent hover:underline">The Core's TWAG / Hotspot 2.0 Section</Link>
              <Link to="/c/epdg/aaa-settings" className="text-accent hover:underline">The AAA Settings (STa Side)</Link>
            </div>
            {!can && <p className="text-fg-muted">This needs the cluster control permission.</p>}
            <JobBlock id={jobId} label="Core Job" />
          </div>
        </Card>
      )}
      <Confirm open={ask} onOpenChange={setAsk} title="Add The Gateway Nodes To The Core?" confirmLabel="Add And Deploy" danger loading={fix.isPending} confirmDisabled={!risks} onConfirm={() => fix.mutate()}>
        <p>EasyManager reads the core's plan, adds the gateway nodes' S2a sources to twag.nodes, switches the TWAG side on, previews the change and deploys it.</p>
        <label className="mt-3 flex items-start gap-2">
          <input type="checkbox" className="mt-0.5" checked={risks} onChange={(e) => setRisks(e.target.checked)} />
          <span>I accept the network risks the core's preview lists.</span>
        </label>
        <ErrorBox error={fix.error ? errorMessage(fix.error) : undefined} className="mt-3" />
      </Confirm>
    </div>
  );
}

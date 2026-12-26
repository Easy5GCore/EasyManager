// The ePDG High Availability page's pair actions. Two single nodes: Pair the Nodes (one EasyManager job that pairs them
// entirely through their management APIs, shown step by step). A pair: Reseed (the standby takes the files and the image
// again), Rekey (a new pair key, standby first) and Leave (this node becomes a single ePDG again).
import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { GitMerge } from "lucide-react";
import { api, errorMessage, unwrap } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { CLUSTER_CONTROL } from "@/lib/permissions";
import { epdgFetch, type EpdgNode } from "@/lib/epdg";
import { bootstrapBody, bootstrapProblem, emptyBootstrapForm, type BootstrapNodeForm } from "@/lib/epdgbootstrap";
import { Badge, Button, Callout, Card, CardHeader, Confirm, ErrorBox, Field, Input, Spinner } from "@/components/ui";
import { JobSteps, JobSummary, useJob } from "@/components/config/JobProgress";
import { JobTail } from "@/components/console/EpdgOwned";

const viewKey = ["epdg-bootstrap"];

function NodeInputs({ letter, v, set }: { letter: string; v: BootstrapNodeForm; set: (n: BootstrapNodeForm) => void }) {
  const f = (k: keyof BootstrapNodeForm, label: string, hint: string, ph: string) => (
    <Field label={`Node ${letter}: ${label}`} hint={hint}>
      <Input className="mono" value={v[k]} placeholder={ph} onChange={(e) => set({ ...v, [k]: e.target.value })} />
    </Field>
  );
  return (
    <div className="space-y-3">
      {f("loopback", "Loopback", "The node's own /32, announced into OSPF (NODE_LOOPBACK).", "")}
      {f("link_ip", "Pair Link Address", "The node's /32 on the pair link ha0; never announced (LINK_IP).", "")}
      {f("upstream_rid", "Upstream Router ID", "The OSPF router ID of the upstream router (UPSTREAM_RID).", "")}
      {f("wg_port", "WireGuard Port", "UDP port of the pair link (WG_PORT). Empty: 51820.", "51820")}
    </div>
  );
}

/** PairBootstrap pairs the two single nodes EasyManager owns. */
export function PairBootstrap() {
  const can = useCan()(CLUSTER_CONTROL);
  const qc = useQueryClient();
  const [form, setForm] = useState(emptyBootstrapForm);
  const [ask, setAsk] = useState(false);
  const [jobId, setJobId] = useState<number | undefined>();
  const q = useQuery({
    queryKey: viewKey,
    queryFn: async () => unwrap(api.GET("/cluster/pairs/epdg/bootstrap")),
    refetchInterval: 8000,
    retry: false,
  });
  const v = q.data;
  const id = jobId ?? v?.running_job;
  const job = useJob(id);
  const problem = bootstrapProblem(form);
  const start = useMutation({
    mutationFn: () => unwrap(api.POST("/cluster/pairs/epdg/bootstrap", { body: bootstrapBody(form) })),
    onSuccess: (r) => {
      setAsk(false);
      setJobId(r.job_id);
      void qc.invalidateQueries({ queryKey: viewKey });
    },
  });
  return (
    <Card>
      <CardHeader
        title={<span className="flex items-center gap-2">Pair the Nodes <Badge tone={v?.can ? "info" : "neutral"}>{v?.can ? "Ready" : "Not Available"}</Badge></span>}
        description="Pairs the two single ePDG nodes through their management APIs, in the kit's order: the HA controller, the pair key (encrypted to a one-use recipient), the pair settings, apply and confirm, init, then node A active and node B standby. Last, the core gets the pair's switchover key."
      />
      <div className="space-y-3 px-4 py-3 text-[13px]">
        {q.isLoading && <Spinner className="m-2" />}
        <ErrorBox error={q.error} />
        {v && !v.can && <p className="text-fg-muted">{v.why}</p>}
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
              <NodeInputs letter="A" v={form.a} set={(a) => setForm({ ...form, a })} />
              <NodeInputs letter="B" v={form.b} set={(b) => setForm({ ...form, b })} />
            </div>
            <label className="flex items-center gap-2">
              <input type="checkbox" checked={form.no_core} onChange={(e) => setForm({ ...form, no_core: e.target.checked })} />
              <span>Do Not Give the Core the Switchover Key (do it later)</span>
            </label>
            {problem && <p className="text-fg-muted">{problem}</p>}
            <Button variant="primary" disabled={!can || !!problem} onClick={() => setAsk(true)}>
              <GitMerge className="size-4" aria-hidden /> Pair the Nodes
            </Button>
            {!can && <p className="text-fg-muted">Pairing needs the cluster control permission.</p>}
          </>
        )}
        {id && (
          <div className="space-y-2 border-t border-line pt-3" data-job={id}>
            <div className="flex items-center gap-2">
              <span className="font-medium">Pair Job {id}</span>
              {job.data && <JobSummary job={job.data} />}
            </div>
            {job.data && <JobSteps job={job.data} />}
          </div>
        )}
      </div>
      <Confirm open={ask} onOpenChange={setAsk} title="Pair the ePDG Nodes?" confirmLabel="Pair the Nodes" danger loading={start.isPending} onConfirm={() => start.mutate()}>
        <p>The single-node stacks stop on both nodes, and the ePDG serves nothing until the pair starts (a few minutes; the standby then needs time to take the files and the image). Wi-Fi Calling tunnels drop and reconnect.</p>
        <ErrorBox error={start.error ? errorMessage(start.error) : undefined} className="mt-3" />
      </Confirm>
    </Card>
  );
}

/** nodeJob starts a job on a node and waits for it. */
async function nodeJob(node: EpdgNode, path: string, body: unknown, say: (s: string) => void): Promise<void> {
  const r = await epdgFetch<{ job_id: string }>(node, path, { method: "POST", body });
  for (;;) {
    await new Promise((ok) => setTimeout(ok, 1500));
    const j = await epdgFetch<{ state: string; error?: string }>(node, `/api/v1/jobs/${r.job_id}`);
    if (j.state === "done") return;
    if (j.state === "failed") throw new Error(j.error || "the job failed");
    say(`Node ${node.toUpperCase()}: ${path} is ${j.state}`);
  }
}

/** PairActions: Reseed, Rekey and Leave for a paired node. */
export function PairActions({ node, nodes, role, peerRoles }: { node: EpdgNode; nodes: EpdgNode[]; role: string; peerRoles: Record<string, string> }) {
  const can = useCan()(CLUSTER_CONTROL);
  const qc = useQueryClient();
  const [ask, setAsk] = useState<"reseed" | "rekey" | "leave" | null>(null);
  const [leaveJob, setLeaveJob] = useState<string | null>(null);
  const [progress, setProgress] = useState("");
  const done = () => void qc.invalidateQueries({ queryKey: ["epdg"] });
  const reseed = useMutation({
    mutationFn: () => epdgFetch(node, "/api/v1/ha/reseed", { method: "POST", body: {} }),
    onSuccess: () => {
      setAsk(null);
      done();
    },
  });
  const rekey = useMutation({
    mutationFn: async () => {
      const act = nodes.find((n) => (n === node ? role : peerRoles[n]) === "active");
      const stb = nodes.find((n) => (n === node ? role : peerRoles[n]) === "standby");
      if (!act || !stb) throw new Error("A rekey needs one active and one standby node.");
      const rec = await epdgFetch<{ recipient: string }>(stb, "/api/v1/ha/pair/recipient");
      setProgress("The active node makes the new pair key");
      const k = await epdgFetch<{ bundle: string }>(act, "/api/v1/ha/pair/keys", { method: "POST", body: { recipient: rec.recipient, rotate: true } });
      setProgress("The standby takes the new pair key");
      await epdgFetch(stb, "/api/v1/ha/pair/key", { method: "POST", body: { bundle: k.bundle, rotate: true } });
      for (const n of [stb, act]) {
        setProgress(`Node ${n.toUpperCase()} takes the new key and restarts easycore-ha`);
        await nodeJob(n, "/api/v1/ha/rekey", { restart: true }, setProgress);
      }
    },
    onSuccess: () => {
      setAsk(null);
      setProgress("");
      done();
    },
  });
  const leave = useMutation({
    mutationFn: () => epdgFetch<{ job_id: string }>(node, "/api/v1/ha/leave", { method: "POST", body: { acknowledge: true } }),
    onSuccess: (r) => {
      setAsk(null);
      setLeaveJob(r.job_id);
    },
  });
  const btn = (k: "reseed" | "rekey" | "leave", label: string, danger = false) => (
    <Button size="sm" variant={danger ? "danger" : undefined} disabled={!can} onClick={() => setAsk(k)}>
      {label}
    </Button>
  );
  return (
    <div className="space-y-3">
      <div className="flex flex-wrap gap-2">
        {btn("reseed", "Reseed")}
        {nodes.length === 2 && btn("rekey", "Rekey")}
        {btn("leave", "Leave the Pair", true)}
      </div>
      {progress && <Callout tone="info" title="Rekey Running">{progress}</Callout>}
      {leaveJob && <JobTail node={node} id={leaveJob} onDone={done} />}
      <Confirm open={ask === "reseed"} onOpenChange={(o) => !o && setAsk(null)} title="Reseed the Standby?" confirmLabel="Reseed" loading={reseed.isPending} onConfirm={() => reseed.mutate()}>
        The standby takes the files and the image from the active node again. The active node keeps serving.
        <ErrorBox error={reseed.error ? errorMessage(reseed.error) : undefined} className="mt-3" />
      </Confirm>
      <Confirm open={ask === "rekey"} onOpenChange={(o) => !o && setAsk(null)} title="Make a New Pair Key?" confirmLabel="Rekey" danger loading={rekey.isPending} onConfirm={() => rekey.mutate()}>
        A new pair key replaces the old one on both nodes: the standby first, then the active node. The controller restarts on each node in turn; the key travels encrypted. The core needs the new switchover key afterwards.
        <ErrorBox error={rekey.error ? errorMessage(rekey.error) : undefined} className="mt-3" />
      </Confirm>
      <Confirm open={ask === "leave"} onOpenChange={(o) => !o && setAsk(null)} title={`Node ${node.toUpperCase()} Leaves the Pair?`} confirmLabel="Leave the Pair" danger loading={leave.isPending} onConfirm={() => leave.mutate()}>
        This node stops serving and becomes a single ePDG again. It is refused while the peer is still heard: make the other node leave first.
        <ErrorBox error={leave.error ? errorMessage(leave.error) : undefined} className="mt-3" />
      </Confirm>
    </div>
  );
}

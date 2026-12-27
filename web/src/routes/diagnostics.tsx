import { useMemo, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Download, PackageSearch, Stethoscope, Trash2 } from "lucide-react";
import { toast } from "sonner";
import { api, errorMessage, unwrap, type Schemas } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { useCluster } from "@/components/cluster/useCluster";
import { Page } from "@/components/layout/AppShell";
import { JobSteps, JobSummary, useJob } from "@/components/config/JobProgress";
import { NodeDiagnostics } from "@/components/system/DiagnosticsTab";
import { Badge, Button, Callout, Card, CardHeader, Confirm, Empty, ErrorBox, Field, Input, PageHeader, Select, Spinner, Switch, Table, Td, Th } from "@/components/ui";
import { fmtBytes } from "@/lib/backups";
import { diagTargets, partTone } from "@/lib/diagtargets";
import { nodeRows, type FleetViewLike } from "@/lib/fleet";
import { fmtTime } from "@/lib/utils";

type ClusterBundle = Schemas["BundleManifest"];

const BUNDLES = ["diag", "cluster-bundles"] as const;

/** The cluster support bundle: one job collects every node's bundle into one archive. */
function ClusterBundleCard({ canRun }: { canRun: boolean }) {
  const qc = useQueryClient();
  const [note, setNote] = useState("");
  const [noJournal, setNoJournal] = useState(false);
  const [jobId, setJobId] = useState<number | undefined>();
  const job = useJob(jobId);
  const list = useQuery({
    queryKey: BUNDLES,
    queryFn: () => unwrap(api.GET("/diag/cluster-bundles")),
    refetchInterval: (q) => (jobId && !job.data?.finished_at ? 3000 : q.state.data ? 15000 : 5000),
  });
  const start = useMutation({
    mutationFn: () => unwrap(api.POST("/diag/cluster-bundle", { body: { note: note || undefined, no_journal: noJournal || undefined } })),
    onSuccess: (r) => {
      setJobId(r.job_id);
      toast.success("Collecting a bundle from every node");
    },
    onError: (e) => toast.error(errorMessage(e)),
  });
  const del = useMutation({
    mutationFn: (id: string) => unwrap(api.DELETE("/diag/cluster-bundles/{id}", { params: { path: { id } } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: BUNDLES }),
    onError: (e) => toast.error(errorMessage(e)),
  });
  const [ask, setAsk] = useState<string | undefined>();
  const running = !!jobId && !!job.data && !job.data.finished_at;
  return (
    <Card>
      <CardHeader
        title="Cluster Support Bundle"
        description="Has every node (EasyManager, both nodes of the core, EasyIMS, EasyDNS and the ePDG) build its own support bundle and packs them into one archive with a manifest. A node that is not owned or fails is left out, and the manifest says why. Configuration is included with secrets masked."
      />
      <div className="grid gap-3 sm:grid-cols-[1fr_auto_auto] sm:items-end">
        <Field label="Note" hint="A ticket number or a reason, kept in every bundle">
          <Input value={note} onChange={(e) => setNote(e.target.value)} maxLength={200} disabled={!canRun} />
        </Field>
        <label className="flex items-center gap-2 pb-2 text-[13px]">
          <Switch checked={noJournal} onCheckedChange={setNoJournal} label="Leave the journals out" />
          Leave the journals out
        </label>
        <Button onClick={() => start.mutate()} disabled={!canRun || running || start.isPending}>
          <PackageSearch className="size-4" /> Collect from every node
        </Button>
      </div>
      {job.data && (
        <div className="mt-3 space-y-2">
          <JobSummary job={job.data} />
          <JobSteps job={job.data} />
        </div>
      )}
      <ErrorBox error={list.error} />
      <div className="mt-4">
        {list.isLoading ? (
          <Spinner />
        ) : (list.data ?? []).length === 0 ? (
          <Empty title="No cluster support bundle yet" />
        ) : (
          <Table>
            <thead>
              <tr>
                <Th>Created</Th>
                <Th>Status</Th>
                <Th>Nodes</Th>
                <Th>Size</Th>
                <Th />
              </tr>
            </thead>
            <tbody>
              {(list.data as ClusterBundle[]).map((b) => (
                <tr key={b.id}>
                  <Td>{fmtTime(b.created)}</Td>
                  <Td>
                    <Badge tone={b.status === "complete" ? "ok" : "warn"}>{b.status === "complete" ? "Complete" : "Partial"}</Badge>
                  </Td>
                  <Td>
                    <div className="flex flex-wrap gap-1">
                      {b.parts.map((p) => (
                        <Badge key={p.node} tone={partTone(p.status)} title={p.reason || p.file}>
                          {p.title}
                        </Badge>
                      ))}
                    </div>
                  </Td>
                  <Td>{fmtBytes(b.bytes)}</Td>
                  <Td className="whitespace-nowrap text-right">
                    <a className="inline-flex items-center gap-1 text-accent" href={`/api/v1/diag/cluster-bundles/${b.id}`} download>
                      <Download className="size-4" /> Download
                    </a>
                    {canRun && (
                      <Button variant="ghost" aria-label="Delete the bundle" onClick={() => setAsk(b.id)}>
                        <Trash2 className="size-4" />
                      </Button>
                    )}
                  </Td>
                </tr>
              ))}
            </tbody>
          </Table>
        )}
      </div>
      <Confirm
        open={!!ask}
        onOpenChange={(o) => !o && setAsk(undefined)}
        title="Delete this cluster support bundle?"
        confirmLabel="Delete"
        danger
        loading={del.isPending}
        onConfirm={() => ask && del.mutate(ask, { onSettled: () => setAsk(undefined) })}
      >
        It is removed from this node; the nodes' own copies were deleted after the download.
      </Confirm>
    </Card>
  );
}

/** The Diagnostics page: pick a node of the cluster and run any tool on it, or collect the cluster support bundle. */
export function DiagnosticsPage() {
  const can = useCan()("diag.run");
  const cluster = useCluster();
  const targets = useMemo(() => diagTargets(nodeRows(cluster.data as FleetViewLike | undefined)), [cluster.data]);
  const [key, setKey] = useState("manager");
  const target = targets.find((t) => t.key === key) ?? targets[0];
  return (
    <Page>
      <PageHeader
        icon={<Stethoscope className="size-4.5" />}
        title="Diagnostics"
        description="Ping, traceroute, DNS lookups, port checks, interface and socket dumps, journal reads, packet captures and the support bundle, on any node of the cluster, by API. Each tool runs as a root job on the chosen node; a standby node is reached through its standby scope."
      />
      {!can && <Callout tone="warn" title="Read Only">You need the diag.run permission to run a tool.</Callout>}
      <div className="space-y-4">
        <ClusterBundleCard canRun={can} />
        <Card>
          <CardHeader title="Node" description="The node the tools below run on." />
          <div className="max-w-sm">
            <Field label="Node">
              <Select value={target.key} onChange={(e) => setKey(e.target.value)}>
                {targets.map((t) => (
                  <option key={t.key} value={t.key}>
                    {t.label}
                  </option>
                ))}
              </Select>
            </Field>
          </div>
        </Card>
        <NodeDiagnostics key={target.key} prefix={target.prefix} scope={target.key} />
      </div>
    </Page>
  );
}

// The ePDG pair upgrade: both nodes' kit commits, the latest commit on the kit's main branch, and one button that
// runs the whole pair in the kit's documented order as one EasyManager job, shown step by step live (the job's
// websocket topic). The switchover drops the Wi-Fi Calling tunnels, so the confirm shows the live client count.
import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowUpCircle } from "lucide-react";
import { api, errorMessage, unwrap } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { CLUSTER_CONTROL } from "@/lib/permissions";
import { kitCommitShort } from "@/lib/epdg";
import { normPairUpgrade, type PairUpgradeView } from "@/lib/epdgnorm";
import { KIT_REPO_URL, dualUpgradeWarning, singleWarning, switchoverWarning, upgradeOffer, upgradeOutcome } from "@/lib/epdgupgrade";
import { Badge, Button, Callout, Card, CardHeader, Confirm, ErrorBox, Select, Spinner, Table, Td, Th } from "@/components/ui";
import { Link } from "@tanstack/react-router";
import { JobSteps, JobSummary, useJob } from "@/components/config/JobProgress";

const viewKey = ["epdg-upgrade"];

export function PairUpgrade() {
  const can = useCan()(CLUSTER_CONTROL);
  const qc = useQueryClient();
  const [jobId, setJobId] = useState<number | undefined>();
  const [ask, setAsk] = useState(false);
  const [understood, setUnderstood] = useState(false);
  const q = useQuery({
    queryKey: viewKey,
    queryFn: async (): Promise<PairUpgradeView> => normPairUpgrade(await unwrap(api.GET("/epdg/upgrade"))),
    refetchInterval: 5000,
    retry: false,
  });
  // An offline release bundle (the Upgrades page's release store) can be chosen instead of the latest commit on main.
  const bundles = useQuery({ queryKey: ["releases", "epdg"], queryFn: () => unwrap(api.GET("/releases", { params: { query: { product: "epdg" } } })), refetchInterval: 15000, retry: false });
  const [bundle, setBundle] = useState("");
  const chosen = bundles.data?.releases.find((r) => r.id === bundle);
  const raw = q.data;
  const v = raw && chosen ? { ...raw, latest: chosen.manifest.commit ?? "", latest_error: "" } : raw;
  const id = jobId ?? v?.running_job;
  const job = useJob(id);
  const offer = upgradeOffer(v, can);
  const start = useMutation({
    mutationFn: () =>
      unwrap(api.POST("/epdg/upgrade", { body: chosen ? { release: chosen.id, confirm: true } : { ref: v!.latest, expected_commit: v!.latest, confirm: true } })),
    onSuccess: (r) => {
      setAsk(false);
      setUnderstood(false);
      setJobId(r.job_id);
      void qc.invalidateQueries({ queryKey: viewKey });
    },
  });
  const out = job.data ? upgradeOutcome(job.data.status, job.data.error, v?.single) : null;
  return (
    <Card>
      <CardHeader
        title={
          <span className="flex flex-wrap items-center gap-2">
            {v?.single ? "Single-Node Upgrade" : "Pair Upgrade"}
            {v && <Badge tone={v.up_to_date ? "ok" : offer.can ? "info" : "neutral"}>{v.up_to_date ? "Up To Date" : offer.can ? "Update Available" : "Not Available"}</Badge>}
          </span>
        }
        description={v?.dual_active ? "Dual-Active: upgrades the node without the control role first, then the other: each node drains its buckets to its peer, upgrades, and takes them back. Kits with and without buckets never mix. The first failed step stops it." : v?.single ? "Upgrades the node in place: it builds the image and restarts, then the checks run and the job waits for the clients to reconnect. The first failed step stops it." : "Upgrades both nodes in the kit's order: the active node first (it builds the image, nothing restarts), then Make Active on the standby, then the other node. The first failed step stops it."}
        actions={
          <Button variant="primary" disabled={!offer.can} onClick={() => setAsk(true)}>
            <ArrowUpCircle className="size-4" aria-hidden /> {v?.single ? "Upgrade Node" : "Upgrade Pair"}
          </Button>
        }
      />
      <div className="space-y-3 px-4 py-3 text-[13px]">
        {q.isLoading && <Spinner className="m-2" />}
        <ErrorBox error={q.error} />
        {v && (
          <>
            <Table>
              <thead>
                <tr>
                  <Th>Node</Th>
                  <Th>Role</Th>
                  <Th>Kit Commit</Th>
                  <Th>State</Th>
                </tr>
              </thead>
              <tbody>
                {v.nodes.map((n) => (
                  <tr key={n.node} data-node={n.node}>
                    <Td>Node {n.node.toUpperCase()}</Td>
                    <Td>{n.role || "—"}</Td>
                    <Td className="mono">{kitCommitShort(n.commit)}{n.dirty ? " (modified)" : ""}</Td>
                    <Td>{n.error ? <Badge tone="err">Cannot Be Read</Badge> : <Badge tone={n.commit === v.latest ? "ok" : "warn"}>{n.commit === v.latest ? "Latest" : "Behind"}</Badge>}</Td>
                  </tr>
                ))}
              </tbody>
            </Table>
            <dl className="grid gap-x-6 gap-y-2 sm:grid-cols-2">
              <div>
                <dt className="text-fg-muted">Upgrade From</dt>
                <dd>
                  <Select value={bundle} onChange={(e) => setBundle(e.target.value)} aria-label="Upgrade source">
                    <option value="">Latest On Main (GitHub)</option>
                    {(bundles.data?.releases ?? []).map((r) => (
                      <option key={r.id} value={r.id}>Release Bundle {r.version}</option>
                    ))}
                  </Select>
                  <span className="mt-1 block text-xs text-fg-muted">
                    A release bundle needs no internet on the nodes. Upload one on <Link to="/upgrades" className="text-accent hover:underline">Upgrades</Link>.
                  </span>
                </dd>
              </div>
              <div>
                <dt className="text-fg-muted">{chosen ? "Bundle Commit" : "Latest On Main"}</dt>
                <dd className="mono">
                  {v.latest ? (
                    <a className="text-accent hover:underline" href={`${KIT_REPO_URL}/commit/${v.latest}`} target="_blank" rel="noreferrer">{kitCommitShort(v.latest)}</a>
                  ) : (
                    "—"
                  )}{" "}
                  <span className="text-fg-muted">{v.repo}</span>
                </dd>
              </div>
              <div>
                <dt className="text-fg-muted">Connected Clients</dt>
                <dd className="mono">{v.clients_known ? v.clients : "—"}</dd>
              </div>
            </dl>
            {v.single && <Callout tone="warn" title="Single Node">Wi-Fi Calling is down during the upgrade{v.clients_known ? `: ${v.clients} ${v.clients === 1 ? "client is" : "clients are"} connected now` : ""}.</Callout>}
            {v.latest_error && <Callout tone="warn" title="The Latest Commit Could Not Be Read">{v.latest_error}</Callout>}
            {!offer.can && !v.up_to_date && <p className="text-fg-muted">{offer.why}</p>}
          </>
        )}
        {id && (
          <div className="space-y-2 border-t border-line pt-3" data-job={id}>
            <div className="flex items-center gap-2">
              <span className="font-medium">Upgrade Job {id}</span>
              {job.data && <JobSummary job={job.data} />}
            </div>
            {job.data && <JobSteps job={job.data} />}
            {out && out.tone !== "info" && <Callout tone={out.tone === "ok" ? "ok" : "err"} title={out.tone === "ok" ? "Done" : "Stopped"}>{out.text}</Callout>}
          </div>
        )}
      </div>
      <Confirm
        open={ask}
        onOpenChange={(o) => {
          setAsk(o);
          if (!o) setUnderstood(false);
        }}
        title={v?.single ? "Upgrade The Single ePDG Node?" : "Upgrade The ePDG Pair?"}
        confirmLabel={v?.single ? "Upgrade Node" : "Upgrade Pair"}
        danger
        loading={start.isPending}
        confirmDisabled={!understood}
        onConfirm={() => start.mutate()}
      >
        {v?.single ? (
          <p>The node moves to {kitCommitShort(v?.latest)} in place. {singleWarning(v?.clients ?? 0, !!v?.clients_known)}</p>
        ) : v?.dual_active ? (
          <p>Both nodes move to {kitCommitShort(v?.latest)}, one after the other. {dualUpgradeWarning(v?.clients ?? 0, !!v?.clients_known)}</p>
        ) : (
          <p>Both nodes move to {kitCommitShort(v?.latest)}, the active node first. The switchover in the middle drops the Wi-Fi Calling tunnels. {switchoverWarning(v?.clients ?? 0, !!v?.clients_known)}</p>
        )}
        <label className="mt-3 flex items-start gap-2">
          <input type="checkbox" className="mt-0.5" checked={understood} onChange={(e) => setUnderstood(e.target.checked)} />
          <span>{v?.single ? "I understand Wi-Fi Calling is down during the upgrade" : "I understand the tunnels drop"}{v?.clients_known ? ` (${v.clients} connected now)` : ""} and {v?.single ? "the phones reconnect afterwards" : "reconnect"}.</span>
        </label>
        <ErrorBox error={start.error ? errorMessage(start.error) : undefined} className="mt-3" />
      </Confirm>
    </Card>
  );
}

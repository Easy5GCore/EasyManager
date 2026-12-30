// The MMTel Server page of the IMS console: each IMS node's installed, running, previous and pinned build of the
// MMTel (XCAP) daemon, a picker of the tags of the EasyCore-MMTel repository (the ones this EasyIMS release cannot
// run are shown disabled), Upgrade and Rollback, and the running job's steps. Only this component changes: the
// standby node first, then the active node, no switchover.
import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowUpCircle, Undo2 } from "lucide-react";
import { api, errorMessage, unwrap } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { CLUSTER_CONTROL } from "@/lib/permissions";
import { MMTEL_REPO_URL, buildText, jobOutcome, rollbackOffer, roleText, roleTone, serviceTone, shortCommit, tagOptions, upgradeOffer, type MMTelRead } from "@/lib/mmtel";
import { Badge, Button, Callout, Card, CardHeader, Confirm, ErrorBox, Select, Spinner, Table, Td, Th } from "@/components/ui";
import { JobSteps, JobSummary, useJob } from "@/components/config/JobProgress";

const viewKey = ["ims-mmtel"];

export function MMTelServer() {
  const can = useCan()(CLUSTER_CONTROL);
  const qc = useQueryClient();
  const [jobId, setJobId] = useState<number | undefined>();
  const [jobKind, setJobKind] = useState<"upgrade" | "rollback">("upgrade");
  const [ask, setAsk] = useState<"" | "upgrade" | "rollback">("");
  const [tag, setTag] = useState("");
  // The view is read every 5 s; the tag list behind it is cached for a minute by EasyManager.
  const q = useQuery({
    queryKey: viewKey,
    queryFn: async (): Promise<MMTelRead> => (await unwrap(api.GET("/ims/mmtel"))) as unknown as MMTelRead,
    refetchInterval: 5000,
    retry: false,
  });
  const v = q.data;
  const options = tagOptions(v);
  const chosen = options.find((o) => o.tag === tag);
  const id = jobId ?? v?.running_job;
  const job = useJob(id);
  const up = upgradeOffer(v, tag, can);
  const back = rollbackOffer(v, can);
  const done = () => {
    setAsk("");
    void qc.invalidateQueries({ queryKey: viewKey });
  };
  const upgrade = useMutation({
    mutationFn: () => unwrap(api.POST("/ims/mmtel/upgrade", { body: { ref: chosen!.tag, expected_commit: chosen!.commit, confirm: true } })),
    onSuccess: (r) => {
      setJobKind("upgrade");
      setJobId(r.job_id);
      done();
    },
  });
  const rollback = useMutation({
    mutationFn: () => unwrap(api.POST("/ims/mmtel/rollback", { body: { confirm: true } })),
    onSuccess: (r) => {
      setJobKind("rollback");
      setJobId(r.job_id);
      done();
    },
  });
  const out = job.data ? jobOutcome(job.data.status, job.data.error, jobKind === "rollback") : null;
  return (
    <div className="space-y-4 p-6">
      <Card>
        <CardHeader
          title="MMTel Server"
          description="The XCAP and supplementary-services daemon of each IMS node, built on the node from a tag of the EasyCore-MMTel repository. Only this component is changed: the standby node first, then the active node, in place, with no switchover. A restart takes about a second and does not touch calls in progress."
          actions={
            <div className="flex gap-2">
              <Button variant="primary" disabled={!up.can} onClick={() => setAsk("upgrade")}>
                <ArrowUpCircle className="size-4" aria-hidden /> Upgrade
              </Button>
              <Button disabled={!back.can} onClick={() => setAsk("rollback")}>
                <Undo2 className="size-4" aria-hidden /> Rollback
              </Button>
            </div>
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
                    <Th>Installed</Th>
                    <Th>Running</Th>
                    <Th>Previous</Th>
                    <Th>Pinned</Th>
                    <Th>Service</Th>
                  </tr>
                </thead>
                <tbody>
                  {v.nodes.map((n) => (
                    <tr key={n.node} data-node={n.node}>
                      <Td>Node {n.node.toUpperCase()}</Td>
                      <Td>{n.error ? <Badge tone="err">Cannot Be Read</Badge> : <Badge tone={roleTone(n.role)}>{roleText(n.role)}</Badge>}</Td>
                      <Td className="mono">{buildText(n.installed)}</Td>
                      <Td className="mono">{n.running ? `${n.running.version} (${shortCommit(n.running.commit)})` : "—"}</Td>
                      <Td className="mono">{buildText(n.previous)}</Td>
                      <Td className="mono">{n.pinned ? `${n.pinned.tag} (${shortCommit(n.pinned.commit)})` : "—"}</Td>
                      <Td>{n.service ? <Badge tone={serviceTone(n.service)}>{n.service}</Badge> : "—"}</Td>
                    </tr>
                  ))}
                </tbody>
              </Table>
              <dl className="grid gap-x-6 gap-y-2 sm:grid-cols-2">
                <div>
                  <dt className="text-fg-muted">Tag</dt>
                  <dd>
                    <Select value={tag} onChange={(e) => setTag(e.target.value)} aria-label="MMTel Server tag">
                      <option value="">Choose A Tag</option>
                      {options.map((o) => (
                        <option key={o.tag} value={o.tag} disabled={o.disabled}>{o.label}</option>
                      ))}
                    </Select>
                  </dd>
                </div>
                <div>
                  <dt className="text-fg-muted">Repository</dt>
                  <dd className="mono">
                    <a className="text-accent hover:underline" href={MMTEL_REPO_URL} target="_blank" rel="noreferrer">{v.tags?.repo ?? "github.com/Easy5GCore/EasyCore-MMTel"}</a>
                  </dd>
                </div>
              </dl>
              {v.tags_error && <Callout tone="warn" title="The Tags Could Not Be Listed">{v.tags_error}</Callout>}
              {!up.can && tag && <p className="text-fg-muted">{up.why}</p>}
              {!back.can && !!can && <p className="text-fg-muted">Rollback: {back.why}</p>}
            </>
          )}
          {id && (
            <div className="space-y-2 border-t border-line pt-3" data-job={id}>
              <div className="flex items-center gap-2">
                <span className="font-medium">MMTel Server Job {id}</span>
                {job.data && <JobSummary job={job.data} />}
              </div>
              {job.data && <JobSteps job={job.data} />}
              {out && out.tone !== "info" && <Callout tone={out.tone === "ok" ? "ok" : "err"} title={out.tone === "ok" ? "Done" : "Stopped"}>{out.text}</Callout>}
            </div>
          )}
        </div>
      </Card>
      <Confirm
        open={ask === "upgrade"}
        onOpenChange={(o) => setAsk(o ? "upgrade" : "")}
        title="Upgrade The MMTel Server?"
        confirmLabel="Upgrade"
        danger
        loading={upgrade.isPending}
        onConfirm={() => upgrade.mutate()}
      >
        <p>
          {v?.single ? "The node" : "The standby node, then the active node,"} builds {chosen?.tag} ({shortCommit(chosen?.commit)}) and restarts its MMTel daemon. Calls in progress are not touched; the XCAP service is unavailable for about a second per node.
        </p>
        <ErrorBox error={upgrade.error ? errorMessage(upgrade.error) : undefined} className="mt-3" />
      </Confirm>
      <Confirm
        open={ask === "rollback"}
        onOpenChange={(o) => setAsk(o ? "rollback" : "")}
        title="Roll Back The MMTel Server?"
        confirmLabel="Roll Back"
        danger
        loading={rollback.isPending}
        onConfirm={() => rollback.mutate()}
      >
        <p>{v?.single ? "The node goes" : "The standby node, then the active node, go"} back to the build {v?.single ? "it" : "each"} had before the last upgrade, and the MMTel daemon restarts.</p>
        <ErrorBox error={rollback.error ? errorMessage(rollback.error) : undefined} className="mt-3" />
      </Confirm>
    </div>
  );
}

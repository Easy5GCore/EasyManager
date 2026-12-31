// The ePDG's owned pages (EasyManager holds the node's owner token): status,
// settings with Review and Apply, services, logs, backups and restore, HA,
// certificates and upgrade. Each calls the node's own management API
// (easycore-epdg-api) through /api/v1/epdg/{node}/..., and writes run there
// as audited jobs that these pages follow.
import { useEffect, useState } from "react";
import { useKit } from "@/components/console/KitContext";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { errorMessage } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { CLUSTER_CONTROL } from "@/lib/permissions";
import { PairUpgrade } from "@/components/console/EpdgUpgrade";
import { PairActions, PairBootstrap } from "@/components/console/EpdgHA";
import type { CertsView, HAView, JobView, NodeStatus, ServicesView, SettingsView, VersionView } from "@/lib/epdgnorm";
import { kitDownload, kitFetch, groupFields, GROUP_TITLES, changedValues, kitCommitShort, looksLikeCommit, secondsLeft, touchesNetwork, type EpdgNode } from "@/lib/epdg";
import { Badge, Button, Callout, Card, CardHeader, Confirm, ErrorBox, Field, Input, PageActionBar, Select, Spinner, Switch, Table, Td, Th } from "@/components/ui";

/** NodePicker chooses among the ePDG nodes EasyManager holds. */
export function NodePicker({ nodes, value, onChange }: { nodes: EpdgNode[]; value: EpdgNode; onChange: (n: EpdgNode) => void }) {
  if (nodes.length < 2) return null;
  return (
    <div className="mb-3 flex items-center gap-2 text-[13px]">
      <span className="text-fg-muted">Node:</span>
      <Select value={value} onChange={(e) => onChange(e.target.value as EpdgNode)} className="w-32" aria-label="ePDG node">
        {nodes.map((n) => (
          <option key={n} value={n}>
            Node {n.toUpperCase()}
          </option>
        ))}
      </Select>
    </div>
  );
}

/** JobTail follows a job on the node until it ends and shows its log tail. */
export function JobTail({ node, id, onDone }: { node: EpdgNode; id: string; onDone?: (j: JobView) => void }) {
  const kit = useKit();
  const q = useQuery({
    queryKey: [kit + "-job", node, id],
    queryFn: () => kitFetch<JobView>(kit, node, `/api/v1/jobs/${id}`),
    refetchInterval: (s) => (s.state.data && (s.state.data.state === "done" || s.state.data.state === "failed") ? false : 1500),
    retry: true,
  });
  const j = q.data;
  useEffect(() => {
    if (j && (j.state === "done" || j.state === "failed")) onDone?.(j);
  }, [j?.state]); // eslint-disable-line react-hooks/exhaustive-deps
  if (!j) return <Spinner className="m-2" />;
  return (
    <div className="space-y-2" data-job={id}>
      <div className="flex items-center gap-2 text-[13px]">
        <span className="font-medium">{j.title}</span>
        <Badge tone={j.state === "done" ? "ok" : j.state === "failed" ? "err" : "info"}>{j.state === "done" ? "Done" : j.state === "failed" ? "Failed" : j.state === "running" ? "Running" : "Queued"}</Badge>
      </div>
      {j.error && <ErrorBox error={j.error} />}
      <pre className="mono max-h-72 overflow-auto rounded-md border border-line bg-surface-2 p-3 text-[12px] whitespace-pre-wrap">{j.log.join("\n") || "No output yet."}</pre>
    </div>
  );
}

/** Section is a card with a title. */
function Section({ title, description, actions, children }: { title: React.ReactNode; description?: React.ReactNode; actions?: React.ReactNode; children: React.ReactNode }) {
  return (
    <Card>
      <CardHeader title={title} description={description} actions={actions} />
      <div className="px-4 py-3 text-[13px]">{children}</div>
    </Card>
  );
}

function useNodeQuery<T>(node: EpdgNode, path: string, refetchMs?: number) {
  const kit = useKit();
  return useQuery({ queryKey: [kit, node, path], queryFn: () => kitFetch<T>(kit, node, path), refetchInterval: refetchMs, retry: false });
}

// ---------------------------------------------------------------- overview

export function OwnedOverview({ node }: { node: EpdgNode }) {
  const q = useNodeQuery<NodeStatus>(node, "/api/v1/status", 5000);
  if (q.isLoading) return <Spinner className="m-4" />;
  if (q.error) return <ErrorBox error={q.error} />;
  const s = q.data!;
  return (
    <Section
      title={
        <span className="flex flex-wrap items-center gap-2">
          Node {node.toUpperCase()}: {s.node.name || "ePDG"}
          <Badge tone={s.role === "active" ? "ok" : s.role === "standby" ? "info" : "neutral"}>Role: {s.role}</Badge>
          {s.pending && <Badge tone="warn">Network Change Waits For Confirm</Badge>}
        </span>
      }
      description="Read from the node's management API with the owner token."
    >
      <dl className="grid gap-x-6 gap-y-2 sm:grid-cols-2">
        {[
          ["Management", s.node.management],
          ["Kit", `${kitCommitShort(s.kit.commit)}${s.kit.dirty ? " (modified)" : ""} ${s.kit.describe || ""}`],
          ["API Version", s.api],
          ["Owner", `${s.owner.manager_name} ${s.owner.manager_url}`],
        ].map(([k, v]) => (
          <div key={k}>
            <dt className="text-fg-muted">{k}</dt>
            <dd className="mono break-words">{v || "—"}</dd>
          </div>
        ))}
      </dl>
      <p className="label-caps pt-3 pb-1">Units</p>
      <ul className="flex flex-wrap gap-2">
        {s.units.map((u) => (
          <li key={u.name} className="rounded-md border border-line bg-surface-2 px-2 py-1">
            <span className="mono">{u.name}</span> <Badge tone={u.active === "active" ? "ok" : u.active === "failed" ? "err" : "neutral"}>{u.sub || u.active}</Badge>
          </li>
        ))}
      </ul>
      {s.stack_error && <p className="pt-3 text-fg-muted">{s.stack_error}</p>}
    </Section>
  );
}

// ---------------------------------------------------------------- settings

export function SettingsTab({ node }: { node: EpdgNode }) {
  const kit = useKit();
  const qc = useQueryClient();
  const can = useCan()(CLUSTER_CONTROL);
  const q = useNodeQuery<SettingsView>(node, "/api/v1/settings", 5000);
  const [edit, setEdit] = useState<Record<string, string>>({});
  const [accept, setAccept] = useState(false);
  const [job, setJob] = useState<string | null>(null);
  const [review, setReview] = useState(false);
  const v = q.data;
  useEffect(() => setEdit({}), [node, v?.hash]);
  const refresh = () => void qc.invalidateQueries({ queryKey: [kit, node] });
  const changed = v ? changedValues(v.values, { ...v.values, ...edit }) : {};
  const nChanged = Object.keys(changed).length;
  const save = useMutation({
    mutationFn: () => kitFetch<{ changed: string[] }>(kit, node, "/api/v1/settings", { method: "PUT", body: { values: changed, hash: v!.hash, accept_hand_edits: accept } }),
    onSuccess: (r) => {
      toast.success(r.changed.length ? `Saved ${r.changed.length} setting(s): review and apply them` : "Nothing changed");
      setEdit({});
      refresh();
    },
  });
  const apply = useMutation({
    mutationFn: (dry: boolean) => kitFetch<{ job_id: string }>(kit, node, "/api/v1/settings/apply", { method: "POST", body: { dry_run: dry } }),
    onSuccess: (r) => {
      setJob(r.job_id);
      setReview(false);
    },
  });
  const confirm = useMutation({
    mutationFn: (what: "confirm" | "revert") => kitFetch(kit, node, `/api/v1/settings/${what}`, { method: "POST", body: {} }),
    onSuccess: (_r, what) => {
      toast.success(what === "confirm" ? "Network change confirmed" : "Reverting to the previous settings");
      refresh();
    },
  });
  if (q.isLoading) return <Spinner className="m-4" />;
  if (q.error) return <ErrorBox error={q.error} />;
  if (!v) return null;
  const left = secondsLeft(v.pending_confirm);
  return (
    <div className="space-y-4">
      {v.pending_confirm && (
        <Callout tone="warn" title={`A Network Change Needs Your Confirmation (${left} s)`}>
          The host network changed. If you can still reach this page, confirm it; otherwise the node puts the previous settings back by itself.
          <div className="mt-2 flex gap-2">
            <Button size="sm" variant="primary" loading={confirm.isPending} onClick={() => confirm.mutate("confirm")}>
              Confirm
            </Button>
            <Button size="sm" onClick={() => confirm.mutate("revert")}>
              Revert Now
            </Button>
          </div>
        </Callout>
      )}
      {v.hand_edited.length > 0 && (
        <Callout tone="warn" title="Edited By Hand On The Node">
          {v.hand_edited.join(", ")} differ from what EasyManager last wrote. A hand edit is never changed silently: change it here and accept the overwrite, or leave it.
          <label className="mt-2 flex items-center gap-2">
            <Switch checked={accept} onCheckedChange={setAccept} /> Accept overwriting hand edits
          </label>
        </Callout>
      )}
      {v.kept_new_files.length > 0 && (
        <Callout tone="info" title="Files The Kit Kept">
          The kit kept hand-edited files and wrote the new version next to them: <span className="mono">{v.kept_new_files.join(", ")}</span>
        </Callout>
      )}
      {v.validation.length > 0 && <Callout tone="warn" title="The Site File Does Not Validate">{v.validation.join("; ")}</Callout>}
      {groupFields(v.fields).map((g) => (
        <Section key={g.group} title={GROUP_TITLES[g.group] ?? g.group}>
          <div className="grid gap-3 md:grid-cols-2">
            {g.fields.map((f) => {
              const val = edit[f.key] ?? v.values[f.key] ?? "";
              return (
                <Field key={f.key} label={`${f.label}${f.required ? " *" : ""}`} hint={`${f.key}${f.per_node ? " (per node)" : ""}${f.network ? " (network)" : ""}. ${f.help}`}>
                  {f.kind === "enum" ? (
                    <Select value={val} disabled={!can} onChange={(e) => setEdit({ ...edit, [f.key]: e.target.value })}>
                      <option value="">{f.default ? `Default (${f.default})` : "Not set"}</option>
                      {f.enum?.map((o) => (
                        <option key={o}>{o}</option>
                      ))}
                    </Select>
                  ) : (
                    <Input value={val} disabled={!can} placeholder={f.default} onChange={(e) => setEdit({ ...edit, [f.key]: e.target.value })} className="mono" />
                  )}
                </Field>
              );
            })}
          </div>
        </Section>
      ))}
      <ErrorBox error={save.error ? errorMessage(save.error) : apply.error ? errorMessage(apply.error) : undefined} />
      {job && (
        <Section title="Apply">
          <JobTail node={node} id={job} onDone={refresh} />
        </Section>
      )}
      <PageActionBar>
        <Button variant="primary" disabled={!can || nChanged === 0} loading={save.isPending} onClick={() => save.mutate()}>
          Save {nChanged > 0 ? `(${nChanged})` : ""}
        </Button>
        <Button disabled={!can} onClick={() => apply.mutate(true)} loading={apply.isPending && apply.variables === true}>
          Show What Apply Would Change
        </Button>
        <Button variant="primary" disabled={!can || nChanged > 0} onClick={() => setReview(true)}>
          Review and Apply
        </Button>
      </PageActionBar>
      <Confirm open={review} onOpenChange={setReview} title="Apply The Site Settings?" confirmLabel="Apply" loading={apply.isPending} onConfirm={() => apply.mutate(false)}>
        The node runs the kit's network.sh, install.sh and pair.sh render with these settings{touchesNetwork(v.fields, { ...v.values }) ? "" : ""}. A change to the host network waits for your confirmation for 120 seconds and is reverted if you do not give it.
        Files you edited by hand are kept; the new version is written next to them.
      </Confirm>
    </div>
  );
}

// ---------------------------------------------------------------- services and logs

export function ServicesTab({ node }: { node: EpdgNode }) {
  const kit = useKit();
  const can = useCan()(CLUSTER_CONTROL);
  const qc = useQueryClient();
  const q = useNodeQuery<ServicesView>(node, "/api/v1/services", 8000);
  const [ask, setAsk] = useState<string | null>(null);
  const [job, setJob] = useState<string | null>(null);
  const [act, setAct] = useState<{ name: string; action: string } | null>(null);
  const unitAction = useMutation({
    mutationFn: (a: { name: string; action: string }) => kitFetch<{ job_id: string }>(kit, node, `/api/v1/services/${encodeURIComponent(a.name)}/${a.action}`, { method: "POST", body: {} }),
    onSuccess: (r) => {
      setAct(null);
      setJob(r.job_id);
    },
  });
  const restart = useMutation({
    mutationFn: (name: string) => kitFetch<{ job_id: string }>(kit, node, `/api/v1/services/${encodeURIComponent(name)}/restart`, { method: "POST", body: {} }),
    onSuccess: (r) => {
      setAsk(null);
      setJob(r.job_id);
    },
  });
  if (q.isLoading) return <Spinner className="m-4" />;
  if (q.error) return <ErrorBox error={q.error} />;
  const d = q.data!;
  return (
    <div className="space-y-4">
      <Section title="Units">
        <Table>
          <thead>
            <tr>
              <Th>Unit</Th>
              <Th>State</Th>
              <Th>Enabled</Th>
              <Th>Since</Th>
              <Th />
            </tr>
          </thead>
          <tbody>
            {d.units.map((u) => (
              <tr key={u.name}>
                <Td className="mono">{u.name}</Td>
                <Td>
                  <Badge tone={u.active === "active" ? "ok" : u.active === "failed" ? "err" : "neutral"}>{u.sub || u.active}</Badge>
                </Td>
                <Td>{u.enabled}</Td>
                <Td className="mono">{u.since || "—"}</Td>
                <Td>
                  <div className="flex flex-wrap justify-end gap-1">
                    <Button size="sm" disabled={!can} onClick={() => setAsk(u.name)}>
                      Restart
                    </Button>
                    {(u.active === "active" ? ["stop"] : ["start"]).concat(u.enabled === "enabled" ? ["disable"] : ["enable"]).map((a) => (
                      <Button key={a} size="sm" disabled={!can} onClick={() => setAct({ name: u.name, action: a })}>
                        {a[0].toUpperCase() + a.slice(1)}
                      </Button>
                    ))}
                  </div>
                </Td>
              </tr>
            ))}
          </tbody>
        </Table>
      </Section>
      <Section title="Containers">
        {d.containers.length === 0 ? (
          <p className="text-fg-muted">None here (on a pair node the stack runs only on the active node).</p>
        ) : (
          <Table>
            <thead>
              <tr>
                <Th>Container</Th>
                <Th>Image</Th>
                <Th>State</Th>
                <Th />
              </tr>
            </thead>
            <tbody>
              {d.containers.map((c) => (
                <tr key={c.name}>
                  <Td className="mono">{c.name}</Td>
                  <Td className="mono">{c.image}</Td>
                  <Td>
                    <Badge tone={c.state === "running" ? "ok" : "warn"}>{c.status}</Badge>
                  </Td>
                  <Td>
                    <Button size="sm" disabled={!can} onClick={() => setAsk(c.name)}>
                      Restart
                    </Button>
                  </Td>
                </tr>
              ))}
            </tbody>
          </Table>
        )}
      </Section>
      {job && (
        <Section title="Restart">
          <JobTail node={node} id={job} onDone={() => void qc.invalidateQueries({ queryKey: [kit, node] })} />
        </Section>
      )}
      <Confirm
        open={!!act}
        onOpenChange={(o) => !o && setAct(null)}
        title={act ? `${act.action[0].toUpperCase()}${act.action.slice(1)} ${act.name}?` : ""}
        confirmLabel={act ? act.action[0].toUpperCase() + act.action.slice(1) : "Run"}
        danger={act?.action === "stop" || act?.action === "disable"}
        loading={unitAction.isPending}
        onConfirm={() => act && unitAction.mutate(act)}
      >
        Only the kit's own units can be started, stopped, enabled or disabled. {kit === "agw" ? "Stopping the gateway daemon drops the Wi-Fi sessions it holds." : "Stopping the ePDG or the AAA drops the sessions they hold."}
        <ErrorBox error={unitAction.error ? errorMessage(unitAction.error) : undefined} className="mt-3" />
      </Confirm>
      <Confirm open={!!ask} onOpenChange={(o) => !o && setAsk(null)} title={`Restart ${ask ?? ""}?`} confirmLabel="Restart" loading={restart.isPending} onConfirm={() => ask && restart.mutate(ask)}>
        Only the kit's own units and containers can be restarted. {kit === "agw" ? "Restarting the gateway daemon drops the Wi-Fi sessions it holds." : "Restarting the ePDG or the AAA drops the sessions they hold."}
        <ErrorBox error={restart.error ? errorMessage(restart.error) : undefined} className="mt-3" />
      </Confirm>
    </div>
  );
}

export function LogsTab({ node }: { node: EpdgNode }) {
  const kit = useKit();
  const sv = useNodeQuery<ServicesView>(node, "/api/v1/services");
  const [src, setSrc] = useState("unit:epdg-main.service");
  const [lines, setLines] = useState("200");
  const [since, setSince] = useState("");
  const logs = useQuery({
    queryKey: [kit + "-logs", node, src, lines, since],
    queryFn: () => {
      const [kind, name] = [src.split(":")[0], src.slice(src.indexOf(":") + 1)];
      const qs = new URLSearchParams({ [kind]: name, lines });
      if (since) qs.set("since", since);
      return kitFetch<string>(kit, node, `/api/v1/logs?${qs.toString()}`, { text: true });
    },
    retry: false,
  });
  return (
    <Section
      title="Logs"
      description={kit === "agw" ? "journald for the kit's units, including the gateway daemon (easyagw) and its management API." : "journald for the kit's units and the compose containers, including the ePDG and the AAA."}
      actions={
        <Button size="sm" onClick={() => void logs.refetch()} loading={logs.isFetching}>
          Refresh
        </Button>
      }
    >
      <div className="mb-3 grid gap-3 md:grid-cols-3">
        <Field label="Source">
          <Select value={src} onChange={(e) => setSrc(e.target.value)}>
            {(sv.data?.units ?? []).map((u) => (
              <option key={u.name} value={`unit:${u.name}`}>
                Unit: {u.name}
              </option>
            ))}
            {(sv.data?.containers ?? []).map((c) => (
              <option key={c.name} value={`container:${c.name}`}>
                Container: {c.name}
              </option>
            ))}
          </Select>
        </Field>
        <Field label="Lines">
          <Input value={lines} onChange={(e) => setLines(e.target.value.replace(/\D/g, "") || "200")} className="mono" />
        </Field>
        <Field label="Since" hint="15m, 2h, 1d, or a timestamp">
          <Input value={since} onChange={(e) => setSince(e.target.value)} className="mono" />
        </Field>
      </div>
      <ErrorBox error={logs.error ? errorMessage(logs.error) : undefined} />
      <pre className="mono max-h-[32rem] overflow-auto rounded-md border border-line bg-surface-2 p-3 text-[12px] whitespace-pre-wrap">{logs.data || (logs.isFetching ? "Loading..." : "No lines.")}</pre>
    </Section>
  );
}

// ---------------------------------------------------------------- backups

export function BackupsTab({ node }: { node: EpdgNode }) {
  const kit = useKit();
  const can = useCan()(CLUSTER_CONTROL);
  const [pass, setPass] = useState("");
  const [rpass, setRpass] = useState("");
  const [file, setFile] = useState<File | null>(null);
  const [force, setForce] = useState(false);
  const [job, setJob] = useState<string | null>(null);
  const [done, setDone] = useState("");
  const backup = useMutation({
    mutationFn: () => kitDownload(kit, node, "/api/v1/backups/full", { passphrase: pass }),
    onSuccess: (r) => {
      setPass("");
      setDone(`${r.name}, ${r.bytes} bytes, sha256 ${r.sha256}`);
    },
  });
  const restore = useMutation({
    mutationFn: (dry: boolean) => {
      const f = new FormData();
      f.set("file", file!);
      f.set("passphrase", rpass);
      if (force) f.set("force", "true");
      if (dry) f.set("dry_run", "true");
      return kitFetch<{ job_id: string }>(kit, node, "/api/v1/restore", { method: "POST", form: f });
    },
    onSuccess: (r) => {
      setRpass("");
      setJob(r.job_id);
    },
  });
  return (
    <div className="space-y-4">
      <Section title="Back Up Now" description="The node runs backup.sh: an age-encrypted file with the settings, certificates, rendered configuration and the pair's keys. It holds private keys: keep it off the host. There is no unencrypted backup.">
        <div className="grid max-w-xl gap-3">
          <Field label="Passphrase" hint="At least 12 characters. It is not stored: you need it to restore.">
            <Input type="password" autoComplete="new-password" value={pass} onChange={(e) => setPass(e.target.value)} />
          </Field>
          <div>
            <Button variant="primary" disabled={!can || pass.length < 12} loading={backup.isPending} onClick={() => backup.mutate()}>
              Back Up and Download
            </Button>
          </div>
          <ErrorBox error={backup.error ? errorMessage(backup.error) : undefined} />
          {done && <Callout tone="ok" title="Backup Downloaded">{done}</Callout>}
        </div>
      </Section>
      <Section title="Restore" description="Uploads a backup and runs install.sh --restore on this node: every checksum is verified, hand edits are kept (the backup's version is written next to them), and a key or certificate already on the host is never replaced.">
        <div className="grid max-w-xl gap-3">
          <Field label="Backup File">
            <input type="file" accept=".age" onChange={(e) => setFile(e.target.files?.[0] ?? null)} aria-label="Backup file" />
          </Field>
          <Field label="Passphrase">
            <Input type="password" autoComplete="off" value={rpass} onChange={(e) => setRpass(e.target.value)} />
          </Field>
          <label className="flex items-center gap-2">
            <Switch checked={force} onCheckedChange={setForce} /> Accept a backup of the other node letter
          </label>
          <div className="flex gap-2">
            <Button disabled={!can || !file || !rpass} loading={restore.isPending && restore.variables === true} onClick={() => restore.mutate(true)}>
              Check Only (Dry Run)
            </Button>
            <Button variant="danger" disabled={!can || !file || !rpass} loading={restore.isPending && restore.variables === false} onClick={() => restore.mutate(false)}>
              Restore
            </Button>
          </div>
          <ErrorBox error={restore.error ? errorMessage(restore.error) : undefined} />
        </div>
        {job && (
          <div className="pt-4">
            <JobTail node={node} id={job} />
          </div>
        )}
      </Section>
    </div>
  );
}

// ---------------------------------------------------------------- HA

export function HATab({ node, nodes }: { node: EpdgNode; nodes: EpdgNode[] }) {
  const kit = useKit();
  const can = useCan()(CLUSTER_CONTROL);
  const qc = useQueryClient();
  const q = useNodeQuery<HAView>(node, "/api/v1/ha", 8000);
  const peer = nodes.find((n) => n !== node);
  const pq = useNodeQuery<HAView>(peer ?? node, "/api/v1/ha", 8000);
  const maint = useMutation({
    mutationFn: (on: boolean) => kitFetch(kit, node, "/api/v1/ha/maintenance", { method: "POST", body: { on } }),
    onSuccess: () => void qc.invalidateQueries({ queryKey: [kit, node] }),
  });
  if (q.isLoading) return <Spinner className="m-4" />;
  if (q.error) return <ErrorBox error={q.error} />;
  const h = q.data!;
  return (
    <div className="space-y-4">
      {!h.paired && nodes.length === 2 && <PairBootstrap />}
      <Section title={<span className="flex items-center gap-2">{h.paired ? "HA Pair" : "HA"}, Node {node.toUpperCase()} <Badge tone={h.paired ? "ok" : "neutral"}>{h.paired ? `Role: ${h.status?.role ?? "?"}` : "Single Node"}</Badge></span>} description="The pair's diagram and Make Active are on the Pair (Packet Core) page under Related, the same diagram every EasyCore page shows.">
        <dl className="grid gap-x-6 gap-y-2 sm:grid-cols-2">
          <div><dt className="text-fg-muted">Term</dt><dd className="mono">{h.status?.term ?? "—"}</dd></div>
          <div><dt className="text-fg-muted">Can Take Over</dt><dd>{h.status?.role === "active" ? "Is active" : h.status?.eligible ? "Yes" : h.status?.not_eligible || "—"}</dd></div>
          <div><dt className="text-fg-muted">Pair Link (ha0)</dt><dd className="mono">{h.link || "—"}</dd></div>
          <div><dt className="text-fg-muted">Maintenance</dt><dd><Badge tone={h.status?.maintenance ? "warn" : "neutral"}>{h.status?.maintenance ? "On: no automatic failover" : "Off"}</Badge></dd></div>
        </dl>
        <div className="mt-3 flex gap-2">
          <Button size="sm" disabled={!can || !h.paired} loading={maint.isPending} onClick={() => maint.mutate(!h.status?.maintenance)}>
            Maintenance {h.status?.maintenance ? "Off" : "On"}
          </Button>
        </div>
        <ErrorBox error={maint.error ? errorMessage(maint.error) : undefined} className="mt-2" />
        {h.paired && (
          <div className="mt-3 border-t border-line pt-3">
            <PairActions node={node} nodes={nodes} role={h.status?.role ?? ""} peerRoles={peer ? { [peer]: pq.data?.status?.role ?? "" } : {}} />
          </div>
        )}
      </Section>
      <Section title={<span className="flex items-center gap-2">easycore-ha check <Badge tone={h.check.ok ? "ok" : "err"}>{h.check.ok ? "Passed" : "Failed"}</Badge></span>}>
        <pre className="mono overflow-auto rounded-md border border-line bg-surface-2 p-3 text-[12px] whitespace-pre-wrap">{h.check.output || "No output."}</pre>
      </Section>
      <Section title="pair.sh status">
        <pre className="mono overflow-auto rounded-md border border-line bg-surface-2 p-3 text-[12px] whitespace-pre-wrap">{h.pair_status}</pre>
      </Section>
    </div>
  );
}

// ---------------------------------------------------------------- certificates

export function CertsTab({ node }: { node: EpdgNode }) {
  const kit = useKit();
  const can = useCan()(CLUSTER_CONTROL);
  const qc = useQueryClient();
  const q = useNodeQuery<CertsView>(node, "/api/v1/certs");
  const [ask, setAsk] = useState(false);
  const [job, setJob] = useState<string | null>(null);
  const regen = useMutation({
    mutationFn: () => kitFetch<{ job_id: string }>(kit, node, "/api/v1/certs/regenerate", { method: "POST", body: { confirm: true } }),
    onSuccess: (r) => {
      setAsk(false);
      setJob(r.job_id);
    },
  });
  if (q.isLoading) return <Spinner className="m-4" />;
  if (q.error) return <ErrorBox error={q.error} />;
  const d = q.data!;
  return (
    <div className="space-y-4">
      <Section
        title="Certificates"
        description={`The ePDG's IKEv2 certificate (${d.fqdn || "FQDN not known"}) and the private CA. Phones using EAP-AKA do not check it, but the ePDG will not start without one.`}
        actions={
          <Button size="sm" variant="danger" disabled={!can} onClick={() => setAsk(true)}>
            Make New Certificates
          </Button>
        }
      >
        <Table>
          <thead>
            <tr>
              <Th>File</Th>
              <Th>Subject</Th>
              <Th>Expires</Th>
              <Th>Days Left</Th>
              <Th>Key Usage</Th>
            </tr>
          </thead>
          <tbody>
            {d.certificates.map((c) => (
              <tr key={c.file}>
                <Td className="mono">{c.file}</Td>
                <Td className="mono">{c.subject}</Td>
                <Td>{c.not_after.slice(0, 10)}</Td>
                <Td>
                  <Badge tone={c.days_left < 0 ? "err" : c.expiring ? "warn" : "ok"}>{c.days_left}</Badge>
                </Td>
                <Td>{c.is_ca ? "CA" : c.digital_signature ? "digitalSignature" : "digitalSignature missing"}</Td>
              </tr>
            ))}
          </tbody>
        </Table>
      </Section>
      {job && (
        <Section title="New Certificates">
          <JobTail node={node} id={job} onDone={() => void qc.invalidateQueries({ queryKey: [kit, node] })} />
        </Section>
      )}
      <Confirm open={ask} onOpenChange={setAsk} title="Make New ePDG Certificates?" danger confirmLabel="Make New" loading={regen.isPending} onConfirm={() => regen.mutate()}>
        The node keeps the old files (certs.bak-...), runs gen-certs.sh and restarts the ePDG. On a pair, make them on the active node; the standby gets the files with the file sync.
        <ErrorBox error={regen.error ? errorMessage(regen.error) : undefined} className="mt-3" />
      </Confirm>
    </div>
  );
}

// ---------------------------------------------------------------- upgrade

export function UpgradeTab({ node, nodes }: { node: EpdgNode; nodes: EpdgNode[] }) {
  const kit = useKit();
  const can = useCan()(CLUSTER_CONTROL);
  const q = useNodeQuery<VersionView>(node, "/api/v1/version");
  const [ref, setRef] = useState("");
  const [commit, setCommit] = useState("");
  const [bundle, setBundle] = useState<File | null>(null);
  const [sha, setSha] = useState("");
  const [job, setJob] = useState<string | null>(null);
  const [ask, setAsk] = useState<boolean | null>(null);
  const up = useMutation({
    mutationFn: (dry: boolean) => {
      if (bundle) {
        const f = new FormData();
        f.set("bundle", bundle);
        f.set("sha256", sha.trim());
        f.set("ref", ref.trim());
        if (commit.trim()) f.set("expected_commit", commit.trim());
        if (dry) f.set("dry_run", "true");
        return kitFetch<{ job_id: string }>(kit, node, "/api/v1/upgrade", { method: "POST", form: f });
      }
      return kitFetch<{ job_id: string }>(kit, node, "/api/v1/upgrade", { method: "POST", body: { ref: ref.trim(), expected_commit: commit.trim() || undefined, dry_run: dry } });
    },
    onSuccess: (r) => {
      setAsk(null);
      setJob(r.job_id);
    },
  });
  const pinned = looksLikeCommit(commit) || looksLikeCommit(ref);
  if (q.isLoading) return <Spinner className="m-4" />;
  if (q.error) return <ErrorBox error={q.error} />;
  const d = q.data!;
  return (
    <div className="space-y-4">
      {nodes.length >= 1 && <PairUpgrade />}
      <Section title={`Kit Version, Node ${node.toUpperCase()}`}>
        <dl className="grid gap-x-6 gap-y-2 sm:grid-cols-2">
          <div><dt className="text-fg-muted">Kit Commit</dt><dd className="mono">{kitCommitShort(d.kit.commit)}{d.kit.dirty ? " (modified)" : ""} {d.kit.describe}</dd></div>
          <div><dt className="text-fg-muted">Management API</dt><dd className="mono">{d.api}</dd></div>
          <div><dt className="text-fg-muted">EasyCore-HA Pinned By The Kit</dt><dd className="mono">{d.easycore_ha_pinned}</dd></div>
          <div><dt className="text-fg-muted">EasyCore-HA Installed</dt><dd className="mono">{d.easycore_ha_installed || "—"}</dd></div>
        </dl>
      </Section>
      <Section title={nodes.length === 2 ? `Upgrade Node ${node.toUpperCase()} Only` : "Upgrade The Kit"} description="Fetches the ref from github.com/Easy5GCore/EasyCore-ePDG (or reads an uploaded git bundle whose sha256 you give), checks it resolves to the commit you pin, then runs the kit's upgrade: install.sh, pair.sh controller, pair.sh render. Nothing is started or stopped on a pair node.">
        <div className="grid max-w-2xl gap-3">
          <Field label="Ref (A Tag or Commit)"><Input value={ref} onChange={(e) => setRef(e.target.value)} className="mono" placeholder="v1.2.3" /></Field>
          <Field label="Expected Commit" hint="The full 40-character commit the ref must resolve to. Required unless the ref is itself a full commit."><Input value={commit} onChange={(e) => setCommit(e.target.value)} className="mono" /></Field>
          <Field label="Or A Git Bundle" hint="git bundle create kit.bundle <ref>; give its sha256 below."><input type="file" onChange={(e) => setBundle(e.target.files?.[0] ?? null)} aria-label="Git bundle" /></Field>
          {bundle && <Field label="Bundle sha256"><Input value={sha} onChange={(e) => setSha(e.target.value)} className="mono" /></Field>}
          <div className="flex gap-2">
            <Button disabled={!can || !ref.trim() || !pinned} loading={up.isPending && up.variables === true} onClick={() => up.mutate(true)}>Check Only (Dry Run)</Button>
            <Button variant="primary" disabled={!can || !ref.trim() || !pinned} onClick={() => setAsk(false)}>Upgrade Node {node.toUpperCase()}</Button>
          </div>
          <ErrorBox error={up.error ? errorMessage(up.error) : undefined} />
        </div>
        {job && <div className="pt-4"><JobTail node={node} id={job} /></div>}
      </Section>
      {nodes.length === 2 && (
        <Callout tone="info" title="Upgrading One Node Of A Pair">
          Use Pair Upgrade above to upgrade both nodes in the kit's order in one step. Upgrading one node of a pair by hand follows the same order: the active node first, then Make Active on the standby, then the old active node.
        </Callout>
      )}
      <Confirm open={ask !== null} onOpenChange={(o) => !o && setAsk(null)} title={`Upgrade Node ${node.toUpperCase()}?`} confirmLabel="Upgrade" loading={up.isPending} onConfirm={() => up.mutate(false)}>
        The node moves its kit checkout to {ref || "the ref"} and runs install.sh. Make sure the other node is the one serving if you want to keep the service running through it.
      </Confirm>
    </div>
  );
}


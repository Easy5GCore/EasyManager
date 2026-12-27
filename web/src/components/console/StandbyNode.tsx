// A standby node's own pages (Node B of a pair, or Node A when it stands by):
// the node serves no UI and no sessions, so EasyManager calls the standby
// scope of its API with the product's owner token (lib/standby.ts) and shows
// what the node says: status, services (restart), time and host name,
// certificate and reboot. Switching the pair over stays on the card below.
import { useState, type ReactNode } from "react";
import { ProductRawFiles } from "@/components/console/RawFiles";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { Badge, Button, Card, CardHeader, Confirm, ErrorBox, Field, Input, Spinner, Table, Td, Th } from "@/components/ui";
import { errorMessage } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { CLUSTER_CONTROL } from "@/lib/permissions";
import {
  restartBody,
  serviceTone,
  standbyFetch,
  uptimeText,
  type StandbyProduct,
  type StandbyService,
  type StandbySystem,
  type StandbyTLS,
  type StandbyTime,
} from "@/lib/standby";

type Node = "a" | "b";

function useStandby<T>(product: StandbyProduct, node: Node, what: string, path: string, every: number | false) {
  return useQuery({ queryKey: ["standby", product, node, what], queryFn: () => standbyFetch<T>(product, node, path), refetchInterval: every, retry: false });
}

function Section({ title, description, actions, children }: { title: string; description?: ReactNode; actions?: ReactNode; children: ReactNode }) {
  return (
    <Card>
      <CardHeader title={title} description={description} actions={actions} />
      <div className="px-4 py-3">{children}</div>
    </Card>
  );
}

function Status({ product, node }: { product: StandbyProduct; node: Node }) {
  const q = useStandby<StandbySystem>(product, node, "system", "system", 5000);
  return (
    <Section title="Status" description="From the node itself, through its standby scope.">
      {q.isLoading ? <Spinner /> : q.error ? <ErrorBox error={errorMessage(q.error)} /> : q.data && (
        <dl className="grid grid-cols-[max-content_1fr] gap-x-6 gap-y-1 text-sm">
          <dt className="text-fg-muted">Version:</dt><dd>{q.data.version}</dd>
          <dt className="text-fg-muted">Host Name:</dt><dd>{q.data.host?.hostname ?? "unknown"}</dd>
          <dt className="text-fg-muted">Uptime:</dt><dd>{uptimeText(q.data.host?.uptime_seconds)}</dd>
          <dt className="text-fg-muted">System:</dt><dd>{[q.data.host?.os, q.data.host?.kernel].filter(Boolean).join(", ") || "unknown"}</dd>
          {q.data.agent_error && (<><dt className="text-fg-muted">Agent:</dt><dd className="text-err">{q.data.agent_error}</dd></>)}
        </dl>
      )}
    </Section>
  );
}

function Services({ product, node, control }: { product: StandbyProduct; node: Node; control: boolean }) {
  const qc = useQueryClient();
  const q = useStandby<StandbyService[]>(product, node, "services", "services", 5000);
  const [ask, setAsk] = useState<string | null>(null);
  const restart = useMutation({
    mutationFn: (unit: string) => standbyFetch(product, node, `services/${encodeURIComponent(unit)}/action`, { method: "POST", body: restartBody("restarted from EasyManager") }),
    onSuccess: () => {
      setAsk(null);
      toast.success("Service restarted");
      void qc.invalidateQueries({ queryKey: ["standby", product, node, "services"] });
    },
  });
  return (
    <Section title="Services" description="A standby restarts services only. The services of the active role run on the active node.">
      {q.isLoading ? <Spinner /> : q.error ? <ErrorBox error={errorMessage(q.error)} /> : (
        <Table>
          <thead><tr><Th>Service</Th><Th>State</Th><Th className="text-right">Action</Th></tr></thead>
          <tbody>
            {(q.data ?? []).map((s) => (
              <tr key={s.name}>
                <Td>{s.title || s.name}<div className="text-xs text-fg-subtle">{s.name}</div></Td>
                <Td><Badge tone={serviceTone(s)}>{s.active_state}{s.sub_state ? ` (${s.sub_state})` : ""}</Badge></Td>
                <Td className="text-right">{control && <Button size="sm" onClick={() => { restart.reset(); setAsk(s.name); }}>Restart</Button>}</Td>
              </tr>
            ))}
          </tbody>
        </Table>
      )}
      <Confirm open={ask !== null} onOpenChange={(o) => !o && setAsk(null)} title={`Restart ${ask ?? ""}?`} confirmLabel="Restart" loading={restart.isPending} onConfirm={() => ask && restart.mutate(ask)}>
        The node restarts the service now. The node refuses a service that belongs to the active role.
        <ErrorBox error={restart.error ? errorMessage(restart.error) : undefined} className="mt-3" />
      </Confirm>
    </Section>
  );
}

function TimeAndHost({ product, node, control }: { product: StandbyProduct; node: Node; control: boolean }) {
  const qc = useQueryClient();
  const q = useStandby<StandbyTime>(product, node, "time", "system/time", 5000);
  const [name, setName] = useState("");
  const [zone, setZone] = useState("");
  const save = useMutation({
    mutationFn: () => standbyFetch(product, node, "system/host", { method: "PUT", body: { hostname: name || undefined, timezone: zone || undefined } }),
    onSuccess: () => {
      toast.success("Saved");
      setName("");
      setZone("");
      void qc.invalidateQueries({ queryKey: ["standby", product, node] });
    },
  });
  const sync = useMutation({
    mutationFn: () => standbyFetch(product, node, "system/time/sync", { method: "POST" }),
    onSuccess: () => {
      toast.success("Clock synchronised");
      void qc.invalidateQueries({ queryKey: ["standby", product, node, "time"] });
    },
  });
  const st = q.data?.state;
  return (
    <Section title="Time and Host Name" actions={control && <Button size="sm" onClick={() => sync.mutate()} loading={sync.isPending}>Synchronise Now</Button>}>
      {q.isLoading ? <Spinner /> : q.error ? <ErrorBox error={errorMessage(q.error)} /> : (
        <div className="space-y-3">
          <dl className="grid grid-cols-[max-content_1fr] gap-x-6 gap-y-1 text-sm">
            <dt className="text-fg-muted">Host Name:</dt><dd>{st?.hostname ?? "unknown"}</dd>
            <dt className="text-fg-muted">Time Zone:</dt><dd>{st?.timezone ?? "unknown"}</dd>
            <dt className="text-fg-muted">Clock:</dt><dd>{st?.now ?? "unknown"} <Badge tone={st?.synchronized ? "ok" : "warn"}>{st?.synchronized ? "Synchronised" : "Not Synchronised"}</Badge></dd>
          </dl>
          {control && (
            <div className="grid max-w-xl gap-3 sm:grid-cols-2">
              <Field label="New Host Name"><Input value={name} onChange={(e) => setName(e.target.value)} placeholder={st?.hostname} /></Field>
              <Field label="New Time Zone"><Input value={zone} onChange={(e) => setZone(e.target.value)} placeholder={st?.timezone} /></Field>
              <div className="sm:col-span-2"><Button variant="primary" disabled={!name && !zone} loading={save.isPending} onClick={() => save.mutate()}>Save</Button></div>
            </div>
          )}
          <ErrorBox error={save.error ? errorMessage(save.error) : sync.error ? errorMessage(sync.error) : undefined} />
        </div>
      )}
    </Section>
  );
}

function Certificate({ product, node, control }: { product: StandbyProduct; node: Node; control: boolean }) {
  const qc = useQueryClient();
  const q = useStandby<StandbyTLS>(product, node, "tls", "system/tls", false);
  const [ask, setAsk] = useState(false);
  const issue = useMutation({
    mutationFn: () => standbyFetch(product, node, "system/tls/issue", { method: "POST", body: { dns_names: q.data?.suggested_names ?? [], ips: q.data?.suggested_ips ?? [] } }),
    onSuccess: () => {
      setAsk(false);
      toast.success("Certificate renewed");
      void qc.invalidateQueries({ queryKey: ["standby", product, node, "tls"] });
    },
  });
  const c = q.data?.certificate;
  return (
    <Section title="Certificate" actions={control && <Button size="sm" onClick={() => { issue.reset(); setAsk(true); }}>Renew</Button>}>
      {q.isLoading ? <Spinner /> : q.error ? <ErrorBox error={errorMessage(q.error)} /> : (
        <dl className="grid grid-cols-[max-content_1fr] gap-x-6 gap-y-1 text-sm">
          <dt className="text-fg-muted">Subject:</dt><dd>{c?.subject ?? "unknown"}</dd>
          <dt className="text-fg-muted">Issuer:</dt><dd>{c?.issuer ?? "unknown"}</dd>
          <dt className="text-fg-muted">Valid Until:</dt><dd>{c?.not_after ?? "unknown"}</dd>
          <dt className="text-fg-muted">Names:</dt><dd>{[...(c?.dns_names ?? []), ...(c?.ips ?? [])].join(", ") || "none"}</dd>
        </dl>
      )}
      <Confirm open={ask} onOpenChange={setAsk} title="Renew the node's certificate?" confirmLabel="Renew" loading={issue.isPending} onConfirm={() => issue.mutate()}>
        The node issues a new certificate from its appliance CA with its current names. The new certificate has a new key: EasyManager's pin for this node must be confirmed again.
        <ErrorBox error={issue.error ? errorMessage(issue.error) : undefined} className="mt-3" />
      </Confirm>
    </Section>
  );
}

function Reboot({ product, node }: { product: StandbyProduct; node: Node }) {
  const [ask, setAsk] = useState(false);
  const reboot = useMutation({
    mutationFn: () => standbyFetch(product, node, "system/reboot", { method: "POST", body: { acknowledge: true, reason: "rebooted from EasyManager" } }),
    onSuccess: () => {
      setAsk(false);
      toast.success("Reboot scheduled");
    },
  });
  return (
    <Section title="Reboot" description="Restarts this standby node's host. The pair keeps serving from the active node.">
      <Button variant="danger" onClick={() => { reboot.reset(); setAsk(true); }}>Reboot Node</Button>
      <Confirm open={ask} onOpenChange={setAsk} danger title={`Reboot Node ${node.toUpperCase()}?`} confirmLabel="Reboot" loading={reboot.isPending} onConfirm={() => reboot.mutate()}>
        The host reboots in a few seconds and is back in one to two minutes.
        <ErrorBox error={reboot.error ? errorMessage(reboot.error) : undefined} className="mt-3" />
      </Confirm>
    </Section>
  );
}

/** StandbyNode is the body of a standby node's page. DNS owned through the core has no token of its own: the node says so. */
export function StandbyNode({ product, node }: { product: StandbyProduct; node: Node }) {
  const control = useCan()(CLUSTER_CONTROL);
  return (
    <div className="space-y-4" data-standby-scope={node}>
      <Status product={product} node={node} />
      <Services product={product} node={node} control={control} />
      <TimeAndHost product={product} node={node} control={control} />
      <Certificate product={product} node={node} control={control} />
      <ProductRawFiles product={product} node={node} />
      {control && <Reboot product={product} node={node} />}
    </div>
  );
}

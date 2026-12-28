import { useEffect, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { Pencil, Plus, Send, Trash2 } from "lucide-react";
import { errorMessage } from "@/lib/api";
import { socket } from "@/lib/ws";
import { useCan } from "@/lib/auth";
import { SYSTEM_WRITE } from "@/lib/permissions";
import { fmtRelative } from "@/lib/utils";
import { listOf, logsFetch } from "@/lib/logsapi";
import {
  PRODUCTS,
  emptyShip,
  severityOptions,
  shipBody,
  shipProblem,
  shipStateLabel,
  shipToForm,
  shipTone,
  type ShipDest,
  type ShipForm,
  type ShipTest,
} from "@/lib/logs";
import { useNow } from "@/components/cluster/useCluster";
import { Badge, Button, Callout, Card, CardHeader, Confirm, Dialog, Empty, ErrorBox, Field, Input, Select, Spinner, Switch, Table, Td, Textarea, Th } from "@/components/ui";

const KEY = ["logs", "shipping"] as const;
const PRIO: [string, string][] = [["7", "Everything"], ...severityOptions.filter((o) => o.value).map((o): [string, string] => [o.value, o.label])];

/** The Shipping tab: forward the merged stream to your own syslog servers. */
export function ShippingTab() {
  const qc = useQueryClient();
  const can = useCan();
  const write = can(SYSTEM_WRITE);
  useNow();
  const [edit, setEdit] = useState<{ id?: string; form: ShipForm; had?: ShipDest } | undefined>();
  const [del, setDel] = useState<ShipDest | undefined>();
  const q = useQuery({
    queryKey: KEY,
    queryFn: async () => listOf<ShipDest>(await logsFetch("/logs/shipping"), "destinations"),
    refetchInterval: 5000,
  });
  useEffect(
    () =>
      socket.subscribe("logs.shipping", (ev) => {
        if (Array.isArray(ev.data)) qc.setQueryData(KEY, ev.data as ShipDest[]);
        else void qc.invalidateQueries({ queryKey: KEY });
      }),
    [qc],
  );
  const test = useMutation({
    mutationFn: (d: ShipDest) => logsFetch<ShipTest>(`/logs/shipping/${d.id}/test`, { method: "POST" }),
    onSuccess: (r) => (r.ok ? toast.success(`Test message sent (${r.latency_ms} ms)`) : toast.error(r.error || "The test failed")),
    onError: (e) => toast.error(errorMessage(e)),
  });
  const remove = useMutation({
    mutationFn: (d: ShipDest) => logsFetch(`/logs/shipping/${d.id}`, { method: "DELETE" }),
    onSuccess: () => {
      toast.success("Destination removed");
      setDel(undefined);
      void qc.invalidateQueries({ queryKey: KEY });
    },
    onError: (e) => toast.error(errorMessage(e)),
  });
  const rows = q.data ?? [];
  return (
    <div className="space-y-4">
      <Callout title="Two Kinds of Shipping">
        Destinations here forward the whole merged stream: every node and EasyManager, each line keeping its real host name. EasyManager's own host
        log destinations (System, Logs) send only this host's journal and stay as they are.
      </Callout>
      <Card>
        <CardHeader
          title="Syslog Destinations"
          description="Forward what arrives here to your own servers, in real time."
          actions={
            <Button size="sm" variant="primary" disabled={!write} onClick={() => setEdit({ form: emptyShip })}>
              <Plus className="size-3.5" /> Add Destination
            </Button>
          }
        />
        {q.error ? (
          <ErrorBox error={q.error} className="m-3" />
        ) : q.data === undefined ? (
          <div className="p-6"><Spinner /></div>
        ) : rows.length === 0 ? (
          <Empty title="No Destinations">Add a syslog server to forward the logs of the whole cluster.</Empty>
        ) : (
          <Table>
            <thead>
              <tr>
                <Th>Name</Th>
                <Th>Server</Th>
                <Th>Format</Th>
                <Th>Status</Th>
                <Th className="text-right">Sent</Th>
                <Th className="text-right">Dropped</Th>
                <Th className="text-right">Backlog</Th>
                <Th />
              </tr>
            </thead>
            <tbody>
              {rows.map((d) => (
                <tr key={d.id}>
                  <Td>
                    <div className="font-medium">{d.name}</div>
                    <div className="text-xs text-fg-muted">{[d.products?.length ? d.products.join(", ") : "All Products", d.nodes?.length ? `Node ${d.nodes.join(", ").toUpperCase()}` : ""].filter(Boolean).join(", ")}</div>
                  </Td>
                  <Td className="mono text-[12px]">{d.transport}://{d.host}:{d.port}</Td>
                  <Td>{d.format}</Td>
                  <Td>
                    <Badge tone={shipTone(d)}>{shipStateLabel(d)}</Badge>
                    {d.status?.last_error && <div className="max-w-64 truncate text-xs text-err" title={d.status.last_error}>{d.status.last_error}</div>}
                    {d.status?.last_success_at && <div className="text-xs text-fg-muted">Last Sent: {fmtRelative(d.status.last_success_at)}</div>}
                  </Td>
                  <Td className="text-right">{(d.status?.sent ?? 0).toLocaleString("en-US")}</Td>
                  <Td className="text-right">{(d.status?.dropped ?? 0).toLocaleString("en-US")}</Td>
                  <Td className="text-right">{(d.status?.backlog ?? 0).toLocaleString("en-US")}</Td>
                  <Td>
                    <div className="flex justify-end gap-1">
                      <Button size="sm" disabled={!write} loading={test.isPending && test.variables?.id === d.id} onClick={() => test.mutate(d)}>
                        <Send className="size-3.5" /> Test
                      </Button>
                      <Button size="sm" disabled={!write} onClick={() => setEdit({ id: d.id, form: shipToForm(d), had: d })}>
                        <Pencil className="size-3.5" /> Edit
                      </Button>
                      <Button size="sm" variant="ghost" disabled={!write} aria-label="Remove" onClick={() => setDel(d)}>
                        <Trash2 className="size-3.5" />
                      </Button>
                    </div>
                  </Td>
                </tr>
              ))}
            </tbody>
          </Table>
        )}
      </Card>
      {edit && <ShipDialog {...edit} onClose={() => setEdit(undefined)} />}
      <Confirm
        open={!!del}
        onOpenChange={(o) => !o && setDel(undefined)}
        title={`Remove ${del?.name ?? ""}?`}
        confirmLabel="Remove"
        danger
        loading={remove.isPending}
        onConfirm={() => del && remove.mutate(del)}
      >
        Lines stop going to this server. What it already has stays there.
      </Confirm>
    </div>
  );
}

function ShipDialog({ id, form: start, had, onClose }: { id?: string; form: ShipForm; had?: ShipDest; onClose: () => void }) {
  const qc = useQueryClient();
  const [f, setF] = useState(start);
  const set = (p: Partial<ShipForm>) => setF((x) => ({ ...x, ...p }));
  const problem = shipProblem(f);
  const save = useMutation({
    mutationFn: () => logsFetch(id ? `/logs/shipping/${id}` : "/logs/shipping", { method: id ? "PUT" : "POST", body: shipBody(f) }),
    onSuccess: () => {
      toast.success(id ? "Destination saved" : "Destination added");
      void qc.invalidateQueries({ queryKey: KEY });
      onClose();
    },
  });
  const tls = f.transport === "tls";
  return (
    <Dialog
      open
      wide
      onOpenChange={(v) => !v && onClose()}
      title={id ? `Edit Destination: ${start.name}` : "Add Destination"}
      footer={
        <>
          <Button onClick={onClose}>Cancel</Button>
          <Button variant="primary" disabled={!!problem} loading={save.isPending} onClick={() => save.mutate()}>
            Save
          </Button>
        </>
      }
    >
      <div className="space-y-3">
        <div className="grid gap-3 sm:grid-cols-2">
          <Field label="Name">
            <Input value={f.name} onChange={(e) => set({ name: e.target.value })} />
          </Field>
          <div className="flex items-end gap-2 pb-1.5">
            <Switch checked={f.enabled} onCheckedChange={(v) => set({ enabled: v })} label="Enabled" />
            <span className="text-sm">Enabled</span>
          </div>
          <Field label="Server">
            <Input value={f.host} placeholder="syslog.example.net" onChange={(e) => set({ host: e.target.value })} />
          </Field>
          <Field label="Port">
            <Input inputMode="numeric" value={f.port} onChange={(e) => set({ port: e.target.value })} />
          </Field>
          <Field label="Transport" hint="UDP sends one datagram per line; TCP and TLS keep a stream and queue while the server is away.">
            <Select value={f.transport} onChange={(e) => set({ transport: e.target.value as ShipForm["transport"], port: e.target.value === "tls" && f.port === "514" ? "6514" : f.port })}>
              <option value="udp">UDP</option>
              <option value="tcp">TCP</option>
              <option value="tls">TLS</option>
            </Select>
          </Field>
          <Field label="Format" hint="Each line keeps its real host name and unit.">
            <Select value={f.format} onChange={(e) => set({ format: e.target.value as ShipForm["format"] })}>
              <option value="rfc5424">RFC 5424 Syslog</option>
              <option value="rfc3164">RFC 3164 Syslog</option>
              <option value="json">JSON</option>
            </Select>
          </Field>
          <Field label="Least Severe Priority Sent">
            <Select value={f.max_priority} onChange={(e) => set({ max_priority: e.target.value })}>
              {PRIO.map(([v, l]) => (
                <option key={v} value={v}>
                  {l}
                </option>
              ))}
            </Select>
          </Field>
          <Field label="Facility" hint="16 is local0; -1 keeps each line's own.">
            <Input inputMode="numeric" value={f.facility} onChange={(e) => set({ facility: e.target.value })} />
          </Field>
          <Field label="Backlog (Lines)" hint="Kept while the server is unreachable; the oldest are dropped past it.">
            <Input inputMode="numeric" value={f.max_backlog} onChange={(e) => set({ max_backlog: e.target.value })} />
          </Field>
        </div>
        <div>
          <div className="mb-1 text-xs font-medium text-fg-muted">Products Sent</div>
          <div className="flex flex-wrap gap-3 text-sm">
            {PRODUCTS.map((p) => (
              <label key={p.value} className="flex items-center gap-1.5">
                <input
                  type="checkbox"
                  checked={f.products.includes(p.value)}
                  onChange={(e) => set({ products: e.target.checked ? [...f.products, p.value] : f.products.filter((x) => x !== p.value) })}
                />
                {p.label}
              </label>
            ))}
          </div>
          <p className="mt-1 text-xs text-fg-subtle">None ticked sends every product.</p>
        </div>
        {tls && (
          <div className="space-y-3 rounded-md border border-line p-3">
            <div className="grid gap-3 sm:grid-cols-2">
              <Field label="Server Name in Certificate" hint="Empty uses the server address.">
                <Input value={f.tls_server_name} onChange={(e) => set({ tls_server_name: e.target.value })} />
              </Field>
              <div className="flex items-end gap-2 pb-1.5">
                <Switch checked={f.tls_verify} onCheckedChange={(v) => set({ tls_verify: v })} label="Verify the certificate" />
                <span className="text-sm">Verify the Server Certificate</span>
              </div>
            </div>
            <PemField label="CA Certificate (PEM)" stored={had?.has_ca} value={f.ca_pem} onChange={(v) => set({ ca_pem: v })} clear={f.clear_ca} onClear={(v) => set({ clear_ca: v })} />
            <PemField label="Client Certificate (PEM)" stored={had?.has_client_cert} value={f.client_cert_pem} onChange={(v) => set({ client_cert_pem: v })} clear={f.clear_client_cert} onClear={(v) => set({ clear_client_cert: v })} />
            <PemField label="Client Key (PEM)" stored={had?.has_client_cert} value={f.client_key_pem} onChange={(v) => set({ client_key_pem: v })} secret />
          </div>
        )}
        {problem && <p className="text-xs text-err">{problem}</p>}
        <ErrorBox error={save.error} />
      </div>
    </Dialog>
  );
}

/** PemField is a write-only PEM box: what is stored is never shown, and empty keeps it. */
function PemField(p: { label: string; stored?: boolean; value: string; onChange: (v: string) => void; clear?: boolean; onClear?: (v: boolean) => void; secret?: boolean }) {
  return (
    <Field label={p.label} hint={p.stored ? "Stored. Leave empty to keep it, or paste a new one to replace it." : "Optional. Paste it here; it is never shown again."}>
      <Textarea rows={3} className="mono text-[11px]" spellCheck={false} autoComplete="off" value={p.value} placeholder={p.stored ? "Stored (write-only)" : "-----BEGIN ..."} onChange={(e) => p.onChange(e.target.value)} />
      {p.stored && p.onClear && (
        <label className="flex items-center gap-1.5 text-xs text-fg-muted">
          <input type="checkbox" checked={!!p.clear} onChange={(e) => p.onClear?.(e.target.checked)} /> Remove the stored one
        </label>
      )}
    </Field>
  );
}

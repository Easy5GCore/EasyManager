// System > Network: EasyManager's own routed (L3) network. The settings form,
// the live state (transit, OSPF neighbours, the service /32, the routes
// learned) and Apply with a confirm countdown: unless "Keep" comes in time the
// root helper restores the previous network on its own.
import { useEffect, useMemo, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Network as NetworkIcon, Play, RotateCcw, Save } from "lucide-react";
import { api, unwrap } from "@/lib/api";
import { fmtTime } from "@/lib/utils";
import { SystemTabStack } from "@/components/system/SystemTabStack";
import { ManagementPanel } from "@/components/os/ManagementPanel";
import type { OsClient } from "@/lib/osclient";
import { Badge, Button, Callout, Card, CardHeader, Dialog, ErrorBox, Field, Input, Segmented, Select, Spinner, Table, Td, Textarea, Th } from "@/components/ui";
import {
  adjacency,
  checkForm,
  countdownWords,
  cutOffRisk,
  formFrom,
  neighborTone,
  resultWords,
  sameSettings,
  secondsLeft,
  settingsFrom,
  type NetworkForm,
  type NetworkMode,
  type NetworkView,
} from "@/lib/network";

const netKey = ["network"];

function Row({ k, children }: { k: string; children: React.ReactNode }) {
  return (
    <div className="grid grid-cols-[14rem_1fr] gap-3 px-4 py-2 text-[13px]">
      <dt className="text-fg-muted">{k}</dt>
      <dd className="min-w-0">{children}</dd>
    </div>
  );
}

function yesNo(v: boolean, yes: string, no: string) {
  return <Badge tone={v ? "ok" : "err"}>{v ? yes : no}</Badge>;
}

function LiveCard({ v }: { v: NetworkView }) {
  const l = v.live;
  const isL3 = v.settings.mode === "l3";
  const adj = adjacency(l.neighbors);
  return (
    <Card>
      <CardHeader
        title="Live State"
        description="Read from the host now: the transit interface and svc0 from ip, OSPF from FRR. Refreshes every few seconds."
      />
      {!isL3 ? (
        <p className="px-4 pb-4 text-[13px] text-fg-muted">
          EasyManager is on its management network only: it reaches the cluster over management, and nothing is announced into OSPF. Switch the mode to L3 below to give it its own routed network.
        </p>
      ) : (
        <>
          <dl className="divide-y divide-line/70">
            <Row k="Transit Interface">
              <span className="mono mr-2">{v.settings.transit.interface || "—"}</span>
              {yesNo(l.transit_present, "Present", "Missing")} {l.transit_present && yesNo(l.transit_up, "Up", "Down")}
            </Row>
            <Row k="Transit Address">
              {l.transit_addresses.length ? <span className="mono">{l.transit_addresses.join(", ")}</span> : <Badge tone="err">Not Configured</Badge>}
              {l.transit_mtu ? <span className="ml-2 text-fg-muted">MTU {l.transit_mtu}</span> : null}
            </Row>
            <Row k="Service /32">
              <span className="mono mr-2">{v.settings.service_address || "—"}</span>
              {yesNo(l.service_on_host, "On svc0", "Not on svc0")} {yesNo(l.service_announced, "Announced", "Not Announced")}
            </Row>
            <Row k="OSPF">
              {yesNo(l.ospf_running, "Running", "Not Reachable")}
              <span className="ml-2">
                <Badge tone={adj.tone === "neutral" ? "neutral" : adj.tone}>{adj.text}</Badge>
              </span>
            </Row>
          </dl>
          {l.errors.length > 0 && (
            <Callout tone="warn" className="mx-4 mb-3">
              {l.errors.join(" · ")}
            </Callout>
          )}
          <div className="px-4 pb-1 pt-2 text-xs font-medium text-fg-muted">OSPF Neighbours</div>
          <Table>
            <thead>
              <tr>
                <Th>Router ID</Th>
                <Th>Address</Th>
                <Th>Interface</Th>
                <Th>State</Th>
              </tr>
            </thead>
            <tbody>
              {l.neighbors.length === 0 && (
                <tr>
                  <Td colSpan={4} className="text-fg-muted">
                    No neighbours: the adjacency forms a few seconds after the transit link and FRR are up.
                  </Td>
                </tr>
              )}
              {l.neighbors.map((n) => (
                <tr key={n.router_id + n.address}>
                  <Td className="mono">{n.router_id}</Td>
                  <Td className="mono">{n.address}</Td>
                  <Td className="mono">{n.interface}</Td>
                  <Td>
                    <Badge tone={neighborTone(n.state)}>{n.state}</Badge>
                    {n.role && <span className="ml-2 text-xs text-fg-muted">{n.role}</span>}
                  </Td>
                </tr>
              ))}
            </tbody>
          </Table>
          <div className="px-4 pb-1 pt-3 text-xs font-medium text-fg-muted">Routes Learned From OSPF</div>
          <Table>
            <thead>
              <tr>
                <Th>Prefix</Th>
                <Th>Next Hop</Th>
                <Th>Interface</Th>
                <Th>Installed</Th>
              </tr>
            </thead>
            <tbody>
              {l.routes.length === 0 && (
                <tr>
                  <Td colSpan={4} className="text-fg-muted">
                    No routes yet. Only /32s inside the service networks are imported.
                  </Td>
                </tr>
              )}
              {l.routes.map((r) => (
                <tr key={r.prefix + r.nexthop}>
                  <Td className="mono">{r.prefix}</Td>
                  <Td className="mono">{r.nexthop || "—"}</Td>
                  <Td className="mono">{r.interface || "—"}</Td>
                  <Td>{yesNo(r.installed, "Yes", "No")}</Td>
                </tr>
              ))}
            </tbody>
          </Table>
        </>
      )}
    </Card>
  );
}

/** KeepDialog is the confirm countdown: "Keep these settings?", reverting at 0. */
function KeepDialog({ v, fetchedAt, onKeep, onRevert, busy, error }: { v: NetworkView; fetchedAt: number; onKeep: () => void; onRevert: () => void; busy: boolean; error: unknown }) {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const t = setInterval(() => setNow(Date.now()), 500);
    return () => clearInterval(t);
  }, []);
  const left = secondsLeft(v.seconds_left, fetchedAt, now);
  return (
    <Dialog
      open
      onOpenChange={() => undefined}
      title="Keep These Settings?"
      description="The network was applied. If it works, keep it; without an answer the previous network is restored on its own."
      footer={
        <>
          <Button onClick={onRevert} disabled={busy}>
            <RotateCcw className="size-3.5" /> Revert Now
          </Button>
          <Button variant="primary" onClick={onKeep} loading={busy} disabled={left <= 0}>
            Keep Settings
          </Button>
        </>
      }
    >
      <div className="space-y-3 text-sm">
        <p className={left <= 15 ? "text-lg font-semibold text-err" : "text-lg font-semibold text-warn"} role="timer" aria-live="polite">
          {countdownWords(left)}
        </p>
        <p className="text-fg-muted">
          If this page stopped answering, the change cut you off. Wait for the countdown: the previous network returns by itself, and you can reconnect on the management address.
        </p>
        <ErrorBox error={error} />
      </div>
    </Dialog>
  );
}

export function NetworkTab({ write, client }: { write: boolean; client: OsClient }) {
  const qc = useQueryClient();
  const q = useQuery({
    queryKey: netKey,
    queryFn: () => unwrap(api.GET("/system/network")),
    refetchInterval: (query) => (query.state.data?.pending || query.state.data?.waiting ? 1500 : 6000),
  });
  const v = q.data;
  const [form, setForm] = useState<NetworkForm | null>(null);
  const [applying, setApplying] = useState(false);
  useEffect(() => {
    if (v && form === null) setForm(formFrom(v.settings));
  }, [v, form]);

  const f = form ?? formFrom(undefined);
  const set = <K extends keyof NetworkForm>(k: K, val: NetworkForm[K]) => setForm({ ...f, [k]: val });
  const errors = useMemo(() => checkForm(f, v?.management ?? []), [f, v?.management]);
  const bad = Object.keys(errors).length > 0;
  const dirty = !!v && !sameSettings(f, v.settings);

  const save = useMutation({
    mutationFn: () => unwrap(api.PUT("/system/network", { body: settingsFrom(f) })),
    onSuccess: (d) => {
      qc.setQueryData(netKey, d);
      setForm(formFrom(d.settings));
    },
  });
  const apply = useMutation({
    mutationFn: () => unwrap(api.POST("/system/network/apply")),
    onSuccess: () => {
      setApplying(false);
      void qc.invalidateQueries({ queryKey: netKey });
    },
  });
  const confirm = useMutation({
    mutationFn: () => unwrap(api.POST("/system/network/confirm")),
    onSuccess: () => void qc.invalidateQueries({ queryKey: netKey }),
  });
  const revert = useMutation({
    mutationFn: () => unwrap(api.POST("/system/network/revert")),
    onSuccess: () => void qc.invalidateQueries({ queryKey: netKey }),
  });

  if (!v) return q.error ? <ErrorBox error={q.error} /> : <Spinner />;
  const risk = cutOffRisk(v.applied, settingsFrom(formFrom(v.settings)), window.location.hostname);
  const last = resultWords(v.last);
  const isL3 = f.mode === "l3";
  const ifaceOptions = v.interfaces.filter((i) => !i.management || i.name === f.iface);

  return (
    <SystemTabStack>
      <LiveCard v={v} />
      <Card>
        <CardHeader
          title="Network Settings"
          description="Management-only keeps EasyManager on its management network. L3 adds a transit interface in OSPF and a service /32, so it reaches and is reached by the cluster over the routed network."
        />
        <div className="space-y-4 px-4 pb-4">
          <Segmented<NetworkMode>
            value={f.mode}
            onChange={(m) => set("mode", m)}
            options={[
              { value: "management-only", label: "Management Only" },
              { value: "l3", label: "L3 (Routed)" },
            ]}
          />
          {isL3 && (
            <div className="grid gap-4 md:grid-cols-2">
              <Field label="Transit Interface" error={errors.iface} hint="The NIC on the OSPF transit network. The management NIC is not offered.">
                <Select value={f.iface} onChange={(e) => set("iface", e.target.value)} disabled={!write} aria-invalid={!!errors.iface}>
                  <option value="">Pick an interface</option>
                  {ifaceOptions.map((i) => (
                    <option key={i.name} value={i.name}>
                      {i.name} {i.addresses.length ? `(${i.addresses.join(", ")})` : ""}
                    </option>
                  ))}
                </Select>
              </Field>
              <Field label="Transit Address" error={errors.address} hint="With its prefix length, like 198.51.100.2/24. Also the OSPF router ID.">
                <Input className="mono" value={f.address} onChange={(e) => set("address", e.target.value)} disabled={!write} aria-invalid={!!errors.address} placeholder="198.51.100.2/24" />
              </Field>
              <Field label="Transit Gateway" error={errors.gateway} hint="The transit network's router: replies from the service /32 leave through it.">
                <Input className="mono" value={f.gateway} onChange={(e) => set("gateway", e.target.value)} disabled={!write} aria-invalid={!!errors.gateway} placeholder="198.51.100.1" />
              </Field>
              <Field label="Transit MTU" error={errors.mtu} hint="Empty leaves the interface as it is.">
                <Input className="mono" value={f.mtu} onChange={(e) => set("mtu", e.target.value)} disabled={!write} aria-invalid={!!errors.mtu} placeholder="1500" />
              </Field>
              <Field label="Service Address" error={errors.service} hint="EasyManager's /32, announced into OSPF. Outside the management and transit networks.">
                <Input className="mono" value={f.service} onChange={(e) => set("service", e.target.value)} disabled={!write} aria-invalid={!!errors.service} placeholder="203.0.113.30" />
              </Field>
              <Field label="OSPF Area" error={errors.area} hint="Broadcast network, priority 0 (never the DR).">
                <Input className="mono" value={f.area} onChange={(e) => set("area", e.target.value)} disabled={!write} aria-invalid={!!errors.area} placeholder="0.0.0.0" />
              </Field>
              <Field label="OSPF Authentication Key" error={errors.authKey} hint="MD5 key (key id 1) on the transit link: the neighbours need the same key. Empty turns authentication off; a saved key shows as stars and stays unless you change it.">
                <Input className="mono" type="password" autoComplete="off" value={f.authKey} onChange={(e) => set("authKey", e.target.value)} disabled={!write} aria-invalid={!!errors.authKey} placeholder="No authentication" />
              </Field>
              <div className="grid grid-cols-3 gap-3">
                <Field label="Hello (s)" error={errors.hello} hint="Default 10.">
                  <Input className="mono" value={f.hello} onChange={(e) => set("hello", e.target.value)} disabled={!write} aria-invalid={!!errors.hello} placeholder="10" />
                </Field>
                <Field label="Dead (s)" error={errors.dead} hint="Default 40.">
                  <Input className="mono" value={f.dead} onChange={(e) => set("dead", e.target.value)} disabled={!write} aria-invalid={!!errors.dead} placeholder="40" />
                </Field>
                <Field label="Cost" error={errors.cost} hint="Default: FRR's.">
                  <Input className="mono" value={f.cost} onChange={(e) => set("cost", e.target.value)} disabled={!write} aria-invalid={!!errors.cost} placeholder="10" />
                </Field>
              </div>
              <div className="md:col-span-2">
                <Field label="Service Networks" error={errors.networks} hint="One per line. Only /32s inside these networks are imported from OSPF; a default route, management and UE pools never are.">
                  <Textarea className="mono text-[12.5px]" rows={3} value={f.networks} onChange={(e) => set("networks", e.target.value)} disabled={!write} aria-invalid={!!errors.networks} placeholder="203.0.113.0/24" />
                </Field>
              </div>
            </div>
          )}
          <ErrorBox error={save.error ?? apply.error ?? confirm.error ?? revert.error} />
          {v.waiting && <Callout tone="warn">A request is queued but the helper has not started. Check that easymanager-network.path is enabled on the host.</Callout>}
          {risk && !dirty && v.unapplied && <Callout tone="warn" title="Could Cut You Off">{risk}</Callout>}
          <div className="flex flex-wrap items-center justify-between gap-3">
            <div className="text-[13px] text-fg-muted">
              Last Apply: <Badge tone={last.tone}>{last.text}</Badge>
              {v.last && <span className="ml-2">{fmtTime(v.last.at)}</span>}
              {v.unapplied && !dirty && <span className="ml-2 text-warn">Saved Settings Not Applied Yet</span>}
            </div>
            {write && (
              <div className="flex gap-2">
                <Button onClick={() => save.mutate()} loading={save.isPending} disabled={!dirty || bad}>
                  <Save className="size-3.5" /> Save
                </Button>
                <Button variant="primary" onClick={() => setApplying(true)} disabled={dirty || bad || !!v.pending || (!v.unapplied && v.settings.mode !== "l3")}>
                  <Play className="size-3.5" /> Apply
                </Button>
              </div>
            )}
          </div>
          {dirty && <p className="text-xs text-fg-subtle">Save the changes first: Apply uses the saved settings.</p>}
        </div>
      </Card>
      {v.last && (
        <Card>
          <CardHeader title="Last Change" description="What the root helper did most recently." />
          <dl className="divide-y divide-line/70">
            <Row k="Action">{v.last.action}</Row>
            <Row k="Result">
              <Badge tone={last.tone}>{last.text}</Badge>
              {v.last.message && <span className="ml-2 text-fg-muted">{v.last.message}</span>}
            </Row>
            {v.last.error && (
              <Row k="Error">
                <span className="text-err">{v.last.error}</span>
              </Row>
            )}
            <Row k="Files Written">{v.last.changed.length ? <span className="mono text-[12px]">{v.last.changed.join(", ")}</span> : "None"}</Row>
            {v.last.kept.length > 0 && (
              <Row k="Kept (Edited by Hand)">
                <span className="mono text-[12px]">{v.last.kept.join(", ")}</span>
                <span className="ml-2 text-fg-muted">The new version is next to each as .new.</span>
              </Row>
            )}
          </dl>
        </Card>
      )}
      <Dialog
        open={applying}
        onOpenChange={setApplying}
        title="Apply the Network?"
        description="Writes the systemd-networkd and FRR files and restarts only what changed."
        footer={
          <>
            <Button onClick={() => setApplying(false)}>Cancel</Button>
            <Button variant="primary" onClick={() => apply.mutate()} loading={apply.isPending}>
              <NetworkIcon className="size-3.5" /> Apply
            </Button>
          </>
        }
      >
        <div className="space-y-3 text-sm">
          <p>
            Afterwards you have {v.confirm_seconds} seconds to press Keep. Without it, the previous files are restored and networkd and FRR are restarted again.
          </p>
          <Callout tone={risk ? "warn" : "info"} title={risk ? "Could Cut You Off" : undefined}>
            {risk || "The management address is not touched. FRR is restarted, so the OSPF adjacency drops for a few seconds."}
          </Callout>
        </div>
      </Dialog>
      <ManagementPanel client={client} write={write} />
      {v.pending && (
        <KeepDialog v={v} fetchedAt={q.dataUpdatedAt} busy={confirm.isPending || revert.isPending} error={confirm.error ?? revert.error} onKeep={() => confirm.mutate()} onRevert={() => revert.mutate()} />
      )}
    </SystemTabStack>
  );
}

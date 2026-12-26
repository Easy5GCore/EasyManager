// System > High Availability: EasyManager as an active/standby pair. A single
// node shows Add Second Node (the form, the pre-flight checks, the pairing's
// progress) and the join code a node being added shows; a pair shows both
// nodes, the floating service /32, the routing view, Make Active (planned
// switchover), maintenance mode and Leave. Everything here is an API call
// (/ha/*); the root work is done by the helper behind it (easymanagerctl ha).
import { useEffect, useMemo, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowLeftRight, CheckCircle2, CircleDashed, KeyRound, Loader2, LogOut, Plus, Wrench, XCircle } from "lucide-react";
import { api, unwrap, type Schemas } from "@/lib/api";
import { fmtTime } from "@/lib/utils";
import { SystemTabStack } from "@/components/system/SystemTabStack";
import { Badge, Button, Callout, Card, CardHeader, Confirm, ErrorBox, Field, Input, Spinner, Table, Td, Th } from "@/components/ui";
import {
  checkPairForm,
  joinCodeWords,
  kindWords,
  nodeLabel,
  pairBody,
  pairFormFrom,
  progressWords,
  roleTone,
  roleWords,
  switchover,
  type HAProgress,
  type HAStatus,
  type PairForm,
} from "@/lib/ha";

const haKey = ["ha"];

function Row({ k, children }: { k: string; children: React.ReactNode }) {
  return (
    <div className="grid grid-cols-[14rem_1fr] gap-3 px-4 py-2 text-[13px]">
      <dt className="text-fg-muted">{k}</dt>
      <dd className="min-w-0">{children}</dd>
    </div>
  );
}

function StepIcon({ state }: { state: string }) {
  if (state === "done") return <CheckCircle2 className="size-4 text-ok" aria-label="Done" />;
  if (state === "failed") return <XCircle className="size-4 text-err" aria-label="Failed" />;
  if (state === "running") return <Loader2 className="size-4 animate-spin text-info" aria-label="Running" />;
  return <CircleDashed className="size-4 text-fg-subtle" aria-label="Waiting" />;
}

/** ProgressCard shows the last pairing, join or leave: its steps and its log. */
function ProgressCard({ p }: { p: HAProgress }) {
  const w = progressWords(p);
  return (
    <Card>
      <CardHeader title={kindWords(p.kind)} description={p.title} />
      <div className="space-y-3 px-4 pb-4">
        <p className="text-[13px]">
          <Badge tone={w.tone}>{w.text}</Badge>
          <span className="ml-2 text-fg-muted">Updated {fmtTime(p.updated)}</span>
        </p>
        <ol className="space-y-1.5 text-[13px]">
          {p.steps.map((s, i) => (
            <li key={s.name} className="flex items-start gap-2">
              <span className="mt-0.5">
                <StepIcon state={s.state} />
              </span>
              <span>
                <span className="text-fg-muted">{i + 1}. </span>
                {s.name}
                {s.disrupts && s.state !== "done" && <span className="ml-2 text-xs text-fg-subtle">Interrupts: {s.disrupts}</span>}
                {s.error && <span className="ml-2 text-err">{s.error}</span>}
              </span>
            </li>
          ))}
        </ol>
        {p.error && <Callout tone="err">{p.error}</Callout>}
        <details>
          <summary className="cursor-pointer text-xs text-fg-muted">Step Log</summary>
          <pre className="mono mt-2 max-h-72 overflow-auto rounded-md bg-surface-3 p-3 text-[12px] leading-relaxed">{p.log.join("\n")}</pre>
        </details>
      </div>
    </Card>
  );
}

/** JoinCodeCard is the node being added: it shows a one-time join code. */
function JoinCodeCard({ s, write }: { s: HAStatus; write: boolean }) {
  const qc = useQueryClient();
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const t = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(t);
  }, []);
  const [shown, setShown] = useState<Schemas["HAJoinCode"] | null>(null);
  const make = useMutation({
    mutationFn: () => unwrap(api.POST("/ha/join/code")),
    onSuccess: (d) => {
      setShown(d);
      void qc.invalidateQueries({ queryKey: haKey });
    },
  });
  const revoke = useMutation({
    mutationFn: () => unwrap(api.DELETE("/ha/join/code")),
    onSuccess: () => {
      setShown(null);
      void qc.invalidateQueries({ queryKey: haKey });
    },
  });
  const w = joinCodeWords(s.join_code, now);
  return (
    <Card>
      <CardHeader
        title="Use This Node as the Second Node"
        description="Do this on the node that is being added. It makes a one-time code, valid 15 minutes: enter it, with this node's management address, on the node that is already running."
      />
      <div className="space-y-3 px-4 pb-4">
        {shown && (
          <div className="rounded-md border border-line bg-surface-3 p-3">
            <div className="text-xs text-fg-muted">Join Code (Shown Once)</div>
            <div className="mono mt-1 select-all text-xl font-semibold tracking-wider" data-testid="join-code">
              {shown.code}
            </div>
            <div className="mt-2 text-xs text-fg-muted">
              Certificate: <span className="mono">{shown.fingerprint}</span>
            </div>
          </div>
        )}
        <p className="text-[13px]">
          <Badge tone={w.tone}>{w.text}</Badge>
          {s.join_code.attempts > 0 && <span className="ml-2 text-warn">{s.join_code.attempts} Wrong Attempt(s): Five Burn the Code</span>}
        </p>
        <ErrorBox error={make.error ?? revoke.error} />
        {write && (
          <div className="flex gap-2">
            <Button onClick={() => make.mutate()} loading={make.isPending}>
              <KeyRound className="size-3.5" /> Make Join Code
            </Button>
            <Button onClick={() => revoke.mutate()} loading={revoke.isPending} disabled={!s.join_code.active}>
              Revoke
            </Button>
          </div>
        )}
      </div>
    </Card>
  );
}

/** AddNodeCard is the node that is running: the form, the checks and the start. */
function AddNodeCard({ s, write }: { s: HAStatus; write: boolean }) {
  const qc = useQueryClient();
  const [form, setForm] = useState<PairForm | null>(null);
  const [confirm, setConfirm] = useState(false);
  useEffect(() => {
    if (s.defaults && form === null) setForm(pairFormFrom(s.defaults));
  }, [s.defaults, form]);
  const f = form ?? pairFormFrom(s.defaults);
  const set = (k: keyof PairForm, v: string) => setForm({ ...f, [k]: v });
  const errors = useMemo(() => checkPairForm(f, s.defaults), [f, s.defaults]);
  const bad = Object.keys(errors).length > 0;
  const check = useMutation({ mutationFn: () => unwrap(api.POST("/ha/pair/check", { body: pairBody(f) })) });
  const start = useMutation({
    mutationFn: () => unwrap(api.POST("/ha/pair", { body: pairBody(f) })),
    onSuccess: () => {
      setConfirm(false);
      void qc.invalidateQueries({ queryKey: haKey });
    },
  });
  const running = s.progress?.state === "running" || s.waiting;
  const text = (k: keyof PairForm, label: string, hint: string, placeholder: string) => (
    <Field label={label} error={errors[k]} hint={hint}>
      <Input className="mono" value={f[k]} onChange={(e) => set(k, e.target.value)} disabled={!write || running} aria-invalid={!!errors[k]} placeholder={placeholder} />
    </Field>
  );
  const l3 = s.defaults?.l3 ?? false;
  return (
    <Card>
      <CardHeader
        title="Add Second Node"
        description="Install EasyManager on a second host with install.sh --join: it prints a join code. Enter it here; this node keeps serving and becomes node A, the new node joins as the standby and is seeded."
      />
      <div className="space-y-4 px-4 pb-4">
        {!l3 && (
          <Callout tone="warn" title="The L3 Network Comes First">
            A pair decides who is active from its OSPF database and floats the service /32. Set up the L3 network under System &gt; Network first.
          </Callout>
        )}
        <div className="grid gap-4 md:grid-cols-2">
          {text("peerAddress", "New Node: Management Address", "The address of its web UI (the installer printed it).", "192.0.2.21")}
          <Field label="Join Code" error={errors.code} hint="Shown by the installer of the new node; it works once, for 15 minutes.">
            <Input className="mono" value={f.code} onChange={(e) => set("code", e.target.value)} disabled={!write || running} aria-invalid={!!errors.code} placeholder="ABCDE-FGHIJ-KLMNO-PQRST" autoComplete="off" />
          </Field>
          {text("ownLoopback", "This Node: Loopback", "This node's own /32 on loop0, announced into OSPF. Not the service /32.", "203.0.113.31")}
          {text("peerLoopback", "New Node: Loopback", "The new node's own /32 on loop0.", "203.0.113.32")}
          {text("peerTransit", "New Node: Transit Address", `Its address on the transit network${s.defaults?.transit_network ? ` (${s.defaults.transit_network})` : ""}; also its OSPF router ID.`, "198.51.100.3")}
          {text("upstream", "Upstream Router ID", "The OSPF router the pair attaches to: an adjacency in state Full on the transit.", "198.51.100.1")}
          {text("ownTransit", "This Node: Transit Address", "Its own address; the service /32 floats, this one stays.", "198.51.100.2")}
          {text("ownManagement", "This Node: Management Address", "Where the other node reaches this one's web UI.", "192.0.2.20")}
          {text("ownLink", "This Node: Pair-Link Address", "Inside the WireGuard tunnel between the nodes (ha0); never announced.", "169.254.59.1")}
          {text("peerLink", "New Node: Pair-Link Address", "Inside the same tunnel.", "169.254.59.2")}
        </div>
        {check.data && (
          <ul className="space-y-1 text-[13px]" aria-label="Checks">
            {check.data.map((c) => (
              <li key={c.name} className="flex items-start gap-2">
                {c.ok ? <CheckCircle2 className="mt-0.5 size-4 text-ok" /> : <XCircle className="mt-0.5 size-4 text-err" />}
                <span>
                  {c.name}
                  {c.detail && <span className={c.ok ? "ml-2 text-fg-muted" : "ml-2 text-err"}>{c.detail}</span>}
                </span>
              </li>
            ))}
          </ul>
        )}
        <ErrorBox error={check.error ?? start.error} />
        {running && <Callout tone="info">A pairing is running: follow it below.</Callout>}
        {write && (
          <div className="flex justify-end gap-2">
            <Button onClick={() => check.mutate()} loading={check.isPending} disabled={bad || running}>
              Check
            </Button>
            <Button variant="primary" onClick={() => setConfirm(true)} disabled={bad || running || !l3}>
              <Plus className="size-3.5" /> Add Second Node
            </Button>
          </div>
        )}
      </div>
      <Confirm open={confirm} onOpenChange={setConfirm} title="Add the Second Node?" confirmLabel="Add Second Node" onConfirm={() => start.mutate()} loading={start.isPending}>
        <ul className="list-disc space-y-1 pl-5 text-[13px]">
          <li>This node keeps serving and becomes node A of the pair.</li>
          <li>The transit link and OSPF restart once; the service /32 stays on this node.</li>
          <li>MariaDB restarts once, with its binary log for replication (a few seconds).</li>
          <li>The new node gets the pair key, the encryption key and the database passwords, sealed with the join code, and is seeded from this node.</li>
        </ul>
      </Confirm>
    </Card>
  );
}

/** PairCards are the pair's page: its nodes, the floating address and the controls. */
function PairCards({ s, write, control }: { s: HAStatus; write: boolean; control: boolean }) {
  const qc = useQueryClient();
  const [leave, setLeave] = useState(false);
  const [typed, setTyped] = useState("");
  const [force, setForce] = useState(false);
  const sw = switchover(s);
  const switchNow = useMutation({
    mutationFn: () => unwrap(api.POST("/ha/switchover")),
    onSettled: () => void qc.invalidateQueries({ queryKey: haKey }),
  });
  const maint = useMutation({
    mutationFn: (on: boolean) => unwrap(api.POST("/ha/maintenance", { body: { on } })),
    onSettled: () => void qc.invalidateQueries({ queryKey: haKey }),
  });
  const doLeave = useMutation({
    mutationFn: () => unwrap(api.POST("/ha/leave", { body: { confirm: typed, force } })),
    onSuccess: () => {
      setLeave(false);
      setTyped("");
      void qc.invalidateQueries({ queryKey: haKey });
    },
  });
  const self = s.nodes.find((n) => n.self);
  return (
    <>
      <Card>
        <CardHeader title="The Pair" description="Both nodes of EasyManager. The active node serves the web UI and the API on the service /32; the standby follows its data and takes over by itself." />
        <dl className="divide-y divide-line/70">
          <Row k="This Node">
            {self && <span className="mr-2">{nodeLabel(self)}</span>}
            <Badge tone={roleTone(s.role)}>{roleWords(s.role)}</Badge>
            {!s.fresh && <Badge tone="warn" className="ml-2">Controller Status Is Stale</Badge>}
            {s.maintenance && <Badge tone="warn" className="ml-2">Maintenance Mode</Badge>}
            {s.isolated && <Badge tone="err" className="ml-2">Isolated</Badge>}
          </Row>
          <Row k="Service /32 (Floats)">{s.service ? <span className="mono">{s.service}</span> : "—"}</Row>
          <Row k="Term">{s.term}</Row>
          <Row k="Upstream Router">
            {s.upstream ? <span className="mono mr-2">{s.upstream}</span> : null}
            <Badge tone={s.attached ? "ok" : "err"}>{s.attached ? "Attached" : "Not Attached"}</Badge>
            {s.foreign.length > 0 && <span className="ml-2 text-err">Another router announces the service /32: {s.foreign.join(", ")}</span>}
          </Row>
          {s.detail && <Row k="Doing">{s.detail}</Row>}
          {s.unseeded && (
            <Row k="Data">
              <Badge tone="warn">Waiting for the First Seed From the Active Node</Badge>
            </Row>
          )}
          {!s.eligible && s.role !== "active" && s.not_eligible && <Row k="Not Eligible to Take Over">{s.not_eligible}</Row>}
        </dl>
        <Table>
          <thead>
            <tr>
              <Th>Node</Th>
              <Th>Role</Th>
              <Th>Management</Th>
              <Th>Transit (Router ID)</Th>
              <Th>Loopback</Th>
              <Th>Pair Link</Th>
            </tr>
          </thead>
          <tbody>
            {s.nodes.map((n) => (
              <tr key={n.id}>
                <Td>{nodeLabel(n)}{n.self && <span className="ml-2 text-xs text-fg-muted">This Node</span>}</Td>
                <Td>
                  <Badge tone={roleTone(n.role)}>{roleWords(n.role)}</Badge>
                </Td>
                <Td className="mono">{n.management}</Td>
                <Td className="mono">{n.transit}</Td>
                <Td className="mono">{n.loopback}</Td>
                <Td className="mono">{n.link}</Td>
              </tr>
            ))}
          </tbody>
        </Table>
        {s.alerts.length > 0 && (
          <Callout tone="warn" className="m-4">
            {s.alerts.join(" · ")}
          </Callout>
        )}
        <div className="space-y-3 px-4 py-4">
          <ErrorBox error={switchNow.error ?? maint.error ?? doLeave.error} />
          <div className="flex flex-wrap items-center gap-2">
            {control && (
              <Button variant="primary" onClick={() => switchNow.mutate()} loading={switchNow.isPending} disabled={!sw.allowed} title={sw.why}>
                <ArrowLeftRight className="size-3.5" /> Make Active: {s.nodes.find((n) => !n.self) ? nodeLabel(s.nodes.find((n) => !n.self)!) : "Other Node"}
              </Button>
            )}
            {control && (
              <Button onClick={() => maint.mutate(!s.maintenance)} loading={maint.isPending}>
                <Wrench className="size-3.5" /> {s.maintenance ? "Turn Maintenance Mode Off" : "Turn Maintenance Mode On"}
              </Button>
            )}
            {write && (
              <Button variant="danger" onClick={() => setLeave(true)}>
                <LogOut className="size-3.5" /> Leave the Pair
              </Button>
            )}
          </div>
          {!sw.allowed && control && <p className="text-xs text-fg-subtle">Make Active: {sw.why}</p>}
        </div>
      </Card>
      <Confirm open={leave} onOpenChange={setLeave} title="Leave the Pair?" danger confirmLabel="Leave the Pair" confirmDisabled={typed !== "LEAVE"} onConfirm={() => doLeave.mutate()} loading={doLeave.isPending}>
        <div className="space-y-3">
          <p>
            This node becomes a single node: it keeps its data and takes the service /32 for itself. The other node must be powered off first; two single nodes would both announce the service /32.
          </p>
          <Field label="Type LEAVE to Confirm">
            <Input value={typed} onChange={(e) => setTyped(e.target.value)} aria-label="Confirmation" autoComplete="off" />
          </Field>
          <label className="flex items-center gap-2 text-[13px]">
            <input type="checkbox" checked={force} onChange={(e) => setForce(e.target.checked)} /> The other node is still heard: leave anyway
          </label>
        </div>
      </Confirm>
    </>
  );
}

export function HATab({ write, control }: { write: boolean; control: boolean }) {
  const q = useQuery({
    queryKey: haKey,
    queryFn: () => unwrap(api.GET("/ha/status")),
    refetchInterval: (query) => (query.state.data?.progress?.state === "running" || query.state.data?.waiting ? 1500 : 5000),
  });
  const s = q.data;
  if (!s) return q.error ? <ErrorBox error={q.error} /> : <Spinner />;
  return (
    <SystemTabStack>
      {s.paired ? <PairCards s={s} write={write} control={control} /> : (
        <>
          <AddNodeCard s={s} write={write} />
          <JoinCodeCard s={s} write={write} />
        </>
      )}
      {s.progress && <ProgressCard p={s.progress} />}
    </SystemTabStack>
  );
}

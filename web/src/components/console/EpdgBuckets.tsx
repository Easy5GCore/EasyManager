// The ePDG Buckets page: the pair's mode, each node's serving card, the balance bar, the buckets table with its row
// actions, the page actions (Drain, Undrain, Hand Back Now, Rebalance Now, Restart ePDG) and the Switch Mode job. All of
// it is live (the websocket topic status:epdg-buckets, at most 2 s old) and goes through EasyManager's typed API
// (/epdg/buckets/*, /epdg/mode, /epdg/restart), each action audited. An active-standby pair shows its mode and the way
// into dual-active mode, nothing more.
import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { ArrowRightLeft, Layers, Power, RotateCcw, Scale, ShieldAlert } from "lucide-react";
import { api, errorMessage, unwrap } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { CLUSTER_CONTROL } from "@/lib/permissions";
import { ageWords } from "@/lib/cluster";
import {
  FORCE_WORD, answerWords, balance, forceReady, isDual, lastMoveWords, modeOffer, modeOutcome, controllerWords, modeSteps, modeWord, pairModeWarning, nodeActionOffer, nodeWord, normModeView, otherNode,
  pairActionOffer, rollbackText, rowMoveOffer, serveWord, stateView, type Bucket, type BucketsLive, type Letter, type ModeView,
  CALLS_24H_HINT, CALLS_NOW_HINT,
} from "@/lib/epdgbuckets";
import { deviationView, shareWords } from "@/lib/epdgbalance";
import { useEpdgBuckets } from "@/lib/epdgbucketslive";
import { useNow } from "@/components/cluster/useCluster";
import { Badge, Button, Callout, Card, CardHeader, Dialog, Empty, ErrorBox, Field, Input, PageActionBar, Spinner, Table, Td, Th, Tip } from "@/components/ui";
import { JobSteps, JobSummary, useJob } from "@/components/config/JobProgress";

type Kind = "move" | "drain" | "undrain" | "handback" | "rebalance" | "restart";
interface Ask {
  kind: Kind;
  address?: string;
  to?: string;
  node?: string;
}

const KIND_TITLE: Record<Kind, string> = { move: "Move Bucket", drain: "Drain Node", undrain: "Undrain Node", handback: "Hand Back Now", rebalance: "Rebalance Now", restart: "Restart ePDG" };

function askWords(a: Ask): string {
  switch (a.kind) {
    case "move":
      return `Move bucket ${a.address} to ${nodeWord(a.to ?? "")}. Only a bucket without calls moves; the phones on it reconnect within seconds.`;
    case "drain":
      return `Move every bucket of ${nodeWord(a.node ?? "")} to ${nodeWord(otherNode(a.node ?? "a"))}. The node keeps serving but takes no bucket until it is undrained.`;
    case "undrain":
      return `${nodeWord(a.node ?? "")} may take buckets again; its preferred buckets come back after the hold-down time.`;
    case "handback":
      return "Move every bucket that is away from its preferred node back to it now, call-free, without waiting for the hold-down time.";
    case "rebalance":
      return "Rebalance the buckets between the nodes. Until the kit balances by load this is the same as Hand Back Now.";
    case "restart":
      return a.node === "both"
        ? "Restart the ePDG on both nodes, one after the other: each node's buckets move to the other node first, the ePDG restarts, and the buckets come back."
        : `Restart the ePDG on ${nodeWord(a.node ?? "")}: its buckets move to the other node first, then the ePDG restarts and the buckets come back. In active-standby mode this is today's restart.`;
  }
}

async function callAction(a: Ask, force: boolean, confirmText: string) {
  const f = force ? { force: true, confirm_text: confirmText } : {};
  switch (a.kind) {
    case "move":
      return unwrap(api.POST("/epdg/buckets/move", { body: { address: a.address, to: a.to as Letter, ...f } }));
    case "drain":
      return unwrap(api.POST("/epdg/buckets/drain", { body: { node: a.node as Letter, ...f } }));
    case "undrain":
      return unwrap(api.POST("/epdg/buckets/undrain", { body: { node: a.node as Letter } }));
    case "handback":
      return unwrap(api.POST("/epdg/buckets/handback", { body: {} }));
    case "rebalance":
      return unwrap(api.POST("/epdg/buckets/rebalance", { body: {} }));
    case "restart":
      return unwrap(api.POST("/epdg/restart", { body: { node: a.node as Letter | "both", ...f } }));
  }
}

const modeKey = ["epdg-mode"];

/** BucketsPage is /c/epdg/buckets. */
export function BucketsPage() {
  const can = useCan()(CLUSTER_CONTROL);
  const now = useNow();
  const live = useEpdgBuckets();
  const modeQ = useQuery({ queryKey: modeKey, queryFn: async (): Promise<ModeView> => normModeView(await unwrap(api.GET("/epdg/mode"))), refetchInterval: 5000, retry: false });
  const [ask, setAsk] = useState<Ask | null>(null);
  const [switching, setSwitching] = useState(false);
  const d: BucketsLive | undefined = live.data;
  const s = d?.epdg;
  const busy = !!modeQ.data?.running_job;
  const bal = balance(s?.buckets ?? []);
  if (live.isLoading) return <Spinner className="m-6" />;
  return (
    <div className="space-y-4" data-testid="epdg-buckets">
      <ErrorBox error={live.error ?? undefined} />
      {d && !d.supported && (
        <Card>
          <Empty icon={<Layers className="size-6" />} title="No Buckets On This Kit">
            The ePDG nodes' kit has no SWu address buckets, so the pair runs active-standby only. Upgrade the pair to a kit with buckets (Upgrade page) to switch it to dual-active mode.
          </Empty>
        </Card>
      )}
      {d?.supported && s && (
        <>
          <ModeCard d={d} offer={modeOffer(modeQ.data, can)} onSwitch={() => setSwitching(true)} modeView={modeQ.data} />
          {isDual(s) ? (
            <>
              <div className="grid gap-4 md:grid-cols-2">
                {(["a", "b"] as Letter[]).map((l) => (
                  <NodeCard key={l} l={l} d={d} />
                ))}
              </div>
              <Card>
                <CardHeader title={<span className="flex items-center gap-2">Balance <Badge tone={bal.tone}>{bal.word}</Badge></span>} description="Each bucket sits on its preferred node when the pair is balanced; a bucket with a call stays where it is until the call ends." />
                <BalanceBar bal={bal} />
              </Card>
              {s.balance && <PairBalance s={s} />}
              <Card>
                <CardHeader title="Buckets" description="One SWu address each. The holder announces the address into OSPF; a phone reaches the ePDG through whichever address DNS gave it." />
                <BucketsTable s={s} now={now} can={can} busy={busy} onMove={(b) => setAsk({ kind: "move", address: b.address, to: otherNode(b.holder) })} />
              </Card>
              {d.alerts.length > 0 && (
                <Callout tone="warn" title="Bucket Alerts">
                  {d.alerts.join(" ")}
                </Callout>
              )}
            </>
          ) : (
            <Callout tone="info" title="Active-Standby">
              One node serves all tunnels and the other waits to take over. Dual-Active mode splits the SWu addresses into buckets so both nodes serve; switch with the button above. Nothing changes until you do.
            </Callout>
          )}
          <PageActionBar>
            {(["a", "b"] as Letter[]).map((l) => (
              <ActionButton key={`dr${l}`} icon={<ArrowRightLeft className="size-4" />} label={`Drain ${nodeWord(l)}`} offer={nodeActionOffer(s, "drain", l, can, busy)} onClick={() => setAsk({ kind: "drain", node: l })} />
            ))}
            {(["a", "b"] as Letter[]).map((l) => (
              <ActionButton key={`un${l}`} label={`Undrain ${nodeWord(l)}`} offer={nodeActionOffer(s, "undrain", l, can, busy)} onClick={() => setAsk({ kind: "undrain", node: l })} />
            ))}
            <ActionButton icon={<RotateCcw className="size-4" />} label="Hand Back Now" offer={pairActionOffer(s, can, busy)} onClick={() => setAsk({ kind: "handback" })} />
            <ActionButton icon={<Scale className="size-4" />} label="Rebalance Now" offer={pairActionOffer(s, can, busy)} onClick={() => setAsk({ kind: "rebalance" })} />
            <ActionButton icon={<Power className="size-4" />} label="Restart ePDG" offer={nodeActionOffer(s, "restart", "a", can, busy)} onClick={() => setAsk({ kind: "restart", node: "both" })} />
          </PageActionBar>
        </>
      )}
      {ask && <ActionDialog ask={ask} onClose={() => setAsk(null)} />}
      {switching && <SwitchModeDialog view={modeQ.data} can={can} onClose={() => setSwitching(false)} />}
    </div>
  );
}

function ActionButton({ label, icon, offer, onClick }: { label: string; icon?: React.ReactNode; offer: { can: boolean; why: string }; onClick: () => void }) {
  const b = (
    <Button disabled={!offer.can} onClick={onClick}>
      {icon} {label}
    </Button>
  );
  return offer.can ? b : <Tip content={offer.why}><span>{b}</span></Tip>;
}

function ModeCard({ d, offer, onSwitch, modeView }: { d: BucketsLive; offer: { can: boolean; why: string; target: string }; onSwitch: () => void; modeView?: ModeView }) {
  const warn = pairModeWarning(modeView);
  const s = d.epdg;
  return (
    <Card>
      <CardHeader
        title={
          <span className="flex flex-wrap items-center gap-2">
            Mode: {modeWord(s.mode)}
            <Badge tone={isDual(s) ? "ok" : "info"}>{isDual(s) ? "Both Nodes Serve" : "One Node Serves"}</Badge>
          </span>
        }
        description={`Control Role (AAA): ${s.control_active ? nodeWord(s.control_active) : "Not Known"}`}
        actions={
          <ActionButton icon={<ShieldAlert className="size-4" />} label="Switch Mode" offer={offer} onClick={onSwitch} />
        }
      />
      {modeView && modeView.nodes.length > 0 && (
        <p className="px-4 pb-3 text-[13px] text-fg-muted" data-testid="controllers">
          HA Controller: {modeView.nodes.map((n, i) => (
            <span key={n.node} className={n.controller_stale ? "text-warn" : ""}>{i > 0 ? ", " : ""}{controllerWords(n)}</span>
          ))}
        </p>
      )}
      {warn && <div className="px-4 pb-3"><Callout tone="warn" title="Pair Mode: Mixed">{warn}</Callout></div>}
    </Card>
  );
}

function NodeCard({ l, d }: { l: Letter; d: BucketsLive }) {
  const sv = d.epdg.serving[l];
  const w = serveWord(sv);
  const control = d.epdg.control_active === l;
  const hd = d.hold_down_until[Object.keys(d.hold_down_until)[0] ?? ""];
  return (
    <Card data-node={l}>
      <CardHeader
        title={
          <span className="flex flex-wrap items-center gap-2">
            {nodeWord(l)}
            <Badge tone={w.tone}>{w.word}</Badge>
            {control && <Badge tone="ok">Active (Control)</Badge>}
            {!control && d.epdg.control_active && <Badge tone="info">Standby (Control)</Badge>}
          </span>
        }
      />
      <dl className="grid grid-cols-2 gap-x-6 gap-y-2 px-4 py-3 text-[13px]">
        <Stat k="Ready" v={sv?.ready ? "Yes" : "No"} tone={sv?.ready ? "ok" : "err"} />
        <Stat k="Weight" v={String(sv?.weight ?? 0)} />
        <Stat k="Target Share" v={`${Math.round(sv?.target_share ?? 0)}%`} />
        <Stat k="Actual Share" v={`${Math.round(sv?.actual_share ?? 0)}%`} tone={Math.abs((sv?.target_share ?? 0) - (sv?.actual_share ?? 0)) >= 25 ? "warn" : undefined} />
        <Stat k="Sessions" v={String(sv?.sessions ?? 0)} />
        <Stat k="Calls Now" v={String(sv?.calls ?? 0)} hint={CALLS_NOW_HINT} />
        <Stat k="Calls (Last 24 h)" v={String(sv?.calls_24h ?? 0)} hint={CALLS_24H_HINT} />
        <Stat k="Held" v={`${sv?.held ?? 0} ${sv?.held === 1 ? "Bucket" : "Buckets"}`} />
        <Stat k="Draining" v={sv?.draining ? "Yes" : "No"} tone={sv?.draining ? "warn" : undefined} />
        {hd && <Stat k="Hold-Down Until" v={ageWords(hd, Date.now()) || hd} />}
      </dl>
    </Card>
  );
}

function PairBalance({ s }: { s: NonNullable<BucketsLive["epdg"]> }) {
  const b = s.balance!;
  const dv = deviationView(b.deviation_pct);
  const row = (label: string, t: number, a: number, color: string) => (
    <div className="space-y-1">
      <div className="flex justify-between text-[13px]"><span>{label}</span><span className="mono text-fg-muted">{shareWords(t, a)}</span></div>
      <div className="relative h-2.5 w-full rounded-full bg-surface-3" role="img" aria-label={`${label}: ${shareWords(t, a)}`}>
        <div className={`h-full rounded-full ${color}`} style={{ width: `${Math.min(100, a)}%` }} />
        <div className="absolute inset-y-[-3px] w-0.5 bg-fg" style={{ left: `${Math.min(100, t)}%` }} title="Target" />
      </div>
    </div>
  );
  return (
    <Card data-testid="pair-balance">
      <CardHeader title={<span className="flex items-center gap-2">Session Balance <Badge tone={dv.tone}>{dv.word}</Badge></span>} description="The share of the sessions each node serves against the share its weight asks for (the mark). Weights act when phones attach; change them on the Load Balancing page." />
      <div className="space-y-3 px-4 py-3">
        {row("Node A", b.target.a ?? 0, b.actual.a ?? 0, "bg-accent")}
        {row("Node B", b.target.b ?? 0, b.actual.b ?? 0, "bg-info")}
      </div>
    </Card>
  );
}

function Stat({ k, v, tone, hint }: { k: string; v: string; tone?: "ok" | "warn" | "err"; hint?: string }) {
  const c = tone === "ok" ? "text-ok" : tone === "warn" ? "text-warn" : tone === "err" ? "text-err" : "";
  return (
    <div className="flex items-baseline justify-between gap-2" title={hint}>
      <dt className="text-fg-muted">{k}</dt>
      <dd className={`mono ${c}`}>{v}</dd>
    </div>
  );
}

function BalanceBar({ bal }: { bal: ReturnType<typeof balance> }) {
  const none = bal.total ? 100 - bal.pctA - bal.pctB : 0;
  return (
    <div className="space-y-2 px-4 py-3">
      <div className="flex h-3 w-full overflow-hidden rounded-full bg-surface-3" role="img" aria-label={`Node A holds ${bal.a} buckets, Node B holds ${bal.b}${bal.none ? `, ${bal.none} have no holder` : ""}`}>
        <div className="bg-accent" style={{ width: `${bal.pctA}%` }} />
        <div className="bg-info" style={{ width: `${bal.pctB}%` }} />
        {none > 0 && <div className="bg-err" style={{ width: `${none}%` }} />}
      </div>
      <div className="flex flex-wrap gap-x-5 gap-y-1 text-xs text-fg-muted">
        <span><span className="mr-1 inline-block size-2 rounded-full bg-accent" />Node A: {bal.a}</span>
        <span><span className="mr-1 inline-block size-2 rounded-full bg-info" />Node B: {bal.b}</span>
        {bal.none > 0 && <span className="text-err"><span className="mr-1 inline-block size-2 rounded-full bg-err" />Without a Holder: {bal.none}</span>}
      </div>
    </div>
  );
}

function BucketsTable({ s, now, can, busy, onMove }: { s: NonNullable<BucketsLive["epdg"]>; now: number; can: boolean; busy: boolean; onMove: (b: Bucket) => void }) {
  return (
    <Table>
      <thead>
        <tr>
          <Th>Address</Th>
          <Th>Preferred</Th>
          <Th>Holder</Th>
          <Th>State</Th>
          <Th>Sessions</Th>
          <Th title={CALLS_NOW_HINT}>Calls Now</Th>
          <Th title={CALLS_24H_HINT}>Calls (Last 24 h)</Th>
          <Th>Last Move</Th>
          <Th>Actions</Th>
        </tr>
      </thead>
      <tbody>
        {s.buckets.map((b) => {
          const st = stateView(b.state);
          const offer = rowMoveOffer(s, b, can, busy);
          return (
            <tr key={b.address} data-bucket={b.address}>
              <Td className="mono">{b.address}</Td>
              <Td>{nodeWord(b.preferred)}</Td>
              <Td>
                {b.holder ? nodeWord(b.holder) : <Badge tone="err">None</Badge>}
                {b.holder && b.holder !== b.preferred && <span className="ml-1 text-xs text-warn">Away</span>}
              </Td>
              <Td><Badge tone={st.tone}>{st.word}</Badge></Td>
              <Td className="mono">{b.sessions}</Td>
              <Td className="mono">{b.calls}</Td>
              <Td className="mono">{b.calls_24h}</Td>
              <Td className="text-fg-muted">{lastMoveWords(b.last_move, now, ageWords)}</Td>
              <Td>
                <ActionButton label={b.holder ? `Move To ${nodeWord(otherNode(b.holder))}` : "Move"} offer={offer} onClick={() => onMove(b)} />
              </Td>
            </tr>
          );
        })}
      </tbody>
    </Table>
  );
}

function ActionDialog({ ask, onClose }: { ask: Ask; onClose: () => void }) {
  const qc = useQueryClient();
  const [force, setForce] = useState(false);
  const [typed, setTyped] = useState("");
  const forcible = ask.kind === "move" || ask.kind === "drain" || ask.kind === "restart";
  const [node, setNode] = useState(ask.node ?? "");
  const run = useMutation({
    mutationFn: () => callAction({ ...ask, node: ask.kind === "restart" ? node : ask.node }, force, typed),
    onSuccess: (r) => {
      const w = answerWords(r);
      (w.tone === "ok" ? toast.success : w.tone === "warn" ? toast.warning : toast.error)(`${KIND_TITLE[ask.kind]}: ${w.text}`);
      void qc.invalidateQueries({ queryKey: ["epdg-live", "buckets"] });
      onClose();
    },
  });
  return (
    <Dialog
      open
      onOpenChange={(o) => !o && onClose()}
      title={KIND_TITLE[ask.kind]}
      footer={
        <>
          <Button onClick={onClose}>Cancel</Button>
          <Button variant={force ? "danger" : "primary"} loading={run.isPending} disabled={force && !forceReady(typed)} onClick={() => run.mutate()}>
            {force ? `${KIND_TITLE[ask.kind]} (Force)` : KIND_TITLE[ask.kind]}
          </Button>
        </>
      }
    >
      <div className="space-y-3 text-sm">
        <p>{askWords({ ...ask, node: ask.kind === "restart" ? node : ask.node })}</p>
        {ask.kind === "restart" && (
          <Field label="Node">
            <div className="flex gap-2">
              {["a", "b", "both"].map((n) => (
                <Button key={n} variant={node === n ? "primary" : "secondary"} onClick={() => setNode(n)}>
                  {n === "both" ? "Both Nodes" : nodeWord(n)}
                </Button>
              ))}
            </div>
          </Field>
        )}
        {forcible && (
          <div className="rounded-md border border-line p-3">
            <label className="flex items-start gap-2">
              <input type="checkbox" className="mt-0.5" checked={force} onChange={(e) => { setForce(e.target.checked); setTyped(""); }} />
              <span>Force: move even when calls are active. The calls on the bucket are dropped.</span>
            </label>
            {force && (
              <div className="mt-3">
                <Field label={`Type ${FORCE_WORD} to confirm`}>
                  <Input className="mono" value={typed} onChange={(e) => setTyped(e.target.value)} placeholder={FORCE_WORD} autoFocus />
                </Field>
              </div>
            )}
          </div>
        )}
        <ErrorBox error={run.error ? errorMessage(run.error) : undefined} />
      </div>
    </Dialog>
  );
}

function SwitchModeDialog({ view, can, onClose }: { view: ModeView | undefined; can: boolean; onClose: () => void }) {
  const qc = useQueryClient();
  const offer = modeOffer(view, can);
  const [noCore, setNoCore] = useState(false);
  const [ackRisks, setAckRisks] = useState(false);
  const [understood, setUnderstood] = useState(false);
  const [wait, setWait] = useState("300");
  const [jobId, setJobId] = useState<number | undefined>();
  const id = jobId ?? view?.running_job;
  const job = useJob(id || undefined);
  const start = useMutation({
    mutationFn: () =>
      unwrap(api.POST("/epdg/mode", { body: { mode: offer.target as "dual-active" | "active-standby", confirm: true, no_core: noCore, acknowledge_core_risks: ackRisks, dns_wait_seconds: Math.max(0, Math.min(3600, Number(wait) || 0)) } })),
    onSuccess: (r) => {
      setJobId(r.job_id);
      void qc.invalidateQueries({ queryKey: modeKey });
    },
  });
  const out = job.data ? modeOutcome(job.data.status, job.data.error ?? undefined, offer.target) : null;
  const done = !!job.data?.finished_at;
  return (
    <Dialog
      open
      wide
      onOpenChange={(o) => !o && onClose()}
      title={`Switch Mode To ${modeWord(offer.target)}`}
      description="One EasyManager job drives both nodes and the core plan, step by step."
      footer={
        <>
          <Button onClick={onClose}>{id ? "Close" : "Cancel"}</Button>
          {!id && (
            <Button variant="primary" loading={start.isPending} disabled={!offer.can || !understood} onClick={() => start.mutate()}>
              Switch To {modeWord(offer.target)}
            </Button>
          )}
        </>
      }
    >
      <div className="space-y-4 text-sm">
        <div>
          <div className="mb-1 font-medium">Preflight</div>
          <Table>
            <thead>
              <tr>
                <Th>Node</Th>
                <Th>Kit With Buckets</Th>
                <Th>Mode</Th>
                <Th>Control Role</Th>
                <Th>Healthy</Th>
                <Th>Bucket Addresses</Th>
              </tr>
            </thead>
            <tbody>
              {(view?.nodes ?? []).map((n) => (
                <tr key={n.node}>
                  <Td>{nodeWord(n.node)}</Td>
                  <Td><Badge tone={n.supported ? "ok" : "err"}>{n.supported ? "Yes" : "No"}</Badge></Td>
                  <Td>{modeWord(n.mode)}</Td>
                  <Td>{n.role || "—"}</Td>
                  <Td><Badge tone={n.healthy ? "ok" : "err"}>{n.healthy ? "Yes" : "No"}</Badge></Td>
                  <Td className="mono">{n.swu_buckets ? n.swu_buckets.split(/\s+/).length : 0} Set</Td>
                </tr>
              ))}
            </tbody>
          </Table>
          {view && view.buckets.length > 0 && <p className="mt-1 text-xs text-fg-muted">Buckets: <span className="mono">{view.buckets.join(" ")}</span></p>}
          {!offer.can && !id && <Callout tone="err" className="mt-2" title="Cannot Switch Now">{offer.why}</Callout>}
        </div>
        {!id && (
          <>
            <div>
              <div className="mb-1 font-medium">Steps</div>
              <ol className="list-decimal space-y-0.5 pl-5">
                {modeSteps(offer.target, noCore).map((t) => <li key={t}>{t}</li>)}
              </ol>
              <p className="mt-2 text-xs text-fg-muted">{rollbackText(offer.target)}</p>
            </div>
            <div className="space-y-2">
              <label className="flex items-start gap-2">
                <input type="checkbox" checked={noCore} onChange={(e) => setNoCore(e.target.checked)} className="mt-0.5" />
                <span>Leave the core plan alone (I change DNS by hand: ims.epdg_swu).</span>
              </label>
              {!noCore && (
                <label className="flex items-start gap-2">
                  <input type="checkbox" checked={ackRisks} onChange={(e) => setAckRisks(e.target.checked)} className="mt-0.5" />
                  <span>Accept the network risks the core lists for the plan change, if it lists any.</span>
                </label>
              )}
              {offer.target === "active-standby" && !noCore && (
                <Field label="DNS Cache Wait (Seconds)" hint="After DNS stops answering the extra addresses, the job waits this long (the DNS TTL and the phones' caches) before the buckets move.">
                  <Input className="mono w-28" value={wait} onChange={(e) => setWait(e.target.value)} inputMode="numeric" />
                </Field>
              )}
              <label className="flex items-start gap-2">
                <input type="checkbox" checked={understood} onChange={(e) => setUnderstood(e.target.checked)} className="mt-0.5" />
                <span>I understand the control role moves between the nodes once or twice and the Wi-Fi Calling tunnels reconnect each time.</span>
              </label>
            </div>
          </>
        )}
        <ErrorBox error={start.error ? errorMessage(start.error) : undefined} />
        {id && (
          <div className="space-y-2 border-t border-line pt-3" data-job={id}>
            <div className="flex items-center gap-2">
              <span className="font-medium">Mode Switch Job {id}</span>
              {job.data && <JobSummary job={job.data} />}
            </div>
            {job.data && <JobSteps job={job.data} />}
            {out && out.tone !== "info" && done && <Callout tone={out.tone === "ok" ? "ok" : "err"} title={out.tone === "ok" ? "Done" : "Stopped"}>{out.text}</Callout>}
          </div>
        )}
      </div>
    </Dialog>
  );
}

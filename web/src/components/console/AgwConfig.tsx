// The Wi-Fi gateway (EasyAGW) Configuration pages in EasyManager: gateway settings, access mode, SSIDs, AP secrets, RadSec,
// tunnel settings and the management API's certificate. The live model (log level, DHCP option 120, AP groups, SSIDs,
// echo timers) is one draft shared by its pages: review on every node first, then apply (the standby first). The host's
// own site settings (ACCESS_MODE, TUNNEL_*, RADSEC_*) are saved on every node through each node's management API.
import { useEffect, useMemo, useRef, useState } from "react";
import { Link } from "@tanstack/react-router";
import { useMutation, useQueries, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { ArrowDown, ArrowUp, Copy, Eye, Plus, Trash2 } from "lucide-react";
import { errorMessage } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { CLUSTER_CONTROL, CLUSTER_WRITE } from "@/lib/permissions";
import {
  ACCESS_MODES, accessModeLabel, agwApi, agwFetch, daysTone, effectiveAccessMode, maskSecret, servingNode, splitList, useAgwLive, type AgwNode, type AgwStatusLive,
} from "@/lib/agw";
import {
  ACCESS_MODE_KEY, ACCESS_SIDE_KEYS, LOG_LEVELS, RADSEC_KEYS, TUNNEL_KEYS, WIFI_MODES, agwNodeName, applyOrder, changeCount, clientErrors, hasErrors, isDirty, maskDiff, modelOf,
  moveItem, newClient, newSsid, reviewBody, siteChanges, siteErrors, ssidErrors, timerErrors, uploadErrors, type AgwClientRow, type AgwEchoRow, type AgwLiveModel,
  type AgwSsidRow, type SiteKeyForm,
} from "@/lib/agwconfig";
import { Badge, Button, Callout, Card, CardHeader, Dialog, ErrorBox, Field, Input, PageActionBar, Select, Spinner, Switch, Table, Td, Textarea, Th } from "@/components/ui";

// ---------------------------------------------------------------- shapes of the backend's JSON

interface AgwSiteKeyRow {
  key: string;
  value: unknown;
  setting: string;
  note?: string;
}
interface AgwConfigNodeRow {
  node: string;
  hash?: string;
  differs: boolean;
  error?: string;
}
interface AgwConfigView extends AgwLiveModel {
  node: AgwNode;
  hash: string;
  default_mode: string;
  restart_required: string[];
  live_key_prefixes: string[];
  nodes: AgwConfigNodeRow[];
  site: Record<string, string>;
  typed: boolean;
  site_keys: AgwSiteKeyRow[];
}
interface AgwReviewNodeRow {
  node: string;
  valid: boolean;
  errors: string[] | null;
  diff: string;
  changed: boolean;
  secrets_changed: boolean;
  restart_required: string[] | null;
  error?: string;
}
interface AgwReviewResult {
  review_id: string;
  valid: boolean;
  changed: boolean;
  nodes: AgwReviewNodeRow[];
}
interface AgwApplyRow {
  node: string;
  applied: boolean;
  restart_job_id?: string;
  error?: string;
}

const CONFIG_KEY = ["agw-config"] as const;

function Section({ title, description, actions, children }: { title: React.ReactNode; description?: React.ReactNode; actions?: React.ReactNode; children: React.ReactNode }) {
  return (
    <Card>
      <CardHeader title={title} description={description} actions={actions} />
      <div className="px-4 py-3 text-[13px]">{children}</div>
    </Card>
  );
}

function NumInput({ value, onChange, disabled, min, max, className }: { value: number; onChange: (n: number) => void; disabled?: boolean; min?: number; max?: number; className?: string }) {
  return <Input type="number" min={min} max={max} value={Number.isFinite(value) ? value : 0} disabled={disabled} className={className ?? "mono w-28"} onChange={(e) => onChange(e.target.value === "" ? 0 : Number(e.target.value))} />;
}

function modeOptions(defaultMode: string) {
  return (
    <>
      <option value="">{`Default (${accessModeLabel(defaultMode || "auth_only")})`}</option>
      {ACCESS_MODES.map((m) => (
        <option key={m.value} value={m.value}>
          {m.label}
        </option>
      ))}
    </>
  );
}

// ---------------------------------------------------------------- the shared draft

/** useAgwConfigDraft loads GET /agw/config, keeps the draft and runs review and apply. */
export function useAgwConfigDraft() {
  const qc = useQueryClient();
  const q = useQuery({ queryKey: CONFIG_KEY, queryFn: () => agwApi<AgwConfigView>("agw/config"), retry: false, refetchOnWindowFocus: false });
  const view = q.data;
  const base = useMemo(() => (view ? modelOf(view) : null), [view]);
  const [draft, setDraft] = useState<AgwLiveModel | null>(null);
  const prevBase = useRef<AgwLiveModel | null>(null);
  const typed = !!view?.typed;
  useEffect(() => {
    if (!base) return;
    // a fresh read replaces the draft only when the draft had no edits
    if (!draft || !prevBase.current || !isDirty(prevBase.current, draft, typed)) setDraft(modelOf(base));
    prevBase.current = base;
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [base]);
  const dirty = isDirty(base, draft, typed);
  const count = changeCount(base, draft, typed);
  const [review, setReview] = useState<AgwReviewResult | null>(null);
  const [applied, setApplied] = useState<AgwApplyRow[] | null>(null);
  const reviewM = useMutation({
    mutationFn: () => agwApi<AgwReviewResult>("agw/config/review", { method: "POST", body: reviewBody(draft!, typed) }),
    onSuccess: (r) => {
      setApplied(null);
      setReview(r);
    },
  });
  const applyM = useMutation({
    mutationFn: (restart: boolean) => agwApi<{ nodes: AgwApplyRow[] }>("agw/config/apply", { method: "POST", body: { review_id: review!.review_id, restart } }),
    onSuccess: async (r) => {
      setApplied(r.nodes);
      if (r.nodes.every((n) => n.applied)) toast.success("The change is applied on every node");
      prevBase.current = null;
      setDraft(null);
      await qc.invalidateQueries({ queryKey: CONFIG_KEY });
    },
    onError: () => void qc.invalidateQueries({ queryKey: CONFIG_KEY }),
  });
  return {
    q, view, draft, setDraft: (f: (d: AgwLiveModel) => AgwLiveModel) => setDraft((d) => (d ? f(d) : d)), base, dirty, count, review, applied, reviewM, applyM,
    discard: () => setDraft(base ? modelOf(base) : null),
    closeReview: () => {
      setReview(null);
      setApplied(null);
      applyM.reset();
    },
  };
}
type Draft = ReturnType<typeof useAgwConfigDraft>;

function CompareLine({ view }: { view: AgwConfigView }) {
  const others = view.nodes.filter((n) => n.node !== view.node);
  if (others.length === 0) return null;
  return (
    <div className="flex flex-wrap items-center gap-2 text-[13px]">
      <Badge tone="info">{`Serving: ${agwNodeName(view.node)}`}</Badge>
      {others.map((n) =>
        n.error ? (
          <Badge key={n.node} tone="err" title={n.error}>{`${agwNodeName(n.node)}: ${n.error}`}</Badge>
        ) : (
          <Badge key={n.node} tone={n.differs ? "warn" : "ok"}>{`${agwNodeName(n.node)}: ${n.differs ? "Differs" : "Same"}`}</Badge>
        ),
      )}
      <span className="text-fg-subtle">A change is reviewed by every node first and applied on all of them, the standby first.</span>
    </div>
  );
}

/** DraftPage draws the loading and error states, the nodes-compare line, the body, the save bar and the review dialog. */
function DraftPage({ d, blocked, children }: { d: Draft; blocked?: string | null; children: (view: AgwConfigView, draft: AgwLiveModel) => React.ReactNode }) {
  const canWrite = useCan()(CLUSTER_WRITE);
  if (d.q.isLoading) return <Spinner className="m-4" />;
  if (d.q.error) return <ErrorBox error={d.q.error} />;
  if (!d.view || !d.draft) return <Spinner className="m-4" />;
  return (
    <div className="space-y-4">
      <CompareLine view={d.view} />
      {!canWrite && <Callout tone="info" title="Read Only">You need the cluster.write permission to change the gateway's settings.</Callout>}
      {children(d.view, d.draft)}
      <ErrorBox error={d.reviewM.error ? errorMessage(d.reviewM.error) : undefined} />
      {d.dirty && (
        <PageActionBar>
          <Badge tone="warn">{`Unsaved Changes: ${d.count}`}</Badge>
          {blocked && <span className="text-xs text-err">{blocked}</span>}
          <Button onClick={d.discard}>Discard</Button>
          <Button variant="primary" disabled={!canWrite || !!blocked} loading={d.reviewM.isPending} onClick={() => d.reviewM.mutate()}>
            Review
          </Button>
        </PageActionBar>
      )}
      <ReviewDialog d={d} />
    </div>
  );
}

function ReviewDialog({ d }: { d: Draft }) {
  const [restart, setRestart] = useState(true);
  const r = d.review;
  const needsRestart = !!r?.nodes.some((n) => (n.restart_required ?? []).length > 0);
  const done = !!d.applied;
  return (
    <Dialog
      open={!!r}
      onOpenChange={(o) => !o && d.closeReview()}
      wide
      title={done ? "Result Of The Change" : "Review The Change"}
      description={done ? undefined : "Each node checked the change. Nothing is written until you apply it."}
      footer={
        done ? (
          <Button variant="primary" onClick={d.closeReview}>Close</Button>
        ) : (
          <>
            {needsRestart && (
              <label className="mr-auto flex items-center gap-2 text-sm">
                <Switch checked={restart} onCheckedChange={setRestart} label="Restart the daemon when needed" /> Restart the daemon when needed
              </label>
            )}
            <Button onClick={d.closeReview}>Cancel</Button>
            <Button variant="primary" disabled={!r?.valid || !r?.changed} loading={d.applyM.isPending} onClick={() => d.applyM.mutate(restart)}>
              Apply On Every Node
            </Button>
          </>
        )
      }
    >
      {r && !done && (
        <div className="space-y-4">
          {!r.changed && <Callout tone="info" title="Nothing Changes">No node's file would change.</Callout>}
          {r.nodes.map((n) => (
            <div key={n.node} className="space-y-2">
              <div className="flex flex-wrap items-center gap-2">
                <span className="text-sm font-semibold">{agwNodeName(n.node)}</span>
                <Badge tone={n.valid && !n.error ? "ok" : "err"}>{`Valid: ${n.valid && !n.error ? "Yes" : "No"}`}</Badge>
                <Badge tone={n.changed ? "info" : "neutral"}>{`Changed: ${n.changed ? "Yes" : "No"}`}</Badge>
                {n.secrets_changed && <Badge tone="info">Secrets Changed: Yes</Badge>}
                {(n.restart_required ?? []).length > 0 && <Badge tone="warn">{`Restart Required: ${(n.restart_required ?? []).join(", ")}`}</Badge>}
              </div>
              {n.error && <ErrorBox error={n.error} />}
              {(n.errors ?? []).map((e) => (
                <p key={e} className="text-xs text-err">{e}</p>
              ))}
              {n.diff && <pre className="mono max-h-64 overflow-auto rounded-md border border-line bg-surface-2 p-3 text-[12px] whitespace-pre-wrap">{maskDiff(n.diff)}</pre>}
            </div>
          ))}
          <ErrorBox error={d.applyM.error ? errorMessage(d.applyM.error) : undefined} />
        </div>
      )}
      {done && (
        <div className="space-y-2">
          {d.applied!.map((n) => (
            <div key={n.node} className="flex flex-wrap items-center gap-2">
              <span className="text-sm font-semibold">{agwNodeName(n.node)}</span>
              <Badge tone={n.applied ? "ok" : "err"}>{`Applied: ${n.applied ? "Yes" : "No"}`}</Badge>
              {n.restart_job_id && <Badge tone="info">{`Restart Job: ${n.restart_job_id}`}</Badge>}
              {n.error && <span className="text-xs text-err">{n.error}</span>}
            </div>
          ))}
        </div>
      )}
    </Dialog>
  );
}

// ---------------------------------------------------------------- site keys on every node

interface SiteSettingsLite {
  values: Record<string, string>;
  hash: string;
  hand_edited?: string[];
  pending_confirm?: { seconds_left: number } | null;
}
type StepState = "saving" | "applying" | "confirm" | "done" | "reverted" | "failed" | "skipped";
interface SiteStep {
  state: StepState;
  log?: string[];
  message?: string;
}
interface JobLite {
  state: string;
  title?: string;
  log?: string[];
  error?: string;
}

const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms));

/** useSiteKeysOnNodes reads the site settings of every node and saves keys on all of them: for each node (the standby
 * first) GET /api/v1/settings, PUT it with the hash, POST apply, follow the job, and wait out a network confirmation. */
export function useSiteKeysOnNodes(nodes: AgwNode[]) {
  const qc = useQueryClient();
  const live = useAgwLive<AgwStatusLive>("status");
  const serving = servingNode(live.data, nodes) ?? nodes[0];
  const order = applyOrder(nodes, serving);
  const qs = useQueries({
    queries: nodes.map((n) => ({ queryKey: ["agw-site", n], queryFn: () => agwFetch<SiteSettingsLite>(n, "/api/v1/settings"), retry: false, refetchOnWindowFocus: false })),
  });
  const views: Record<string, SiteSettingsLite | undefined> = {};
  nodes.forEach((n, i) => (views[n] = qs[i].data));
  const errors = qs.map((x, i) => (x.error ? `${agwNodeName(nodes[i])}: ${errorMessage(x.error)}` : "")).filter(Boolean);
  const [steps, setSteps] = useState<Record<string, SiteStep>>({});
  const [saving, setSaving] = useState(false);
  const [saveError, setSaveError] = useState("");
  const reverted = useRef<Record<string, boolean>>({});
  const put = (n: string, s: SiteStep) => setSteps((p) => ({ ...p, [n]: s }));
  const reload = () => void qc.invalidateQueries({ queryKey: ["agw-site"] });

  const save = async (changes: Record<string, string>, acceptHandEdits: boolean) => {
    setSaving(true);
    setSaveError("");
    reverted.current = {};
    setSteps({});
    try {
      for (const n of order) {
        put(n, { state: "saving" });
        const cur = await agwFetch<SiteSettingsLite>(n, "/api/v1/settings");
        const todo = siteChanges(cur.values, changes);
        if (Object.keys(todo).length === 0) {
          put(n, { state: "skipped", message: "Already has these values" });
          continue;
        }
        await agwFetch(n, "/api/v1/settings", { method: "PUT", body: { values: todo, hash: cur.hash, accept_hand_edits: acceptHandEdits } });
        put(n, { state: "applying" });
        const { job_id } = await agwFetch<{ job_id: string }>(n, "/api/v1/settings/apply", { method: "POST", body: { dry_run: false } });
        let job: JobLite = { state: "queued" };
        for (let i = 0; i < 400 && job.state !== "done" && job.state !== "failed"; i++) {
          await sleep(1500);
          job = await agwFetch<JobLite>(n, `/api/v1/jobs/${job_id}`);
          put(n, { state: "applying", log: job.log });
        }
        if (job.state !== "done") {
          put(n, { state: "failed", log: job.log, message: job.error || "The apply job did not finish" });
          throw new Error(`${agwNodeName(n)}: the apply job ${job.state === "failed" ? "failed" : "did not finish"}; the other nodes were not changed`);
        }
        for (let i = 0; i < 300; i++) {
          const s = await agwFetch<SiteSettingsLite>(n, "/api/v1/settings");
          if (!s.pending_confirm) break;
          put(n, { state: "confirm", log: job.log, message: `The host network changed: confirm within ${s.pending_confirm.seconds_left} seconds or the node reverts` });
          await sleep(2000);
        }
        put(n, { state: reverted.current[n] ? "reverted" : "done", log: job.log });
        if (reverted.current[n]) throw new Error(`${agwNodeName(n)} was reverted; the other nodes were not changed`);
      }
      toast.success("Saved on every node");
    } catch (e) {
      setSaveError(errorMessage(e));
    } finally {
      setSaving(false);
      reload();
    }
  };
  const confirm = async (n: AgwNode, what: "confirm" | "revert") => {
    if (what === "revert") reverted.current[n] = true;
    try {
      await agwFetch(n, `/api/v1/settings/${what}`, { method: "POST", body: {} });
      toast.success(what === "confirm" ? "Network change confirmed" : "Reverting to the previous settings");
    } catch (e) {
      toast.error(errorMessage(e));
    }
  };
  return { nodes, serving, views, loading: qs.some((x) => x.isLoading), errors, steps, saving, saveError, save, confirm, reload };
}
type SiteNodes = ReturnType<typeof useSiteKeysOnNodes>;

const STEP_TEXT: Record<StepState, [string, "ok" | "err" | "info" | "warn" | "neutral"]> = {
  saving: ["Saving", "info"],
  applying: ["Applying", "info"],
  confirm: ["Waiting For Confirmation", "warn"],
  done: ["Done", "ok"],
  reverted: ["Reverted", "warn"],
  failed: ["Failed", "err"],
  skipped: ["Unchanged", "neutral"],
};

function SiteProgress({ s }: { s: SiteNodes }) {
  const rows = applyOrder(s.nodes, s.serving).filter((n) => s.steps[n]);
  if (rows.length === 0 && !s.saveError) return null;
  return (
    <div className="space-y-2">
      {rows.map((n) => {
        const st = s.steps[n];
        const [label, tone] = STEP_TEXT[st.state];
        return (
          <div key={n} className="space-y-1">
            <div className="flex flex-wrap items-center gap-2">
              <span className="text-sm font-semibold">{agwNodeName(n)}</span>
              <Badge tone={tone}>{`State: ${label}`}</Badge>
              {st.message && <span className="text-xs text-fg-muted">{st.message}</span>}
              {st.state === "confirm" && (
                <>
                  <Button size="sm" variant="primary" onClick={() => void s.confirm(n, "confirm")}>Confirm</Button>
                  <Button size="sm" onClick={() => void s.confirm(n, "revert")}>Revert Now</Button>
                </>
              )}
            </div>
            {st.log && st.log.length > 0 && <pre className="mono max-h-40 overflow-auto rounded-md border border-line bg-surface-2 p-2 text-[12px] whitespace-pre-wrap">{st.log.join("\n")}</pre>}
          </div>
        );
      })}
      <ErrorBox error={s.saveError || undefined} />
    </div>
  );
}

function SiteField({ f, value, error, disabled, onChange }: { f: SiteKeyForm; value: string; error?: string; disabled: boolean; onChange: (v: string) => void }) {
  const hint = `${f.key}${f.def ? ` (default ${f.def})` : ""}. ${f.hint}`;
  const notSet = f.def ? `Default (${f.def})` : "Not Set";
  return (
    <Field label={f.label} hint={hint} error={error}>
      {f.kind === "yes_no" ? (
        <Select value={value} disabled={disabled} onChange={(e) => onChange(e.target.value)}>
          <option value="">{notSet}</option>
          <option value="yes">Yes</option>
          <option value="no">No</option>
        </Select>
      ) : f.kind === "enum" ? (
        <Select value={value} disabled={disabled} onChange={(e) => onChange(e.target.value)}>
          <option value="">{notSet}</option>
          {f.enum?.map((o) => (
            <option key={o} value={o}>{accessModeLabel(o)}</option>
          ))}
        </Select>
      ) : (
        <Input value={value} disabled={disabled} placeholder={f.def} className="mono" onChange={(e) => onChange(e.target.value)} />
      )}
    </Field>
  );
}

/** SiteKeysCard edits some site keys and saves them on every node. */
function SiteKeysCard({ title, description, forms, s, note }: { title: string; description?: React.ReactNode; forms: SiteKeyForm[]; s: SiteNodes; note?: React.ReactNode }) {
  const can = useCan()(CLUSTER_CONTROL);
  const serving = s.views[s.serving];
  const [edit, setEdit] = useState<Record<string, string>>({});
  const [accept, setAccept] = useState(false);
  const shared = forms.filter((f) => !f.perNode);
  const perNode = forms.filter((f) => f.perNode);
  useEffect(() => setEdit({}), [serving?.hash]);
  if (s.loading) return <Spinner className="m-4" />;
  const values = serving?.values ?? {};
  const merged = { ...values, ...edit };
  const errs = siteErrors(forms, merged);
  const changes = siteChanges(values, Object.fromEntries(Object.entries(edit).filter(([k]) => shared.some((f) => f.key === k))));
  const n = Object.keys(changes).length;
  const diffNodes = s.nodes.filter((o) => o !== s.serving && s.views[o] && shared.some((f) => (s.views[o]!.values[f.key] ?? "") !== (values[f.key] ?? "")));
  const handEdited = s.nodes.flatMap((o) => (s.views[o]?.hand_edited ?? []).filter((k) => forms.some((f) => f.key === k)).map((k) => `${agwNodeName(o)}: ${k}`));
  return (
    <Section
      title={title}
      description={description}
      actions={
        s.nodes.length > 1 ? (
          <>
            {s.nodes.filter((o) => o !== s.serving).map((o) => (
              <Badge key={o} tone={diffNodes.includes(o) ? "warn" : "ok"}>{`${agwNodeName(o)}: ${diffNodes.includes(o) ? "Differs" : "Same"}`}</Badge>
            ))}
          </>
        ) : undefined
      }
    >
      <div className="space-y-3">
        {note}
        {s.errors.map((e) => (
          <ErrorBox key={e} error={e} />
        ))}
        <div className="grid gap-3 md:grid-cols-2">
          {shared.map((f) => (
            <SiteField key={f.key} f={f} value={merged[f.key] ?? ""} error={errs[f.key]} disabled={!can || s.saving} onChange={(v) => setEdit((p) => ({ ...p, [f.key]: v }))} />
          ))}
        </div>
        {perNode.length > 0 && (
          <div className="grid gap-3 md:grid-cols-2">
            {perNode.map((f) => (
              <Field key={f.key} label={f.label} hint={`${f.key} differs per node, so it is changed on Site Settings of each node. ${f.hint}`}>
                <Input value={values[f.key] ?? ""} readOnly className="mono" />
              </Field>
            ))}
          </div>
        )}
        {handEdited.length > 0 && (
          <Callout tone="warn" title="Edited By Hand On A Node">
            {handEdited.join(", ")} differ from what EasyManager last wrote. A hand edit is never changed silently.
            <label className="mt-2 flex items-center gap-2">
              <Switch checked={accept} onCheckedChange={setAccept} /> Accept overwriting hand edits
            </label>
          </Callout>
        )}
        <div className="flex flex-wrap items-center gap-2">
          <Button variant="primary" disabled={!can || n === 0 || Object.keys(errs).length > 0 || s.saving} loading={s.saving} onClick={() => void s.save(changes, accept)}>
            {s.nodes.length > 1 ? `Save On Both Nodes${n ? ` (${n})` : ""}` : `Save${n ? ` (${n})` : ""}`}
          </Button>
          {n > 0 && <Button onClick={() => setEdit({})} disabled={s.saving}>Discard</Button>}
          {!can && <span className="text-xs text-fg-muted">You need the cluster.control permission to save site settings.</span>}
        </div>
        <SiteProgress s={s} />
      </div>
    </Section>
  );
}

// ---------------------------------------------------------------- 1. gateway settings

function EchoEditor({ title, e, onChange, disabled }: { title: string; e: AgwEchoRow; onChange: (e: AgwEchoRow) => void; disabled: boolean }) {
  return (
    <div className="space-y-2 rounded-md border border-line p-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">{title}</span>
        <Switch checked={e.enabled} disabled={disabled} onCheckedChange={(v) => onChange({ ...e, enabled: v })} label={`${title} enabled`} />
      </div>
      <div className="grid gap-2 sm:grid-cols-3">
        <Field label="Interval (Seconds)" hint="Seconds between echoes.">
          <NumInput value={e.interval_seconds} min={0} disabled={disabled || !e.enabled} onChange={(n) => onChange({ ...e, interval_seconds: n })} className="mono w-full" />
        </Field>
        <Field label="Timeout (Seconds)" hint="Seconds to wait for the answer; not longer than the interval.">
          <NumInput value={e.timeout_seconds} min={0} disabled={disabled || !e.enabled} onChange={(n) => onChange({ ...e, timeout_seconds: n })} className="mono w-full" />
        </Field>
        <Field label="Max Failures" hint="Unanswered echoes before the peer counts as down.">
          <NumInput value={e.max_failures} min={0} disabled={disabled || !e.enabled} onChange={(n) => onChange({ ...e, max_failures: n })} className="mono w-full" />
        </Field>
      </div>
    </div>
  );
}

function DaemonFile({ node }: { node: AgwNode }) {
  const [open, setOpen] = useState(false);
  const q = useQuery({ queryKey: ["agw-twag-config", node], queryFn: () => agwFetch<{ yaml: string }>(node, "/api/v1/twag/config"), enabled: open, retry: false });
  return (
    <Section
      title="Daemon File"
      description={`The whole file of the gateway daemon on ${agwNodeName(node)}, read only. The node masks the secrets.`}
      actions={<Button size="sm" onClick={() => setOpen(!open)}>{open ? "Hide" : "Show"}</Button>}
    >
      {!open ? <p className="text-fg-muted">Hidden. Show it to read the file as the daemon has it.</p> : q.isLoading ? <Spinner /> : q.error ? <ErrorBox error={q.error} /> : <pre className="mono max-h-96 overflow-auto rounded-md border border-line bg-surface-2 p-3 text-[12px] whitespace-pre-wrap">{q.data?.yaml}</pre>}
    </Section>
  );
}

export function AgwGatewaySettingsPage() {
  const d = useAgwConfigDraft();
  const can = useCan()(CLUSTER_WRITE);
  const terr = d.draft?.timers && d.view?.typed ? timerErrors(d.draft.timers) : [];
  return (
    <DraftPage d={d} blocked={terr[0]}>
      {(view, draft) => (
        <>
          <Section title="Daemon" description="The gateway daemon's own live settings. A change is reviewed by every node and applied on all of them.">
            <div className="grid gap-4 md:grid-cols-2">
              <Field label="Log Level" hint="How much the daemon logs. Debug is very verbose: use it only while you look for a problem.">
                <Select value={draft.level} disabled={!can} onChange={(e) => d.setDraft((x) => ({ ...x, level: e.target.value }))}>
                  {LOG_LEVELS.map((l) => (
                    <option key={l} value={l}>{l[0].toUpperCase() + l.slice(1)}</option>
                  ))}
                </Select>
              </Field>
              <Field label="DHCP Option 120 (P-CSCF)" hint="Send the P-CSCF address to phones in DHCP option 120 on the access side (Tunnel and VLAN modes).">
                <div className="flex h-8.5 items-center gap-2">
                  <Switch checked={draft.pcscf_option_120} disabled={!can} onCheckedChange={(v) => d.setDraft((x) => ({ ...x, pcscf_option_120: v }))} label="DHCP option 120" />
                  <span className="text-fg-muted">{draft.pcscf_option_120 ? "On" : "Off"}</span>
                </div>
              </Field>
            </div>
          </Section>
          {view.typed && draft.timers ? (
            <Section title="S2a Echo Timers" description="The GTP echoes to the packet core's PGW. Changing them restarts the daemon.">
              <div className="grid gap-3 lg:grid-cols-2">
                <EchoEditor title="Control Echo (GTPv2-C)" e={draft.timers.s2a.control_echo} disabled={!can} onChange={(e) => d.setDraft((x) => ({ ...x, timers: { s2a: { ...x.timers!.s2a, control_echo: e } } }))} />
                <EchoEditor title="User Echo (GTP-U)" e={draft.timers.s2a.user_echo} disabled={!can} onChange={(e) => d.setDraft((x) => ({ ...x, timers: { s2a: { ...x.timers!.s2a, user_echo: e } } }))} />
              </div>
              {terr.map((t) => (
                <p key={t} className="mt-2 text-xs text-err">{t}</p>
              ))}
            </Section>
          ) : (
            <Callout tone="info" title="Echo Timers Not Available">The serving node does not offer the typed live API, so the S2a echo timers cannot be edited here.</Callout>
          )}
          <Section
            title="Keys Owned By Site Settings"
            description="These keys of the daemon's file come from the host's site settings. They are read only here."
            actions={<Link to="/c/agw/site-settings" className="text-xs text-accent hover:underline">Open Site Settings</Link>}
          >
            {view.site_keys.length === 0 ? (
              <p className="text-fg-muted">The serving node lists none.</p>
            ) : (
              <Table>
                <thead>
                  <tr>
                    <Th>Key</Th>
                    <Th>Value</Th>
                    <Th>Owning Setting</Th>
                    <Th>Note</Th>
                  </tr>
                </thead>
                <tbody>
                  {view.site_keys.map((k) => (
                    <tr key={k.key}>
                      <Td className="mono">{k.key}</Td>
                      <Td className="mono">{typeof k.value === "object" ? JSON.stringify(k.value) : String(k.value ?? "")}</Td>
                      <Td className="mono">{k.setting}</Td>
                      <Td className="text-fg-muted">{k.note ?? ""}</Td>
                    </tr>
                  ))}
                </tbody>
              </Table>
            )}
          </Section>
          {view.restart_required.length > 0 && <Callout tone="warn" title="Restart Required">The serving node needs a daemon restart for: {view.restart_required.join(", ")}.</Callout>}
          <DaemonFile node={view.node} />
        </>
      )}
    </DraftPage>
  );
}

// ---------------------------------------------------------------- 2. access mode

export function AgwAccessModePage({ nodes }: { nodes: AgwNode[] }) {
  const d = useAgwConfigDraft();
  const s = useSiteKeysOnNodes(nodes);
  const can = useCan()(CLUSTER_WRITE);
  const setClient = (i: number, p: Partial<AgwClientRow>) => d.setDraft((x) => ({ ...x, clients: x.clients.map((c, j) => (j === i ? { ...c, ...p } : c)) }));
  const setSsid = (i: number, p: Partial<AgwSsidRow>) => d.setDraft((x) => ({ ...x, ssids: x.ssids.map((c, j) => (j === i ? { ...c, ...p } : c)) }));
  const siteMode = s.views[s.serving]?.values.ACCESS_MODE;
  return (
    <DraftPage d={d}>
      {(view, draft) => {
        const def = siteMode || view.default_mode || "auth_only";
        return (
          <>
            <div className="grid gap-3 lg:grid-cols-3">
              {ACCESS_MODES.map((m) => (
                <Card key={m.value}>
                  <CardHeader title={m.label} actions={m.value === def ? <Badge tone="ok">Gateway Default</Badge> : undefined} description={m.value === "auth_only" ? "Default" : undefined} />
                  <div className="space-y-2 px-4 py-3 text-[13px]">
                    <p>{m.hint}</p>
                    <p className="text-fg-muted">
                      {m.value === "auth_only"
                        ? "On the access points: point RADIUS (or RadSec) at the gateway and keep local breakout. On the switches: nothing changes."
                        : m.value === "tunnel"
                          ? "On the access points: send the SSID's traffic in a SoftGRE or EoGRE tunnel to the tunnel endpoint. On the switches: only a route to the endpoint address; see Tunnel Settings."
                          : "On the access points: bridge the SSID to the VLAN. On the switches: carry that VLAN to the gateway's access interface."}
                    </p>
                  </div>
                </Card>
              ))}
            </div>
            <SiteKeysCard
              title="Gateway Default"
              description="The mode every session gets unless its SSID or its AP group names another. It is the ACCESS_MODE site setting, saved on every node."
              forms={[ACCESS_MODE_KEY]}
              s={s}
            />
            <Section title="AP Groups" description="The access mode of the SSIDs seen from each AP group. An SSID's own mode wins. Default means the gateway's.">
              {draft.clients.length === 0 ? (
                <p className="text-fg-muted">No AP groups yet. Add them on AP Secrets.</p>
              ) : (
                <Table>
                  <thead>
                    <tr>
                      <Th>AP Group</Th>
                      <Th>Source</Th>
                      <Th>Access Mode</Th>
                      <Th>Effective Mode</Th>
                    </tr>
                  </thead>
                  <tbody>
                    {draft.clients.map((c, i) => (
                      <tr key={i}>
                        <Td className="mono">{c.name || "Unnamed"}</Td>
                        <Td className="mono">{c.source}</Td>
                        <Td>
                          <Select value={c.access_mode} disabled={!can} onChange={(e) => setClient(i, { access_mode: e.target.value })}>
                            {modeOptions(def)}
                          </Select>
                        </Td>
                        <Td><Badge tone="info">{accessModeLabel(effectiveAccessMode("", c.access_mode, def))}</Badge></Td>
                      </tr>
                    ))}
                  </tbody>
                </Table>
              )}
            </Section>
            <Section title="SSIDs" description="The access mode of each SSID. Effective Mode is the SSID's own, else the gateway's default; an AP group's mode applies to an SSID that has none.">
              {draft.ssids.length === 0 ? (
                <p className="text-fg-muted">No SSIDs yet. Add them on SSIDs and Policy.</p>
              ) : (
                <Table>
                  <thead>
                    <tr>
                      <Th>SSID</Th>
                      <Th>Access Mode</Th>
                      <Th>Effective Mode</Th>
                    </tr>
                  </thead>
                  <tbody>
                    {draft.ssids.map((r, i) => (
                      <tr key={i}>
                        <Td className="mono">{r.ssid === "*" ? "* (Every Other SSID)" : r.ssid || "Unnamed"}</Td>
                        <Td>
                          <Select value={r.access_mode} disabled={!can} onChange={(e) => setSsid(i, { access_mode: e.target.value })}>
                            {modeOptions(def)}
                          </Select>
                        </Td>
                        <Td><Badge tone="info">{accessModeLabel(effectiveAccessMode(r.access_mode, "", def))}</Badge></Td>
                      </tr>
                    ))}
                  </tbody>
                </Table>
              )}
            </Section>
          </>
        );
      }}
    </DraftPage>
  );
}

// ---------------------------------------------------------------- 3. SSIDs

export function AgwSsidsPage() {
  const d = useAgwConfigDraft();
  const can = useCan()(CLUSTER_WRITE);
  const errs = d.draft ? ssidErrors(d.draft.ssids) : [];
  const set = (i: number, p: Partial<AgwSsidRow>) => d.setDraft((x) => ({ ...x, ssids: x.ssids.map((r, j) => (j === i ? { ...r, ...p } : r)) }));
  return (
    <DraftPage d={d} blocked={hasErrors(errs) ? "Fix the marked SSIDs first." : null}>
      {(view, draft) => (
        <Section
          title="SSIDs"
          description="One policy per SSID. An SSID of * covers every SSID no other row names. The first row that matches wins, so keep * last."
          actions={<Button size="sm" disabled={!can} onClick={() => d.setDraft((x) => ({ ...x, ssids: [...x.ssids, newSsid()] }))}><Plus className="size-3.5" /> Add SSID</Button>}
        >
          {draft.ssids.length === 0 && <p className="mb-2 text-fg-muted">No SSIDs yet. Add one, or add * to cover them all.</p>}
          <div className="space-y-3">
            {draft.ssids.map((r, i) => (
              <div key={i} className="rounded-md border border-line p-3">
                <div className="grid gap-3 md:grid-cols-3">
                  <Field label="SSID" hint="Matched exactly. * matches every SSID no other row names." error={errs[i]?.ssid}>
                    <Input value={r.ssid} disabled={!can} className="mono" onChange={(e) => set(i, { ssid: e.target.value })} />
                  </Field>
                  <Field label="APN" hint="The data network the sessions on this SSID get." error={errs[i]?.apn}>
                    <Input value={r.apn} disabled={!can} className="mono" onChange={(e) => set(i, { apn: e.target.value })} />
                  </Field>
                  <Field label="Wi-Fi Mode" hint={WIFI_MODES.map((m) => `${m.label}: ${m.hint}`).join(" ")}>
                    <Select value={r.wifi_mode} disabled={!can} onChange={(e) => set(i, { wifi_mode: e.target.value })}>
                      {WIFI_MODES.map((m) => (
                        <option key={m.value} value={m.value}>{m.label}</option>
                      ))}
                    </Select>
                  </Field>
                  <Field label="Access Mode" hint="This SSID's mode. Default uses the AP group's, else the gateway's.">
                    <Select value={r.access_mode} disabled={!can} onChange={(e) => set(i, { access_mode: e.target.value })}>
                      {modeOptions(view.default_mode)}
                    </Select>
                  </Field>
                  <Field label="VLAN ID" hint="VLAN mode: the VLAN of this SSID, 0 to 4094. 0 uses the gateway's." error={errs[i]?.vlan_id}>
                    <NumInput value={r.vlan_id} min={0} max={4094} disabled={!can} className="mono w-full" onChange={(n) => set(i, { vlan_id: n })} />
                  </Field>
                  <div className="grid grid-cols-2 gap-3">
                    <Field label="AMBR Uplink (Kbps)" hint="0 uses the gateway's." error={errs[i]?.ambr_uplink_kbps}>
                      <NumInput value={r.ambr_uplink_kbps} min={0} disabled={!can} className="mono w-full" onChange={(n) => set(i, { ambr_uplink_kbps: n })} />
                    </Field>
                    <Field label="AMBR Downlink (Kbps)" hint="0 uses the gateway's." error={errs[i]?.ambr_downlink_kbps}>
                      <NumInput value={r.ambr_downlink_kbps} min={0} disabled={!can} className="mono w-full" onChange={(n) => set(i, { ambr_downlink_kbps: n })} />
                    </Field>
                  </div>
                </div>
                <div className="mt-2 flex justify-end gap-1">
                  <Button size="sm" disabled={!can || i === 0} aria-label="Move up" onClick={() => d.setDraft((x) => ({ ...x, ssids: moveItem(x.ssids, i, -1) }))}><ArrowUp className="size-3.5" /></Button>
                  <Button size="sm" disabled={!can || i === draft.ssids.length - 1} aria-label="Move down" onClick={() => d.setDraft((x) => ({ ...x, ssids: moveItem(x.ssids, i, 1) }))}><ArrowDown className="size-3.5" /></Button>
                  <Button size="sm" variant="danger" disabled={!can} aria-label="Remove" onClick={() => d.setDraft((x) => ({ ...x, ssids: x.ssids.filter((_, j) => j !== i) }))}><Trash2 className="size-3.5" /> Remove</Button>
                </div>
              </div>
            ))}
          </div>
        </Section>
      )}
    </DraftPage>
  );
}

// ---------------------------------------------------------------- 4. AP secrets

function RevealDialog({ client, onClose }: { client: string | null; onClose: () => void }) {
  const m = useMutation({ mutationFn: (c: string) => agwApi<{ secret: string }>("agw/passpoint/secret", { method: "POST", body: { client: c } }) });
  const open = client !== null;
  const asked = useRef<string | null>(null);
  useEffect(() => {
    if (client === null) {
      asked.current = null;
      m.reset();
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [client]);
  const secret = m.data?.secret;
  return (
    <Dialog
      open={open}
      onOpenChange={(o) => !o && onClose()}
      title={client ? `Secret Of ${client}` : "Default RADIUS Secret"}
      description="The secret is shown only here. Revealing it is written to the audit log."
      footer={<Button onClick={onClose}>Close</Button>}
    >
      <div className="space-y-3">
        {secret === undefined ? (
          <Button variant="primary" loading={m.isPending} onClick={() => client !== null && m.mutate(client)}>
            <Eye className="size-3.5" /> Reveal The Secret
          </Button>
        ) : (
          <Field label="Shared Secret" hint="Enter it on the access points of this group.">
            <div className="flex gap-2">
              <Input readOnly value={secret} className="mono" onFocus={(e) => e.currentTarget.select()} />
              <Button onClick={() => void navigator.clipboard.writeText(secret).then(() => toast.success("Copied"))}><Copy className="size-3.5" /> Copy</Button>
            </div>
          </Field>
        )}
        <ErrorBox error={m.error ? errorMessage(m.error) : undefined} />
      </div>
    </Dialog>
  );
}

export function AgwApSecretsPage() {
  const d = useAgwConfigDraft();
  const can = useCan()(CLUSTER_WRITE);
  const canReveal = useCan()(CLUSTER_CONTROL);
  const [reveal, setReveal] = useState<string | null>(null);
  const errs = d.draft && d.base ? clientErrors(d.draft.clients, d.base.clients) : [];
  const set = (i: number, p: Partial<AgwClientRow>) => d.setDraft((x) => ({ ...x, clients: x.clients.map((r, j) => (j === i ? { ...r, ...p } : r)) }));
  return (
    <DraftPage d={d} blocked={hasErrors(errs) ? "Fix the marked AP groups first." : null}>
      {(view, draft) => (
        <>
          <Section
            title="AP Groups"
            description="The access points the gateway accepts RADIUS from, as groups by source address or network, each with its shared secret. A secret is never shown: leave the box empty to keep the current one."
            actions={
              <>
                <Button size="sm" disabled={!canReveal} onClick={() => setReveal("")}><Eye className="size-3.5" /> Reveal Default Secret</Button>
                <Button size="sm" disabled={!can} onClick={() => d.setDraft((x) => ({ ...x, clients: [...x.clients, newClient()] }))}><Plus className="size-3.5" /> Add AP Group</Button>
              </>
            }
          >
            {draft.clients.length === 0 && <p className="mb-2 text-fg-muted">No AP groups yet: only the gateway's default RADIUS secret works. Add a group to give some access points their own secret.</p>}
            <div className="space-y-3">
              {draft.clients.map((c, i) => {
                const existing = !!d.base?.clients.some((b) => b.name === c.name && b.secret_set);
                return (
                  <div key={i} className="rounded-md border border-line p-3">
                    <div className="grid gap-3 md:grid-cols-4">
                      <Field label="Name" hint="A label for these access points." error={errs[i]?.name}>
                        <Input value={c.name} disabled={!can} className="mono" onChange={(e) => set(i, { name: e.target.value })} />
                      </Field>
                      <Field label="Source" hint="The access point's address, or a network (CIDR) of them." error={errs[i]?.source}>
                        <Input value={c.source} disabled={!can} placeholder="192.0.2.0/24" className="mono" onChange={(e) => set(i, { source: e.target.value })} />
                      </Field>
                      <Field label="Secret" hint={existing ? "Leave empty to keep the current secret." : "Required for a new group."} error={errs[i]?.secret}>
                        <div className="flex items-center gap-2">
                          <Input type="password" autoComplete="new-password" value={c.secret ?? ""} disabled={!can} placeholder={maskSecret(existing)} onChange={(e) => set(i, { secret: e.target.value })} />
                          <Badge tone={existing ? "ok" : "warn"}>{`Secret: ${existing ? "Set" : "Not Set"}`}</Badge>
                        </div>
                      </Field>
                      <Field label="Access Mode" hint="The mode of the SSIDs seen from these access points; an SSID's own mode wins.">
                        <Select value={c.access_mode} disabled={!can} onChange={(e) => set(i, { access_mode: e.target.value })}>
                          {modeOptions(view.default_mode)}
                        </Select>
                      </Field>
                    </div>
                    <div className="mt-2 flex justify-end gap-1">
                      <Button size="sm" disabled={!canReveal || !existing} onClick={() => setReveal(c.name)}><Eye className="size-3.5" /> Reveal</Button>
                      <Button size="sm" variant="danger" disabled={!can} onClick={() => d.setDraft((x) => ({ ...x, clients: x.clients.filter((_, j) => j !== i) }))}><Trash2 className="size-3.5" /> Remove</Button>
                    </div>
                  </div>
                );
              })}
            </div>
          </Section>
          <Callout tone="info" title="Revealing Is Audited">Every reveal is written to the audit log with who asked and for which group, never the secret itself. It needs the cluster.control permission.</Callout>
          <RevealDialog client={reveal} onClose={() => setReveal(null)} />
        </>
      )}
    </DraftPage>
  );
}

// ---------------------------------------------------------------- 5. RadSec

interface RadsecCert {
  subject: string;
  issuer: string;
  dns_names?: string[];
  ips?: string[];
  not_before: string;
  not_after: string;
  days_left: number;
  fingerprint: string;
  is_ca: boolean;
  self_signed: boolean;
}
interface RadsecView {
  enabled: boolean;
  listen: string;
  require_client_cert: boolean;
  server: { path: string; key_path: string; present: boolean; certificate?: RadsecCert; error?: string };
  client_ca: { path: string; present: boolean; certificates: RadsecCert[]; error?: string };
  staged: { staged_at: string; server?: RadsecCert; server_source?: string; client_ca?: RadsecCert[]; warnings: string[] } | null;
}

function CertBlock({ c }: { c: RadsecCert }) {
  const rows: [string, React.ReactNode][] = [
    ["Subject", c.subject],
    ["Issuer", c.issuer],
    ["DNS Names", (c.dns_names ?? []).join(", ") || "None"],
    ["IP Addresses", (c.ips ?? []).join(", ") || "None"],
    ["Not Before", new Date(c.not_before).toLocaleString()],
    ["Not After", new Date(c.not_after).toLocaleString()],
    ["SHA-256 Fingerprint", c.fingerprint],
  ];
  return (
    <div className="space-y-2">
      <div className="flex flex-wrap gap-2">
        <Badge tone={daysTone(c.days_left)}>{`Days Left: ${c.days_left}`}</Badge>
        <Badge tone="neutral">{`Self-Signed: ${c.self_signed ? "Yes" : "No"}`}</Badge>
        {c.is_ca && <Badge tone="info">CA: Yes</Badge>}
      </div>
      <dl className="grid grid-cols-[10rem_1fr] gap-x-3 gap-y-1">
        {rows.map(([k, v]) => (
          <div key={k} className="contents">
            <dt className="text-fg-muted">{k}</dt>
            <dd className="mono break-all">{v}</dd>
          </div>
        ))}
      </dl>
    </div>
  );
}

export function AgwRadSecPage({ node, nodes }: { node: AgwNode; nodes: AgwNode[] }) {
  const qc = useQueryClient();
  const can = useCan()(CLUSTER_CONTROL);
  const key = ["agw-radsec", node];
  const q = useQuery({ queryKey: key, queryFn: () => agwFetch<RadsecView>(node, "/api/v1/radsec"), refetchInterval: 10000, retry: false });
  const [source, setSource] = useState<"issue" | "upload">("issue");
  const [dns, setDns] = useState("");
  const [ips, setIps] = useState("");
  const [cert, setCert] = useState("");
  const [pkey, setPkey] = useState("");
  const [ca, setCa] = useState("");
  const [withServer, setWithServer] = useState(true);
  const s = useSiteKeysOnNodes(nodes);
  const done = () => void qc.invalidateQueries({ queryKey: key });
  const stage = useMutation({
    mutationFn: () => {
      const body: Record<string, unknown> = {};
      if (withServer) body.server = source === "issue" ? { source, dns_names: splitList(dns), ips: splitList(ips) } : { source, certificate: cert, key: pkey };
      if (ca.trim()) body.client_ca = ca;
      return agwFetch<RadsecView>(node, "/api/v1/radsec/stage", { method: "POST", body });
    },
    onSuccess: () => {
      toast.success("Staged: check it below, then activate");
      setPkey("");
      setCert("");
      setCa("");
      done();
    },
  });
  const drop = useMutation({
    mutationFn: () => agwFetch(node, "/api/v1/radsec/stage", { method: "DELETE" }),
    onSuccess: () => {
      toast.success("The staged certificate is dropped");
      done();
    },
  });
  const activate = useMutation({
    mutationFn: (restart: boolean) => agwFetch(node, "/api/v1/radsec/activate", { method: "POST", body: { server_fingerprint: q.data?.staged?.server?.fingerprint ?? "", no_restart: !restart } }),
    onSuccess: () => {
      toast.success("Activated");
      done();
    },
  });
  const [restart, setRestart] = useState(true);
  if (q.isLoading) return <Spinner className="m-4" />;
  if (q.error) return <ErrorBox error={q.error} />;
  const v = q.data!;
  const upErr = withServer && source === "upload" && (cert || pkey) ? uploadErrors(cert, pkey) : [];
  const stageOk = (withServer || ca.trim() !== "") && (!withServer || source === "issue" || uploadErrors(cert, pkey).length === 0);
  return (
    <div className="space-y-4">
      {nodes.length > 1 && (
        <Callout tone="info" title="Each Node Has Its Own Certificate">
          The certificate below, staging and activating act on {agwNodeName(node)} only. Switch nodes at the top of the page to do the same on the other node. RadSec Enabled and the listen address are site settings saved on every node.
        </Callout>
      )}
      <Section title="State" description={`RadSec on ${agwNodeName(node)}: RADIUS over TLS for the access points.`}>
        <div className="flex flex-wrap gap-2">
          <Badge tone={v.enabled ? "ok" : "neutral"}>{`RadSec: ${v.enabled ? "Enabled" : "Disabled"}`}</Badge>
          <Badge tone="neutral">{`Listen: ${v.listen}`}</Badge>
          <Badge tone={v.require_client_cert ? "ok" : "warn"}>{`Client Certificates: ${v.require_client_cert ? "Required" : "Not Required"}`}</Badge>
        </div>
      </Section>
      <SiteKeysCard title="RadSec Settings" description="Site settings of the gateway, saved on every node. Enabling RadSec needs the client CA in place first." forms={RADSEC_KEYS} s={s} />
      <div className="grid gap-4 lg:grid-cols-2">
        <Section title="Server Certificate" description={v.server.path}>
          {v.server.error && <ErrorBox error={v.server.error} />}
          {v.server.certificate ? <CertBlock c={v.server.certificate} /> : <p className="text-fg-muted">No server certificate is in place.</p>}
        </Section>
        <Section title="Client CA Certificates" description={`${v.client_ca.path}: the CAs that signed the access points' certificates.`}>
          {v.client_ca.error && <ErrorBox error={v.client_ca.error} />}
          {v.client_ca.certificates.length === 0 ? (
            <p className="text-fg-muted">No client CA is in place.</p>
          ) : (
            <div className="space-y-4">
              {v.client_ca.certificates.map((c) => (
                <CertBlock key={c.fingerprint} c={c} />
              ))}
            </div>
          )}
        </Section>
      </div>
      {v.staged && (
        <Section
          title="Staged"
          description={`Staged ${new Date(v.staged.staged_at).toLocaleString()}. Nothing is in use until you activate it.`}
          actions={
            <>
              <Button size="sm" disabled={!can} loading={drop.isPending} onClick={() => drop.mutate()}>Drop Staged</Button>
              <Button size="sm" variant="primary" disabled={!can} loading={activate.isPending} onClick={() => activate.mutate(restart)}>Activate</Button>
            </>
          }
        >
          <div className="space-y-3">
            {v.staged.warnings.map((w) => (
              <Callout key={w} tone="warn" title="Warning">{w}</Callout>
            ))}
            {v.staged.server && (
              <div>
                <p className="mb-1 font-medium">{`Server Certificate (${v.staged.server_source === "upload" ? "Uploaded" : "Issued"})`}</p>
                <CertBlock c={v.staged.server} />
              </div>
            )}
            {(v.staged.client_ca ?? []).length > 0 && (
              <div>
                <p className="mb-1 font-medium">Client CA Certificates</p>
                <div className="space-y-3">
                  {v.staged.client_ca!.map((c) => (
                    <CertBlock key={c.fingerprint} c={c} />
                  ))}
                </div>
              </div>
            )}
            <label className="flex items-center gap-2">
              <Switch checked={restart} onCheckedChange={setRestart} label="Restart the daemon" /> Restart the daemon so it uses the new files now
            </label>
            <ErrorBox error={activate.error ? errorMessage(activate.error) : drop.error ? errorMessage(drop.error) : undefined} />
          </div>
        </Section>
      )}
      <Section title="Stage A New Certificate" description="Stage first, check what was staged, then activate. A part you do not send stays as it is.">
        <div className="space-y-3">
          <label className="flex items-center gap-2">
            <Switch checked={withServer} onCheckedChange={setWithServer} label="Server certificate" /> Stage a server certificate
          </label>
          {withServer && (
            <>
              <Field label="Source" hint="Issue makes a new self-signed certificate and key on the node. Upload sends a certificate and its key.">
                <Select value={source} disabled={!can} onChange={(e) => setSource(e.target.value as "issue" | "upload")}>
                  <option value="issue">Issue On The Node</option>
                  <option value="upload">Upload</option>
                </Select>
              </Field>
              {source === "issue" ? (
                <div className="grid gap-3 md:grid-cols-2">
                  <Field label="DNS Names" hint="Separated by commas, spaces or lines. The names the access points use for the gateway.">
                    <Textarea rows={3} value={dns} disabled={!can} className="mono" placeholder="agw.example.test" onChange={(e) => setDns(e.target.value)} />
                  </Field>
                  <Field label="IP Addresses" hint="Separated by commas, spaces or lines. The addresses the access points connect to.">
                    <Textarea rows={3} value={ips} disabled={!can} className="mono" placeholder="203.0.113.50" onChange={(e) => setIps(e.target.value)} />
                  </Field>
                </div>
              ) : (
                <div className="grid gap-3 md:grid-cols-2">
                  <Field label="Certificate (PEM)" hint="The certificate chain, leaf first." error={upErr.find((e) => e.startsWith("The certificate"))}>
                    <Textarea rows={8} value={cert} disabled={!can} className="mono text-[12px]" onChange={(e) => setCert(e.target.value)} />
                  </Field>
                  <Field label="Private Key (PEM)" hint="Sent to the node and never kept by EasyManager." error={upErr.find((e) => e.startsWith("The key"))}>
                    <Textarea rows={8} value={pkey} disabled={!can} className="mono text-[12px]" autoComplete="off" onChange={(e) => setPkey(e.target.value)} />
                  </Field>
                </div>
              )}
            </>
          )}
          <Field label="Client CA (PEM, Optional)" hint="The CA certificate(s) that signed the access points' (or the controller's) certificates. It cannot be made here.">
            <Textarea rows={5} value={ca} disabled={!can} className="mono text-[12px]" onChange={(e) => setCa(e.target.value)} />
          </Field>
          <ErrorBox error={stage.error ? errorMessage(stage.error) : undefined} />
          <Button variant="primary" disabled={!can || !stageOk} loading={stage.isPending} onClick={() => stage.mutate()}>Stage</Button>
        </div>
      </Section>
    </div>
  );
}

// ---------------------------------------------------------------- 6. tunnel settings

export function AgwTunnelSettingsPage({ nodes }: { nodes: AgwNode[] }) {
  const s = useSiteKeysOnNodes(nodes);
  return (
    <div className="space-y-4">
      <Callout tone="info" title="SoftGRE And EoGRE">The gateway tells SoftGRE and EoGRE tunnels apart by itself, so there is no setting for the type. Set the type on the access points: the SSID's tunnel profile, pointed at the endpoint address below.</Callout>
      <SiteKeysCard title="Tunnel" description="The Tunnel access mode's terminator. Saved on every node. A change restarts the daemon." forms={TUNNEL_KEYS} s={s} />
      <SiteKeysCard title="Client Addressing" description="The access side the gateway builds for Tunnel and VLAN modes: its bridge, the clients' network and DHCP." forms={ACCESS_SIDE_KEYS} s={s} />
    </div>
  );
}

// ---------------------------------------------------------------- 7. certificates (the management API's own)

interface TlsView {
  certificate: { subject: string; dns_names: string[]; ips: string[]; not_before: string; not_after: string; fingerprint: string; spki: string; next_spki?: string; next_fingerprint?: string };
  staged?: { source: string; fingerprint: string; spki: string; not_after: string; staged_at: string; key_changed: boolean; acks?: Record<string, string> } | null;
}
interface PinRollResult {
  node: string;
  next_spki: string;
  next_fingerprint: string;
  recorded: boolean;
  acknowledged: boolean;
  activated: boolean;
  warnings: string[];
}

export function AgwCertificatesPage({ node }: { node: AgwNode }) {
  const qc = useQueryClient();
  const can = useCan()(CLUSTER_CONTROL);
  const key = ["agw-tls", node];
  const q = useQuery({ queryKey: key, queryFn: () => agwFetch<TlsView>(node, "/api/v1/tls"), refetchInterval: 15000, retry: false });
  const [source, setSource] = useState<"issue" | "upload">("issue");
  const [dns, setDns] = useState("");
  const [ips, setIps] = useState("");
  const [cert, setCert] = useState("");
  const [pkey, setPkey] = useState("");
  const [last, setLast] = useState<PinRollResult | null>(null);
  const roll = useMutation({
    mutationFn: (activate: boolean) =>
      agwApi<PinRollResult>("cluster/pins/roll", {
        method: "POST",
        // Activate switches to the certificate the node staged already; staging makes a new one
        body: activate
          ? { node: `agw-${node}`, activate_staged: true }
          : { node: `agw-${node}`, source, dns_names: splitList(dns), ips: splitList(ips), certificate: source === "upload" ? cert : undefined, key: source === "upload" ? pkey : undefined },
      }),
    onSuccess: (r, activate) => {
      setLast(r);
      toast.success(activate ? "The node serves the new certificate" : "Staged and acknowledged");
      if (activate) setPkey("");
      void qc.invalidateQueries({ queryKey: key });
    },
  });
  const upErr = source === "upload" ? uploadErrors(cert, pkey) : [];
  if (q.isLoading) return <Spinner className="m-4" />;
  if (q.error) return <ErrorBox error={q.error} />;
  const v = q.data!;
  const c = v.certificate;
  const days = Math.floor((new Date(c.not_after).getTime() - Date.now()) / 86400000);
  return (
    <div className="space-y-4">
      <Callout tone="info" title="Why The Pin Matters">
        EasyManager trusts a node by the key it pinned. Rotating through this page makes EasyManager record the next key and acknowledge it before the node switches, so it keeps trusting the node. Changing the certificate any other way locks EasyManager out until the node is pinned again.
      </Callout>
      <Section title={`Served Certificate On ${agwNodeName(node)}`} description="The certificate of the node's management API.">
        <div className="space-y-2">
          <div className="flex flex-wrap gap-2">
            <Badge tone={daysTone(days)}>{`Days Left: ${days}`}</Badge>
          </div>
          <dl className="grid grid-cols-[10rem_1fr] gap-x-3 gap-y-1">
            {([["Subject", c.subject], ["DNS Names", c.dns_names.join(", ") || "None"], ["IP Addresses", c.ips.join(", ") || "None"], ["Not Before", new Date(c.not_before).toLocaleString()], ["Not After", new Date(c.not_after).toLocaleString()], ["SHA-256 Fingerprint", c.fingerprint], ["Key (SPKI)", c.spki]] as [string, string][]).map(([k, val]) => (
              <div key={k} className="contents">
                <dt className="text-fg-muted">{k}</dt>
                <dd className="mono break-all">{val}</dd>
              </div>
            ))}
          </dl>
        </div>
      </Section>
      {v.staged && (
        <Section title="Staged On The Node" description="Made on the node, not in use yet.">
          <div className="space-y-2">
            <div className="flex flex-wrap gap-2">
              <Badge tone="neutral">{`Source: ${v.staged.source === "upload" ? "Upload" : "Issue"}`}</Badge>
              <Badge tone={v.staged.key_changed ? "warn" : "ok"}>{`Key Changed: ${v.staged.key_changed ? "Yes" : "No"}`}</Badge>
              <Badge tone={Object.keys(v.staged.acks ?? {}).includes("owner") ? "ok" : "warn"}>{`Acknowledged: ${Object.keys(v.staged.acks ?? {}).includes("owner") ? "Yes" : "No"}`}</Badge>
            </div>
            <dl className="grid grid-cols-[10rem_1fr] gap-x-3 gap-y-1">
              <dt className="text-fg-muted">Not After</dt>
              <dd>{new Date(v.staged.not_after).toLocaleString()}</dd>
              <dt className="text-fg-muted">SHA-256 Fingerprint</dt>
              <dd className="mono break-all">{v.staged.fingerprint}</dd>
              <dt className="text-fg-muted">Key (SPKI)</dt>
              <dd className="mono break-all">{v.staged.spki}</dd>
            </dl>
          </div>
        </Section>
      )}
      <Section title="Rotate The Certificate" description="Stage And Acknowledge makes the next key and has EasyManager accept it; the node keeps serving the old one. Activate then switches the node to the staged certificate.">
        <div className="space-y-3">
          <Field label="Source" hint="Issue makes a new self-signed certificate and key on the node. Upload sends your certificate and key.">
            <Select value={source} disabled={!can} onChange={(e) => setSource(e.target.value as "issue" | "upload")}>
              <option value="issue">Issue On The Node</option>
              <option value="upload">Upload</option>
            </Select>
          </Field>
          {source === "issue" ? (
            <div className="grid gap-3 md:grid-cols-2">
              <Field label="DNS Names" hint="Empty keeps the served certificate's names. Separated by commas, spaces or lines.">
                <Textarea rows={3} value={dns} disabled={!can} className="mono" onChange={(e) => setDns(e.target.value)} />
              </Field>
              <Field label="IP Addresses" hint="Empty keeps the served certificate's addresses. Separated by commas, spaces or lines.">
                <Textarea rows={3} value={ips} disabled={!can} className="mono" onChange={(e) => setIps(e.target.value)} />
              </Field>
            </div>
          ) : (
            <div className="grid gap-3 md:grid-cols-2">
              <Field label="Certificate (PEM)" hint="The certificate chain, leaf first." error={cert ? upErr.find((e) => e.startsWith("The certificate")) : undefined}>
                <Textarea rows={8} value={cert} disabled={!can} className="mono text-[12px]" onChange={(e) => setCert(e.target.value)} />
              </Field>
              <Field label="Private Key (PEM)" hint="Sent to the node and never kept by EasyManager." error={pkey ? upErr.find((e) => e.startsWith("The key")) : undefined}>
                <Textarea rows={8} value={pkey} disabled={!can} className="mono text-[12px]" autoComplete="off" onChange={(e) => setPkey(e.target.value)} />
              </Field>
            </div>
          )}
          <ErrorBox error={roll.error ? errorMessage(roll.error) : undefined} />
          {last && (
            <div className="flex flex-wrap items-center gap-2">
              <Badge tone={last.recorded ? "ok" : "err"}>{`Recorded: ${last.recorded ? "Yes" : "No"}`}</Badge>
              <Badge tone={last.acknowledged ? "ok" : "err"}>{`Acknowledged: ${last.acknowledged ? "Yes" : "No"}`}</Badge>
              <Badge tone={last.activated ? "ok" : "neutral"}>{`Activated: ${last.activated ? "Yes" : "No"}`}</Badge>
              {last.warnings.map((w) => (
                <span key={w} className="text-xs text-warn">{w}</span>
              ))}
            </div>
          )}
          <div className="flex flex-wrap gap-2">
            <Button disabled={!can || upErr.length > 0} loading={roll.isPending && roll.variables === false} onClick={() => roll.mutate(false)}>Stage And Acknowledge</Button>
            <Button variant="primary" disabled={!can || !v.staged} loading={roll.isPending && roll.variables === true} onClick={() => roll.mutate(true)}>Activate</Button>
          </div>
        </div>
      </Section>
    </div>
  );
}

// The job a change of an OS setting starts, followed live: its state and
// progress, its log tail, and for a change that waits for a confirm (access,
// firewall, management NIC) the same Keep or Revert countdown the L3 network
// has. Used by every OS settings panel, for EasyManager's own node and for the
// ePDG nodes alike (the OsClient does the difference).
import { useEffect, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ExternalLink, RotateCcw, X } from "lucide-react";
import { toast } from "sonner";
import { Badge, Button, Callout, Card, CardHeader, Dialog, ErrorBox } from "@/components/ui";
import { secondsLeft } from "@/lib/network";
import { confirmHere, confirmWords, isFinished, jobStateLabel, jobStateTone, newAddressUrl, type ConfirmKind, type JobRef, type OsJob } from "@/lib/osjobs";
import type { OsClient } from "@/lib/osclient";

/** useJob follows a job once a second until it ends (a lost connection while a NIC changes is retried). */
export function useJob(client: OsClient, id: string | null) {
  return useQuery({
    queryKey: ["os-job", client.id, id],
    queryFn: () => client.job(id as string),
    enabled: !!id,
    retry: true,
    retryDelay: 1000,
    refetchInterval: (q) => (q.state.data && isFinished(q.state.data.state) ? false : 1000),
  });
}

/** usePending finds the change of a kind that already waits for its confirm (after a reload, or on the new address). */
export function usePending(client: OsClient, kind: ConfirmKind) {
  return useQuery({
    queryKey: ["os-pending", client.id, kind],
    queryFn: () => client.pending(kind),
    refetchInterval: 3000,
    retry: false,
  });
}

/** useChange keeps the job a panel started and refreshes the panel's queries when it ends. */
export function useChange(client: OsClient, invalidate: string[][]) {
  const qc = useQueryClient();
  const [id, setId] = useState<string | null>(null);
  const start = (ref: JobRef) => {
    if (ref.job_id) setId(ref.job_id);
    else toast.success("Nothing changed");
    for (const k of invalidate) void qc.invalidateQueries({ queryKey: [...k, client.id] });
  };
  const finished = (j: OsJob) => {
    for (const k of invalidate) void qc.invalidateQueries({ queryKey: [...k, client.id] });
    void qc.invalidateQueries({ queryKey: ["os-pending", client.id] });
    if (j.state === "succeeded") toast.success("Applied");
    else if (j.state === "reverted") toast.message("The change was reverted");
    else if (j.state === "failed") toast.error(j.error || "The change failed");
  };
  return { id, start, finished, clear: () => setId(null) };
}

function Bar({ value }: { value: number }) {
  return (
    <div className="h-1.5 w-full overflow-hidden rounded-full bg-line" role="progressbar" aria-valuenow={value} aria-valuemin={0} aria-valuemax={100}>
      <div className="h-full bg-accent transition-all" style={{ width: `${Math.max(3, Math.min(100, value))}%` }} />
    </div>
  );
}

/** ConfirmDialog is "Keep These Settings?" with its countdown: reverting at 0. */
export function ConfirmDialog({ client, job, fetchedAt, onDone, what }: { client: OsClient; job: OsJob; fetchedAt: number; onDone: () => void; what: string }) {
  const [now, setNow] = useState(() => Date.now());
  const [closed, setClosed] = useState(false);
  useEffect(() => {
    const t = setInterval(() => setNow(Date.now()), 500);
    return () => clearInterval(t);
  }, []);
  const here = client.confirmFromHere || confirmHere(job.confirm_on, window.location.hostname);
  const left = secondsLeft(job.seconds_left, fetchedAt, now);
  const keep = useMutation({ mutationFn: () => client.confirm(job), onSuccess: onDone });
  const revert = useMutation({ mutationFn: () => client.revert(job), onSuccess: onDone });
  const busy = keep.isPending || revert.isPending;
  const urgent = left <= 15;
  return (
    <Dialog
      open={!closed}
      onOpenChange={(o) => here || setClosed(!o)}
      title="Keep These Settings?"
      description={`The ${what} was applied. If it works, keep it; without an answer the previous settings are restored on their own.`}
      footer={
        <>
          <Button onClick={() => revert.mutate()} disabled={busy}>
            <RotateCcw className="size-3.5" /> Revert Now
          </Button>
          {here ? (
            <Button variant="primary" onClick={() => keep.mutate()} loading={keep.isPending} disabled={left <= 0 || revert.isPending}>
              Keep Settings
            </Button>
          ) : (
            <Button onClick={() => setClosed(true)}>Close</Button>
          )}
        </>
      }
    >
      <div className="space-y-3 text-sm">
        <p className={urgent ? "text-lg font-semibold text-err" : "text-lg font-semibold text-warn"} role="timer" aria-live="polite">
          {confirmWords(job, fetchedAt, now)}
        </p>
        {here ? (
          <p className="text-fg-muted">If this page stopped answering, the change cut you off. Wait for the countdown: the previous settings return by themselves.</p>
        ) : (
          <div className="space-y-2">
            <Callout tone="warn" title="Keep It on the New Address">
              The host was given a new address and the confirm has to arrive on it, which proves the new path works. Open this page on the new address and press Keep there; if you do nothing, the old address returns when the countdown ends.
            </Callout>
            <ul className="space-y-1">
              {job.confirm_on.map((a) => (
                <li key={a}>
                  <a className="mono inline-flex items-center gap-1 text-accent underline" href={newAddressUrl(a, window.location.port)}>
                    {newAddressUrl(a, window.location.port)} <ExternalLink className="size-3" aria-hidden />
                  </a>
                </li>
              ))}
            </ul>
          </div>
        )}
        <ErrorBox error={keep.error ?? revert.error} />
      </div>
    </Dialog>
  );
}

/**
 * JobFollower shows a job the panel started: state, progress and log. A job that waits for a confirm opens the countdown.
 * onFinished runs once when the job ends.
 */
export function JobFollower({ client, id, onFinished, onClose, what = "change" }: { client: OsClient; id: string; onFinished?: (j: OsJob) => void; onClose: () => void; what?: string }) {
  const q = useJob(client, id);
  const qc = useQueryClient();
  const j = q.data;
  const told = useRef("");
  useEffect(() => {
    if (j && isFinished(j.state) && told.current !== `${j.id}:${j.state}`) {
      told.current = `${j.id}:${j.state}`;
      onFinished?.(j);
    }
  }, [j?.id, j?.state]); // eslint-disable-line react-hooks/exhaustive-deps
  if (!j) return q.error ? <ErrorBox error={q.error} /> : <Card><div className="px-4 py-3 text-[13px] text-fg-muted">Waiting for the job to start...</div></Card>;
  const done = isFinished(j.state);
  return (
    <>
      <Card data-job={j.id}>
        <CardHeader
          title={
            <span className="flex flex-wrap items-center gap-2">
              Job: {j.kind || what}
              <Badge tone={jobStateTone(j.state)}>{jobStateLabel(j.state)}</Badge>
            </span>
          }
          description={j.step || undefined}
          actions={
            done ? (
              <Button size="sm" onClick={onClose}>
                <X className="size-3.5" /> Dismiss
              </Button>
            ) : undefined
          }
        />
        <div className="space-y-2 px-4 pb-3">
          {!done && <Bar value={j.progress} />}
          {j.error && <ErrorBox error={j.error} />}
          {j.log_tail.length > 0 && <pre className="mono max-h-48 overflow-auto rounded-md border border-line bg-surface-2 p-3 text-[12px] whitespace-pre-wrap">{j.log_tail.join("\n")}</pre>}
        </div>
      </Card>
      {j.state === "awaiting_confirm" && (
        <ConfirmDialog client={client} job={j} fetchedAt={q.dataUpdatedAt} what={what} onDone={() => void qc.invalidateQueries({ queryKey: ["os-job", client.id, id] })} />
      )}
    </>
  );
}

/** PendingFollower follows a change that already waits for its confirm (found by usePending). */
export function PendingFollower({ client, kind, what }: { client: OsClient; kind: ConfirmKind; what: string }) {
  const p = usePending(client, kind);
  const [dismissed, setDismissed] = useState<string>("");
  const qc = useQueryClient();
  if (!p.data || dismissed === p.data.id) return null;
  return (
    <JobFollower
      client={client}
      id={p.data.id}
      what={what}
      onClose={() => setDismissed(p.data!.id)}
      onFinished={() => void qc.invalidateQueries({ queryKey: ["os-pending", client.id, kind] })}
    />
  );
}

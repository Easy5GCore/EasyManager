import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { toast } from "sonner";
import {
  AlertTriangle,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  Circle,
  Copy,
  Database,
  FileMinus2,
  FilePen,
  FilePlus2,
  FileSearch,
  Flag,
  Info,
  KeyRound,
  Loader2,
  RotateCcw,
  Search,
  Server,
  SkipForward,
  SquareTerminal,
  XCircle,
} from "lucide-react";
import { api, unwrap, type Job, type JobEvent } from "@/lib/api";
import { socket } from "@/lib/ws";
import { cn } from "@/lib/utils";
import {
  Badge,
  Button,
  Callout,
  Card,
  CardHeader,
  Empty,
  ErrorBox,
  Input,
  Segmented,
  Spinner,
  Switch,
  Tip,
} from "@/components/ui";

type JobStep = Job["steps"][number];

/* ---------- formatting ---------- */

/** plural renders "1 event" / "3 events". */
export function plural(n: number, one: string, many = one + "s") {
  return `${n} ${n === 1 ? one : many}`;
}

/** fmtMs renders a duration: 820 ms, 12.4 s, 3m 05s, 1h 02m. */
export function fmtMs(ms?: number | null) {
  if (ms == null || ms < 0 || !Number.isFinite(ms)) return "—";
  if (ms < 1000) return `${Math.round(ms)} ms`;
  const s = ms / 1000;
  if (s < 60) return `${s.toFixed(1)} s`;
  const m = Math.floor(s / 60);
  if (m < 60) return `${m}m ${String(Math.floor(s % 60)).padStart(2, "0")}s`;
  return `${Math.floor(m / 60)}h ${String(m % 60).padStart(2, "0")}m`;
}

/** jobDuration is finished − started, or now − started while running. */
export function jobDuration(
  started?: string | null,
  finished?: string | null,
  now = Date.now(),
) {
  if (!started) return undefined;
  const a = new Date(started).getTime();
  const b = finished ? new Date(finished).getTime() : now;
  // A browser clock behind the server's would show a negative time.
  return Math.max(0, b - a);
}

function clock(ts: string) {
  const d = new Date(ts);
  const p = (n: number, w = 2) => String(n).padStart(w, "0");
  return `${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}.${p(d.getMilliseconds(), 3)}`;
}

function shortSha(s?: string) {
  return s ? s.slice(0, 12) : "—";
}

function fmtSize(n?: number | null) {
  if (n == null) return "—";
  if (n < 1024) return `${n} B`;
  if (n < 1 << 20) return `${(n / 1024).toFixed(1)} KiB`;
  return `${(n / (1 << 20)).toFixed(1)} MiB`;
}

function copy(text: string, what = "Copied") {
  void navigator.clipboard?.writeText(text).then(
    () => toast.success(what),
    () => toast.error("Copying failed"),
  );
}

/* ---------- live data ---------- */

/** useJobEvents loads a job's event log and, while the job runs, appends
 *  events pushed over the WebSocket. A poll catches events a slow socket
 *  dropped; events are de-duplicated by ID. */
export function useJobEvents(id: number, live: boolean) {
  const [events, setEvents] = useState<JobEvent[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<unknown>();
  const st = useRef({
    id,
    byId: new Map<number, JobEvent>(),
    last: 0,
    pending: [] as JobEvent[],
    fetching: false,
  });

  const flush = useCallback(() => {
    const s = st.current;
    if (!s.pending.length) return;
    let added = false;
    for (const e of s.pending) {
      if (!e.id || s.byId.has(e.id)) continue;
      s.byId.set(e.id, e);
      added = true;
    }
    s.pending = [];
    if (added)
      setEvents(Array.from(s.byId.values()).sort((a, b) => a.id - b.id));
  }, []);

  const fetchNew = useCallback(async () => {
    const s = st.current;
    if (s.fetching) return;
    s.fetching = true;
    const forId = s.id;
    try {
      for (;;) {
        const page = await unwrap(
          api.GET("/jobs/{id}/events", {
            params: {
              path: { id: forId },
              query: { after: s.last, limit: 2000 },
            },
          }),
        );
        if (st.current.id !== forId) return;
        s.pending.push(...page.events);
        s.last = Math.max(s.last, page.last);
        if (!page.more) break;
      }
      setError(undefined);
    } catch (e) {
      setError(e);
    } finally {
      s.fetching = false;
      flush();
      setLoading(false);
    }
  }, [flush]);

  useEffect(() => {
    st.current = {
      id,
      byId: new Map(),
      last: 0,
      pending: [],
      fetching: false,
    };
    setEvents([]);
    setLoading(true);
    void fetchNew();
  }, [id, fetchNew]);

  useEffect(() => {
    if (!live) {
      // The job ended (or never ran here): pick up the tail.
      void fetchNew();
      return;
    }
    const unsub = socket.subscribe(`job:${id}`, (e) => {
      if (e.type === "event" && e.data)
        st.current.pending.push(e.data as JobEvent);
    });
    const f = window.setInterval(flush, 250);
    const p = window.setInterval(() => void fetchNew(), 3000);
    return () => {
      unsub();
      window.clearInterval(f);
      window.clearInterval(p);
    };
  }, [id, live, flush, fetchNew]);

  return { events, loading, error };
}

/* ---------- icons ---------- */

const levelText: Record<string, string> = {
  debug: "text-fg-subtle",
  info: "text-fg-muted",
  warn: "text-warn",
  error: "text-err",
};

function EventIcon({ e }: { e: JobEvent }) {
  const cls = cn("size-3.5 shrink-0", levelText[e.level] ?? "text-fg-muted");
  if (e.level === "error" && e.kind !== "step")
    return <XCircle className={cls} />;
  switch (e.kind) {
    case "step":
      if (e.action === "undo" || e.action === "undone")
        return <RotateCcw className={cls} />;
      if (e.action === "skip") return <SkipForward className={cls} />;
      if (e.level === "error") return <XCircle className={cls} />;
      return <Flag className={cls} />;
    case "command":
      return <SquareTerminal className={cls} />;
    case "service":
      return <Server className={cls} />;
    case "database":
      return <Database className={cls} />;
    case "file":
      if (e.action === "created") return <FilePlus2 className={cls} />;
      if (e.action === "removed") return <FileMinus2 className={cls} />;
      return <FilePen className={cls} />;
    case "read":
      return <FileSearch className={cls} />;
    case "secret":
      return <KeyRound className={cls} />;
    case "warning":
      return <AlertTriangle className={cls} />;
    case "error":
      return <XCircle className={cls} />;
  }
  return <Info className={cls} />;
}

export function StepStatusIcon({ status }: { status: string }) {
  switch (status) {
    case "succeeded":
      return <CheckCircle2 className="size-4 text-ok" />;
    case "failed":
    case "compensation_failed":
      return <XCircle className="size-4 text-err" />;
    case "running":
      return <Loader2 className="size-4 animate-spin text-info" />;
    case "compensated":
      return <RotateCcw className="size-4 text-warn" />;
    case "skipped":
      return <SkipForward className="size-4 text-fg-subtle" />;
  }
  return <Circle className="size-4 text-fg-subtle" />;
}

const stepStatusLabel: Record<string, string> = {
  pending: "pending",
  running: "running",
  succeeded: "succeeded",
  failed: "failed",
  skipped: "skipped",
  compensated: "rolled back",
  compensation_failed: "rollback failed",
};

const stepTone = (s: string) =>
  s === "succeeded"
    ? ("ok" as const)
    : s === "failed" || s === "compensation_failed"
      ? ("err" as const)
      : s === "compensated"
        ? ("warn" as const)
        : s === "running"
          ? ("info" as const)
          : ("neutral" as const);

/* ---------- timeline ---------- */

type Level = "all" | "info" | "problems";
const levelRank: Record<string, number> = {
  debug: 0,
  info: 1,
  warn: 2,
  error: 3,
};

function matches(e: JobEvent, level: Level, q: string) {
  const r = levelRank[e.level] ?? 1;
  if (level === "info" && r < 1) return false;
  if (level === "problems" && r < 2) return false;
  if (!q) return true;
  const hay = [
    e.message,
    e.command,
    e.output,
    e.path,
    e.unit,
    e.database,
    e.state,
    ...Object.values(e.fields ?? {}),
  ]
    .filter(Boolean)
    .join("\n")
    .toLowerCase();
  return hay.includes(q);
}

type Group = {
  key: string;
  title: string;
  step?: JobStep;
  events: JobEvent[];
};

function groupEvents(job: Job, events: JobEvent[]): Group[] {
  const before: JobEvent[] = [];
  const after: JobEvent[] = [];
  const bySeq = new Map<number, JobEvent[]>();
  let seenStep = false;
  for (const e of events) {
    if (e.seq < 0) {
      (seenStep ? after : before).push(e);
      continue;
    }
    seenStep = true;
    let l = bySeq.get(e.seq);
    if (!l) bySeq.set(e.seq, (l = []));
    l.push(e);
  }
  const out: Group[] = [];
  if (before.length)
    out.push({ key: "before", title: "Before the steps", events: before });
  for (const s of job.steps ?? [])
    out.push({
      key: `s${s.seq}`,
      title: s.name,
      step: s,
      events: bySeq.get(s.seq) ?? [],
    });
  if (after.length) out.push({ key: "after", title: "Outcome", events: after });
  return out;
}

function hasDetails(e: JobEvent) {
  return !!(
    e.output ||
    (e.command && !e.message.includes(e.command)) ||
    (e.fields && Object.keys(e.fields).length) ||
    e.sha_before ||
    e.sha_after
  );
}

function EventRow({
  e,
  showAll,
  onShowFile,
  rowRef,
}: {
  e: JobEvent;
  showAll: boolean;
  onShowFile?: (path: string) => void;
  rowRef?: React.Ref<HTMLLIElement>;
}) {
  const failed =
    e.level === "error" || (e.exit_code != null && e.exit_code !== 0);
  const [open, setOpen] = useState<boolean | undefined>(undefined);
  const details = hasDetails(e);
  const expanded = details && (open ?? (showAll || (failed && !!e.output)));
  return (
    <li
      ref={rowRef}
      className={cn(
        "group rounded-md px-2 py-1",
        e.level === "error" && "bg-err-soft/40",
        e.level === "warn" && "bg-warn-soft/40",
        e.phase === "undo" && "border-l-2 border-warn/60",
      )}
    >
      <div className="flex items-start gap-2">
        <span className="mono w-[86px] shrink-0 pt-px text-[11.5px] text-fg-subtle tabular-nums">
          {clock(e.ts)}
        </span>
        <span className="pt-0.5">
          <EventIcon e={e} />
        </span>
        <div className="min-w-0 flex-1">
          <button
            type="button"
            disabled={!details}
            onClick={() => setOpen(!expanded)}
            className={cn(
              "flex w-full items-start gap-1 text-left text-[12.5px] break-words",
              e.level === "debug" ? "text-fg-muted" : "text-fg",
              e.level === "error" && "text-err",
              details ? "cursor-pointer" : "cursor-default",
            )}
          >
            <span className="min-w-0 flex-1 whitespace-pre-wrap">
              {e.phase === "undo" && (
                <Badge tone="warn" className="mr-1.5 px-1.5 py-0 text-[10.5px]">
                  rollback
                </Badge>
              )}
              {e.message}
            </span>
            {details &&
              (expanded ? (
                <ChevronDown className="mt-0.5 size-3.5 shrink-0 text-fg-subtle" />
              ) : (
                <ChevronRight className="mt-0.5 size-3.5 shrink-0 text-fg-subtle" />
              ))}
          </button>
          {e.kind === "file" &&
            e.path &&
            onShowFile &&
            e.action !== "unchanged" && (
              <button
                type="button"
                onClick={() => onShowFile(e.path!)}
                className="text-[11.5px] text-accent hover:underline"
              >
                View diff
              </button>
            )}
          {expanded && <EventDetails e={e} />}
        </div>
        {e.duration_ms ? (
          <span className="mono shrink-0 pt-px text-[11.5px] text-fg-subtle tabular-nums">
            {fmtMs(e.duration_ms)}
          </span>
        ) : null}
      </div>
    </li>
  );
}

function EventDetails({ e }: { e: JobEvent }) {
  const fields = Object.entries(e.fields ?? {}).sort(([a], [b]) =>
    a.localeCompare(b),
  );
  return (
    <div className="mt-1.5 mb-1 space-y-1.5 text-[12px]">
      {e.command && (
        <div className="flex items-start gap-1.5">
          <pre className="mono min-w-0 flex-1 overflow-x-auto rounded border border-line bg-surface-2 px-2 py-1 text-[11.5px] whitespace-pre-wrap text-fg">
            $ {e.command}
          </pre>
          <Tip content="Copy the command">
            <Button
              size="icon"
              variant="ghost"
              className="size-6"
              onClick={() => copy(e.command!, "Command copied")}
            >
              <Copy className="size-3.5" />
            </Button>
          </Tip>
        </div>
      )}
      {(e.exit_code != null || e.duration_ms != null) &&
        e.kind === "command" && (
          <p className="text-fg-muted">
            {e.exit_code != null && (
              <>
                exit code{" "}
                <span
                  className={cn(
                    "mono",
                    e.exit_code === 0 ? "text-ok" : "text-err",
                  )}
                >
                  {e.exit_code}
                </span>
              </>
            )}
            {e.duration_ms != null && <> · {fmtMs(e.duration_ms)}</>}
          </p>
        )}
      {(e.sha_before || e.sha_after) && (
        <p className="mono text-[11.5px] text-fg-muted">
          sha256 {shortSha(e.sha_before)} → {shortSha(e.sha_after)}
          {e.size != null && <> · {fmtSize(e.size)}</>}
          {e.mode && <> · {e.mode}</>}
          {e.owner && <> · {e.owner}</>}
        </p>
      )}
      {fields.length > 0 && (
        <dl className="grid grid-cols-[minmax(110px,max-content)_1fr] gap-x-3 gap-y-0.5">
          {fields.map(([k, v]) => (
            <div key={k} className="contents">
              <dt className="text-fg-muted">{k}</dt>
              <dd className="mono text-[11.5px] break-words whitespace-pre-wrap text-fg">
                {v}
              </dd>
            </div>
          ))}
        </dl>
      )}
      {e.output && (
        <div className="relative">
          <pre className="mono max-h-96 overflow-auto rounded border border-line bg-surface-2 px-2.5 py-1.5 text-[11.5px] leading-[1.45] whitespace-pre text-fg">
            {e.output}
          </pre>
          <div className="absolute top-1 right-1 flex items-center gap-1">
            {e.output_bytes ? (
              <Badge tone="warn" className="text-[10.5px]">
                trimmed from {fmtSize(e.output_bytes)}
              </Badge>
            ) : null}
            <Tip content="Copy the output">
              <Button
                size="icon"
                variant="secondary"
                className="size-6"
                onClick={() => copy(e.output!, "Output copied")}
              >
                <Copy className="size-3.5" />
              </Button>
            </Tip>
          </div>
        </div>
      )}
    </div>
  );
}

function StepHeader({
  g,
  index,
  total,
  open,
  onToggle,
  shown,
  now,
}: {
  g: Group;
  index: number;
  total: number;
  open: boolean;
  onToggle: () => void;
  shown: number;
  now: number;
}) {
  const s = g.step;
  const warns = g.events.filter((e) => e.level === "warn").length;
  const errs = g.events.filter((e) => e.level === "error").length;
  const dur = s ? jobDuration(s.started_at, s.finished_at, now) : undefined;
  return (
    <button
      type="button"
      onClick={onToggle}
      className={cn(
        "flex w-full items-start gap-2.5 px-3 py-2 text-left hover:bg-surface-2/60",
        s?.status === "running" && "bg-info-soft/40",
      )}
    >
      <span className="mt-px">
        {open ? (
          <ChevronDown className="size-4 text-fg-subtle" />
        ) : (
          <ChevronRight className="size-4 text-fg-subtle" />
        )}
      </span>
      <span className="mt-px">
        {s ? (
          <StepStatusIcon status={s.status} />
        ) : (
          <Flag className="size-4 text-fg-subtle" />
        )}
      </span>
      <div className="min-w-0 flex-1">
        <p
          className={cn(
            "text-[13px] font-medium",
            s?.status === "pending" ? "text-fg-subtle" : "text-fg",
          )}
        >
          {s && (
            <span className="mono mr-1.5 text-fg-subtle">
              {index}/{total}
            </span>
          )}
          {g.title}
        </p>
        {s?.detail && <p className="text-[12px] text-fg-muted">{s.detail}</p>}
        {s?.error && (
          <p className="mono mt-0.5 text-[12px] whitespace-pre-wrap text-err">
            {s.error}
          </p>
        )}
      </div>
      <div className="flex shrink-0 flex-wrap items-center justify-end gap-1.5">
        {errs > 0 && <Badge tone="err">{plural(errs, "error")}</Badge>}
        {warns > 0 && <Badge tone="warn">{plural(warns, "warning")}</Badge>}
        <span className="text-[11.5px] text-fg-subtle">
          {shown === g.events.length
            ? plural(g.events.length, "event")
            : `${shown} of ${g.events.length} events`}
        </span>
        {s && s.status !== "succeeded" && s.status !== "pending" && (
          <Badge tone={stepTone(s.status)}>
            {stepStatusLabel[s.status] ?? s.status}
          </Badge>
        )}
        {dur != null && (
          <span className="mono w-16 text-right text-[11.5px] text-fg-muted tabular-nums">
            {fmtMs(dur)}
          </span>
        )}
      </div>
    </button>
  );
}

/** JobTimeline shows the steps as an expandable timeline with their events. */
export function JobTimeline({
  job,
  events,
  loading,
  error,
  onShowFile,
}: {
  job: Job;
  events: JobEvent[];
  loading: boolean;
  error: unknown;
  onShowFile?: (path: string) => void;
}) {
  const live = !job.finished_at;
  const [level, setLevel] = useState<Level>("info");
  const [query, setQuery] = useState("");
  const [showAll, setShowAll] = useState(false);
  const [follow, setFollow] = useState(true);
  const [closed, setClosed] = useState<Record<string, boolean>>({});
  const [now, setNow] = useState(() => Date.now());
  const lastRef = useRef<HTMLLIElement>(null);

  useEffect(() => {
    if (!live) return;
    const t = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(t);
  }, [live]);

  const q = query.trim().toLowerCase();
  const groups = useMemo(() => groupEvents(job, events), [job, events]);
  const filtered = useMemo(
    () =>
      groups.map((g) => ({
        g,
        shown: g.events.filter((e) => matches(e, level, q)),
      })),
    [groups, level, q],
  );
  const total = job.steps?.length ?? 0;
  const lastShownId = useMemo(() => {
    for (let i = filtered.length - 1; i >= 0; i--) {
      const s = filtered[i].shown;
      if (s.length && !closed[filtered[i].g.key]) return s[s.length - 1].id;
    }
    return 0;
  }, [filtered, closed]);

  useEffect(() => {
    if (live && follow && lastShownId)
      lastRef.current?.scrollIntoView({ block: "nearest", behavior: "smooth" });
  }, [live, follow, lastShownId]);

  const allOpen = groups.every((g) => !closed[g.key]);
  const counts = useMemo(() => {
    let warn = 0,
      err = 0,
      debug = 0;
    for (const e of events) {
      if (e.level === "warn") warn++;
      else if (e.level === "error") err++;
      else if (e.level === "debug") debug++;
    }
    return { warn, err, debug };
  }, [events]);

  return (
    <Card>
      <CardHeader
        title="Steps and events"
        description={
          loading
            ? "Loading the event log…"
            : `${events.length} events recorded${counts.debug ? ` (${counts.debug} details hidden unless “All” is selected)` : ""}`
        }
        actions={
          <>
            <Button
              size="sm"
              variant="ghost"
              onClick={() =>
                setClosed(
                  allOpen
                    ? Object.fromEntries(groups.map((g) => [g.key, true]))
                    : {},
                )
              }
            >
              {allOpen ? "Collapse all" : "Expand all"}
            </Button>
          </>
        }
      />
      <div className="flex flex-wrap items-center gap-2 border-b border-line px-3 py-2">
        <div className="relative min-w-52 flex-1">
          <Search className="pointer-events-none absolute top-2.5 left-2.5 size-3.5 text-fg-subtle" />
          <Input
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder="Search messages, commands, output, paths, units…"
            className="h-8 pl-8 text-[13px]"
          />
        </div>
        <Segmented
          value={level}
          onChange={setLevel}
          options={[
            {
              value: "all",
              label: "All",
              title: "Everything, including file reads and step markers",
            },
            { value: "info", label: "Standard" },
            {
              value: "problems",
              label: (
                <>
                  Problems
                  {counts.warn + counts.err > 0 && (
                    <span className="text-warn">
                      {counts.warn + counts.err}
                    </span>
                  )}
                </>
              ),
            },
          ]}
        />
        <label className="flex items-center gap-1.5 text-[12px] text-fg-muted">
          <Switch
            checked={showAll}
            onCheckedChange={setShowAll}
            label="Show all output"
          />
          Show all output
        </label>
        {live && (
          <label className="flex items-center gap-1.5 text-[12px] text-fg-muted">
            <Switch
              checked={follow}
              onCheckedChange={setFollow}
              label="Follow"
            />
            Follow
          </label>
        )}
      </div>
      <ErrorBox error={error} className="m-3" />
      {job.details_pruned && (
        <Callout tone="neutral" className="m-3">
          This job's detailed log was pruned: only the newest jobs keep their
          events and file diffs. The steps and their outcome are kept.
        </Callout>
      )}
      {!loading && !events.length && !job.details_pruned && !job.stats && (
        <Callout tone="neutral" className="m-3">
          This job ran before EasyManager recorded detailed job logs; only its steps
          are available.
        </Callout>
      )}
      {loading && !events.length ? (
        <Spinner className="m-6" />
      ) : (
        <ol className="divide-y divide-line">
          {filtered.map(({ g, shown }) => {
            if (q && !shown.length) return null;
            const open = !closed[g.key];
            const idx = g.step ? g.step.seq + 1 : 0;
            return (
              <li key={g.key}>
                <StepHeader
                  g={g}
                  index={idx}
                  total={total}
                  open={open}
                  shown={shown.length}
                  now={now}
                  onToggle={() => setClosed((c) => ({ ...c, [g.key]: open }))}
                />
                {open && shown.length > 0 && (
                  <ol className="space-y-px pr-3 pb-2 pl-9">
                    {shown.map((e) => (
                      <EventRow
                        key={e.id}
                        e={e}
                        showAll={showAll}
                        onShowFile={onShowFile}
                        rowRef={e.id === lastShownId ? lastRef : undefined}
                      />
                    ))}
                  </ol>
                )}
                {open && !shown.length && g.events.length > 0 && (
                  <p className="pb-2 pl-16 text-[12px] text-fg-subtle">
                    No events match the filter.
                  </p>
                )}
              </li>
            );
          })}
        </ol>
      )}
      {q &&
        filtered.every(({ shown }) => !shown.length) &&
        events.length > 0 && (
          <Empty icon={<Search className="size-5" />} title="No events match">
            Nothing in this job's log contains “{query}”.
          </Empty>
        )}
    </Card>
  );
}

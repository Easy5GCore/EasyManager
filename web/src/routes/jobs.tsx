import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { Link, useNavigate, useParams } from '@tanstack/react-router'
import { useQuery } from '@tanstack/react-query'
import { Download, ListChecks, Search } from 'lucide-react'
import { api, unwrap } from '@/lib/api'
import { actorLabel } from '@/lib/labels'
import { fmtRelative, fmtTime } from '@/lib/utils'
import { Page } from '@/components/layout/AppShell'
import { Badge, Button, Card, CardHeader, Empty, ErrorBox, Input, PageHeader, Select, Spinner, Table, Td, Th } from '@/components/ui'
import { jobStatusLabel, jobTone, useJob } from '@/components/config/JobProgress'
import { JobTimeline, fmtMs, jobDuration, plural, useJobEvents } from '@/components/jobs/JobLog'

const kindLabel: Record<string, string> = {
  'cluster.adopt': 'Cluster Adoption',
}

function useNow(active: boolean) {
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    if (!active) return
    const t = window.setInterval(() => setNow(Date.now()), 1000)
    return () => window.clearInterval(t)
  }, [active])
  return now
}

export function JobsPage() {
  const navigate = useNavigate()
  const [q, setQ] = useState('')
  const [kind, setKind] = useState('')
  const { data, error, isLoading } = useQuery({ queryKey: ['jobs'], queryFn: () => unwrap(api.GET('/jobs', { params: { query: { limit: 200 } } })), refetchInterval: 5000 })
  const running = !!data?.some((j) => !j.finished_at)
  const now = useNow(running)
  const kinds = useMemo(() => Array.from(new Set((data ?? []).map((j) => j.kind))).sort(), [data])
  const needle = q.trim().toLowerCase()
  const rows = (data ?? []).filter(
    (j) =>
      (!kind || j.kind === kind) &&
      (!needle || [j.title, j.kind, j.summary, j.created_by_name, j.trigger, j.error, String(j.id)].some((v) => v?.toLowerCase().includes(needle))),
  )
  return (
    <Page>
      <PageHeader
        icon={<ListChecks className="size-4.5" />}
        title="Jobs"
        description="Long-running operations: configuration applies, provisioning and upgrades. Open a job for everything it did: commands, services, databases and the files it changed."
      />
      <ErrorBox error={error} className="mb-4" />
      <Card>
        <div className="flex flex-wrap items-center gap-2 border-b border-line px-3 py-2">
          <div className="relative min-w-52 flex-1">
            <Search className="pointer-events-none absolute top-2.5 left-2.5 size-3.5 text-fg-subtle" />
            <Input value={q} onChange={(e) => setQ(e.target.value)} placeholder="Search jobs, users, summaries…" className="h-8 pl-8 text-[13px]" />
          </div>
          <Select value={kind} onChange={(e) => setKind(e.target.value)} className="h-8 text-[13px]" aria-label="Job type">
            <option value="">All types</option>
            {kinds.map((k) => (
              <option key={k} value={k}>
                {kindLabel[k] ?? k}
              </option>
            ))}
          </Select>
        </div>
        {isLoading ? (
          <Spinner className="m-6" />
        ) : !rows.length ? (
          <Empty icon={<ListChecks className="size-6" />} title={data?.length ? 'No jobs match' : 'No jobs yet'} />
        ) : (
          // Below 896 px of card width, who started the job, when and how
          // long it took move under its title instead of three columns.
          <div className="@container">
          <Table>
            <thead>
              <tr>
                <Th className="w-16">#</Th>
                <Th>Job</Th>
                <Th>Status</Th>
                <Th className="hidden @4xl:table-cell">Started by</Th>
                <Th className="hidden @4xl:table-cell">Started</Th>
                <Th className="hidden text-right @4xl:table-cell">Duration</Th>
                <Th>Summary</Th>
              </tr>
            </thead>
            <tbody>
              {rows.map((j) => {
                const by = actorLabel(j.created_by_name) || (j.created_by ? `user #${j.created_by}` : 'system')
                const started = <span title={fmtTime(j.started_at ?? j.created_at)}>{fmtRelative(j.started_at ?? j.created_at)}</span>
                const took = fmtMs(jobDuration(j.started_at, j.finished_at, now))
                return (
                <tr key={j.id} className="cursor-pointer hover:bg-surface-2/60" onClick={() => navigate({ to: '/jobs/$id', params: { id: String(j.id) } })}>
                  <Td className="mono text-fg-subtle">{j.id}</Td>
                  <Td>
                    <Link to="/jobs/$id" params={{ id: String(j.id) }} className="hover:text-accent" onClick={(e) => e.stopPropagation()}>
                      {j.title}
                    </Link>
                    <p className="text-[11.5px] text-fg-subtle">
                      <span className="mono">{j.kind}</span>
                      {j.trigger && <> · {j.trigger}</>}
                    </p>
                    <p className="text-[11.5px] text-fg-muted @4xl:hidden">
                      {by} · {started} · <span className="mono tabular-nums">{took}</span>
                    </p>
                  </Td>
                  <Td>
                    <Badge tone={jobTone(j.status)}>{jobStatusLabel[j.status] ?? j.status}</Badge>
                    {!j.finished_at && j.status === 'running' && <p className="mono mt-0.5 text-[11px] text-fg-subtle">{j.progress}%</p>}
                  </Td>
                  <Td className="hidden text-fg-muted @4xl:table-cell">{by}</Td>
                  <Td className="hidden text-fg-muted @4xl:table-cell">{started}</Td>
                  <Td className="mono hidden text-right text-fg-muted tabular-nums @4xl:table-cell">{took}</Td>
                  <Td className="max-w-md text-[12.5px] text-fg-muted">
                    {j.summary ? <Clamp lines={2}>{j.summary}</Clamp> : <span className="text-fg-subtle">—</span>}
                    {j.error && <Clamp lines={2} className="mt-0.5 text-[12px] text-err">{j.error}</Clamp>}
                  </Td>
                </tr>
                )
              })}
            </tbody>
          </Table>
          </div>
        )}
      </Card>
    </Page>
  )
}

/** Clamp shows text cut to a few lines with a "more" toggle when it
 * overflows (a job's summary or error), so a long error can be read in
 * the list without opening the job. */
function Clamp({ lines, className, children }: { lines: 1 | 2 | 3; className?: string; children: string }) {
  const ref = useRef<HTMLParagraphElement>(null)
  const [open, setOpen] = useState(false)
  const [over, setOver] = useState(false)
  useLayoutEffect(() => {
    const el = ref.current
    if (el && !open) setOver(el.scrollHeight > el.clientHeight + 1)
  }, [children, open])
  const clamp = { 1: 'line-clamp-1', 2: 'line-clamp-2', 3: 'line-clamp-3' }[lines]
  return (
    <div className={className}>
      <p ref={ref} className={open ? 'break-words' : clamp} title={over && !open ? children : undefined}>
        {children}
      </p>
      {(over || open) && (
        <button
          type="button"
          className="text-[11.5px] text-accent hover:underline"
          onClick={(e) => {
            e.stopPropagation()
            setOpen(!open)
          }}
        >
          {open ? 'less' : 'more'}
        </button>
      )}
    </div>
  )
}

function Meta({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div className="min-w-0">
      <dt className="text-[11.5px] text-fg-muted">{label}</dt>
      <dd className="mt-0.5 text-[13px] break-words text-fg">{children}</dd>
    </div>
  )
}

export function JobPage() {
  const { id } = useParams({ strict: false }) as { id: string }
  const jobId = Number(id)
  const job = useJob(jobId)
  const j = job.data
  const live = !!j && !j.finished_at
  const now = useNow(live)
  const ev = useJobEvents(jobId, live)

  return (
    <Page>
      <PageHeader
        icon={<ListChecks className="size-4.5" />}
        title={j ? j.title : `Job ${id}`}
        description={j ? <span className="mono">{j.kind} · #{j.id}</span> : undefined}
        actions={
          j && (
            <>
              <Badge tone={jobTone(j.status)}>{jobStatusLabel[j.status] ?? j.status}</Badge>
              <Button size="sm" onClick={() => download(`/api/v1/jobs/${j.id}/log`)}>
                <Download className="size-3.5" /> Download log
              </Button>
            </>
          )
        }
      />
      <ErrorBox error={job.error} className="mb-4" />
      {!j && job.isLoading && <Spinner className="m-6" />}
      {j && (
        <div className="space-y-4">
          <Card>
            <CardHeader title="Overview" description={j.summary || (live ? 'Running…' : undefined)} />
            <div className="px-4 py-3">
              <dl className="grid grid-cols-2 gap-x-6 gap-y-3 sm:grid-cols-3 lg:grid-cols-6">
                <Meta label="Status">
                  <Badge tone={jobTone(j.status)}>{jobStatusLabel[j.status] ?? j.status}</Badge>
                  {live && <span className="mono ml-2 text-[12px] text-fg-muted">{j.progress}%</span>}
                </Meta>
                <Meta label="Started by">{actorLabel(j.created_by_name) || (j.created_by ? `user #${j.created_by}` : 'system')}</Meta>
                <Meta label="Triggered by">{j.trigger || kindLabel[j.kind] || j.kind}</Meta>
                <Meta label="Started">
                  <span title={fmtTime(j.started_at ?? j.created_at)}>{fmtTime(j.started_at ?? j.created_at)}</span>
                </Meta>
                <Meta label="Finished">{live ? '—' : fmtTime(j.finished_at)}</Meta>
                <Meta label="Duration">
                  <span className="mono tabular-nums">{fmtMs(jobDuration(j.started_at, j.finished_at, now))}</span>
                </Meta>
              </dl>
              {live && (
                <div className="mt-3 h-1.5 overflow-hidden rounded-full bg-surface-3">
                  <div className="h-full rounded-full bg-info transition-all" style={{ width: `${j.progress}%` }} />
                </div>
              )}
              {j.stats && <StatsRow stats={j.stats} />}
              {j.error && <ErrorBox error={j.error} className="mt-3" />}
            </div>
          </Card>
          <JobTimeline job={j} events={ev.events} loading={ev.loading} error={ev.error}/>
          <Card>
            <details className="group">
              <summary className="flex cursor-pointer list-none items-center justify-between border-line px-4 py-2.5 group-open:border-b">
                <span className="text-sm font-semibold text-fg">Input and result</span>
                <span className="text-[12px] text-fg-muted">raw JSON</span>
              </summary>
              <pre className="mono max-h-[60vh] overflow-auto px-4 py-3 text-[12px] text-fg-muted">{JSON.stringify({ input: j.input, result: j.result }, null, 2)}</pre>
            </details>
          </Card>
        </div>
      )}
    </Page>
  )
}

function StatsRow({ stats }: { stats: NonNullable<NonNullable<ReturnType<typeof useJob>['data']>['stats']> }) {
  const services = Object.entries(stats.service_actions ?? {})
    .filter(([a]) => a !== 'daemon-reload')
    .sort(([a], [b]) => a.localeCompare(b))
  const verb: Record<string, string> = { restart: 'restarted', reload: 'reloaded', start: 'started', stop: 'stopped', enable: 'enabled', disable: 'disabled' }
  const items: { key: string; n: number; one: string; many?: string; tone?: 'err' | 'warn' }[] = [
    { key: 'changed', n: stats.files_created + stats.files_modified + stats.files_removed, one: 'file changed', many: 'files changed' },
    { key: 'new', n: stats.files_created, one: 'new file', many: 'new files' },
    { key: 'removed', n: stats.files_removed, one: 'file removed', many: 'files removed' },
    { key: 'unchanged', n: stats.files_unchanged, one: 'file unchanged', many: 'files unchanged' },
    { key: 'restored', n: stats.files_restored ?? 0, one: 'file restored by rollback', many: 'files restored by rollback', tone: 'warn' },
    { key: 'checks', n: stats.commands, one: 'check run', many: 'checks run' },
    { key: 'failed', n: stats.commands_failed ?? 0, one: 'check failed', many: 'checks failed', tone: 'err' },
    { key: 'db', n: stats.databases, one: 'database provisioned', many: 'databases provisioned' },
    ...services.map(([a, n]) => ({ key: `svc-${a}`, n, one: `service ${verb[a] ?? a}`, many: `services ${verb[a] ?? a}` })),
    // Starts of units that were already running (and stops of stopped
    // ones) changed nothing: shown apart so they don't read as restarts.
    { key: 'svc-running', n: stats.service_noops?.start ?? 0, one: 'service already running', many: 'services already running' },
    { key: 'svc-stopped', n: stats.service_noops?.stop ?? 0, one: 'service already stopped', many: 'services already stopped' },
    { key: 'warnings', n: stats.warnings, one: 'warning', tone: 'warn' as const },
    { key: 'errors', n: stats.errors, one: 'error', tone: 'err' as const },
    { key: 'events', n: stats.events, one: 'event' },
    { key: 'dropped', n: stats.dropped ?? 0, one: 'event over the log limit', many: 'events over the log limit', tone: 'warn' as const },
  ]
  return (
    <div className="mt-3 flex flex-wrap gap-1.5 border-t border-line pt-3">
      {items
        .filter((i) => i.n > 0)
        .map((i) => (
          <Badge key={i.key} tone={i.tone ?? 'neutral'}>
            {plural(i.n, i.one, i.many)}
          </Badge>
        ))}
    </div>
  )
}

function download(href: string) {
  const a = document.createElement('a')
  a.href = href
  a.rel = 'noopener'
  document.body.appendChild(a)
  a.click()
  a.remove()
}

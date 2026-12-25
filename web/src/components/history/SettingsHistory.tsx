import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { toast } from 'sonner'
import { CheckCircle2, FileDiff, History, KeyRound, Lock, RotateCcw, ShieldAlert, XCircle } from 'lucide-react'
import { api, errorMessage, unwrap, type Schemas } from '@/lib/api'
import { actorLabel } from '@/lib/labels'
import { cn, fmtRelative, fmtTime } from '@/lib/utils'
import { settingsRollbackBlocked, settingsSource, type SettingsKind } from '@/lib/history'
import { Badge, Button, Callout, Dialog, Empty, ErrorBox, Input, Segmented, Spinner } from '@/components/ui'
import { DiffViewer } from '@/components/monaco/editors'
import { SideNav, SideNavLabel } from '@/components/layout/SidePanel'
import { JobSteps, useJob } from '@/components/config/JobProgress'

type Version = Schemas['HistoryVersion']
type Preview = Schemas['HistoryPreview']
type Result = Schemas['HistoryRollbackResult']

const emptyText: Record<SettingsKind, string> = {
  auth: 'A version is recorded each time the sign-in policy is saved.',
}

/** The History button for a page header: opens the settings' history. */
export function HistoryButton({ kind, label = 'History' }: { kind: SettingsKind; label?: string }) {
  const [open, setOpen] = useState(false)
  return (
    <>
      <Button variant="outline" size="sm" onClick={() => setOpen(true)} title="Earlier versions of these settings, with one-click rollback">
        <History className="size-3.5" /> {label}
      </Button>
      {open && <SettingsHistoryDialog kind={kind} open onOpenChange={setOpen} />}
    </>
  )
}

/** A version's settings: what it changed, or how it differs from now. */
function VersionDiff({ kind, id }: { kind: SettingsKind; id: number }) {
  const [mode, setMode] = useState<'changed' | 'now'>('changed')
  const d = useQuery({
    queryKey: ['history', kind, 'version', id],
    queryFn: () => unwrap(api.GET('/history/{kind}/versions/{id}', { params: { path: { kind, id } } })),
  })
  if (d.isLoading) return <Spinner className="m-6" />
  if (d.error) return <ErrorBox error={d.error} className="m-4" />
  if (!d.data) return null
  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex items-center gap-3 border-b border-line px-4 py-2 text-[12px] text-fg-muted">
        <Segmented
          value={mode}
          onChange={setMode}
          options={[
            { value: 'changed', label: 'What it changed' },
            { value: 'now', label: 'Compared with now' },
          ]}
        />
        <span>{mode === 'changed' ? (d.data.previous ? 'the version before it ← → this version' : 'the first version recorded') : 'this version ← → in force now'}</span>
      </div>
      <div className="min-h-0 flex-1">
        <DiffViewer
          original={mode === 'changed' ? d.data.previous : d.data.value}
          modified={mode === 'changed' ? d.data.value : d.data.current}
          language="json"
          path={`/history/${kind}/${id}/${mode}.json`}
        />
      </div>
    </div>
  )
}

export function SettingsHistoryDialog({ kind, open, onOpenChange }: { kind: SettingsKind; open: boolean; onOpenChange: (v: boolean) => void }) {
  const list = useQuery({
    queryKey: ['history', kind],
    queryFn: () => unwrap(api.GET('/history/{kind}', { params: { path: { kind } } })),
  })
  const [sel, setSel] = useState<number>()
  const [target, setTarget] = useState<Version>()
  const versions = list.data?.versions ?? []
  const v = versions.find((x) => x.id === sel) ?? versions[0]
  const src = v ? settingsSource(v.source) : undefined
  return (
    <Dialog
      open={open}
      onOpenChange={onOpenChange}
      full
      title={`History: ${list.data?.title ?? ''}`}
      description={
        'The newest 200 versions are kept. ' +
        (list.data?.confirm
          ? 'A rollback is checked like a new change, then reverted unless you confirm it in time.'
          : 'A rollback is checked like saving the settings, and recorded as a new version.')
      }
    >
      {list.isLoading ? (
        <Spinner className="m-6" />
      ) : list.error ? (
        <ErrorBox error={list.error} />
      ) : !versions.length ? (
        <Empty icon={<History className="size-6" />} title="No versions yet">
          {emptyText[kind]}
        </Empty>
      ) : (
        <div className="flex h-full min-h-0 flex-col gap-3">
          {!list.data?.can_rollback && (
            <p className="flex items-center gap-1.5 text-[12.5px] text-fg-muted">
              <Lock className="size-3.5" /> Read-only: rolling back needs the permission to change these settings.
            </p>
          )}
          <div className="flex min-h-0 flex-1 overflow-hidden rounded-md border border-line">
            <SideNav title="Versions" label="version list" count={versions.length} auto={false} defaultWidth={320} min={248} className="border-r border-line">
              {versions.map((x) => {
                const s = settingsSource(x.source)
                return (
                  <button
                    key={x.id}
                    onClick={() => setSel(x.id)}
                    aria-current={v?.id === x.id ? 'true' : undefined}
                    className={cn('block w-full border-b border-line/60 px-3 py-2 text-left', v?.id === x.id ? 'bg-surface-3' : 'hover:bg-surface-2')}
                  >
                    <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
                      <span className="mono text-[12px] text-fg">#{x.id}</span>
                      <Badge tone={s.tone}>{s.label}</Badge>
                      {x.current && <Badge tone="ok">current</Badge>}
                      <span className="ml-auto shrink-0 text-[11.5px] text-fg-subtle" title={fmtTime(x.created)}>
                        {fmtRelative(x.created)}
                      </span>
                    </div>
                    <p className="mt-0.5 truncate text-[12px] text-fg-muted">{[actorLabel(x.actor_name), x.summary].filter(Boolean).join(' · ') || '—'}</p>
                  </button>
                )
              })}
            </SideNav>
            {v && src && (
              <div className="flex min-w-0 flex-1 flex-col">
                <div className="flex flex-wrap items-start gap-3 border-b border-line px-4 py-3">
                  <div className="min-w-0 flex-1">
                    <div className="flex items-center gap-2">
                      <h3 className="text-[14px] font-semibold">Version #{v.id}</h3>
                      <Badge tone={src.tone}>{src.label}</Badge>
                      {v.current && <Badge tone="ok">current</Badge>}
                    </div>
                    <p className="mt-0.5 text-[12.5px] text-fg-muted">
                      {fmtTime(v.created)} ({fmtRelative(v.created)}){v.actor_name ? ` · ${actorLabel(v.actor_name)}` : ''}
                      {v.job_id ? (
                        <>
                          {' · '}
                          <Link to="/jobs/$id" params={{ id: String(v.job_id) }} className="text-accent hover:underline">
                            job #{v.job_id}
                          </Link>
                        </>
                      ) : null}
                    </p>
                    {v.summary && <p className="mt-0.5 text-[12.5px] text-fg">{v.summary}</p>}
                  </div>
                  {list.data?.can_rollback && (
                    <Button variant="primary" size="sm" onClick={() => setTarget(v)} title={v.current ? 'Check whether anything differs from this version' : undefined}>
                      <RotateCcw className="size-3.5" /> Roll back to this version
                    </Button>
                  )}
                </div>
                <div className="min-h-0 flex-1">
                  <VersionDiff key={v.id} kind={kind} id={v.id} />
                </div>
              </div>
            )}
          </div>
        </div>
      )}
      {target && (
        <SettingsRollbackDialog
          kind={kind}
          version={target}
          title={list.data?.title ?? ''}
          onClose={() => setTarget(undefined)}
          onDone={() => void list.refetch()}
        />
      )}
    </Dialog>
  )
}

function List({ items, className }: { items: string[]; className?: string }) {
  return (
    <ul className={cn('mt-1 list-disc space-y-0.5 pl-5', className)}>
      {items.map((x, i) => (
        <li key={i}>{x}</li>
      ))}
    </ul>
  )
}

/** The rollback: preview, checks, confirmation, then the change's progress. */
function SettingsRollbackDialog({
  kind,
  version,
  title,
  onClose,
  onDone,
}: {
  kind: SettingsKind
  version: Version
  title: string
  onClose: () => void
  onDone: () => void
}) {
  const qc = useQueryClient()
  const [result, setResult] = useState<Result>()
  const preview = useQuery({
    queryKey: ['history', kind, 'preview', version.id],
    queryFn: () => unwrap(api.POST('/history/{kind}/versions/{id}/preview', { params: { path: { kind, id: version.id } } })),
    gcTime: 0,
    // Previewing the DNS configuration runs every component's check: only
    // when asked, not on refocus or after the rollback started.
    enabled: !result,
    refetchOnWindowFocus: false,
  })
  const [ack, setAck] = useState(false)
  const [draft, setDraft] = useState<'' | 'keep' | 'replace'>('')
  const [reason, setReason] = useState('')
  const [fileSel, setFileSel] = useState(0)
  const run = useMutation({
    mutationFn: (p: Preview) =>
      unwrap(
        api.POST('/history/{kind}/versions/{id}/rollback', {
          params: { path: { kind, id: version.id } },
          body: { expect: p.expect, reason: reason || undefined, acknowledge: ack || undefined, draft: draft || undefined },
        }),
      ),
    onSuccess: (r) => {
      setResult(r)
      onDone()
      void qc.invalidateQueries()
      if (r.status === 'done') toast.success(`${title}: rolled back to version #${version.id}`)
    },
  })
  const p = preview.data
  const blocked = p ? settingsRollbackBlocked(p, ack, draft) : 'Checking…'
  const f = p?.files[Math.min(fileSel, Math.max(0, (p?.files.length ?? 1) - 1))]

  if (result) {
    return (
      <Dialog open onOpenChange={(o) => !o && onClose()} wide title={`Roll back to version #${version.id}`} footer={<Button onClick={onClose}>Close</Button>}>
        {result.status === 'done' ? (
          <div className="space-y-3">
            <Callout tone="ok" title="Rolled back">
              {title}: now as in version #{version.id}
              {result.version_id ? `, recorded as version #${result.version_id}.` : '.'}
            </Callout>
            {result.notes.length > 0 && (
              <Callout tone="warn" title="To do">
                <List items={result.notes} />
              </Callout>
            )}
          </div>
        ) : result.job_id ? (
          <JobPending jobId={result.job_id} />
        ) : null}
      </Dialog>
    )
  }

  return (
    <Dialog
      open
      onOpenChange={(o) => !o && onClose()}
      full
      title={`Roll back to version #${version.id}`}
      description={`${title} · ${fmtTime(version.created)}${version.actor_name ? ` · ${actorLabel(version.actor_name)}` : ''}`}
      footer={
        <>
          {p && blocked && <span className="mr-auto text-[12.5px] text-fg-muted">{blocked}</span>}
          <Button variant="outline" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="primary" disabled={!p || !!blocked || run.isPending} loading={run.isPending} onClick={() => p && run.mutate(p)}>
            <RotateCcw className="size-3.5" /> {p?.confirm ? 'Roll back (confirm afterwards)' : 'Roll back'}
          </Button>
        </>
      }
    >
      {preview.isLoading ? (
        <div className="flex items-center gap-2 p-6 text-[13px] text-fg-muted">
          <Spinner /> Checking the version…
        </div>
      ) : preview.error ? (
        <ErrorBox error={preview.error} />
      ) : p ? (
        <div className="flex h-full min-h-0 flex-col gap-3 overflow-y-auto">
          {run.error && (
            <Callout tone="err" title="The rollback didn't start">
              {errorMessage(run.error)}{' '}
              <button className="text-accent hover:underline" onClick={() => void preview.refetch()}>
                Check again
              </button>
            </Callout>
          )}
          {p.unchanged && <Callout tone="info" title="Nothing to roll back">This version is what is in force.</Callout>}
          {p.blockers.length > 0 && (
            <Callout tone="err" title="The rollback can't run now">
              <List items={p.blockers} />
            </Callout>
          )}
          {p.problems.length > 0 && (
            <Callout tone="err" title="The version doesn't pass today's checks; nothing would be changed">
              <List items={p.problems} />
            </Callout>
          )}
          <div className="grid gap-3 lg:grid-cols-2">
            <div className="rounded-md border border-line px-3 py-2 text-[12.5px]">
              <p className="font-medium text-fg">What changes</p>
              {p.changes.length ? <List items={p.changes} className="mono text-[12px] text-fg-muted" /> : <p className="mt-1 text-fg-muted">No settings change.</p>}
            </div>
            <div className="space-y-3">
              {p.effects.length > 0 && (
                <Callout tone={p.confirm ? 'warn' : 'info'} title="What happens">
                  <List items={p.effects} />
                </Callout>
              )}
              {p.checks.length > 0 && (
                <div className="rounded-md border border-line px-3 py-2 text-[12.5px]">
                  <p className="font-medium text-fg">Configuration checks</p>
                  <ul className="mt-1 space-y-1">
                    {p.checks.map((c) => (
                      <li key={c.title} className="flex items-start gap-1.5">
                        {c.ok ? <CheckCircle2 className="mt-0.5 size-3.5 shrink-0 text-ok" /> : <XCircle className="mt-0.5 size-3.5 shrink-0 text-err" />}
                        <span>
                          {c.title} <span className="mono text-fg-subtle">{c.command}</span>
                          {!c.ok && c.output && <pre className="mono mt-1 max-h-32 overflow-auto whitespace-pre-wrap text-[11.5px] text-err">{c.output}</pre>}
                        </span>
                      </li>
                    ))}
                  </ul>
                </div>
              )}
              {(p.secrets.length > 0 || p.missing_secrets.length > 0) && (
                <div className="flex items-start gap-2 rounded-md border border-line px-3 py-2 text-[12.5px] text-fg-muted">
                  <KeyRound className="mt-0.5 size-3.5 shrink-0" />
                  <span>
                    Secret values aren't versioned: the restored settings use the values stored now.
                    {p.missing_secrets.length > 0 && <span className="text-err"> No value exists for {p.missing_secrets.join(', ')}.</span>}
                  </span>
                </div>
              )}
            </div>
          </div>
          {p.warnings.length > 0 && (
            <div className="rounded-md border border-warn/30 bg-warn-soft px-3 py-2 text-[12.5px]">
              <div className="flex items-start gap-3">
                <ShieldAlert className="mt-0.5 size-4 shrink-0 text-warn" />
                <div className="flex-1 text-fg">
                  <List items={p.warnings} className="pl-4" />
                  <label className="mt-2 flex items-center gap-2 font-medium">
                    <input type="checkbox" checked={ack} onChange={(e) => setAck(e.target.checked)} /> I understand; roll back anyway
                  </label>
                </div>
              </div>
            </div>
          )}
          {p.draft_differs && (
            <div className="rounded-md border border-line px-3 py-2 text-[12.5px]">
              <p className="font-medium text-fg">The DNS plan draft holds settings that aren't deployed</p>
              <label className="mt-1.5 flex items-center gap-2">
                <input type="radio" name="draft" checked={draft === 'keep'} onChange={() => setDraft('keep')} /> Keep the draft as it is (deploy it later)
              </label>
              <label className="mt-1 flex items-center gap-2">
                <input type="radio" name="draft" checked={draft === 'replace'} onChange={() => setDraft('replace')} /> Replace the draft with the version's settings (the draft's changes are dropped)
              </label>
            </div>
          )}
          {p.files.length > 0 && (
            <div className="flex min-h-[320px] flex-1 overflow-hidden rounded-md border border-line">
              <SideNav count={p.files.length} className="border-r border-line">
                {p.files.map((x, i) => (
                  <button
                    key={x.path}
                    onClick={() => setFileSel(i)}
                    aria-current={i === fileSel ? 'true' : undefined}
                    className={cn('flex w-full items-center gap-2 border-b border-line/60 px-3 py-1.5 text-left', i === fileSel ? 'bg-surface-3' : 'hover:bg-surface-2')}
                    title={x.path}
                  >
                    <FileDiff className="size-3.5 shrink-0 text-fg-muted" />
                    <SideNavLabel name={x.path} className="mono text-[12px]" />
                    {x.status !== 'changed' && <Badge tone={x.status === 'removed' ? 'warn' : 'accent'} className="shrink-0">{x.status === 'removed' ? 'removed' : 're-created'}</Badge>}
                    {x.external && <Badge tone="warn" className="shrink-0">outside</Badge>}
                  </button>
                ))}
              </SideNav>
              <div className="flex min-w-0 flex-1 flex-col">
                {f && (
                  <>
                    <div className="flex items-center gap-2 border-b border-line px-3 py-1.5 text-[12px] text-fg-muted">
                      <span className="mono truncate" title={f.path}>
                        {f.path}
                      </span>
                      <span className="ml-auto shrink-0">live ← → version #{version.id}</span>
                    </div>
                    <div className="min-h-0 flex-1">
                      <DiffViewer original={f.before} modified={f.after} language={f.language} path={`/rollback${f.path}`} />
                    </div>
                  </>
                )}
              </div>
            </div>
          )}
          {!p.files.length && !p.unchanged && (
            <div className="min-h-[280px] flex-1 overflow-hidden rounded-md border border-line">
              <DiffViewer original={p.current} modified={p.target} language="json" path={`/rollback/${kind}/${version.id}.json`} />
            </div>
          )}
          <label className="block text-[12.5px]">
            <span className="text-fg-muted">Reason (recorded in the history and the audit log)</span>
            <Input value={reason} maxLength={300} onChange={(e) => setReason(e.target.value)} placeholder="Why roll back?" className="mt-1" />
          </label>
        </div>
      ) : null}
    </Dialog>
  )
}

/** Follows a rollback that runs as a job. */
function JobPending({ jobId }: { jobId: number }) {
  const job = useJob(jobId).data
  if (!job) return <Spinner className="m-6" />
  return (
    <div className="space-y-3 text-[13px]">
      {!job.finished_at && <Callout tone="info" title="Restoring the version…">The settings in force were recorded first.</Callout>}
      {job.finished_at && job.status === 'succeeded' && <Callout tone="ok" title="Rolled back">The settings are as in the version; the rollback is recorded in the history.</Callout>}
      {job.finished_at && job.status !== 'succeeded' && <Callout tone="err" title="The rollback did not finish">{job.error || 'The previous configuration was put back.'}</Callout>}
      <JobSteps job={job} />
      <Link to="/jobs/$id" params={{ id: String(job.id) }} className="text-[12.5px] text-accent hover:underline">
        Job log
      </Link>
    </div>
  )
}


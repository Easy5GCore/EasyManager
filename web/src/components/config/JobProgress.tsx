import { useEffect } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { CheckCircle2, Circle, Loader2, RotateCcw, XCircle } from 'lucide-react'
import { api, unwrap, type Job } from '@/lib/api'
import { socket } from '@/lib/ws'
import { cn } from '@/lib/utils'
import { Badge } from '@/components/ui'

export function jobTone(status: string) {
  switch (status) {
    case 'succeeded':
      return 'ok' as const
    case 'failed':
      return 'err' as const
    case 'rolled_back':
    case 'partial':
      return 'warn' as const
    case 'running':
      return 'info' as const
  }
  return 'neutral' as const
}

export const jobStatusLabel: Record<string, string> = {
  pending: 'pending',
  running: 'running',
  succeeded: 'succeeded',
  failed: 'failed',
  rolled_back: 'rolled back',
  partial: 'partially rolled back',
}

function StepIcon({ status }: { status: string }) {
  switch (status) {
    case 'succeeded':
      return <CheckCircle2 className="size-4 text-ok" />
    case 'failed':
      return <XCircle className="size-4 text-err" />
    case 'running':
      return <Loader2 className="size-4 animate-spin text-info" />
    case 'compensated':
    case 'rolled_back':
      return <RotateCcw className="size-4 text-warn" />
  }
  return <Circle className="size-4 text-fg-subtle" />
}

/** useJob fetches a job and refreshes it on every step or status WebSocket
 *  event (the detailed log's own events are handled by useJobEvents). */
export function useJob(id?: number) {
  const qc = useQueryClient()
  const q = useQuery({
    queryKey: ['job', id],
    queryFn: () => unwrap(api.GET('/jobs/{id}', { params: { path: { id: id! } } })),
    enabled: !!id,
    refetchInterval: (query) => (query.state.data?.finished_at ? false : 2000),
  })
  useEffect(() => {
    if (!id) return
    return socket.subscribe(`job:${id}`, (e) => {
      if (e.type === 'step' || e.type === 'status' || e.type === 'created') qc.invalidateQueries({ queryKey: ['job', id] })
    })
  }, [id, qc])
  return q
}

export function JobSteps({ job }: { job: Job }) {
  return (
    <ol className="space-y-1">
      {job.steps?.map((s) => (
        <li key={s.seq} className={cn('flex items-start gap-2.5 rounded-md px-2 py-1.5', s.status === 'running' && 'bg-info-soft/50')}>
          <span className="mt-px">
            <StepIcon status={s.status} />
          </span>
          <div className="min-w-0 flex-1">
            <p className={cn('text-[13px]', s.status === 'pending' ? 'text-fg-subtle' : 'text-fg')}>{s.name}</p>
            {s.detail && <p className="text-[12px] text-fg-muted">{s.detail}</p>}
            {s.error && <p className="mono mt-0.5 whitespace-pre-wrap text-[12px] text-err">{s.error}</p>}
          </div>
        </li>
      ))}
    </ol>
  )
}

export function JobSummary({ job }: { job: Job }) {
  return (
    <div className="flex items-center gap-2">
      <Badge tone={jobTone(job.status)}>{jobStatusLabel[job.status] ?? job.status}</Badge>
      <span className="text-[12px] text-fg-muted">{job.progress}%</span>
    </div>
  )
}

import { Fragment, useState } from 'react'
import { useInfiniteQuery, useMutation } from '@tanstack/react-query'
import { ShieldCheck } from 'lucide-react'
import { toast } from 'sonner'
import { api, errorMessage, unwrap } from '@/lib/api'
import { actorLabel } from '@/lib/labels'
import { fmtTime } from '@/lib/utils'
import { Page } from '@/components/layout/AppShell'
import { Badge, Button, Card, Empty, ErrorBox, Input, PageHeader, Select, Spinner, Table, Td, Th } from '@/components/ui'

const resultTone = { success: 'ok', failure: 'err', denied: 'warn' } as const

export function AuditPage() {
  const [action, setAction] = useState('')
  const [actor, setActor] = useState('')
  const [result, setResult] = useState('')
  const [open, setOpen] = useState<number>()

  const q = useInfiniteQuery({
    queryKey: ['audit', action, actor, result],
    initialPageParam: 0,
    queryFn: ({ pageParam }) =>
      unwrap(api.GET('/audit', { params: { query: { action: action || undefined, actor: actor || undefined, result: result || undefined, before_id: pageParam || undefined, limit: 100 } } })),
    getNextPageParam: (last) => (last.length === 100 ? last[last.length - 1].id : undefined),
  })
  const verify = useMutation({
    mutationFn: () => unwrap(api.GET('/audit/verify')),
    onSuccess: (r) => (r.ok ? toast.success(`Audit chain intact · ${r.checked} records`) : toast.error(`Audit chain broken at record ${r.broken_at}: ${r.reason}`)),
    onError: (e) => toast.error(errorMessage(e)),
  })
  const rows = q.data?.pages.flat() ?? []

  return (
    <Page>
      <PageHeader
        icon={<ShieldCheck className="size-4.5" />}
        title="Audit log"
        description="Every change and sign-in, hash-chained so tampering is detectable. Secrets are never recorded."
        actions={
          <Button variant="secondary" onClick={() => verify.mutate()} loading={verify.isPending}>
            Verify chain
          </Button>
        }
      />
      <div className="mb-3 flex flex-wrap gap-2">
        <Input placeholder="Action prefix (e.g. config.)" value={action} onChange={(e) => setAction(e.target.value)} className="w-60" />
        <Input placeholder="Actor" value={actor} onChange={(e) => setActor(e.target.value)} className="w-48" />
        <Select value={result} onChange={(e) => setResult(e.target.value)}>
          <option value="">Any result</option>
          <option value="success">Success</option>
          <option value="failure">Failure</option>
          <option value="denied">Denied</option>
        </Select>
      </div>
      <ErrorBox error={q.error} className="mb-4" />
      <Card>
        {q.isLoading ? (
          <Spinner className="m-6" />
        ) : !rows.length ? (
          <Empty icon={<ShieldCheck className="size-6" />} title="No matching records" />
        ) : (
          <Table>
            <thead>
              <tr>
                <Th>Time</Th>
                <Th>Actor</Th>
                <Th>Action</Th>
                <Th>Target</Th>
                <Th>Result</Th>
              </tr>
            </thead>
            <tbody>
              {rows.map((r) => (
                <Fragment key={r.id}>
                  <tr className="cursor-pointer hover:bg-surface-2/60" onClick={() => setOpen(open === r.id ? undefined : r.id)}>
                    <Td className="text-fg-muted">
                      <TimeParts ts={r.ts} />
                    </Td>
                    <Td>
                      <span title={r.actor_name && r.actor_name !== actorLabel(r.actor_name) ? r.actor_name : undefined}>{actorLabel(r.actor_name) || r.actor_type}</span>{' '}
                      {r.ip && <span className="mono whitespace-nowrap text-[11.5px] text-fg-subtle">{r.ip}</span>}
                    </Td>
                    <Td className="mono text-[12.5px]">
                      {r.action.split('.').map((part, i) => (
                        <Fragment key={i}>
                          {i > 0 && (
                            <>
                              .<wbr />
                            </>
                          )}
                          {part}
                        </Fragment>
                      ))}
                    </Td>
                    <Td className="text-fg-muted [overflow-wrap:anywhere]">{[r.target_type, r.target_id].filter(Boolean).join(' ')}</Td>
                    <Td>
                      <Badge tone={resultTone[r.result as keyof typeof resultTone] ?? 'neutral'}>{r.result}</Badge>
                    </Td>
                  </tr>
                  {open === r.id && (
                    <tr>
                      <td colSpan={5} className="border-b border-line bg-bg px-4 py-3">
                        {r.error && <p className="mb-2 text-[12.5px] text-err">{r.error}</p>}
                        <pre className="mono overflow-auto text-[12px] text-fg-muted">{JSON.stringify(r.details ?? {}, null, 2)}</pre>
                        <p className="mono mt-2 text-[11px] text-fg-subtle">hash {r.hash}</p>
                      </td>
                    </tr>
                  )}
                </Fragment>
              ))}
            </tbody>
          </Table>
        )}
        {q.hasNextPage && (
          <div className="border-t border-line p-3 text-center">
            <Button variant="ghost" onClick={() => q.fetchNextPage()} loading={q.isFetchingNextPage}>
              Load older
            </Button>
          </div>
        )}
      </Card>
    </Page>
  )
}

/** The date and the time of day, kept whole each, so a narrow table can put them on two lines. */
function TimeParts({ ts }: { ts?: string | null }) {
  const d = ts ? new Date(ts) : undefined
  if (!d || isNaN(d.getTime()) || d.getFullYear() < 1971) return <>{fmtTime(ts)}</>
  return (
    <>
      <span className="whitespace-nowrap">{d.toLocaleDateString(undefined, { year: 'numeric', month: 'short', day: '2-digit' })}</span>{' '}
      <span className="whitespace-nowrap tabular-nums">{d.toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit', second: '2-digit' })}</span>
    </>
  )
}

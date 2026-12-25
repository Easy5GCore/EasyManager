import { useState } from 'react'
import { useMutation } from '@tanstack/react-query'
import { toast } from 'sonner'
import { User as UserIcon } from 'lucide-react'
import { api, unwrap } from '@/lib/api'
import { useMe } from '@/lib/auth'
import { Page } from '@/components/layout/AppShell'
import { Button, Card, CardHeader, ErrorBox, Field, Input, PageHeader } from '@/components/ui'
import { AuthenticatorAppCard, PasskeysCard } from '@/components/security'

export function ProfilePage() {
  const { data: me } = useMe()
  const [cur, setCur] = useState('')
  const [next, setNext] = useState('')
  const [again, setAgain] = useState('')
  const changePw = useMutation({
    mutationFn: () => unwrap(api.POST('/auth/password', { body: { current_password: cur, new_password: next } })),
    onSuccess: () => {
      toast.success('Password changed. Your other sessions were signed out.')
      setCur('')
      setNext('')
      setAgain('')
    },
  })

  return (
    <Page>
      <PageHeader icon={<UserIcon className="size-4.5" />} title="Profile & security" description={me ? `Signed in as ${me.username}` : undefined} />
      <div className="space-y-4">
        <Card>
          <CardHeader title="Change password" description="Signs out your other sessions." />
          <form
            className="space-y-3 p-4"
            onSubmit={(e) => {
              e.preventDefault()
              changePw.mutate()
            }}
          >
            <Field label="Current password">
              <Input type="password" autoComplete="current-password" value={cur} onChange={(e) => setCur(e.target.value)} />
            </Field>
            <Field label="New password" hint="At least 12 characters.">
              <Input type="password" autoComplete="new-password" value={next} onChange={(e) => setNext(e.target.value)} />
            </Field>
            <Field label="Repeat new password" error={again && again !== next ? "Doesn't match" : undefined}>
              <Input type="password" autoComplete="new-password" value={again} onChange={(e) => setAgain(e.target.value)} />
            </Field>
            <ErrorBox error={changePw.error} />
            <Button type="submit" variant="primary" loading={changePw.isPending} disabled={!cur || next.length < 12 || next !== again}>
              Change password
            </Button>
          </form>
        </Card>

        <PasskeysCard />
        <AuthenticatorAppCard />
      </div>
    </Page>
  )
}

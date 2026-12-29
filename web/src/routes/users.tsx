import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { toast } from 'sonner'
import { Fingerprint, KeyRound, MoreHorizontal, Plus, ShieldOff, Smartphone, Trash2, Users } from 'lucide-react'
import { api, errorMessage, unwrap, type Role, type User } from '@/lib/api'
import { useMe } from '@/lib/auth'
import { fmtRelative, fmtTime } from '@/lib/utils'
import { Page } from '@/components/layout/AppShell'
import { SectionLayout } from '@/components/layout/SectionLayout'
import { useSection } from '@/components/layout/useSection'
import type { SectionItem } from '@/lib/sectionnav'
import { Badge, Button, Callout, Card, CardHeader, Confirm, Dialog, Empty, ErrorBox, Field, Input, Menu, MenuItem, MenuSeparator, PageHeader, Spinner, Switch, Table, Td, Th } from '@/components/ui'
import { HistoryButton } from '@/components/history/SettingsHistory'
import { actorLabel } from '@/lib/labels'

function RolePicker({ roles, value, onChange }: { roles: Role[]; value: string[]; onChange: (v: string[]) => void }) {
  return (
    <div className="space-y-1.5">
      {roles.map((r) => (
        <label key={r.id} className="flex cursor-pointer items-start gap-2.5 rounded-md border border-line px-3 py-2 hover:bg-surface-2">
          <input
            type="checkbox"
            className="mt-0.5"
            checked={value.includes(r.name)}
            onChange={(e) => onChange(e.target.checked ? [...value, r.name] : value.filter((x) => x !== r.name))}
          />
          <span>
            <span className="text-[13px] font-medium">{r.name}</span>
            <span className="block text-[12px] text-fg-muted">{r.description}</span>
          </span>
        </label>
      ))}
    </div>
  )
}

function UserDialog({ user, roles, open, onOpenChange }: { user?: User; roles: Role[]; open: boolean; onOpenChange: (v: boolean) => void }) {
  const qc = useQueryClient()
  const [username, setUsername] = useState(user?.username ?? '')
  const [displayName, setDisplayName] = useState(user?.display_name ?? '')
  const [password, setPassword] = useState('')
  const [sel, setSel] = useState<string[]>(user?.roles ?? ['viewer'])
  const save = useMutation({
    mutationFn: async () => {
      if (user) return unwrap(api.PATCH('/users/{id}', { params: { path: { id: user.id } }, body: { display_name: displayName, roles: sel } }))
      return unwrap(api.POST('/users', { body: { username, display_name: displayName || undefined, password, roles: sel } }))
    },
    onSuccess: () => {
      toast.success(user ? 'User updated' : 'User created')
      qc.invalidateQueries({ queryKey: ['users'] })
      onOpenChange(false)
    },
  })
  return (
    <Dialog
      open={open}
      onOpenChange={onOpenChange}
      title={user ? `Edit ${user.username}` : 'New user'}
      footer={
        <>
          <Button variant="ghost" onClick={() => onOpenChange(false)}>
            Cancel
          </Button>
          <Button variant="primary" onClick={() => save.mutate()} loading={save.isPending} disabled={!user && (username.length < 2 || password.length < 12)}>
            {user ? 'Save' : 'Create user'}
          </Button>
        </>
      }
    >
      <div className="space-y-4">
        {!user && (
          <Field label="Username">
            <Input value={username} onChange={(e) => setUsername(e.target.value)} autoComplete="off" />
          </Field>
        )}
        <Field label="Display name">
          <Input value={displayName} onChange={(e) => setDisplayName(e.target.value)} />
        </Field>
        {!user && (
          <Field label="Initial password" hint="At least 12 characters. Ask the user to change it after signing in.">
            <Input type="password" value={password} onChange={(e) => setPassword(e.target.value)} autoComplete="new-password" />
          </Field>
        )}
        <Field label="Roles">
          <RolePicker roles={roles} value={sel} onChange={setSel} />
        </Field>
        <ErrorBox error={save.error} />
      </div>
    </Dialog>
  )
}

function PasswordDialog({ user, open, onOpenChange }: { user: User; open: boolean; onOpenChange: (v: boolean) => void }) {
  const [pw, setPw] = useState('')
  const m = useMutation({
    mutationFn: () => unwrap(api.POST('/users/{id}/password', { params: { path: { id: user.id } }, body: { password: pw } })),
    onSuccess: () => {
      toast.success(`Password set for ${user.username}; their sessions were ended`)
      onOpenChange(false)
    },
  })
  return (
    <Dialog
      open={open}
      onOpenChange={onOpenChange}
      title={`Set password · ${user.username}`}
      footer={
        <Button variant="primary" onClick={() => m.mutate()} loading={m.isPending} disabled={pw.length < 12}>
          Set password
        </Button>
      }
    >
      <Field label="New password" hint="At least 12 characters. Ends the user's sessions.">
        <Input type="password" value={pw} onChange={(e) => setPw(e.target.value)} autoComplete="new-password" />
      </Field>
      <ErrorBox error={m.error} className="mt-3" />
    </Dialog>
  )
}

function RoleDialog({ role, open, onOpenChange }: { role?: Role; open: boolean; onOpenChange: (v: boolean) => void }) {
  const qc = useQueryClient()
  const perms = useQuery({ queryKey: ['permissions'], queryFn: () => unwrap(api.GET('/permissions')) })
  const [name, setName] = useState(role?.name ?? '')
  const [description, setDescription] = useState(role?.description ?? '')
  const [sel, setSel] = useState<string[]>(role?.permissions ?? [])
  const save = useMutation({
    mutationFn: () =>
      role
        ? unwrap(api.PUT('/roles/{id}', { params: { path: { id: role.id } }, body: { name, description, permissions: sel } }))
        : unwrap(api.POST('/roles', { body: { name, description, permissions: sel } })),
    onSuccess: () => {
      toast.success('Role saved')
      qc.invalidateQueries({ queryKey: ['roles'] })
      onOpenChange(false)
    },
  })
  return (
    <Dialog
      open={open}
      onOpenChange={onOpenChange}
      wide
      title={role ? `Edit role ${role.name}` : 'New role'}
      footer={
        <Button variant="primary" onClick={() => save.mutate()} loading={save.isPending} disabled={name.length < 2}>
          Save role
        </Button>
      }
    >
      <div className="grid gap-4 md:grid-cols-[1fr_1.4fr]">
        <div className="space-y-4">
          <Field label="Name">
            <Input value={name} onChange={(e) => setName(e.target.value)} />
          </Field>
          <Field label="Description">
            <Input value={description} onChange={(e) => setDescription(e.target.value)} />
          </Field>
        </div>
        <div className="space-y-1">
          <p className="label-caps mb-1.5">Permissions</p>
          {perms.data?.map((p) => (
            <label key={p.name} className="flex cursor-pointer items-start gap-2.5 rounded px-2 py-1 hover:bg-surface-2">
              <input type="checkbox" className="mt-0.5" checked={sel.includes(p.name)} onChange={(e) => setSel(e.target.checked ? [...sel, p.name] : sel.filter((x) => x !== p.name))} />
              <span>
                <span className="mono text-[12.5px]">{p.name}</span>
                <span className="block text-[12px] text-fg-muted">{p.description}</span>
              </span>
            </label>
          ))}
        </div>
      </div>
      <ErrorBox error={save.error} className="mt-3" />
    </Dialog>
  )
}

function TokensPanel() {
  const qc = useQueryClient()
  const tokens = useQuery({ queryKey: ['tokens'], queryFn: () => unwrap(api.GET('/tokens')) })
  const [name, setName] = useState('')
  const [created, setCreated] = useState<string>()
  const create = useMutation({
    mutationFn: () => unwrap(api.POST('/tokens', { body: { name } })),
    onSuccess: (t) => {
      setCreated(t.token)
      setName('')
      qc.invalidateQueries({ queryKey: ['tokens'] })
    },
    onError: (e) => toast.error(errorMessage(e)),
  })
  const revoke = useMutation({
    mutationFn: (id: number) => unwrap(api.DELETE('/tokens/{id}', { params: { path: { id } } })),
    onSuccess: () => qc.invalidateQueries({ queryKey: ['tokens'] }),
    onError: (e) => toast.error(errorMessage(e)),
  })
  return (
    <Card>
      <CardHeader title="API tokens" description="For automation. A token acts with its owner's permissions (or fewer)." />
      <div className="flex gap-2 border-b border-line px-4 py-3">
        <Input placeholder="Token name (e.g. monitoring)" value={name} onChange={(e) => setName(e.target.value)} className="max-w-xs" />
        <Button variant="primary" onClick={() => create.mutate()} disabled={!name} loading={create.isPending}>
          <Plus className="size-3.5" /> Create token
        </Button>
      </div>
      {created && (
        <div className="border-b border-line bg-accent-soft px-4 py-3 text-[12.5px]">
          <p className="font-medium text-accent">Copy this token now — it won't be shown again.</p>
          <code className="mt-1 block select-all break-all text-fg">{created}</code>
        </div>
      )}
      <Table>
        <thead>
          <tr>
            <Th>Name</Th>
            <Th>Owner</Th>
            <Th>Prefix</Th>
            <Th>Last used</Th>
            <Th>Expires</Th>
            <Th />
          </tr>
        </thead>
        <tbody>
          {(tokens.data ?? []).map((t) => (
            <tr key={t.id} className={t.revoked ? 'opacity-50' : ''}>
              <Td>{t.name}</Td>
              <Td className="text-fg-muted">{actorLabel(t.username)}</Td>
              <Td className="mono text-[12px]">emgr_{t.prefix}…</Td>
              <Td className="text-fg-muted">{fmtRelative(t.last_used_at)}</Td>
              <Td className="text-fg-muted">{t.expires_at ? fmtTime(t.expires_at) : 'never'}</Td>
              <Td className="text-right">
                {t.revoked ? (
                  <Badge>revoked</Badge>
                ) : (
                  <Button variant="ghost" size="sm" onClick={() => revoke.mutate(t.id)}>
                    Revoke
                  </Button>
                )}
              </Td>
            </tr>
          ))}
        </tbody>
      </Table>
      {tokens.data?.length === 0 && <Empty title="No API tokens" />}
    </Card>
  )
}

type UserTab = 'users' | 'roles' | 'tokens'
const USER_SECTIONS: SectionItem<UserTab>[] = [
  { id: 'users', label: 'Users' },
  { id: 'roles', label: 'Roles' },
  { id: 'tokens', label: 'API Tokens' },
]

export function UsersPage() {
  const qc = useQueryClient()
  const { data: me } = useMe()
  const [tab, setTab] = useSection('/users', USER_SECTIONS, 'users')
  const users = useQuery({ queryKey: ['users'], queryFn: () => unwrap(api.GET('/users')) })
  const roles = useQuery({ queryKey: ['roles'], queryFn: () => unwrap(api.GET('/roles')) })
  const [edit, setEdit] = useState<{ user?: User } | undefined>()
  const [pw, setPw] = useState<User>()
  const [del, setDel] = useState<User>()
  const [resetMFA, setResetMFA] = useState<User>()
  const doResetMFA = useMutation({
    mutationFn: (id: number) => unwrap(api.POST('/users/{id}/mfa/reset', { params: { path: { id } } })),
    onSuccess: () => {
      toast.success('Two-factor sign-in reset')
      setResetMFA(undefined)
      qc.invalidateQueries({ queryKey: ['users'] })
    },
    onError: (e) => toast.error(errorMessage(e)),
  })
  const [roleEdit, setRoleEdit] = useState<{ role?: Role } | undefined>()

  const update = useMutation({
    mutationFn: ({ id, body }: { id: number; body: { disabled?: boolean; unlock?: boolean } }) => unwrap(api.PATCH('/users/{id}', { params: { path: { id } }, body })),
    onSuccess: () => qc.invalidateQueries({ queryKey: ['users'] }),
    onError: (e) => toast.error(errorMessage(e)),
  })
  const remove = useMutation({
    mutationFn: (id: number) => unwrap(api.DELETE('/users/{id}', { params: { path: { id } } })),
    onSuccess: () => {
      toast.success('User deleted')
      setDel(undefined)
      qc.invalidateQueries({ queryKey: ['users'] })
    },
    onError: (e) => toast.error(errorMessage(e)),
  })
  const removeRole = useMutation({
    mutationFn: (id: number) => unwrap(api.DELETE('/roles/{id}', { params: { path: { id } } })),
    onSuccess: () => qc.invalidateQueries({ queryKey: ['roles'] }),
    onError: (e) => toast.error(errorMessage(e)),
  })

  return (
    <SectionLayout id="users" title="Users" sections={USER_SECTIONS} current={tab} onSelect={setTab}>
    <Page>
      <PageHeader
        icon={<Users className="size-4.5" />}
        title="Users"
        description="Administrator accounts, roles and API tokens."
        actions={
          <>
            <HistoryButton kind="auth" label="Sign-in policy history" />
            {tab === 'users' ? (
              <Button variant="primary" onClick={() => setEdit({})}>
                <Plus className="size-3.5" /> New user
              </Button>
            ) : tab === 'roles' ? (
              <Button variant="primary" onClick={() => setRoleEdit({})}>
                <Plus className="size-3.5" /> New role
              </Button>
            ) : null}
          </>
        }
      />

      {tab === 'users' && (
        <Card>
          <ErrorBox error={users.error} className="m-4" />
          {users.isLoading ? (
            <Spinner className="m-6" />
          ) : (
            <Table>
              <thead>
                <tr>
                  <Th>User</Th>
                  <Th>Roles</Th>
                  <Th>Two-factor</Th>
                  <Th>Status</Th>
                  <Th>Last sign-in</Th>
                  <Th />
                </tr>
              </thead>
              <tbody>
                {(users.data ?? []).map((u) => {
                  const locked = u.locked_until && new Date(u.locked_until) > new Date()
                  return (
                    <tr key={u.id} className="hover:bg-surface-2/60">
                      <Td>
                        <p className="font-medium">{u.display_name || u.username}</p>
                        <p className="mono text-[11.5px] text-fg-subtle">{u.username}</p>
                      </Td>
                      <Td>
                        <div className="flex flex-wrap gap-1">
                          {u.roles?.map((r) => (
                            <Badge key={r} tone={r === 'admin' ? 'accent' : 'neutral'}>
                              {r}
                            </Badge>
                          ))}
                        </div>
                      </Td>
                      <Td>
                        {u.passkeys > 0 || u.totp_enabled ? (
                          <div className="flex flex-wrap gap-1">
                            {u.passkeys > 0 && (
                              <Badge tone="ok">
                                <Fingerprint className="size-3" /> {u.passkeys === 1 ? 'passkey' : `${u.passkeys} passkeys`}
                              </Badge>
                            )}
                            {u.totp_enabled && (
                              <Badge tone="ok">
                                <Smartphone className="size-3" /> app
                              </Badge>
                            )}
                          </div>
                        ) : (
                          <span className="text-fg-subtle">off</span>
                        )}
                      </Td>
                      <Td>{u.disabled ? <Badge tone="err">disabled</Badge> : locked ? <Badge tone="warn">locked</Badge> : <Badge tone="ok">active</Badge>}</Td>
                      <Td className="text-fg-muted">{fmtRelative(u.last_login_at)}</Td>
                      <Td className="text-right">
                        <Menu
                          trigger={
                            <Button variant="ghost" size="icon" aria-label="Actions">
                              <MoreHorizontal className="size-4" />
                            </Button>
                          }
                        >
                          <MenuItem onSelect={() => setEdit({ user: u })}>Edit roles and name</MenuItem>
                          <MenuItem onSelect={() => setPw(u)}>
                            <KeyRound className="size-3.5" /> Set password
                          </MenuItem>
                          {(u.passkeys > 0 || u.totp_enabled) && (
                            <MenuItem onSelect={() => setResetMFA(u)}>
                              <ShieldOff className="size-3.5" /> Reset two-factor
                            </MenuItem>
                          )}
                          {locked && <MenuItem onSelect={() => update.mutate({ id: u.id, body: { unlock: true } })}>Unlock</MenuItem>}
                          <MenuItem disabled={u.id === me?.id} onSelect={() => update.mutate({ id: u.id, body: { disabled: !u.disabled } })}>
                            {u.disabled ? 'Enable' : 'Disable'}
                          </MenuItem>
                          <MenuSeparator />
                          <MenuItem danger disabled={u.id === me?.id} onSelect={() => setDel(u)}>
                            <Trash2 className="size-3.5" /> Delete
                          </MenuItem>
                        </Menu>
                      </Td>
                    </tr>
                  )
                })}
              </tbody>
            </Table>
          )}
        </Card>
      )}
      {tab === 'users' && <PolicyCard />}

      {tab === 'roles' && (
        <div className="grid gap-3 md:grid-cols-2">
          {(roles.data ?? []).map((r) => (
            <Card key={r.id} className="px-4 py-3.5">
              <div className="flex items-center gap-2">
                <p className="text-[14px] font-semibold">{r.name}</p>
                {r.builtin && <Badge>built-in</Badge>}
                {!r.builtin && (
                  <div className="ml-auto flex gap-1">
                    <Button variant="ghost" size="sm" onClick={() => setRoleEdit({ role: r })}>
                      Edit
                    </Button>
                    <Button variant="ghost" size="sm" onClick={() => removeRole.mutate(r.id)}>
                      <Trash2 className="size-3.5" />
                    </Button>
                  </div>
                )}
              </div>
              <p className="mt-0.5 text-[12.5px] text-fg-muted">{r.description}</p>
              <div className="mt-2.5 flex flex-wrap gap-1">
                {r.permissions?.map((p) => (
                  <span key={p} className="mono rounded bg-surface-3 px-1.5 py-px text-[11px] text-fg-muted">
                    {p}
                  </span>
                ))}
              </div>
            </Card>
          ))}
        </div>
      )}

      {tab === 'tokens' && <TokensPanel />}

      {edit && roles.data && <UserDialog key={edit.user?.id ?? 'new'} user={edit.user} roles={roles.data} open onOpenChange={(v) => !v && setEdit(undefined)} />}
      {pw && <PasswordDialog user={pw} open onOpenChange={(v) => !v && setPw(undefined)} />}
      {roleEdit && <RoleDialog key={roleEdit.role?.id ?? 'new'} role={roleEdit.role} open onOpenChange={(v) => !v && setRoleEdit(undefined)} />}
      <Confirm
        open={!!resetMFA}
        onOpenChange={(v) => !v && setResetMFA(undefined)}
        title={`Reset two-factor for ${resetMFA?.username}?`}
        danger
        confirmLabel="Reset two-factor"
        loading={doResetMFA.isPending}
        onConfirm={() => resetMFA && doResetMFA.mutate(resetMFA.id)}
      >
        Removes their passkeys and authenticator app, and signs them out everywhere. Use it when they lost their device.
        {resetMFA?.id === me?.id && ' This is your own account: you will be signed out.'}
      </Confirm>
      <Confirm open={!!del} onOpenChange={(v) => !v && setDel(undefined)} title={`Delete ${del?.username}?`} danger confirmLabel="Delete user" loading={remove.isPending} onConfirm={() => del && remove.mutate(del.id)}>
        The account and its sessions and API tokens are removed. Audit records keep the username.
      </Confirm>
    </Page>
    </SectionLayout>
  )
}

function PolicyCard() {
  const qc = useQueryClient()
  const policy = useQuery({ queryKey: ['auth', 'policy'], queryFn: () => unwrap(api.GET('/auth/policy')) })
  const save = useMutation({
    mutationFn: (body: { require_2fa: boolean; passkey_signin: boolean }) => unwrap(api.PUT('/auth/policy', { body })),
    onSuccess: (p) => {
      qc.setQueryData(['auth', 'policy'], p)
      qc.invalidateQueries({ queryKey: ['auth', 'security'] })
      toast.success('Sign-in policy saved')
    },
  })
  const p = policy.data
  return (
    <Card className="mt-4">
      <CardHeader
        title="Sign-in policy"
        description="Applies to every user. Passkeys are the preferred second factor; an authenticator app is the fallback. Its earlier versions are under Sign-in policy history, top right."
      />
      <div className="divide-y divide-line">
        <ErrorBox error={policy.error ?? save.error} className="m-4" />
        {policy.isPending && <Spinner className="m-6" />}
        {p && (
          <>
            <label className="flex items-start justify-between gap-6 px-4 py-3.5">
              <span>
                <span className="block text-sm font-medium">Require two-factor sign-in</span>
                <span className="mt-0.5 block text-[12.5px] text-fg-muted">
                  Every user signs in with a passkey or an authenticator app. Users without one are asked to set it up at their next sign-in, before they can do anything else. You need one yourself to turn this on.
                </span>
              </span>
              <Switch checked={p.require_2fa} disabled={save.isPending} onCheckedChange={(v) => save.mutate({ ...p, require_2fa: v })} label="Require two-factor sign-in" />
            </label>
            <label className="flex items-start justify-between gap-6 px-4 py-3.5">
              <span>
                <span className="block text-sm font-medium">Allow signing in with a passkey alone</span>
                <span className="mt-0.5 block text-[12.5px] text-fg-muted">
                  Shows “Sign in with a passkey” on the sign-in page, with no password. The passkey must check the user's fingerprint, face or PIN, so it still counts as two factors.
                </span>
              </span>
              <Switch checked={p.passkey_signin} disabled={save.isPending} onCheckedChange={(v) => save.mutate({ ...p, passkey_signin: v })} label="Allow signing in with a passkey alone" />
            </label>
          </>
        )}
        {p && !p.require_2fa && (
          <div className="px-4 py-3">
            <Callout tone="info">Two-factor sign-in is optional now: each user turns it on in Profile &amp; security.</Callout>
          </div>
        )}
      </div>
    </Card>
  )
}

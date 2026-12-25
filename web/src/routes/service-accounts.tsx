// Service accounts (Administration): machine principals for automation.
// Roles like users, no password, API tokens only (optionally bound to
// source addresses).
import { Fragment, useMemo, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { Bot, ChevronDown, ChevronRight, Copy, History, KeyRound, MoreHorizontal, Pencil, Plus, Power, RefreshCw, Trash2 } from "lucide-react";
import { api, errorMessage, unwrap, type Role, type Schemas } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { actorLabel } from "@/lib/labels";
import { fmtRelative, fmtTime } from "@/lib/utils";
import { NAME_RE, RESERVED_ROLES, curlExample, parseSources, permissionsOf, tokenState } from "@/lib/serviceaccounts";
import { copyText } from "@/components/apidocs/common";
import { Page } from "@/components/layout/AppShell";
import {
  Badge,
  Button,
  Callout,
  Card,
  CardHeader,
  Dialog,
  Empty,
  ErrorBox,
  Field,
  Input,
  Menu,
  MenuItem,
  MenuSeparator,
  PageHeader,
  Select,
  Spinner,
  Switch,
  Table,
  Td,
  Textarea,
  Th,
  Tip,
} from "@/components/ui";

type Account = Schemas["ServiceAccount"];
type Token = Schemas["APIToken"];
type Shown = { account: string; token: string; prefix: string; oldPrefix?: string; oldUntil?: string | null; rotated?: boolean };

const qk = ["service-accounts"];

export function ServiceAccountsPage() {
  const qc = useQueryClient();
  const can = useCan();
  const list = useQuery({ queryKey: qk, queryFn: () => unwrap(api.GET("/service-accounts")) });
  const roles = useQuery({ queryKey: ["roles"], queryFn: () => unwrap(api.GET("/roles")) });
  const [edit, setEdit] = useState<{ account?: Account } | undefined>();
  const [issue, setIssue] = useState<Account>();
  const [shown, setShown] = useState<Shown>();
  const [rotate, setRotate] = useState<{ account: Account; token: Token }>();
  const [revoke, setRevoke] = useState<{ account: Account; token: Token }>();
  const [del, setDel] = useState<Account>();
  const [history, setHistory] = useState(false);
  const [folded, setFolded] = useState<Record<number, boolean>>({});

  const toggle = useMutation({
    mutationFn: (a: Account) => unwrap(api.PATCH("/service-accounts/{id}", { params: { path: { id: a.id } }, body: { disabled: !a.disabled } })),
    onSuccess: (a) => {
      toast.success(a.disabled ? `${a.name} disabled: its tokens stop working until you enable it` : `${a.name} enabled`);
      void qc.invalidateQueries({ queryKey: qk });
    },
    onError: (e) => toast.error(errorMessage(e)),
  });

  const roleInfo = useMemo(() => new Map((roles.data ?? []).map((r) => [r.name, r])), [roles.data]);
  const accounts = list.data ?? [];

  return (
    <Page>
      <PageHeader
        icon={<Bot className="size-4.5" />}
        title="Service accounts"
        description="Accounts for machines (provisioning systems, monitoring, scripts): roles like a user, but no password; they work only through API tokens, which you can bind to source addresses. Tokens are shown once and stored as hashes."
        actions={
          <>
            {can("audit.read") && (
              <Button variant="outline" size="sm" onClick={() => setHistory(true)}>
                <History className="size-3.5" /> History
              </Button>
            )}
            <Button variant="primary" onClick={() => setEdit({})}>
              <Plus className="size-3.5" /> New service account
            </Button>
          </>
        }
      />
      <Callout tone="info" title="Service account or user?" className="mb-4">
        A user is a person who signs in to this page (password, two-factor). A service account is an integration: it never signs in,
        it calls <span className="mono">/api/v1</span> with its token in an <span className="mono">Authorization: Bearer</span> header. Give each
        integration its own account with the narrowest role, so the audit log names the integration and one token can be revoked
        without touching the others.
      </Callout>

      <Card>
        <CardHeader
          title="Accounts"
          description="Each row is an account; its tokens are listed under it. Rotate a token to replace it without changing what it may do; revoke it to stop it at once."
        />
        <ErrorBox error={list.error} className="m-4" />
        {list.isLoading && <Spinner className="m-6" />}
        {list.data && accounts.length === 0 && (
          <Empty icon={<Bot className="size-6" />} title="No service accounts yet">
            Create one for each system that calls the API, for example <span className="mono">monitoring-bot</span> with the
            automation-readonly role.
          </Empty>
        )}
        {accounts.length > 0 && (
          <Table>
            <thead>
              <tr>
                <Th className="w-8" />
                <Th>Account</Th>
                <Th>Roles</Th>
                <Th>Tokens</Th>
                <Th className="hidden md:table-cell">Last used</Th>
                <Th className="hidden md:table-cell">Created</Th>
                <Th>Status</Th>
                <Th />
              </tr>
            </thead>
            <tbody>
              {accounts.map((a) => {
                const active = a.tokens.filter((t) => tokenState(t).word === "active" || tokenState(t).word === "expiring");
                const last = a.tokens.filter((t) => t.last_used_at).sort((x, y) => (y.last_used_at! > x.last_used_at! ? 1 : -1))[0];
                const open = !folded[a.id];
                return (
                  <Fragment key={a.id}>
                    <tr className="hover:bg-surface-2/60" data-account={a.name}>
                      <Td>
                        <button
                          type="button"
                          className="rounded p-0.5 text-fg-muted hover:bg-surface-3 hover:text-fg"
                          aria-label={open ? `Hide ${a.name}'s tokens` : `Show ${a.name}'s tokens`}
                          onClick={() => setFolded({ ...folded, [a.id]: open })}
                        >
                          {open ? <ChevronDown className="size-4" /> : <ChevronRight className="size-4" />}
                        </button>
                      </Td>
                      <Td>
                        <p className="mono font-medium">{a.name}</p>
                        {a.description && <p className="text-[12px] text-fg-muted">{a.description}</p>}
                      </Td>
                      <Td>
                        <div className="flex flex-wrap gap-1">
                          {a.roles.map((r) => (
                            <Tip key={r} content={roleInfo.get(r)?.description ?? "A custom role (Users → Roles)"}>
                              <span>
                                <Badge tone="neutral">{r}</Badge>
                              </span>
                            </Tip>
                          ))}
                        </div>
                      </Td>
                      <Td className="tabular-nums">
                        <Tip content="Tokens that work now / every token the account has had (revoked and expired ones stay listed for the record)">
                          <span>
                            {active.length}
                            <span className="text-fg-subtle"> / {a.tokens.length}</span>
                          </span>
                        </Tip>
                      </Td>
                      <Td className="hidden text-fg-muted md:table-cell">
                        {last ? (
                          <Tip content={`The newest call by any of its tokens${last.last_used_ip ? `, from ${last.last_used_ip}` : ""}`}>
                            <span>{fmtRelative(last.last_used_at)}</span>
                          </Tip>
                        ) : (
                          <Tip content="None of its tokens has been used yet">
                            <span>never</span>
                          </Tip>
                        )}
                      </Td>
                      <Td className="hidden text-fg-muted md:table-cell">{fmtRelative(a.created_at)}</Td>
                      <Td>
                        <div className="flex flex-wrap items-center gap-1">
                          {a.disabled ? (
                            <Tip content="Disabled: every token of the account gets 401 until you enable it again">
                              <span>
                                <Badge tone="err">disabled</Badge>
                              </span>
                            </Tip>
                          ) : (
                            <Tip content="Enabled: its active tokens work">
                              <span>
                                <Badge tone="ok">enabled</Badge>
                              </span>
                            </Tip>
                          )}
                        </div>
                      </Td>
                      <Td className="text-right">
                        <Menu
                          trigger={
                            <Button variant="ghost" size="icon" aria-label={`Actions for ${a.name}`}>
                              <MoreHorizontal className="size-4" />
                            </Button>
                          }
                        >
                          <MenuItem onSelect={() => setIssue(a)} disabled={a.disabled}>
                            <KeyRound className="size-3.5" /> Issue token
                          </MenuItem>
                          <MenuItem onSelect={() => setEdit({ account: a })}>
                            <Pencil className="size-3.5" /> Edit description and roles
                          </MenuItem>
                          <MenuItem onSelect={() => toggle.mutate(a)}>
                            <Power className="size-3.5" /> {a.disabled ? "Enable" : "Disable"}
                          </MenuItem>
                          <MenuSeparator />
                          <MenuItem danger onSelect={() => setDel(a)}>
                            <Trash2 className="size-3.5" /> Delete
                          </MenuItem>
                        </Menu>
                      </Td>
                    </tr>
                    {open && (
                      <tr>
                        <td colSpan={8} className="border-b border-line bg-surface-2/40 px-3 py-2.5">
                          <TokensTable
                            account={a}
                            onRotate={(t) => setRotate({ account: a, token: t })}
                            onRevoke={(t) => setRevoke({ account: a, token: t })}
                            onIssue={() => setIssue(a)}
                          />
                        </td>
                      </tr>
                    )}
                  </Fragment>
                );
              })}
            </tbody>
          </Table>
        )}
      </Card>

      {edit && roles.data && (
        <AccountDialog
          key={edit.account?.id ?? "new"}
          account={edit.account}
          roles={roles.data}
          onClose={() => setEdit(undefined)}
          onCreated={(a, issueNow) => issueNow && setIssue(a)}
        />
      )}
      {issue && roles.data && (
        <TokenDialog
          key={issue.id}
          account={issue}
          roles={roles.data}
          onClose={() => setIssue(undefined)}
          onIssued={(s) => {
            setIssue(undefined);
            setShown(s);
          }}
        />
      )}
      {shown && <TokenShown shown={shown} onClose={() => setShown(undefined)} />}
      {rotate && (
        <RotateDialog
          key={rotate.token.id}
          {...rotate}
          onClose={() => setRotate(undefined)}
          onRotated={(s) => {
            setRotate(undefined);
            setShown(s);
          }}
        />
      )}
      {revoke && <RevokeDialog {...revoke} onClose={() => setRevoke(undefined)} />}
      {del && <DeleteDialog account={del} onClose={() => setDel(undefined)} />}
      {history && <HistoryDialog onClose={() => setHistory(false)} />}
    </Page>
  );
}

function TokensTable({
  account: a,
  onRotate,
  onRevoke,
  onIssue,
}: {
  account: Account;
  onRotate: (t: Token) => void;
  onRevoke: (t: Token) => void;
  onIssue: () => void;
}) {
  if (a.tokens.length === 0) {
    return (
      <div className="flex flex-wrap items-center justify-between gap-2 text-[12.5px] text-fg-muted">
        <span>No tokens: the account can't call the API yet.</span>
        {!a.disabled && (
          <Button size="sm" onClick={onIssue}>
            <KeyRound className="size-3.5" /> Issue token
          </Button>
        )}
      </div>
    );
  }
  return (
    <div className="overflow-hidden rounded-md border border-line bg-surface">
      <Table aria-label={`Tokens of ${a.name}`}>
        <thead>
          <tr>
            <Th>Token</Th>
            <Th>Prefix</Th>
            <Th>Permissions</Th>
            <Th>Allowed sources</Th>
            <Th className="hidden lg:table-cell">Expires</Th>
            <Th className="hidden md:table-cell">Last used</Th>
            <Th>Status</Th>
            <Th />
          </tr>
        </thead>
        <tbody>
          {a.tokens.map((t) => {
            const st = tokenState(t);
            const live = st.word === "active" || st.word === "expiring";
            return (
              <tr key={t.id} className={live ? "" : "opacity-60"} data-token={t.prefix}>
                <Td>{t.name}</Td>
                <Td>
                  <Tip content="The token's public part: the first characters of every emgr_ token, safe to show and to search the audit log for">
                    <span className="mono text-[12px]">emgr_{t.prefix}…</span>
                  </Tip>
                </Td>
                <Td>
                  {t.permissions ? (
                    <Tip content={<span className="mono">{t.permissions.join(" ") || "none"}</span>}>
                      <span className="text-[12.5px]">
                        {t.permissions.length} of the account's
                      </span>
                    </Tip>
                  ) : (
                    <Tip content="Unrestricted: everything the account's roles allow, now and after a role change">
                      <span className="text-[12.5px] text-fg-muted">all of the account's</span>
                    </Tip>
                  )}
                </Td>
                <Td>
                  {t.allowed_sources.length ? (
                    <div className="flex flex-wrap gap-1">
                      {t.allowed_sources.map((s) => (
                        <span key={s} className="mono rounded bg-surface-3 px-1.5 py-px text-[11.5px]">
                          {s}
                        </span>
                      ))}
                    </div>
                  ) : (
                    <Tip content="Not bound: the token works from any address that can reach EasyManager">
                      <span className="text-[12.5px] text-fg-muted">anywhere</span>
                    </Tip>
                  )}
                </Td>
                <Td className="hidden text-fg-muted lg:table-cell">{t.expires_at ? fmtTime(t.expires_at) : "never"}</Td>
                <Td className="hidden text-fg-muted md:table-cell">
                  {fmtRelative(t.last_used_at)}
                  {t.last_used_ip && <span className="mono block text-[11.5px] text-fg-subtle">{t.last_used_ip}</span>}
                </Td>
                <Td>
                  <Tip content={st.help}>
                    <span>
                      <Badge tone={st.tone}>{st.word}</Badge>
                    </span>
                  </Tip>
                </Td>
                <Td className="text-right whitespace-nowrap">
                  {live && (
                    <>
                      <Button variant="ghost" size="sm" onClick={() => onRotate(t)} aria-label={`Rotate ${t.name} (emgr_${t.prefix})`}>
                        <RefreshCw className="size-3.5" /> Rotate
                      </Button>
                      <Button variant="ghost" size="sm" className="text-err" onClick={() => onRevoke(t)} aria-label={`Revoke ${t.name} (emgr_${t.prefix})`}>
                        Revoke
                      </Button>
                    </>
                  )}
                </Td>
              </tr>
            );
          })}
        </tbody>
      </Table>
    </div>
  );
}

function RoleChoices({ roles, value, onChange }: { roles: Role[]; value: string[]; onChange: (v: string[]) => void }) {
  return (
    <div className="space-y-1.5">
      {roles.map((r) => {
        const reserved = RESERVED_ROLES[r.name];
        return (
          <label
            key={r.id}
            className={
              reserved
                ? "flex cursor-not-allowed items-start gap-2.5 rounded-md border border-line px-3 py-2 opacity-60"
                : "flex cursor-pointer items-start gap-2.5 rounded-md border border-line px-3 py-2 hover:bg-surface-2"
            }
          >
            <input
              type="checkbox"
              className="mt-0.5"
              disabled={!!reserved}
              checked={value.includes(r.name)}
              onChange={(e) => onChange(e.target.checked ? [...value, r.name] : value.filter((x) => x !== r.name))}
            />
            <span>
              <span className="mono text-[13px] font-medium">{r.name}</span>
              {!r.builtin && <span className="ml-1.5 text-[11.5px] text-fg-subtle">custom</span>}
              <span className="block text-[12px] text-fg-muted">{reserved ?? r.description}</span>
            </span>
          </label>
        );
      })}
    </div>
  );
}

function AccountDialog({
  account,
  roles,
  onClose,
  onCreated,
}: {
  account?: Account;
  roles: Role[];
  onClose: () => void;
  onCreated: (a: Account, issueNow: boolean) => void;
}) {
  const qc = useQueryClient();
  const [name, setName] = useState(account?.name ?? "");
  const [description, setDescription] = useState(account?.description ?? "");
  const [sel, setSel] = useState<string[]>(account?.roles ?? ["automation-readonly"]);
  const [issueNow, setIssueNow] = useState(true);
  // Machines get machine roles first; admin is last.
  const ordered = useMemo(() => {
    const rank = (r: Role) => (r.name === "automation-readonly" ? 0 : r.name === "operator" ? 1 : r.name === "admin" ? 4 : RESERVED_ROLES[r.name] ? 5 : r.builtin ? 2 : 3);
    return [...roles].sort((a, b) => rank(a) - rank(b) || a.name.localeCompare(b.name));
  }, [roles]);
  const save = useMutation({
    mutationFn: () =>
      account
        ? unwrap(api.PATCH("/service-accounts/{id}", { params: { path: { id: account.id } }, body: { description, roles: sel } }))
        : unwrap(api.POST("/service-accounts", { body: { name, description: description || undefined, roles: sel } })),
    onSuccess: (a) => {
      toast.success(account ? `${a.name} saved` : `${a.name} created`);
      void qc.invalidateQueries({ queryKey: qk });
      onClose();
      if (!account) onCreated(a, issueNow);
    },
  });
  const nameOK = !!account || NAME_RE.test(name);
  return (
    <Dialog
      open
      onOpenChange={(v) => !v && onClose()}
      wide
      title={account ? `Edit ${account.name}` : "New service account"}
      description={account ? "Role changes apply to its unrestricted tokens at their next call." : "An account for one integration. You issue its tokens next."}
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="primary" onClick={() => save.mutate()} loading={save.isPending} disabled={!nameOK || sel.length === 0}>
            {account ? "Save" : "Create service account"}
          </Button>
        </>
      }
    >
      <div className="grid gap-4 md:grid-cols-2">
        <div className="space-y-4">
          {!account && (
            <Field
              label="Name"
              hint="2-64 letters, digits, '.', '_' or '-', unique among users and accounts; it can't be changed later. Name it after the integration (crm-provisioning, grafana-scraper)."
              error={name && !nameOK ? "Use 2-64 letters, digits, '.', '_' or '-'" : undefined}
            >
              <Input value={name} onChange={(e) => setName(e.target.value.trim())} autoComplete="off" placeholder="dns-monitoring" aria-label="Name" />
            </Field>
          )}
          <Field label="Description" hint="What uses it and who to ask about it (up to 200 characters). Shown in this list only.">
            <Input value={description} maxLength={200} onChange={(e) => setDescription(e.target.value)} placeholder="Cluster monitoring (owner: network operations)" aria-label="Description" />
          </Field>
          {!account && (
            <label className="flex items-start justify-between gap-4 rounded-md border border-line px-3 py-2.5">
              <span>
                <span className="block text-sm font-medium">Issue a token right away</span>
                <span className="mt-0.5 block text-[12px] text-fg-muted">Opens the token form after the account is created. You can issue tokens later from the account's ⋯ menu.</span>
              </span>
              <Switch checked={issueNow} onCheckedChange={setIssueNow} label="Issue a token right away" />
            </label>
          )}
        </div>
        <Field label="Roles" hint="What its tokens may do (at least one). automation-readonly is made for machines; never give admin to a machine unless it manages users.">
          <RoleChoices roles={ordered} value={sel} onChange={setSel} />
        </Field>
      </div>
      <ErrorBox error={save.error} className="mt-3" />
    </Dialog>
  );
}

const expiryChoices: { value: string; label: string; days?: number }[] = [
  { value: "never", label: "Never" },
  { value: "30", label: "In 30 days", days: 30 },
  { value: "90", label: "In 90 days", days: 90 },
  { value: "365", label: "In a year", days: 365 },
  { value: "date", label: "On a date…" },
];

function TokenDialog({ account, roles, onClose, onIssued }: { account: Account; roles: Role[]; onClose: () => void; onIssued: (s: Shown) => void }) {
  const qc = useQueryClient();
  const [name, setName] = useState(account.tokens.length ? "" : "default");
  const [restrict, setRestrict] = useState(false);
  const all = useMemo(() => permissionsOf(roles, account.roles), [roles, account.roles]);
  const [perms, setPerms] = useState<string[]>(all);
  const [expiry, setExpiry] = useState("never");
  const [date, setDate] = useState("");
  const [sources, setSources] = useState("");
  const parsed = parseSources(sources);
  const expiresAt = (() => {
    const c = expiryChoices.find((x) => x.value === expiry);
    if (c?.days) return new Date(Date.now() + c.days * 86400_000).toISOString();
    if (expiry === "date" && date) return new Date(`${date}T23:59:59`).toISOString();
    return undefined;
  })();
  const issue = useMutation({
    mutationFn: () =>
      unwrap(
        api.POST("/service-accounts/{id}/tokens", {
          params: { path: { id: account.id } },
          body: {
            name,
            permissions: restrict ? perms : undefined,
            expires_at: expiresAt,
            allowed_sources: parsed.sources.length ? parsed.sources : undefined,
          },
        }),
      ),
    onSuccess: (t) => {
      void qc.invalidateQueries({ queryKey: qk });
      onIssued({ account: account.name, token: t.token, prefix: t.prefix });
    },
  });
  const ok = name.trim().length > 0 && parsed.errors.length === 0 && (!restrict || perms.length > 0) && (expiry !== "date" || !!date);
  return (
    <Dialog
      open
      onOpenChange={(v) => !v && onClose()}
      wide
      title={`Issue a token · ${account.name}`}
      description="The token is shown once, after you issue it. Only its hash is stored."
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="primary" onClick={() => issue.mutate()} loading={issue.isPending} disabled={!ok}>
            <KeyRound className="size-3.5" /> Issue token
          </Button>
        </>
      }
    >
      <div className="grid gap-4 md:grid-cols-2">
        <div className="space-y-4">
          <Field label="Token name" hint="Where the token lives, so you know which one to rotate (prod, staging, the host name). Up to 64 characters.">
            <Input value={name} maxLength={64} onChange={(e) => setName(e.target.value)} placeholder="prod" aria-label="Token name" />
          </Field>
          <Field
            label="Expires"
            hint="After this the token gets 401 auth.token_expired. Never is fine for a token bound to source addresses; otherwise prefer an expiry and rotate before it."
          >
            <div className="flex gap-2">
              <Select value={expiry} onChange={(e) => setExpiry(e.target.value)} aria-label="Expires">
                {expiryChoices.map((c) => (
                  <option key={c.value} value={c.value}>
                    {c.label}
                  </option>
                ))}
              </Select>
              {expiry === "date" && (
                <Input type="date" value={date} min={new Date(Date.now() + 86400_000).toISOString().slice(0, 10)} onChange={(e) => setDate(e.target.value)} aria-label="Expiry date" />
              )}
            </div>
          </Field>
          <Field
            label="Allowed sources"
            hint={
              <>
                One address or CIDR per line (IPv4 or IPv6), for example <span className="mono">198.51.100.10</span> or{" "}
                <span className="mono">203.0.113.0/24</span>. A bare address means that host only. From any other address the token gets 401
                auth.source_not_allowed. Empty: anywhere.
              </>
            }
            error={parsed.errors.length ? parsed.errors.join("; ") : undefined}
          >
            <Textarea
              rows={4}
              value={sources}
              onChange={(e) => setSources(e.target.value)}
              className="mono text-[12.5px]"
              placeholder={"198.51.100.10\n10.20.0.0/24"}
              aria-label="Allowed sources"
              aria-invalid={parsed.errors.length > 0}
            />
          </Field>
        </div>
        <div className="space-y-2">
          <label className="flex items-start justify-between gap-4 rounded-md border border-line px-3 py-2.5">
            <span>
              <span className="block text-sm font-medium">Restrict permissions</span>
              <span className="mt-0.5 block text-[12px] text-fg-muted">
                Off: the token may do everything the account's roles allow, including what a later role change adds. On: only the
                permissions ticked below (each from the account's roles).
              </span>
            </span>
            <Switch checked={restrict} onCheckedChange={setRestrict} label="Restrict permissions" />
          </label>
          {restrict && (
            <div className="max-h-72 space-y-0.5 overflow-auto rounded-md border border-line p-1.5">
              {all.length === 0 && <p className="px-2 py-1 text-[12.5px] text-fg-muted">The account's roles grant no permissions.</p>}
              {all.map((p) => (
                <label key={p} className="flex cursor-pointer items-center gap-2.5 rounded px-2 py-1 hover:bg-surface-2">
                  <input type="checkbox" checked={perms.includes(p)} onChange={(e) => setPerms(e.target.checked ? [...perms, p] : perms.filter((x) => x !== p))} />
                  <span className="mono text-[12.5px]">{p}</span>
                </label>
              ))}
            </div>
          )}
        </div>
      </div>
      <ErrorBox error={issue.error} className="mt-3" />
    </Dialog>
  );
}

function TokenShown({ shown, onClose }: { shown: Shown; onClose: () => void }) {
  const [copied, setCopied] = useState(false);
  const curl = curlExample(window.location.origin, shown.token);
  const copy = (text: string, what: string) =>
    void copyText(text).then(
      () => {
        if (what === "token") setCopied(true);
        toast.success(`${what === "token" ? "Token" : "Command"} copied`);
      },
      () => toast.error("The browser refused the clipboard: select the text and copy it by hand"),
    );
  return (
    <Dialog
      open
      onOpenChange={(v) => !v && onClose()}
      wide
      title={shown.rotated ? `Token rotated · ${shown.account}` : `Token issued · ${shown.account}`}
      footer={
        <Button variant="primary" onClick={onClose}>
          {copied ? "Done" : "I have copied it"}
        </Button>
      }
    >
      <div className="space-y-4">
        <Callout tone="warn" title="Copy the token now: you won't see it again">
          EasyManager keeps only a hash of it. If it gets lost, rotate it (same settings, new secret) or issue a new one.
        </Callout>
        <div>
          <p className="label-caps mb-1.5">Token</p>
          <div className="flex items-start gap-2 rounded-md border border-line bg-surface-2 px-3 py-2">
            <code className="mono min-w-0 flex-1 text-[12.5px] break-all select-all" data-testid="new-token">
              {shown.token}
            </code>
            <Button size="sm" onClick={() => copy(shown.token, "token")} aria-label="Copy token">
              <Copy className="size-3.5" /> {copied ? "Copied" : "Copy token"}
            </Button>
          </div>
          <p className="mt-1 text-[12px] text-fg-muted">
            Prefix <span className="mono">emgr_{shown.prefix}</span>: the part this page and the audit log show.
          </p>
        </div>
        <div>
          <p className="label-caps mb-1.5">Try it</p>
          <div className="flex items-start gap-2 rounded-md border border-line bg-surface-2 px-3 py-2">
            <code className="mono min-w-0 flex-1 text-[12px] break-all">{curl}</code>
            <Button size="sm" variant="ghost" onClick={() => copy(curl, "command")} aria-label="Copy command">
              <Copy className="size-3.5" />
            </Button>
          </div>
          <p className="mt-1 text-[12px] text-fg-muted">
            Sends the token as <span className="mono">Authorization: Bearer</span> and returns the account's name and permissions. Add{" "}
            <span className="mono">-k</span> if this host's certificate isn't trusted on the machine you run it from.
          </p>
        </div>
        {shown.rotated && (
          <Callout tone="info" title="The old token">
            <span className="mono">emgr_{shown.oldPrefix}…</span>{" "}
            {shown.oldUntil ? `keeps working until ${fmtTime(shown.oldUntil)}, then stops. Switch the integration before then.` : "was revoked: it stopped working now."}
          </Callout>
        )}
      </div>
    </Dialog>
  );
}

const graceChoices = [
  { value: 0, label: "Stop the old token at once" },
  { value: 5, label: "Keep the old one 5 minutes" },
  { value: 10, label: "Keep the old one 10 minutes" },
  { value: 30, label: "Keep the old one 30 minutes" },
  { value: 60, label: "Keep the old one 1 hour" },
];

function RotateDialog({ account, token, onClose, onRotated }: { account: Account; token: Token; onClose: () => void; onRotated: (s: Shown) => void }) {
  const qc = useQueryClient();
  const [grace, setGrace] = useState(10);
  const m = useMutation({
    mutationFn: () =>
      unwrap(
        api.POST("/service-accounts/{id}/tokens/{token_id}/rotate", {
          params: { path: { id: account.id, token_id: token.id } },
          body: { grace_minutes: grace },
        }),
      ),
    onSuccess: (r) => {
      void qc.invalidateQueries({ queryKey: qk });
      onRotated({ account: account.name, token: r.token, prefix: r.prefix, oldPrefix: r.old_prefix, oldUntil: r.old_valid_until, rotated: true });
    },
  });
  return (
    <Dialog
      open
      onOpenChange={(v) => !v && onClose()}
      title={`Rotate ${token.name}?`}
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="primary" onClick={() => m.mutate()} loading={m.isPending}>
            <RefreshCw className="size-3.5" /> Rotate token
          </Button>
        </>
      }
    >
      <div className="space-y-3 text-sm">
        <p>
          Rotation issues a new secret for <span className="mono">emgr_{token.prefix}…</span> with the same name, permissions, allowed
          sources and expiry, and shows it once. Then the old token stops, at once or after the grace period below, so the integration
          can switch to the new one without an outage.
        </p>
        <Field label="Old token" hint="A grace period lets both tokens work while you update the integration; the old one never outlives its own expiry.">
          <Select value={String(grace)} onChange={(e) => setGrace(Number(e.target.value))} aria-label="Old token">
            {graceChoices.map((c) => (
              <option key={c.value} value={c.value}>
                {c.label}
              </option>
            ))}
          </Select>
        </Field>
        <ErrorBox error={m.error} />
      </div>
    </Dialog>
  );
}

function RevokeDialog({ account, token, onClose }: { account: Account; token: Token; onClose: () => void }) {
  const qc = useQueryClient();
  const m = useMutation({
    mutationFn: () => unwrap(api.DELETE("/service-accounts/{id}/tokens/{token_id}", { params: { path: { id: account.id, token_id: token.id } } })),
    onSuccess: () => {
      toast.success(`emgr_${token.prefix}… revoked`);
      void qc.invalidateQueries({ queryKey: qk });
      onClose();
    },
  });
  return (
    <Dialog
      open
      onOpenChange={(v) => !v && onClose()}
      title={`Revoke ${token.name}?`}
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="danger" onClick={() => m.mutate()} loading={m.isPending}>
            Revoke token
          </Button>
        </>
      }
    >
      <p className="text-sm">
        <span className="mono">emgr_{token.prefix}…</span> of <span className="mono">{account.name}</span> stops working at once: its next
        call gets 401 auth.token_revoked. It can't be turned back on; issue a new token if the integration still needs one. It stays
        listed as revoked for the record.
      </p>
      <ErrorBox error={m.error} className="mt-3" />
    </Dialog>
  );
}

function DeleteDialog({ account, onClose }: { account: Account; onClose: () => void }) {
  const qc = useQueryClient();
  const [typed, setTyped] = useState("");
  const m = useMutation({
    mutationFn: () => unwrap(api.DELETE("/service-accounts/{id}", { params: { path: { id: account.id } } })),
    onSuccess: () => {
      toast.success(`${account.name} deleted`);
      void qc.invalidateQueries({ queryKey: qk });
      onClose();
    },
  });
  return (
    <Dialog
      open
      onOpenChange={(v) => !v && onClose()}
      title={`Delete ${account.name}?`}
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="danger" onClick={() => m.mutate()} loading={m.isPending} disabled={typed !== account.name}>
            <Trash2 className="size-3.5" /> Delete service account
          </Button>
        </>
      }
    >
      <div className="space-y-3 text-sm">
        <p>
          The account and all {account.tokens.length} of its tokens are removed; every integration using them gets 401 at once. Audit
          records keep the name. To pause it instead, use Disable.
        </p>
        <Field label={`Type ${account.name} to confirm`}>
          <Input value={typed} onChange={(e) => setTyped(e.target.value)} autoComplete="off" aria-label="Confirm name" />
        </Field>
        <ErrorBox error={m.error} />
      </div>
    </Dialog>
  );
}

const actionWords: Record<string, string> = {
  "service_account.create": "created",
  "service_account.update": "changed",
  "service_account.delete": "deleted",
  "service_account.token_create": "issued a token",
  "service_account.token_rotate": "rotated a token",
  "service_account.token_revoke": "revoked a token",
};

function HistoryDialog({ onClose }: { onClose: () => void }) {
  const q = useQuery({
    queryKey: ["audit", "service_account."],
    queryFn: () => unwrap(api.GET("/audit", { params: { query: { action: "service_account.", limit: 100 } } })),
  });
  return (
    <Dialog open onOpenChange={(v) => !v && onClose()} wide title="Service account history" description="Every create, change, token and deletion, newest first, from the audit log.">
      <ErrorBox error={q.error} />
      {q.isLoading && <Spinner className="m-4" />}
      {q.data && q.data.length === 0 && <Empty title="Nothing yet">Changes to service accounts appear here.</Empty>}
      {q.data && q.data.length > 0 && (
        <Table>
          <thead>
            <tr>
              <Th>When</Th>
              <Th>Who</Th>
              <Th>What</Th>
              <Th>Account or token</Th>
              <Th>Result</Th>
            </tr>
          </thead>
          <tbody>
            {q.data.map((r) => (
              <tr key={r.id}>
                <Td className="whitespace-nowrap text-fg-muted">{fmtRelative(r.ts)}</Td>
                <Td>{actorLabel(r.actor_name)}</Td>
                <Td>{actionWords[r.action] ?? r.action}</Td>
                <Td className="mono text-[12px]">{r.target_type === "token" && r.target_id ? `emgr_${r.target_id}…` : r.target_id || "—"}</Td>
                <Td>{r.result === "ok" || r.result === "success" ? <Badge tone="ok">{r.result}</Badge> : <Badge tone="err">{r.result}</Badge>}</Td>
              </tr>
            ))}
          </tbody>
        </Table>
      )}
    </Dialog>
  );
}

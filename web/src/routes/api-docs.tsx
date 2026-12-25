// The API reference: every operation of the running server's OpenAPI
// document, with examples and a try-it console. Loaded on demand.
import { useMemo, type ReactNode } from "react";
import { Link, useParams } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import { Download, FileJson } from "lucide-react";
import { Page } from "@/components/layout/AppShell";
import { Badge, Callout, Empty, ErrorBox, Spinner } from "@/components/ui";
import { api, unwrap } from "@/lib/api";
import { listOperations } from "@/lib/apidocs/spec";
import { problemExample } from "@/lib/apidocs/generate";
import type { OpInfo, Spec } from "@/lib/apidocs/types";
import { apiBase, CodeBlock, DocsSwitch, MethodBadge, useApiSpec } from "@/components/apidocs/common";
import { OperationNav } from "@/components/apidocs/Nav";
import { OperationView } from "@/components/apidocs/Operation";

function Shell({ active, children }: { active?: string; children: (spec: Spec, ops: OpInfo[]) => ReactNode }) {
  const q = useApiSpec();
  const ops = useMemo(() => (q.data ? listOperations(q.data) : []), [q.data]);
  return (
    <Page wide>
      <div className="mb-5 flex flex-wrap items-center justify-between gap-3">
        <DocsSwitch />
        {q.data && (
          <div className="flex items-center gap-2 text-xs text-fg-muted">
            <span>
              {q.data.info.title} <span className="mono text-fg">{q.data.info.version}</span>
            </span>
            <span aria-hidden>·</span>
            <span>OpenAPI {q.data.openapi}</span>
          </div>
        )}
      </div>
      {q.isPending ? (
        <div className="grid h-64 place-items-center">
          <Spinner />
        </div>
      ) : q.error ? (
        <ErrorBox error={q.error} />
      ) : (
        <div className="grid gap-6 lg:grid-cols-[17rem_minmax(0,1fr)] xl:gap-8">
          <aside className="lg:sticky lg:top-0 lg:flex lg:max-h-[calc(100dvh-3.5rem-2.5rem)] lg:flex-col">
            <OperationNav ops={ops} active={active} />
          </aside>
          <div className="min-w-0">{children(q.data, ops)}</div>
        </div>
      )}
    </Page>
  );
}

export function ApiOperationPage() {
  const { operationId } = useParams({ strict: false }) as { operationId: string };
  return (
    <Shell active={operationId}>
      {(spec, ops) => {
        const info = ops.find((o) => o.id === operationId);
        if (!info) {
          return (
            <Empty icon={<FileJson className="size-6" />} title={`No operation “${operationId}”`}>
              This version of the API doesn't have it.{" "}
              <Link to="/docs/api" className="text-accent hover:underline">
                Back to the overview
              </Link>
            </Empty>
          );
        }
        return <OperationView key={info.id} spec={spec} info={info} ops={ops} />;
      }}
    </Shell>
  );
}

export function ApiDocsPage() {
  return <Shell>{(spec, ops) => <Overview spec={spec} ops={ops} />}</Shell>;
}

/* ---------- Overview ---------- */

const SECTIONS = [
  ["getting-started", "Getting started"],
  ["authentication", "Authentication"],
  ["permissions", "Permissions"],
  ["errors", "Errors"],
  ["jobs", "Jobs"],
  ["live-updates", "Live updates"],
  ["paging", "Paging and filtering"],
  ["rate-limits", "Rate limits"],
  ["secrets", "Secrets"],
  ["conventions", "Conventions"],
] as const;

function H2({ id, children }: { id: string; children: ReactNode }) {
  return (
    <h2 id={id} className="scroll-mt-4 border-b border-line pb-1.5 text-base font-semibold text-fg">
      <a href={`#${id}`} className="hover:underline">
        {children}
      </a>
    </h2>
  );
}

function P({ children }: { children: ReactNode }) {
  return <p className="text-sm leading-6 text-fg-muted">{children}</p>;
}

function C({ children }: { children: ReactNode }) {
  return <code className="mono rounded bg-surface-2 px-1 py-px text-[12.5px] text-fg">{children}</code>;
}

function OpLink({ ops, id }: { ops: OpInfo[]; id: string }) {
  const o = ops.find((x) => x.id === id);
  if (!o) return <C>{id}</C>;
  return (
    <Link
      to="/docs/api/$operationId"
      params={{ operationId: o.id }}
      className="inline-flex items-center gap-1 rounded align-middle hover:underline"
    >
      <MethodBadge method={o.method} className="w-auto px-1.5 text-[9.5px]" />
      <span className="mono text-[12.5px] text-accent">{o.path}</span>
    </Link>
  );
}

function Overview({ spec, ops }: { spec: Spec; ops: OpInfo[] }) {
  const base = apiBase(spec);
  const perms = useQuery({ queryKey: ["permissions"], queryFn: () => unwrap(api.GET("/permissions")), staleTime: 300_000 });
  const opsByPerm = useMemo(() => {
    const m = new Map<string, number>();
    for (const o of ops) for (const p of o.permissions) m.set(p, (m.get(p) ?? 0) + 1);
    return m;
  }, [ops]);
  const counts = {
    public: ops.filter((o) => o.public).length,
    any: ops.filter((o) => !o.public && o.permissions.length === 0).length,
  };

  return (
    <div className="grid gap-8 xl:grid-cols-[minmax(0,1fr)_12rem]">
      <article className="min-w-0 max-w-4xl space-y-8">
        <header className="space-y-2">
          <h1 className="text-xl font-semibold text-fg">EasyManager API Reference</h1>
          <P>
            {spec.info.description ?? "Management API for EasyManager."} This reference is built from the OpenAPI document of the EasyManager you are
            signed in to, so it always matches the running version ({ops.length} operations).
          </P>
          <div className="flex flex-wrap gap-2 pt-1">
            <a href="/api/v1/openapi.json" download className="inline-flex h-7 items-center gap-1.5 rounded-md border border-line bg-surface px-2.5 text-xs font-medium text-fg shadow-xs hover:bg-surface-3">
              <Download className="size-3.5" aria-hidden /> openapi.json
            </a>
            <a href="/api/v1/openapi.yaml" download className="inline-flex h-7 items-center gap-1.5 rounded-md border border-line bg-surface px-2.5 text-xs font-medium text-fg shadow-xs hover:bg-surface-3">
              <Download className="size-3.5" aria-hidden /> openapi.yaml
            </a>
          </div>
        </header>

        <section className="space-y-3">
          <H2 id="getting-started">Getting started</H2>
          <P>
            Every operation lives under one base URL. Requests and responses are JSON (<C>application/json</C>); errors are{" "}
            <C>application/problem+json</C>.
          </P>
          <CodeBlock code={base} title="Base URL" />
          <P>
            Create an API token (below), then check that it works by asking who you are with <OpLink ops={ops} id="getMe" />:
          </P>
          <CodeBlock
            title="Shell"
            code={`export EASYMANAGER_TOKEN=emgr_…   # see Authentication below\ncurl -sS ${base}/auth/me \\\n  -H "Authorization: Bearer $EASYMANAGER_TOKEN"`}
          />
          <P>
            EasyManager often runs with a self-signed certificate: point curl at it with <C>--cacert easymanager-ca.pem</C> (Python requests:{" "}
            <C>verify="easymanager-ca.pem"</C>) rather than turning verification off.
          </P>
        </section>

        <section className="space-y-3">
          <H2 id="authentication">Authentication</H2>
          <P>There are two ways to authenticate. Every operation page shows which permission it needs.</P>
          <div className="grid gap-3 md:grid-cols-2">
            <div className="space-y-2 rounded-md border border-line p-3">
              <h3 className="text-sm font-semibold text-fg">API token (scripts and integrations)</h3>
              <P>
                Send <C>Authorization: Bearer emgr_…</C> with every request. Tokens aren't sent automatically by browsers, so they need no CSRF
                header. A token acts as the user who created it, limited to the permissions chosen for it.
              </P>
            </div>
            <div className="space-y-2 rounded-md border border-line p-3">
              <h3 className="text-sm font-semibold text-fg">Session (the web UI)</h3>
              <P>
                <OpLink ops={ops} id="login" /> sets the <C>easymanager_session</C> cookie (HttpOnly, SameSite=Strict). Every request that changes
                something (anything but GET, HEAD and OPTIONS) must also send the <C>X-CSRF-Token</C> header with the <C>csrf_token</C> from the
                sign-in response or <OpLink ops={ops} id="getMe" />, otherwise it is refused with 403.
              </P>
            </div>
          </div>
          <h3 className="pt-1 text-sm font-semibold text-fg">Creating a token</h3>
          <P>
            Administrators can use <Link to="/users" className="text-accent hover:underline">Users → API tokens</Link>; anyone
            can call <OpLink ops={ops} id="createToken" /> from a signed-in browser session, for example with its try-it console (a token
            can't create tokens). Give it a name, optionally an expiry, and the permissions it may use: omit <C>permissions</C> to give it
            all of yours; you can't grant one you don't hold. The token (<C>emgr_</C>, an 8-character prefix, then the secret) is shown once;
            EasyManager keeps only a hash and the prefix. Revoke it with <OpLink ops={ops} id="revokeToken" />.
          </P>
          <CodeBlock
            title="POST /tokens"
            code={JSON.stringify({ name: "monitoring", permissions: ["services.read", "logs.read"], expires_at: "2027-01-01T00:00:00Z" }, null, 2)}
          />
          <P>
            Signing in can take a second step: when <OpLink ops={ops} id="login" /> answers <C>{`"status": "mfa_required"`}</C>, redeem the
            returned <C>ticket</C> with a one-time code (<OpLink ops={ops} id="loginTOTP" />) or a passkey. Accounts that must set up two-factor
            sign-in first can only reach the enrolment operations until they do.
          </P>
        </section>

        <section className="space-y-3">
          <H2 id="permissions">Permissions</H2>
          <P>
            Roles grant permissions; an operation lists the permissions it needs (all of them). {counts.any} operations only need a signed-in user
            or token, and {counts.public} need none (sign-in and first-run setup). A few need an extra permission for some inputs, such as{" "}
            <C>config.advanced</C> to change a secret setting.
          </P>
          {perms.error ? (
            <ErrorBox error={perms.error} />
          ) : !perms.data ? (
            <Spinner />
          ) : (
            <div className="overflow-x-auto rounded-md border border-line">
              <table className="w-full text-left text-sm">
                <thead>
                  <tr className="border-b border-line bg-surface-2 text-xs text-fg-muted">
                    <th className="px-3 py-1.5 font-medium">Permission</th>
                    <th className="px-3 py-1.5 font-medium">Allows</th>
                    <th className="px-3 py-1.5 text-right font-medium">Operations</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-line">
                  {perms.data.map((p) => (
                    <tr key={p.name}>
                      <td className="px-3 py-1.5">
                        <C>{p.name}</C>
                      </td>
                      <td className="px-3 py-1.5 text-fg-muted">{p.description}</td>
                      <td className="px-3 py-1.5 text-right text-fg-muted tabular-nums">{opsByPerm.get(p.name) ?? 0}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </section>

        <section className="space-y-3">
          <H2 id="errors">Errors</H2>
          <P>
            Errors use RFC 9457 problem documents. <C>detail</C> says what went wrong in words; validation errors (422) also list each failing
            field in <C>errors</C>, with its <C>location</C> in the request.
          </P>
          <CodeBlock title="422 Unprocessable Entity · application/problem+json" code={JSON.stringify(problemExample(422), null, 2)} />
          <div className="overflow-x-auto rounded-md border border-line">
            <table className="w-full text-left text-sm">
              <tbody className="divide-y divide-line">
                {(
                  [
                    ["400", "The request couldn't be read (malformed JSON, wrong content type)."],
                    ["401", "No valid session or token."],
                    ["403", "Signed in, but missing the permission named in detail; or a write without the session's CSRF token."],
                    ["404", "The resource doesn't exist."],
                    ["409", "Conflicts with the current state, such as a cluster already adopted or a core certificate that changed."],
                    ["422", "Validation failed: see errors."],
                    ["429", "Too many sign-in or second-factor attempts; wait and try again."],
                    ["500", "An internal error; the details are in the easymanager-api log, never in the response."],
                    ["502", "The cluster's packet core did not answer, or answered with an error (cluster.core_unreachable)."],
                  ] as const
                ).map(([s, d]) => (
                  <tr key={s}>
                    <td className="mono w-24 px-3 py-1.5 text-fg">{s}</td>
                    <td className="px-3 py-1.5 text-fg-muted">{d}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </section>

        <section className="space-y-3">
          <H2 id="jobs">Jobs</H2>
          <P>
            Actions that take a while (applying the network settings, full backups, service actions) answer{" "}
            <C>202 Accepted</C> at once with a job ID, and run in the background:
          </P>
          <CodeBlock title="202 Accepted" code={JSON.stringify({ job_id: 42 }, null, 2)} />
          <P>
            Follow it with <OpLink ops={ops} id="getJob" /> until <C>status</C> is no longer <C>pending</C> or <C>running</C>; it ends as{" "}
            <C>succeeded</C>, <C>failed</C>, <C>rolled_back</C> or <C>partial</C>. <OpLink ops={ops} id="getJobEvents" /> pages through
            the job's event log (pass the last event ID as <C>after</C>); the UI's live view subscribes to the <C>job:42</C> topic instead
            (below). Jobs need <C>jobs.read</C>.
          </P>
          <CodeBlock
            title="Shell · wait for a job"
            code={`job=42\nwhile :; do\n  s=$(curl -sS ${base}/jobs/$job \\\n    -H "Authorization: Bearer $EASYMANAGER_TOKEN" | jq -r .status)\n  case $s in pending|running) sleep 2 ;; *) echo "$s"; break ;; esac\ndone`}
          />
        </section>

        <section className="space-y-3">
          <H2 id="live-updates">Live updates</H2>
          <P>
            A WebSocket at <C>{base.replace(/^http/, "ws")}/ws</C> pushes events as they happen. It authenticates like any request (the session
            cookie, or an <C>Authorization</C> header from clients that can set one). Subscribe to topics by sending JSON:
          </P>
          <div className="grid gap-3 md:grid-cols-2">
            <CodeBlock title="Send" code={JSON.stringify({ op: "subscribe", topics: ["job:42", "services"] }, null, 2)} />
            <CodeBlock
              title="Receive"
              code={JSON.stringify({ topic: "job:42", type: "status", ts: "2026-01-15T09:31:12Z", data: { status: "succeeded", progress: 100 } }, null, 2)}
            />
          </div>
          <div className="overflow-x-auto rounded-md border border-line">
            <table className="w-full text-left text-sm">
              <thead>
                <tr className="border-b border-line bg-surface-2 text-xs text-fg-muted">
                  <th className="px-3 py-1.5 font-medium">Topic</th>
                  <th className="px-3 py-1.5 font-medium">Events</th>
                  <th className="px-3 py-1.5 font-medium">Needs</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-line">
                {(
                  [
                    ["jobs, job:{id}", "created, step, status and log events of jobs; jobs receives every job:{id}", "jobs.read"],
                    ["services", "Service state changes", "services.read"],
                    ["config:{component}", "Draft and revision changes of a component", "config.read"],
                    ["logs:{unit}", "Journal lines of one service, followed live", "logs.read"],
                    ["logs:?{filter}", "The central log, with a query-string filter", "logs.read"],
                  ] as const
                ).map(([t, d, p]) => (
                  <tr key={t}>
                    <td className="mono px-3 py-1.5 whitespace-nowrap text-fg">{t}</td>
                    <td className="px-3 py-1.5 text-fg-muted">{d}</td>
                    <td className="px-3 py-1.5">
                      <C>{p}</C>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          <P>
            Unsubscribe with <C>{`{"op": "unsubscribe", "topics": [...]}`}</C>. Topics you lack the permission for are ignored.
          </P>
        </section>

        <section className="space-y-3">
          <H2 id="paging">Paging and filtering</H2>
          <P>Lists that can grow page in one of two ways; the parameters table of each operation gives its default and maximum page size.</P>
          <ul className="list-disc space-y-1.5 pl-5 text-sm text-fg-muted">
            <li>
              A cursor: <C>after</C> returns entries newer than the last one you have (job events, central logs);
              <C>before_id</C> returns older ones (the audit log).
            </li>
            <li>
              <C>limit</C> alone for the newest entries: jobs, the audit log, configuration changes.
            </li>
          </ul>
          <P>
            Filters are query parameters named after what they match: <C>q</C> for a substring search, <C>since</C> and <C>until</C> for time
            ranges (RFC 3339), and fields such as <C>kind</C>, <C>status</C>, <C>actor</C> or <C>unit</C>. List parameters are comma-separated.
          </P>
        </section>

        <section className="space-y-3">
          <H2 id="rate-limits">Rate limits</H2>
          <P>
            There is no general request quota. Sign-in, second-factor codes and password re-checks are rate-limited per user and answer 429
            when exceeded; repeated wrong passwords also count towards the account lockout.
          </P>
        </section>

        <section className="space-y-3">
          <H2 id="secrets">Secrets</H2>
          <P>
            Secret values are write-only: BGP neighbor passwords, the OSPF key, backup passphrases and target credentials and similar
            fields are accepted on create or update, stored encrypted, and never returned. Responses say whether one is set instead (for
            example <C>password_set</C>, <C>passphrase_set</C> or <C>key_set</C>).
          </P>
          <P>
            The reference marks these fields <span className="text-warn">secret</span>. The try-it console masks them in responses, keeps pasted
            tokens in memory only, and never stores request or response bodies in the browser.
          </P>
        </section>

        <section className="space-y-3">
          <H2 id="conventions">Conventions</H2>
          <ul className="list-disc space-y-1.5 pl-5 text-sm text-fg-muted">
            <li>Field names are snake_case. Times are RFC 3339 in UTC. Empty lists are <C>[]</C>, never null.</li>
            <li>Unknown request fields are rejected (422), so typos don't pass silently.</li>
            <li>
              Responses carry a <C>$schema</C> link to their JSON schema under <C>/api/v1/schemas/</C>; clients can ignore it.
            </li>
            <li>Every change is recorded in the audit log with the user or token that made it.</li>
            <li>
              Configuration changes (a component's files, the host network) are drafts until they are applied; that step runs as a job
              (<C>GET /jobs/{"{id}"}</C>) and lands in the version history, from which it can be rolled back.
            </li>
          </ul>
        </section>
      </article>

      <aside className="hidden xl:block">
        <nav aria-label="On this page" className="sticky top-0 space-y-1 text-[13px]">
          <p className="label-caps mb-2">On this page</p>
          {SECTIONS.map(([id, label]) => (
            <a key={id} href={`#${id}`} className="block rounded px-2 py-1 text-fg-muted hover:bg-surface-3 hover:text-fg">
              {label}
            </a>
          ))}
          <Callout tone="info" className="mt-4 text-xs">
            Pick an operation on the left to see its fields, examples and the try-it console.
          </Callout>
          <p className="pt-2 text-[11px] text-fg-subtle">
            <Badge tone="neutral" className="mono">
              {spec.info.version}
            </Badge>
          </p>
        </nav>
      </aside>
    </div>
  );
}

import { useMemo, useState } from "react";
import { Link } from "@tanstack/react-router";
import { Check, Globe, KeyRound, Play, ShieldCheck, TriangleAlert } from "lucide-react";
import { Badge, Card } from "@/components/ui";
import { useCan } from "@/lib/auth";
import { cn } from "@/lib/utils";
import { operationExamples } from "@/lib/apidocs/examples";
import { schemaTree } from "@/lib/apidocs/schema";
import { curlCommand, fetchSnippet, pythonSnippet, type SampleRequest } from "@/lib/apidocs/snippets";
import { normalize, parameters, requestBody, responseList, tagLabel } from "@/lib/apidocs/spec";
import type { OpInfo, Schema, Spec } from "@/lib/apidocs/types";
import { apiBase, CodeBlock, CopyButton, MethodBadge, Tabs } from "./common";
import { SchemaTree } from "./SchemaTree";
import { TryIt } from "./TryIt";

const STATUS_TEXT: Record<string, string> = {
  "200": "OK",
  "201": "Created",
  "202": "Accepted",
  "204": "No Content",
  default: "Error",
};

function Section({ title, children, id, aside }: { title: string; children: React.ReactNode; id?: string; aside?: React.ReactNode }) {
  return (
    <section id={id} className="space-y-2.5">
      <div className="flex items-baseline justify-between gap-2">
        <h2 className="text-sm font-semibold text-fg">{title}</h2>
        {aside}
      </div>
      {children}
    </section>
  );
}

export function OperationView({ spec, info, ops }: { spec: Spec; info: OpInfo; ops: OpInfo[] }) {
  const can = useCan();
  const ex = useMemo(() => operationExamples(spec, info), [spec, info]);
  const params = parameters(info.op);
  const rb = requestBody(info.op);
  const reqTree = useMemo(() => (rb ? schemaTree(spec, rb.schema, { mode: "request" }) : undefined), [spec, rb]);
  const responses = responseList(info.op);
  const fullPath = `${(spec.servers?.[0]?.url ?? "/api/v1").replace(/\/+$/, "")}${info.path}`;

  return (
    <div className="space-y-6">
      <header className="space-y-3">
        <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-fg-muted">
          <Link to="/docs/api" className="hover:text-fg">
            API reference
          </Link>
          <span aria-hidden>/</span>
          <span>{tagLabel(info.tag)}</span>
        </div>
        <h1 className="text-xl font-semibold text-balance text-fg">{info.summary || info.id}</h1>
        <div className="flex min-w-0 items-center gap-2 rounded-md border border-line bg-surface px-2.5 py-2 shadow-xs">
          <MethodBadge method={info.method} />
          <code className="mono min-w-0 flex-1 truncate text-sm font-medium text-fg" title={fullPath}>
            {fullPath}
          </code>
          <CopyButton text={fullPath} label="Copy path" />
          <a href="#try-it" className="inline-flex h-6 items-center gap-1 rounded bg-accent-soft px-2 text-[11px] font-semibold text-accent hover:bg-accent hover:text-accent-fg 2xl:hidden">
            <Play className="size-3" aria-hidden /> Try it
          </a>
        </div>
        <div className="flex flex-wrap items-center gap-1.5">
          <PermissionBadges info={info} can={can} />
          <Badge tone="neutral" className="mono" title="operationId">
            {info.id}
          </Badge>
          {info.op.deprecated && <Badge tone="err">Deprecated</Badge>}
        </div>
        {info.description && <p className="max-w-3xl text-sm whitespace-pre-line text-fg-muted">{info.description}</p>}
        {ex.note && <p className="max-w-3xl text-sm text-fg">{ex.note}</p>}
      </header>

      <div className="grid items-start gap-6 2xl:grid-cols-[minmax(0,1fr)_minmax(0,1fr)]">
        <div className="min-w-0 space-y-6">
          {params.length > 0 && (
            <Section title="Parameters">
              <div className="overflow-x-auto rounded-md border border-line">
                <table className="w-full text-left text-sm">
                  <thead>
                    <tr className="border-b border-line bg-surface-2 text-xs text-fg-muted">
                      <th className="px-3 py-1.5 font-medium">Name</th>
                      <th className="px-3 py-1.5 font-medium">In</th>
                      <th className="px-3 py-1.5 font-medium">Type</th>
                      <th className="px-3 py-1.5 font-medium">Description</th>
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-line">
                    {params.map((p) => {
                      const n = normalize(spec, p.schema);
                      const s = n.schema;
                      const t = schemaTree(spec, p.schema);
                      return (
                        <tr key={`${p.in}:${p.name}`} className="align-top">
                          <td className="px-3 py-2 whitespace-nowrap">
                            <code className="mono font-semibold text-fg">{p.name}</code>
                            {(p.required || p.in === "path") && <span className="ml-1 text-[11px] font-medium text-err">required</span>}
                          </td>
                          <td className="px-3 py-2 text-xs text-fg-muted">{p.in}</td>
                          <td className="mono px-3 py-2 text-xs whitespace-nowrap text-fg-muted">{t.type}</td>
                          <td className="px-3 py-2 text-[13px] text-fg-muted">
                            {p.description && <p>{p.description}</p>}
                            <div className="mt-0.5 flex flex-wrap gap-1.5 text-xs">
                              {s.enum && (
                                <span>
                                  One of{" "}
                                  {s.enum.map((e) => (
                                    <code key={String(e)} className="mono mr-1 rounded bg-surface-2 px-1 text-fg">
                                      {String(e)}
                                    </code>
                                  ))}
                                </span>
                              )}
                              {s.default !== undefined && (
                                <span>
                                  Default <code className="mono rounded bg-surface-2 px-1 text-fg">{JSON.stringify(s.default)}</code>
                                </span>
                              )}
                              {t.constraints.map((c) => (
                                <code key={c} className="mono rounded bg-surface-2 px-1">
                                  {c}
                                </code>
                              ))}
                              {n.types[0] === "array" && <span>Comma-separated</span>}
                            </div>
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            </Section>
          )}

          {rb && reqTree && (
            <Section
              title="Request body"
              aside={
                <span className="text-xs text-fg-muted">
                  <span className="mono">{rb.type}</span>
                  {reqTree.refName && <span className="mono"> · {reqTree.refName}</span>}
                  {rb.required ? " · required" : " · optional"}
                </span>
              }
            >
              <SchemaTree root={reqTree} />
            </Section>
          )}

          <Section title="Responses">
            <div className="space-y-2">
              {responses.map((r) => (
                <ResponseRow key={r.status} spec={spec} status={r.status} description={r.description} contentType={r.contentType} schema={r.schema} />
              ))}
            </div>
          </Section>
        </div>

        <div className="min-w-0 space-y-6">
          <ExamplesCard spec={spec} info={info} ex={ex} />
          <TryIt key={info.id} spec={spec} info={info} ops={ops} ex={ex} />
        </div>
      </div>
    </div>
  );
}

function PermissionBadges({ info, can }: { info: OpInfo; can: (p: string) => boolean }) {
  if (info.public) {
    return (
      <Badge tone="info" title="No sign-in needed">
        <Globe className="size-3" aria-hidden /> Public
      </Badge>
    );
  }
  if (!info.permissions.length && !info.conditional.length) {
    return (
      <Badge tone="neutral" title="Any signed-in user or API token">
        <ShieldCheck className="size-3" aria-hidden /> Any signed-in user
      </Badge>
    );
  }
  return (
    <>
      {info.permissions.map((p) => {
        const has = can(p);
        return (
          <Badge key={p} tone={has ? "ok" : "warn"} title={has ? "You have this permission" : "You don't have this permission"}>
            {has ? <Check className="size-3" aria-hidden /> : <TriangleAlert className="size-3" aria-hidden />}
            Requires <span className="mono">{p}</span>
          </Badge>
        );
      })}
      {info.conditional.map((p) => (
        <Badge key={p} tone="neutral" title="Needed only for some inputs (for example secret settings)">
          <KeyRound className="size-3" aria-hidden />
          Sometimes <span className="mono">{p}</span>
        </Badge>
      ))}
    </>
  );
}

function ResponseRow({
  spec,
  status,
  description,
  contentType,
  schema,
}: {
  spec: Spec;
  status: string;
  description: string;
  contentType?: string;
  schema?: Schema;
}) {
  const ok = /^2/.test(status);
  const [open, setOpen] = useState(ok);
  const tree = useMemo(() => (schema && open ? schemaTree(spec, schema, { mode: "response" }) : undefined), [spec, schema, open]);
  const isError = status === "default" || /^[45]/.test(status);
  return (
    <div className="rounded-md border border-line">
      <button
        type="button"
        onClick={() => setOpen(!open)}
        disabled={!schema}
        aria-expanded={open}
        className="flex w-full items-center gap-2 px-3 py-2 text-left disabled:cursor-default"
      >
        <Badge tone={ok ? "ok" : isError ? "err" : "neutral"} className="mono">
          {status === "default" ? "4xx/5xx" : status}
        </Badge>
        <span className="flex-1 text-sm text-fg">{description || STATUS_TEXT[status] || ""}</span>
        {contentType && <span className="mono text-[11px] text-fg-subtle">{contentType}</span>}
      </button>
      {open && schema && (
        <div className="border-t border-line p-3">
          {isError ? (
            <p className="text-[13px] text-fg-muted">
              An RFC 9457 problem document: <code className="mono">title</code>, <code className="mono">status</code>,{" "}
              <code className="mono">detail</code> and, for validation errors, <code className="mono">errors</code> naming each field.{" "}
              <Link to="/docs/api" hash="errors" className="text-accent hover:underline">
                About errors
              </Link>
            </p>
          ) : tree ? (
            <SchemaTree root={tree} emptyText="An empty object." mode="response" />
          ) : null}
        </div>
      )}
    </div>
  );
}

type Lang = "curl" | "python" | "js";

function ExamplesCard({ spec, info, ex }: { spec: Spec; info: OpInfo; ex: ReturnType<typeof operationExamples> }) {
  const [lang, setLang] = useState<Lang>("curl");
  const [which, setWhich] = useState(0);
  const sample: SampleRequest = {
    method: info.method,
    base: apiBase(spec),
    path: info.path,
    pathParams: ex.pathParams,
    query: ex.query,
    body: ex.request,
    noAuth: info.public,
  };
  const code = lang === "curl" ? curlCommand(sample) : lang === "python" ? pythonSnippet(sample) : fetchSnippet(sample);
  const responses = [
    ...(ex.response ? [{ title: `${ex.response.status} ${STATUS_TEXT[ex.response.status] ?? ""}`.trim(), body: ex.response.body }] : []),
    ...ex.more.map((m) => ({ title: `${m.status} · ${m.title}`, body: m.body })),
  ];
  const shown = responses[Math.min(which, responses.length - 1)];
  return (
    <Card className="overflow-hidden">
      <div className="flex items-center justify-between gap-2 border-b border-line px-4 py-3">
        <div>
          <h2 className="text-sm font-semibold text-fg">Examples</h2>
          <p className="text-xs text-fg-muted">{ex.curated ? "Hand-written for this operation." : "Generated from the schema."}</p>
        </div>
      </div>
      <div className="space-y-4 p-4">
        <div className="space-y-2">
          <Tabs
            value={lang}
            onChange={setLang}
            options={[
              { value: "curl", label: "curl" },
              { value: "python", label: "Python" },
              { value: "js", label: "JavaScript" },
            ]}
          />
          <CodeBlock
            code={code}
            title={lang === "curl" ? "Shell" : lang === "python" ? "Python 3 · requests" : "Node.js 18+ · fetch"}
          />
          {!info.public && (
            <p className="text-[11px] text-fg-subtle">
              Set <code className="mono">EASYMANAGER_TOKEN</code> to an API token. With a self-signed certificate, add <code className="mono">--cacert</code> (curl) or{" "}
              <code className="mono">verify=</code> (requests).
            </p>
          )}
        </div>
        {ex.request !== undefined && <CodeBlock code={JSON.stringify(ex.request, null, 2)} title="Request body" />}
        {shown && (
          <div className="space-y-2">
            {responses.length > 1 && (
              <div className="flex flex-wrap gap-1">
                {responses.map((r, i) => (
                  <button
                    key={r.title}
                    type="button"
                    onClick={() => setWhich(i)}
                    className={cn(
                      "rounded px-2 py-0.5 text-[11px] font-medium",
                      i === which ? "bg-accent-soft text-accent" : "text-fg-muted hover:bg-surface-3",
                    )}
                  >
                    {r.title}
                  </button>
                ))}
              </div>
            )}
            {shown.body === undefined ? (
              <p className="text-xs text-fg-muted">Response {shown.title}: no body.</p>
            ) : (
              <CodeBlock code={JSON.stringify(shown.body, null, 2)} title={`Response ${shown.title}`} />
            )}
          </div>
        )}
      </div>
    </Card>
  );
}

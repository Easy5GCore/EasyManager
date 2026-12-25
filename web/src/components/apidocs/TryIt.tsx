import { useEffect, useMemo, useRef, useState } from "react";
import { Link } from "@tanstack/react-router";
import { Eye, EyeOff, History, KeyRound, Lock, RotateCcw, Send, ShieldAlert, Square, Wand2 } from "lucide-react";
import { Badge, Button, Callout, Card, Dialog, Input, Segmented, Select } from "@/components/ui";
import { appHeaders } from "@/lib/api";
import { useCan, useMe } from "@/lib/auth";
import { cn } from "@/lib/utils";
import type { OperationExamples } from "@/lib/apidocs/examples";
import { secretFields } from "@/lib/apidocs/schema";
import { MASK, maskHeaders, maskJSONText, maskSecrets } from "@/lib/apidocs/secrets";
import { curlCommand, fillPath, queryString } from "@/lib/apidocs/snippets";
import { missingPermissions, normalize, parameters, requestBody, responseList } from "@/lib/apidocs/spec";
import type { OpInfo, Parameter, Spec } from "@/lib/apidocs/types";
import { addHistory, apiBase, clearHistory, CodeBlock, Tabs, useApiToken, useHistory, type HistoryEntry } from "./common";
import { JsonEditor } from "./JsonEditor";

interface Result {
  status: number;
  statusText: string;
  ms: number;
  headers: [string, string][];
  contentType: string;
  size: number;
  text?: string;
  json?: unknown;
  blobUrl?: string;
  filename?: string;
}

const SAFE = new Set(["GET", "HEAD", "OPTIONS"]);

function statusTone(s: number) {
  if (s >= 500) return "err" as const;
  if (s >= 400) return "warn" as const;
  if (s >= 200 && s < 300) return "ok" as const;
  return "neutral" as const;
}

/** TryIt sends a real request to this EasyManager, as the app itself would. */
export function TryIt({ spec, info, ops, ex }: { spec: Spec; info: OpInfo; ops: OpInfo[]; ex: OperationExamples }) {
  const can = useCan();
  const { data: me } = useMe();
  const [token, setToken] = useApiToken();
  const [auth, setAuth] = useState<"session" | "token">(token ? "token" : "session");
  const [showToken, setShowToken] = useState(false);
  const params = parameters(info.op);
  const pathPs = params.filter((p) => p.in === "path");
  const queryPs = params.filter((p) => p.in === "query");
  const rb = requestBody(info.op);
  const exampleBody = ex.request === undefined ? "" : JSON.stringify(ex.request, null, 2);

  const [pathVals, setPathVals] = useState<Record<string, string>>({});
  const [queryVals, setQueryVals] = useState<Record<string, string>>(() => Object.fromEntries(ex.query));
  const [body, setBody] = useState(exampleBody);
  const [confirm, setConfirm] = useState(false);
  const [typed, setTyped] = useState("");
  const [sending, setSending] = useState(false);
  const [error, setError] = useState<string>();
  const [result, setResult] = useState<Result>();
  const [tab, setTab] = useState<"body" | "headers" | "curl">("body");
  const [reveal, setReveal] = useState(false);
  const abort = useRef<AbortController | null>(null);

  // Free the download link of a binary response.
  useEffect(() => () => {
    if (result?.blobUrl) URL.revokeObjectURL(result.blobUrl);
  }, [result]);

  const secretKeys = useMemo(() => {
    const s = secretFields(spec, rb?.schema);
    for (const r of responseList(info.op)) for (const k of secretFields(spec, r.schema)) s.add(k);
    return s;
  }, [spec, rb, info.op]);

  const useToken = auth === "token";
  const missing = missingPermissions(info, can);
  const permBlocked = !useToken && missing.length > 0;
  const tokenMissing = useToken && !token.trim();
  const unfilled = [...pathPs, ...queryPs.filter((p) => p.required)]
    .filter((p) => !(p.in === "path" ? pathVals[p.name] : queryVals[p.name])?.trim())
    .map((p) => p.name);

  const query = queryPs
    .map((p): [string, string] => [p.name, (queryVals[p.name] ?? "").trim()])
    .filter(([, v]) => v !== "");
  const filledPath = fillPath(info.path, pathVals);
  const serverPath = (spec.servers?.[0]?.url ?? "/api/v1").replace(/\/+$/, "");
  const url = serverPath + filledPath + queryString(query);

  let parsed: unknown;
  let bodyError: string | undefined;
  const hasBody = !!rb && body.trim() !== "";
  if (hasBody) {
    try {
      parsed = JSON.parse(body);
    } catch (e) {
      bodyError = `The body isn't valid JSON: ${(e as Error).message}`;
    }
  } else if (rb?.required) {
    bodyError = "This operation needs a request body.";
  }

  const curl = curlCommand({
    method: info.method,
    base: apiBase(spec),
    path: info.path,
    pathParams: pathVals,
    query,
    body: hasBody && !bodyError ? parsed : undefined,
    rawBody: hasBody && bodyError ? body : undefined,
    noAuth: info.public,
  });

  const blocked = permBlocked || tokenMissing || unfilled.length > 0 || !!bodyError || sending;
  const lastSegment = decodeURIComponent(filledPath.split("/").filter(Boolean).pop() ?? "");
  const deleteOK = typed.trim() === "delete" || (lastSegment !== "" && typed.trim() === lastSegment);

  // A PUT whose body is what GET on the same path returns can start from the live value.
  const getTwin = useMemo(() => {
    if (!rb?.schema || info.method === "GET") return undefined;
    const want = normalize(spec, rb.schema).ref;
    if (!want) return undefined;
    return ops.find((o) => o.method === "GET" && o.path === info.path && normalize(spec, responseList(o.op).find((r) => /^2/.test(r.status))?.schema).ref === want);
  }, [ops, info, rb, spec]);

  async function run(target: string, method: string, sendBody: boolean): Promise<Response> {
    const headers = new Headers({ Accept: "application/json, application/problem+json, */*" });
    if (sendBody) headers.set("Content-Type", "application/json");
    if (useToken) headers.set("Authorization", `Bearer ${token.trim()}`);
    else appHeaders(method, headers);
    abort.current = new AbortController();
    return fetch(target, {
      method,
      headers,
      body: sendBody ? body : undefined,
      // A pasted token is tested on its own, without the browser session.
      credentials: useToken ? "omit" : "same-origin",
      cache: "no-store",
      signal: abort.current.signal,
    });
  }

  async function send() {
    setConfirm(false);
    setTyped("");
    setError(undefined);
    setSending(true);
    setReveal(false);
    const t0 = performance.now();
    try {
      const res = await run(url, info.method, hasBody);
      const ct = res.headers.get("content-type") ?? "";
      const r: Result = {
        status: res.status,
        statusText: res.statusText,
        ms: 0,
        headers: [...res.headers.entries()],
        contentType: ct,
        size: 0,
      };
      if (res.status === 204 || info.method === "HEAD") {
        r.text = "";
      } else if (/json|text|xml|yaml|javascript/.test(ct) || ct === "") {
        r.text = await res.text();
        r.size = new TextEncoder().encode(r.text).length;
        if (/json/.test(ct) && r.text) {
          try {
            r.json = JSON.parse(r.text);
          } catch {
            /* show as text */
          }
        }
      } else {
        const blob = await res.blob();
        r.size = blob.size;
        r.blobUrl = URL.createObjectURL(blob);
        const cd = res.headers.get("content-disposition") ?? "";
        r.filename = /filename="?([^";]+)"?/.exec(cd)?.[1] ?? "response.bin";
      }
      r.ms = Math.round(performance.now() - t0);
      setResult(r);
      setTab("body");
      addHistory({
        opId: info.id,
        method: info.method,
        path: filledPath + queryString(query),
        pathParams: { ...pathVals },
        query: { ...queryVals },
        body: hasBody ? maskJSONText(body, secretKeys).text : "",
        status: res.status,
        ms: r.ms,
        at: new Date(),
        viaToken: useToken,
      });
    } catch (e) {
      if ((e as Error).name === "AbortError") setError("Cancelled.");
      else setError(`The request failed: ${(e as Error).message}`);
    } finally {
      setSending(false);
      abort.current = null;
    }
  }

  async function loadCurrent() {
    if (!getTwin) return;
    setError(undefined);
    try {
      const res = await run(serverPath + filledPath, "GET", false);
      if (!res.ok) throw new Error(`GET ${filledPath} returned ${res.status}`);
      const cur = (await res.json()) as Record<string, unknown>;
      delete cur.$schema;
      setBody(JSON.stringify(cur, null, 2));
    } catch (e) {
      setError((e as Error).message);
    }
  }

  function onSend() {
    if (blocked) return;
    if (SAFE.has(info.method)) void send();
    else setConfirm(true);
  }

  function restore(h: HistoryEntry) {
    setPathVals(h.pathParams);
    setQueryVals(h.query);
    if (h.body) setBody(h.body);
  }

  const shown = useMemo(() => {
    if (!result) return undefined;
    if (result.json !== undefined) {
      const masked = maskSecrets(result.json, secretKeys);
      const pretty = JSON.stringify(result.json, null, 2);
      const safe = JSON.stringify(masked, null, 2);
      return { text: reveal ? pretty : safe, masked: safe !== pretty };
    }
    return { text: result.text ?? "", masked: false };
  }, [result, reveal, secretKeys]);

  const jobId =
    result && result.status === 202 && result.json && typeof result.json === "object"
      ? (result.json as { job_id?: number }).job_id
      : undefined;

  return (
    <Card className="overflow-hidden" id="try-it">
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-line px-4 py-3">
        <div>
          <h2 className="text-sm font-semibold text-fg">Try it</h2>
          <p className="text-xs text-fg-muted">Sends a real request to this EasyManager.</p>
        </div>
        {!info.public && (
          <Segmented
            value={auth}
            onChange={setAuth}
            options={[
              { value: "session", label: <><Lock className="size-3.5" aria-hidden /> Your session</> },
              { value: "token", label: <><KeyRound className="size-3.5" aria-hidden /> API token</> },
            ]}
          />
        )}
      </div>

      <div className="space-y-4 p-4">
        {!info.public && useToken && (
          <div className="space-y-1">
            <label htmlFor="tryit-token" className="text-xs font-medium text-fg-muted">
              API token
            </label>
            <div className="flex gap-2">
              <Input
                id="tryit-token"
                type={showToken ? "text" : "password"}
                autoComplete="off"
                spellCheck={false}
                placeholder="emgr_…"
                value={token}
                onChange={(e) => setToken(e.target.value)}
                className="mono flex-1"
              />
              <Button size="icon" variant="ghost" type="button" onClick={() => setShowToken(!showToken)} aria-label={showToken ? "Hide token" : "Show token"}>
                {showToken ? <EyeOff className="size-4" /> : <Eye className="size-4" />}
              </Button>
            </div>
            <p className="text-[11px] text-fg-subtle">
              Kept in memory only, never saved; gone when you reload. Requests send it without your session cookie, so the token's own permissions apply.
            </p>
          </div>
        )}
        {!info.public && !useToken && me && (
          <p className="text-xs text-fg-muted">
            As <span className="font-medium text-fg">{me.display_name || me.username}</span>, with your session cookie and CSRF token, exactly as the web UI sends it.
          </p>
        )}
        {info.public && <p className="text-xs text-fg-muted">This operation needs no sign-in.</p>}

        {permBlocked && (
          <Callout tone="warn" title="You can't send this request">
            It needs the {missing.map((m, i) => (
              <span key={m}>
                {i > 0 && " and "}
                <code className="mono">{m}</code>
              </span>
            ))}{" "}
            permission, which your account doesn't have. Ask an administrator, or use an API token that has it.
          </Callout>
        )}

        {(pathPs.length > 0 || queryPs.length > 0) && (
          <div className="grid gap-3 sm:grid-cols-2">
            {[...pathPs, ...queryPs].map((p) => (
              <ParamInput
                key={`${p.in}:${p.name}`}
                p={p}
                spec={spec}
                example={p.in === "path" ? ex.pathParams[p.name] : undefined}
                value={(p.in === "path" ? pathVals[p.name] : queryVals[p.name]) ?? ""}
                onChange={(v) =>
                  p.in === "path" ? setPathVals({ ...pathVals, [p.name]: v }) : setQueryVals({ ...queryVals, [p.name]: v })
                }
              />
            ))}
          </div>
        )}

        {rb && (
          <div className="space-y-1.5">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="text-xs font-medium text-fg-muted">
                Request body <span className="mono text-fg-subtle">{rb.type}</span>
                {rb.required && <span className="text-err"> *</span>}
              </span>
              <span className="flex flex-wrap gap-1">
                {getTwin && (
                  <Button size="sm" variant="ghost" type="button" onClick={() => void loadCurrent()} title={`GET ${info.path} and edit it`}>
                    <Wand2 className="size-3.5" /> Load current value
                  </Button>
                )}
                <Button size="sm" variant="ghost" type="button" onClick={() => setBody(exampleBody)} disabled={body === exampleBody}>
                  <RotateCcw className="size-3.5" /> Example
                </Button>
              </span>
            </div>
            <JsonEditor id={info.id} value={body} onChange={setBody} schema={rb.schema} spec={spec} />
            <p className="text-[11px] text-fg-subtle">Checked against the operation's schema as you type; hover a field for its description.</p>
          </div>
        )}

        <div className="flex flex-wrap items-center gap-2">
          <Button
            variant={info.method === "DELETE" ? "danger" : "primary"}
            onClick={onSend}
            disabled={blocked}
            loading={sending}
          >
            {!sending && <Send className="size-4" aria-hidden />}
            Send {info.method}
          </Button>
          {sending && (
            <Button variant="ghost" onClick={() => abort.current?.abort()}>
              <Square className="size-3.5" aria-hidden /> Cancel
            </Button>
          )}
          <code className="mono min-w-0 truncate text-xs text-fg-muted" title={url}>
            {url}
          </code>
        </div>
        {!sending && (unfilled.length > 0 || bodyError || tokenMissing) && (
          <ul className="space-y-0.5 text-xs text-warn">
            {unfilled.length > 0 && <li>Fill in {unfilled.join(", ")}.</li>}
            {bodyError && <li>{bodyError}</li>}
            {tokenMissing && <li>Paste an API token, or switch to your session.</li>}
          </ul>
        )}
        {error && <p className="text-xs text-err">{error}</p>}

        {result && shown && (
          <div className="space-y-2">
            <div className="flex flex-wrap items-center gap-2 text-xs">
              <Badge tone={statusTone(result.status)} className="mono">
                {result.status} {result.statusText}
              </Badge>
              <span className="text-fg-muted">{result.ms} ms</span>
              <span className="text-fg-muted">{fmtSize(result.size)}</span>
              {result.contentType && <span className="mono text-fg-subtle">{result.contentType.split(";")[0]}</span>}
              {jobId !== undefined && (
                <Link to="/jobs/$id" params={{ id: String(jobId) }} className="font-medium text-accent hover:underline">
                  Open job #{jobId}
                </Link>
              )}
            </div>
            <Tabs
              value={tab}
              onChange={setTab}
              options={[
                { value: "body", label: "Body" },
                { value: "headers", label: `Headers (${result.headers.length})` },
                { value: "curl", label: "curl" },
              ]}
            />
            {tab === "body" &&
              (result.blobUrl ? (
                <p className="text-sm text-fg-muted">
                  Binary response.{" "}
                  <a href={result.blobUrl} download={result.filename} className="font-medium text-accent hover:underline">
                    Download {result.filename}
                  </a>
                </p>
              ) : shown.text === "" ? (
                <p className="text-sm text-fg-muted">No body.</p>
              ) : (
                <CodeBlock
                  code={shown.text}
                  title={shown.masked && !reveal ? `Secret values shown as ${MASK}` : "Response"}
                  maxHeight="max-h-[28rem]"
                  actions={
                    shown.masked ? (
                      <button
                        type="button"
                        onClick={() => setReveal(!reveal)}
                        className="inline-flex h-6 items-center gap-1 rounded px-1.5 text-[11px] font-medium text-fg-muted hover:bg-surface-3 hover:text-fg"
                      >
                        {reveal ? <EyeOff className="size-3.5" /> : <Eye className="size-3.5" />}
                        {reveal ? "Mask" : "Reveal"}
                      </button>
                    ) : undefined
                  }
                />
              ))}
            {tab === "headers" && (
              <CodeBlock code={maskHeaders(result.headers).map(([k, v]) => `${k}: ${v}`).join("\n")} title="Response headers" />
            )}
            {tab === "curl" && (
              <CodeBlock
                code={curl}
                title={useToken || info.public ? "This request" : "This request, with an API token (a browser session can't be exported)"}
              />
            )}
          </div>
        )}
        {!result && (
          <details className="text-xs">
            <summary className="cursor-pointer text-fg-muted hover:text-fg">curl for this request</summary>
            <CodeBlock className="mt-2" code={curl} title="Uses $EASYMANAGER_TOKEN" />
          </details>
        )}

        <RecentRequests opId={info.id} onRestore={restore} />
      </div>

      <Dialog
        open={confirm}
        onOpenChange={(v) => {
          setConfirm(v);
          if (!v) setTyped("");
        }}
        title={`Send ${info.method} ${serverPath}${filledPath}?`}
        description="This changes the live system."
        footer={
          <>
            <Button variant="ghost" onClick={() => setConfirm(false)}>
              Cancel
            </Button>
            <Button
              variant={info.method === "DELETE" ? "danger" : "primary"}
              disabled={info.method === "DELETE" && !deleteOK}
              onClick={() => void send()}
            >
              Send {info.method}
            </Button>
          </>
        }
      >
        <div className="space-y-3 text-sm">
          <div className="flex items-start gap-2 rounded-md border border-warn/40 bg-warn-soft px-3 py-2">
            <ShieldAlert className="mt-0.5 size-4 shrink-0 text-warn" aria-hidden />
            <p>
              <span className="mono font-semibold">
                {info.method} {serverPath}
                {filledPath}
              </span>{" "}
              runs against this EasyManager{useToken ? " with the pasted API token" : ` as ${me?.username ?? "you"}`}, and is recorded in the audit log. {info.summary && `It will: ${lowerFirst(info.summary)}.`}
            </p>
          </div>
          {info.path.startsWith("/auth/") && !useToken && (
            <p className="text-xs text-fg-muted">This acts on your own browser session or account.</p>
          )}
          {info.method === "DELETE" && (
            <div className="space-y-1">
              <label htmlFor="tryit-confirm" className="text-xs font-medium text-fg-muted">
                Type <code className="mono text-fg">{lastSegment || "delete"}</code>
                {lastSegment && (
                  <>
                    {" "}or <code className="mono text-fg">delete</code>
                  </>
                )}{" "}
                to confirm
              </label>
              <Input id="tryit-confirm" autoComplete="off" value={typed} onChange={(e) => setTyped(e.target.value)} className="mono" autoFocus />
            </div>
          )}
        </div>
      </Dialog>
    </Card>
  );
}

function lowerFirst(s: string) {
  return s.charAt(0).toLowerCase() + s.slice(1).replace(/\.$/, "");
}

function fmtSize(n: number) {
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KiB`;
  return `${(n / 1024 / 1024).toFixed(1)} MiB`;
}

function ParamInput({
  p,
  spec,
  value,
  onChange,
  example,
}: {
  p: Parameter;
  spec: Spec;
  value: string;
  onChange: (v: string) => void;
  example?: string;
}) {
  const s = normalize(spec, p.schema).schema;
  const id = `tryit-${p.in}-${p.name}`;
  const type = normalize(spec, p.schema).types[0];
  const isArray = type === "array";
  const enumVals = (isArray ? normalize(spec, s.items).schema.enum : s.enum) as unknown[] | undefined;
  const placeholder =
    s.default !== undefined ? `default ${String(s.default)}` : example ? `e.g. ${example}` : isArray ? "comma-separated" : type === "boolean" ? "true or false" : "";
  return (
    <div className="space-y-1">
      <label htmlFor={id} className="flex items-baseline gap-1.5 text-xs font-medium text-fg-muted">
        <code className="mono text-fg">{p.name}</code>
        <span className="text-[10.5px] text-fg-subtle">{p.in}</span>
        {(p.required || p.in === "path") && <span className="text-err">*</span>}
      </label>
      {enumVals && !isArray ? (
        <Select id={id} value={value} onChange={(e) => onChange(e.target.value)} className="w-full">
          <option value="">{p.required ? "Choose…" : "(not set)"}</option>
          {enumVals.map((v) => (
            <option key={String(v)} value={String(v)}>
              {String(v)}
            </option>
          ))}
        </Select>
      ) : type === "boolean" ? (
        <Select id={id} value={value} onChange={(e) => onChange(e.target.value)} className="w-full">
          <option value="">{s.default !== undefined ? `(default ${String(s.default)})` : "(not set)"}</option>
          <option value="true">true</option>
          <option value="false">false</option>
        </Select>
      ) : (
        <Input
          id={id}
          value={value}
          onChange={(e) => onChange(e.target.value)}
          placeholder={placeholder}
          spellCheck={false}
          className={cn("mono w-full", p.in === "path" && "font-medium")}
          inputMode={type === "integer" || type === "number" ? "numeric" : undefined}
        />
      )}
      {p.description && <p className="line-clamp-2 text-[11px] text-fg-subtle">{p.description}</p>}
    </div>
  );
}

function RecentRequests({ opId, onRestore }: { opId: string; onRestore: (h: HistoryEntry) => void }) {
  const all = useHistory();
  if (!all.length) return null;
  return (
    <details className="text-xs">
      <summary className="flex cursor-pointer items-center gap-1.5 text-fg-muted hover:text-fg">
        <History className="size-3.5" aria-hidden /> Recent requests ({all.length})
      </summary>
      <div className="mt-2 space-y-1">
        <p className="text-[11px] text-fg-subtle">This browser tab only, in memory; secret values are not kept.</p>
        <ul className="divide-y divide-line rounded-md border border-line">
          {all.map((h) => (
            <li key={h.id} className="flex items-center gap-2 px-2.5 py-1.5">
              <Badge tone={statusTone(h.status)} className="mono">
                {h.status}
              </Badge>
              <span className="mono w-12 shrink-0 text-fg-muted">{h.method}</span>
              <span className="mono min-w-0 flex-1 truncate" title={h.path}>
                {h.path}
              </span>
              <span className="shrink-0 text-fg-subtle">{h.ms} ms</span>
              <span className="shrink-0 text-fg-subtle">{h.at.toLocaleTimeString()}</span>
              {h.opId === opId ? (
                <button type="button" className="shrink-0 font-medium text-accent hover:underline" onClick={() => onRestore(h)}>
                  Load
                </button>
              ) : (
                <Link to="/docs/api/$operationId" params={{ operationId: h.opId }} className="shrink-0 font-medium text-accent hover:underline">
                  Open
                </Link>
              )}
            </li>
          ))}
        </ul>
        <button type="button" onClick={clearHistory} className="text-[11px] text-fg-muted hover:text-fg">
          Clear
        </button>
      </div>
    </details>
  );
}

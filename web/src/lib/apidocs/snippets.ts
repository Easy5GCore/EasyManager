// Request URLs and code samples (curl, Python requests, JavaScript fetch).
// Samples authenticate with an API token from $EASYMANAGER_TOKEN; the real
// token is never written into a sample.

export interface SampleRequest {
  method: string;
  /** Absolute base URL, e.g. https://manager.example.net/api/v1 */
  base: string;
  /** Path template, e.g. /users/{id} */
  path: string;
  pathParams?: Record<string, string | number | undefined>;
  query?: [string, string][];
  /** JSON body (any JSON value); undefined = no body. */
  body?: unknown;
  /** A body that isn't valid JSON is sent as typed. */
  rawBody?: string;
  /** No Authorization header (public operations such as sign-in). */
  noAuth?: boolean;
}

/** fillPath substitutes path parameters, percent-encoding each value. */
export function fillPath(path: string, params: Record<string, string | number | undefined> = {}): string {
  return path.replace(/\{([^}]+)\}/g, (whole, name: string) => {
    const v = params[name];
    return v === undefined || v === "" ? whole : encodeURIComponent(String(v));
  });
}

/** queryString renders query parameters, skipping empty values. */
export function queryString(query: [string, string][] = []): string {
  const q = new URLSearchParams();
  for (const [k, v] of query) if (v !== "") q.append(k, v);
  const s = q.toString();
  return s ? `?${s}` : "";
}

export function buildUrl(r: Pick<SampleRequest, "base" | "path" | "pathParams" | "query">): string {
  return r.base.replace(/\/+$/, "") + fillPath(r.path, r.pathParams) + queryString(r.query);
}

/** shellQuote single-quotes s for POSIX shells. */
export function shellQuote(s: string): string {
  if (/^[A-Za-z0-9_@%+=:,./-]+$/.test(s)) return s;
  return `'${s.replace(/'/g, `'\\''`)}'`;
}

function bodyText(r: SampleRequest): string | undefined {
  if (r.rawBody !== undefined) return r.rawBody;
  if (r.body === undefined) return undefined;
  return JSON.stringify(r.body, null, 2);
}

export function curlCommand(r: SampleRequest): string {
  const lines: string[] = [];
  const m = r.method.toUpperCase();
  lines.push(`curl -sS${m === "GET" ? "" : ` -X ${m}`} ${shellQuote(buildUrl(r))}`);
  if (!r.noAuth) lines.push(`-H "Authorization: Bearer $EASYMANAGER_TOKEN"`);
  const b = bodyText(r);
  if (b !== undefined) {
    lines.push(`-H 'Content-Type: application/json'`);
    lines.push(`--data-raw ${shellQuote(b)}`);
  }
  return lines.join(" \\\n  ");
}

/** pyLiteral renders a JSON value as a Python literal. */
export function pyLiteral(v: unknown, indent = 0): string {
  const pad = (n: number) => "    ".repeat(n);
  if (v === null || v === undefined) return "None";
  if (v === true) return "True";
  if (v === false) return "False";
  if (typeof v === "number") return Number.isFinite(v) ? String(v) : "None";
  if (typeof v === "string") return JSON.stringify(v);
  if (Array.isArray(v)) {
    if (!v.length) return "[]";
    if (v.every((x) => x === null || typeof x !== "object") && JSON.stringify(v).length < 60) {
      return `[${v.map((x) => pyLiteral(x)).join(", ")}]`;
    }
    return `[\n${v.map((x) => pad(indent + 1) + pyLiteral(x, indent + 1)).join(",\n")},\n${pad(indent)}]`;
  }
  const entries = Object.entries(v as Record<string, unknown>);
  if (!entries.length) return "{}";
  return `{\n${entries.map(([k, x]) => `${pad(indent + 1)}${JSON.stringify(k)}: ${pyLiteral(x, indent + 1)}`).join(",\n")},\n${pad(indent)}}`;
}

export function pythonSnippet(r: SampleRequest): string {
  const m = r.method.toLowerCase();
  const url = r.base.replace(/\/+$/, "") + fillPath(r.path, r.pathParams);
  const out: string[] = [];
  out.push(r.noAuth ? "import requests" : "import os\nimport requests");
  out.push("");
  if (!r.noAuth) out.push(`TOKEN = os.environ["EASYMANAGER_TOKEN"]`);
  const args: string[] = [`    ${JSON.stringify(url)}`];
  const hdrs: string[] = [];
  if (!r.noAuth) hdrs.push(`"Authorization": f"Bearer {TOKEN}"`);
  if (r.rawBody !== undefined) hdrs.push(`"Content-Type": "application/json"`);
  if (hdrs.length) args.push(`    headers={${hdrs.join(", ")}}`);
  const query = (r.query ?? []).filter(([, v]) => v !== "");
  if (query.length) {
    args.push(`    params={${query.map(([k, v]) => `${JSON.stringify(k)}: ${JSON.stringify(v)}`).join(", ")}}`);
  }
  if (r.rawBody !== undefined) args.push(`    data=${JSON.stringify(r.rawBody)}`);
  else if (r.body !== undefined) args.push(`    json=${pyLiteral(r.body, 1)}`);
  args.push("    timeout=30");
  out.push(`r = requests.${m}(\n${args.join(",\n")},\n)`);
  out.push("r.raise_for_status()");
  out.push(`print(r.json() if r.content else r.status_code)`);
  return out.join("\n");
}

export function fetchSnippet(r: SampleRequest): string {
  const m = r.method.toUpperCase();
  const headers: string[] = [];
  if (!r.noAuth) headers.push("    Authorization: `Bearer ${process.env.EASYMANAGER_TOKEN}`,");
  const b = r.rawBody !== undefined ? JSON.stringify(r.rawBody) : r.body !== undefined ? `JSON.stringify(${indentJSON(r.body, 2)})` : undefined;
  if (b !== undefined) headers.push(`    "Content-Type": "application/json",`);
  const init: string[] = [`  method: ${JSON.stringify(m)},`];
  if (headers.length) init.push(`  headers: {\n${headers.join("\n")}\n  },`);
  if (b !== undefined) init.push(`  body: ${b},`);
  return [
    `const res = await fetch(${JSON.stringify(buildUrl(r))}, {`,
    ...init,
    `});`,
    `if (!res.ok) throw new Error((await res.json()).detail ?? res.statusText);`,
    `console.log(res.status === 204 ? res.status : await res.json());`,
  ].join("\n");
}

function indentJSON(v: unknown, spaces: number): string {
  return JSON.stringify(v, null, 2).replace(/\n/g, "\n" + " ".repeat(spaces));
}

// Example values generated from schemas: the spec's own examples when it
// has them, otherwise realistic values from field names, formats and enums.
// Addresses come from the documentation ranges (RFC 5737, RFC 3849) and
// names from example.net.
import { normalize } from "./spec.ts";
import type { Parameter, Schema, Spec } from "./types.ts";

export type ExampleMode = "request" | "response";

const SHA256 = "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08";

// Name rules: the first match wins. Names are matched in lower case.
const STRING_RULES: [RegExp, string | ((name: string) => string)][] = [
  [/^domain$/, "example.net"],
  [/fqdn|hostname|^host_name$/, "manager.example.net"],
  [/(^|_)(ip|ipv4|address|addr|gateway|peer|host|server)$|_ips?$|^ips?$|nameserver|dns_server/, "192.0.2.10"],
  [/ipv6/, "2001:db8::10"],
  [/cidr|subnet|prefix_v4|network$/, "198.51.100.0/24"],
  [/mac/, "00:00:5e:00:53:01"],
  [/(^|_)(interface|iface|ifname|dev|device)$/, "ens18"],
  [/(^|_)uri$|^url$|_url$/, "https://manager.example.net/"],
  [/email/, "ops@example.net"],
  [/^username$|^user$|_username$|^actor$|started_by|created_by_name/, "operator"],
  [/display_name|full_name/, "Network Operator"],
  [/password|passphrase/, "example-password"],
  [/csrf_token/, "Zm9yLWRvY3Mtb25seQ"],
  [/setup_token/, "setup-token-from-the-install-log"],
  [/^token$|api_token/, "emgr_0a1b2c3d_EXAMPLE-not-a-real-token-000000000000"],
  [/^prefix$/, "0a1b2c3d"],
  [/ticket/, "mfa-ticket-example"],
  [/^code$|totp|otp/, "123456"],
  [/sha|checksum|digest|hash/, SHA256],
  [/fingerprint/, "SHA256:47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3hSuFU"],
  [/^(path|file|filename)$|_path$/, "/etc/easymanager/easymanager.yaml"],
  [/^rel$/, "easymanager.yaml"],
  [/^unit$|_unit$|^service$/, "easymanager-api.service"],
  [/^language$/, "yaml"],
  [/^format$/, "json"],
  [/^kind$/, "network.apply"],
  [/^title$/, "Apply the network settings"],
  [/^version$/, "1.0.0"],
  [/^role$|_role$/, "admin"],
  [/^permission/, "config.read"],
  [/^scope$/, "all"],
  [/^q$|query|filter|grep/, "example.net"],
  [/^(name|label)$|_name$/, (n) => (n === "name" || n === "label" ? "example" : n.replace(/_name$/, "") + "-example")],
  [/^(id|uuid)$|_id$/, "c0ffee01"],
  [/error|^detail$|message|summary|description|reason|note/, "Example text."],
  [/^status$|^state$|^result$/, "ok"],
];

const INT_RULES: [RegExp, number][] = [
  [/ssh_port/, 22],
  [/port$/, 53],
  [/_ms$|rtt|latency/, 42],
  [/seconds|uptime/, 86400],
  [/minutes|_min$/, 10],
  [/ttl/, 300],
  [/expires|timeout/, 3600],
  [/^tos$/, 184],
  [/^limit$/, 50],
  [/^offset$|^after$|before/, 0],
  [/progress/, 100],
  [/size|bytes/, 2048],
  [/^(id|seq)$|_id$/, 42],
  [/count|total|calls|channels|dialogs|messages|events|errors|warnings|processes|connections/, 2],
];

function bounded(v: number, s: Schema, integer: boolean): number {
  let x = v;
  const min = typeof s.exclusiveMinimum === "number" ? s.exclusiveMinimum + (integer ? 1 : 0.5) : s.minimum;
  const max = typeof s.exclusiveMaximum === "number" ? s.exclusiveMaximum - (integer ? 1 : 0.5) : s.maximum;
  if (min !== undefined && x < min) x = min;
  if (max !== undefined && x > max) x = max;
  return x;
}

/** A value for a simple pattern such as ^[0-9]{15}$ or ^[0-9a-f]{32}$. */
function fromPattern(p: string | undefined): string | undefined {
  if (!p) return undefined;
  const m = /^\^?\[?(\\d|0-9|0-9a-fA-F|0-9a-f|0-9A-F|a-fA-F0-9|a-f0-9)\]?\{(\d+)(?:,(\d*))?\}\$?$/.exec(p);
  if (!m) return undefined;
  const n = Number(m[2]);
  const hex = /a-f|A-F/.test(m[1]);
  const digits = hex ? "0123456789abcdef" : "0123456789";
  let out = "";
  for (let i = 0; i < n; i++) out += digits[(i + 1) % digits.length];
  return out;
}

function stringFor(name: string, s: Schema): string {
  const n = name.toLowerCase();
  switch (s.format) {
    case "date-time":
      return "2026-01-15T09:30:00Z";
    case "date":
      return "2026-01-15";
    case "time":
      return "09:30:00";
    case "duration":
      return "PT5M";
    case "email":
      return "ops@example.net";
    case "uuid":
      return "3f2c8a5e-6b1d-4c2e-9a7f-0d1e2f3a4b5c";
    case "ipv4":
      return "192.0.2.10";
    case "ipv6":
      return "2001:db8::10";
    case "hostname":
      return "manager.example.net";
    case "password":
      return "example-password";
    case "binary":
    case "byte":
      return "ZXhhbXBsZQ==";
    case "uri":
    case "url":
      if (!/uri|url/.test(n)) return "https://192.0.2.10/";
  }
  let v: string | undefined;
  for (const [re, val] of STRING_RULES) {
    if (re.test(n)) {
      v = typeof val === "function" ? val(n) : val;
      break;
    }
  }
  const p = fromPattern(s.pattern);
  if (p !== undefined && (v === undefined || !matches(s.pattern!, v))) v = p;
  v ??= "example";
  if (s.maxLength !== undefined && v.length > s.maxLength) v = v.slice(0, s.maxLength);
  if (s.minLength !== undefined && v.length < s.minLength) v = v.padEnd(s.minLength, "0");
  return v;
}

function matches(pattern: string, v: string): boolean {
  try {
    return new RegExp(pattern).test(v);
  } catch {
    return true; // a Go-only pattern: keep the name-based value
  }
}

function intFor(name: string, s: Schema): number {
  const n = name.toLowerCase();
  let v = 1;
  for (const [re, val] of INT_RULES) {
    if (re.test(n)) {
      v = val;
      break;
    }
  }
  return bounded(v, s, true);
}

/** specExample returns the schema's own example, if any. */
function specExample(s: Schema): { ok: boolean; value?: unknown } {
  if (s.examples?.length) return { ok: true, value: s.examples[0] };
  if (s.example !== undefined) return { ok: true, value: s.example };
  return { ok: false };
}

function singular(name: string): string {
  if (/ies$/.test(name)) return name.replace(/ies$/, "y");
  if (/(ss|us)$/.test(name)) return name;
  return name.replace(/s$/, "");
}

export interface ExampleOptions {
  mode: ExampleMode;
  /** The field name, for name-based values. */
  name?: string;
  /** Only required properties (below the top level too). */
  requiredOnly?: boolean;
  maxDepth?: number;
}

/** exampleFromSchema builds an example value for a schema. */
export function exampleFromSchema(spec: Spec, schema: Schema | undefined, opts: ExampleOptions): unknown {
  return gen(spec, schema, opts.name ?? "", opts, 0, []);
}

function gen(spec: Spec, schema: Schema | undefined, name: string, o: ExampleOptions, depth: number, stack: string[]): unknown {
  const n = normalize(spec, schema, stack);
  const s = n.schema;
  if (n.circular) return n.types.includes("array") ? [] : {};
  const next = [...stack, ...n.refs];
  const ex = specExample(s);
  if (ex.ok && !(typeof ex.value === "string" && ex.value.startsWith("/api/v1/schemas/"))) return ex.value;
  if (s.const !== undefined) return s.const;
  if (s.enum?.length) return s.enum.find((e) => e !== "" && e !== null) ?? s.enum[0];
  if (s.default !== undefined && !(Array.isArray(s.default) && s.default.length === 0)) return s.default;
  const variants = s.oneOf ?? s.anyOf;
  if (variants?.length) return gen(spec, variants[0], name, o, depth, next);
  const type = n.types[0];
  if (depth > (o.maxDepth ?? 8)) return type === "array" ? [] : type === "object" ? {} : null;
  switch (type) {
    case "object": {
      const out: Record<string, unknown> = {};
      const req = new Set(s.required ?? []);
      for (const [k, ps] of Object.entries(s.properties ?? {})) {
        if (k === "$schema") continue;
        const pn = normalize(spec, ps, next);
        if (o.mode === "request" && pn.schema.readOnly) continue;
        if (o.mode === "response" && pn.schema.writeOnly) continue;
        if (o.requiredOnly && !req.has(k)) continue;
        // Optional error strings are absent when all is well.
        if (!req.has(k) && /(^|_)error$/.test(k) && pn.types[0] === "string") continue;
        out[k] = gen(spec, ps, k, o, depth + 1, next);
      }
      const ap = s.additionalProperties;
      if (!s.properties && ap && typeof ap === "object") {
        out[mapKey(name)] = gen(spec, ap, singular(name), o, depth + 1, next);
      }
      return out;
    }
    case "array": {
      const count = Math.max(1, s.minItems ?? 1);
      const items: unknown[] = [];
      for (let i = 0; i < count; i++) items.push(gen(spec, s.items, singular(name), o, depth + 1, next));
      return items;
    }
    case "string":
      return stringFor(name, s);
    case "integer":
      return intFor(name, s);
    case "number":
      return bounded(/ratio|percent|pct|load/.test(name) ? 0.25 : 1.5, s, false);
    case "boolean":
      return /^(enabled|registered|ok|ready|active|running|exists|installed)$/.test(name);
    case "null":
      return null;
  }
  // No type: anything goes.
  return o.mode === "request" ? {} : null;
}

function mapKey(name: string): string {
  const n = name.toLowerCase();
  if (/service|unit/.test(n)) return "easymanager-api.service";
  if (/component/.test(n)) return "dns";
  if (/field|header|label|tag/.test(n)) return "key";
  return "example";
}

/** exampleForParameter is a placeholder value for a path or query parameter. */
export function exampleForParameter(spec: Spec, p: Parameter): unknown {
  if (p.example !== undefined) return p.example;
  const v = exampleFromSchema(spec, p.schema, { mode: "request", name: p.name });
  if (Array.isArray(v)) return v[0];
  return v;
}

/** problemExample is an RFC 9457 problem document as the API returns it. */
export function problemExample(status = 422): Record<string, unknown> {
  const titles: Record<number, string> = {
    400: "Bad Request",
    401: "Unauthorized",
    403: "Forbidden",
    404: "Not Found",
    409: "Conflict",
    422: "Unprocessable Entity",
    429: "Too Many Requests",
    500: "Internal Server Error",
    502: "Bad Gateway",
    503: "Service Unavailable",
  };
  if (status === 422) {
    return {
      title: titles[422],
      status: 422,
      detail: "validation failed",
      errors: [
        { message: "expected string length >= 1", location: "body.name", value: "" },
      ],
    };
  }
  return { title: titles[status] ?? "Error", status, detail: status === 403 ? "missing permission config.write" : "Example detail." };
}

// Reading the OpenAPI document: operations, $refs, allOf merging and the
// tag groups the reference's navigation shows.
import type { MediaType, OpInfo, Operation, Parameter, Schema, Spec } from "./types.ts";

const METHODS = ["get", "post", "put", "patch", "delete", "head", "options"];

/** listOperations flattens the paths into operations, in path order. */
export function listOperations(spec: Spec): OpInfo[] {
  const out: OpInfo[] = [];
  for (const [path, item] of Object.entries(spec.paths ?? {})) {
    for (const m of METHODS) {
      const op = (item as Record<string, Operation | undefined>)[m];
      if (!op) continue;
      const perm = op["x-permission"];
      out.push({
        id: op.operationId ?? `${m}-${path}`,
        method: m.toUpperCase(),
        path,
        summary: op.summary ?? "",
        description: op.description ?? "",
        tag: op.tags?.[0] ?? "other",
        op,
        permissions: perm ? perm.split(/\s+/).filter(Boolean) : [],
        conditional: (op["x-permission-conditional"] ?? "").split(/\s+/).filter(Boolean),
        public: op["x-public"] === true,
      });
    }
  }
  return out;
}

/** Tag labels, descriptions and navigation order. */
export const TAGS: Record<string, { label: string; description: string }> = {
  setup: { label: "Setup", description: "First-run setup: create the first administrator." },
  auth: { label: "Authentication", description: "Sign-in, sessions, two-factor and passkeys." },
  users: { label: "Users", description: "Administrator accounts." },
  roles: { label: "Roles", description: "Roles and the permissions they grant." },
  tokens: { label: "API tokens", description: "Bearer tokens for scripts and integrations." },
  "service-accounts": { label: "Service Accounts", description: "Accounts for scripts and integrations, and their tokens." },
  cluster: { label: "Cluster", description: "Adopt an Easy5GCore cluster through its packet core, read it live, forget it." },
  system: { label: "System", description: "Version, host and TLS." },
  jobs: { label: "Jobs", description: "Long-running actions and their progress." },
  history: { label: "History", description: "Versions of the sign-in settings, and rollback." },
  audit: { label: "Audit", description: "Who changed what, and when." },
};
const TAG_ORDER = Object.keys(TAGS);

export function tagLabel(tag: string): string {
  return TAGS[tag]?.label ?? tag.replace(/[-_]/g, " ").replace(/^\w/, (c) => c.toUpperCase());
}

/** groupByTag groups operations by their first tag in navigation order. */
export function groupByTag(ops: OpInfo[]): { tag: string; ops: OpInfo[] }[] {
  const m = new Map<string, OpInfo[]>();
  for (const o of ops) {
    const l = m.get(o.tag) ?? [];
    l.push(o);
    m.set(o.tag, l);
  }
  const rank = (t: string) => {
    const i = TAG_ORDER.indexOf(t);
    return i < 0 ? TAG_ORDER.length : i;
  };
  return [...m.entries()]
    .sort(([a], [b]) => rank(a) - rank(b) || a.localeCompare(b))
    .map(([tag, list]) => ({
      tag,
      ops: list.sort((a, b) => a.path.localeCompare(b.path) || methodRank(a.method) - methodRank(b.method)),
    }));
}

function methodRank(m: string) {
  return ["GET", "POST", "PUT", "PATCH", "DELETE"].indexOf(m);
}

/** searchOps keeps operations matching every word of q (method, path, summary, ID, tag). */
export function searchOps(ops: OpInfo[], q: string): OpInfo[] {
  const words = q.toLowerCase().split(/\s+/).filter(Boolean);
  if (!words.length) return ops;
  return ops.filter((o) => {
    const hay = `${o.method} ${o.path} ${o.summary} ${o.id} ${o.tag} ${tagLabel(o.tag)}`.toLowerCase();
    return words.every((w) => hay.includes(w));
  });
}

/** resolveRef follows a local JSON pointer ("#/components/schemas/X"). */
export function resolveRef(spec: Spec, ref: string): Schema | undefined {
  if (!ref.startsWith("#/")) return undefined;
  let cur: unknown = spec;
  for (const raw of ref.slice(2).split("/")) {
    const key = raw.replace(/~1/g, "/").replace(/~0/g, "~");
    if (cur == null || typeof cur !== "object") return undefined;
    cur = (cur as Record<string, unknown>)[key];
  }
  return cur as Schema | undefined;
}

export function refName(ref: string): string {
  return ref.slice(ref.lastIndexOf("/") + 1);
}

export interface Normalized {
  schema: Schema;
  /** The component name when the schema was a $ref. */
  ref?: string;
  /** A $ref that is already being expanded higher up. */
  circular?: boolean;
  /** Every $ref followed; pass them down (with the caller's) as `stack`. */
  refs: string[];
  nullable: boolean;
  /** The non-null types. */
  types: string[];
}

/**
 * normalize resolves $ref chains, merges allOf, and splits "null" off the
 * type (3.1 type arrays, 3.0 nullable, or a oneOf/anyOf null member).
 * `stack` holds the $refs being expanded, to stop at cycles.
 */
export function normalize(spec: Spec, input: Schema | undefined, stack: string[] = []): Normalized {
  let s: Schema = input ?? {};
  let ref: string | undefined;
  const seen = new Set<string>();
  while (s.$ref) {
    const r = s.$ref;
    if (stack.includes(r) || seen.has(r)) {
      return { schema: {}, ref: refName(r), circular: true, nullable: false, types: [], refs: [] };
    }
    seen.add(r);
    ref = refName(r);
    const target = resolveRef(spec, r) ?? {};
    // Sibling keywords (a description next to the $ref) win over the target's.
    const { $ref: _drop, ...siblings } = s;
    void _drop;
    s = { ...target, ...siblings };
  }
  if (s.allOf?.length) {
    s = mergeAllOf(spec, s, [...stack, ...seen]);
  }
  let nullable = s.nullable === true;
  let types: string[] = [];
  if (Array.isArray(s.type)) {
    types = s.type.filter((t) => t !== "null");
    if (types.length !== s.type.length) nullable = true;
  } else if (s.type) {
    if (s.type === "null") nullable = true;
    else types = [s.type];
  }
  for (const key of ["oneOf", "anyOf"] as const) {
    const list = s[key];
    if (!list?.length) continue;
    const rest = list.filter((x) => !(x.type === "null" || (Array.isArray(x.type) && x.type.length === 1 && x.type[0] === "null")));
    if (rest.length !== list.length) {
      nullable = true;
      if (rest.length === 1) {
        // "X or null": show X.
        const { [key]: _omit, ...others } = s;
        void _omit;
        const inner = normalize(spec, { ...rest[0], ...pick(others, ["description", "title", "default"]) }, [...stack, ...seen]);
        return { ...inner, ref: inner.ref ?? ref, refs: [...seen, ...inner.refs], nullable: true };
      }
      s = { ...s, [key]: rest };
    }
  }
  if (!types.length) {
    if (s.properties || (s.additionalProperties && typeof s.additionalProperties === "object")) types = ["object"];
    else if (s.items) types = ["array"];
  }
  return { schema: s, ref, nullable, types, refs: [...seen] };
}

function pick(s: Schema, keys: (keyof Schema)[]): Schema {
  const o: Schema = {};
  for (const k of keys) if (s[k] !== undefined) (o as Record<string, unknown>)[k as string] = s[k];
  return o;
}

function mergeAllOf(spec: Spec, s: Schema, stack: string[]): Schema {
  const { allOf, ...rest } = s;
  const out: Schema = {};
  const props: Record<string, Schema> = {};
  const req = new Set<string>();
  for (const part of [...(allOf ?? []), rest]) {
    const n = normalize(spec, part, stack).schema;
    for (const [k, v] of Object.entries(n)) {
      if (k === "properties" || k === "required") continue;
      if (v !== undefined) (out as Record<string, unknown>)[k] = v;
    }
    Object.assign(props, n.properties ?? {});
    for (const r of n.required ?? []) req.add(r);
  }
  if (Object.keys(props).length) out.properties = props;
  if (req.size) out.required = [...req];
  delete out.allOf;
  return out;
}

/** jsonContent returns the JSON media type of a request or response. */
export function jsonContent(content?: Record<string, MediaType>): { type: string; media: MediaType } | undefined {
  if (!content) return undefined;
  const key =
    Object.keys(content).find((k) => k === "application/json") ??
    Object.keys(content).find((k) => /json/.test(k)) ??
    Object.keys(content)[0];
  return key ? { type: key, media: content[key] } : undefined;
}

export function requestBody(op: Operation): { type: string; schema?: Schema; required: boolean; media: MediaType } | undefined {
  const c = jsonContent(op.requestBody?.content);
  if (!c) return undefined;
  return { type: c.type, schema: c.media.schema, required: op.requestBody?.required ?? false, media: c.media };
}

export interface ResponseInfo {
  status: string;
  description: string;
  contentType?: string;
  schema?: Schema;
  media?: MediaType;
}

export function responseList(op: Operation): ResponseInfo[] {
  return Object.entries(op.responses ?? {})
    .map(([status, r]) => {
      const c = jsonContent(r.content);
      return { status, description: r.description ?? "", contentType: c?.type, schema: c?.media.schema, media: c?.media };
    })
    .sort((a, b) => statusRank(a.status) - statusRank(b.status));
}

function statusRank(s: string) {
  return s === "default" ? 1000 : Number(s) || 999;
}

/** successResponse is the first 2xx response. */
export function successResponse(op: Operation): ResponseInfo | undefined {
  return responseList(op).find((r) => /^2/.test(r.status));
}

export function parameters(op: Operation): Parameter[] {
  const order = { path: 0, query: 1, header: 2, cookie: 3 } as const;
  return [...(op.parameters ?? [])].sort((a, b) => order[a.in] - order[b.in]);
}

/** missingPermissions lists what `can` lacks to call the operation. */
export function missingPermissions(o: OpInfo, can: (perm: string) => boolean): string[] {
  if (o.public) return [];
  return o.permissions.filter((p) => !can(p));
}

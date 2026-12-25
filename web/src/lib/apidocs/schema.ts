// schemaTree turns a JSON schema into the expandable field tree the
// reference shows: one node per property, array item or map value, with
// $refs resolved, allOf merged, oneOf/anyOf as variants and nullability
// folded into the node.
import { isSecretSchema } from "./secrets.ts";
import { normalize } from "./spec.ts";
import type { Schema, Spec } from "./types.ts";

export interface TreeNode {
  /** Property name; "[]" for array items, "{key}" for map values. */
  name: string;
  required: boolean;
  /** Human-readable type, e.g. "string (date-time)" or "array of User". */
  type: string;
  refName?: string;
  nullable: boolean;
  description?: string;
  enum?: unknown[];
  hasDefault: boolean;
  default?: unknown;
  examples?: unknown[];
  /** Validation rules in words: "≥ 1", "≤ 500 chars", "pattern ^[0-9]{15}$". */
  constraints: string[];
  readOnly: boolean;
  writeOnly: boolean;
  secret: boolean;
  deprecated: boolean;
  circular: boolean;
  children: TreeNode[];
  variants?: { label: string; node: TreeNode }[];
}

export interface TreeOptions {
  /** request: hide readOnly fields; response: hide writeOnly fields. */
  mode?: "request" | "response";
  maxDepth?: number;
}

export function schemaTree(spec: Spec, schema: Schema | undefined, opts: TreeOptions = {}): TreeNode {
  return build(spec, schema, "", true, opts, 0, []);
}

function typeLabel(types: string[], s: Schema, ref: string | undefined, item?: TreeNode): string {
  const t = types[0];
  if (t === "array") return item ? `array of ${item.refName ?? item.type}` : "array";
  if (t === "object" && ref) return ref;
  if (!t) {
    if (s.oneOf || s.anyOf) return ref ?? "one of";
    return ref ?? "any";
  }
  const base = types.join(" | ");
  return s.format && t !== "object" ? `${base} (${s.format})` : base;
}

function constraintsOf(s: Schema, t: string | undefined): string[] {
  const c: string[] = [];
  const num = (v: number | boolean | undefined) => (typeof v === "number" ? v : undefined);
  if (s.minimum !== undefined) c.push(`≥ ${s.minimum}`);
  if (num(s.exclusiveMinimum) !== undefined) c.push(`> ${s.exclusiveMinimum}`);
  if (s.maximum !== undefined) c.push(`≤ ${s.maximum}`);
  if (num(s.exclusiveMaximum) !== undefined) c.push(`< ${s.exclusiveMaximum}`);
  if (s.minLength !== undefined && s.maxLength !== undefined && s.minLength === s.maxLength) c.push(`exactly ${s.minLength} chars`);
  else {
    if (s.minLength !== undefined && s.minLength > 0) c.push(`≥ ${s.minLength} chars`);
    if (s.maxLength !== undefined) c.push(`≤ ${s.maxLength} chars`);
  }
  if (s.pattern) c.push(`pattern ${s.pattern}`);
  if (t === "array") {
    if (s.minItems !== undefined && s.minItems > 0) c.push(`≥ ${s.minItems} items`);
    if (s.maxItems !== undefined) c.push(`≤ ${s.maxItems} items`);
    if (s.uniqueItems) c.push("unique items");
  }
  return c;
}

function build(
  spec: Spec,
  schema: Schema | undefined,
  name: string,
  required: boolean,
  o: TreeOptions,
  depth: number,
  stack: string[],
): TreeNode {
  const n = normalize(spec, schema, stack);
  const s = n.schema;
  const node: TreeNode = {
    name,
    required,
    type: n.circular ? `${n.ref} (recursive)` : "",
    refName: n.ref,
    nullable: n.nullable,
    description: s.description || s.title || undefined,
    enum: s.enum,
    hasDefault: s.default !== undefined,
    default: s.default,
    examples: s.examples ?? (s.example !== undefined ? [s.example] : undefined),
    constraints: constraintsOf(s, n.types[0]),
    readOnly: !!s.readOnly,
    writeOnly: !!s.writeOnly,
    secret: isSecretSchema(name, s, n.types),
    deprecated: !!s.deprecated,
    circular: !!n.circular,
    children: [],
  };
  if (n.circular) return node;
  const next = [...stack, ...n.refs];
  const deeper = depth < (o.maxDepth ?? 12);
  const t = n.types[0];
  if (t === "object" && deeper) {
    const req = new Set(s.required ?? []);
    for (const [k, ps] of Object.entries(s.properties ?? {})) {
      if (k === "$schema") continue; // huma's link to the JSON schema
      const child = build(spec, ps, k, req.has(k), o, depth + 1, next);
      if (o.mode === "request" && child.readOnly) continue;
      if (o.mode === "response" && child.writeOnly) continue;
      node.children.push(child);
    }
    const ap = s.additionalProperties;
    if (ap && typeof ap === "object") {
      node.children.push(build(spec, ap, "{key}", false, o, depth + 1, next));
      if (!s.properties && !n.ref) node.type = `map of ${node.children[0].refName ?? node.children[0].type}`;
    }
  }
  let item: TreeNode | undefined;
  if (t === "array" && s.items) {
    item = build(spec, s.items, "[]", true, o, depth + 1, next);
    if (deeper) {
      // An array of objects shows the item's fields directly.
      if (item.children.length && !item.variants) node.children = item.children;
      else if (item.variants) node.variants = item.variants;
    }
  }
  const variants = s.oneOf ?? s.anyOf;
  if (variants?.length && deeper) {
    node.variants = variants.map((v, i) => {
      const vn = build(spec, v, name, required, o, depth + 1, next);
      return { label: vn.refName ?? (vn.type || `option ${i + 1}`), node: vn };
    });
  }
  if (!node.type) node.type = typeLabel(n.types, s, n.ref, item);
  if (item?.enum && !node.enum) node.enum = item.enum;
  return node;
}

/** secretFields collects the names of fields the schema marks secret. */
export function secretFields(spec: Spec, schema: Schema | undefined): Set<string> {
  const out = new Set<string>();
  const walk = (n: TreeNode) => {
    if (n.secret && n.name && !n.name.startsWith("[") && !n.name.startsWith("{")) out.add(n.name);
    n.children.forEach(walk);
    n.variants?.forEach((v) => walk(v.node));
  };
  walk(schemaTree(spec, schema, { maxDepth: 8 }));
  return out;
}

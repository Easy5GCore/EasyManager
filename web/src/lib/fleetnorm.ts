// EasyManager's own views of product data (GET /cluster, /cluster/alerts, /overview/service) carry lists that came
// from other programs' JSON (the core's cluster model, the products' overviews). Go marshals a nil slice as null, and
// a view that reads .length or .map on it crashes. Every list the pages read passes through here at the fetch layer,
// so the views never depend on the backend sending [] (fleetnorm.test.ts feeds null for each one).
import { list, rec } from "./epdgnorm.ts";

/** One list inside an object: the key and what is below each element. */
type Spec = { [key: string]: Spec | null };

function fix(o: unknown, spec: Spec): void {
  if (o === null || typeof o !== "object") return;
  const r = o as Record<string, unknown>;
  for (const [k, sub] of Object.entries(spec)) {
    r[k] = list(r[k]);
    if (sub) for (const el of r[k] as unknown[]) fix(el, sub);
  }
}
function fixObj(o: unknown, key: string, spec: Spec): void {
  const r = rec<Record<string, unknown>>(o);
  if (r[key] !== null && typeof r[key] === "object") fix(r[key], spec);
}

const NODE_LISTS: Spec = { floating: null, nodes: null };
const PAIR_LISTS: Spec = { floating: null, nodes: null };

/** normFleetView is GET /cluster with every list an array (the stored pairs and nodes, ownership, core nodes, the core's model). */
export function normFleetView<T>(v: T): T {
  if (v === null || typeof v !== "object") return v;
  const o = v as Record<string, unknown>;
  fix(o, { pairs: { nodes: { floating: null }, floating: null }, ownership: { nodes: null } });
  fixObj(o, "core", { nodes: null });
  fixObj(o, "manager", { nodes: null });
  const live = rec<Record<string, unknown>>(o.live);
  if (live.model !== null && typeof live.model === "object") fix(live.model, { pairs: { ...PAIR_LISTS, nodes: NODE_LISTS }, bgp: null });
  const model = live.model as Record<string, unknown> | null | undefined;
  if (model && typeof model === "object" && "manager" in model) fixObj(model, "manager", { nodes: null });
  return v;
}

/** normAlerts is GET /cluster/alerts. */
export function normAlerts<T>(v: T): T {
  if (v !== null && typeof v === "object") fix(v, { items: null });
  return v;
}

/** normServiceOverview is GET /overview/service. */
export function normServiceOverview<T>(v: T): T {
  if (v !== null && typeof v === "object") fix(v, { features: { hints: null, radios: null }, sources: null });
  return v;
}

/** normOwnership is the ownership list of a fleet view on its own. */
export function normOwnership<T>(v: T): T {
  if (Array.isArray(v)) for (const x of v) fix(x, { nodes: null });
  return v;
}

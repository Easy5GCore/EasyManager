// A standby node's own pages: calls to the node's standby scope through
// EasyManager (/api/v1/standby/{product}/{node}/api/v1/...), which forwards
// them with the product's owner token (the standby has no sessions). The pure
// helpers are tested in standby.test.ts.
import { ApiError, appHeaders } from "./api.ts";

export type StandbyProduct = "core" | "ims" | "dns";

/** standbyFetch calls one operation of a standby node's scope. JSON in, JSON out; a problem becomes an ApiError. */
export async function standbyFetch<T>(product: StandbyProduct, node: "a" | "b", path: string, init?: { method?: string; body?: unknown }): Promise<T> {
  const method = init?.method ?? "GET";
  const headers = new Headers({ Accept: "application/json" });
  appHeaders(method, headers);
  let body: BodyInit | undefined;
  if (init?.body !== undefined) {
    headers.set("Content-Type", "application/json");
    body = JSON.stringify(init.body);
  }
  const r = await fetch(`/api/v1/standby/${product}/${node}/api/v1/${path.replace(/^\//, "")}`, { method, headers, body, credentials: "same-origin" });
  if (!r.ok) {
    let detail = r.statusText || `HTTP ${r.status}`;
    let code = "";
    try {
      const p = (await r.json()) as { detail?: string; code?: string };
      detail = p.detail || detail;
      code = p.code ?? "";
    } catch {
      /* not JSON */
    }
    throw new ApiError(r.status, detail, code);
  }
  return (await r.json()) as T;
}

/** The part of GET /system a standby page shows. */
export interface StandbySystem {
  version: string;
  host?: { hostname?: string; os?: string; kernel?: string; uptime_seconds?: number; load1?: number } | null;
  agent_error?: string;
}

/** One managed service as GET /services lists it. */
export interface StandbyService {
  name: string;
  title?: string;
  description?: string;
  active_state: string;
  sub_state: string;
}

/** The part of GET /system/time a standby page shows. */
export interface StandbyTime {
  settings?: unknown;
  state: { hostname?: string; timezone?: string; synchronized?: boolean; now?: string };
}

/** The part of GET /system/tls a standby page shows. */
export interface StandbyTLS {
  certificate: { subject?: string; issuer?: string; not_after?: string; dns_names?: string[]; ips?: string[] };
  suggested_names?: string[];
  suggested_ips?: string[];
}

/** uptimeText is "3 d 4 h", "5 h 12 min" or "7 min". */
export function uptimeText(seconds: number | undefined): string {
  if (seconds === undefined || !Number.isFinite(seconds) || seconds < 0) return "unknown";
  const m = Math.floor(seconds / 60);
  const d = Math.floor(m / 1440);
  const h = Math.floor((m % 1440) / 60);
  if (d > 0) return `${d} d ${h} h`;
  if (h > 0) return `${h} h ${m % 60} min`;
  return `${m} min`;
}

/** serviceTone colours a service: running is good, failed is bad, the rest are neutral. */
export function serviceTone(s: Pick<StandbyService, "active_state" | "sub_state">): "ok" | "err" | "neutral" {
  if (s.active_state === "active") return "ok";
  if (s.active_state === "failed") return "err";
  return "neutral";
}

/** restartBody: a standby restarts services only; the active-target units stay with the active node (the node says so with 409). */
export function restartBody(reason: string): { action: "restart"; reason: string } {
  return { action: "restart", reason: reason.slice(0, 512) };
}

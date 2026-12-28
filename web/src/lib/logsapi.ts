// The central log calls. Hand-written until the generated client carries them.
import { ApiError, appHeaders } from "@/lib/api";

export async function logsFetch<T>(path: string, init: { method?: string; body?: unknown } = {}): Promise<T> {
  const method = init.method ?? "GET";
  const h = new Headers({ Accept: "application/json" });
  if (init.body !== undefined) h.set("Content-Type", "application/json");
  appHeaders(method, h);
  const r = await fetch("/api/v1" + path, {
    method,
    headers: h,
    body: init.body === undefined ? undefined : JSON.stringify(init.body),
    credentials: "same-origin",
  });
  if (!r.ok) {
    const p = (await r.json().catch(() => ({}))) as { detail?: string; title?: string; code?: string };
    if (r.status === 401 && !location.pathname.startsWith("/login")) window.dispatchEvent(new CustomEvent("easymanager:unauthorized"));
    throw new ApiError(r.status, p.detail || p.title || `HTTP ${r.status}`, p.code ?? "");
  }
  if (r.status === 204) return undefined as T;
  return (await r.json()) as T;
}

/** listOf takes a list from a bare array or from an object holding it under one of the keys. */
export function listOf<T>(d: unknown, ...keys: string[]): T[] {
  if (Array.isArray(d)) return d as T[];
  const o = d as Record<string, unknown> | null;
  for (const k of keys) if (o && Array.isArray(o[k])) return o[k] as T[];
  return [];
}

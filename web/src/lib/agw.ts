// The Wi-Fi gateway (EasyAGW) pages: calls to the gateway nodes' management API through EasyManager
// (/api/v1/agw/{node}/...), EasyManager's own gateway operations (/api/v1/agw/...), the live views (websocket topics
// status:agw*, first read /api/v1/agw-live/<what>), and the pure helpers the pages share (tested in agw.test.ts).
import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { ApiError, appHeaders } from "./api.ts";
import { socket } from "./ws.ts";
import { useSocketUp } from "./useSocketUp.ts";

export type AgwNode = "a" | "b";

async function problemOf(r: Response): Promise<ApiError> {
  let detail = r.statusText || `HTTP ${r.status}`;
  let code = "";
  try {
    const p = (await r.json()) as { detail?: string; code?: string };
    detail = p.detail || detail;
    code = p.code ?? "";
  } catch {
    /* not JSON */
  }
  return new ApiError(r.status, detail, code);
}

async function call<T>(url: string, init?: { method?: string; body?: unknown; form?: FormData; text?: boolean }): Promise<T> {
  const method = init?.method ?? "GET";
  const headers = new Headers({ Accept: init?.text ? "text/plain" : "application/json" });
  appHeaders(method, headers);
  let body: BodyInit | undefined;
  if (init?.form) body = init.form;
  else if (init?.body !== undefined) {
    headers.set("Content-Type", "application/json");
    body = JSON.stringify(init.body);
  }
  const r = await fetch(url, { method, headers, body, credentials: "same-origin" });
  if (!r.ok) throw await problemOf(r);
  if (init?.text) return (await r.text()) as T;
  if (r.status === 204) return undefined as T;
  return (await r.json()) as T;
}

/** agwFetch calls a gateway node's management API through EasyManager (path with or without /api/v1). */
export function agwFetch<T>(node: AgwNode, path: string, init?: { method?: string; body?: unknown; form?: FormData; text?: boolean }): Promise<T> {
  return call<T>(`/api/v1/agw/${node}/${path.replace(/^\//, "").replace(/^api\/v1\//, "")}`, init);
}

/** agwApi calls EasyManager's own gateway operations (/api/v1/agw/..., /api/v1/cluster/pairs/agw/...). */
export function agwApi<T>(path: string, init?: { method?: string; body?: unknown }): Promise<T> {
  return call<T>(`/api/v1/${path.replace(/^\//, "")}`, init);
}

/** agwDownload runs a POST on a node that answers a file (the backup) and hands it to the browser. */
export async function agwDownload(node: AgwNode, path: string, body: unknown): Promise<{ name: string; sha256: string; bytes: number }> {
  const headers = new Headers({ "Content-Type": "application/json" });
  appHeaders("POST", headers);
  const r = await fetch(`/api/v1/agw/${node}/${path.replace(/^\//, "").replace(/^api\/v1\//, "")}`, { method: "POST", headers, body: JSON.stringify(body), credentials: "same-origin" });
  if (!r.ok) throw await problemOf(r);
  const blob = await r.blob();
  const name = /filename="([^"]+)"/.exec(r.headers.get("Content-Disposition") ?? "")?.[1] ?? "easyagw-backup.age";
  const a = document.createElement("a");
  a.href = URL.createObjectURL(blob);
  a.download = name;
  a.click();
  URL.revokeObjectURL(a.href);
  return { name, sha256: r.headers.get("X-Backup-SHA256") ?? "", bytes: blob.size };
}

// ---- live views

export type AgwLiveWhat = "status" | "sessions" | "aps" | "tunnels" | "auth" | "dataplane";
export const AGW_TOPIC: Record<AgwLiveWhat, string> = {
  status: "status:agw",
  sessions: "status:agw-sessions",
  aps: "status:agw-aps",
  tunnels: "status:agw-tunnels",
  auth: "status:agw-auth",
  dataplane: "status:agw-dataplane",
};

function useTabVisible(): boolean {
  const [v, setV] = useState(typeof document === "undefined" || document.visibilityState !== "hidden");
  useEffect(() => {
    const f = () => setV(document.visibilityState !== "hidden");
    document.addEventListener("visibilitychange", f);
    return () => document.removeEventListener("visibilitychange", f);
  }, []);
  return v;
}

/** useAgwLive follows one live view: pushed at 2 s while the page is open, read every 3 s while the socket is down. */
export function useAgwLive<T = unknown>(what: AgwLiveWhat) {
  const qc = useQueryClient();
  const up = useSocketUp();
  const visible = useTabVisible();
  const key = ["agw-live", what];
  const [pushed, setPushed] = useState<string | null>(null);
  const q = useQuery({ queryKey: key, queryFn: () => call<T>(`/api/v1/agw-live/${what}`), refetchInterval: up ? false : 3000, refetchIntervalInBackground: false, retry: false });
  useEffect(() => {
    if (!visible) return;
    const off = socket.subscribe(AGW_TOPIC[what], (e) => {
      if (e.type === "update") {
        setPushed(null);
        qc.setQueryData(key, e.data as T);
      } else if (e.type === "error") {
        setPushed(String((e.data as { message?: string } | undefined)?.message ?? e.data ?? "The Wi-Fi gateway cannot be read"));
      }
    });
    void qc.invalidateQueries({ queryKey: key });
    return off;
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [what, visible]);
  const error = pushed ?? (q.error ? (q.error as Error).message : null);
  return { data: q.data as T | undefined, error, isLoading: q.isLoading, live: up };
}

export * from "./agwdata.ts";

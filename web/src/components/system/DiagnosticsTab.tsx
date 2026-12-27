// Diagnostics of one node as the panel needs them: calls go to prefix + the node API path (/diag/ping), with the session
// cookie and CSRF token. EasyManager's own node is prefix /api/v1; any other node goes through a forwarder prefix.
import { ApiError, appHeaders } from "@/lib/api";
import { DiagnosticsPanel, type DiagClient } from "@/components/system/DiagnosticsPanel";
import { useCan } from "@/lib/auth";
import { useMemo } from "react";

/** prefixClient sends the panel's calls to a node through prefix. */
export function prefixClient(prefix: string, scope: string): DiagClient {
  return {
    scope,
    href: (path) => prefix + path,
    call: async (method, path, body) => {
      const headers = new Headers({ Accept: "application/json" });
      if (body !== undefined) headers.set("Content-Type", "application/json");
      appHeaders(method, headers);
      const r = await fetch(prefix + path, {
        method,
        headers,
        credentials: "same-origin",
        body: body === undefined ? undefined : JSON.stringify(body),
      });
      const text = await r.text();
      let data: unknown;
      try {
        data = text ? (JSON.parse(text) as unknown) : undefined;
      } catch {
        data = undefined;
      }
      if (!r.ok) {
        const e = (data ?? {}) as { detail?: string; title?: string; code?: string; errors?: { message?: string; location?: string }[] };
        let msg = e.detail || e.title || r.statusText || `HTTP ${r.status}`;
        if (e.errors?.length) msg += ": " + e.errors.map((x) => [x.location, x.message].filter(Boolean).join(" ")).join("; ");
        throw new ApiError(r.status, msg, e.code ?? "");
      }
      return data;
    },
  };
}

/** NodeDiagnostics is the panel for one node. */
export function NodeDiagnostics({ prefix, scope }: { prefix: string; scope: string }) {
  const can = useCan();
  const client = useMemo(() => prefixClient(prefix, scope), [prefix, scope]);
  return <DiagnosticsPanel client={client} canRun={can("diag.run")} />;
}

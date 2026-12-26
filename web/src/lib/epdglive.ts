// The ePDG's live views: one TanStack query per topic, fed by the websocket (status:epdg-clients, -sessions, -stats,
// -health: pushed at 2 s while subscribed, on change) and refetched every 3 s while the socket is down. The first read
// is the REST view /api/v1/epdg-live/<what>, which carries the same JSON. A hidden tab unsubscribes.
import { useEffect, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { ApiError } from "./api.ts";
import { socket } from "./ws.ts";
import { useSocketUp } from "./useSocketUp.ts";
import { normalizeLive } from "./epdgnorm.ts";
import { HISTORY_LEN, flattenStats, pushSample, sampleTime, type ClientsLive, type CounterSample, type HealthLive, type SessionsLive, type StatsLive } from "./epdgdata.ts";

export type LiveWhat = "clients" | "sessions" | "stats" | "health";
export const LIVE_TOPIC: Record<LiveWhat, string> = {
  clients: "status:epdg-clients",
  sessions: "status:epdg-sessions",
  stats: "status:epdg-stats",
  health: "status:epdg-health",
};
export interface LiveTypes {
  clients: ClientsLive;
  sessions: SessionsLive;
  stats: StatsLive;
  health: HealthLive;
}

async function fetchLive<K extends LiveWhat>(what: K): Promise<LiveTypes[K]> {
  const r = await fetch(`/api/v1/epdg-live/${what}`, { headers: { Accept: "application/json" }, credentials: "same-origin" });
  if (!r.ok) {
    let detail = r.statusText || `HTTP ${r.status}`;
    try {
      detail = ((await r.json()) as { detail?: string }).detail || detail;
    } catch {
      /* not JSON */
    }
    throw new ApiError(r.status, detail);
  }
  return normalizeLive(what, await r.json());
}

function useTabVisible(): boolean {
  const [v, setV] = useState(typeof document === "undefined" || document.visibilityState !== "hidden");
  useEffect(() => {
    const f = () => setV(document.visibilityState !== "hidden");
    document.addEventListener("visibilitychange", f);
    return () => document.removeEventListener("visibilitychange", f);
  }, []);
  return v;
}

/** useEpdgLive follows one live view. error is the pushed error or the failed read; data stays the last good answer. */
export function useEpdgLive<K extends LiveWhat>(what: K) {
  const qc = useQueryClient();
  const up = useSocketUp();
  const visible = useTabVisible();
  const key = ["epdg-live", what];
  const [pushed, setPushed] = useState<string | null>(null);
  const q = useQuery({ queryKey: key, queryFn: () => fetchLive(what), refetchInterval: up ? false : 3000, refetchIntervalInBackground: false, retry: false });
  useEffect(() => {
    if (!visible) return;
    const off = socket.subscribe(LIVE_TOPIC[what], (e) => {
      if (e.type === "update") {
        setPushed(null);
        qc.setQueryData(key, normalizeLive(what, e.data));
      } else if (e.type === "error") {
        setPushed(String((e.data as { message?: string } | undefined)?.message ?? e.data ?? "The ePDG cannot be read"));
      }
    });
    if (visible) void qc.invalidateQueries({ queryKey: key });
    return off;
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [what, visible]);
  const error = pushed ?? (q.error ? (q.error as Error).message : null);
  return { data: q.data as LiveTypes[K] | undefined, error, isLoading: q.isLoading, live: up };
}

/** useStatsHistory keeps the counter samples of the stats view while the page is open, for the rates and sparklines. */
export function useStatsHistory() {
  const live = useEpdgLive("stats");
  const [hist, setHist] = useState<CounterSample[]>([]);
  const lastAt = useRef("");
  const d = live.data;
  useEffect(() => {
    if (!d || d.sampled_at === lastAt.current) return;
    lastAt.current = d.sampled_at;
    setHist((h) => pushSample(h, { t: sampleTime(d, Date.now()), v: flattenStats(d) }, HISTORY_LEN));
  }, [d]);
  return { ...live, hist };
}

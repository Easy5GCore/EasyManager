// The ePDG's bucket state, live: the topic status:epdg-buckets pushes it (2 s while subscribed, on change) and the page
// refetches /api/v1/epdg-live/buckets every 3 s while the socket is down. A hidden tab unsubscribes. The same view backs
// the diagram's node cards (through the cluster model's pair.epdg) and this page.
import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { ApiError } from "./api.ts";
import { socket } from "./ws.ts";
import { useSocketUp } from "./useSocketUp.ts";
import { normBucketsLive, type BucketsLive } from "./epdgbuckets.ts";

export const BUCKETS_TOPIC = "status:epdg-buckets";
const key = ["epdg-live", "buckets"];

async function fetchBuckets(): Promise<BucketsLive> {
  const r = await fetch("/api/v1/epdg-live/buckets", { headers: { Accept: "application/json" }, credentials: "same-origin" });
  if (!r.ok) {
    let detail = r.statusText || `HTTP ${r.status}`;
    try {
      detail = ((await r.json()) as { detail?: string }).detail || detail;
    } catch {
      /* not JSON */
    }
    throw new ApiError(r.status, detail);
  }
  return normBucketsLive(await r.json());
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

/** useEpdgBuckets follows the bucket state. error is the pushed error or the failed read; data stays the last good answer. */
export function useEpdgBuckets() {
  const qc = useQueryClient();
  const up = useSocketUp();
  const visible = useTabVisible();
  const [pushed, setPushed] = useState<string | null>(null);
  const q = useQuery({ queryKey: key, queryFn: fetchBuckets, refetchInterval: up ? false : 3000, refetchIntervalInBackground: false, retry: false });
  useEffect(() => {
    if (!visible) return;
    const off = socket.subscribe(BUCKETS_TOPIC, (e) => {
      if (e.type === "update") {
        setPushed(null);
        qc.setQueryData(key, normBucketsLive(e.data));
      } else if (e.type === "error") {
        setPushed(String((e.data as { message?: string } | undefined)?.message ?? e.data ?? "The ePDG buckets cannot be read"));
      }
    });
    void qc.invalidateQueries({ queryKey: key });
    return off;
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [visible]);
  const error = pushed ?? (q.error ? (q.error as Error).message : null);
  return { data: q.data, error, isLoading: q.isLoading, live: up };
}

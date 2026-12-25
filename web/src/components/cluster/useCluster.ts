// The adopted cluster (GET /cluster), refreshed when the poller publishes a
// new live view on the "cluster" topic and every 10 s besides (every 2 s
// while a switchover is followed), and its alerts (GET /cluster/alerts).
import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { api, unwrap } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { FOLLOW_MS, pollInterval } from "@/lib/clusterwiring";
import { CLUSTER_READ } from "@/lib/permissions";
import { socket } from "@/lib/ws";

export const clusterKey = ["cluster"];
export const alertsKey = ["cluster", "alerts"];

/** The time (epoch ms) until which the cluster is read fast: set when a switchover was accepted. */
let followUntil = 0;

/** followSwitchover makes every cluster query refresh every 2 s for a while (EasyManager's backend reads the core as fast). */
export function followSwitchover() {
  followUntil = Date.now() + FOLLOW_MS;
}

export function useCluster() {
  const can = useCan();
  const qc = useQueryClient();
  const enabled = can(CLUSTER_READ);
  useEffect(() => {
    if (!enabled) return;
    return socket.subscribe("cluster", () => void qc.invalidateQueries({ queryKey: clusterKey }));
  }, [enabled, qc]);
  return useQuery({
    queryKey: clusterKey,
    queryFn: () => unwrap(api.GET("/cluster")),
    enabled,
    refetchInterval: () => pollInterval(followUntil, Date.now()),
  });
}

/** useAlerts is the cluster's active alerts, refreshed with the poller. */
export function useAlerts() {
  const can = useCan();
  return useQuery({
    queryKey: alertsKey,
    queryFn: () => unwrap(api.GET("/cluster/alerts")),
    enabled: can(CLUSTER_READ),
    refetchInterval: () => pollInterval(followUntil, Date.now()),
  });
}

/** useNow ticks once a second, for the ages the cluster views show. */
export function useNow(): number {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const t = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(t);
  }, []);
  return now;
}

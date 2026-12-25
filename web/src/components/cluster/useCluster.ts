// The adopted cluster (GET /cluster), refreshed when the poller publishes a
// new live view on the "cluster" topic and every 10 s besides.
import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { api, unwrap } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { CLUSTER_READ } from "@/lib/permissions";
import { socket } from "@/lib/ws";

export const clusterKey = ["cluster"];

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
    refetchInterval: 10_000,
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

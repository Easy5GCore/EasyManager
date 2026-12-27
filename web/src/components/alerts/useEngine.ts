// The alert engine's data: refreshed on the websocket topic status:alerts and every 5 s besides.
import { useEffect } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { api, unwrap } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { CLUSTER_READ } from "@/lib/permissions";
import { socket } from "@/lib/ws";
import type { EngineAlert } from "@/lib/alertengine";

export const engineKey = ["alerts", "engine"];

/** useEngineAlerts is the engine's active alerts (GET /alerts/active), live. */
export function useEngineAlerts() {
  const can = useCan();
  const qc = useQueryClient();
  const enabled = can(CLUSTER_READ);
  useEffect(() => {
    if (!enabled) return;
    return socket.subscribe("status:alerts", () => void qc.invalidateQueries({ queryKey: engineKey }));
  }, [enabled, qc]);
  return useQuery({
    queryKey: [...engineKey, "active"],
    queryFn: async () => (await unwrap(api.GET("/alerts/active"))) as EngineAlert[],
    enabled,
    refetchInterval: 5000,
  });
}

export function useAlertHistory(offset: number, state: string, failed: boolean) {
  const can = useCan();
  return useQuery({
    queryKey: [...engineKey, "history", offset, state, failed],
    queryFn: () =>
      unwrap(api.GET("/alerts/history", { params: { query: { offset, limit: 25, state: state as "firing", failed } } })),
    enabled: can(CLUSTER_READ),
    refetchInterval: 5000,
  });
}

export function useAlertChannels() {
  const can = useCan();
  return useQuery({ queryKey: [...engineKey, "channels"], queryFn: () => unwrap(api.GET("/alerts/channels")), enabled: can(CLUSTER_READ) });
}

export function useAlertRules() {
  const can = useCan();
  return useQuery({ queryKey: [...engineKey, "rules"], queryFn: () => unwrap(api.GET("/alerts/rules")), enabled: can(CLUSTER_READ) });
}

export function useAlertSilences() {
  const can = useCan();
  return useQuery({ queryKey: [...engineKey, "silences"], queryFn: () => unwrap(api.GET("/alerts/silences")), enabled: can(CLUSTER_READ), refetchInterval: 15000 });
}

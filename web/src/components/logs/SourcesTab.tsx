import { useEffect } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { Wrench } from "lucide-react";
import { errorMessage } from "@/lib/api";
import { socket } from "@/lib/ws";
import { useCan } from "@/lib/auth";
import { SYSTEM_WRITE } from "@/lib/permissions";
import { fmtRelative } from "@/lib/utils";
import { listOf, logsFetch } from "@/lib/logsapi";
import { chipTone, methodLabel, productLabel, sourceOk, sourceStateLabel, sourceTone, type LogSource } from "@/lib/logs";
import { useNow } from "@/components/cluster/useCluster";
import { Badge, Button, Card, CardHeader, Empty, ErrorBox, Spinner, Table, Td, Th } from "@/components/ui";

const KEY = ["logs", "sources"] as const;

/** The Sources tab: every node that ships here, with live receiving status and a repair. */
export function SourcesTab() {
  const qc = useQueryClient();
  const can = useCan();
  useNow();
  const q = useQuery({
    queryKey: KEY,
    queryFn: async () => listOf<LogSource>(await logsFetch("/logs/central/sources"), "sources"),
    refetchInterval: 5000,
  });
  useEffect(() => socket.subscribe("logs.sources", (ev) => {
    const d = ev.data;
    const list = listOf<LogSource>(d, "sources");
    if (list.length) qc.setQueryData(KEY, list);
    else void qc.invalidateQueries({ queryKey: KEY });
  }), [qc]);
  const repair = useMutation({
    mutationFn: (s: LogSource) => logsFetch(`/logs/central/sources/${encodeURIComponent(s.id ?? `${s.product}${s.node ? "-" + s.node : ""}`)}/repair`, { method: "POST" }),
    onSuccess: () => {
      toast.success("Repaired");
      void qc.invalidateQueries({ queryKey: KEY });
    },
    onError: (e) => toast.error(errorMessage(e)),
  });
  const rows = q.data ?? [];
  const ok = rows.filter(sourceOk).length;
  return (
    <Card>
      <CardHeader
        title="Sources"
        description="EasyManager reads the packet core, EasyIMS and EasyDNS nodes over their APIs, and the ePDG nodes send to it by syslog on TCP 5514. A node shows Receiving while its lines arrive."
        actions={rows.length > 0 && <Badge tone={ok === rows.length ? "ok" : "err"}>Receiving: {ok} of {rows.length}</Badge>}
      />
      {q.error ? (
        <ErrorBox error={q.error} className="m-3" />
      ) : q.data === undefined ? (
        <div className="p-6"><Spinner /></div>
      ) : rows.length === 0 ? (
        <Empty title="No Sources Yet">Adopt and own a cluster and its nodes appear here.</Empty>
      ) : (
        <Table>
          <thead>
            <tr>
              <Th>Source</Th>
              <Th>Status</Th>
              <Th>Last Message</Th>
              <Th className="text-right">Rate</Th>
              <Th className="text-right">Dropped</Th>
              <Th>Last Error</Th>
              <Th />
            </tr>
          </thead>
          <tbody>
            {rows.map((s) => {
              const good = sourceOk(s);
              return (
                <tr key={s.id ?? `${s.product}-${s.node ?? ""}`}>
                  <Td>
                    <div className="font-medium">
                      {productLabel(s.product)}
                      {s.node ? `, Node ${s.node.toUpperCase()}` : ""}
                    </div>
                    <div className="flex flex-wrap items-center gap-1.5 text-xs text-fg-muted">
                      {s.role && s.role !== "single" && <Badge tone={chipTone(s.role)}>{s.role[0].toUpperCase() + s.role.slice(1)}</Badge>}
                      {[s.hostname, s.address].filter(Boolean).join(", ")}
                    </div>
                  </Td>
                  <Td>
                    <Badge tone={sourceTone(s)}>{sourceStateLabel(s)}</Badge>
                    {s.method && <div className="mt-0.5 text-xs text-fg-muted">Via: {methodLabel(s.method)}</div>}
                  </Td>
                  <Td className={good || s.state === "pending" ? "" : "text-err"}>{s.last_message_at ? fmtRelative(s.last_message_at) : "Never"}</Td>
                  <Td className="text-right">{s.rate_per_minute ?? 0} / min</Td>
                  <Td className="text-right">{(s.dropped ?? 0) + (s.rejected ?? 0)}</Td>
                  <Td className="max-w-80 text-xs">
                    {s.last_error ? <div className="truncate text-err" title={s.last_error}>{s.last_error}</div> : <span className="text-fg-muted">—</span>}
                    {s.note && <div className="truncate text-fg-muted" title={s.note}>{s.note}</div>}
                  </Td>
                  <Td className="text-right">
                    {s.product !== "easymanager" && (
                      <Button size="sm" disabled={!can(SYSTEM_WRITE)} loading={repair.isPending && repair.variables === s} onClick={() => repair.mutate(s)}>
                        <Wrench className="size-3.5" /> Repair
                      </Button>
                    )}
                  </Td>
                </tr>
              );
            })}
          </tbody>
        </Table>
      )}
    </Card>
  );
}

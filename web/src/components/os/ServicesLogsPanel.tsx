// OS settings (EasyManager's own host): its services with start, stop, restart, enable and disable, and the journal.
import { useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { RefreshCw } from "lucide-react";
import { Badge, Button, Card, CardHeader, Confirm, ErrorBox, Field, Input, Select, Spinner, Switch, Table, Td, Th } from "@/components/ui";
import { SystemTabStack } from "@/components/system/SystemTabStack";
import { Follow } from "@/components/os/common";
import { useChange } from "@/components/os/OsJob";
import { normalizeRef } from "@/lib/osjobs";
import { osFetch, type OsClient } from "@/lib/osclient";

interface Svc {
  name: string;
  description: string;
  active: string;
  sub: string;
  enabled: string;
  since: string;
  actions: string[];
}
interface Line {
  time: string;
  unit: string;
  priority: number;
  message: string;
}

const PRIORITIES: [string, string][] = [
  ["", "Everything"],
  ["6", "Info and Worse"],
  ["4", "Warnings and Worse"],
  ["3", "Errors and Worse"],
];

/** serviceTone: green when running, red when failed. */
function serviceTone(active: string): "ok" | "err" | "neutral" {
  return active === "active" ? "ok" : active === "failed" ? "err" : "neutral";
}

function ServicesCard({ client, write }: { client: OsClient; write: boolean }) {
  const q = useQuery({ queryKey: ["os-services", client.id], queryFn: () => osFetch<Svc[]>("/api/v1", "/services"), refetchInterval: 5000, retry: false });
  const change = useChange(client, [["os-services"]]);
  const [ask, setAsk] = useState<{ name: string; action: string } | null>(null);
  const run = useMutation({
    mutationFn: (a: { name: string; action: string }) => osFetch("/api/v1", `/services/${encodeURIComponent(a.name)}/${a.action}`, { method: "POST" }),
    onSuccess: (r) => {
      setAsk(null);
      change.start(normalizeRef(r, "svc.action"));
    },
  });
  return (
    <>
      <Card>
        <CardHeader title="Services" description="The units EasyManager runs and relies on. Stopping the web service or the database makes this interface unavailable." />
        {q.data === undefined ? (
          q.error ? <ErrorBox error={q.error} /> : <Spinner />
        ) : (
          <Table>
            <thead>
              <tr>
                <Th>Service</Th>
                <Th>State</Th>
                <Th>Enabled</Th>
                <Th>Since</Th>
                <Th />
              </tr>
            </thead>
            <tbody>
              {q.data.map((s) => (
                <tr key={s.name}>
                  <Td>
                    <div className="mono">{s.name}</div>
                    <div className="text-xs text-fg-muted">{s.description}</div>
                  </Td>
                  <Td>
                    <Badge tone={serviceTone(s.active)}>{s.sub || s.active}</Badge>
                  </Td>
                  <Td>{s.enabled}</Td>
                  <Td className="mono text-[12px]">{s.since || "-"}</Td>
                  <Td>
                    {write && (
                      <div className="flex flex-wrap justify-end gap-1">
                        {s.actions.map((a) => (
                          <Button key={a} size="sm" onClick={() => setAsk({ name: s.name, action: a })}>
                            {a[0].toUpperCase() + a.slice(1)}
                          </Button>
                        ))}
                      </div>
                    )}
                  </Td>
                </tr>
              ))}
            </tbody>
          </Table>
        )}
      </Card>
      <Follow client={client} change={change} what="service action" />
      <Confirm
        open={!!ask}
        onOpenChange={(o) => !o && setAsk(null)}
        title={ask ? `${ask.action[0].toUpperCase()}${ask.action.slice(1)} ${ask.name}?` : ""}
        confirmLabel={ask ? ask.action[0].toUpperCase() + ask.action.slice(1) : "Run"}
        danger={ask?.action === "stop" || ask?.action === "disable"}
        loading={run.isPending}
        onConfirm={() => ask && run.mutate(ask)}
      >
        The action runs as a job you can follow here.
        <ErrorBox error={run.error} className="mt-3" />
      </Confirm>
    </>
  );
}

function LogsCard({ client }: { client: OsClient }) {
  const svcs = useQuery({ queryKey: ["os-services", client.id], queryFn: () => osFetch<Svc[]>("/api/v1", "/services"), retry: false });
  const [unit, setUnit] = useState("");
  const [lines, setLines] = useState("200");
  const [prio, setPrio] = useState("");
  const [since, setSince] = useState("");
  const [live, setLive] = useState(false);
  const logs = useQuery({
    queryKey: ["os-logs", client.id, unit, lines, prio, since],
    queryFn: () => {
      const qs = new URLSearchParams({ lines });
      if (unit) qs.set("unit", unit);
      if (prio) qs.set("priority", prio);
      if (since) qs.set("since", since);
      return osFetch<Line[]>("/api/v1", `/logs?${qs.toString()}`);
    },
    refetchInterval: live ? 3000 : false,
    retry: false,
  });
  return (
    <Card>
      <CardHeader
        title="Logs"
        description="The journal of this host, newest last."
        actions={
          <Button size="sm" onClick={() => void logs.refetch()} loading={logs.isFetching}>
            <RefreshCw className="size-3.5" /> Refresh
          </Button>
        }
      />
      <div className="space-y-3 px-4 pb-4">
        <div className="grid gap-3 md:grid-cols-4">
          <Field label="Service">
            <Select value={unit} onChange={(e) => setUnit(e.target.value)}>
              <option value="">All Services</option>
              {(svcs.data ?? []).map((s) => (
                <option key={s.name} value={s.name}>
                  {s.name}
                </option>
              ))}
            </Select>
          </Field>
          <Field label="Lines">
            <Input className="mono" value={lines} onChange={(e) => setLines(e.target.value.replace(/\D/g, "") || "200")} />
          </Field>
          <Field label="Priority">
            <Select value={prio} onChange={(e) => setPrio(e.target.value)}>
              {PRIORITIES.map(([v, l]) => (
                <option key={v} value={v}>
                  {l}
                </option>
              ))}
            </Select>
          </Field>
          <Field label="Since" hint="15m, 2h, 1d, or a timestamp">
            <Input className="mono" value={since} onChange={(e) => setSince(e.target.value)} />
          </Field>
        </div>
        <div className="flex items-center gap-2 text-[13px]">
          <Switch checked={live} onCheckedChange={setLive} label="Follow" /> Follow (Refresh Every 3 Seconds)
        </div>
        <ErrorBox error={logs.error} />
        <pre className="mono max-h-[32rem] overflow-auto rounded-md border border-line bg-surface-2 p-3 text-[12px] whitespace-pre-wrap">
          {(logs.data ?? []).map((l) => `${l.time} ${l.unit}: ${l.message}`).join("\n") || (logs.isFetching ? "Loading..." : "No log lines.")}
        </pre>
      </div>
    </Card>
  );
}

/** ServicesLogsPanel is Services and Logs of EasyManager's own host (the log destinations come from LogDestinationsPanel). */
export function ServicesLogsPanel({ client, write }: { client: OsClient; write: boolean }) {
  return (
    <SystemTabStack>
      <ServicesCard client={client} write={write} />
      <LogsCard client={client} />
    </SystemTabStack>
  );
}

// OS settings: where the host's logs are shipped (syslog over UDP or TCP).
import { useEffect, useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { Plus, Save, Trash2 } from "lucide-react";
import { Button, Card, CardHeader, ErrorBox, Input, Select } from "@/components/ui";
import { SystemTabStack } from "@/components/system/SystemTabStack";
import { Follow, Loading, Problems, useView, type PanelProps } from "@/components/os/common";
import { useChange } from "@/components/os/OsJob";
import { isHostName } from "@/lib/osvalidate";
import type { LogDestination } from "@/lib/osclient";

export function destinationProblems(rows: { name: string; host: string; port: string; proto: string }[]): string[] {
  const out: string[] = [];
  const names = rows.map((r) => r.name.trim());
  rows.forEach((r) => {
    if (!/^[A-Za-z0-9][A-Za-z0-9_-]{0,30}$/.test(r.name.trim())) out.push(`"${r.name}" is not a destination name (letters, digits, - and _).`);
    if (!isHostName(r.host)) out.push(`"${r.host}" is not a host name or address.`);
    const p = Number(r.port);
    if (!Number.isInteger(p) || p < 1 || p > 65535) out.push(`${r.name || "A destination"}: the port is 1 to 65535.`);
  });
  names.filter((n, i) => n && names.indexOf(n) !== i).forEach((n) => out.push(`${n} is listed twice.`));
  return out;
}

export function LogDestinationsPanel({ client, write }: PanelProps) {
  const q = useView(client, "os-logship", () => client.destinations(), 30000);
  const change = useChange(client, [["os-logship"]]);
  const [rows, setRows] = useState<{ name: string; host: string; port: string; proto: string }[]>([]);
  const [loaded, setLoaded] = useState("");
  useEffect(() => {
    if (q.data && loaded !== client.id) {
      setRows(q.data.map((d) => ({ name: d.name, host: d.host, port: String(d.port), proto: d.proto })));
      setLoaded(client.id);
    }
  }, [q.data, loaded, client.id]);
  const problems = destinationProblems(rows);
  const save = useMutation({
    mutationFn: () => client.putDestinations(rows.map((r): LogDestination => ({ name: r.name.trim(), host: r.host.trim(), port: Number(r.port), proto: r.proto }))),
    onSuccess: change.start,
  });
  const upd = (i: number, p: Partial<(typeof rows)[number]>) => setRows(rows.map((r, j) => (j === i ? { ...r, ...p } : r)));
  return (
    <SystemTabStack>
      <Loading q={q}>
        <Card>
          <CardHeader
            title="Log Destinations"
            description="Every log the host writes is also sent to these syslog servers. Empty ships nothing."
            actions={
              write ? (
                <Button size="sm" onClick={() => setRows([...rows, { name: "", host: "", port: "514", proto: "udp" }])}>
                  <Plus className="size-3.5" /> Add
                </Button>
              ) : undefined
            }
          />
          <div className="space-y-2 px-4 pb-4">
            {rows.length === 0 && <p className="text-[13px] text-fg-muted">No destinations.</p>}
            {rows.map((r, i) => (
              <div key={i} className="grid gap-2 md:grid-cols-[10rem_1fr_7rem_6rem_auto]">
                <Input value={r.name} aria-label="Name" placeholder="central" disabled={!write} onChange={(e) => upd(i, { name: e.target.value })} />
                <Input className="mono" value={r.host} aria-label="Host" placeholder="logs.example.net" disabled={!write} onChange={(e) => upd(i, { host: e.target.value })} />
                <Input className="mono" value={r.port} aria-label="Port" disabled={!write} onChange={(e) => upd(i, { port: e.target.value })} />
                <Select value={r.proto} aria-label="Protocol" disabled={!write} onChange={(e) => upd(i, { proto: e.target.value })}>
                  <option value="udp">UDP</option>
                  <option value="tcp">TCP</option>
                </Select>
                {write && (
                  <Button size="sm" aria-label="Remove" onClick={() => setRows(rows.filter((_, j) => j !== i))}>
                    <Trash2 className="size-3.5" />
                  </Button>
                )}
              </div>
            ))}
            <Problems items={problems} />
            <ErrorBox error={save.error} />
            {write && (
              <div className="flex justify-end">
                <Button variant="primary" onClick={() => save.mutate()} loading={save.isPending} disabled={problems.length > 0}>
                  <Save className="size-3.5" /> Save
                </Button>
              </div>
            )}
          </div>
        </Card>
      </Loading>
      <Follow client={client} change={change} what="log shipping change" />
    </SystemTabStack>
  );
}

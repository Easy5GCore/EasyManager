// OS settings: the host firewall. Off, Appliance (the product's own ports open) or Scoped (the management ports only
// from the management networks). A change waits for a confirm for 120 seconds and reverts alone.
import { useEffect, useMemo, useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { Plus, Save, Trash2 } from "lucide-react";
import { Badge, Button, Callout, Card, CardHeader, ErrorBox, Field, Input, Segmented, Select, Table, Td, Textarea, Th } from "@/components/ui";
import { SystemTabStack } from "@/components/system/SystemTabStack";
import { Follow, Loading, Problems, useView, type PanelProps } from "@/components/os/common";
import { useChange } from "@/components/os/OsJob";
import { splitList } from "@/lib/network";
import { RULE_PROTOS, validateFirewall, type FirewallForm, type FirewallMode } from "@/lib/osvalidate";

interface RuleRow {
  name: string;
  proto: string;
  ports: string;
  from: string;
}

const MODE_TEXT: Record<FirewallMode, string> = {
  off: "No rules: every port of the host answers.",
  appliance: "Only the product's own ports are open (below), from anywhere.",
  scoped: "As Appliance, but the management ports answer only the management networks you list.",
};

export function FirewallPanel({ client, write }: PanelProps) {
  const q = useView(client, "os-firewall", () => client.firewall(), 10000);
  const change = useChange(client, [["os-firewall"]]);
  const [mode, setMode] = useState<FirewallMode>("appliance");
  const [mgmt, setMgmt] = useState("");
  const [rules, setRules] = useState<RuleRow[]>([]);
  const [loaded, setLoaded] = useState("");
  useEffect(() => {
    if (q.data && loaded !== client.id) {
      const f = q.data.firewall;
      setMode(f.mode);
      setMgmt(f.management_from.join("\n"));
      setRules(f.open.map((r) => ({ name: r.name ?? "", proto: r.proto, ports: (r.ports ?? []).join(" "), from: (r.from ?? []).join(" ") })));
      setLoaded(client.id);
    }
  }, [q.data, loaded, client.id]);
  const form: FirewallForm = useMemo(
    () => ({ mode, management_from: splitList(mgmt), open: rules.map((r) => ({ name: r.name.trim() || undefined, proto: r.proto, ports: splitList(r.ports), from: splitList(r.from) })) }),
    [mode, mgmt, rules],
  );
  const problems = validateFirewall(form);
  const save = useMutation({ mutationFn: () => client.putFirewall(form), onSuccess: change.start });
  const upd = (i: number, p: Partial<RuleRow>) => setRules(rules.map((r, j) => (j === i ? { ...r, ...p } : r)));
  return (
    <SystemTabStack>
      <Callout tone="warn" title="Changes Revert on Their Own">
        A firewall change waits for you to keep it. Check that this page and your SSH session still answer, then press Keep within 120 seconds; without an answer the previous rules return by themselves, so a mistake cannot lock you out.
      </Callout>
      <Loading q={q}>
        <Card>
          <CardHeader title="Mode" description={MODE_TEXT[mode]} />
          <div className="space-y-4 px-4 pb-4">
            <Segmented<FirewallMode>
              value={mode}
              onChange={setMode}
              options={[
                { value: "off", label: "Off", disabled: !write },
                { value: "appliance", label: "Appliance", disabled: !write },
                { value: "scoped", label: "Scoped", disabled: !write },
              ]}
            />
            {mode === "scoped" && (
              <Field label="Management Networks" hint="One per line, like 192.0.2.0/24. The management API and SSH answer only these. Include the network you are connected from.">
                <Textarea className="mono text-[12.5px]" rows={3} value={mgmt} onChange={(e) => setMgmt(e.target.value)} disabled={!write} placeholder="192.0.2.0/24" aria-invalid={form.management_from.length === 0} />
              </Field>
            )}
          </div>
        </Card>
        <Card>
          <CardHeader title="The Product's Own Ports" description="Open in Appliance and Scoped mode. The ones marked Management follow the management networks in Scoped mode." />
          <Table>
            <thead>
              <tr>
                <Th>Rule</Th>
                <Th>Protocol</Th>
                <Th>Ports</Th>
                <Th>Scope</Th>
              </tr>
            </thead>
            <tbody>
              {(q.data?.base ?? []).map((b, i) => (
                <tr key={`${b.name}-${i}`}>
                  <Td>{b.name || b.iface || "-"}</Td>
                  <Td className="mono">{b.proto}</Td>
                  <Td className="mono">{(b.ports ?? []).join(", ") || "-"}</Td>
                  <Td>{b.management ? <Badge tone="warn">Management</Badge> : <Badge tone="neutral">Anywhere</Badge>}</Td>
                </tr>
              ))}
            </tbody>
          </Table>
        </Card>
        <Card>
          <CardHeader
            title="Extra Open Ports"
            description="Ports you open on top of the above. An empty From list means from anywhere."
            actions={
              write ? (
                <Button size="sm" onClick={() => setRules([...rules, { name: "", proto: "tcp", ports: "", from: "" }])}>
                  <Plus className="size-3.5" /> Add Rule
                </Button>
              ) : undefined
            }
          />
          <div className="space-y-2 px-4 pb-4">
            {rules.length === 0 && <p className="text-[13px] text-fg-muted">None.</p>}
            {rules.map((r, i) => (
              <div key={i} className="grid gap-2 md:grid-cols-[10rem_7rem_1fr_1fr_auto]">
                <Input value={r.name} aria-label="Name" placeholder="name" disabled={!write} onChange={(e) => upd(i, { name: e.target.value })} />
                <Select value={r.proto} aria-label="Protocol" disabled={!write} onChange={(e) => upd(i, { proto: e.target.value })}>
                  {RULE_PROTOS.map((p) => (
                    <option key={p} value={p}>
                      {p}
                    </option>
                  ))}
                </Select>
                <Input className="mono" value={r.ports} aria-label="Ports" placeholder="443 8080-8090" disabled={!write || !(r.proto === "tcp" || r.proto === "udp")} onChange={(e) => upd(i, { ports: e.target.value })} />
                <Input className="mono" value={r.from} aria-label="From" placeholder="from: 198.51.100.0/24" disabled={!write} onChange={(e) => upd(i, { from: e.target.value })} />
                {write && (
                  <Button size="sm" aria-label="Remove rule" onClick={() => setRules(rules.filter((_, j) => j !== i))}>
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
                  <Save className="size-3.5" /> Save and Apply
                </Button>
              </div>
            )}
          </div>
        </Card>
      </Loading>
      <Follow client={client} change={change} kind="firewall" what="firewall change" />
    </SystemTabStack>
  );
}

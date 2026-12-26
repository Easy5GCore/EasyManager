// OS settings: the management NIC (addresses, gateway, MTU, DHCP) and the resolvers. A change waits for a confirm for
// 120 seconds and reverts alone. When the address changes the confirm has to arrive on the NEW address, so the page
// says where to open it and keeps the pending change visible there.
import { useEffect, useMemo, useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { ExternalLink, Save } from "lucide-react";
import { Badge, Button, Callout, Card, CardHeader, ErrorBox, Field, Input, Switch, Textarea } from "@/components/ui";
import { SystemTabStack } from "@/components/system/SystemTabStack";
import { Follow, Loading, Row, useView, type PanelProps } from "@/components/os/common";
import { useChange } from "@/components/os/OsJob";
import { splitList } from "@/lib/network";
import { addressesAdded, validateManagement, type MgmtForm } from "@/lib/osvalidate";
import { newAddressUrl } from "@/lib/osjobs";

export function ManagementPanel({ client, write }: PanelProps) {
  const q = useView(client, "os-management", () => client.management(), 10000);
  const change = useChange(client, [["os-management"]]);
  const [f, setF] = useState<MgmtForm>({ dhcp: false, addresses: "", gateway: "", mtu: "", dns: "", search: "" });
  const [loaded, setLoaded] = useState("");
  useEffect(() => {
    if (q.data && loaded !== client.id) {
      const m = q.data.management;
      setF({ dhcp: m.dhcp, addresses: m.addresses.join("\n"), gateway: m.gateway, mtu: m.mtu ? String(m.mtu) : "", dns: q.data.resolvers.servers.join("\n"), search: q.data.resolvers.search.join(" ") });
      setLoaded(client.id);
    }
  }, [q.data, loaded, client.id]);
  const set = <K extends keyof MgmtForm>(k: K, v: MgmtForm[K]) => setF({ ...f, [k]: v });
  const errors = useMemo(() => validateManagement(f), [f]);
  const bad = Object.keys(errors).length > 0;
  const d = q.data;
  const added = useMemo(() => (d && !f.dhcp ? addressesAdded(d.management.addresses, splitList(f.addresses)) : []), [d, f.dhcp, f.addresses]);
  const dirty = !!d && JSON.stringify([f.dhcp, splitList(f.addresses), f.gateway.trim(), f.mtu.trim(), splitList(f.dns), splitList(f.search)]) !==
    JSON.stringify([d.management.dhcp, d.management.addresses, d.management.gateway, d.management.mtu ? String(d.management.mtu) : "", d.resolvers.servers, d.resolvers.search]);
  const resolversChanged = !!d && (JSON.stringify(splitList(f.dns)) !== JSON.stringify(d.resolvers.servers) || JSON.stringify(splitList(f.search)) !== JSON.stringify(d.resolvers.search));
  const save = useMutation({
    mutationFn: () => {
      const m = d!.management;
      return client.putManagement({
        management: { interface: m.interface, mac: m.mac, dhcp: f.dhcp, addresses: f.dhcp ? [] : splitList(f.addresses), gateway: f.dhcp ? "" : f.gateway.trim(), gateway_on_link: m.gateway_on_link, mtu: Number(f.mtu) || 0 },
        resolvers: resolversChanged ? { servers: splitList(f.dns), search: splitList(f.search), fallback: d!.resolvers.fallback } : null,
      });
    },
    onSuccess: change.start,
  });
  return (
    <SystemTabStack>
      <Callout tone="warn" title="Changes Revert on Their Own">
        A change to the management network waits for you to keep it. When the address changes, open this page on the new address and press Keep there within 120 seconds: the confirm has to arrive on the new address, which proves the new path works. Without it the old address returns by itself.
      </Callout>
      <Loading q={q}>
        <Card>
          <CardHeader title="Management Network" description="The NIC this host's web interface and API are served on. The NIC itself cannot be changed here." />
          <dl className="divide-y divide-line/70">
            <Row k="Interface">
              <span className="mono">{d?.management.interface || d?.management.mac || "-"}</span>
              {d?.management.dhcp && <Badge tone="info">DHCP</Badge>}
            </Row>
            <Row k="Listening On">
              <span className="mono">{d?.listen || "-"}</span>
            </Row>
          </dl>
          <div className="space-y-4 px-4 py-4">
            <div className="flex items-center gap-2 text-[13px]">
              <Switch checked={f.dhcp} onCheckedChange={(v) => set("dhcp", v)} disabled={!write} label="DHCP" /> Take the Address From DHCP
            </div>
            {!f.dhcp && (
              <div className="grid gap-4 md:grid-cols-2">
                <Field label="Addresses" error={errors.addresses} hint="With the prefix length, one per line, like 192.0.2.10/24.">
                  <Textarea className="mono text-[12.5px]" rows={2} value={f.addresses} onChange={(e) => set("addresses", e.target.value)} disabled={!write} aria-invalid={!!errors.addresses} />
                </Field>
                <div className="space-y-4">
                  <Field label="Gateway" error={errors.gateway} hint="The default route's next hop.">
                    <Input className="mono" value={f.gateway} onChange={(e) => set("gateway", e.target.value)} disabled={!write} aria-invalid={!!errors.gateway} placeholder="192.0.2.1" />
                  </Field>
                </div>
              </div>
            )}
            <div className="grid gap-4 md:grid-cols-3">
              <Field label="MTU" error={errors.mtu} hint="Empty keeps it.">
                <Input className="mono" value={f.mtu} onChange={(e) => set("mtu", e.target.value)} disabled={!write} aria-invalid={!!errors.mtu} placeholder="1500" />
              </Field>
              <Field label="DNS Servers" error={errors.dns} hint="One per line.">
                <Textarea className="mono text-[12.5px]" rows={2} value={f.dns} onChange={(e) => set("dns", e.target.value)} disabled={!write} aria-invalid={!!errors.dns} placeholder="192.0.2.53" />
              </Field>
              <Field label="Search Domains" hint={d && !d.resolvers_full ? "Not shown by this host: leave both resolver fields alone to keep them." : "Separated by spaces."}>
                <Input className="mono" value={f.search} onChange={(e) => set("search", e.target.value)} disabled={!write} placeholder="example.net" />
              </Field>
            </div>
            {added.length > 0 && !client.confirmFromHere && (
              <Callout tone="warn" title="The Address Changes">
                After Save, open{" "}
                {added.map((a) => (
                  <a key={a} className="mono inline-flex items-center gap-1 text-accent underline" href={newAddressUrl(a, window.location.port)}>
                    {newAddressUrl(a, window.location.port)} <ExternalLink className="size-3" aria-hidden />
                  </a>
                ))}{" "}
                and press Keep there. This page stops answering once the old address is gone.
              </Callout>
            )}
            <ErrorBox error={save.error} />
            {write && (
              <div className="flex justify-end">
                <Button variant="primary" onClick={() => save.mutate()} loading={save.isPending} disabled={!dirty || bad}>
                  <Save className="size-3.5" /> Save and Apply
                </Button>
              </div>
            )}
          </div>
        </Card>
      </Loading>
      <Follow client={client} change={change} kind="management" what="management network change" />
    </SystemTabStack>
  );
}

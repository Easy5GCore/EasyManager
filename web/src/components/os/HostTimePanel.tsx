// OS settings: host name, hosts file, time zone and time (NTP servers, set the clock, sync now).
import { useEffect, useMemo, useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { Clock, Plus, RefreshCw, Save, Trash2 } from "lucide-react";
import { Badge, Button, Card, CardHeader, ErrorBox, Field, Input, Switch, Textarea } from "@/components/ui";
import { SystemTabStack } from "@/components/system/SystemTabStack";
import { Follow, Loading, Problems, Row, useView, type PanelProps } from "@/components/os/common";
import { useChange } from "@/components/os/OsJob";
import { splitList } from "@/lib/network";
import { isHostName, validateHost, type HostEntryForm } from "@/lib/osvalidate";
import type { TimeServer } from "@/lib/osclient";

function zones(): string[] {
  try {
    return (Intl as unknown as { supportedValuesOf?: (k: string) => string[] }).supportedValuesOf?.("timeZone") ?? [];
  } catch {
    return [];
  }
}

function HostCard({ client, write }: PanelProps) {
  const q = useView(client, "os-host", () => client.host(), 15000);
  const change = useChange(client, [["os-host"]]);
  const [hostname, setHostname] = useState("");
  const [domain, setDomain] = useState("");
  const [tz, setTz] = useState("");
  const [hosts, setHosts] = useState<HostEntryForm[]>([]);
  const [loaded, setLoaded] = useState("");
  useEffect(() => {
    if (q.data && loaded !== client.id) {
      setHostname(q.data.hostname);
      setDomain(q.data.domain);
      setTz(q.data.timezone);
      setHosts(q.data.hosts.map((h) => ({ address: h.address, names: h.names.join(" ") })));
      setLoaded(client.id);
    }
  }, [q.data, loaded, client.id]);
  const problems = useMemo(() => validateHost({ hostname, domain, hosts }), [hostname, domain, hosts]);
  const save = useMutation({
    mutationFn: () => client.putHost({ hostname: hostname.trim(), domain: domain.trim(), timezone: tz.trim(), hosts: hosts.map((h) => ({ address: h.address.trim(), names: splitList(h.names) })) }),
    onSuccess: change.start,
  });
  const dirty = !!q.data && (hostname !== q.data.hostname || domain !== q.data.domain || tz !== q.data.timezone || JSON.stringify(hosts) !== JSON.stringify(q.data.hosts.map((h) => ({ address: h.address, names: h.names.join(" ") }))));
  return (
    <Loading q={q}>
      <Card>
        <CardHeader title="Host Name" description="The host's name, its domain and time zone, and the extra lines of /etc/hosts. The loopback lines stay as they are." />
        <div className="space-y-4 px-4 pb-4">
          <div className="grid gap-4 md:grid-cols-3">
            <Field label="Host Name" hint="One DNS label, like manager-1.">
              <Input className="mono" value={hostname} onChange={(e) => setHostname(e.target.value)} disabled={!write} />
            </Field>
            <Field label="Domain" hint={<>Full name: <span className="mono">{hostname ? (domain ? `${hostname}.${domain}` : hostname) : "-"}</span></>}>
              <Input className="mono" value={domain} onChange={(e) => setDomain(e.target.value)} disabled={!write} placeholder="example.net" />
            </Field>
            <Field label="Time Zone" hint="An IANA zone, like UTC or Europe/Berlin.">
              <Input className="mono" list={`zones-${client.id}`} value={tz} onChange={(e) => setTz(e.target.value)} disabled={!write} />
              <datalist id={`zones-${client.id}`}>
                {zones().map((z) => (
                  <option key={z} value={z} />
                ))}
              </datalist>
            </Field>
          </div>
          <div>
            <div className="mb-1 flex items-center justify-between text-xs font-medium text-fg-muted">
              Extra Hosts
              {write && (
                <Button size="sm" onClick={() => setHosts([...hosts, { address: "", names: "" }])}>
                  <Plus className="size-3.5" /> Add
                </Button>
              )}
            </div>
            {hosts.length === 0 && <p className="text-[13px] text-fg-muted">None.</p>}
            {hosts.map((h, i) => (
              <div key={i} className="mb-2 grid grid-cols-[12rem_1fr_auto] gap-2">
                <Input className="mono" value={h.address} placeholder="192.0.2.10" aria-label="Address" disabled={!write} onChange={(e) => setHosts(hosts.map((x, j) => (j === i ? { ...x, address: e.target.value } : x)))} />
                <Input className="mono" value={h.names} placeholder="name name.example.net" aria-label="Names" disabled={!write} onChange={(e) => setHosts(hosts.map((x, j) => (j === i ? { ...x, names: e.target.value } : x)))} />
                {write && (
                  <Button size="sm" aria-label="Remove" onClick={() => setHosts(hosts.filter((_, j) => j !== i))}>
                    <Trash2 className="size-3.5" />
                  </Button>
                )}
              </div>
            ))}
          </div>
          <Problems items={dirty ? problems : []} />
          <ErrorBox error={save.error} />
          {write && (
            <div className="flex justify-end">
              <Button variant="primary" onClick={() => save.mutate()} loading={save.isPending} disabled={!dirty || problems.length > 0}>
                <Save className="size-3.5" /> Save
              </Button>
            </div>
          )}
        </div>
      </Card>
      <Follow client={client} change={change} what="host name change" />
    </Loading>
  );
}

function TimeCard({ client, write }: PanelProps) {
  const q = useView(client, "os-time", () => client.time(), 5000);
  const change = useChange(client, [["os-time"]]);
  const [pools, setPools] = useState(true);
  const [servers, setServers] = useState<TimeServer[]>([]);
  const [allow, setAllow] = useState("");
  const [stratum, setStratum] = useState("0");
  const [setAt, setSetAt] = useState("");
  const [loaded, setLoaded] = useState("");
  useEffect(() => {
    if (q.data && loaded !== client.id) {
      const s = q.data.settings;
      setPools(s.ubuntu_pools);
      setServers(s.servers);
      setAllow(s.allow.join("\n"));
      setStratum(String(s.local_stratum || 0));
      setLoaded(client.id);
    }
  }, [q.data, loaded, client.id]);
  const bad = servers.some((s) => !isHostName(s.host)) || !/^\d{1,2}$/.test(stratum);
  const save = useMutation({
    mutationFn: () => client.putTime({ zone: q.data?.settings.zone ?? "", ubuntu_pools: pools, servers, allow: splitList(allow), local_stratum: Number(stratum) || 0 }),
    onSuccess: change.start,
  });
  const sync = useMutation({ mutationFn: () => client.syncTime(), onSuccess: change.start });
  const setClock = useMutation({ mutationFn: () => client.setTime(new Date(setAt).toISOString()), onSuccess: change.start });
  const upd = (i: number, p: Partial<TimeServer>) => setServers(servers.map((s, j) => (j === i ? { ...s, ...p } : s)));
  const d = q.data;
  return (
    <Loading q={q}>
      <Card>
        <CardHeader
          title="Time"
          description="The clock and the NTP servers it follows (chrony). Allowed networks may use this host as their NTP server."
          actions={
            write ? (
              <Button size="sm" onClick={() => sync.mutate()} loading={sync.isPending}>
                <RefreshCw className="size-3.5" /> Sync Now
              </Button>
            ) : undefined
          }
        />
        <dl className="divide-y divide-line/70">
          <Row k="Time Now">{d?.now ? <span className="mono">{d.now}</span> : "-"}</Row>
          <Row k="Synchronized">
            <Badge tone={d?.synchronized ? "ok" : "err"}>{d?.synchronized ? "Yes" : "No"}</Badge>
            {d?.source && <span className="mono ml-2 text-fg-muted">{d.source}</span>}
            {d?.offset_ms != null && <span className="ml-2 text-fg-muted">Offset: {d.offset_ms.toFixed(1)} ms</span>}
          </Row>
        </dl>
        <div className="space-y-4 px-4 py-4">
          <div className="flex items-center gap-2 text-[13px]">
            <Switch checked={pools} onCheckedChange={setPools} disabled={!write} label="Use the Ubuntu pools" /> Use the Ubuntu Pools
          </div>
          <div>
            <div className="mb-1 flex items-center justify-between text-xs font-medium text-fg-muted">
              NTP Servers
              {write && (
                <Button size="sm" onClick={() => setServers([...servers, { host: "", pool: false, nts: false, prefer: false }])}>
                  <Plus className="size-3.5" /> Add
                </Button>
              )}
            </div>
            {servers.length === 0 && <p className="text-[13px] text-fg-muted">None: only the pools above are used.</p>}
            {servers.map((s, i) => (
              <div key={i} className="mb-2 flex flex-wrap items-center gap-3">
                <Input className="mono w-72" value={s.host} placeholder="ntp.example.net" aria-label="Server" disabled={!write} aria-invalid={!isHostName(s.host)} onChange={(e) => upd(i, { host: e.target.value })} />
                {(["pool", "nts", "prefer"] as const).map((k) => (
                  <label key={k} className="flex items-center gap-1.5 text-[13px]">
                    <Switch checked={!!s[k]} onCheckedChange={(v) => upd(i, { [k]: v })} disabled={!write} label={k} /> {k === "nts" ? "NTS" : k[0].toUpperCase() + k.slice(1)}
                  </label>
                ))}
                {write && (
                  <Button size="sm" aria-label="Remove" onClick={() => setServers(servers.filter((_, j) => j !== i))}>
                    <Trash2 className="size-3.5" />
                  </Button>
                )}
              </div>
            ))}
          </div>
          <div className="grid gap-4 md:grid-cols-2">
            <Field label="Allowed Networks" hint="Networks that may use this host as an NTP server, one per line. Empty serves nobody.">
              <Textarea className="mono text-[12.5px]" rows={3} value={allow} onChange={(e) => setAllow(e.target.value)} disabled={!write} placeholder="192.0.2.0/24" />
            </Field>
            <Field label="Local Stratum" hint="0 turns the local-clock fallback off; otherwise 1 to 15 serves time even without a source.">
              <Input className="mono" value={stratum} onChange={(e) => setStratum(e.target.value)} disabled={!write} />
            </Field>
          </div>
          <ErrorBox error={save.error ?? sync.error} />
          {write && (
            <div className="flex justify-end">
              <Button variant="primary" onClick={() => save.mutate()} loading={save.isPending} disabled={bad}>
                <Save className="size-3.5" /> Save
              </Button>
            </div>
          )}
        </div>
      </Card>
      {write && (
        <Card>
          <CardHeader title="Set the Clock" description="Only for a host with no NTP source: while chrony follows a server, it steps the clock back by itself." />
          <div className="flex flex-wrap items-end gap-3 px-4 pb-4">
            <Field label="Date and Time">
              <Input type="datetime-local" value={setAt} onChange={(e) => setSetAt(e.target.value)} />
            </Field>
            <Button onClick={() => setClock.mutate()} loading={setClock.isPending} disabled={!setAt}>
              <Clock className="size-3.5" /> Set Clock
            </Button>
          </div>
          <div className="px-4 pb-3">
            <ErrorBox error={setClock.error} />
          </div>
        </Card>
      )}
      <Follow client={client} change={change} what="time change" />
    </Loading>
  );
}

/** HostTimePanel is Host Name and Time. */
export function HostTimePanel(p: PanelProps) {
  return (
    <SystemTabStack>
      <HostCard {...p} />
      <TimeCard {...p} />
    </SystemTabStack>
  );
}

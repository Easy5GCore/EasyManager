import { useEffect, useMemo, useState, type ReactNode } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useNavigate, useSearch } from "@tanstack/react-router";
import { Download, Settings2, ShieldCheck, Upload } from "lucide-react";
import { api, unwrap, type Schemas } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { fmtBytes, fmtDuration, fmtTime } from "@/lib/utils";
import { Page } from "@/components/layout/AppShell";
import { HATab } from "@/components/system/HATab";
import { NetworkTab } from "@/components/system/NetworkTab";
import { SystemTabStack } from "@/components/system/SystemTabStack";
import { AccessPanel } from "@/components/os/AccessPanel";
import { FirewallPanel } from "@/components/os/FirewallPanel";
import { HostTimePanel } from "@/components/os/HostTimePanel";
import { LogDestinationsPanel } from "@/components/os/LogDestinationsPanel";
import { ServicesLogsPanel } from "@/components/os/ServicesLogsPanel";
import { SettingsPanel } from "@/components/os/SettingsPanel";
import { StoragePanel } from "@/components/os/StoragePanel";
import { UpdatesPowerPanel } from "@/components/os/UpdatesPowerPanel";
import { emClient } from "@/lib/osclient";
import { SYSTEM_POWER, SYSTEM_WRITE } from "@/lib/permissions";
import { AuditHistoryButton } from "@/components/history/AuditHistory";
import { describeSystemChange, systemHistoryGroups } from "@/lib/systemhistory";
import {
  Badge,
  Button,
  Callout,
  Card,
  CardHeader,
  ErrorBox,
  Field,
  PageHeader,
  Segmented,
  Spinner,
  Table,
  Td,
  Textarea,
  Th,
} from "@/components/ui";
import { validateSystemSearch, type SystemTab } from "@/lib/routesearch";

// The tabs and their URL validator live in lib/routesearch (the router
// checks ?tab= before this page loads).
type Tab = SystemTab;
export { validateSystemSearch };

/** HostTab is the EasyManager host's facts (GET /system), read without privileges. */
function HostTab() {
  const sys = useQuery({
    queryKey: ["system"],
    queryFn: () => unwrap(api.GET("/system")),
  });
  if (!sys.data) return sys.error ? <ErrorBox error={sys.error} /> : <Spinner />;
  const h = sys.data.host;
  const addrs = (h?.interfaces ?? []).filter((i) => !i.loopback).flatMap((i) => (i.addresses ?? []).map((a) => `${i.name}: ${a}`));
  const facts: [string, ReactNode][] = [
    ["Hostname", h ? <span className="mono">{h.hostname}</span> : "—"],
    ["Operating System", h?.os ?? "—"],
    ["Kernel", h ? <span className="mono">{h.kernel}</span> : "—"],
    ["Processors and Memory", h ? `${h.cpus} CPUs, ${fmtBytes(h.mem_total)}` : "—"],
    ["Uptime", h ? `${fmtDuration(h.uptime_seconds)} (Since the Last Boot)` : "—"],
    ["Addresses", addrs.length ? <span className="mono">{addrs.join(", ")}</span> : "—"],
    ["Database", sys.data.db_ok ? <Badge tone="ok">Reachable</Badge> : <Badge tone="err">Unreachable</Badge>],
  ];
  return (
    <SystemTabStack>
      <Card>
        <CardHeader
          title="This Host"
          description="The EasyManager host as the API reads it. EasyManager is a single VM: it is never in the cluster's data path, and the cluster keeps running while it is down."
        />
        <dl className="divide-y divide-line/70">
          {facts.map(([k, v]) => (
            <div key={k} className="grid grid-cols-[12rem_1fr] gap-3 px-4 py-2 text-[13px]">
              <dt className="text-fg-muted">{k}</dt>
              <dd className="min-w-0">{v}</dd>
            </div>
          ))}
        </dl>
      </Card>
    </SystemTabStack>
  );
}

function AboutTab() {
  const q = useQuery({
    queryKey: ["system-versions"],
    queryFn: async () => {
      const r = await api.GET("/system/versions");
      // An older API without the endpoint: say so rather than fail.
      if (r.response.status === 404) return null;
      return unwrap(Promise.resolve(r));
    },
    staleTime: 60_000,
  });
  const sys = useQuery({
    queryKey: ["system"],
    queryFn: () => unwrap(api.GET("/system")),
  });
  if (q.data === null)
    return (
      <SystemTabStack>
        <Callout tone="info">
          This EasyManager ({sys.data?.version ?? "an older version"}) doesn't report the software versions yet; they show here
          after the next update.
        </Callout>
      </SystemTabStack>
    );
  if (!q.data) return q.error ? <ErrorBox error={q.error} /> : <Spinner />;
  return (
    <SystemTabStack>
      <Card>
        <CardHeader
          title="Software Versions"
          description="EasyManager and the software it relies on, as dpkg has them. Updates come with the operating system's packages and EasyManager releases."
        />
        {q.data.error && (
          <Callout tone="warn" className="mx-4 mb-3">
            {q.data.error}
          </Callout>
        )}
        <Table>
          <thead>
            <tr>
              <Th>Software</Th>
              <Th>Version</Th>
              <Th>Used for</Th>
            </tr>
          </thead>
          <tbody>
            <tr>
              <Td className="font-medium">EasyManager</Td>
              <Td className="mono text-[12.5px]">{q.data.easymanager}</Td>
              <Td className="text-[12.5px] text-fg-muted">
                this GUI and API
              </Td>
            </tr>
            {q.data.software.map((sw) => (
              <tr key={sw.key}>
                <Td className="font-medium">{sw.title}</Td>
                <Td className="mono text-[12.5px]">
                  {sw.installed ? sw.version : <span className="text-fg-subtle">not installed</span>}
                </Td>
                <Td className="text-[12.5px] text-fg-muted">
                  {sw.role} <span className="mono text-fg-subtle">({sw.package})</span>
                </Td>
              </tr>
            ))}
          </tbody>
        </Table>
      </Card>
    </SystemTabStack>
  );
}

function CertCard({
  title,
  c,
  actions,
}: {
  title: string;
  c: Schemas["CertInfo"];
  actions?: React.ReactNode;
}) {
  const days = Math.floor(
    (new Date(c.not_after).getTime() - Date.now()) / 86_400_000,
  );
  return (
    <Card>
      <CardHeader title={title} actions={actions} />
      <dl className="grid gap-x-6 gap-y-2.5 px-4 py-4 text-[13px] sm:grid-cols-2">
        <div>
          <dt className="text-fg-muted">Subject</dt>
          <dd className="mono text-[12.5px]">{c.subject}</dd>
        </div>
        <div>
          <dt className="text-fg-muted">Issuer</dt>
          <dd className="mono text-[12.5px]">{c.issuer}</dd>
        </div>
        {(c.dns_names.length > 0 || c.ips.length > 0) && (
          <div className="sm:col-span-2">
            <dt className="text-fg-muted">Names</dt>
            <dd className="mono text-[12.5px]">
              {[...c.dns_names, ...c.ips].join(", ")}
            </dd>
          </div>
        )}
        <div>
          <dt className="text-fg-muted">Valid until</dt>
          <dd className={days < 30 ? "text-warn" : ""}>
            {fmtTime(c.not_after)} ({days} days)
          </dd>
        </div>
        <div>
          <dt className="text-fg-muted">Source</dt>
          <dd>
            <Badge tone={c.source === "self-signed" ? "warn" : "ok"}>
              {c.source === "internal-ca" ? "EasyManager CA" : c.source}
            </Badge>
          </dd>
        </div>
        <div className="sm:col-span-2">
          <dt className="text-fg-muted">SHA-256 fingerprint</dt>
          <dd className="mono break-all text-[11.5px]">{c.fingerprint}</dd>
        </div>
      </dl>
    </Card>
  );
}

function TLSTab({ write }: { write: boolean }) {
  const qc = useQueryClient();
  const q = useQuery({
    queryKey: ["tls"],
    queryFn: () => unwrap(api.GET("/system/tls")),
  });
  const [names, setNames] = useState("");
  const [ips, setIPs] = useState("");
  const [cert, setCert] = useState("");
  const [key, setKey] = useState("");
  useEffect(() => {
    if (q.data && !names && !ips) {
      const c = q.data.certificate;
      setNames(
        (c.source === "internal-ca"
          ? c.dns_names
          : q.data.suggested_names
        ).join("\n"),
      );
      setIPs(
        (c.source === "internal-ca" ? c.ips : q.data.suggested_ips).join("\n"),
      );
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [q.data]);
  const done = (d: Schemas["TLSState"]) => qc.setQueryData(["tls"], d);
  const issue = useMutation({
    mutationFn: () =>
      unwrap(
        api.POST("/system/tls/issue", {
          body: {
            dns_names: names.split(/\s+/).filter(Boolean),
            ips: ips.split(/\s+/).filter(Boolean),
          },
        }),
      ),
    onSuccess: done,
  });
  const upload = useMutation({
    mutationFn: () =>
      unwrap(api.PUT("/system/tls", { body: { certificate: cert, key } })),
    onSuccess: (d) => {
      setKey("");
      setCert("");
      done(d);
    },
  });
  if (!q.data) return q.error ? <ErrorBox error={q.error} /> : <Spinner />;
  const d = q.data;
  return (
    <SystemTabStack>
      <div className="space-y-5">
        <CertCard
          title="Certificate the GUI Is Served With"
          c={d.certificate}
        />
        <CertCard
          title="EasyManager CA"
          c={d.ca}
          actions={
            <a href="/api/v1/system/tls/ca.pem" download>
              <Button size="sm">
                <Download className="size-3.5" /> Download CA
              </Button>
            </a>
          }
        />
        <Callout tone="info">
          Install the EasyManager CA as trusted in your browser or OS once;
          certificates it issues are then trusted without warnings, and EasyManager
          renews them before they expire.
        </Callout>
      </div>
      {write && (
        <div className="space-y-5">
          <Card>
            <CardHeader
              title="Issue From the EasyManager CA"
              description="Names and addresses you reach the GUI by, one per line. Served immediately; no restart."
            />
            <div className="grid gap-4 px-4 py-4 sm:grid-cols-2">
              <Field label="DNS names">
                <Textarea
                  className="mono"
                  rows={4}
                  value={names}
                  onChange={(e) => setNames(e.target.value)}
                />
              </Field>
              <Field label="IP addresses">
                <Textarea
                  className="mono"
                  rows={4}
                  value={ips}
                  onChange={(e) => setIPs(e.target.value)}
                />
              </Field>
              <div className="sm:col-span-2">
                <ErrorBox error={issue.error} />
                <div className="flex justify-end">
                  <Button
                    variant="primary"
                    loading={issue.isPending}
                    onClick={() => issue.mutate()}
                  >
                    <ShieldCheck className="size-3.5" /> Issue certificate
                  </Button>
                </div>
              </div>
            </div>
          </Card>
          <Card>
            <CardHeader
              title="Upload Your Own"
              description="PEM certificate (then any intermediates) and its private key. The key is stored on the host only and never shown again."
            />
            <div className="space-y-4 px-4 py-4">
              <Field label="Certificate chain">
                <Textarea
                  className="mono text-[11.5px]"
                  rows={5}
                  value={cert}
                  onChange={(e) => setCert(e.target.value)}
                  placeholder="-----BEGIN CERTIFICATE-----"
                />
              </Field>
              <Field label="Private key">
                <Textarea
                  className="mono text-[11.5px]"
                  rows={4}
                  value={key}
                  onChange={(e) => setKey(e.target.value)}
                  placeholder="-----BEGIN PRIVATE KEY-----"
                />
              </Field>
              <ErrorBox error={upload.error} />
              <div className="flex justify-end">
                <Button
                  variant="primary"
                  disabled={!cert || !key}
                  loading={upload.isPending}
                  onClick={() => upload.mutate()}
                >
                  <Upload className="size-3.5" /> Install
                </Button>
              </div>
            </div>
          </Card>
        </div>
      )}
    </SystemTabStack>
  );
}

export function SystemPage() {
  const can = useCan();
  const write = can(SYSTEM_WRITE);
  const power = can(SYSTEM_POWER);
  const client = useMemo(() => emClient(), []);
  const search = useSearch({ strict: false }) as { tab?: Tab };
  const navigate = useNavigate();
  const tab: Tab = search.tab ?? "host";
  const setTab = (t: Tab) =>
    void navigate({
      to: "/system",
      search: t === "host" ? {} : { tab: t },
      replace: true,
    });
  return (
    <Page wide>
      <PageHeader
        icon={<Settings2 className="size-4.5" />}
        title="System"
        description="The EasyManager host: its facts, host name and time, updates and power, storage, SSH access, firewall, network, services and logs, its high-availability pair, the GUI's certificate, its settings and the software versions."
        actions={
          <AuditHistoryButton
            title="System History"
            description="Every change made on this page, newest first, from the audit log: who saved, applied, kept or reverted the network, and who issued or uploaded the GUI's certificate. These settings keep no earlier versions, so there is nothing to roll back to here; change them again on their tab."
            groups={systemHistoryGroups}
            initial={tab}
            describe={describeSystemChange}
          />
        }
      />
      <div className="mb-4 flex justify-center">
        <Segmented
          value={tab}
          onChange={setTab}
          options={[
            { value: "host", label: "Host" },
            { value: "identity", label: "Host Name and Time" },
            { value: "updates", label: "Updates and Power" },
            { value: "storage", label: "Storage" },
            { value: "access", label: "Access" },
            { value: "firewall", label: "Firewall" },
            { value: "network", label: "Network" },
            { value: "services", label: "Services and Logs" },
            { value: "ha", label: "High Availability" },
            { value: "tls", label: "Certificate" },
            { value: "settings", label: "Settings" },
            { value: "about", label: "About" },
          ]}
        />
      </div>
      {tab === "host" && <HostTab />}
      {tab === "identity" && <HostTimePanel client={client} write={write} />}
      {tab === "updates" && <UpdatesPowerPanel client={client} write={write} power={power} />}
      {tab === "storage" && <StoragePanel client={client} write={write} />}
      {tab === "access" && <AccessPanel client={client} write={write} />}
      {tab === "firewall" && <FirewallPanel client={client} write={write} />}
      {tab === "network" && <NetworkTab write={write} client={client} />}
      {tab === "services" && (
        <>
          <ServicesLogsPanel client={client} write={write} />
          <div className="mt-5">
            <LogDestinationsPanel client={client} write={write} />
          </div>
        </>
      )}
      {tab === "settings" && <SettingsPanel client={client} write={write} />}
      {tab === "ha" && <HATab write={write} control={can("cluster.control")} />}
      {tab === "tls" && <TLSTab write={write} />}
      {tab === "about" && <AboutTab />}
    </Page>
  );
}

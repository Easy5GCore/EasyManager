import { useMemo, useState } from "react";
import { Link } from "@tanstack/react-router";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { BellRing, BellOff, Check, CheckCircle2, Plus, Send, Trash2, Waypoints } from "lucide-react";
import { api, errorMessage, unwrap, type Schemas } from "@/lib/api";
import { fmtTime } from "@/lib/utils";
import { useCan } from "@/lib/auth";
import { CLUSTER_WRITE } from "@/lib/permissions";
import {
  CHANNEL_TYPES,
  SEVERITY_LABEL,
  SEVERITY_TONE,
  SILENCE_CHOICES,
  channelProblem,
  channelSecretLabel,
  channelTypeLabel,
  emptyChannel,
  engineCounts,
  severityOf,
  silencePrefix,
  splitList,
  type ChannelDraft,
  type ChannelType,
  type EngineAlert,
} from "@/lib/alertengine";
import { sinceWords } from "@/lib/alerts";
import { Page } from "@/components/layout/AppShell";
import { SectionLayout } from "@/components/layout/SectionLayout";
import { useSection } from "@/components/layout/useSection";
import type { SectionItem } from "@/lib/sectionnav";
import { Badge, Button, Callout, Card, CardHeader, Confirm, Dialog, Empty, ErrorBox, Field, Input, PageHeader, Select, Spinner, Switch, Table, Td, Th, Textarea, Tip } from "@/components/ui";
import { useAlerts, useNow } from "@/components/cluster/useCluster";
import { engineKey, useAlertChannels, useAlertHistory, useAlertRules, useAlertSilences, useEngineAlerts } from "@/components/alerts/useEngine";

type Tab = "active" | "history" | "channels" | "rules" | "silences";

/** The Alerts page: the cluster alert engine. Every node's own alerts and the cluster's rules, sent to Telegram, email, webhooks, Slack or ntfy. */
export function AlertsPage() {
  const q = useEngineAlerts();
  const c = engineCounts(q.data);
  const sections: SectionItem<Tab>[] = [
    { id: "active", label: "Active", badge: c.total || undefined },
    { id: "history", label: "History" },
    { id: "channels", label: "Channels" },
    { id: "rules", label: "Rules" },
    { id: "silences", label: "Silences" },
  ];
  const [tab, setTab] = useSection("/alerts", sections, "active");
  const view = useAlerts();
  const adopted = (view.data as { adopted?: boolean } | undefined)?.adopted;
  return (
    <SectionLayout id="alerts" title="Alerts" sections={sections} current={tab} onSelect={setTab}>
    <Page wide>
      <PageHeader
        icon={<BellRing className="size-4.5" />}
        title="Alerts"
        description="One alert engine for the whole cluster: what every node reports about itself, what EasyManager sees across the pairs (a split, a node silent, BGP, a pin or an owner record failing, a failed backup or upgrade, a switchover), and EasyManager's own checks. Read every 5 seconds, sent once, with reminders, a resolved message, acknowledge and silence."
        actions={<Badge tone={c.critical ? "err" : c.warning ? "warn" : c.loud ? "info" : "ok"}>{c.loud ? `${c.loud} Active` : "None Active"}</Badge>}
      />
      {tab === "active" && <ActiveTab q={q} adopted={adopted} />}
      {tab === "history" && <HistoryTab />}
      {tab === "channels" && <ChannelsTab />}
      {tab === "rules" && <RulesTab />}
      {tab === "silences" && <SilencesTab />}
    </Page>
    </SectionLayout>
  );
}

/* ---------- active ---------- */

function ActiveTab({ q, adopted }: { q: ReturnType<typeof useEngineAlerts>; adopted?: boolean }) {
  const can = useCan();
  const write = can(CLUSTER_WRITE);
  const now = useNow();
  const qc = useQueryClient();
  const [silence, setSilence] = useState<EngineAlert | null>(null);
  const items = q.data ?? [];
  const c = engineCounts(items);
  const ack = useMutation({
    mutationFn: (v: { a: EngineAlert; ack: boolean }) => unwrap(api.POST("/alerts/ack", { body: { rule: v.a.rule, key: v.a.key, ack: v.ack } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: engineKey }),
    onError: (e) => toast.error(errorMessage(e)),
  });
  return (
    <>
      <ErrorBox error={q.error} className="mb-4" />
      {q.isLoading && <Spinner className="m-6" />}
      {adopted === false && (
        <Callout tone="info" className="mb-4" title="No Cluster Adopted">
          Only EasyManager's own checks run until a cluster is adopted.
          {can(CLUSTER_WRITE) && (
            <Link to="/adopt" className="ml-2 text-accent hover:underline">
              Adopt a Cluster
            </Link>
          )}
        </Callout>
      )}
      <Card>
        <CardHeader
          title="Active Alerts"
          description={`Critical: ${c.critical}, Warning: ${c.warning}, Info: ${c.info}. Silenced: ${c.silenced}. Waiting out their hold-down: ${c.waiting}.`}
        />
        {items.length === 0 && !q.isLoading ? (
          <Empty icon={<CheckCircle2 className="size-6 text-ok" />} title="No Active Alerts">
            Every pair reports healthy and no node raises an alert.
          </Empty>
        ) : (
          <Table>
            <thead>
              <tr>
                <Th>Severity</Th>
                <Th>Source</Th>
                <Th>Alert</Th>
                <Th>Since</Th>
                <Th>State</Th>
                {write && <Th className="text-right">Actions</Th>}
              </tr>
            </thead>
            <tbody>
              {items.map((x) => (
                <tr key={x.rule + "|" + x.key} data-alert={x.key}>
                  <Td>
                    <Badge tone={SEVERITY_TONE[severityOf(x.severity)]}>{SEVERITY_LABEL[severityOf(x.severity)]}</Badge>
                  </Td>
                  <Td className="whitespace-nowrap text-fg-muted">{x.source || "—"}</Td>
                  <Td className="max-w-xl text-[13px]">
                    {x.title}
                    {x.detail && <div className="text-[12px] text-fg-subtle">{x.detail}</div>}
                    <div className="text-[11.5px] text-fg-subtle">{x.rule_title}</div>
                  </Td>
                  <Td className="whitespace-nowrap text-fg-muted">
                    <Tip content={fmtTime(x.since)}>
                      <span>{sinceWords(x.since, now)}</span>
                    </Tip>
                  </Td>
                  <Td className="whitespace-nowrap">
                    {!x.firing ? <Badge tone="neutral">Waiting</Badge> : x.silenced ? <Badge tone="neutral">Silenced</Badge> : x.acked ? <Badge tone="info">Acknowledged{x.acked_by ? ` by ${x.acked_by}` : ""}</Badge> : <Badge tone="warn">Firing</Badge>}
                  </Td>
                  {write && (
                    <Td className="text-right whitespace-nowrap">
                      <Button size="sm" variant="ghost" disabled={ack.isPending} onClick={() => ack.mutate({ a: x, ack: !x.acked })}>
                        <Check className="size-3.5" /> {x.acked ? "Unacknowledge" : "Acknowledge"}
                      </Button>
                      <Button size="sm" variant="ghost" onClick={() => setSilence(x)}>
                        <BellOff className="size-3.5" /> Silence
                      </Button>
                    </Td>
                  )}
                </tr>
              ))}
            </tbody>
          </Table>
        )}
      </Card>
      {silence && <SilenceDialog alert={silence} onClose={() => setSilence(null)} />}
    </>
  );
}

function SilenceDialog({ alert, onClose }: { alert: EngineAlert | null; onClose: () => void }) {
  const qc = useQueryClient();
  const rules = useAlertRules();
  const [scope, setScope] = useState<"alert" | "node" | "rule">("alert");
  const [rule, setRule] = useState("");
  const [prefix, setPrefix] = useState("");
  const [minutes, setMinutes] = useState(60);
  const [reason, setReason] = useState("");
  const body = alert
    ? { rule: alert.rule, key_prefix: scope === "rule" ? "" : scope === "node" ? silencePrefix(alert) : alert.key, reason, minutes }
    : { rule, key_prefix: prefix.trim(), reason, minutes };
  const create = useMutation({
    mutationFn: () => unwrap(api.POST("/alerts/silences", { body })),
    onSuccess: () => {
      toast.success("Silenced");
      void qc.invalidateQueries({ queryKey: engineKey });
      onClose();
    },
    onError: (e) => toast.error(errorMessage(e)),
  });
  return (
    <Dialog
      open
      onOpenChange={(v) => !v && onClose()}
      title="Silence Alerts"
      description="Nothing is sent for the alerts a silence covers until it ends: not reminders, not the resolved message. They stay listed."
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="primary" disabled={create.isPending} onClick={() => create.mutate()}>
            Silence
          </Button>
        </>
      }
    >
      <div className="flex flex-col gap-3">
        {alert ? (
          <Field label="What to Silence" hint={alert.title}>
            <Select value={scope} onChange={(e) => setScope(e.target.value as "alert" | "node" | "rule")}>
              <option value="alert">This Alert Only</option>
              <option value="node">Everything of This Node</option>
              <option value="rule">Every Alert of This Rule</option>
            </Select>
          </Field>
        ) : (
          <>
            <Field label="Rule">
              <Select value={rule} onChange={(e) => setRule(e.target.value)}>
                <option value="">Every Rule</option>
                {(rules.data?.rules ?? []).map((r) => (
                  <option key={r.id} value={r.id}>
                    {r.title}
                  </option>
                ))}
              </Select>
            </Field>
            <Field label="Key Starts With (Optional)" hint="A node is core-a/, core-b/, ims-a/, dns-a/, epdg-a/ and so on">
              <Input value={prefix} maxLength={255} onChange={(e) => setPrefix(e.target.value)} />
            </Field>
          </>
        )}
        <Field label="For">
          <Select value={minutes} onChange={(e) => setMinutes(Number(e.target.value))}>
            {SILENCE_CHOICES.map((c) => (
              <option key={c.minutes} value={c.minutes}>
                {c.label}
              </option>
            ))}
          </Select>
        </Field>
        <Field label="Reason (Optional)">
          <Input value={reason} maxLength={255} onChange={(e) => setReason(e.target.value)} />
        </Field>
      </div>
    </Dialog>
  );
}

/* ---------- history ---------- */

function HistoryTab() {
  const [offset, setOffset] = useState(0);
  const [state, setState] = useState("");
  const [failed, setFailed] = useState(false);
  const q = useAlertHistory(offset, state, failed);
  const items = q.data?.items ?? [];
  const total = q.data?.total ?? 0;
  return (
    <Card>
      <CardHeader
        title="What Was Sent"
        description="Every delivery to a channel, newest first, and whether the channel accepted it."
        actions={
          <div className="flex items-center gap-2">
            <Select
              value={state}
              onChange={(e) => {
                setState(e.target.value);
                setOffset(0);
              }}
              aria-label="Kind"
            >
              <option value="">All Kinds</option>
              <option value="firing">Firing</option>
              <option value="reminder">Reminder</option>
              <option value="resolved">Resolved</option>
              <option value="event">Event</option>
              <option value="test">Test</option>
            </Select>
            <label className="flex items-center gap-1.5 text-xs text-fg-muted">
              <Switch
                checked={failed}
                onCheckedChange={(v) => {
                  setFailed(v);
                  setOffset(0);
                }}
                label="Only failed"
              />
              Only Failed
            </label>
          </div>
        }
      />
      <ErrorBox error={q.error} className="m-3" />
      {items.length === 0 && !q.isLoading ? (
        <Empty icon={<BellRing className="size-6" />} title="Nothing Sent Yet">
          Alerts that fire are recorded here, with the channel and the result.
        </Empty>
      ) : (
        <Table>
          <thead>
            <tr>
              <Th>Time</Th>
              <Th>Kind</Th>
              <Th>Severity</Th>
              <Th>Alert</Th>
              <Th>Channel</Th>
              <Th>Result</Th>
            </tr>
          </thead>
          <tbody>
            {items.map((x) => (
              <tr key={x.id}>
                <Td className="whitespace-nowrap text-fg-muted">{fmtTime(x.at)}</Td>
                <Td className="capitalize">{x.state}</Td>
                <Td>
                  <Badge tone={SEVERITY_TONE[severityOf(x.severity)]}>{SEVERITY_LABEL[severityOf(x.severity)]}</Badge>
                </Td>
                <Td className="max-w-md text-[13px]">
                  {x.title}
                  {x.detail && <div className="text-[12px] text-fg-subtle">{x.detail}</div>}
                </Td>
                <Td className="whitespace-nowrap text-fg-muted">{x.channel_name ? `${x.channel_name} (${channelTypeLabel(x.channel_type)})` : "—"}</Td>
                <Td>{x.ok ? <Badge tone="ok">Sent</Badge> : <Tip content={x.error}><span><Badge tone="err">Failed</Badge></span></Tip>}</Td>
              </tr>
            ))}
          </tbody>
        </Table>
      )}
      {total > 25 && (
        <div className="flex items-center justify-between border-t border-line px-4 py-2 text-xs text-fg-muted">
          <span>
            {offset + 1} to {Math.min(offset + 25, total)} of {total}
          </span>
          <span className="flex gap-2">
            <Button size="sm" variant="ghost" disabled={offset === 0} onClick={() => setOffset(Math.max(0, offset - 25))}>
              Newer
            </Button>
            <Button size="sm" variant="ghost" disabled={offset + 25 >= total} onClick={() => setOffset(offset + 25)}>
              Older
            </Button>
          </span>
        </div>
      )}
    </Card>
  );
}

/* ---------- channels ---------- */

type Channel = Schemas["AlertChannel"];

function toDraft(c: Channel): ChannelDraft {
  return {
    ...emptyChannel(c.type as ChannelType),
    id: c.id,
    name: c.name,
    enabled: c.enabled,
    host: c.host ?? "",
    port: c.port ? String(c.port) : "",
    security: (c.security || "starttls") as ChannelDraft["security"],
    username: c.username ?? "",
    from: c.from ?? "",
    to: (c.to ?? []).join("\n"),
    skip_verify: !!c.skip_verify,
    server: c.server ?? "",
    topic: c.topic ?? "",
    chat_id: c.chat_id ?? "",
  };
}

function ChannelsTab() {
  const can = useCan();
  const write = can(CLUSTER_WRITE);
  const qc = useQueryClient();
  const q = useAlertChannels();
  const [edit, setEdit] = useState<{ draft: ChannelDraft; had: boolean } | null>(null);
  const [del, setDel] = useState<Channel | null>(null);
  const test = useMutation({
    mutationFn: (id: string) => unwrap(api.POST("/alerts/channels/{id}/test", { params: { path: { id } } })),
    onSuccess: (r) => {
      if (r.ok) toast.success("The test message was accepted");
      else toast.error(r.error || "The channel did not accept the test message");
      void qc.invalidateQueries({ queryKey: engineKey });
    },
    onError: (e) => toast.error(errorMessage(e)),
  });
  const remove = useMutation({
    mutationFn: (id: string) => unwrap(api.DELETE("/alerts/channels/{id}", { params: { path: { id } } })),
    onSuccess: () => {
      toast.success("Channel deleted");
      void qc.invalidateQueries({ queryKey: engineKey });
    },
    onError: (e) => toast.error(errorMessage(e)),
  });
  const items = q.data ?? [];
  return (
    <Card>
      <CardHeader
        title="Notification Channels"
        description="Where alerts go. A channel's secret (bot token, password, webhook URL) is write-only: it is stored encrypted and never shown again."
        actions={
          write && (
            <Button variant="primary" onClick={() => setEdit({ draft: emptyChannel(), had: false })}>
              <Plus className="size-3.5" /> Add Channel
            </Button>
          )
        }
      />
      <ErrorBox error={q.error} className="m-3" />
      {items.length === 0 && !q.isLoading ? (
        <Empty icon={<Send className="size-6" />} title="No Channels">
          Alerts are tracked and listed, but nothing is sent until a channel is added.
        </Empty>
      ) : (
        <Table>
          <thead>
            <tr>
              <Th>Name</Th>
              <Th>Type</Th>
              <Th>Target</Th>
              <Th>Secret</Th>
              <Th>State</Th>
              {write && <Th className="text-right">Actions</Th>}
            </tr>
          </thead>
          <tbody>
            {items.map((c) => (
              <tr key={c.id}>
                <Td>{c.name}</Td>
                <Td>{channelTypeLabel(c.type)}</Td>
                <Td className="text-fg-muted">{c.type === "email" ? (c.to ?? []).join(", ") : c.type === "telegram" ? c.chat_id : c.type === "ntfy" ? c.topic : "Webhook URL"}</Td>
                <Td>{c.secret_set ? <Badge tone="ok">Stored</Badge> : <Badge tone="neutral">None</Badge>}</Td>
                <Td>{c.enabled ? <Badge tone="ok">Enabled</Badge> : <Badge tone="neutral">Disabled</Badge>}</Td>
                {write && (
                  <Td className="text-right whitespace-nowrap">
                    <Button size="sm" variant="ghost" disabled={test.isPending} onClick={() => test.mutate(c.id)}>
                      <Send className="size-3.5" /> Test
                    </Button>
                    <Button size="sm" variant="ghost" onClick={() => setEdit({ draft: toDraft(c), had: c.secret_set })}>
                      Edit
                    </Button>
                    <Button size="sm" variant="ghost" onClick={() => setDel(c)} aria-label={`Delete ${c.name}`}>
                      <Trash2 className="size-3.5" />
                    </Button>
                  </Td>
                )}
              </tr>
            ))}
          </tbody>
        </Table>
      )}
      {edit && <ChannelDialog start={edit.draft} had={edit.had} onClose={() => setEdit(null)} />}
      {del && (
        <Confirm
          open
          onOpenChange={(v) => !v && setDel(null)}
          title="Delete Channel"
          confirmLabel="Delete"
          danger
          onConfirm={() => {
            remove.mutate(del.id);
            setDel(null);
          }}
        >
          Delete {del.name} and its stored secret? Rules that named it fall back to every enabled channel.
        </Confirm>
      )}
    </Card>
  );
}

function ChannelDialog({ start, had, onClose }: { start: ChannelDraft; had: boolean; onClose: () => void }) {
  const qc = useQueryClient();
  const [d, setD] = useState(start);
  const creating = start.id === "";
  const problem = channelProblem(d, had);
  const set = <K extends keyof ChannelDraft>(k: K, v: ChannelDraft[K]) => setD((x) => ({ ...x, [k]: v }));
  const save = useMutation({
    mutationFn: () => {
      const body = {
        id: d.id,
        name: d.name.trim(),
        type: d.type,
        enabled: d.enabled,
        secret: d.secret.trim(),
        host: d.host.trim(),
        port: d.port.trim() ? Number(d.port) : 0,
        security: (d.type === "email" ? d.security : "") as "" | "starttls" | "tls" | "none",
        username: d.username.trim(),
        from: d.from.trim(),
        to: splitList(d.to),
        skip_verify: d.skip_verify,
        server: d.server.trim(),
        topic: d.topic.trim(),
        chat_id: d.chat_id.trim(),
      };
      return creating ? unwrap(api.POST("/alerts/channels", { body })) : unwrap(api.PUT("/alerts/channels/{id}", { params: { path: { id: d.id } }, body }));
    },
    onSuccess: () => {
      toast.success(creating ? "Channel added" : "Channel saved");
      void qc.invalidateQueries({ queryKey: engineKey });
      onClose();
    },
    onError: (e) => toast.error(errorMessage(e)),
  });
  return (
    <Dialog
      open
      onOpenChange={(v) => !v && onClose()}
      title={creating ? "Add Channel" : "Edit Channel"}
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="primary" disabled={!!problem || save.isPending} onClick={() => save.mutate()}>
            Save
          </Button>
        </>
      }
    >
      <div className="flex flex-col gap-3">
        <Field label="Name">
          <Input value={d.name} maxLength={64} onChange={(e) => set("name", e.target.value)} />
        </Field>
        <Field label="Type" hint={creating ? undefined : "A channel's type cannot be changed: add a new channel."}>
          <Select value={d.type} disabled={!creating} onChange={(e) => set("type", e.target.value as ChannelType)}>
            {CHANNEL_TYPES.map((t) => (
              <option key={t.value} value={t.value}>
                {t.label}
              </option>
            ))}
          </Select>
        </Field>
        {d.type === "telegram" && (
          <Field label="Chat ID" hint="A number (negative for groups) or @channelname. Make the bot with @BotFather and add it to the chat.">
            <Input value={d.chat_id} onChange={(e) => set("chat_id", e.target.value)} />
          </Field>
        )}
        {d.type === "email" && (
          <>
            <Field label="SMTP Server">
              <Input value={d.host} onChange={(e) => set("host", e.target.value)} />
            </Field>
            <div className="grid grid-cols-2 gap-3">
              <Field label="Port" hint="Empty: 587, 465 or 25 by the security">
                <Input value={d.port} inputMode="numeric" onChange={(e) => set("port", e.target.value)} />
              </Field>
              <Field label="Security">
                <Select value={d.security} onChange={(e) => set("security", e.target.value as ChannelDraft["security"])}>
                  <option value="starttls">STARTTLS</option>
                  <option value="tls">TLS</option>
                  <option value="none">None</option>
                </Select>
              </Field>
            </div>
            <Field label="Account (Optional)">
              <Input value={d.username} onChange={(e) => set("username", e.target.value)} />
            </Field>
            <Field label="From">
              <Input value={d.from} onChange={(e) => set("from", e.target.value)} />
            </Field>
            <Field label="Recipients" hint="One per line, or separated by commas">
              <Textarea rows={3} value={d.to} onChange={(e) => set("to", e.target.value)} />
            </Field>
            <label className="flex items-center gap-2 text-xs text-fg-muted">
              <Switch checked={d.skip_verify} onCheckedChange={(v) => set("skip_verify", v)} label="Skip certificate check" />
              Do Not Check the Server's Certificate
            </label>
          </>
        )}
        {d.type === "ntfy" && (
          <>
            <Field label="Server" hint="Empty: https://ntfy.sh">
              <Input value={d.server} onChange={(e) => set("server", e.target.value)} />
            </Field>
            <Field label="Topic">
              <Input value={d.topic} onChange={(e) => set("topic", e.target.value)} />
            </Field>
          </>
        )}
        <Field label={channelSecretLabel(d.type)} hint={had ? "A secret is stored. Leave empty to keep it." : undefined}>
          <Input type="password" autoComplete="off" value={d.secret} onChange={(e) => set("secret", e.target.value)} />
        </Field>
        <label className="flex items-center gap-2 text-xs text-fg-muted">
          <Switch checked={d.enabled} onCheckedChange={(v) => set("enabled", v)} label="Enabled" />
          Enabled
        </label>
        {problem && <p className="text-xs text-warn">{problem}</p>}
      </div>
    </Dialog>
  );
}

/* ---------- rules ---------- */

type Rule = Schemas["AlertRule"];

function RulesTab() {
  const can = useCan();
  const write = can(CLUSTER_WRITE);
  const qc = useQueryClient();
  const q = useAlertRules();
  const ch = useAlertChannels();
  const [drafts, setDrafts] = useState<Record<string, Rule>>({});
  const rules = useMemo(() => (q.data?.rules ?? []).map((r) => drafts[r.id] ?? r), [q.data, drafts]);
  const dirty = Object.keys(drafts).length > 0;
  const save = useMutation({
    mutationFn: () =>
      unwrap(
        api.PUT("/alerts/rules", {
          body: { rules: Object.values(drafts).map((r) => ({ id: r.id, enabled: r.enabled, severity: r.severity, hold_minutes: r.hold_minutes, repeat_minutes: r.repeat_minutes, notify_resolved: r.notify_resolved, channels: r.channels, threshold: r.threshold })) },
        }),
      ),
    onSuccess: () => {
      toast.success("Rules saved");
      setDrafts({});
      void qc.invalidateQueries({ queryKey: engineKey });
    },
    onError: (e) => toast.error(errorMessage(e)),
  });
  const patch = (r: Rule, p: Partial<Rule>) => setDrafts((d) => ({ ...d, [r.id]: { ...r, ...p } }));
  const channels = ch.data ?? [];
  return (
    <Card>
      <CardHeader
        title="Rules"
        description="What each rule watches and how it notifies. Hold-down: how long the condition must last before it is sent. Repeat: a reminder while it lasts. A node alert keeps the severity its node gave it."
        actions={
          write && (
            <Button variant="primary" disabled={!dirty || save.isPending} onClick={() => save.mutate()}>
              Save Rules
            </Button>
          )
        }
      />
      <ErrorBox error={q.error} className="m-3" />
      {q.isLoading && <Spinner className="m-6" />}
      <Table>
        <thead>
          <tr>
            <Th>Rule</Th>
            <Th>On</Th>
            <Th>Severity</Th>
            <Th>Threshold</Th>
            <Th>Hold (Min)</Th>
            <Th>Repeat (Min)</Th>
            <Th>Resolved</Th>
            <Th>Channels</Th>
          </tr>
        </thead>
        <tbody>
          {rules.map((r) => (
            <tr key={r.id} data-rule={r.id}>
              <Td className="max-w-md">
                <div className="text-[13px]">{r.title}</div>
                <div className="text-[11.5px] text-fg-subtle">{r.description}</div>
              </Td>
              <Td>
                <Switch checked={r.enabled} disabled={!write} onCheckedChange={(v) => patch(r, { enabled: v })} label={`${r.title} enabled`} />
              </Td>
              <Td>
                <Select value={r.severity} disabled={!write} onChange={(e) => patch(r, { severity: e.target.value as Rule["severity"] })} aria-label="Severity">
                  <option value="info">Info</option>
                  <option value="warning">Warning</option>
                  <option value="critical">Critical</option>
                </Select>
              </Td>
              <Td>
                {r.threshold_unit ? (
                  <div className="flex items-center gap-1.5">
                    <Input
                      className="w-20"
                      inputMode="decimal"
                      disabled={!write}
                      value={String(r.threshold ?? "")}
                      onChange={(e) => {
                        const n = Number(e.target.value.replace(/[^\d.]/g, ""));
                        patch(r, { threshold: Number.isFinite(n) ? n : 0 });
                      }}
                      aria-label={`${r.title} threshold`}
                      title={`${r.threshold_min} to ${r.threshold_max}`}
                    />
                    <span className="text-[12px] text-fg-subtle">{r.threshold_unit}</span>
                  </div>
                ) : null}
              </Td>
              <Td>
                {r.event ? (
                  <span className="text-fg-subtle">One Message</span>
                ) : (
                  <Input className="w-20" inputMode="numeric" disabled={!write} value={String(r.hold_minutes)} onChange={(e) => patch(r, { hold_minutes: Math.max(0, Number(e.target.value.replace(/\D/g, "")) || 0) })} aria-label="Hold-down minutes" />
                )}
              </Td>
              <Td>
                {r.event ? null : (
                  <Input className="w-20" inputMode="numeric" disabled={!write} value={String(r.repeat_minutes)} onChange={(e) => patch(r, { repeat_minutes: Math.max(0, Number(e.target.value.replace(/\D/g, "")) || 0) })} aria-label="Repeat minutes" />
                )}
              </Td>
              <Td>{r.event ? null : <Switch checked={r.notify_resolved} disabled={!write} onCheckedChange={(v) => patch(r, { notify_resolved: v })} label="Notify when resolved" />}</Td>
              <Td className="text-[12px]">
                {channels.length === 0 ? (
                  <span className="text-fg-subtle">None Yet</span>
                ) : (
                  <div className="flex flex-col gap-0.5">
                    <span className="text-fg-subtle">{r.channels.length === 0 ? "Every Enabled Channel" : "Only These"}</span>
                    {channels.map((c) => (
                      <label key={c.id} className="flex items-center gap-1.5">
                        <input
                          type="checkbox"
                          disabled={!write}
                          checked={r.channels.includes(c.id)}
                          onChange={(e) => patch(r, { channels: e.target.checked ? [...r.channels, c.id] : r.channels.filter((x) => x !== c.id) })}
                        />
                        {c.name}
                      </label>
                    ))}
                  </div>
                )}
              </Td>
            </tr>
          ))}
        </tbody>
      </Table>
    </Card>
  );
}

/* ---------- silences ---------- */

function SilencesTab() {
  const can = useCan();
  const write = can(CLUSTER_WRITE);
  const qc = useQueryClient();
  const q = useAlertSilences();
  const [open, setOpen] = useState(false);
  const end = useMutation({
    mutationFn: (id: string) => unwrap(api.DELETE("/alerts/silences/{id}", { params: { path: { id } } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: engineKey }),
    onError: (e) => toast.error(errorMessage(e)),
  });
  const items = q.data ?? [];
  return (
    <Card>
      <CardHeader
        title="Silences"
        description="Notifications held back for a while, for example during planned work on a node. The alerts stay listed."
        actions={
          write && (
            <Button variant="primary" onClick={() => setOpen(true)}>
              <Plus className="size-3.5" /> Add Silence
            </Button>
          )
        }
      />
      <ErrorBox error={q.error} className="m-3" />
      {items.length === 0 && !q.isLoading ? (
        <Empty icon={<Waypoints className="size-6" />} title="No Silences">
          Silence an alert from the Active tab, or add one here for a whole node or rule.
        </Empty>
      ) : (
        <Table>
          <thead>
            <tr>
              <Th>Rule</Th>
              <Th>Key Starts With</Th>
              <Th>Reason</Th>
              <Th>By</Th>
              <Th>Ends</Th>
              {write && <Th className="text-right">Actions</Th>}
            </tr>
          </thead>
          <tbody>
            {items.map((s) => (
              <tr key={s.id}>
                <Td>{s.rule || "Every Rule"}</Td>
                <Td className="font-mono text-[12px]">{s.key_prefix || "Every Key"}</Td>
                <Td className="text-fg-muted">{s.reason || "—"}</Td>
                <Td className="text-fg-muted">{s.created_by || "—"}</Td>
                <Td className="whitespace-nowrap text-fg-muted">{fmtTime(s.ends_at)}</Td>
                {write && (
                  <Td className="text-right">
                    <Button size="sm" variant="ghost" onClick={() => end.mutate(s.id)}>
                      End Now
                    </Button>
                  </Td>
                )}
              </tr>
            ))}
          </tbody>
        </Table>
      )}
      {open && <SilenceDialog alert={null} onClose={() => setOpen(false)} />}
    </Card>
  );
}

// The cluster alert engine as the Alerts page and the nav badge use it (GET /alerts/active and friends).
// Pure (tested in alertengine.test.ts).

export type EngineSeverity = "critical" | "warning" | "info";

/** EngineAlert is one tracked alert as GET /alerts/active serves it. */
export interface EngineAlert {
  rule: string;
  rule_title: string;
  key: string;
  title: string;
  detail: string;
  severity: string;
  source: string;
  since: string;
  firing: boolean;
  last_sent: string;
  acked: boolean;
  acked_by?: string;
  acked_at?: string;
  silenced: boolean;
}

/** severityOf narrows a severity word the server sent. */
export function severityOf(s: string): EngineSeverity {
  return s === "critical" || s === "warning" ? s : "info";
}

export const SEVERITY_LABEL: Record<EngineSeverity, string> = { critical: "Critical", warning: "Warning", info: "Info" };
export const SEVERITY_TONE: Record<EngineSeverity, "err" | "warn" | "info"> = { critical: "err", warning: "warn", info: "info" };

export interface EngineCounts {
  critical: number;
  warning: number;
  info: number;
  /** Firing and not silenced: what the badge counts. */
  loud: number;
  silenced: number;
  acked: number;
  waiting: number;
  total: number;
}

/** engineCounts counts the alerts: per severity (firing, not silenced), silenced, acknowledged and still waiting out their hold-down. */
export function engineCounts(items: readonly EngineAlert[] | null | undefined): EngineCounts {
  const c: EngineCounts = { critical: 0, warning: 0, info: 0, loud: 0, silenced: 0, acked: 0, waiting: 0, total: 0 };
  for (const x of items ?? []) {
    c.total++;
    if (!x.firing) {
      c.waiting++;
      continue;
    }
    if (x.silenced) {
      c.silenced++;
      continue;
    }
    if (x.acked) c.acked++;
    c[severityOf(x.severity)]++;
    c.loud++;
  }
  return c;
}

/** badgeText is the nav badge: the number of alerts firing and not silenced ("99+" above 99); "" for none. */
export function badgeText(c: EngineCounts): string {
  if (c.loud <= 0) return "";
  return c.loud > 99 ? "99+" : String(c.loud);
}

/** badgeTone is the worst severity among the loud alerts. */
export function badgeTone(c: EngineCounts): "err" | "warn" | "info" | "ok" {
  if (c.critical) return "err";
  if (c.warning) return "warn";
  if (c.info) return "info";
  return "ok";
}

/** silenceChoices are the lengths the Silence dialog offers. */
export const SILENCE_CHOICES: readonly { minutes: number; label: string }[] = [
  { minutes: 60, label: "1 Hour" },
  { minutes: 240, label: "4 Hours" },
  { minutes: 1440, label: "1 Day" },
  { minutes: 10080, label: "1 Week" },
  { minutes: 43200, label: "30 Days" },
];

/** silencePrefix is the key prefix that silences everything of the alert's node ("core-a/" for "core-a/disk_low/root"); the whole key when it has no node. */
export function silencePrefix(a: Pick<EngineAlert, "key">): string {
  const i = a.key.indexOf("/");
  return i > 0 ? a.key.slice(0, i + 1) : a.key;
}

export type ChannelType = "email" | "webhook" | "slack" | "ntfy" | "telegram";

export const CHANNEL_TYPES: readonly { value: ChannelType; label: string }[] = [
  { value: "telegram", label: "Telegram" },
  { value: "email", label: "Email (SMTP)" },
  { value: "webhook", label: "Webhook" },
  { value: "slack", label: "Slack" },
  { value: "ntfy", label: "ntfy" },
];

export function channelTypeLabel(t: string): string {
  return CHANNEL_TYPES.find((x) => x.value === t)?.label ?? t;
}

/** ChannelDraft is the channel form. */
export interface ChannelDraft {
  id: string;
  name: string;
  type: ChannelType;
  enabled: boolean;
  host: string;
  port: string;
  security: "starttls" | "tls" | "none";
  username: string;
  from: string;
  to: string;
  skip_verify: boolean;
  server: string;
  topic: string;
  chat_id: string;
  secret: string;
}

export function emptyChannel(type: ChannelType = "telegram"): ChannelDraft {
  return { id: "", name: "", type, enabled: true, host: "", port: "", security: "starttls", username: "", from: "", to: "", skip_verify: false, server: "", topic: "", chat_id: "", secret: "" };
}

/** splitList splits recipients typed one per line or separated by commas or semicolons. */
export function splitList(s: string): string[] {
  return s
    .split(/[\n,;]/)
    .map((x) => x.trim())
    .filter(Boolean);
}

/** channelSecretLabel says what the secret field holds for each type. */
export function channelSecretLabel(t: ChannelType): string {
  switch (t) {
    case "email":
      return "SMTP Password";
    case "webhook":
    case "slack":
      return "Webhook URL";
    case "ntfy":
      return "Access Token (Optional)";
    case "telegram":
      return "Bot Token";
  }
}

/** channelProblem is what is wrong with the form, or "" (the server checks again). */
export function channelProblem(d: ChannelDraft, hadSecret: boolean): string {
  if (!d.name.trim()) return "Give the channel a name.";
  const have = d.secret.trim() !== "" || hadSecret;
  switch (d.type) {
    case "email":
      if (!d.host.trim()) return "Enter the SMTP server.";
      if (!d.from.trim()) return "Enter the sender address.";
      if (splitList(d.to).length === 0) return "Enter at least one recipient.";
      if (d.username.trim() && !have) return "Enter the SMTP password.";
      if (d.port.trim() && !/^\d{1,5}$/.test(d.port.trim())) return "The port is a number.";
      return "";
    case "webhook":
    case "slack":
      if (!have) return "Enter the webhook URL.";
      if (d.secret.trim() && !/^https?:\/\/\S+$/.test(d.secret.trim())) return "The webhook URL starts with http:// or https://.";
      return "";
    case "ntfy":
      return /^[A-Za-z0-9_-]{1,64}$/.test(d.topic.trim()) ? "" : "The ntfy topic may contain letters, digits, - and _.";
    case "telegram":
      if (!/^(-?\d{1,20}|@[A-Za-z0-9_]{3,64})$/.test(d.chat_id.trim())) return "The chat ID is a number (negative for groups) or @channelname.";
      if (!have) return "Enter the bot token.";
      return "";
  }
}

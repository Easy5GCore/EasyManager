// Pure helpers of the Diagnostics panel: the tools, the request body each form builds (with the
// checks the server makes again), and the words for a job. Pure, so they are tested without a
// browser (npm --prefix web test). The same file is used by the product pages and EasyManager.

/** A diagnostics job as the API shows it (DiagJob). */
export interface DiagJob {
  job_id: string;
  kind: string;
  state: string;
  step?: string;
  progress: number;
  result?: Record<string, unknown>;
  error?: string;
  started?: string;
  finished?: string;
  created: string;
  actor?: { type: string; id: string; via?: string };
  download?: string;
}

export type DiagTool =
  | "ping"
  | "traceroute"
  | "dig"
  | "port"
  | "dump"
  | "sockets"
  | "journal"
  | "capture"
  | "bundle";

export const TOOLS: { value: DiagTool; label: string; path: string; title: string }[] = [
  { value: "ping", label: "Ping", path: "/diag/ping", title: "ICMP echo from this node to a host" },
  { value: "traceroute", label: "Traceroute", path: "/diag/traceroute", title: "The hops to a host (traceroute or mtr)" },
  { value: "dig", label: "DNS lookup", path: "/diag/dig", title: "dig, against this node's resolvers or a server you name" },
  { value: "port", label: "Port check", path: "/diag/port", title: "Does a TCP port accept, does a UDP port answer" },
  { value: "dump", label: "Interfaces & routes", path: "/diag/dump", title: "Addresses, links, routes, rules and neighbours" },
  { value: "sockets", label: "Sockets", path: "/diag/sockets", title: "What listens and what is connected (ss)" },
  { value: "journal", label: "Journal", path: "/diag/journal", title: "Recent log lines of one of this node's units" },
  { value: "capture", label: "Packet capture", path: "/diag/capture", title: "tcpdump into a pcap you download" },
  { value: "bundle", label: "Support bundle", path: "/support/bundle", title: "One archive with versions, logs, configuration (secrets masked) and state" },
];

export const DIG_TYPES = ["A", "AAAA", "ANY", "CAA", "CNAME", "DNSKEY", "DS", "MX", "NAPTR", "NS", "PTR", "SOA", "SRV", "TXT"];
export const DUMP_KINDS = ["addr", "link", "route", "route6", "rule", "neigh", "sockets-summary"];
export const PRIORITIES = ["", "emerg", "alert", "crit", "err", "warning", "notice", "info", "debug"];

const hostLabel = /^[A-Za-z0-9_]([A-Za-z0-9_-]{0,61}[A-Za-z0-9_])?$/;
const ifaceRe = /^[A-Za-z0-9][A-Za-z0-9._@:-]{0,14}$/;
const filterRe = /^[A-Za-z0-9 .:/_\-()[\]!&|<>=+*%,]{0,256}$/;
const ipv4 = /^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/;

/** isIP accepts a dotted IPv4 or an IPv6 literal (no zone). */
export function isIP(s: string): boolean {
  const m = ipv4.exec(s);
  if (m) return m.slice(1).every((o) => Number(o) <= 255);
  return /^[0-9A-Fa-f:]+(%.+)?$/.test(s) && s.includes(":") && !s.includes("%") && s.split("::").length <= 2;
}

/** hostProblem says what is wrong with a host or address, "" when fine. */
export function hostProblem(s: string): string {
  s = s.trim();
  if (!s) return "Enter a host name or an IP address.";
  if (isIP(s)) return "";
  if (s.length > 253) return "That name is too long.";
  const name = s.replace(/\.$/, "");
  if (!name || !name.split(".").every((l) => hostLabel.test(l))) return "That is not a host name: use letters, digits, - and _ between dots, or an IP address.";
  return "";
}

export function ifaceProblem(s: string, allowAny = false): string {
  s = s.trim();
  if (allowAny && s === "any") return "";
  return ifaceRe.test(s) ? "" : "Give an interface name such as eth0" + (allowAny ? ", or any." : ".");
}

export function filterProblem(s: string): string {
  if (!filterRe.test(s)) return "Allowed: letters, digits, space and . : / _ - ( ) [ ] ! & | < > = + * % ,";
  return s.trim().startsWith("-") ? "A filter cannot start with -." : "";
}

function int(s: string): number | undefined {
  const t = s.trim();
  return /^\d+$/.test(t) ? Number(t) : undefined;
}

function range(name: string, s: string, lo: number, hi: number): string {
  if (!s.trim()) return "";
  const n = int(s);
  return n === undefined || n < lo || n > hi ? `${name} must be ${lo} to ${hi}.` : "";
}

/** The forms' text state; empty strings mean "the server's default". */
export interface DiagForms {
  host: string;
  count: string;
  size: string;
  iface: string;
  family: string;
  mode: string;
  method: string;
  hops: string;
  name: string;
  digType: string;
  server: string;
  serverPort: string;
  tcp: boolean;
  short: boolean;
  port: string;
  proto: string;
  payload: string;
  what: string;
  sockProto: string;
  listening: boolean;
  process: boolean;
  sockPort: string;
  unit: string;
  lines: string;
  sinceMin: string;
  priority: string;
  grep: string;
  filter: string;
  duration: string;
  packets: string;
  maxMB: string;
  snap: string;
  note: string;
  journalLines: string;
  noJournal: boolean;
  bundleMB: string;
}

export const EMPTY_FORMS: DiagForms = {
  host: "", count: "", size: "", iface: "", family: "", mode: "traceroute", method: "udp", hops: "", name: "", digType: "A", server: "",
  serverPort: "", tcp: false, short: false, port: "", proto: "tcp", payload: "", what: "addr", sockProto: "all", listening: true, process: true,
  sockPort: "", unit: "", lines: "", sinceMin: "", priority: "", grep: "", filter: "", duration: "", packets: "", maxMB: "", snap: "", note: "",
  journalLines: "", noJournal: false, bundleMB: "",
};

function prune<T extends Record<string, unknown>>(o: T): T {
  for (const k of Object.keys(o)) if (o[k] === undefined || o[k] === "" || o[k] === false) delete o[k];
  return o;
}

function num(s: string): number | undefined {
  return s.trim() ? Number(s) : undefined;
}

/** request builds the body of a tool from the forms, or the first problem. */
export function request(tool: DiagTool, f: DiagForms): { body?: Record<string, unknown>; problem?: string } {
  const bad = (p: string) => (p ? { problem: p } : null);
  switch (tool) {
    case "ping":
      return (
        bad(hostProblem(f.host)) ||
        bad(range("Count", f.count, 1, 20)) ||
        bad(range("Size", f.size, 0, 1472)) ||
        bad(f.iface.trim() ? ifaceProblem(f.iface) : "") || {
          body: prune({ host: f.host.trim(), count: num(f.count), size: num(f.size), iface: f.iface.trim(), family: num(f.family) }),
        }
      );
    case "traceroute":
      return (
        bad(hostProblem(f.host)) ||
        bad(range("Hops", f.hops, 1, 30)) || {
          body: prune({
            host: f.host.trim(),
            mode: f.mode === "mtr" ? "mtr" : "",
            method: f.mode === "traceroute" && f.method !== "udp" ? f.method : "",
            max_hops: num(f.hops),
            family: num(f.family),
          }),
        }
      );
    case "dig":
      return (
        bad(f.digType === "PTR" ? (isIP(f.name.trim()) ? "" : "A PTR lookup takes an IP address.") : hostProblem(f.name)) ||
        bad(f.server.trim() && !isIP(f.server.trim()) ? "The server is an IP address." : "") ||
        bad(range("Port", f.serverPort, 1, 65535)) || {
          body: prune({ name: f.name.trim(), type: f.digType, server: f.server.trim(), port: num(f.serverPort), tcp: f.tcp, short: f.short }),
        }
      );
    case "port":
      return (
        bad(hostProblem(f.host)) ||
        bad(f.port.trim() ? range("Port", f.port, 1, 65535) : "Enter a port.") ||
        bad(f.payload.trim() && (f.proto !== "udp" || !/^([0-9a-fA-F]{2}){1,64}$/.test(f.payload.trim())) ? "The payload is hex (UDP only), up to 64 bytes." : "") || {
          body: prune({ host: f.host.trim(), port: Number(f.port), proto: f.proto === "udp" ? "udp" : "", payload_hex: f.payload.trim() }),
        }
      );
    case "dump":
      return bad(f.iface.trim() ? ifaceProblem(f.iface) : "") || { body: prune({ what: f.what, iface: f.iface.trim() }) };
    case "sockets":
      return (
        bad(range("Port", f.sockPort, 1, 65535)) || {
          body: prune({ proto: f.sockProto === "all" ? "" : f.sockProto, listening: f.listening, process: f.process, port: num(f.sockPort) }),
        }
      );
    case "journal":
      return (
        bad(f.unit ? "" : "Pick a unit.") ||
        bad(range("Lines", f.lines, 1, 2000)) ||
        bad(range("Minutes", f.sinceMin, 0, 10080)) ||
        bad(f.grep && !/^[A-Za-z0-9 .:/_@=,-]{1,128}$/.test(f.grep) ? "The pattern may use letters, digits and . : / _ @ = , - space." : "") || {
          body: prune({ unit: f.unit, lines: num(f.lines), since_min: num(f.sinceMin), priority: f.priority, grep: f.grep }),
        }
      );
    case "capture":
      return (
        bad(ifaceProblem(f.iface, true)) ||
        bad(filterProblem(f.filter)) ||
        bad(range("Duration", f.duration, 1, 120)) ||
        bad(range("Packets", f.packets, 1, 200000)) ||
        bad(range("Size limit", f.maxMB, 1, 64)) ||
        bad(range("Snap length", f.snap, 64, 65535)) || {
          body: prune({
            iface: f.iface.trim(),
            filter: f.filter.trim(),
            duration_sec: num(f.duration),
            max_packets: num(f.packets),
            max_bytes: f.maxMB.trim() ? Number(f.maxMB) * (1 << 20) : undefined,
            snap_len: num(f.snap),
            note: f.note.trim(),
          }),
        }
      );
    case "bundle":
      return (
        bad(range("Journal lines", f.journalLines, 50, 5000)) ||
        bad(range("Size cap", f.bundleMB, 4, 256)) || {
          body: prune({ journal_lines: num(f.journalLines), no_journal: f.noJournal, max_mb: num(f.bundleMB), note: f.note.trim() }),
        }
      );
  }
}

export function jobDone(state: string): boolean {
  return ["succeeded", "failed", "reverted", "canceled"].includes(state);
}

/** jobWords is the one line about a job. */
export function jobWords(j: DiagJob): string {
  switch (j.state) {
    case "queued":
      return "Queued: the node's agent starts it within seconds.";
    case "running":
      return j.step ? `Running: ${j.step}.` : "Running.";
    case "succeeded":
      return "Done.";
    case "failed":
      return j.error ? `Failed: ${j.error}` : "Failed.";
    case "canceled":
      return "Canceled.";
    default:
      return j.state;
  }
}

/** outputOf is the text a tool job produced. */
export function outputOf(j: DiagJob): string {
  const r = j.result ?? {};
  return typeof r.output === "string" ? r.output : "";
}

export function commandOf(j: DiagJob): string {
  const c = j.result?.command;
  return Array.isArray(c) ? c.join(" ") : "";
}

/** safeName makes a download file name from a job. */
export function safeName(j: DiagJob, ext: string): string {
  return `${j.kind.replace(/[^a-z0-9]+/gi, "-")}-${j.job_id}.${ext}`;
}

export function fmtSize(n: number | undefined): string {
  if (n === undefined || !Number.isFinite(n)) return "";
  if (n < 1024) return `${n} B`;
  if (n < 1 << 20) return `${(n / 1024).toFixed(1)} KiB`;
  return `${(n / (1 << 20)).toFixed(1)} MiB`;
}

/** kindLabel is a short name for a job kind. */
export function kindLabel(kind: string): string {
  const k = kind.replace(/^diag\./, "");
  return k === "support.bundle" ? "bundle" : k;
}

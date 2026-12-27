// The Diagnostics panel: ping, traceroute, DNS lookup, port check, interface and route dumps,
// sockets, journal reads, a packet capture and the support bundle of ONE node. It talks to the
// node's /diag/* and /support/bundle through a DiagClient, so the product pages use their own API
// and EasyManager points the same panel at any node (its forwarders). Every run is a root job on
// the node; the panel follows the job until it is done.
import { useEffect, useState, type ReactNode } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Copy, Download, Play, Trash2 } from "lucide-react";
import { toast } from "sonner";
import { SystemTabStack } from "@/components/system/SystemTabStack";
import { Badge, Button, Callout, Card, CardHeader, Confirm, Empty, ErrorBox, Field, Input, Segmented, Select, Spinner, Switch, Table, Td, Th } from "@/components/ui";
import {
  DIG_TYPES,
  DUMP_KINDS,
  EMPTY_FORMS,
  PRIORITIES,
  TOOLS,
  commandOf,
  fmtSize,
  jobDone,
  jobWords,
  kindLabel,
  outputOf,
  request,
  safeName,
  type DiagForms,
  type DiagJob,
  type DiagTool,
} from "@/lib/diag";

/** DiagClient is how the panel reaches one node's diagnostics. */
export interface DiagClient {
  /** call sends a request to the node's API (paths like /diag/ping) and returns the JSON answer. */
  call: (method: "GET" | "POST" | "DELETE", path: string, body?: unknown) => Promise<unknown>;
  /** href is the URL a download link points at, for an API path such as /diag/captures/ID. */
  href: (path: string) => string;
  /** scope keeps the panel's queries apart (one per node). */
  scope: string;
}

interface Catalog {
  product: string;
  units: string[];
  tools: string[];
  limits: { dig_types?: string[]; captures_kept?: number; bundles_kept?: number; capture_seconds_max?: number };
}

const tone = (s: string) => (s === "succeeded" ? "ok" : s === "failed" ? "err" : s === "canceled" ? "warn" : "info");

function Text({ label, value, set, placeholder, hint, error }: { label: string; value: string; set: (v: string) => void; placeholder?: string; hint?: ReactNode; error?: string }) {
  return (
    <Field label={label} hint={hint} error={error}>
      <Input value={value} onChange={(e) => set(e.target.value)} placeholder={placeholder} aria-invalid={!!error} />
    </Field>
  );
}

function Pick({ label, value, set, options, hint }: { label: string; value: string; set: (v: string) => void; options: { value: string; label: string }[]; hint?: ReactNode }) {
  return (
    <Field label={label} hint={hint}>
      <Select value={value} onChange={(e) => set(e.target.value)}>
        {options.map((o) => (
          <option key={o.value} value={o.value}>
            {o.label}
          </option>
        ))}
      </Select>
    </Field>
  );
}

function Check({ label, value, set }: { label: string; value: boolean; set: (v: boolean) => void }) {
  return (
    <label className="flex items-center gap-2 pt-5 text-[13px]">
      <Switch checked={value} onCheckedChange={set} label={label} />
      {label}
    </label>
  );
}

function download(href: string, name: string) {
  const a = document.createElement("a");
  a.href = href;
  a.download = name;
  a.rel = "noopener";
  document.body.appendChild(a);
  a.click();
  a.remove();
}

/** Output shows what a tool printed. */
function Output({ job }: { job: DiagJob }) {
  const text = outputOf(job);
  const cmd = commandOf(job);
  return (
    <div className="mt-3">
      {cmd && <p className="mb-1 break-all font-mono text-xs text-fg-muted">$ {cmd}</p>}
      <pre className="max-h-96 overflow-auto rounded-md border border-line bg-surface-2 p-3 font-mono text-xs leading-relaxed whitespace-pre-wrap break-words">{text || "(no output)"}</pre>
      <div className="mt-2 flex flex-wrap items-center gap-2 text-xs text-fg-muted">
        {typeof job.result?.exit_code === "number" && <span>Exit code {String(job.result.exit_code)}</span>}
        {job.result?.truncated === true && <Badge tone="warn">Output cut at the limit</Badge>}
        <Button
          size="sm"
          onClick={() => void navigator.clipboard?.writeText(text).then(() => toast.success("Copied"))}
          disabled={!text}
        >
          <Copy className="size-3.5" /> Copy
        </Button>
        <Button size="sm" onClick={() => download("data:text/plain;charset=utf-8," + encodeURIComponent(text), safeName(job, "txt"))} disabled={!text}>
          <Download className="size-3.5" /> Save
        </Button>
      </div>
    </div>
  );
}

/** FileResult is a finished capture or bundle: facts, download and delete. */
function FileResult({ job, client, onGone }: { job: DiagJob; client: DiagClient; onGone: () => void }) {
  const isCap = job.kind === "diag.capture";
  const path = (isCap ? "/diag/captures/" : "/support/bundle/") + job.job_id;
  const r = job.result ?? {};
  const [ask, setAsk] = useState(false);
  const del = useMutation({
    mutationFn: () => client.call("DELETE", path),
    onSuccess: () => {
      setAsk(false);
      toast.success("Deleted from the node");
      onGone();
    },
  });
  const man = r.manifest as { entries?: { name: string; error?: string }[]; skipped?: string[]; cap_bytes?: number } | undefined;
  const problems = (man?.entries ?? []).filter((e) => e.error);
  return (
    <div className="mt-3 space-y-3 text-[13px]">
      <div className="flex flex-wrap items-center gap-x-4 gap-y-1">
        <span>{isCap ? "Capture" : "Bundle"}: {fmtSize(r.bytes as number)}</span>
        {isCap && <span>Stopped by {String(r.stopped_by)}</span>}
        {!isCap && <span>{r.complete ? "Complete" : "Cut at the size cap"}</span>}
        <span className="font-mono text-xs text-fg-muted" title="SHA-256">{String(r.sha256 ?? "").slice(0, 16)}</span>
      </div>
      {!isCap && man && (
        <p className="text-xs text-fg-muted">
          {man.entries?.length ?? 0} members{problems.length ? `, ${problems.length} could not be collected` : ""}
          {man.skipped?.length ? `, ${man.skipped.length} left out at the size cap` : ""}. The manifest is the last member of the archive.
        </p>
      )}
      <div className="flex flex-wrap gap-2">
        <Button variant="primary" onClick={() => download(client.href(path), safeName(job, isCap ? "pcap" : "tar.gz"))}>
          <Download className="size-3.5" /> Download {isCap ? "pcap" : "bundle"}
        </Button>
        <Button onClick={() => setAsk(true)}>
          <Trash2 className="size-3.5" /> Delete from the node
        </Button>
      </div>
      <ErrorBox error={del.error} />
      <Confirm
        open={ask}
        onOpenChange={setAsk}
        title={`Delete this ${isCap ? "capture" : "bundle"} from the node?`}
        confirmLabel="Delete"
        danger
        loading={del.isPending}
        onConfirm={() => del.mutate()}
      >
        The file is removed on the node. A copy you downloaded stays with you.
      </Confirm>
    </div>
  );
}

const CAPTURE_WARN =
  "A capture holds the traffic it saw, including subscriber identities and signalling. Capture as little as you need (a filter, a short time), download it, then delete it from the node. Every start and every download is in the audit log.";

/** DiagnosticsPanel is the whole panel for one node. */
export function DiagnosticsPanel({ client, canRun = true }: { client: DiagClient; canRun?: boolean }) {
  const qc = useQueryClient();
  const [tool, setTool] = useState<DiagTool>("ping");
  const [f, setF] = useState<DiagForms>(EMPTY_FORMS);
  const set = <K extends keyof DiagForms>(k: K) => (v: DiagForms[K]) => setF((x) => ({ ...x, [k]: v }));
  const [job, setJob] = useState<DiagJob>();
  const [problem, setProblem] = useState("");
  const cat = useQuery({ queryKey: [client.scope, "diag-catalog"], queryFn: () => client.call("GET", "/diag") as Promise<Catalog> });
  const units = cat.data?.units ?? [];
  const types = cat.data?.limits.dig_types ?? DIG_TYPES;
  useEffect(() => {
    setJob(undefined);
    setProblem("");
  }, [tool, client.scope]);
  useEffect(() => {
    if (!f.unit && units.length) setF((x) => ({ ...x, unit: units[0] }));
  }, [units, f.unit]);

  const recent = useQuery({
    queryKey: [client.scope, "diag-jobs"],
    queryFn: () => client.call("GET", "/diag/jobs") as Promise<DiagJob[]>,
    refetchInterval: 5_000,
  });
  const follow = useQuery({
    queryKey: [client.scope, "diag-job", job?.job_id],
    enabled: !!job && !jobDone(job.state),
    queryFn: () => client.call("GET", "/diag/jobs/" + job!.job_id) as Promise<DiagJob>,
    refetchInterval: 1_500,
  });
  const cur = follow.data && follow.data.job_id === job?.job_id ? follow.data : job;
  const done = !!cur && jobDone(cur.state);
  useEffect(() => {
    if (done) void qc.invalidateQueries({ queryKey: [client.scope, "diag-jobs"] });
  }, [done, qc, client.scope]);

  const meta = TOOLS.find((t) => t.value === tool)!;
  const run = useMutation({
    mutationFn: async () => {
      const r = request(tool, f);
      if (!r.body) throw new Error(r.problem);
      return (await client.call("POST", meta.path, r.body)) as DiagJob;
    },
    onSuccess: (j) => {
      setProblem("");
      setJob(j);
    },
    onError: () => setJob(undefined),
  });
  const preview = request(tool, f);
  const busy = run.isPending || (!!cur && !done);

  return (
    <SystemTabStack>
      <Card>
        <CardHeader
          title="Diagnostics"
          description="Run a tool on this node and read its answer here. Each run is a short root job with fixed limits (time, output, packets); nothing you type reaches a shell."
        />
        <div className="space-y-4 p-4">
          <div className="flex justify-center">
            <Segmented value={tool} onChange={setTool} options={TOOLS.map((t) => ({ value: t.value, label: t.label, title: t.title }))} />
          </div>
          {tool === "capture" && <Callout tone="warn" title="A capture holds subscriber traffic">{CAPTURE_WARN}</Callout>}
          <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
            {(tool === "ping" || tool === "traceroute" || tool === "port") && (
              <Text label="Host" value={f.host} set={set("host")} placeholder="10.0.0.1 or example.org" />
            )}
            {tool === "ping" && (
              <>
                <Text label="Count" value={f.count} set={set("count")} placeholder="4" hint="1 to 20" />
                <Text label="Payload bytes" value={f.size} set={set("size")} placeholder="56" hint="0 to 1472" />
                <Text label="From interface" value={f.iface} set={set("iface")} placeholder="any" />
                <Pick label="Family" value={f.family} set={set("family")} options={[{ value: "", label: "Either" }, { value: "4", label: "IPv4" }, { value: "6", label: "IPv6" }]} />
              </>
            )}
            {tool === "traceroute" && (
              <>
                <Pick label="Program" value={f.mode} set={set("mode")} options={[{ value: "traceroute", label: "traceroute" }, { value: "mtr", label: "mtr (report)" }]} />
                {f.mode === "traceroute" && (
                  <Pick label="Probe" value={f.method} set={set("method")} options={[{ value: "udp", label: "UDP" }, { value: "icmp", label: "ICMP" }, { value: "tcp", label: "TCP" }]} />
                )}
                <Text label="Hops" value={f.hops} set={set("hops")} placeholder="20" hint="1 to 30" />
                <Pick label="Family" value={f.family} set={set("family")} options={[{ value: "", label: "Either" }, { value: "4", label: "IPv4" }, { value: "6", label: "IPv6" }]} />
              </>
            )}
            {tool === "dig" && (
              <>
                <Text label={f.digType === "PTR" ? "IP address" : "Name"} value={f.name} set={set("name")} placeholder="ims.example.org" />
                <Pick label="Record type" value={f.digType} set={set("digType")} options={types.map((t) => ({ value: t, label: t }))} />
                <Text label="Server" value={f.server} set={set("server")} placeholder="this node's resolvers" hint="An IP address" />
                <Text label="Server port" value={f.serverPort} set={set("serverPort")} placeholder="53" />
                <Check label="Over TCP" value={f.tcp} set={set("tcp")} />
                <Check label="Short answer" value={f.short} set={set("short")} />
              </>
            )}
            {tool === "port" && (
              <>
                <Text label="Port" value={f.port} set={set("port")} placeholder="5060" />
                <Pick label="Protocol" value={f.proto} set={set("proto")} options={[{ value: "tcp", label: "TCP" }, { value: "udp", label: "UDP" }]} />
                {f.proto === "udp" && <Text label="Payload (hex)" value={f.payload} set={set("payload")} placeholder="one zero byte" hint="Up to 64 bytes" />}
              </>
            )}
            {tool === "dump" && (
              <>
                <Pick label="What" value={f.what} set={set("what")} options={DUMP_KINDS.map((k) => ({ value: k, label: k }))} />
                <Text label="Interface" value={f.iface} set={set("iface")} placeholder="all" />
              </>
            )}
            {tool === "sockets" && (
              <>
                <Pick label="Protocol" value={f.sockProto} set={set("sockProto")} options={["all", "tcp", "udp", "sctp", "unix", "raw"].map((v) => ({ value: v, label: v }))} />
                <Text label="Port" value={f.sockPort} set={set("sockPort")} placeholder="any" />
                <Check label="Listening only" value={f.listening} set={set("listening")} />
                <Check label="Show the process" value={f.process} set={set("process")} />
              </>
            )}
            {tool === "journal" && (
              <>
                <Pick label="Unit" value={f.unit} set={set("unit")} options={[...units, "kernel"].map((u) => ({ value: u, label: u }))} />
                <Text label="Lines" value={f.lines} set={set("lines")} placeholder="200" hint="1 to 2000" />
                <Text label="Last minutes" value={f.sinceMin} set={set("sinceMin")} placeholder="all" />
                <Pick label="Priority and worse" value={f.priority} set={set("priority")} options={PRIORITIES.map((p) => ({ value: p, label: p || "any" }))} />
                <Text label="Contains" value={f.grep} set={set("grep")} placeholder="pattern" />
              </>
            )}
            {tool === "capture" && (
              <>
                <Text label="Interface" value={f.iface} set={set("iface")} placeholder="eth0 or any" />
                <Text label="Filter" value={f.filter} set={set("filter")} placeholder="udp port 5060" hint="A tcpdump filter" />
                <Text label="Seconds" value={f.duration} set={set("duration")} placeholder="30" hint={`1 to ${cat.data?.limits.capture_seconds_max ?? 120}`} />
                <Text label="Packets" value={f.packets} set={set("packets")} placeholder="10000" hint="Up to 200 000" />
                <Text label="Size limit (MiB)" value={f.maxMB} set={set("maxMB")} placeholder="16" hint="1 to 64" />
                <Text label="Bytes kept per packet" value={f.snap} set={set("snap")} placeholder="1600" hint="64 to 65535" />
                <Text label="Note" value={f.note} set={set("note")} placeholder="why" />
              </>
            )}
            {tool === "bundle" && (
              <>
                <Text label="Journal lines per unit" value={f.journalLines} set={set("journalLines")} placeholder="1000" hint="50 to 5000" />
                <Text label="Size cap (MiB)" value={f.bundleMB} set={set("bundleMB")} placeholder="32" hint="4 to 256" />
                <Check label="Leave the journals out" value={f.noJournal} set={set("noJournal")} />
                <Text label="Note" value={f.note} set={set("note")} placeholder="ticket or reason" />
              </>
            )}
          </div>
          {tool === "bundle" && (
            <p className="text-xs text-fg-muted">
              Versions, unit status, recent journals, the configuration files with secrets masked, the HA state, network state and disk use, in one tar.gz. A private key
              file is never included. The node keeps the newest {cat.data?.limits.bundles_kept ?? 3}.
            </p>
          )}
          <div className="flex flex-wrap items-center gap-3">
            <Button
              variant="primary"
              loading={busy}
              disabled={!canRun || busy}
              title={preview.problem}
              onClick={() => {
                const r = request(tool, f);
                if (!r.body) return setProblem(r.problem ?? "");
                setProblem("");
                run.mutate();
              }}
            >
              <Play className="size-3.5" /> {tool === "capture" ? "Start capture" : tool === "bundle" ? "Build bundle" : "Run"}
            </Button>
            {problem && <span className="text-sm text-err">{problem}</span>}
            {!canRun && <span className="text-xs text-fg-muted">You need the diag.run permission.</span>}
          </div>
          <ErrorBox error={run.error && !problem ? run.error : undefined} />
          {cur && (
            <div>
              <div className="flex flex-wrap items-center gap-2 text-[13px]">
                <Badge tone={tone(cur.state)}>{cur.state}</Badge>
                <span className="min-w-0 break-words">{jobWords(cur)}</span>
                {!done && <Spinner />}
              </div>
              {done && cur.state === "succeeded" && (cur.kind === "diag.capture" || cur.kind === "support.bundle") && (
                <FileResult job={cur} client={client} onGone={() => setJob(undefined)} />
              )}
              {done && cur.state === "succeeded" && cur.kind !== "diag.capture" && cur.kind !== "support.bundle" && <Output job={cur} />}
              {done && cur.state === "failed" && cur.kind !== "diag.capture" && outputOf(cur) && <Output job={cur} />}
            </div>
          )}
        </div>
      </Card>
      <Card>
        <CardHeader title="Recent runs" description="Every diagnostics job of this node, newest first. A capture or bundle stays for download until it is deleted or a newer one pushes it out." />
        {recent.isError && <ErrorBox error={recent.error} className="m-4" />}
        {recent.data && recent.data.length === 0 && <Empty title="Nothing run yet" />}
        {recent.data && recent.data.length > 0 && (
          <Table>
            <thead>
              <tr>
                <Th>When</Th>
                <Th>Tool</Th>
                <Th>By</Th>
                <Th>State</Th>
                <Th>{" "}</Th>
              </tr>
            </thead>
            <tbody>
              {recent.data.map((j) => (
                <tr key={j.job_id}>
                  <Td>{new Date(j.created).toLocaleString()}</Td>
                  <Td>{kindLabel(j.kind)}</Td>
                  <Td>{j.actor?.id ?? ""}</Td>
                  <Td>
                    <Badge tone={tone(j.state)}>{j.state}</Badge>
                  </Td>
                  <Td>
                    <Button size="sm" onClick={() => setJob(j)}>
                      Show
                    </Button>
                  </Td>
                </tr>
              ))}
            </tbody>
          </Table>
        )}
      </Card>
    </SystemTabStack>
  );
}

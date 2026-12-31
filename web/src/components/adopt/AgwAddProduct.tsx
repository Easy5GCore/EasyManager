// Add Product: Wi-Fi Gateway. EasyManager claims each gateway node (owner code or owner preseed), then runs the
// setup job through the nodes' management APIs: kit ref, site settings, pairing and the core's TWAG hook. Nothing
// here uses SSH; the owner-code command is only how the operator reads the code.
import { useState } from "react";
import { Link } from "@tanstack/react-router";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { ArrowRight, CheckCircle2, ChevronDown, ChevronRight, Copy, KeyRound, Play, RefreshCw, Undo2, Wifi } from "lucide-react";
import { api, errorMessage, unwrap } from "@/lib/api";
import type { FleetViewLike } from "@/lib/fleet";
import { ownershipOf } from "@/lib/ownership";
import { ACCESS_MODES } from "@/lib/agwdata";
import {
  AGW_COMMON_KEYS, AGW_NODE_KEYS, AGW_OWNER_PREFIX, OWNER_CODE_COMMAND, agwCodeProblem, buildAgwSetup, claimState, emptyForm, installCommand, letters, validateAgw,
  type AgwForm, type NodeLetter, type SiteKey,
} from "@/lib/agwsetup";
import { fmtTime } from "@/lib/utils";
import { Badge, Button, Callout, Card, CardHeader, Confirm, ErrorBox, Field, Input, Select, Switch } from "@/components/ui";
import { clusterKey } from "@/components/cluster/useCluster";
import { JobSteps, JobSummary, useJob } from "@/components/config/JobProgress";

const area = "mono min-h-16 w-full rounded-md border border-line bg-surface px-3 py-2 text-[12.5px] focus:outline-none focus:ring-2 focus:ring-accent/40";

function copy(text: string) {
  void navigator.clipboard?.writeText(text).then(() => toast.success("Copied"));
}

/** AgwAddProduct is the Add Product: Wi-Fi Gateway card. */
export function AgwAddProduct({ v, canWrite }: { v: FleetViewLike; canWrite: boolean }) {
  const own = ownershipOf(v, "agw");
  const coreOwned = ownershipOf(v, "core")?.state === "owned";
  const [form, setForm] = useState<AgwForm>(() => emptyForm(coreOwned));
  const [open, setOpen] = useState(own?.state !== "owned");
  const [jobId, setJobId] = useState<number | undefined>();
  const owned = (l: NodeLetter) => !!own?.nodes?.find((n) => n.letter === l)?.owned;
  const anyOwned = owned("a") || owned("b");
  const setCommon = (k: string, val: string) => setForm((f) => ({ ...f, common: { ...f.common, [k]: val } }));
  const setNode = (l: NodeLetter, k: string, val: string) => setForm((f) => ({ ...f, nodes: { ...f.nodes, [l]: { ...f.nodes[l], [k]: val } } }));
  const setPair = (l: NodeLetter, k: string, val: string) => setForm((f) => ({ ...f, pair: { ...f.pair, [l]: { ...f.pair[l], [k]: val } } }));
  const ls = letters(form);
  const allOwned = ls.every(owned);
  const problems = validateAgw(form);

  const run = useMutation({
    mutationFn: () => unwrap(api.POST("/cluster/pairs/agw/setup", { body: buildAgwSetup(form) as never })),
    onSuccess: (r) => {
      setJobId(r.job_id);
      toast.success("Wi-Fi gateway setup started");
    },
  });
  const job = useJob(jobId);

  // Owned already: a summary, until the operator opens the wizard (to claim a missing second node or set up again).
  const summary = own?.state === "owned" && !open;
  return (
    <Card data-own="agw" data-part="agw-add-product">
      <CardHeader
        title={
          <span className="flex flex-wrap items-center gap-2">
            <Wifi className="size-4 text-accent" aria-hidden /> Add Product: Wi-Fi Gateway
            <Badge tone={own?.state === "owned" ? "ok" : own?.state === "partly_owned" ? "warn" : "neutral"}>Ownership: {own?.label ?? "Not Owned"}</Badge>
          </span>
        }
        description="EasyAGW is the Hotspot 2.0 trusted Wi-Fi gateway (one node, or a pair). EasyManager claims each node, then sets it up through its management API."
        actions={
          <>
            {own?.state === "owned" && (
              <Link to="/c/agw">
                <Button size="sm" variant="primary">
                  Open Wi-Fi Gateway <ArrowRight className="size-3.5" />
                </Button>
              </Link>
            )}
            {anyOwned && (
              <Button size="sm" onClick={() => setOpen((x) => !x)}>
                {open ? <ChevronDown className="size-3.5" /> : <ChevronRight className="size-3.5" />} {open ? "Collapse" : "Show Setup"}
              </Button>
            )}
          </>
        }
      />
      {summary && (
        <div className="space-y-2 px-4 py-4 text-[13px]">
          <p className="flex items-center gap-2">
            <CheckCircle2 className="size-4 text-ok" aria-hidden /> EasyManager owns the Wi-Fi gateway. Open it to configure access points, SSIDs and sessions.
          </p>
          {!(owned("a") && owned("b")) && <p className="text-fg-muted">One node is claimed. Show Setup to claim the second node.</p>}
        </div>
      )}
      {!summary && (
        <div className="divide-y divide-line/70">
          <Section n={1} title="Hosts" hint="Claim each gateway node. Two nodes make an active and standby pair.">
            <div className="flex items-center gap-3 text-[13px]">
              <Switch checked={form.two} onCheckedChange={(x) => setForm((f) => ({ ...f, two: x }))} label="Two nodes (a pair)" />
              <span>{form.two ? "Two Nodes: Node A and Node B (a pair)" : "One Node: Node A"}</span>
            </div>
            <div className="space-y-3">
              {ls.map((l) => (
                <NodeClaim key={l} l={l} v={v} canWrite={canWrite} form={form} owned={owned(l)} />
              ))}
            </div>
          </Section>

          <Section n={2} title="Site Settings" hint="Written to every node's site file through its management API. The common settings are the same on both nodes.">
            <Group title="Common Settings">
              {AGW_COMMON_KEYS.map((k) =>
                k.key === "ACCESS_MODE" ? (
                  <Field key={k.key} label={k.label} hint={k.hint}>
                    <Select className="w-full" value={form.common.ACCESS_MODE ?? "auth_only"} onChange={(e) => setCommon("ACCESS_MODE", e.target.value)}>
                      {k.choices!.map((c) => <option key={c.value} value={c.value}>{c.label}</option>)}
                    </Select>
                    <ul className="mt-1 space-y-0.5 text-xs text-fg-subtle">
                      {ACCESS_MODES.map((m) => <li key={m.value}><span className="font-medium text-fg-muted">{m.label}:</span> {m.hint}</li>)}
                    </ul>
                  </Field>
                ) : (
                  <KeyField key={k.key} k={k} value={form.common[k.key] ?? ""} onChange={(x) => setCommon(k.key, x)} />
                ),
              )}
            </Group>
            {ls.map((l) => (
              <Group key={l} title={`Node ${l.toUpperCase()} Settings`}>
                {AGW_NODE_KEYS.map((k) => (
                  <KeyField
                    key={k.key}
                    k={k.key === "NODE_NAME" && l === "b" ? { ...k, placeholder: "EASYAGW-00101-B" } : k}
                    value={form.nodes[l][k.key] ?? ""}
                    onChange={(x) => setNode(l, k.key, x)}
                  />
                ))}
              </Group>
            ))}
          </Section>

          <Section n={3} title="Kit" hint="Which EasyAGW build the nodes run. Optional: empty keeps the kit each node has.">
            <div className="grid gap-3 sm:grid-cols-2">
              <Field label="Git Ref" hint="A tag or a branch of github.com/Easy5GCore/EasyAGW, for example a release tag. The nodes build and install it before the settings are written.">
                <Input className="mono" placeholder="v0.1.0" value={form.ref} onChange={(e) => setForm((f) => ({ ...f, ref: e.target.value }))} />
              </Field>
              <Field label="Expected Commit" hint="Optional. The full 40-character commit the ref must resolve to; the setup stops if it does not. Protects against a moved branch.">
                <Input className="mono" placeholder="40 hex characters" value={form.commit} onChange={(e) => setForm((f) => ({ ...f, commit: e.target.value }))} />
              </Field>
            </div>
          </Section>

          {form.two && (
            <Section n={4} title="Pair" hint="How the two nodes become an active and standby pair. The pair link is a private WireGuard tunnel between them.">
              <div className="grid gap-4 lg:grid-cols-2">
                {(["a", "b"] as const).map((l) => (
                  <Group key={l} title={`Node ${l.toUpperCase()} Pair Settings`}>
                    <Field label="Loopback" hint="The node's own /32 announced into OSPF. Normally the same as its Node Loopback above.">
                      <Input className="mono" placeholder={l === "a" ? "203.0.113.52" : "203.0.113.53"} value={form.pair[l].loopback} onChange={(e) => setPair(l, "loopback", e.target.value)} />
                    </Field>
                    <Field label="Pair Link Address" hint="A /32 of its own on the pair link, never announced. Must differ from every other address here.">
                      <Input className="mono" placeholder={l === "a" ? "10.10.0.1" : "10.10.0.2"} value={form.pair[l].link_ip} onChange={(e) => setPair(l, "link_ip", e.target.value)} />
                    </Field>
                    <Field label="Upstream Router ID" hint="The OSPF router ID of the upstream router the node's controller must reach before it takes the service address.">
                      <Input className="mono" placeholder="192.0.2.1" value={form.pair[l].upstream_rid} onChange={(e) => setPair(l, "upstream_rid", e.target.value)} />
                    </Field>
                    <Field label="WireGuard Port" hint="The UDP port of the pair link. Default 51820.">
                      <Input className="mono" placeholder="51820" value={form.pair[l].wg_port} onChange={(e) => setPair(l, "wg_port", e.target.value)} />
                    </Field>
                  </Group>
                ))}
              </div>
            </Section>
          )}

          <Section n={form.two ? 5 : 4} title="Packet Core" hint="The core must accept the gateway's S2a addresses before sessions can start.">
            <label className="flex items-start gap-3 text-[13px]">
              <Switch checked={form.core} onCheckedChange={(x) => setForm((f) => ({ ...f, core: x }))} disabled={!coreOwned} label="Add the gateway's S2a addresses to the core's TWAG" />
              <span>
                Add the Gateway's S2a Addresses to the Core's TWAG
                <span className="block text-xs text-fg-subtle">
                  {coreOwned
                    ? "EasyManager owns the core: it adds the nodes' S2a sources and switches the core's TWAG side on through the core's plan (preview, then deploy)."
                    : "Needs the packet core owned by EasyManager (claim it above). Otherwise add the addresses on the core's TWAG page yourself."}
                </span>
              </span>
            </label>
            {form.core && (
              <label className="flex items-start gap-3 text-[13px]">
                <Switch checked={form.acknowledge} onCheckedChange={(x) => setForm((f) => ({ ...f, acknowledge: x }))} label="Acknowledge the core's risks" />
                <span>
                  Acknowledge the Core's Risks
                  <span className="block text-xs text-fg-subtle">
                    The core's plan deploys: its preview may restart the SMF or change routes, which can drop live sessions for a moment. Without this the setup stops at the preview.
                  </span>
                </span>
              </label>
            )}
          </Section>

          <Section n={form.two ? 6 : 5} title="Run" hint="Checks the nodes, brings the kit to the ref, writes the settings, applies and confirms, waits for the daemon, pairs, then the core step.">
            {!allOwned && <Callout tone="warn">Claim {ls.length === 2 ? "both nodes" : "Node A"} in step 1 first: the setup works only on nodes EasyManager owns.</Callout>}
            {problems.length > 0 && (
              <ul className="list-disc space-y-0.5 pl-5 text-[13px] text-err" data-part="agw-problems">
                {problems.map((p) => <li key={p}>{p}</li>)}
              </ul>
            )}
            <ErrorBox error={run.error ? errorMessage(run.error) : undefined} />
            <div className="flex justify-end">
              <Button variant="primary" loading={run.isPending} disabled={!canWrite || !allOwned || problems.length > 0 || (!!jobId && !job.data?.finished_at)} onClick={() => run.mutate()}>
                <Play className="size-4" /> Set Up the Wi-Fi Gateway
              </Button>
            </div>
            {job.data && (
              <div className="space-y-3 rounded-md border border-line px-3 py-3" data-part="agw-job">
                <JobSummary job={job.data} />
                <JobSteps job={job.data} />
                {job.data.status === "succeeded" && (
                  <Callout tone="ok" title="The Wi-Fi Gateway Is Set Up">
                    <Link to="/c/agw" className="text-accent hover:underline">Open Wi-Fi Gateway</Link>
                  </Callout>
                )}
                {jobId && (
                  <Link to="/jobs/$id" params={{ id: String(jobId) }} className="text-[12px] text-accent hover:underline">Job #{jobId}</Link>
                )}
              </div>
            )}
          </Section>
        </div>
      )}
    </Card>
  );
}

function Section({ n, title, hint, children }: { n: number; title: string; hint: string; children: React.ReactNode }) {
  return (
    <section className="space-y-3 px-4 py-4">
      <div>
        <h4 className="text-[13px] font-semibold">Step {n}: {title}</h4>
        <p className="text-xs text-fg-muted">{hint}</p>
      </div>
      {children}
    </section>
  );
}

function Group({ title, children }: { title: string; children: React.ReactNode }) {
  return (
    <div className="space-y-3 rounded-md border border-line px-3 py-3">
      <p className="text-[12.5px] font-medium">{title}</p>
      <div className="grid gap-3 sm:grid-cols-2">{children}</div>
    </div>
  );
}

function KeyField({ k, value, onChange }: { k: SiteKey; value: string; onChange: (v: string) => void }) {
  if (k.kind === "choice")
    return (
      <Field label={k.label} hint={k.hint}>
        <Select className="w-full" value={value} onChange={(e) => onChange(e.target.value)}>
          {k.choices!.map((c) => <option key={c.value} value={c.value}>{c.label}</option>)}
        </Select>
      </Field>
    );
  return (
    <Field label={k.label + (k.must ? " *" : "")} hint={k.hint}>
      <Input
        className="mono"
        type={k.kind === "password" ? "password" : "text"}
        autoComplete="off"
        spellCheck={false}
        placeholder={k.placeholder}
        value={value}
        onChange={(e) => onChange(e.target.value)}
      />
    </Field>
  );
}

/** NodeClaim is one node's claim: owner code, or a preseed for a node not installed yet. */
function NodeClaim({ l, v, canWrite, form, owned }: { l: NodeLetter; v: FleetViewLike; canWrite: boolean; form: AgwForm; owned: boolean }) {
  const qc = useQueryClient();
  const nd = ownershipOf(v, "agw")?.nodes?.find((n) => n.letter === l);
  const [mode, setMode] = useState<"code" | "preseed">("code");
  const [code, setCode] = useState("");
  const [askRelease, setAsk] = useState(false);
  const refresh = () => void qc.invalidateQueries({ queryKey: clusterKey });
  const address = (form.nodes[l].MGMT_IP ?? "").trim();
  const [made, setMade] = useState<{ answers: unknown; url: string; not_after: string } | null>(null);
  const claim = useMutation({
    mutationFn: (via: "code" | "preseed") =>
      unwrap(api.POST("/cluster/own", { body: via === "preseed" ? { product: "agw", node: l, via: "preseed" } : { product: "agw", node: l, code: code.trim() } })),
    onSuccess: (r) => {
      setCode("");
      setMade(null);
      refresh();
      if (r.record_error) toast.warning(`Node ${l.toUpperCase()} is owned; it has not accepted EasyManager's record yet`);
      else toast.success(`Wi-Fi gateway Node ${l.toUpperCase()} is owned`);
    },
  });
  const preseed = useMutation({
    mutationFn: () => unwrap(api.POST("/cluster/preseeds", { body: { product: "agw", node: l, address } })),
    onSuccess: (r) => setMade({ answers: r.answers, url: r.preseed.url, not_after: r.preseed.not_after }),
  });
  const rotate = useMutation({
    mutationFn: () => unwrap(api.POST("/cluster/own/{product}/rotate", { params: { path: { product: `agw-${l}` } } })),
    onSuccess: () => {
      refresh();
      toast.success("Owner token rotated");
    },
  });
  const release = useMutation({
    mutationFn: () => unwrap(api.DELETE("/cluster/own/{product}", { params: { path: { product: `agw-${l}` } } })),
    onSuccess: () => {
      setAsk(false);
      refresh();
      toast.success(`Node ${l.toUpperCase()} released from EasyManager`);
    },
  });
  const problem = agwCodeProblem(code);
  const err = claim.error ? errorMessage(claim.error) : nd?.record_error;
  const st = claimState(owned, claim.error ? errorMessage(claim.error) : undefined);
  const answersText = made ? JSON.stringify(made.answers, null, 2) : "";
  return (
    <div className="space-y-2 rounded-md border border-line px-3 py-3" data-agw-node={l}>
      <div className="flex flex-wrap items-center gap-2 text-[13px]">
        <span className="w-16 font-medium">Node {l.toUpperCase()}</span>
        <Badge tone={st.tone}>Claim: {st.text}</Badge>
        {owned && nd?.node && <span className="mono text-[12px] text-fg-muted">{nd.node}</span>}
        {owned && nd?.since && <span className="text-[12px] text-fg-muted">Since: {fmtTime(nd.since)}</span>}
        {owned && nd?.token_prefix && <span className="mono text-[12px] text-fg-muted">Token: {nd.token_prefix}_...</span>}
        {owned && !nd?.record_ok && <Badge tone="warn">Record: Pending</Badge>}
        <span className="flex-1" />
        {owned && canWrite && (
          <span className="flex gap-2">
            <Button size="sm" loading={rotate.isPending} onClick={() => rotate.mutate()}>
              <RefreshCw className="size-3.5" /> Rotate Token
            </Button>
            <Button size="sm" variant="danger" onClick={() => setAsk(true)}>
              <Undo2 className="size-3.5" /> Release
            </Button>
          </span>
        )}
      </div>
      {!owned && (
        <>
          <div className="flex gap-2 text-[12.5px]">
            <Button size="sm" variant={mode === "code" ? "primary" : "ghost"} onClick={() => setMode("code")}>Paste an Owner Code</Button>
            <Button size="sm" variant={mode === "preseed" ? "primary" : "ghost"} onClick={() => setMode("preseed")}>Create With A Preseed</Button>
          </div>
          {mode === "code" ? (
            <form
              className="space-y-2"
              onSubmit={(e) => {
                e.preventDefault();
                if (!problem && code.trim()) claim.mutate("code");
              }}
            >
              <Field
                label="Owner Code"
                hint={`Starts with ${AGW_OWNER_PREFIX}. Read it on the node as root with: ${OWNER_CODE_COMMAND} (or through the hypervisor's guest agent). It names the node's address and certificate fingerprint, so EasyManager connects pinned to it; it works once and expires.`}
                error={problem || undefined}
              >
                <textarea className={area} value={code} onChange={(e) => setCode(e.target.value)} autoComplete="off" spellCheck={false} disabled={!canWrite} placeholder={`${AGW_OWNER_PREFIX}...`} aria-label={`Wi-Fi gateway Node ${l.toUpperCase()} owner code`} />
              </Field>
              <div className="flex justify-end">
                <Button type="submit" variant="primary" loading={claim.isPending} disabled={!canWrite || !code.trim() || !!problem}>
                  <KeyRound className="size-4" /> Take Ownership of Node {l.toUpperCase()}
                </Button>
              </div>
            </form>
          ) : (
            <div className="space-y-2">
              <p className="text-xs text-fg-subtle">
                For a node that is not installed yet. EasyManager keeps a one-time secret and gives you the answers to install the node with. The node claims itself on its first start;
                no code and no fingerprint to copy. The preseed expires after two hours.
              </p>
              {!made ? (
                <>
                  <p className="text-xs text-fg-subtle">Needs this node's Management Address (step 2) so EasyManager knows where it will answer.</p>
                  <div className="flex justify-end">
                    <Button loading={preseed.isPending} disabled={!canWrite || !address} onClick={() => preseed.mutate()}>
                      <KeyRound className="size-4" /> Create the Preseed for Node {l.toUpperCase()}
                    </Button>
                  </div>
                </>
              ) : (
                <div className="space-y-2" data-part="agw-preseed">
                  <Field label="Answers File" hint={`Save this as the node's answers file (for example /root/agw-preseed.json). It holds a verifier, never the secret. EasyManager claims ${made.url} when the node answers; the preseed expires ${fmtTime(made.not_after)}.`}>
                    <textarea className={area} readOnly value={answersText} aria-label="Preseed answers" />
                  </Field>
                  <Field label="Install Command" hint="Run it in the EasyAGW kit on the new node (or put it in the node's first-boot script).">
                    <div className="flex gap-2">
                      <Input className="mono" readOnly value={installCommand()} />
                      <Button size="sm" onClick={() => copy(installCommand())}><Copy className="size-3.5" /> Copy</Button>
                      <Button size="sm" onClick={() => copy(answersText)}><Copy className="size-3.5" /> Copy Answers</Button>
                    </div>
                  </Field>
                  <div className="flex justify-end">
                    <Button variant="primary" loading={claim.isPending} onClick={() => claim.mutate("preseed")}>
                      <KeyRound className="size-4" /> Claim Node {l.toUpperCase()} Now
                    </Button>
                  </div>
                </div>
              )}
              <ErrorBox error={preseed.error ? errorMessage(preseed.error) : undefined} />
            </div>
          )}
        </>
      )}
      {err && !claim.error && <Callout tone="warn" title="The Node Has Not Accepted EasyManager's Record">{err}</Callout>}
      <ErrorBox error={claim.error ? errorMessage(claim.error) : rotate.error ? errorMessage(rotate.error) : undefined} />
      <Confirm open={askRelease} onOpenChange={setAsk} title={`Release Wi-Fi Gateway Node ${l.toUpperCase()}?`} danger confirmLabel="Release" loading={release.isPending} onConfirm={() => release.mutate()}>
        EasyManager forgets this node's owner token and can no longer configure it. Release it on the node too (its Administration, Owner page). The node keeps its configuration and runs on.
        <ErrorBox error={release.error ? errorMessage(release.error) : undefined} className="mt-3" />
      </Confirm>
    </div>
  );
}

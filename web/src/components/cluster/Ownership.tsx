// Ownership on the Cluster and Adopt and Own pages: the chip of each pair,
// the Open button (a one-time SSO sign-in as the signed-in user, or the
// product's plain address), and the card per product to take, rotate or
// release ownership.
import { useState, type FormEvent } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { toast } from "sonner";
import { ExternalLink, KeyRound, RefreshCw, ShieldCheck, Undo2 } from "lucide-react";
import { api, errorMessage, unwrap } from "@/lib/api";
import { CLUSTER_TITLES, type ClusterKind } from "@/lib/cluster";
import type { FleetViewLike } from "@/lib/fleet";
import { OWNABLE, codeProblem, openWords, ownerChip, ownershipOf } from "@/lib/ownership";
import { fmtTime } from "@/lib/utils";
import { Badge, Button, Callout, Card, CardHeader, Confirm, ErrorBox, Field, Tip } from "@/components/ui";
import { clusterKey } from "@/components/cluster/useCluster";

/** OwnerChip is a pair's ownership as a chip: green when owned, a warning when the product has not accepted EasyManager's record. */
export function OwnerChip({ v, kind }: { v: FleetViewLike; kind: string }) {
  const c = ownerChip(ownershipOf(v, kind));
  return (
    <Tip content={c.why}>
      <span>
        <Badge tone={c.tone}>{c.text}</Badge>
      </span>
    </Tip>
  );
}

/**
 * OpenButton opens a product in a new tab. Owned: EasyManager asks the
 * product for a one-time sign-in URL as the signed-in user. Otherwise (or
 * when that fails) it opens the product's plain address. The tab is opened
 * first, in the click, so a pop-up blocker lets it through.
 */
export function OpenButton({ v, kind, node, label = "Open", returnTo }: { v: FleetViewLike; kind: string; node?: string; label?: string; returnTo?: string }) {
  const own = ownershipOf(v, kind);
  const open = useMutation({
    mutationFn: async () => {
      const w = window.open("", "_blank");
      if (w) w.opener = null;
      try {
        const r = await unwrap(api.POST("/cluster/open", { body: { product: kind as ClusterKind, node: node as "a" | "b" | undefined, return_to: returnTo } }));
        if (w) w.location.href = r.url;
        else window.location.assign(r.url);
        return r;
      } catch (e) {
        w?.close();
        throw e;
      }
    },
    onError: (e) => toast.error(errorMessage(e)),
  });
  return (
    <Tip content={openWords(own)}>
      <span>
        <Button size="sm" loading={open.isPending} onClick={() => open.mutate()} aria-label={`${label} ${CLUSTER_TITLES[kind as ClusterKind] ?? kind}${node ? ` Node ${node.toUpperCase()}` : ""}`}>
          <ExternalLink className="size-3.5" /> {label}
        </Button>
      </span>
    </Tip>
  );
}

/** OwnershipCard lists the pairs with their ownership chip and an Open button each (the Wi-Fi gateway once EasyManager holds one of its nodes). */
export function OwnershipCard({ v }: { v: FleetViewLike }) {
  return (
    <Card data-node="ownership">
      <CardHeader
        title="Ownership"
        description="Who configures each pair. EasyManager owns a product once you paste its owner code (Adopt and Own); EasyDNS can also be taken over from the core. The ePDG is owned node by node once you claim its management API; until then it is reached through the core. Open signs you in to the product as yourself."
      />
      <ul className="divide-y divide-line/70">
        {(["core", "ims", "epdg", "dns"] as ClusterKind[]).map((k) => {
          const o = ownershipOf(v, k);
          return (
            <li key={k} className="flex flex-wrap items-center gap-2 px-4 py-2 text-[13px]" data-pair={k}>
              <span className="w-40 font-medium">{CLUSTER_TITLES[k]}</span>
              <OwnerChip v={v} kind={k} />
              {o?.token_prefix && <span className="mono text-[12px] text-fg-muted">Token: {o.token_prefix}_...</span>}
              <span className="flex-1" />
              {o?.peer_note && (
                <Tip content={o.peer_note}>
                  <span>
                    <Badge tone="warn">Second Node: Pin Mismatch</Badge>
                  </span>
                </Tip>
              )}
              {o?.state !== "absent" && <OpenButton v={v} kind={k} label="Open" />}
            </li>
          );
        })}
        {ownershipOf(v, "agw") && ownershipOf(v, "agw")?.state !== "absent" && (
          // The Wi-Fi gateway (EasyAGW) has no web UI: its pages are EasyManager's own
          <li className="flex flex-wrap items-center gap-2 px-4 py-2 text-[13px]" data-pair="agw">
            <span className="w-40 font-medium">Wi-Fi Gateway</span>
            <OwnerChip v={v} kind="agw" />
            {ownershipOf(v, "agw")?.token_prefix && <span className="mono text-[12px] text-fg-muted">Token: {ownershipOf(v, "agw")?.token_prefix}_...</span>}
            <span className="flex-1" />
            <Link to="/c/agw">
              <Button size="sm">Open</Button>
            </Link>
          </li>
        )}
      </ul>
    </Card>
  );
}

/** OwnCard takes ownership of one product, and shows, rotates and releases it. */
export function OwnCard({ v, kind, canWrite }: { v: FleetViewLike; kind: "core" | "ims" | "dns"; canWrite: boolean }) {
  const qc = useQueryClient();
  const spec = OWNABLE.find((x) => x.kind === kind)!;
  const o = ownershipOf(v, kind);
  const [code, setCode] = useState("");
  const [askRelease, setAsk] = useState(false);
  const [note, setNote] = useState("");
  const refresh = () => void qc.invalidateQueries({ queryKey: clusterKey });
  // EasyDNS owned by the core: the transfer the core made, until the operator confirms its fingerprint.
  const [transfer, setTransfer] = useState<{ fingerprint: string; address: string; expires_at: string } | null>(null);
  const coreOwned = ownershipOf(v, "core")?.state === "owned";
  const ask = useMutation({
    mutationFn: () => unwrap(api.POST("/cluster/own/dns/transfer")),
    onSuccess: (r) => setTransfer(r),
  });
  const own = useMutation({
    mutationFn: () =>
      unwrap(api.POST("/cluster/own", { body: transfer ? { product: kind, fingerprint: transfer.fingerprint } : { product: kind, code: code.trim() } })),
    onSuccess: (r) => {
      setCode("");
      setTransfer(null);
      refresh();
      if (r.record_error) toast.warning(`${spec.name} is owned; it has not accepted EasyManager's record yet`);
      else toast.success(`${spec.name} is owned`);
    },
  });
  const rotate = useMutation({
    mutationFn: () => unwrap(api.POST("/cluster/own/{product}/rotate", { params: { path: { product: kind } } })),
    onSuccess: () => {
      refresh();
      toast.success("Owner token rotated");
    },
  });
  const release = useMutation({
    mutationFn: () => unwrap(api.DELETE("/cluster/own/{product}", { params: { path: { product: kind } } })),
    onSuccess: (r) => {
      setAsk(false);
      setNote(r.note);
      refresh();
    },
  });
  const problem = codeProblem(kind, code);
  const owned = o?.state === "owned";
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (!problem && code.trim()) own.mutate();
  };
  return (
    <Card data-own={kind}>
      <CardHeader
        title={
          <span className="flex flex-wrap items-center gap-2">
            {spec.name}
            <OwnerChip v={v} kind={kind} />
          </span>
        }
        description={`Covers ${spec.covers}. Make a code on ${spec.where} and paste it here.`}
        actions={
          owned && canWrite ? (
            <span className="flex gap-2">
              <Button size="sm" loading={rotate.isPending} onClick={() => rotate.mutate()}>
                <RefreshCw className="size-3.5" /> Rotate Token
              </Button>
              <Button size="sm" variant="danger" onClick={() => setAsk(true)}>
                <Undo2 className="size-3.5" /> Release
              </Button>
            </span>
          ) : undefined
        }
      />
      {owned ? (
        <div className="space-y-3 px-4 py-4">
          <dl className="grid gap-x-6 gap-y-2.5 text-[13px] sm:grid-cols-2">
            <div>
              <dt className="text-fg-muted">Owned Since</dt>
              <dd>{o?.since ? fmtTime(o.since) : "—"}</dd>
            </div>
            <div>
              <dt className="text-fg-muted">Owner Token</dt>
              <dd className="mono">{o?.token_prefix ? `${o.token_prefix}_...` : "—"}</dd>
            </div>
            <div>
              <dt className="text-fg-muted">Claimed Node</dt>
              <dd className="mono">{o?.node || "—"}</dd>
            </div>
            <div>
              <dt className="text-fg-muted">Record</dt>
              <dd>
                <Badge tone={o?.record_ok ? "ok" : "warn"}>{o?.record_ok ? `Accepted${o.record_at ? `: ${fmtTime(o.record_at)}` : ""}` : "Pending"}</Badge>
              </dd>
            </div>
          </dl>
          {o?.record_error && (
            <Callout tone="warn" title="The Product Has Not Accepted EasyManager's Record">
              {o.record_error} EasyManager sends it again at every poll.
            </Callout>
          )}
          <ErrorBox error={rotate.error ? errorMessage(rotate.error) : undefined} />
        </div>
      ) : (
        <form onSubmit={submit} className="space-y-3 px-4 py-4">
          {kind === "dns" && coreOwned && (
            <div className="space-y-2 rounded-md border border-line px-3 py-3 text-[13px]" data-part="dns-transfer">
              <p className="font-medium">Take It Over From the Core</p>
              <p className="text-fg-muted">
                The core owns EasyDNS today. EasyManager asks the core for a one-use transfer code, shows the certificate fingerprint EasyDNS presents, and claims
                EasyDNS directly once you confirm it. EasyManager then owns EasyDNS and the core keeps only the DNS plan (zones, records, the appliances and
                telecom DNS).
              </p>
              {transfer ? (
                <>
                  <dl className="grid gap-x-6 gap-y-1 sm:grid-cols-2">
                    <div>
                      <dt className="text-fg-muted">Address</dt>
                      <dd className="mono">{transfer.address}</dd>
                    </div>
                    <div>
                      <dt className="text-fg-muted">Code Expires</dt>
                      <dd>{fmtTime(transfer.expires_at)}</dd>
                    </div>
                    <div className="sm:col-span-2">
                      <dt className="text-fg-muted">Certificate Fingerprint (SHA-256)</dt>
                      <dd className="mono break-all" data-part="dns-fingerprint">{transfer.fingerprint}</dd>
                    </div>
                  </dl>
                  <div className="flex flex-wrap justify-end gap-2">
                    <Button type="button" variant="ghost" onClick={() => setTransfer(null)}>
                      Cancel
                    </Button>
                    <Button type="button" variant="primary" loading={own.isPending} disabled={!canWrite} onClick={() => own.mutate()}>
                      <KeyRound className="size-4" /> This Is the Node: Pin It and Take Ownership
                    </Button>
                  </div>
                </>
              ) : (
                <div className="flex justify-end">
                  <Button type="button" loading={ask.isPending} disabled={!canWrite} onClick={() => ask.mutate()}>
                    <KeyRound className="size-4" /> Ask the Core for a Transfer
                  </Button>
                </div>
              )}
              <ErrorBox error={ask.error ? errorMessage(ask.error) : undefined} />
              <p className="text-fg-muted">Or, if EasyDNS has no owner, paste an owner code made on it below.</p>
            </div>
          )}
          <Field label="Owner Code" hint={`Starts with ${spec.codePrefix}. It names the node's address and certificate, works once and expires; it is not stored.`} error={problem || undefined}>
            <textarea
              className="mono min-h-20 w-full rounded-md border border-line bg-surface px-3 py-2 text-[12.5px] focus:outline-none focus:ring-2 focus:ring-accent/40"
              value={code}
              onChange={(e) => setCode(e.target.value)}
              autoComplete="off"
              spellCheck={false}
              disabled={!canWrite}
              placeholder={`${spec.codePrefix}...`}
              aria-label={`${spec.name} owner code`}
            />
          </Field>
          <ErrorBox error={own.error ? errorMessage(own.error) : undefined} />
          <div className="flex justify-end">
            <Button type="submit" variant="primary" loading={own.isPending} disabled={!canWrite || !code.trim() || !!problem}>
              <KeyRound className="size-4" /> Take Ownership
            </Button>
          </div>
        </form>
      )}
      {note && (
        <div className="px-4 pb-4">
          <Callout tone="info" title="Released From EasyManager">
            {note}
          </Callout>
        </div>
      )}
      <Confirm
        open={askRelease}
        onOpenChange={setAsk}
        title={`Release ${spec.name}?`}
        danger
        confirmLabel="Release"
        loading={release.isPending}
        onConfirm={() => release.mutate()}
      >
        EasyManager forgets the owner token, so it can no longer configure {spec.name}. Release is a local-admin action on the product:
        press Release on {spec.where} too. The product keeps its configuration and runs on.
        <ErrorBox error={release.error ? errorMessage(release.error) : undefined} className="mt-3" />
      </Confirm>
    </Card>
  );
}

/** EpdgOwnCard claims the ePDG pair node by node: each node shows its own owner code (easycore-epdg-api owner-code). */
export function EpdgOwnCard({ v, canWrite }: { v: FleetViewLike; canWrite: boolean }) {
  const qc = useQueryClient();
  const spec = OWNABLE.find((x) => x.kind === "epdg")!;
  const o = ownershipOf(v, "epdg");
  const [codes, setCodes] = useState<Record<string, string>>({});
  const [ask, setAsk] = useState<"a" | "b" | null>(null);
  const [note, setNote] = useState("");
  const refresh = () => void qc.invalidateQueries({ queryKey: clusterKey });
  const own = useMutation({
    mutationFn: (n: "a" | "b") => unwrap(api.POST("/cluster/own", { body: { product: "epdg", node: n, code: (codes[n] ?? "").trim() } })),
    onSuccess: (r, n) => {
      setCodes((c) => ({ ...c, [n]: "" }));
      refresh();
      toast.success(`ePDG node ${n.toUpperCase()} is owned`);
      if (r.record_error) toast.warning("The node has not accepted EasyManager's record yet");
    },
  });
  const rotate = useMutation({
    mutationFn: (n: "a" | "b") => unwrap(api.POST("/cluster/own/{product}/rotate", { params: { path: { product: `epdg-${n}` } } })),
    onSuccess: () => {
      refresh();
      toast.success("Owner token rotated");
    },
  });
  const release = useMutation({
    mutationFn: (n: "a" | "b") => unwrap(api.DELETE("/cluster/own/{product}", { params: { path: { product: `epdg-${n}` } } })),
    onSuccess: (r) => {
      setAsk(null);
      setNote(r.note);
      refresh();
    },
  });
  return (
    <Card data-own="epdg">
      <CardHeader
        title={
          <span className="flex flex-wrap items-center gap-2">
            The ePDG
            <OwnerChip v={v} kind="epdg" />
          </span>
        }
        description="Each ePDG node runs its own management API and is claimed with its own code. On each node run: easycore-epdg-api owner-code (as root), and paste the code here. Both nodes claimed: EasyManager owns the pair (settings, services, logs, backups, HA, upgrade, certificates). One: Partly Owned."
      />
      <div className="divide-y divide-line/70">
        {(["a", "b"] as const).map((n) => {
          const nd = o?.nodes?.find((x) => x.letter === n);
          const code = codes[n] ?? "";
          const problem = codeProblem("epdg", code);
          return (
            <div key={n} className="space-y-2 px-4 py-3" data-epdg-node={n}>
              <div className="flex flex-wrap items-center gap-2 text-[13px]">
                <span className="w-16 font-medium">Node {n.toUpperCase()}</span>
                <Badge tone={nd?.owned ? "ok" : "neutral"}>{nd?.owned ? "Owned" : "Not Owned"}</Badge>
                {nd?.owned && <span className="mono text-[12px] text-fg-muted">Token: {nd.token_prefix}_... {nd.node}</span>}
                {nd?.owned && !nd.record_ok && <Badge tone="warn">Record Pending</Badge>}
                <span className="flex-1" />
                {nd?.owned && canWrite && (
                  <span className="flex gap-2">
                    <Button size="sm" loading={rotate.isPending} onClick={() => rotate.mutate(n)}>
                      <RefreshCw className="size-3.5" /> Rotate Token
                    </Button>
                    <Button size="sm" variant="danger" onClick={() => setAsk(n)}>
                      <Undo2 className="size-3.5" /> Release
                    </Button>
                  </span>
                )}
              </div>
              {!nd?.owned && (
                <form
                  className="space-y-2"
                  onSubmit={(e: FormEvent) => {
                    e.preventDefault();
                    if (!problem && code.trim()) own.mutate(n);
                  }}
                >
                  <Field label="Owner Code" hint={`Starts with ${spec.codePrefix}. It names the node's address and API certificate fingerprint (compare it with deploy/api.sh status on the node); it works once, for an hour.`} error={problem || undefined}>
                    <textarea
                      className="mono min-h-16 w-full rounded-md border border-line bg-surface px-3 py-2 text-[12.5px] focus:outline-none focus:ring-2 focus:ring-accent/40"
                      value={code}
                      onChange={(e) => setCodes((c) => ({ ...c, [n]: e.target.value }))}
                      autoComplete="off"
                      spellCheck={false}
                      disabled={!canWrite}
                      placeholder={`${spec.codePrefix}...`}
                      aria-label={`ePDG node ${n.toUpperCase()} owner code`}
                    />
                  </Field>
                  <div className="flex justify-end">
                    <Button type="submit" variant="primary" loading={own.isPending && own.variables === n} disabled={!canWrite || !code.trim() || !!problem}>
                      <KeyRound className="size-4" /> Take Ownership of Node {n.toUpperCase()}
                    </Button>
                  </div>
                </form>
              )}
              {nd?.record_error && <Callout tone="warn" title="The Node Has Not Accepted EasyManager's Record">{nd.record_error}</Callout>}
            </div>
          );
        })}
      </div>
      <ErrorBox error={own.error ? errorMessage(own.error) : rotate.error ? errorMessage(rotate.error) : undefined} className="m-4" />
      {note && (
        <div className="px-4 pb-4">
          <Callout tone="info" title="Released From EasyManager">
            {note}
          </Callout>
        </div>
      )}
      <Confirm open={!!ask} onOpenChange={(x) => !x && setAsk(null)} title={`Release ePDG Node ${ask?.toUpperCase() ?? ""}?`} danger confirmLabel="Release" loading={release.isPending} onConfirm={() => ask && release.mutate(ask)}>
        EasyManager forgets this node's owner token. Release the node there too: run easycore-epdg-api owner-release as root. The node keeps its configuration and runs on.
        <ErrorBox error={release.error ? errorMessage(release.error) : undefined} className="mt-3" />
      </Confirm>
    </Card>
  );
}

/** ThroughCoreNote explains EasyDNS before it is taken over from the core (the ePDG is claimed node by node on its own card). */
export function ThroughCoreNote({ v }: { v: FleetViewLike }) {
  const kinds = (["dns"] as const).filter((k) => ownershipOf(v, k)?.state !== "owned");
  if (kinds.length === 0) return null;
  return (
    <Card data-own="through-core">
      <CardHeader title="Owned Through the Core" description="EasyDNS can be taken over above; until then the core owns it." />
      <ul className="divide-y divide-line/70 text-[13px]">
        {kinds.map((k) => (
          <li key={k} className="flex flex-wrap items-center gap-2 px-4 py-2">
            <ShieldCheck className="size-4 text-info" aria-hidden />
            <span className="w-40 font-medium">{CLUSTER_TITLES[k]}</span>
            <OwnerChip v={v} kind={k} />
          </li>
        ))}
      </ul>
    </Card>
  );
}

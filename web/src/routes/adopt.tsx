import { useState, type FormEvent } from "react";
import { Link } from "@tanstack/react-router";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { ArrowRight, CheckCircle2, ShieldCheck, Trash2, Waypoints } from "lucide-react";
import { api, errorMessage, unwrap, type AdoptResult, type FleetCertificate } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { CLUSTER_WRITE, adoptBlocked, clusterAccess } from "@/lib/permissions";
import { fleetStats, type FleetViewLike } from "@/lib/fleet";
import { fmtTime } from "@/lib/utils";
import { useMe } from "@/lib/auth";
import { Page } from "@/components/layout/AppShell";
import { Badge, Button, Callout, Card, CardHeader, Confirm, ErrorBox, Field, Input, PageHeader, Spinner } from "@/components/ui";
import { clusterKey, useCluster } from "@/components/cluster/useCluster";
import { AgwAddProduct } from "@/components/adopt/AgwAddProduct";
import { EpdgOwnCard, OwnCard, ThroughCoreNote } from "@/components/cluster/Ownership";

type Step = { at: "form" } | { at: "confirm"; url: string; cert: FleetCertificate } | { at: "done"; result: AdoptResult };

/**
 * The Adopt page: EasyManager reads an existing cluster through its packet
 * core. Three steps: the core's address and API token; the core's
 * certificate to confirm (trust on first use: its fingerprint is pinned for
 * every later call, and the token is not sent until it is confirmed); the
 * result. Nothing on the cluster changes: EasyManager only reads.
 */
export function AdoptPage() {
  const q = useCluster();
  const v = q.data as FleetViewLike | undefined;
  const me = useMe();
  const access = clusterAccess(me.data?.permissions);
  const blocked = adoptBlocked(access);
  return (
    <Page>
      <PageHeader
        icon={<Waypoints className="size-4.5" />}
        title="Adopt and Own"
        description="Step 1: read an existing Easy5GCore cluster through its packet core (read-only: EasyManager pins the core's certificate and stores the token encrypted). Step 2: take ownership of the core, EasyIMS and the ePDG nodes with their owner codes, so EasyManager can configure them and open them for you."
      />
      {blocked && <Callout tone="warn" className="mb-4">{blocked}</Callout>}
      {q.isLoading && <Spinner className="m-6" />}
      <ErrorBox error={q.error} className="mb-4" />
      {v && !v.adopted && <AdoptFlow disabled={!!blocked} />}
      {v?.adopted && <Adopted v={v} canForget={access.write} />}
      {v?.adopted && (
        <div className="mt-6 space-y-4" data-step="own">
          <div>
            <h2 className="text-[15px] font-semibold">Step 2: Take Ownership</h2>
            <p className="mt-1 text-[13px] text-fg-muted">
              Optional. Without it EasyManager only watches and switches pairs. On each product open Administration, Owner, make an owner code and paste it
              here. The code carries the product's address and certificate fingerprint, so EasyManager connects pinned to it. The core's code covers the core
              pair; EasyIMS's covers the IMS pair; EasyDNS's covers the DNS pair (or take it over from the core); each ePDG node has its own code.
            </p>
          </div>
          <OwnCard v={v} kind="core" canWrite={access.write} />
          <OwnCard v={v} kind="ims" canWrite={access.write} />
          <EpdgOwnCard v={v} canWrite={access.write} />
          <AgwAddProduct v={v} canWrite={access.write} />
          <OwnCard v={v} kind="dns" canWrite={access.write} />
          <ThroughCoreNote v={v} />
        </div>
      )}
    </Page>
  );
}

function AdoptFlow({ disabled }: { disabled: boolean }) {
  const qc = useQueryClient();
  const [url, setUrl] = useState("");
  const [token, setToken] = useState("");
  const [name, setName] = useState("");
  const [step, setStep] = useState<Step>({ at: "form" });
  const probe = useMutation({
    mutationFn: () => unwrap(api.POST("/cluster/adopt", { body: { core_url: url.trim(), token, name: name.trim() || undefined } })),
    onSuccess: (r) => r.certificate && setStep({ at: "confirm", url: r.core_url, cert: r.certificate }),
  });
  const adopt = useMutation({
    mutationFn: (fp: string) =>
      unwrap(api.POST("/cluster/adopt", { body: { core_url: url.trim(), token, name: name.trim() || undefined, fingerprint: fp } })),
    onSuccess: (r) => {
      setToken("");
      setStep({ at: "done", result: r });
      qc.setQueryData(clusterKey, r.cluster);
      void qc.invalidateQueries({ queryKey: clusterKey });
      toast.success(`Cluster adopted: ${r.pairs ?? 0} pairs, ${r.nodes ?? 0} nodes`);
    },
  });

  if (step.at === "done") {
    const r = step.result;
    return (
      <Card>
        <CardHeader title="Step 1: Cluster Adopted (Read-Only)" description={`Read from ${r.core_url}.`} />
        <div className="space-y-4 px-4 py-4">
          <Callout tone="ok" title={`Pairs: ${r.pairs ?? 0}, Nodes: ${r.nodes ?? 0}`}>
            EasyManager stored the cluster and polls the core every 10 seconds from now on. The core's certificate is pinned and its
            token is stored encrypted.
          </Callout>
          <div className="flex flex-wrap gap-2">
            <Link to="/cluster">
              <Button variant="primary">
                Open the Cluster <ArrowRight className="size-4" />
              </Button>
            </Link>
            {r.job_id && (
              <Link to="/jobs/$id" params={{ id: String(r.job_id) }}>
                <Button>Job #{r.job_id}</Button>
              </Link>
            )}
          </div>
        </div>
      </Card>
    );
  }

  if (step.at === "confirm") {
    const c = step.cert;
    return (
      <Card>
        <CardHeader
          title="Confirm the Core's Certificate"
          description="EasyManager has only connected so far: the token has not been sent. Compare the fingerprint with the one the core shows (its System page, Certificate tab), then trust it."
        />
        <div className="space-y-4 px-4 py-4">
          <dl className="grid gap-x-6 gap-y-2.5 text-[13px] sm:grid-cols-2">
            <Fact k="Core" v={<span className="mono">{step.url}</span>} wide />
            <Fact k="SHA-256 Fingerprint" v={<span className="mono break-all text-[12.5px]" data-fingerprint>{c.fingerprint}</span>} wide />
            <Fact k="Subject" v={<span className="mono">{c.subject}</span>} />
            <Fact k="Issuer" v={<span className="mono">{c.issuer}</span>} />
            <Fact k="Valid" v={`${fmtTime(c.not_before)} to ${fmtTime(c.not_after)}`} />
            <Fact k="Signed" v={c.self_signed ? <Badge tone="warn">Self-Signed</Badge> : <Badge tone="neutral">By Its Issuer</Badge>} />
            {(c.dns_names.length > 0 || c.ips.length > 0) && (
              <Fact k="Names" v={<span className="mono">{[...c.dns_names, ...c.ips].join(", ")}</span>} wide />
            )}
          </dl>
          <Callout tone="info">
            Trusting pins this fingerprint: every later call checks it, and a different certificate stops the live view until the
            cluster is adopted again.
          </Callout>
          <ErrorBox error={adopt.error ? errorMessage(adopt.error) : undefined} />
          <div className="flex flex-wrap justify-end gap-2">
            <Button
              onClick={() => {
                adopt.reset();
                setStep({ at: "form" });
              }}
            >
              Back
            </Button>
            <Button variant="primary" loading={adopt.isPending} onClick={() => adopt.mutate(c.fingerprint)}>
              <ShieldCheck className="size-4" /> Trust and Adopt
            </Button>
          </div>
        </div>
      </Card>
    );
  }

  const submit = (e: FormEvent) => {
    e.preventDefault();
    probe.mutate();
  };
  return (
    <Card>
      <CardHeader
        title="The Packet Core"
        description="Any core node's management address, and an API token of an EasyOpen5GS service account that may read the cluster (ha.read). Next you confirm the core's certificate."
      />
      <form onSubmit={submit} className="space-y-4 px-4 py-4">
        <Field label="Core URL" hint="https://<core management address>:8443, as you open the core's web UI.">
          <Input className="mono" placeholder="https://192.0.2.10:8443" value={url} onChange={(e) => setUrl(e.target.value)} required disabled={disabled} />
        </Field>
        <Field label="API Token" hint="Stored encrypted once the cluster is adopted; never shown again and never logged.">
          <Input
            className="mono"
            type="password"
            autoComplete="off"
            value={token}
            onChange={(e) => setToken(e.target.value)}
            required
            disabled={disabled}
          />
        </Field>
        <Field label="Cluster Name" hint="Optional: how EasyManager names the cluster. Defaults to the core pair's name.">
          <Input value={name} maxLength={64} onChange={(e) => setName(e.target.value)} disabled={disabled} />
        </Field>
        <ErrorBox error={probe.error ? errorMessage(probe.error) : undefined} />
        <div className="flex justify-end">
          <Button type="submit" variant="primary" loading={probe.isPending} disabled={disabled || !url.trim() || !token}>
            Connect <ArrowRight className="size-4" />
          </Button>
        </div>
      </form>
    </Card>
  );
}

function Fact({ k, v, wide }: { k: string; v: React.ReactNode; wide?: boolean }) {
  return (
    <div className={wide ? "sm:col-span-2" : undefined}>
      <dt className="text-fg-muted">{k}</dt>
      <dd className="min-w-0">{v}</dd>
    </div>
  );
}

/** Adopted is the cluster EasyManager holds, and the way to forget it. */
function Adopted({ v, canForget }: { v: FleetViewLike & { cluster?: { name: string; mode: string; adopted_from: string; adopted_at?: string | null; core_fingerprint: string } }; canForget: boolean }) {
  const qc = useQueryClient();
  const can = useCan();
  const [ask, setAsk] = useState(false);
  const forget = useMutation({
    mutationFn: () => unwrap(api.DELETE("/cluster")),
    onSuccess: () => {
      setAsk(false);
      void qc.invalidateQueries({ queryKey: clusterKey });
      toast.success("Cluster forgotten");
    },
  });
  const s = fleetStats(v);
  const c = v.cluster;
  return (
    <Card>
      <CardHeader
        title={
          <span className="flex items-center gap-2">
            <CheckCircle2 className="size-4 text-ok" aria-hidden />
            Step 1: Cluster Adopted{c?.name ? `: ${c.name}` : ""}
          </span>
        }
        description="EasyManager holds one cluster. To adopt another, forget this one first; that also forgets the owner tokens (the products stay owned until you press Release on them)."
        actions={
          canForget && can(CLUSTER_WRITE) ? (
            <Button variant="danger" size="sm" onClick={() => setAsk(true)}>
              <Trash2 className="size-3.5" /> Forget
            </Button>
          ) : undefined
        }
      />
      <dl className="grid gap-x-6 gap-y-2.5 px-4 py-4 text-[13px] sm:grid-cols-2">
        <Fact k="Core" v={<span className="mono">{c?.adopted_from ?? "—"}</span>} />
        <Fact k="Mode" v={c?.mode?.toUpperCase() ?? "—"} />
        <Fact k="Pairs" v={`${s.pairsTotal}`} />
        <Fact k="Nodes" v={`${s.nodesTotal}`} />
        <Fact k="Adopted" v={c?.adopted_at ? fmtTime(c.adopted_at) : "—"} />
        <Fact k="Pinned Fingerprint" v={<span className="mono break-all text-[12px]">{c?.core_fingerprint ?? "—"}</span>} wide />
      </dl>
      <Confirm
        open={ask}
        onOpenChange={setAsk}
        title="Forget This Cluster?"
        danger
        confirmLabel="Forget"
        loading={forget.isPending}
        onConfirm={() => forget.mutate()}
      >
        EasyManager deletes what it stored about the cluster, the pinned certificate and the core's token, and stops polling.
        Nothing on the cluster changes; adopt it again at any time.
        <ErrorBox error={forget.error} className="mt-3" />
      </Confirm>
    </Card>
  );
}

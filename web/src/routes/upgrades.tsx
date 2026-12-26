import { useEffect, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { ArrowUpCircle, PackagePlus, RotateCcw, Trash2, Upload } from "lucide-react";
import { api, appHeaders, errorMessage, unwrap, ApiError, type Schemas } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { CLUSTER_CONTROL } from "@/lib/permissions";
import { fmtBytes } from "@/lib/backups";
import { fmtRelative, fmtTime } from "@/lib/utils";
import { confirmText, loadText, releasesOf, upgradeOffer, versionOf, type UpProduct } from "@/lib/upgrades";
import { Page } from "@/components/layout/AppShell";
import { JobSteps, JobSummary, useJob } from "@/components/config/JobProgress";
import { Badge, Button, Callout, Card, CardHeader, Confirm, Empty, ErrorBox, Field, Input, PageHeader, Select, Spinner, Table, Td, Th } from "@/components/ui";

type Release = Schemas["Release"];

const VIEW = ["cluster-upgrade"] as const;
const RELEASES = ["releases"] as const;

/** The Upgrades page: the release store, and one card per product that upgrades from it (standby first, then Make Active). */
export function UpgradesPage() {
  const can = useCan()(CLUSTER_CONTROL);
  const qc = useQueryClient();
  const [jobId, setJobId] = useState<number | undefined>();
  const view = useQuery({ queryKey: VIEW, queryFn: () => unwrap(api.GET("/cluster/upgrade")), refetchInterval: 5000 });
  const rel = useQuery({ queryKey: RELEASES, queryFn: () => unwrap(api.GET("/releases", { params: { query: {} } })), refetchInterval: 15000 });
  const id = jobId ?? view.data?.running_job;
  const refresh = () => {
    void qc.invalidateQueries({ queryKey: VIEW });
    void qc.invalidateQueries({ queryKey: RELEASES });
  };
  return (
    <Page>
      <PageHeader
        icon={<ArrowUpCircle className="size-4.5" />}
        title="Upgrades"
        description="Upload a release once and upgrade a product from it, by API: the release is checked against the trusted keys, pushed to both nodes (they need no internet), the standby is upgraded first, Make Active moves the service, then the other node is upgraded. The first failure stops the job and leaves the pair in maintenance."
      />
      <div className="space-y-4">
        <ErrorBox error={view.error ?? rel.error} />
        {id !== undefined && <UpgradeJob id={id} onDone={refresh} onClose={() => setJobId(undefined)} />}
        {view.isLoading ? <Spinner className="m-6" /> : view.data?.products.map((p) => (
          <ProductCard key={p.product} p={p} releases={rel.data?.releases ?? []} can={can} running={!!id} onStarted={(j) => { setJobId(j); refresh(); }} />
        ))}
        <ReleaseStore releases={rel.data?.releases ?? []} can={can} onChanged={refresh} />
      </div>
    </Page>
  );
}

function UpgradeJob({ id, onDone, onClose }: { id: number; onDone: () => void; onClose: () => void }) {
  const q = useJob(id);
  const j = q.data;
  const fired = useRef(false);
  useEffect(() => {
    if (j?.finished_at && !fired.current) {
      fired.current = true;
      onDone();
    }
  }, [j?.finished_at, onDone]);
  return (
    <Card>
      <CardHeader
        title={j?.title ?? `Upgrade Job ${id}`}
        description="Follows the job live. A failed step says why, and the pair stays in maintenance until you look at it."
        actions={j && <JobSummary job={j} />}
      />
      <div className="space-y-2 px-4 py-3 text-[13px]" data-job={id}>
        {j ? <JobSteps job={j} /> : <Spinner className="m-2" />}
        {j?.error && <Callout tone="err" title="Stopped">{j.error}</Callout>}
        {j?.finished_at && <Button onClick={onClose}>Close</Button>}
      </div>
    </Card>
  );
}

function ProductCard({ p, releases, can, running, onStarted }: { p: UpProduct; releases: Release[]; can: boolean; running: boolean; onStarted: (job: number) => void }) {
  const mine = releasesOf(releases, p.product);
  const [pick, setPick] = useState<string>("");
  const chosen = pick || mine[0]?.id;
  const [ask, setAsk] = useState<"upgrade" | "rollback" | undefined>();
  const [understood, setUnderstood] = useState(false);
  const [maxSessions, setMaxSessions] = useState("");
  const [peerToken, setPeerToken] = useState("");
  const offer = upgradeOffer(p, chosen, can, running);
  const start = useMutation({
    mutationFn: () =>
      unwrap(
        api.POST(ask === "rollback" ? "/cluster/upgrade/rollback" : "/cluster/upgrade", {
          body: { product: p.product as "core", release: chosen!, confirm: true, max_sessions: maxSessions ? Number(maxSessions) : undefined, peer_token: peerToken || undefined },
        }),
      ),
    onSuccess: (r) => {
      setAsk(undefined);
      setUnderstood(false);
      onStarted(r.job_id);
    },
  });
  return (
    <Card>
      <CardHeader
        title={
          <span className="flex flex-wrap items-center gap-2" data-product={p.product}>
            {p.name}
            <Badge tone={p.owned ? "ok" : "neutral"}>{p.owned ? "Owned" : "Not Owned"}</Badge>
            {p.single && <Badge tone="warn">Single Node</Badge>}
          </span>
        }
        description={offer.why}
        actions={
          <>
            <Select value={chosen ?? ""} onChange={(e) => setPick(e.target.value)} aria-label={`${p.name} release`} disabled={!mine.length}>
              {!mine.length && <option value="">No release stored</option>}
              {mine.map((r) => (
                <option key={r.id} value={r.id}>{r.version}</option>
              ))}
            </Select>
            <Button onClick={() => setAsk("rollback")} disabled={!can || running || !chosen || p.product === "epdg"} title="Put the previous release back, the standby first">
              <RotateCcw className="size-4" aria-hidden /> Roll Back
            </Button>
            <Button variant="primary" disabled={!offer.can} onClick={() => setAsk("upgrade")}>
              <ArrowUpCircle className="size-4" aria-hidden /> {p.single ? "Upgrade Node" : "Upgrade Pair"}
            </Button>
          </>
        }
      />
      <div className="space-y-3 px-4 py-3 text-[13px]">
        <Table>
          <thead>
            <tr>
              <Th>Node</Th>
              <Th>Role</Th>
              <Th>Installed</Th>
              <Th>State</Th>
            </tr>
          </thead>
          <tbody>
            {p.nodes.map((n) => (
              <tr key={n.node} data-node={n.node}>
                <Td>Node {n.node.toUpperCase()}</Td>
                <Td>{n.role || "—"}</Td>
                <Td className="mono">{n.version || "—"}</Td>
                <Td>{n.error ? <Badge tone="err">Cannot Be Read</Badge> : chosen && n.version === versionOf(chosen) ? <Badge tone="ok">On This Release</Badge> : <Badge tone="neutral">Other Release</Badge>}</Td>
              </tr>
            ))}
            {!p.nodes.length && (
              <tr>
                <Td colSpan={4} className="text-fg-muted">{p.owned ? "No node answered." : "Adopt and own this product to see its nodes."}</Td>
              </tr>
            )}
          </tbody>
        </Table>
        <dl className="grid gap-x-6 gap-y-2 sm:grid-cols-2">
          <div>
            <dt className="text-fg-muted">Live Now</dt>
            <dd className="mono">{loadText(p.load, p.product)}</dd>
          </div>
          <div>
            <dt className="text-fg-muted">Effect</dt>
            <dd>{p.warning}</dd>
          </div>
        </dl>
        {p.load.note && <p className="text-xs text-fg-muted">{p.load.note}</p>}
      </div>
      <Confirm
        open={!!ask}
        onOpenChange={(o) => {
          if (!o) {
            setAsk(undefined);
            setUnderstood(false);
          }
        }}
        title={`${ask === "rollback" ? "Roll Back" : "Upgrade"} ${p.name}?`}
        confirmLabel={ask === "rollback" ? "Roll Back" : p.single ? "Upgrade Node" : "Upgrade Pair"}
        danger
        loading={start.isPending}
        confirmDisabled={!understood}
        onConfirm={() => start.mutate()}
      >
        <p>{confirmText(p)}</p>
        <div className="mt-3 grid gap-3 sm:grid-cols-2">
          <Field label="Stop If More Are Up Than" hint="Optional: the job refuses to switch over while the live count is above this.">
            <Input inputMode="numeric" value={maxSessions} onChange={(e) => setMaxSessions(e.target.value.replace(/\D/g, ""))} placeholder="No limit" />
          </Field>
          {p.product === "manager" && !p.single && (
            <Field label="Peer API Token" hint="A service-account token with system.write; valid on the other node too. Used for this job only.">
              <Input type="password" value={peerToken} onChange={(e) => setPeerToken(e.target.value)} autoComplete="off" />
            </Field>
          )}
        </div>
        <label className="mt-3 flex items-start gap-2">
          <input type="checkbox" className="mt-0.5" checked={understood} onChange={(e) => setUnderstood(e.target.checked)} />
          <span>{p.single ? "I understand the service is down during the upgrade" : "I understand the switchover interrupts the live service"}.</span>
        </label>
        <ErrorBox error={start.error ? errorMessage(start.error) : undefined} className="mt-3" />
      </Confirm>
    </Card>
  );
}

function ReleaseStore({ releases, can, onChanged }: { releases: Release[]; can: boolean; onChanged: () => void }) {
  const fileRef = useRef<HTMLInputElement>(null);
  const [uploading, setUploading] = useState(false);
  const [pin, setPin] = useState("");
  const [del, setDel] = useState<Release | undefined>();
  const remove = useMutation({
    mutationFn: (r: Release) => unwrap(api.DELETE("/releases/{id}", { params: { path: { id: r.id } } })),
    onSuccess: () => {
      toast.success("Release deleted");
      setDel(undefined);
      onChanged();
    },
    onError: (e) => toast.error(errorMessage(e)),
  });
  async function upload(f: File) {
    setUploading(true);
    try {
      const h = new Headers({ "Content-Type": "application/gzip" });
      if (pin.trim()) h.set("X-Release-SHA256", pin.trim());
      appHeaders("POST", h);
      const r = await fetch("/api/v1/releases", { method: "POST", headers: h, body: f, credentials: "same-origin" });
      if (!r.ok) {
        const p = (await r.json().catch(() => ({}))) as { detail?: string; errors?: { message?: string }[] };
        throw new ApiError(r.status, p.errors?.[0]?.message ?? p.detail ?? `Upload failed (${r.status})`);
      }
      toast.success("Release uploaded and verified");
      setPin("");
      onChanged();
    } catch (e) {
      toast.error(errorMessage(e));
    } finally {
      setUploading(false);
      if (fileRef.current) fileRef.current.value = "";
    }
  }
  return (
    <Card>
      <CardHeader
        title="Release Store"
        description="Verified releases on this EasyManager. A release must be signed by a key in /etc/easymanager/release-keys.d, or you pin the SHA-256 of a build you made yourself."
        actions={
          <>
            <input ref={fileRef} type="file" accept=".gz,.tgz,.tar.gz" hidden onChange={(e) => e.target.files?.[0] && void upload(e.target.files[0])} />
            <Button variant="primary" disabled={!can} loading={uploading} onClick={() => fileRef.current?.click()}>
              <Upload className="size-4" /> Upload Release
            </Button>
          </>
        }
      />
      <div className="px-4 pt-3">
        <Field label="Pinned SHA-256 (Unsigned Builds Only)" hint="Leave empty for a signed release. Set before choosing the file.">
          <Input className="mono" value={pin} onChange={(e) => setPin(e.target.value)} placeholder="64 hex characters" spellCheck={false} />
        </Field>
      </div>
      {!releases.length ? (
        <Empty icon={<PackagePlus className="size-6" />} title="No Releases Yet">Upload the tarball a product's make dist or CI built (or the ePDG bundle).</Empty>
      ) : (
        <Table>
          <thead>
            <tr>
              <Th>Release</Th>
              <Th>Trust</Th>
              <Th className="text-right">Size</Th>
              <Th className="text-right">Actions</Th>
            </tr>
          </thead>
          <tbody>
            {releases.map((r) => (
              <tr key={r.id} data-release={r.id}>
                <Td>
                  <div className="font-medium text-fg">{r.product} {r.version}</div>
                  <div className="text-xs text-fg-muted" title={fmtTime(r.uploaded_at)}>Uploaded: {fmtRelative(r.uploaded_at)}, By: {r.uploaded_by || "System"}</div>
                  <div className="mono text-[11px] text-fg-subtle">{r.sha256}</div>
                </Td>
                <Td>{r.pinned ? <Badge tone="warn">Pinned SHA-256</Badge> : <Badge tone="ok">Signed: {r.signed_by}</Badge>}</Td>
                <Td className="text-right text-xs">{fmtBytes(r.size)}</Td>
                <Td className="text-right">
                  <Button size="sm" disabled={!can} onClick={() => setDel(r)}>
                    <Trash2 className="size-3.5" /> Delete
                  </Button>
                </Td>
              </tr>
            ))}
          </tbody>
        </Table>
      )}
      <Confirm open={!!del} onOpenChange={(o) => !o && setDel(undefined)} title="Delete This Release?" confirmLabel="Delete" danger loading={remove.isPending} onConfirm={() => del && remove.mutate(del)}>
        {del?.product} {del?.version} is deleted from this EasyManager. The nodes keep the copies they were given.
      </Confirm>
    </Card>
  );
}

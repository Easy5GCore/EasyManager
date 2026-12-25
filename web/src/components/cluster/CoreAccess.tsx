// The packet core's two nodes as EasyManager reaches them: which one it reads
// from, and the second node's certificate to confirm once (the same trust on
// first use as at adoption), so it can move to that node when the first is the
// standby or fails.
import { useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { ShieldCheck } from "lucide-react";
import { api, errorMessage, unwrap, type FleetCertificate } from "@/lib/api";
import { readingWords, unconfirmedCoreNode, type FleetCoreEndpoint, type FleetViewLike } from "@/lib/fleet";
import { fmtTime } from "@/lib/utils";
import { Badge, Button, Callout, Card, CardHeader, Dialog, ErrorBox } from "@/components/ui";
import { clusterKey } from "@/components/cluster/useCluster";

function nodeName(n: FleetCoreEndpoint): string {
  return n.letter ? `Core Node ${n.letter.toUpperCase()}` : "Core Node";
}

/** CoreAccessCard lists the core's nodes: role, whether its certificate is pinned, and which one is read from. */
export function CoreAccessCard({ v, canConfirm }: { v: FleetViewLike; canConfirm: boolean }) {
  const nodes = v.core?.nodes ?? [];
  const [asking, setAsking] = useState<FleetCoreEndpoint | null>(null);
  if (nodes.length === 0) return null;
  const waiting = unconfirmedCoreNode(v);
  return (
    <Card data-node="core-access">
      <CardHeader
        title={
          <span className="flex flex-wrap items-center gap-2">
            Core Access
            <Badge tone="info">Reading From: {readingWords(v) || "Not Known Yet"}</Badge>
          </span>
        }
        description="EasyManager reads the cluster and switches pairs through the packet core's active node. A standby core answers 503, so it moves to the other node: that needs the other node's certificate confirmed once."
      />
      {waiting && (
        <div className="px-4 pt-3">
          <Callout tone="warn" title={`Confirm ${nodeName(waiting)}'s Certificate`}>
            Until you do, EasyManager sends nothing to {nodeName(waiting)} and cannot follow the core to it when the node it reads from is the standby or goes down.
            {canConfirm ? (
              <div className="mt-2">
                <Button size="sm" variant="primary" onClick={() => setAsking(waiting)}>
                  <ShieldCheck className="size-4" /> Confirm Certificate
                </Button>
              </div>
            ) : (
              <> You need the cluster.write permission to confirm it.</>
            )}
          </Callout>
        </div>
      )}
      <ul className="divide-y divide-line/70 px-4 py-2">
        {nodes.map((n) => (
          <li key={n.url} className="flex flex-wrap items-center gap-x-3 gap-y-1 py-2 text-[13px]" data-core-node={n.letter}>
            <span className="w-28 font-medium">{nodeName(n)}</span>
            <span className="mono text-[12.5px]">{n.url}</span>
            {n.hostname && <span className="mono text-[12px] text-fg-muted">{n.hostname}</span>}
            {n.role && <Badge tone={n.role === "active" ? "ok" : "info"}>Role: {n.role.charAt(0).toUpperCase() + n.role.slice(1)}</Badge>}
            <Badge tone={n.pinned ? "ok" : "warn"}>Certificate: {n.pinned ? "Pinned" : "Not Confirmed"}</Badge>
            {n.adopted && <Badge tone="neutral">Adopted From</Badge>}
            {n.reading && <Badge tone="accent">Reading</Badge>}
          </li>
        ))}
      </ul>
      {asking && <ConfirmNode node={asking} onClose={() => setAsking(null)} />}
    </Card>
  );
}

/** ConfirmNode is the two-step pin of the other core node: a handshake shows the certificate, the user trusts it. */
function ConfirmNode({ node, onClose }: { node: FleetCoreEndpoint; onClose: () => void }) {
  const qc = useQueryClient();
  const letter = node.letter as "a" | "b";
  const [cert, setCert] = useState<FleetCertificate | null>(null);
  const probe = useMutation({
    mutationFn: () => unwrap(api.POST("/cluster/core-node", { body: { node: letter } })),
    onSuccess: (r) => r.certificate && setCert(r.certificate),
  });
  const pin = useMutation({
    mutationFn: (fp: string) => unwrap(api.POST("/cluster/core-node", { body: { node: letter, fingerprint: fp } })),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: clusterKey });
      toast.success(`${nodeName(node)}'s certificate is pinned`);
      onClose();
    },
  });
  return (
    <Dialog
      open
      onOpenChange={(o) => !o && !pin.isPending && onClose()}
      title={`Confirm ${nodeName(node)}'s Certificate`}
      description="EasyManager only connects to read the certificate: the token is not sent. Compare the fingerprint with the one the node shows (its System page, Certificate tab), then trust it."
      footer={
        <>
          <Button onClick={onClose} disabled={pin.isPending}>
            Cancel
          </Button>
          {cert ? (
            <Button variant="primary" loading={pin.isPending} onClick={() => pin.mutate(cert.fingerprint)}>
              <ShieldCheck className="size-4" /> Trust and Pin
            </Button>
          ) : (
            <Button variant="primary" loading={probe.isPending} onClick={() => probe.mutate()}>
              Show the Certificate
            </Button>
          )}
        </>
      }
    >
      <div className="space-y-3 text-[13px]">
        <p>
          Node: <span className="mono">{node.url}</span>
        </p>
        {cert && (
          <dl className="space-y-1.5">
            <div>
              <dt className="text-fg-muted">SHA-256 Fingerprint</dt>
              <dd className="mono break-all text-[12.5px]" data-fingerprint>
                {cert.fingerprint}
              </dd>
            </div>
            <div>
              <dt className="text-fg-muted">Subject</dt>
              <dd className="mono">{cert.subject}</dd>
            </div>
            <div>
              <dt className="text-fg-muted">Valid</dt>
              <dd>
                {fmtTime(cert.not_before)} to {fmtTime(cert.not_after)}
              </dd>
            </div>
          </dl>
        )}
        <ErrorBox error={probe.error || pin.error ? errorMessage(probe.error ?? pin.error) : undefined} />
      </div>
    </Dialog>
  );
}

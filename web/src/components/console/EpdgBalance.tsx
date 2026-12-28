// The ePDG Load Balancing page: the weights of the two nodes with a live preview of how many SWu buckets each will
// prefer, the hand-back and move limits, the call detection and a per-bucket preferred override table. Saved on both nodes
// through EasyManager's API (GET and PUT /epdg/balance) and applied live: no restart, no dropped tunnel. Review & Deploy
// shows what changes first.
import { useEffect, useMemo, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { Scale } from "lucide-react";
import { api, unwrap } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { CLUSTER_CONTROL } from "@/lib/permissions";
import { changes, holdDownWords, normBalance, preview, problems, type BalanceSettings, type BalanceView } from "@/lib/epdgbalance";
import { Badge, Button, Callout, Card, CardHeader, Dialog, Empty, ErrorBox, Field, Input, PageActionBar, Spinner, Switch, Table, Td, Th } from "@/components/ui";

const key = ["epdg-balance"];

export function BalancePage() {
  const can = useCan()(CLUSTER_CONTROL);
  const qc = useQueryClient();
  const q = useQuery({ queryKey: key, queryFn: async (): Promise<BalanceView> => normBalance(await unwrap(api.GET("/epdg/balance"))), refetchInterval: 10000, retry: false });
  const saved = q.data?.settings;
  const [draft, setDraft] = useState<BalanceSettings | null>(null);
  const [review, setReview] = useState(false);
  // a draft the operator has not touched follows the saved values; an edited one is kept until saved or reset
  useEffect(() => {
    if (saved && draft === null) setDraft(saved);
  }, [saved, draft]);
  const buckets = q.data?.buckets ?? [];
  const cur = draft ?? saved;
  const pv = useMemo(() => (cur ? preview(cur, buckets) : null), [cur, buckets]);
  const probs = cur ? problems(cur, buckets) : [];
  const diff = saved && cur ? changes(saved, cur, buckets) : [];
  const save = useMutation({
    mutationFn: async () => normBalance(await unwrap(api.PUT("/epdg/balance", { body: cur as never }))),
    onSuccess: (v) => {
      toast.success("Load balancing saved on both nodes and applied live.");
      qc.setQueryData(key, v);
      setDraft(v.settings);
      setReview(false);
    },
  });
  if (q.isLoading) return <Spinner className="m-6" />;
  const set = (p: Partial<BalanceSettings>) => cur && setDraft({ ...cur, ...p });
  const num = (f: keyof BalanceSettings) => (v: string) => set({ [f]: v === "" ? 0 : Number(v) } as Partial<BalanceSettings>);
  return (
    <div className="space-y-4" data-testid="epdg-balance">
      <ErrorBox error={q.error ?? save.error ?? undefined} />
      {q.data && !q.data.supported && (
        <Card>
          <Empty icon={<Scale className="size-6" />} title="Dual-Active Mode Only">
            Load balancing splits the SWu address buckets between the two nodes, so it needs the pair in dual-active mode. Switch the mode on the Buckets page first.
          </Empty>
        </Card>
      )}
      {q.data?.supported && cur && pv && (
        <>
          <Callout tone="info" title="How the Weights Work">
            A call runs on the node that holds the phone's tunnel, and the tunnel lands on the node that holds the SWu address the phone connected to. So the weights act when a phone attaches: they decide how many addresses each node holds. They never move a call in progress. A later release adds DNS steering and rebalancing toward the weights.
          </Callout>
          {!q.data.in_sync && (
            <Callout tone="warn" title="The Nodes Differ">
              The two nodes hold different values for {q.data.differs.join(", ")}. Review & Deploy writes the values below on both.
            </Callout>
          )}
          <Card>
            <CardHeader title="Weights" description="0 to 100 each. A weight of 0 means the node prefers no bucket (it is drained by hand-back)." />
            <div className="grid gap-6 px-4 py-4 md:grid-cols-2">
              {(["a", "b"] as const).map((l) => {
                const w = l === "a" ? cur.weight_a : cur.weight_b;
                const f = l === "a" ? "weight_a" : "weight_b";
                return (
                  <div key={l} className="space-y-2">
                    <Field label={`Weight Node ${l.toUpperCase()}`}>
                      <div className="flex items-center gap-3">
                        <input type="range" min={0} max={100} value={w} disabled={!can} aria-label={`Weight Node ${l.toUpperCase()}`} className="min-w-0 flex-1" onChange={(e) => num(f)(e.target.value)} />
                        <Input className="mono w-20" type="number" min={0} max={100} value={w} disabled={!can} onChange={(e) => num(f)(e.target.value)} />
                      </div>
                    </Field>
                    <p className="text-[13px] text-fg-muted" data-testid={`prefers-${l}`}>
                      Prefers {l === "a" ? pv.a : pv.b} of {buckets.length} Buckets ({l === "a" ? pv.pctA : pv.pctB}%)
                    </p>
                  </div>
                );
              })}
            </div>
            <div className="px-4 pb-4">
              <div className="flex h-3 w-full overflow-hidden rounded-full bg-surface-3" role="img" aria-label={`Preview: Node A prefers ${pv.a} buckets, Node B ${pv.b}`}>
                <div className="bg-accent" style={{ width: `${pv.pctA}%` }} />
                <div className="bg-info" style={{ width: `${pv.pctB}%` }} />
              </div>
              {pv.overridden && <p className="mt-2 text-xs text-warn">Every bucket has a preferred override below, so the weights do not decide the split.</p>}
            </div>
          </Card>
          <Card>
            <CardHeader title="Hand-Back and Limits" description="When buckets return to their preferred node, and how fast they may move." />
            <div className="grid gap-4 px-4 py-4 md:grid-cols-2">
              <Field label="Auto Hand-Back" hint="Off: buckets stay where they are after a failover until an operator hands them back.">
                <Switch checked={cur.auto_handback} disabled={!can} onCheckedChange={(v) => set({ auto_handback: v })} label="Auto Hand-Back" />
              </Field>
              <Field label="Hold-Down (Minutes)" hint={`Wait ${holdDownWords(cur.hold_down_min)} before a preferred node takes a bucket back (1 to 1440).`}>
                <Input className="mono" type="number" min={1} max={1440} value={cur.hold_down_min} disabled={!can} onChange={(e) => num("hold_down_min")(e.target.value)} />
              </Field>
              <Field label="Max Moves Per 10 Min" hint="Across the pair: hand-backs and operator moves, not Force (1 to 100).">
                <Input className="mono" type="number" min={1} max={100} value={cur.max_moves_per_10m} disabled={!can} onChange={(e) => num("max_moves_per_10m")(e.target.value)} />
              </Field>
              <Field label="Call Quiet Window (Seconds)" hint="A bucket counts as call-free after this long without media (1 to 3600).">
                <Input className="mono" type="number" min={1} max={3600} value={cur.call_quiet_sec} disabled={!can} onChange={(e) => num("call_quiet_sec")(e.target.value)} />
              </Field>
              <Field label="Call Media Threshold (Bytes Per Second)" hint="A tunnel above this media rate counts as carrying a call (1 to 10000000).">
                <Input className="mono" type="number" min={1} max={10000000} value={cur.call_rtp_bps} disabled={!can} onChange={(e) => num("call_rtp_bps")(e.target.value)} />
              </Field>
            </div>
          </Card>
          <Card>
            <CardHeader title="Preferred Node Per Bucket" description="Leave every bucket on By Weight, or choose a node for every bucket: the choices replace the weights' split." />
            <Table>
              <thead>
                <tr>
                  <Th>Address</Th>
                  <Th>By Weight</Th>
                  <Th>Preferred</Th>
                </tr>
              </thead>
              <tbody>
                {buckets.map((a, i) => {
                  const byWeight = preview({ ...cur, preferred: {} }, buckets).prefs[i];
                  const v = cur.preferred[a] ?? "";
                  return (
                    <tr key={a}>
                      <Td className="mono">{a}</Td>
                      <Td>Node {byWeight?.toUpperCase()}</Td>
                      <Td>
                        <select
                          className="rounded-md border border-line bg-surface px-2 py-1 text-sm"
                          aria-label={`Preferred node of ${a}`}
                          value={v}
                          disabled={!can}
                          onChange={(e) => {
                            const p = { ...cur.preferred };
                            if (e.target.value === "") delete p[a];
                            else p[a] = e.target.value;
                            set({ preferred: p });
                          }}
                        >
                          <option value="">By Weight</option>
                          <option value="a">Node A</option>
                          <option value="b">Node B</option>
                        </select>
                      </Td>
                    </tr>
                  );
                })}
              </tbody>
            </Table>
          </Card>
          {probs.length > 0 && (
            <Callout tone="err" title="Fix These First">
              {probs.join(" ")}
            </Callout>
          )}
          <PageActionBar>
            <Button disabled={diff.length === 0 || save.isPending} onClick={() => setDraft(saved ?? null)}>
              Reset
            </Button>
            <Button variant="primary" disabled={!can || diff.length === 0 || probs.length > 0} onClick={() => setReview(true)}>
              Review & Deploy
            </Button>
            {diff.length > 0 && <Badge tone="warn">{diff.length} Unsaved {diff.length === 1 ? "Change" : "Changes"}</Badge>}
          </PageActionBar>
        </>
      )}
      {review && (
        <Dialog
          open
          onOpenChange={(o) => !o && setReview(false)}
          title="Review & Deploy"
          footer={
            <>
              <Button onClick={() => setReview(false)}>Cancel</Button>
              <Button variant="primary" loading={save.isPending} onClick={() => save.mutate()}>
                Deploy
              </Button>
            </>
          }
        >
          <div className="space-y-3 text-sm">
            <p>These values are written on Node A and then Node B and applied live. No node restarts and no tunnel drops; phones that attach afterwards follow the new split.</p>
            <ul className="list-disc space-y-1 pl-5">
              {diff.map((d) => (
                <li key={d}>{d}</li>
              ))}
            </ul>
          </div>
        </Dialog>
      )}
    </div>
  );
}

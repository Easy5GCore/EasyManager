// OS settings: disks and growing the root file system, swap, and kernel parameters (sysctl).
import { useEffect, useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { HardDriveUpload, Plus, Save, Trash2 } from "lucide-react";
import { Badge, Button, Callout, Card, CardHeader, Confirm, ErrorBox, Field, Input, Switch, Table, Td, Th } from "@/components/ui";
import { SystemTabStack } from "@/components/system/SystemTabStack";
import { Follow, Loading, mbWords, Problems, Row, useView, type PanelProps } from "@/components/os/common";
import { useChange } from "@/components/os/OsJob";
import { validateSwap, validSysctlKey } from "@/lib/osvalidate";

function DisksCard({ client, write }: PanelProps) {
  const q = useView(client, "os-storage", () => client.storage(), 15000);
  const change = useChange(client, [["os-storage"]]);
  const [ask, setAsk] = useState(false);
  const grow = useMutation({
    mutationFn: () => client.grow(q.data!.grow!),
    onSuccess: (r) => {
      setAsk(false);
      change.start(r);
    },
  });
  const d = q.data;
  return (
    <Loading q={q}>
      <Card>
        <CardHeader title="Disks" description="File systems and their free space." />
        <Table>
          <thead>
            <tr>
              <Th>Mount</Th>
              <Th>Device</Th>
              <Th>Size</Th>
              <Th>Free</Th>
              <Th>Used</Th>
            </tr>
          </thead>
          <tbody>
            {d?.disks.map((x) => {
              const used = x.total_mb ? Math.round(((x.total_mb - x.free_mb) / x.total_mb) * 100) : 0;
              return (
                <tr key={x.path}>
                  <Td className="mono">{x.path}</Td>
                  <Td className="mono">{x.device || "-"}</Td>
                  <Td>{mbWords(x.total_mb)}</Td>
                  <Td>{mbWords(x.free_mb)}</Td>
                  <Td>
                    <Badge tone={used >= 90 ? "err" : used >= 80 ? "warn" : "ok"}>{used}%</Badge>
                  </Td>
                </tr>
              );
            })}
          </tbody>
        </Table>
      </Card>
      <Card>
        <CardHeader title="Grow the Root File System" description="After the hypervisor made the disk bigger: extends the partition and the file system into the new space, online." />
        <div className="space-y-3 px-4 pb-4 text-[13px]">
          {d?.grow ? (
            <>
              <p>
                Root device: <span className="mono">{d.grow.device}</span> ({d.grow.fstype}).
              </p>
              {d.plan.length > 0 && <pre className="mono overflow-auto rounded-md border border-line bg-surface-2 p-3 text-[12px] whitespace-pre-wrap">{d.plan.join("\n")}</pre>}
            </>
          ) : (
            <p className="text-fg-muted">{d?.note || "Nothing to grow: the root file system fills its disk, or it is on LVM (grow that by hand)."}</p>
          )}
          <ErrorBox error={grow.error} />
          {write && d?.grow && (
            <div className="flex justify-end">
              <Button variant="primary" onClick={() => setAsk(true)}>
                <HardDriveUpload className="size-3.5" /> Grow
              </Button>
            </div>
          )}
        </div>
      </Card>
      <Follow client={client} change={change} what="storage change" />
      <Confirm open={ask} onOpenChange={setAsk} title="Grow the Root File System?" confirmLabel="Grow" loading={grow.isPending} onConfirm={() => grow.mutate()}>
        Runs the commands above. Growing is online and safe when the disk is bigger than the partition; take a snapshot first if the data matters.
      </Confirm>
    </Loading>
  );
}

function SwapCard({ client, write }: PanelProps) {
  const q = useView(client, "os-swap", () => client.swap(), 15000);
  const change = useChange(client, [["os-swap"]]);
  const [enabled, setEnabled] = useState(false);
  const [size, setSize] = useState("0");
  const [sw, setSw] = useState("");
  const [loaded, setLoaded] = useState("");
  useEffect(() => {
    if (q.data && loaded !== client.id) {
      setEnabled(q.data.settings.enabled);
      setSize(String(q.data.settings.size_mb || 1024));
      setSw(q.data.settings.swappiness === null ? "" : String(q.data.settings.swappiness));
      setLoaded(client.id);
    }
  }, [q.data, loaded, client.id]);
  const body = { enabled, size_mb: Number(size), swappiness: sw.trim() === "" ? null : Number(sw) };
  const problems = validateSwap(body);
  const save = useMutation({ mutationFn: () => client.putSwap(body), onSuccess: change.start });
  const d = q.data;
  return (
    <Loading q={q}>
      <Card>
        <CardHeader title="Swap" description="A swap file on the root file system, and how eagerly the kernel uses it." />
        <dl className="divide-y divide-line/70">
          <Row k="Swap in Use">{d ? (d.live_mb ? `${mbWords(d.live_mb)}${d.used_mb !== null ? `, ${mbWords(d.used_mb)} used` : ""}` : "None") : "-"}</Row>
          <Row k="Kernel Swappiness">{d?.current_swappiness ?? "-"}</Row>
        </dl>
        <div className="space-y-4 px-4 py-4">
          <div className="flex items-center gap-2 text-[13px]">
            <Switch checked={enabled} onCheckedChange={setEnabled} disabled={!write} label="Swap file" /> Use a Swap File
          </div>
          <div className="grid gap-4 md:grid-cols-2">
            <Field label="Size (MB)" hint="At least 64; the file must leave 512 MB free on /.">
              <Input className="mono" value={size} onChange={(e) => setSize(e.target.value)} disabled={!write || !enabled} />
            </Field>
            <Field label="Swappiness" hint="0 to 100; empty leaves the kernel's value.">
              <Input className="mono" value={sw} onChange={(e) => setSw(e.target.value)} disabled={!write} />
            </Field>
          </div>
          <Problems items={problems} />
          <ErrorBox error={save.error} />
          {write && (
            <div className="flex justify-end">
              <Button variant="primary" onClick={() => save.mutate()} loading={save.isPending} disabled={problems.length > 0}>
                <Save className="size-3.5" /> Save
              </Button>
            </div>
          )}
        </div>
      </Card>
      <Follow client={client} change={change} what="swap change" />
    </Loading>
  );
}

function SysctlCard({ client, write }: PanelProps) {
  const q = useView(client, "os-sysctl", () => client.sysctl(), 30000);
  const change = useChange(client, [["os-sysctl"]]);
  const [rows, setRows] = useState<{ k: string; v: string }[]>([]);
  const [loaded, setLoaded] = useState("");
  useEffect(() => {
    if (q.data && loaded !== client.id) {
      setRows(Object.entries(q.data.values).map(([k, v]) => ({ k, v })));
      setLoaded(client.id);
    }
  }, [q.data, loaded, client.id]);
  const keys = rows.map((r) => r.k.trim());
  const problems = [
    ...rows.filter((r) => !validSysctlKey(r.k)).map((r) => `"${r.k}" is not a kernel parameter name (like net.ipv4.ip_forward).`),
    ...keys.filter((k, i) => keys.indexOf(k) !== i).map((k) => `${k} is listed twice.`),
    ...rows.filter((r) => r.v.trim() === "").map((r) => `${r.k} needs a value.`),
  ];
  const save = useMutation({
    mutationFn: () => client.putSysctl(Object.fromEntries(rows.map((r) => [r.k.trim(), r.v.trim()]))),
    onSuccess: change.start,
  });
  return (
    <Loading q={q}>
      <Card>
        <CardHeader
          title="Kernel Parameters"
          description="Extra sysctl values, written to a file of their own and applied now. Values the product sets itself are not changed here."
          actions={
            write ? (
              <Button size="sm" onClick={() => setRows([...rows, { k: "", v: "" }])}>
                <Plus className="size-3.5" /> Add
              </Button>
            ) : undefined
          }
        />
        <div className="space-y-2 px-4 pb-4">
          {q.data?.fixed_file && (
            <Callout tone="info">
              The keys in <span className="mono">{q.data.fixed_file}</span> belong to the product and are refused here.
            </Callout>
          )}
          {rows.length === 0 && <p className="text-[13px] text-fg-muted">No extra values.</p>}
          {rows.map((r, i) => (
            <div key={i} className="grid grid-cols-[1fr_12rem_auto] gap-2">
              <Input className="mono" value={r.k} aria-label="Key" placeholder="net.core.somaxconn" disabled={!write} onChange={(e) => setRows(rows.map((x, j) => (j === i ? { ...x, k: e.target.value } : x)))} />
              <Input className="mono" value={r.v} aria-label="Value" disabled={!write} onChange={(e) => setRows(rows.map((x, j) => (j === i ? { ...x, v: e.target.value } : x)))} />
              {write && (
                <Button size="sm" aria-label="Remove" onClick={() => setRows(rows.filter((_, j) => j !== i))}>
                  <Trash2 className="size-3.5" />
                </Button>
              )}
            </div>
          ))}
          <Problems items={problems} />
          <ErrorBox error={save.error} />
          {write && (
            <div className="flex justify-end">
              <Button variant="primary" onClick={() => save.mutate()} loading={save.isPending} disabled={problems.length > 0}>
                <Save className="size-3.5" /> Save
              </Button>
            </div>
          )}
        </div>
      </Card>
      <Follow client={client} change={change} what="kernel parameter change" />
    </Loading>
  );
}

/** StoragePanel is Storage: disks, swap and kernel parameters. */
export function StoragePanel(p: PanelProps) {
  return (
    <SystemTabStack>
      <DisksCard {...p} />
      <SwapCard {...p} />
      <SysctlCard {...p} />
    </SystemTabStack>
  );
}

// Mock Restore: open a backup and see, without restoring anything, what a restore would change, per part, with a
// side-by-side diff of each item against the cluster now. The server keeps the comparison for 30 minutes and drops it
// (and the products' staged copies) when this view closes.
import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { ChevronDown, ChevronRight, ScanSearch } from "lucide-react";
import { api, errorMessage, unwrap, type Schemas } from "@/lib/api";
import {
  countChips,
  filterItems,
  hiddenCount,
  monacoLanguage,
  partStateLabel,
  statusLabel,
  statusTone,
  totalChanges,
} from "@/lib/preview";
import { Badge, Button, Callout, Dialog, Empty, ErrorBox, Field, Input, Spinner, Switch, Table, Td, Th } from "@/components/ui";
import { DiffViewer } from "@/components/monaco/editors";

type Result = Schemas["ClusterBackupPreviewResult"];
type Part = Schemas["ClusterBackupPreviewPart"];
type Item = Part["items"][number];

export interface MockTarget {
  id?: string;
  upload?: string;
  name: string;
}

/** MockRestore is the whole flow: the passphrase, the progress, then the view. Closing discards the comparison. */
export function MockRestore({ target, onClose, renderJob }: { target: MockTarget; onClose: () => void; renderJob: (job: number) => ReactNode }) {
  const [pass, setPass] = useState("");
  const [preview, setPreview] = useState<{ preview: string; job: number } | undefined>();
  const closing = useRef(false);

  const start = useMutation({
    mutationFn: () => unwrap(api.POST("/backups/preview", { body: { id: target.id, upload: target.upload, passphrase: pass } })),
    onSuccess: (r) => {
      setPass("");
      setPreview({ preview: r.preview, job: r.job_id });
    },
    onError: (e) => toast.error(errorMessage(e)),
  });

  const res = useQuery({
    queryKey: ["backups", "preview", preview?.preview],
    queryFn: () => unwrap(api.GET("/backups/preview/{preview}", { params: { path: { preview: preview!.preview } } })),
    enabled: !!preview,
    refetchInterval: (q) => (q.state.data?.state === "running" || !q.state.data ? 1500 : false),
    retry: false,
  });

  function close() {
    if (closing.current) return;
    closing.current = true;
    if (preview) void api.DELETE("/backups/preview/{preview}", { params: { path: { preview: preview.preview } } });
    onClose();
  }
  // Leaving the page drops it too (the server also expires it after 30 minutes).
  useEffect(() => {
    const id = preview?.preview;
    if (!id) return;
    return () => {
      if (!closing.current) void api.DELETE("/backups/preview/{preview}", { params: { path: { preview: id } } });
    };
  }, [preview?.preview]);

  if (!preview) {
    return (
      <Dialog
        open
        onOpenChange={(v) => !v && close()}
        title={`Mock Restore: ${target.name}`}
        description="Compares this backup with the cluster as it is now. Nothing is restored."
        footer={
          <>
            <Button onClick={close}>Cancel</Button>
            <Button variant="primary" disabled={!pass} loading={start.isPending} onClick={() => start.mutate()}>
              <ScanSearch className="size-4" />
              Compare
            </Button>
          </>
        }
      >
        <form
          onSubmit={(e) => {
            e.preventDefault();
            if (pass) start.mutate();
          }}
        >
          <Field label="Passphrase or Age Private Key" hint="Each product's part is opened on that product with its own one-time passphrase from inside the file.">
            <Input type="password" autoComplete="off" value={pass} onChange={(e) => setPass(e.target.value)} />
          </Field>
        </form>
      </Dialog>
    );
  }

  const data = res.data;
  if (!data || data.state === "running") {
    return (
      <Dialog open wide onOpenChange={(v) => !v && close()} title={`Mock Restore: ${target.name}`} description="Comparing each part with the cluster. Nothing is restored." footer={<Button onClick={close}>Cancel</Button>}>
        <ErrorBox error={res.error} className="mb-3" />
        {renderJob(preview.job)}
        {!res.error && <Spinner className="mt-3" />}
      </Dialog>
    );
  }
  return <PreviewView data={data} name={target.name} onClose={close} />;
}

/** PreviewView is the finished comparison: the banner, a section per part and the diff of the clicked item. */
function PreviewView({ data, name, onClose }: { data: Result; name: string; onClose: () => void }) {
  const [open, setOpen] = useState<{ part: Part; item: Item } | undefined>();
  const total = totalChanges(data.parts);
  return (
    <Dialog
      open
      full
      onOpenChange={(v) => !v && onClose()}
      title={`Mock Restore: ${name}`}
      description={`Cluster: ${data.cluster}, Changes: ${total}`}
      footer={<Button onClick={onClose}>Close and Discard</Button>}
    >
      <div className="space-y-4">
        <Callout tone="info" title="Nothing Is Restored">
          This compares the backup with the cluster as it is now; closing discards it.
        </Callout>
        {data.error && <ErrorBox error={new Error(data.error)} />}
        {data.parts.map((p) => (
          <PartSection key={p.kind} preview={data.preview} part={p} onOpen={(item) => setOpen({ part: p, item })} />
        ))}
      </div>
      {open && <ItemDiffDialog preview={data.preview} part={open.part} item={open.item} onClose={() => setOpen(undefined)} />}
    </Dialog>
  );
}

function PartSection({ preview: _preview, part, onOpen }: { preview: string; part: Part; onOpen: (i: Item) => void }) {
  const [expanded, setExpanded] = useState(part.counts.changed + part.counts.added + part.counts.removed > 0 || part.status !== "ok");
  const [showAll, setShowAll] = useState(false);
  const [text, setText] = useState("");
  const rows = useMemo(() => filterItems(part.items, { showAll, text }), [part.items, showAll, text]);
  const st = partStateLabel(part.status);
  return (
    <div className="rounded-lg border border-line">
      <button type="button" className="flex w-full flex-wrap items-center gap-2 px-4 py-3 text-left" onClick={() => setExpanded((v) => !v)} aria-expanded={expanded}>
        {expanded ? <ChevronDown className="size-4 text-fg-muted" /> : <ChevronRight className="size-4 text-fg-muted" />}
        <span className="text-sm font-semibold text-fg">{part.title}</span>
        <Badge tone={st.tone}>{st.label}</Badge>
        {part.status === "ok" && countChips(part.counts).map((c) => <Badge key={c.status} tone={c.tone}>{c.label}</Badge>)}
      </button>
      {expanded && (
        <div className="space-y-3 border-t border-line px-4 py-3">
          {part.notice && <Callout tone={part.status === "unsupported" ? "warn" : "info"}>{part.notice}</Callout>}
          {part.error && <ErrorBox error={new Error(part.error)} />}
          {part.status === "unsupported" && part.inspect_counts && (
            <div className="text-xs text-fg-muted">
              The product's own check says: {Object.entries(part.inspect_counts).map(([k, v]) => `${k}: ${String(v)}`).join(", ")}
            </div>
          )}
          {part.status === "ok" && (
            <>
              <div className="flex flex-wrap items-center gap-3">
                <div className="w-64">
                  <Input placeholder="Filter Items" aria-label="Filter Items" value={text} onChange={(e) => setText(e.target.value)} />
                </div>
                <label className="flex items-center gap-2 text-sm text-fg-muted">
                  <Switch checked={showAll} onCheckedChange={setShowAll} label="Show All" />
                  Show All{!showAll && hiddenCount(part.items) > 0 ? ` (${hiddenCount(part.items)} Kept or Unchanged Hidden)` : ""}
                </label>
              </div>
              {rows.length === 0 ? (
                <Empty title={part.items.length ? "No Matching Items" : "Nothing to Compare"}>
                  {showAll || text ? "No item matches the filter." : "A restore would change nothing in this part."}
                </Empty>
              ) : (
                <Table>
                  <thead>
                    <tr>
                      <Th>Item</Th>
                      <Th>Kind</Th>
                      <Th>Status</Th>
                      <Th>Summary</Th>
                    </tr>
                  </thead>
                  <tbody>
                    {rows.map((it) => (
                      <tr key={it.id} className={it.diffable ? "cursor-pointer hover:bg-surface-2" : ""} onClick={() => it.diffable && onOpen(it)} data-testid="preview-row">
                        <Td className="mono text-xs">{it.name}</Td>
                        <Td className="text-xs text-fg-muted">{it.kind}</Td>
                        <Td>
                          <Badge tone={statusTone(it.status)}>{statusLabel(it.status)}</Badge>
                        </Td>
                        <Td className="text-xs text-fg-muted">{it.summary}</Td>
                      </tr>
                    ))}
                  </tbody>
                </Table>
              )}
            </>
          )}
        </div>
      )}
    </div>
  );
}

function ItemDiffDialog({ preview, part, item, onClose }: { preview: string; part: Part; item: Item; onClose: () => void }) {
  const q = useQuery({
    queryKey: ["backups", "preview", preview, part.kind, item.id],
    queryFn: () => unwrap(api.GET("/backups/preview/{preview}/parts/{part}/items/{id}", { params: { path: { preview, part: part.kind, id: item.id } } })),
    retry: false,
  });
  const d = q.data;
  return (
    <Dialog
      open
      full
      onOpenChange={(v) => !v && onClose()}
      title={item.name}
      description={`${part.title}, Status: ${statusLabel(item.status)}, Left: Now, Right: Backup`}
      footer={<Button onClick={onClose}>Close</Button>}
    >
      <ErrorBox error={q.error} className="mb-3" />
      {q.isLoading && <Spinner />}
      {d && (
        <div className="flex flex-col gap-3">
          {d.masked && <Callout tone="info">Secrets are shown as keyed fingerprints. Equal fingerprints mean equal values; the values themselves never leave the host.</Callout>}
          {d.truncated && <Callout tone="warn">One side is longer than 1 MiB and is cut here.</Callout>}
          {d.note && <div className="text-xs text-fg-muted">{d.note}</div>}
          <div className="flex justify-between text-xs font-semibold text-fg-muted">
            <span>Now</span>
            <span>Backup</span>
          </div>
          <div className="h-[60vh] min-h-[320px]">
            <DiffViewer original={d.current} modified={d.backup} language={monacoLanguage(d.language)} path={item.id} />
          </div>
        </div>
      )}
    </Dialog>
  );
}

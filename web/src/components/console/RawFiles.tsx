// The raw view of a product node (Packet Core, IMS, DNS): every file the node's plan in force renders, read only,
// against the live file, and what an admin added on top of it. The node serves it in its standby scope too, so it
// works for the active node and the standby alike; EasyManager forwards the calls with the product's owner token
// (lib/standby.ts). Nothing here writes: an override is changed in the product's own Advanced mode (draft, review,
// deploy), where a hand edit of the live file always wins and a deploy merges.
import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Badge, Callout, Card, CardHeader, ErrorBox, Segmented, Spinner, Table, Td, Th } from "@/components/ui";
import { DiffViewer, RawEditor } from "@/components/monaco/editors";
import { errorMessage } from "@/lib/api";
import { standbyFetch, type StandbyProduct } from "@/lib/standby";
import { driftCount, editHint, groupFiles, monacoLanguage, stateBadge, type ConfigOverride, type RenderedFile, type RenderedView } from "@/lib/rawfiles";

type Node = "a" | "b";
type View = "diff" | "rendered" | "live";

function FileView({ product, node, file }: { product: StandbyProduct; node: Node; file: RenderedFile }) {
  const [view, setView] = useState<View>(file.drift ? "diff" : "rendered");
  const q = useQuery({
    queryKey: ["raw-file", product, node, file.path, file.rendered_sha256, file.live_sha256],
    queryFn: () => standbyFetch<RenderedFile>(product, node, `config/rendered/file?path=${encodeURIComponent(file.path)}`),
    retry: false,
  });
  const lang = monacoLanguage(file.language);
  const d = q.data;
  return (
    <Card>
      <CardHeader
        title={<span className="mono">{file.path}</span>}
        description={`${editHint(file.edit)}. Secrets are shown as placeholders.`}
        actions={
          <Segmented<View>
            value={view}
            onChange={setView}
            options={[
              { value: "diff", label: "Live Against Rendered" },
              { value: "rendered", label: "Rendered" },
              { value: "live", label: "Live" },
            ]}
          />
        }
      />
      <div className="space-y-2 px-4 py-3">
        {q.isLoading && <Spinner />}
        {q.error && <ErrorBox error={errorMessage(q.error)} />}
        {file.conflicts && file.conflicts.length > 0 && <Callout tone="warn" title="Conflicts">{file.conflicts.join("; ")}</Callout>}
        {file.notes && file.notes.length > 0 && <Callout tone="info" title="Notes">{file.notes.join(" ")}</Callout>}
        {d && view === "diff" && (
          <div className="h-[28rem] overflow-hidden rounded-md border border-line">
            <DiffViewer original={d.live ?? ""} modified={d.rendered ?? ""} language={lang} path={`/raw/${product}/${node}${file.path}`} />
          </div>
        )}
        {d && view === "rendered" && <RawEditor label={`Rendered ${file.path}`} language={lang} readOnly value={d.rendered ?? ""} onChange={() => undefined} height={448} />}
        {d && view === "live" && <RawEditor label={`Live ${file.path}`} language={lang} readOnly value={d.live ?? ""} onChange={() => undefined} height={448} />}
        <p className="mono text-[11px] text-fg-subtle">
          Rendered sha256: {file.rendered_sha256.slice(0, 16)}... Live sha256: {file.live_sha256 ? `${file.live_sha256.slice(0, 16)}...` : "none"}
        </p>
      </div>
    </Card>
  );
}

function Overrides({ product, node }: { product: StandbyProduct; node: Node }) {
  const q = useQuery({ queryKey: ["raw-overrides", product, node], queryFn: () => standbyFetch<ConfigOverride[]>(product, node, "config/overrides"), refetchInterval: 15000, retry: false });
  return (
    <Card>
      <CardHeader title="Overrides" description="What was added on top of the rendering. Change them in the product's own Advanced mode: a hand edit of the live file wins, drafts rebase and a deploy merges." />
      <div className="px-4 py-3">
        {q.isLoading ? <Spinner /> : q.error ? <ErrorBox error={errorMessage(q.error)} /> : (q.data ?? []).length === 0 ? (
          <p className="text-[13px] text-fg-muted">Nothing is overridden: every file is what the plan renders.</p>
        ) : (
          <Table>
            <thead><tr><Th>Kind</Th><Th>Target</Th><Th>What</Th><Th>Changed Through</Th></tr></thead>
            <tbody>
              {(q.data ?? []).map((o) => (
                <tr key={`${o.kind}:${o.target}`}>
                  <Td>{o.kind.replaceAll("_", " ")}{o.stale && <Badge tone="warn" className="ml-2">Stale</Badge>}</Td>
                  <Td className="mono">{o.target}</Td>
                  <Td>{o.summary}</Td>
                  <Td className="text-[12px] text-fg-muted">{o.read_only ? o.read_only_why || "Read only" : o.edit_via.join(", ")}</Td>
                </tr>
              ))}
            </tbody>
          </Table>
        )}
      </div>
    </Card>
  );
}

function GroupRows({ name, files, picked, onPick }: { name: string; files: RenderedFile[]; picked: string | null; onPick: (p: string) => void }) {
  return (
    <>
      <tr><td colSpan={3} className="label-caps pt-3 pb-1">{name}</td></tr>
      {files.map((f) => {
        const b = stateBadge(f.state);
        return (
          <tr key={f.path} className={picked === f.path ? "bg-accent-soft" : undefined}>
            <Td><button className="mono text-left text-accent hover:underline" onClick={() => onPick(f.path)}>{f.path}</button></Td>
            <Td><Badge tone={b.tone}>{b.label}</Badge></Td>
            <Td className="text-[12px] text-fg-muted">{editHint(f.edit)}</Td>
          </tr>
        );
      })}
    </>
  );
}

/** ProductRawFiles is the Raw Files page of one node of a product. */
export function ProductRawFiles({ product, node }: { product: StandbyProduct; node: Node }) {
  const [picked, setPicked] = useState<string | null>(null);
  const q = useQuery({
    queryKey: ["raw-files", product, node],
    queryFn: () => standbyFetch<RenderedView>(product, node, "config/rendered?hashes_only=true"),
    refetchInterval: 15000,
    retry: false,
  });
  const files = q.data?.files ?? [];
  const file = files.find((f) => f.path === picked);
  return (
    <div className="min-h-0 flex-1 space-y-4 overflow-auto p-4" data-raw-files={`${product}-${node}`}>
      <Callout tone="info" title="Rendered Files, Read Only">
        Every file the node's plan in force renders, with the live file beside it. Drift means the live file differs: a hand edit is kept on the next deploy, a rendering that changed is written. This view never writes.
      </Callout>
      {q.isLoading ? <Spinner /> : q.error ? <ErrorBox error={errorMessage(q.error)} /> : q.data && !q.data.deployed ? (
        <Callout tone="warn" title="Nothing Deployed Yet">The node has no plan in force, so it renders no files.</Callout>
      ) : (
        <Card>
          <CardHeader title="Files" description={`${files.length} rendered, ${driftCount(files)} differ from the live file.`} />
          <div className="px-4 py-3">
            <Table>
              <thead><tr><Th>File</Th><Th>State</Th><Th>Changed By</Th></tr></thead>
              <tbody>
                {groupFiles(files).map((g) => (
                  <GroupRows key={g.name} name={g.name} files={g.files} picked={picked} onPick={setPicked} />
                ))}
              </tbody>
            </Table>
          </div>
        </Card>
      )}
      {file && <FileView product={product} node={node} file={file} />}
      <Overrides product={product} node={node} />
    </div>
  );
}

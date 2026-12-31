// A kit node's managed files (the ePDG, the Wi-Fi gateway): the files deploy/ wrote, which were edited by hand, a Monaco editor for
// the few that are safe to edit, the newer rendering the kit kept next to an edited file, and the two answers that
// resolve it (adopt the kit's version, or discard it and keep the edit). A re-render never overwrites a hand edit.
import { useEffect, useState } from "react";
import { useKit } from "@/components/console/KitContext";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { Badge, Button, Callout, Card, CardHeader, Confirm, ErrorBox, Segmented, Spinner, Table, Td, Th } from "@/components/ui";
import { DiffViewer, RawEditor } from "@/components/monaco/editors";
import { errorMessage } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { CLUSTER_CONTROL } from "@/lib/permissions";
import { kitFetch, type EpdgNode } from "@/lib/epdg";
import { fileState, filePath, keptCount, keptPath, type EpdgFileContent, type EpdgFileList } from "@/lib/epdgfiles";
import { monacoLanguage } from "@/lib/rawfiles";

type View = "edit" | "base" | "new";

/** EpdgFileEditor opens one file: edit (when writable), against the kit's last version, against the kept new one. */
export function EpdgFileEditor({ node, path, onChanged, readOnlyView }: { node: EpdgNode; path: string; onChanged?: () => void; readOnlyView?: boolean }) {
  const kit = useKit();
  const control = useCan()(CLUSTER_CONTROL);
  const qc = useQueryClient();
  const q = useQuery({ queryKey: [kit + "-file", node, path], queryFn: () => kitFetch<EpdgFileContent>(kit, node, filePath(path)), retry: false });
  const [text, setText] = useState<string | null>(null);
  const [view, setView] = useState<View>("edit");
  const [ask, setAsk] = useState<"adopt" | "discard" | null>(null);
  useEffect(() => {
    setText(null);
    setView("edit");
  }, [node, path]);
  const d = q.data;
  const refresh = () => {
    void qc.invalidateQueries({ queryKey: [kit + "-file", node, path] });
    void qc.invalidateQueries({ queryKey: [kit + "-files", node] });
    onChanged?.();
  };
  const save = useMutation({
    mutationFn: () => kitFetch(kit, node, filePath(path), { method: "PUT", body: { content: text ?? "", hash: d?.sha256 } }),
    onSuccess: () => {
      toast.success("Saved as a hand edit: a re-render keeps it. Restart the service for it to take effect.");
      setText(null);
      refresh();
    },
  });
  const resolve = useMutation({
    mutationFn: (action: "adopt" | "discard") => kitFetch(kit, node, keptPath(path), { method: "POST", body: { action, hash: d?.new_sha256 } }),
    onSuccess: () => {
      setAsk(null);
      setText(null);
      refresh();
    },
  });
  if (q.isLoading) return <Spinner className="m-3" />;
  if (q.error) return <ErrorBox error={errorMessage(q.error)} />;
  if (!d) return null;
  const lang = monacoLanguage(d.language);
  const canEdit = control && d.writable && !readOnlyView;
  const opts: { value: View; label: string }[] = [{ value: "edit", label: canEdit ? "Edit" : "Live" }];
  if (d.base !== undefined && d.state === "hand_edited") opts.push({ value: "base", label: "Against The Kit's Version" });
  if (d.new !== undefined) opts.push({ value: "new", label: "Against The Kept New Version" });
  const s = fileState(d.state);
  return (
    <Card>
      <CardHeader
        title={<span className="mono">{d.path}</span>}
        description={<><Badge tone={s.tone}>{s.label}</Badge> {d.writable ? `Restart ${d.applies || "the service"} after an edit.` : "Read only here: change it through the settings."}</>}
        actions={opts.length > 1 ? <Segmented<View> value={view} onChange={setView} options={opts} /> : undefined}
      />
      <div className="space-y-2 px-4 py-3">
        {d.new_pending && (
          <Callout tone="warn" title="A Newer Version Is Waiting">
            The kit rendered a newer version of this file and kept your edited one. Adopt it to replace the file (your edit is lost), or discard it and keep your edit.
            {control && (
              <span className="mt-2 flex gap-2">
                {d.writable && <Button size="sm" onClick={() => { resolve.reset(); setAsk("adopt"); }}>Adopt The New Version</Button>}
                <Button size="sm" onClick={() => { resolve.reset(); setAsk("discard"); }}>Discard It, Keep My Edit</Button>
              </span>
            )}
          </Callout>
        )}
        {view === "edit" && <RawEditor label={`File ${d.path}`} language={lang} readOnly={!canEdit} value={text ?? d.content} onChange={setText} height={420} />}
        {view === "base" && (
          <div className="h-[26rem] overflow-hidden rounded-md border border-line">
            <DiffViewer original={d.base ?? ""} modified={d.content} language={lang} path={`/epdg-file/${node}${d.path}`} />
          </div>
        )}
        {view === "new" && (
          <div className="h-[26rem] overflow-hidden rounded-md border border-line">
            <DiffViewer original={d.content} modified={d.new ?? ""} language={lang} path={`/epdg-file-new/${node}${d.path}`} />
          </div>
        )}
        {canEdit && view === "edit" && (
          <div className="flex items-center gap-2">
            <Button variant="primary" disabled={text === null || text === d.content} loading={save.isPending} onClick={() => save.mutate()}>Save As A Hand Edit</Button>
            {text !== null && <Button onClick={() => setText(null)}>Revert Changes</Button>}
          </div>
        )}
        <ErrorBox error={save.error ? errorMessage(save.error) : undefined} />
      </div>
      <Confirm
        open={ask !== null}
        onOpenChange={(o) => !o && setAsk(null)}
        danger={ask === "adopt"}
        title={ask === "adopt" ? "Adopt The Kit's New Version?" : "Discard The New Version?"}
        confirmLabel={ask === "adopt" ? "Adopt" : "Discard"}
        loading={resolve.isPending}
        onConfirm={() => ask && resolve.mutate(ask)}
      >
        {ask === "adopt" ? "The file becomes the kit's new version and your hand edit is lost." : "Your hand edit stays. The kit writes a new version next to it again on the next render if the file still differs."}
        <ErrorBox error={resolve.error ? errorMessage(resolve.error) : undefined} className="mt-3" />
      </Confirm>
    </Card>
  );
}

/** FilesTab is the Managed Files page of one node. */
export function FilesTab({ node }: { node: EpdgNode }) {
  const kit = useKit();
  const q = useQuery({ queryKey: [kit + "-files", node], queryFn: () => kitFetch<EpdgFileList>(kit, node, "/api/v1/files"), refetchInterval: 15000, retry: false });
  const [picked, setPicked] = useState<string | null>(null);
  useEffect(() => setPicked(null), [node]);
  const files = q.data?.files ?? [];
  return (
    <div className="space-y-4">
      <Callout tone="info" title="The Files The Kit Wrote">
        A file you edit here is kept: a re-render never overwrites it and writes its own version next to it for you to adopt or discard. Network files, units, FRR and sysctl are shown read only; they change through the settings, which confirm a network change.
      </Callout>
      {q.isLoading ? <Spinner /> : q.error ? <ErrorBox error={errorMessage(q.error)} /> : (
        <Card>
          <CardHeader title="Files" description={`${files.length} on Node ${node.toUpperCase()}, ${keptCount(files)} with a newer version waiting.`} />
          <div className="px-4 py-3">
            <Table>
              <thead><tr><Th>File</Th><Th>Kind</Th><Th>State</Th><Th>Editable</Th></tr></thead>
              <tbody>
                {files.map((f) => {
                  const s = fileState(f.state);
                  return (
                    <tr key={f.path} className={picked === f.path ? "bg-accent-soft" : undefined}>
                      <Td><button className="mono text-left text-accent hover:underline" onClick={() => setPicked(f.path)}>{f.path}</button></Td>
                      <Td>{f.kind}</Td>
                      <Td><Badge tone={s.tone}>{s.label}</Badge>{f.new_pending && <Badge tone="warn" className="ml-2">New Version Waiting</Badge>}</Td>
                      <Td>{f.writable ? "Yes" : "No"}</Td>
                    </tr>
                  );
                })}
              </tbody>
            </Table>
          </div>
        </Card>
      )}
      {picked && <EpdgFileEditor node={node} path={picked} />}
    </div>
  );
}

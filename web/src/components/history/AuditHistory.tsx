// AuditHistory: a page's History when its settings have no versioned
// store: the audit log's records for the page's actions, newest first,
// filtered by area. Read-only (no rollback); needs audit.read.
import { useMemo, useState } from "react";
import { useQueries } from "@tanstack/react-query";
import { History } from "lucide-react";
import { api, unwrap, type AuditRecord } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { fmtRelative, fmtTime } from "@/lib/utils";
import type { AuditEntry, AuditGroup } from "@/lib/systemhistory";
import { Badge, Button, Dialog, Empty, ErrorBox, Segmented, Spinner, Table, Td, Th } from "@/components/ui";

type Props = {
  /** The dialog's title, e.g. "System history". */
  title: string;
  /** What the history holds, said in the dialog. */
  description: string;
  groups: AuditGroup[];
  /** The group shown first ("all" for every one). */
  initial?: string;
  describe: (r: AuditEntry) => { what: string; detail: string };
};

/** The History button for a page header; hidden without audit.read. */
export function AuditHistoryButton(props: Props) {
  const can = useCan();
  const [open, setOpen] = useState(false);
  if (!can("audit.read")) return null;
  return (
    <>
      <Button variant="outline" size="sm" onClick={() => setOpen(true)} title="Who changed these settings and when, from the audit log">
        <History className="size-3.5" /> History
      </Button>
      {open && <AuditHistoryDialog {...props} onClose={() => setOpen(false)} />}
    </>
  );
}

function AuditHistoryDialog({ title, description, groups, initial, describe, onClose }: Props & { onClose: () => void }) {
  const [group, setGroup] = useState(initial && groups.some((g) => g.key === initial) ? initial : "all");
  const actions = useMemo(() => [...new Set(groups.flatMap((g) => g.actions))], [groups]);
  const qs = useQueries({
    queries: actions.map((action) => ({
      queryKey: ["audit", action],
      queryFn: () => unwrap(api.GET("/audit", { params: { query: { action, limit: 100 } } })),
    })),
  });
  const loading = qs.some((q) => q.isLoading);
  const error = qs.find((q) => q.error)?.error;
  const rows = useMemo(() => {
    const seen = new Map<number, AuditRecord>();
    for (const q of qs) for (const r of q.data ?? []) seen.set(r.id, r);
    const shown = group === "all" ? actions : (groups.find((g) => g.key === group)?.actions ?? []);
    return [...seen.values()].filter((r) => shown.some((a) => r.action.startsWith(a))).sort((a, b) => b.id - a.id);
  }, [qs, group, groups, actions]);
  return (
    <Dialog open onOpenChange={(v) => !v && onClose()} wide title={title} description={description}>
      <div className="mb-3 flex justify-center">
        <Segmented
          value={group}
          onChange={setGroup}
          options={[{ value: "all", label: "All" }, ...groups.map((g) => ({ value: g.key, label: g.label }))]}
        />
      </div>
      <ErrorBox error={error} />
      {loading && <Spinner className="m-4" />}
      {!loading && rows.length === 0 && (
        <Empty icon={<History className="size-6" />} title="Nothing yet">
          Changes appear here once someone makes one.
        </Empty>
      )}
      {rows.length > 0 && (
        <div className="max-h-[60vh] overflow-auto rounded-md border border-line">
          <Table>
            <thead>
              <tr>
                <Th>When</Th>
                <Th>Who</Th>
                <Th>What</Th>
                <Th>Result</Th>
              </tr>
            </thead>
            <tbody>
              {rows.map((r) => {
                const w = describe(r);
                const ok = r.result === "success";
                return (
                  <tr key={r.id}>
                    <Td className="whitespace-nowrap text-[12.5px] text-fg-muted" title={fmtTime(r.ts)}>
                      {fmtRelative(r.ts)}
                    </Td>
                    <Td className="text-[12.5px]">{r.actor_name || "—"}</Td>
                    <Td className="text-[12.5px]">
                      <div>{w.what}</div>
                      {w.detail && <div className="text-fg-muted [overflow-wrap:anywhere]">{w.detail}</div>}
                      {!ok && r.error && <div className="text-err [overflow-wrap:anywhere]">{r.error}</div>}
                    </Td>
                    <Td>
                      <Badge tone={ok ? "ok" : "err"}>{ok ? "done" : r.result === "denied" ? "refused" : "failed"}</Badge>
                    </Td>
                  </tr>
                );
              })}
            </tbody>
          </Table>
        </div>
      )}
    </Dialog>
  );
}

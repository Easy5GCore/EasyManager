// An ePDG node's own log files: the build log of its images and the management API's audit log.
import { useState } from "react";
import { useKit } from "@/components/console/KitContext";
import { useQuery } from "@tanstack/react-query";
import { RefreshCw } from "lucide-react";
import { Button, Card, CardHeader, ErrorBox, Field, Input, Segmented } from "@/components/ui";
import { kitFetch, type EpdgNode } from "@/lib/epdg";

type Which = "build" | "audit";

export function EpdgLogFiles({ node }: { node: EpdgNode }) {
  const kit = useKit();
  const [which, setWhich] = useState<Which>("audit");
  const [lines, setLines] = useState("200");
  const q = useQuery({
    queryKey: [kit + "-logfile", node, which, lines],
    queryFn: () => kitFetch<string>(kit, node, `/api/v1/logs/files/${which}?lines=${Math.min(2000, Math.max(1, Number(lines) || 200))}`, { text: true }),
    retry: false,
  });
  return (
    <Card>
      <CardHeader
        title="Log Files"
        description="The audit log lists every change made through the node's management API; the build log is the last image build."
        actions={
          <Button size="sm" onClick={() => void q.refetch()} loading={q.isFetching}>
            <RefreshCw className="size-3.5" /> Refresh
          </Button>
        }
      />
      <div className="space-y-3 px-4 pb-4">
        <div className="flex flex-wrap items-end gap-4">
          <Segmented<Which> value={which} onChange={setWhich} options={[{ value: "audit", label: "Audit Log" }, { value: "build", label: "Build Log" }]} />
          <Field label="Lines" hint="1 to 2000">
            <Input className="mono w-28" value={lines} onChange={(e) => setLines(e.target.value.replace(/\D/g, ""))} />
          </Field>
        </div>
        <ErrorBox error={q.error} />
        <pre className="mono max-h-[32rem] overflow-auto rounded-md border border-line bg-surface-2 p-3 text-[12px] whitespace-pre-wrap">{q.data ?? (q.isFetching ? "Loading..." : "")}</pre>
      </div>
    </Card>
  );
}

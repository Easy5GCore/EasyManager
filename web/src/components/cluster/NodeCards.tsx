// The Cluster page's cards: one node of the cluster (its stored and live
// facts), and EasyManager itself, a single node that is not part
// of any pair.
import type { ReactNode } from "react";
import { Boxes, Server } from "lucide-react";
import { ageWords } from "@/lib/cluster";
import { readingWords, uptimeWords, type FleetViewLike, type NodeRow } from "@/lib/fleet";
import { cn, fmtTime } from "@/lib/utils";
import { Badge, Card, CardHeader, Tip } from "@/components/ui";
import { OpenButton, OwnerChip } from "@/components/cluster/Ownership";

type Tone = "ok" | "warn" | "err" | "info" | "neutral";

/** The diagram's role colours: active green, standby blue, down red, not known grey. */
export const roleBadgeTone = (t: string): Tone => (t === "standby" ? "info" : (t as Tone));

function Rows({ rows }: { rows: [string, ReactNode, boolean?][] }) {
  return (
    <dl className="divide-y divide-line/70">
      {rows.map(([k, v, mono]) => (
        <div key={k} className="grid grid-cols-[9.5rem_1fr] gap-3 px-4 py-1.5 text-[13px]">
          <dt className="text-fg-muted">{k}</dt>
          <dd className={cn("min-w-0 break-words", mono && v !== "—" && "mono text-[12.5px]")}>{v}</dd>
        </div>
      ))}
    </dl>
  );
}

/** NodeCard is one node: the facts EasyManager holds for it, the live ones over them. */
export function NodeCard({ n, now, v }: { n: NodeRow; now: number; v: FleetViewLike }) {
  const seen = ageWords(n.lastSeen, now);
  return (
    <Card data-node={n.key}>
      <CardHeader
        title={
          <span className="flex flex-wrap items-center gap-2">
            {n.title}
            <Badge tone={roleBadgeTone(n.roleTone)}>Role: {n.roleWord}</Badge>
            <Tip content={n.health.why}>
              <span>
                <Badge tone={n.health.tone}>Health: {n.health.word}</Badge>
              </span>
            </Tip>
            <OwnerChip v={v} kind={n.kind} />
          </span>
        }
        actions={<OpenButton v={v} kind={n.kind} node={n.letter} />}
        description={
          <>
            <span className="mono">{n.hostname || "Host Name Not Known"}</span>, {n.product}. Make Active is on this node's box in the diagram above.
          </>
        }
      />
      <Rows
        rows={[
          ["MGMT", n.management || "—", true],
          ["Transit", n.transit || "—", true],
          [n.kind === "dns" ? "NS /32" : n.kind === "epdg" ? "Loopback" : "BGP /32", n.loopback || "—", true],
          ["ha0 Link", n.link || "—", true],
          ["Version", n.version || "—", true],
          ["API", n.apiUrl || "—", true],
          ...(n.certPin ? ([["Certificate Pin", n.certPin, true]] as [string, ReactNode, boolean][]) : []),
          ["Last Heard", seen || "—"],
          ["Source", n.live ? "The Core's Live View" : "Stored at the Last Good Poll"],
        ]}
      />
    </Card>
  );
}

/** ManagerCard is EasyManager itself: one node, never paired, outside the cluster's data path. */
export function ManagerCard({ v, className }: { v: FleetViewLike; className?: string }) {
  const m = v.manager;
  return (
    <Card className={className} data-node="manager">
      <CardHeader
        title={
          <span className="flex flex-wrap items-center gap-2">
            <Boxes className="size-4 text-accent" aria-hidden />
            EasyManager
            <Badge tone="ok">Role: Single</Badge>
            <Badge tone="neutral">Pair: None</Badge>
          </span>
        }
        description="This host: one VM, not paired. It owns the cluster's management, never its traffic: the cluster runs on while it is down."
      />
      <Rows
        rows={[
          ["Host Name", m.hostname || "—", true],
          ["MGMT", m.management || "—", true],
          ["Version", m.version || "—", true],
          ["Uptime", uptimeWords(m.uptime_seconds)],
          ["Database", <Badge key="db" tone={m.db_ok ? "ok" : "err"}>{m.db_ok ? "OK" : "Not Answering"}</Badge>],
          [
            "Last Poll",
            v.adopted ? (
              <span key="lp" className="flex flex-wrap items-center gap-2">
                <Badge tone={m.last_poll_ok ? "ok" : "err"}>{m.last_poll_ok ? "OK" : "Failed"}</Badge>
                {m.last_poll_at ? <span className="text-fg-muted">{fmtTime(m.last_poll_at)}</span> : null}
              </span>
            ) : (
              "No Cluster Adopted"
            ),
          ],
          ["Reads From", v.adopted ? readingWords(v) || "The Adopted Core Node" : "Nothing Yet: No Cluster Adopted"],
        ]}
      />
    </Card>
  );
}

/** NodeListIcon is the side list's icon of a node, in its role colour. */
export function NodeListIcon({ tone }: { tone: string }) {
  const c = { ok: "text-ok", info: "text-info", err: "text-err", warn: "text-warn", neutral: "text-fg-subtle" }[roleBadgeTone(tone)];
  return <Server className={cn("size-3.5 shrink-0", c)} aria-hidden />;
}

/** ManagerStrip draws EasyManager beside the cluster: a single node, in no pair, reading the core. */
export function ManagerStrip({ v }: { v: FleetViewLike }) {
  const m = v.manager;
  return (
    <div className="mb-3 flex flex-wrap items-center gap-x-4 gap-y-1.5 rounded-lg border border-accent/40 bg-accent-soft px-3 py-2 text-[12.5px]" data-node="manager-strip">
      <span className="flex items-center gap-1.5 font-semibold text-fg">
        <Boxes className="size-4 text-accent" aria-hidden />
        EasyManager
      </span>
      <Badge tone="ok">Role: Single</Badge>
      <Badge tone="neutral">Pair: None</Badge>
      <span className="text-fg-muted">
        Host: <span className="mono text-fg">{m.hostname || "—"}</span>
      </span>
      <span className="text-fg-muted">
        MGMT: <span className="mono text-fg">{m.management || "—"}</span>
      </span>
      <span className="text-fg-muted">
        Version: <span className="mono text-fg">{m.version || "—"}</span>
      </span>
      <span className="text-fg-muted">
        Reads From: <span className="text-fg">{v.adopted ? readingWords(v) || "The Adopted Core Node" : "Nothing Yet"}</span>
      </span>
      <Badge tone={m.db_ok === false ? "err" : "ok"}>Database: {m.db_ok === false ? "Not Answering" : "OK"}</Badge>
      <Badge tone={v.adopted ? (m.last_poll_ok ? "ok" : "err") : "neutral"}>Last Poll: {v.adopted ? (m.last_poll_ok ? "OK" : "Failed") : "None"}</Badge>
    </div>
  );
}

// The Cluster page's cards: one node of the cluster (its stored and live
// facts, read-only), and EasyManager itself, a single node that is not part
// of any pair.
import type { ReactNode } from "react";
import { Boxes, Server } from "lucide-react";
import { ageWords } from "@/lib/cluster";
import type { FleetViewLike, NodeRow } from "@/lib/fleet";
import { cn } from "@/lib/utils";
import { Badge, Button, Card, CardHeader, Tip } from "@/components/ui";

type Tone = "ok" | "warn" | "err" | "info" | "neutral";

/** The diagram's role colours: active green, standby blue, down red, not known grey. */
export const roleBadgeTone = (t: string): Tone => (t === "standby" ? "info" : (t as Tone));

/** The Make Active tooltip while EasyManager only reads the cluster. */
export const CONTROL_LATER = "Coming in Control: this release of EasyManager reads the cluster only. Switch the pair from any of its hosts' HA pages meanwhile.";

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
export function NodeCard({ n, now }: { n: NodeRow; now: number }) {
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
          </span>
        }
        description={
          <>
            <span className="mono">{n.hostname || "Host Name Not Known"}</span>, {n.product}
          </>
        }
        actions={
          <Tip content={CONTROL_LATER}>
            <span>
              <Button size="sm" disabled aria-label={`Make ${n.title} Active: coming in Control`}>
                Make Active
              </Button>
            </span>
          </Tip>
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
          ["Reads", v.adopted ? "The Packet Core's Cluster View" : "Nothing Yet: No Cluster Adopted"],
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
      <span className="text-fg-muted">Reads: The Packet Core's Cluster View (GET Only)</span>
    </div>
  );
}

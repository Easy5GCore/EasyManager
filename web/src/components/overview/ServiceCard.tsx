// The Overview's Radio and Voice card: 4G, 5G, data, VoLTE, VoNR, VoWiFi and
// SMS at a glance (GET /overview/service). Each tile has a status dot, a big
// number and "Label: Value" lines, and opens the product's page in the console.
import { Link } from "@tanstack/react-router";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect } from "react";
import { socket } from "@/lib/ws";
import { useSocketUp } from "@/lib/useSocketUp";
import { RadioTower } from "lucide-react";
import { api, unwrap } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { CLUSTER_READ } from "@/lib/permissions";
import { cn } from "@/lib/utils";
import { serviceAge, serviceStale, serviceUpdated, hintLine, hintTone, serviceNumber, servicePath, serviceSummary, serviceTip, serviceTone, serviceWord, type ServiceFeatureLike } from "@/lib/servicecard";
import { Badge, Dot, Tip } from "@/components/ui";
import { useNow } from "@/components/cluster/useCluster";
import { normServiceOverview } from "@/lib/fleetnorm";
import { Split, SplitCard } from "./parts";

const fetchCard = async () => normServiceOverview(await unwrap(api.GET("/overview/service")));

const hintClass = { ok: "text-ok", warn: "text-warn", err: "text-err", neutral: "text-fg-muted" } as const;

export function ServiceTile({ f, stale }: { f: ServiceFeatureLike; stale?: boolean }) {
  const tone = serviceTone(stale ? "unknown" : f.state);
  const hints = (f.hints ?? []).slice(0, 2);
  return (
    <Link
      // eslint-disable-next-line @typescript-eslint/no-explicit-any
      to={servicePath(f.key) as any}
      className={cn("block min-w-0 bg-surface px-4 py-3 transition-colors hover:bg-surface-2/60", stale && "opacity-50")}
      data-stale={stale ? "true" : undefined}
      data-testid={`service-${f.key}`}
      data-state={f.state}
    >
      <Tip content={serviceTip(f)}>
        <div className="min-w-0">
          <div className="flex items-center gap-2">
            <Dot tone={tone} />
            <span className="label-caps truncate">{f.label}</span>
            <span className={cn("ml-auto text-[11.5px]", hintClass[tone])}>{stale ? "Stale" : serviceWord(f.state)}</span>
          </div>
          <p className={cn("mt-1.5 text-[26px] leading-8 font-semibold tracking-tight tabular-nums", (stale || f.state === "unknown") && "text-fg-subtle")}>
            {serviceNumber(f)}
            {f.unit && <span className="ml-1.5 text-[12px] font-normal text-fg-subtle">{f.unit}</span>}
          </p>
          <div className="mt-0.5 min-h-9 text-[12px] leading-4.5">
            {hints.length === 0 && f.note && <p className="truncate text-fg-muted">{f.note}</p>}
            {hints.map((h) => (
              <p key={h.label + h.value} className={cn("truncate", hintClass[hintTone(h.tone)])}>
                {hintLine(h)}
              </p>
            ))}
          </div>
        </div>
      </Tip>
    </Link>
  );
}

/** ServiceCard reads GET /overview/service every 10 s. */
export function ServiceCard() {
  const can = useCan();
  const qc = useQueryClient();
  const up = useSocketUp();
  const enabled = can(CLUSTER_READ);
  const key = ["overview", "service"];
  type Card = Awaited<ReturnType<typeof fetchCard>>;
  // The server pushes the card on status:service when a value changed, and a
  // "checked" event (its time only) after every read: no refetch while the socket is up.
  useEffect(() => {
    if (!enabled) return;
    return socket.subscribe("status:service", (e) => {
      if (e.type === "changed") qc.setQueryData(key, e.data as Card);
      else if (e.type === "checked") {
        const at = (e.data as { checked_at?: string } | undefined)?.checked_at;
        if (at) qc.setQueryData(key, (old: Card | undefined) => (old ? { ...old, checked_at: at } : old));
      }
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [enabled, qc]);
  const q = useQuery({
    queryKey: key,
    queryFn: fetchCard,
    enabled,
    refetchInterval: up ? false : 5_000,
  });
  const now = useNow();
  const d = q.data;
  if (!d || !d.adopted) return null;
  const features = d.features as ServiceFeatureLike[];
  const sum = serviceSummary(features);
  const age = serviceAge(d.checked_at, now);
  const stale = serviceStale(age, d.interval_seconds);
  const bad = d.sources.filter((s) => !s.ok);
  return (
    <SplitCard
      className="mb-4"
      icon={<RadioTower />}
      title="Radio and Voice"
      badge={<Badge tone={sum.tone}>{sum.text}</Badge>}
      link={
        <span className="flex items-center gap-3 text-[12px]">
          {bad.length > 0 && <span className="text-warn">{bad.map((s) => (s.product === "ims" ? "EasyIMS" : "Packet Core")).join(", ")}: Not Reported</span>}
          {d.checked_at && <span className={stale ? "text-warn" : "text-fg-muted"}>{serviceUpdated(age)}</span>}
        </span>
      }
    >
      <Split className="grid-cols-2 sm:grid-cols-3 lg:grid-cols-4 xl:grid-cols-7">
        {features.map((f) => (
          <ServiceTile key={f.key} f={f} stale={stale} />
        ))}
      </Split>
    </SplitCard>
  );
}

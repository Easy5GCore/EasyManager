// The host card of the Overview page: load, memory, disk and uptime of the
// EasyManager host (GET /system).
import { Link } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import { Gauge } from "lucide-react";
import { api, unwrap } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { fmtBytes, fmtDuration } from "@/lib/utils";
import { Cell, Meter, N, Split, SplitCard, drill } from "@/components/overview/parts";

/** useSystem reads GET /system (needs system.read). */
export function useSystem(refetchInterval = 10_000) {
  const can = useCan();
  return useQuery({
    queryKey: ["system"],
    queryFn: () => unwrap(api.GET("/system")),
    enabled: can("system.read"),
    refetchInterval,
  });
}

export function HostCard() {
  const can = useCan();
  const sys = useSystem();
  if (!can("system.read")) return null;
  const h = sys.data?.host;
  const memUsed = h ? h.mem_total - h.mem_available : 0;
  const disk = h?.disks?.[0];
  return (
    <SplitCard
      className="mb-4"
      icon={<Gauge />}
      title="Host"
      link={
        <Link to="/system" className={drill}>
          System
        </Link>
      }
    >
      <Split className="grid-cols-2 xl:grid-cols-4">
        <Cell
          label="Load"
          value={h ? h.load1.toFixed(2) : "—"}
          muted={!h}
          sub={
            h ? (
              <>
                <N>{h.cpus}</N> CPUs, 5/15 min: {h.load5.toFixed(2)} / {h.load15.toFixed(2)}
              </>
            ) : undefined
          }
          tip="The host's load average over 1 minute (big number), then 5 and 15 minutes, and its CPU count: a load near the CPU count is a fully busy host."
        />
        <Cell
          label="Memory"
          value={h ? fmtBytes(memUsed) : "—"}
          muted={!h}
          sub={h ? <div className="mt-1.5"><Meter value={memUsed} max={h.mem_total} /></div> : undefined}
          tip={h ? `Memory in use (total less what the kernel reports as available), of ${fmtBytes(h.mem_total)}.` : "Memory in use."}
        />
        <Cell
          label="Disk"
          value={disk ? fmtBytes(disk.total - disk.free) : "—"}
          muted={!disk}
          sub={disk ? <div className="mt-1.5"><Meter value={disk.total - disk.free} max={disk.total} /></div> : "not reported"}
          tip={
            disk
              ? `Used on ${disk.mount}, of ${fmtBytes(disk.total)}: the database and the job logs live here unless they have their own file system.`
              : "The host doesn't report disk use."
          }
        />
        <Cell
          label="Uptime"
          value={h ? fmtDuration(h.uptime_seconds) : "—"}
          muted={!h}
          sub={h?.kernel}
          tip="How long the host has been up since its last boot, and its kernel."
        />
      </Split>
    </SplitCard>
  );
}

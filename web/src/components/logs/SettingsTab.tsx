import { useEffect, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { errorMessage } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { SYSTEM_WRITE } from "@/lib/permissions";
import { fmtBytes, fmtTime } from "@/lib/utils";
import { logsFetch } from "@/lib/logsapi";
import { bytesToGiB, gibToBytes, settingsProblem, type LogSettings } from "@/lib/logs";
import { Button, Card, CardHeader, ErrorBox, Field, Input, Spinner } from "@/components/ui";

const KEY = ["logs", "settings"] as const;

/** The Settings tab: how long and how much the central store keeps. */
export function SettingsTab() {
  const qc = useQueryClient();
  const can = useCan();
  const q = useQuery({ queryKey: KEY, queryFn: () => logsFetch<LogSettings>("/logs/central/settings"), refetchInterval: 5000 });
  const [gib, setGib] = useState("");
  const [days, setDays] = useState("");
  useEffect(() => {
    if (q.data && gib === "" && days === "") {
      setGib(bytesToGiB(q.data.max_bytes));
      setDays(String(q.data.max_days));
    }
  }, [q.data, gib, days]);
  const save = useMutation({
    mutationFn: () => logsFetch("/logs/central/settings", { method: "PUT", body: { max_bytes: gibToBytes(gib), max_days: Number(days) } }),
    onSuccess: () => {
      toast.success("Retention saved");
      void qc.invalidateQueries({ queryKey: KEY });
    },
    onError: (e) => toast.error(errorMessage(e)),
  });
  const s = q.data;
  if (q.error) return <ErrorBox error={q.error} />;
  if (!s) return <Spinner />;
  const problem = settingsProblem(gib, days, s);
  const used = s.used_bytes ?? 0;
  const pct = s.max_bytes > 0 ? Math.min(100, Math.round((used / s.max_bytes) * 100)) : 0;
  return (
    <div className="mx-auto max-w-3xl space-y-4">
      <Card>
        <CardHeader title="Storage" description="What the log store holds now, and what is left on this disk." />
        <div className="space-y-3 px-4 py-3 text-sm">
          <div className="h-2 overflow-hidden rounded-full bg-surface-3">
            <div className={pct > 90 ? "h-full bg-warn" : "h-full bg-ok"} style={{ width: `${pct}%` }} />
          </div>
          <div className="grid gap-x-6 gap-y-1 sm:grid-cols-2">
            <div>Used: {fmtBytes(used)} of {fmtBytes(s.max_bytes)} ({pct}%)</div>
            <div>Free Disk: {fmtBytes(s.free_bytes)}</div>
            <div>Lines Stored: {(s.entries ?? 0).toLocaleString("en-US")}</div>
            <div>Oldest Line: {fmtTime(s.oldest)}</div>
          </div>
        </div>
      </Card>
      <Card>
        <CardHeader title="Retention" description="The store prunes the oldest lines as soon as either limit is passed. It lives apart from EasyManager's database and is not part of the cluster backup." />
        <form
          className="space-y-3 px-4 py-3"
          onSubmit={(e) => {
            e.preventDefault();
            if (!problem) save.mutate();
          }}
        >
          <div className="grid gap-3 sm:grid-cols-2">
            <Field label="Size Limit (GiB)" hint="The most disk the logs may use.">
              <Input inputMode="decimal" value={gib} onChange={(e) => setGib(e.target.value)} disabled={!can(SYSTEM_WRITE)} />
            </Field>
            <Field label="Keep For (Days)" hint="Older lines are removed.">
              <Input inputMode="numeric" value={days} onChange={(e) => setDays(e.target.value)} disabled={!can(SYSTEM_WRITE)} />
            </Field>
          </div>
          {problem && <p className="text-xs text-err">{problem}</p>}
          <div className="flex justify-end">
            <Button type="submit" variant="primary" loading={save.isPending} disabled={!can(SYSTEM_WRITE) || !!problem}>
              Save Retention
            </Button>
          </div>
        </form>
      </Card>
    </div>
  );
}

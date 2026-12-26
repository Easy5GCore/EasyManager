// Small pieces the OS settings panels share.
import type { ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { ErrorBox, Spinner } from "@/components/ui";
import type { OsClient } from "@/lib/osclient";
import { JobFollower, PendingFollower, useChange } from "@/components/os/OsJob";
import type { ConfirmKind } from "@/lib/osjobs";

/** The props every panel takes: the client and what the user may do. */
export interface PanelProps {
  client: OsClient;
  write: boolean;
  power?: boolean;
}

/** useView reads one view of a client, keyed by the client so nodes never share data. */
export function useView<T>(client: OsClient, key: string, fn: () => Promise<T>, refetchMs?: number) {
  return useQuery({ queryKey: [key, client.id], queryFn: fn, refetchInterval: refetchMs, retry: false });
}

/** Loading shows the spinner or the error until the data is there. */
export function Loading({ q, children }: { q: { data: unknown; error: unknown }; children: ReactNode }) {
  if (q.data === undefined) return q.error ? <ErrorBox error={q.error} /> : <Spinner />;
  return <>{children}</>;
}

/** Follow renders the job a panel started (or, for a confirm kind, one already waiting). */
export function Follow({ client, change, kind, what }: { client: OsClient; change: ReturnType<typeof useChange>; kind?: ConfirmKind; what: string }) {
  if (change.id) return <JobFollower client={client} id={change.id} what={what} onFinished={change.finished} onClose={change.clear} />;
  if (kind) return <PendingFollower client={client} kind={kind} what={what} />;
  return null;
}

/** Row is a "Label: value" line of a facts card. */
export function Row({ k, children }: { k: string; children: ReactNode }) {
  return (
    <div className="grid grid-cols-[14rem_1fr] gap-3 px-4 py-2 text-[13px]">
      <dt className="text-fg-muted">{k}</dt>
      <dd className="min-w-0">{children}</dd>
    </div>
  );
}

/** Errors lists the problems that stop a Save. */
export function Problems({ items }: { items: string[] }) {
  if (items.length === 0) return null;
  return (
    <ul className="list-disc space-y-0.5 pl-5 text-xs text-err" role="alert">
      {items.map((m) => (
        <li key={m}>{m}</li>
      ))}
    </ul>
  );
}

/** mb words a size in megabytes. */
export function mbWords(mb: number): string {
  if (mb >= 1024 * 1024) return `${(mb / 1024 / 1024).toFixed(1)} TB`;
  if (mb >= 1024) return `${(mb / 1024).toFixed(1)} GB`;
  return `${mb} MB`;
}

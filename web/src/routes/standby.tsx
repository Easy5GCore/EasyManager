// The standby node's page. The standby's database is a read-only replica and
// its API serves only the pair's status, so every other page would answer
// 503: the app shows this page instead, with where the active node is, and
// goes back to the app by itself when this node becomes the active one.
import { useQuery } from "@tanstack/react-query";
import { Logo, ThemeToggle } from "@/components/layout/AppShell";
import { Badge, Callout, Card, CardHeader, Spinner } from "@/components/ui";
import { api, unwrap } from "@/lib/api";
import { nodeLabel, roleTone, roleWords, standbyWords } from "@/lib/ha";

export const roleKey = ["ha", "role"] as const;

/** useRole polls the node's role (public: the standby serves it too). */
export function useRole() {
  return useQuery({
    queryKey: roleKey,
    queryFn: () => unwrap(api.GET("/ha/role")),
    refetchInterval: 5000,
    retry: false,
  });
}

export function StandbyPage({ peer, role }: { peer?: string; role: string }) {
  const st = useQuery({
    queryKey: ["ha", "standby-status"],
    queryFn: () => unwrap(api.GET("/ha/status")),
    refetchInterval: 3000,
  });
  const s = st.data;
  return (
    <div className="grid min-h-screen place-items-center bg-bg p-6">
      <div className="absolute right-4 top-4">
        <ThemeToggle />
      </div>
      <div className="w-full max-w-2xl space-y-4">
        <div className="flex justify-center">
          <Logo large />
        </div>
        <Card>
          <CardHeader title="This Node Is on Standby" description={standbyWords({ role, peer_management: peer })} />
          <div className="space-y-3 px-4 pb-4 text-[13px]">
            <p>
              <Badge tone={roleTone(role)}>{roleWords(role)}</Badge>
              {peer && (
                <a className="ml-3 underline" href={`https://${peer}`}>
                  Open the Active Node: {peer}
                </a>
              )}
            </p>
            {!s && <Spinner />}
            {s?.unseeded && <Callout tone="info">The active node is still copying its data to this node. It cannot take over until that has finished.</Callout>}
            {s && s.nodes.length > 0 && (
              <ul className="space-y-1">
                {s.nodes.map((n) => (
                  <li key={n.id}>
                    {nodeLabel(n)}: <Badge tone={roleTone(n.role)}>{roleWords(n.role)}</Badge> <span className="mono ml-2">{n.management}</span>
                  </li>
                ))}
              </ul>
            )}
            {s && s.detail && <p className="text-fg-muted">{s.detail}</p>}
          </div>
        </Card>
      </div>
    </div>
  );
}

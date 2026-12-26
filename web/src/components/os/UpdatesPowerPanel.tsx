// OS settings: operating system updates, the update policy, reboot and shutdown.
import { useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { Download, Power, RefreshCw, RotateCw } from "lucide-react";
import { Badge, Button, Callout, Card, CardHeader, Confirm, ErrorBox, Field, Input, Switch } from "@/components/ui";
import { SystemTabStack } from "@/components/system/SystemTabStack";
import { Follow, Loading, Row, useView, type PanelProps } from "@/components/os/common";
import { useChange } from "@/components/os/OsJob";
import { errorCode } from "@/lib/osjobs";
import { powerBody, shutdownConfirmed } from "@/lib/osvalidate";

function UpdatesCard({ client, write }: PanelProps) {
  const q = useView(client, "os-updates", () => client.updates(), 10000);
  const change = useChange(client, [["os-updates"]]);
  const [ask, setAsk] = useState<"apply" | "restart" | null>(null);
  const [all, setAll] = useState(false);
  const run = useMutation({
    mutationFn: () => (ask === "restart" ? client.restartOutdated() : client.applyUpdates()),
    onSuccess: (r) => {
      setAsk(null);
      change.start(r);
    },
  });
  const policy = useMutation({ mutationFn: (v: boolean) => client.putPolicy(v), onSuccess: change.start });
  const d = q.data;
  return (
    <Loading q={q}>
      <Card>
        <CardHeader title="Operating System Updates" description="Packages with a newer version in the configured sources, as of the last package list refresh." />
        <dl className="divide-y divide-line/70">
          <Row k="Upgradable Packages">
            <Badge tone={d && d.upgradable > 0 ? "warn" : "ok"}>{d?.upgradable ?? 0}</Badge>
            {d && d.security.length > 0 && <span className="ml-2 text-warn">Security: {d.security.length}</span>}
          </Row>
          <Row k="Restart Required">
            <Badge tone={d?.reboot_required ? "warn" : "ok"}>{d?.reboot_required ? "Yes: Reboot" : "No"}</Badge>
            {d && d.outdated_services.length > 0 && <span className="mono ml-2 text-[12px] text-fg-muted">Services: {d.outdated_services.join(", ")}</span>}
          </Row>
          <Row k="Held Packages">{d && d.held.length ? <span className="mono text-[12px]">{d.held.join(", ")}</span> : "None"}</Row>
          <Row k="Install Security Updates Automatically">
            <Switch checked={d?.security_auto ?? false} onCheckedChange={(v) => policy.mutate(v)} disabled={!write || policy.isPending} label="Install security updates automatically" />
          </Row>
        </dl>
        {d && d.packages.length > 0 && (
          <div className="px-4 pb-3">
            <button className="text-[13px] text-accent underline" onClick={() => setAll(!all)}>
              {all ? "Hide the Package List" : "Show the Package List"}
            </button>
            {all && <pre className="mono mt-2 max-h-56 overflow-auto rounded-md border border-line bg-surface-2 p-3 text-[12px] whitespace-pre-wrap">{d.packages.join("\n")}</pre>}
          </div>
        )}
        <div className="px-4 pb-3">
          <ErrorBox error={policy.error} />
        </div>
        {write && (
          <div className="flex flex-wrap justify-end gap-2 px-4 pb-4">
            <Button onClick={() => setAsk("restart")} disabled={!d || d.outdated_services.length === 0}>
              <RotateCw className="size-3.5" /> Restart Outdated Services
            </Button>
            <Button variant="primary" onClick={() => setAsk("apply")} disabled={!d || d.upgradable === 0}>
              <Download className="size-3.5" /> Install Updates
            </Button>
          </div>
        )}
      </Card>
      <Follow client={client} change={change} what="update" />
      <Confirm
        open={ask !== null}
        onOpenChange={(o) => !o && setAsk(null)}
        title={ask === "restart" ? "Restart Outdated Services?" : "Install the Updates?"}
        confirmLabel={ask === "restart" ? "Restart" : "Install"}
        loading={run.isPending}
        onConfirm={() => run.mutate()}
      >
        {ask === "restart"
          ? "Restarts the services that still run the old version of an updated library. They are unavailable for a moment."
          : "Installs every upgradable package except the held ones. It can take several minutes, runs on in the background, and may ask for a reboot afterwards. Services of the product stay pinned."}
        <ErrorBox error={run.error} className="mt-3" />
      </Confirm>
    </Loading>
  );
}

function PowerCard({ client, power }: PanelProps) {
  const host = useView(client, "os-host", () => client.host(), 30000);
  const change = useChange(client, []);
  const [ask, setAsk] = useState<"reboot" | "shutdown" | null>(null);
  const [typed, setTyped] = useState("");
  const [first, setFirst] = useState(false);
  const [force, setForce] = useState(false);
  const run = useMutation({
    mutationFn: () => (ask === "shutdown" ? client.shutdown(powerBody(first, force)) : client.reboot(powerBody(first, force))),
    onSuccess: (r) => {
      setAsk(null);
      setTyped("");
      change.start(r);
    },
    onError: (e) => {
      if (errorCode(e) === "os.active") setFirst(true);
    },
  });
  const hostname = host.data?.hostname ?? "";
  const close = () => {
    setAsk(null);
    setTyped("");
    run.reset();
  };
  return (
    <>
      <Card>
        <CardHeader title="Power" description="Reboot or shut the host down. A node that is the active one of a pair must hand over first." />
        <div className="space-y-3 px-4 pb-4">
          <div className="flex items-center gap-2 text-[13px]">
            <Switch checked={first} onCheckedChange={setFirst} disabled={!power} label="Switch over first" /> Switch Over First (Make the Other Node Active, Then Power)
          </div>
          <div className="flex items-center gap-2 text-[13px]">
            <Switch checked={force} onCheckedChange={setForce} disabled={!power} label="Force" /> Force (Skip the Pair's Safety Check)
          </div>
          {power ? (
            <div className="flex flex-wrap justify-end gap-2">
              <Button onClick={() => setAsk("reboot")}>
                <RefreshCw className="size-3.5" /> Reboot
              </Button>
              <Button variant="danger" onClick={() => setAsk("shutdown")}>
                <Power className="size-3.5" /> Shut Down
              </Button>
            </div>
          ) : (
            <p className="text-[13px] text-fg-muted">You need the system.power permission to reboot or shut down.</p>
          )}
        </div>
      </Card>
      <Follow client={client} change={change} what="power change" />
      <Confirm
        open={ask !== null}
        onOpenChange={(o) => !o && close()}
        title={ask === "shutdown" ? "Shut Down This Host?" : "Reboot This Host?"}
        confirmLabel={ask === "shutdown" ? "Shut Down" : "Reboot"}
        danger
        loading={run.isPending}
        confirmDisabled={ask === "shutdown" && !shutdownConfirmed(typed, hostname)}
        onConfirm={() => run.mutate()}
      >
        <div className="space-y-3">
          <p>{ask === "shutdown" ? "The host powers off and can only be started again by its hypervisor." : "The host restarts and is unreachable for a minute or two; this page reconnects by itself."}</p>
          {ask === "shutdown" && (
            <Field label={`Type the host name (${hostname}) to confirm`}>
              <Input className="mono" value={typed} onChange={(e) => setTyped(e.target.value)} autoFocus />
            </Field>
          )}
          {first && <Callout tone="info">The other node is made active first; the power change starts when it is.</Callout>}
          <ErrorBox error={run.error} />
        </div>
      </Confirm>
    </>
  );
}

/** UpdatesPowerPanel is Updates and Power. */
export function UpdatesPowerPanel(p: PanelProps) {
  return (
    <SystemTabStack>
      <UpdatesCard {...p} />
      <PowerCard {...p} />
    </SystemTabStack>
  );
}

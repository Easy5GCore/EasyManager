// System > Settings: the keys of easymanager.yaml the GUI may change (owner web URL, callers, log level and format,
// the fleet service interval). Where the API listens is shown, never changed here.
import { useEffect, useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Save } from "lucide-react";
import { Button, Card, CardHeader, ErrorBox, Field, Input, Select, Switch, Textarea } from "@/components/ui";
import { SystemTabStack } from "@/components/system/SystemTabStack";
import { Follow, Loading, Problems } from "@/components/os/common";
import { useChange } from "@/components/os/OsJob";
import { splitList } from "@/lib/network";
import { normalizeRef } from "@/lib/osjobs";
import { isAddrOrCidr } from "@/lib/osvalidate";
import { osFetch, type OsClient } from "@/lib/osclient";

interface SettingsView {
  owner_web_url: string;
  owner_caller_addresses: string[];
  log_level: string;
  log_json: boolean;
  fleet_service_interval_seconds: number;
  listen: string;
}

const LEVELS = ["debug", "info", "warn", "error"];

/** settingsProblems checks the form before Save. */
export function settingsProblems(url: string, callers: string[], interval: string): string[] {
  const out: string[] = [];
  if (url.trim() && !/^https?:\/\/[^\s/]+(\/\S*)?$/.test(url.trim())) out.push("The owner web URL is a full address like https://manager.example.net:8443.");
  for (const c of callers) if (!isAddrOrCidr(c)) out.push(`"${c}" is not an address or network.`);
  const n = Number(interval);
  if (!Number.isInteger(n) || n < 1) out.push("The fleet service interval is a whole number of seconds, at least 1.");
  return out;
}

export function SettingsPanel({ client, write }: { client: OsClient; write: boolean }) {
  const q = useQuery({ queryKey: ["os-settings", client.id], queryFn: () => osFetch<SettingsView>("/api/v1", "/system/settings"), retry: false });
  const change = useChange(client, [["os-settings"]]);
  const [url, setUrl] = useState("");
  const [callers, setCallers] = useState("");
  const [level, setLevel] = useState("info");
  const [json, setJson] = useState(false);
  const [interval, setInterval_] = useState("5");
  const [loaded, setLoaded] = useState("");
  useEffect(() => {
    if (q.data && loaded !== client.id) {
      setUrl(q.data.owner_web_url);
      setCallers((q.data.owner_caller_addresses ?? []).join("\n"));
      setLevel(q.data.log_level);
      setJson(q.data.log_json);
      setInterval_(String(q.data.fleet_service_interval_seconds));
      setLoaded(client.id);
    }
  }, [q.data, loaded, client.id]);
  const list = splitList(callers);
  const problems = settingsProblems(url, list, interval);
  const save = useMutation({
    mutationFn: async () =>
      normalizeRef(
        await osFetch("/api/v1", "/system/settings", {
          method: "PUT",
          body: { owner_web_url: url.trim(), owner_caller_addresses: list, log_level: level, log_json: json, fleet_service_interval_seconds: Number(interval) },
        }),
        "cfg.settings",
      ),
    onSuccess: change.start,
  });
  return (
    <SystemTabStack>
      <Loading q={q}>
        <Card>
          <CardHeader title="Settings" description="Keys of /etc/easymanager/easymanager.yaml. Listen is read only." />
          <div className="space-y-4 px-4 pb-4">
            <div className="grid gap-4 md:grid-cols-2">
              <Field label="Owner Web URL" hint="EasyManager's web address, as the products reach it.">
                <Input className="mono" value={url} onChange={(e) => setUrl(e.target.value)} disabled={!write} placeholder="https://manager.example.net:8443" />
              </Field>
              <Field label="Listening On" hint="Set by the installer and the management network page; read only.">
                <Input className="mono" value={q.data?.listen ?? ""} readOnly disabled />
              </Field>
              <Field label="Owner Caller Addresses" hint="Addresses the products accept owner calls from, one per line.">
                <Textarea className="mono text-[12.5px]" rows={3} value={callers} onChange={(e) => setCallers(e.target.value)} disabled={!write} placeholder="192.0.2.5" />
              </Field>
              <div className="space-y-4">
                <Field label="Log Level">
                  <Select value={level} onChange={(e) => setLevel(e.target.value)} disabled={!write}>
                    {LEVELS.map((l) => (
                      <option key={l} value={l}>
                        {l}
                      </option>
                    ))}
                  </Select>
                </Field>
                <div className="flex items-center gap-2 text-[13px]">
                  <Switch checked={json} onCheckedChange={setJson} disabled={!write} label="JSON logs" /> Write Logs as JSON
                </div>
              </div>
              <Field label="Fleet Service Interval (Seconds)" hint="How often EasyManager asks each product for its service state.">
                <Input className="mono" value={interval} onChange={(e) => setInterval_(e.target.value)} disabled={!write} />
              </Field>
            </div>
            <Problems items={problems} />
            <ErrorBox error={save.error} />
            {write && (
              <div className="flex justify-end">
                <Button variant="primary" onClick={() => save.mutate()} loading={save.isPending} disabled={problems.length > 0}>
                  <Save className="size-3.5" /> Save
                </Button>
              </div>
            )}
          </div>
        </Card>
      </Loading>
      <Follow client={client} change={change} what="settings change" />
    </SystemTabStack>
  );
}

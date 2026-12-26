// OS settings: SSH access (password login, root login, port) and the accounts with their keys.
// A change waits for a confirm for 120 seconds and reverts alone, so a mistake cannot lock the host.
import { useEffect, useMemo, useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { Plus, Save, Trash2 } from "lucide-react";
import { Button, Callout, Card, CardHeader, ErrorBox, Field, Input, Select, Switch, Textarea } from "@/components/ui";
import { SystemTabStack } from "@/components/system/SystemTabStack";
import { Follow, Loading, Problems, useView, type PanelProps } from "@/components/os/common";
import { useChange } from "@/components/os/OsJob";
import { parseKeys, ROOT_LOGIN, validateAccess, type AccessForm } from "@/lib/osvalidate";

interface UserRow {
  name: string;
  sudo: boolean;
  locked: boolean;
  keys: string;
}

export function AccessPanel({ client, write }: PanelProps) {
  const q = useView(client, "os-access", () => client.access(), 10000);
  const change = useChange(client, [["os-access"]]);
  const [pw, setPw] = useState(false);
  const [root, setRoot] = useState("prohibit-password");
  const [port, setPort] = useState("22");
  const [users, setUsers] = useState<UserRow[]>([]);
  const [loaded, setLoaded] = useState("");
  useEffect(() => {
    if (q.data && loaded !== client.id) {
      setPw(q.data.ssh.password_auth);
      setRoot(q.data.ssh.root_login);
      setPort(String(q.data.ssh.port));
      setUsers(q.data.users.map((u) => ({ name: u.name, sudo: u.sudo, locked: u.locked, keys: u.keys.join("\n") })));
      setLoaded(client.id);
    }
  }, [q.data, loaded, client.id]);
  const form: AccessForm = useMemo(
    () => ({ ssh: { password_auth: pw, root_login: root, port: Number(port) }, users: users.map((u) => ({ name: u.name.trim(), sudo: u.sudo, locked: u.locked, keys: parseKeys(u.keys) })) }),
    [pw, root, port, users],
  );
  const problems = validateAccess(form);
  const save = useMutation({ mutationFn: () => client.putAccess(form), onSuccess: change.start });
  const upd = (i: number, p: Partial<UserRow>) => setUsers(users.map((u, j) => (j === i ? { ...u, ...p } : u)));
  return (
    <SystemTabStack>
      <Callout tone="warn" title="Changes Revert on Their Own">
        An SSH change waits for you to keep it. Test a new login in another window, then press Keep within 120 seconds; without an answer the previous access returns by itself, so a mistake cannot lock you out.
      </Callout>
      <Loading q={q}>
        <Card>
          <CardHeader title="SSH" description="How the SSH server lets people in." />
          <div className="space-y-4 px-4 pb-4">
            <div className="flex items-center gap-2 text-[13px]">
              <Switch checked={pw} onCheckedChange={setPw} disabled={!write} label="Password login" /> Allow Password Login
            </div>
            <div className="grid gap-4 md:grid-cols-2">
              <Field label="Root Login" hint="prohibit-password lets root in with a key only.">
                <Select value={root} onChange={(e) => setRoot(e.target.value)} disabled={!write}>
                  {ROOT_LOGIN.map((r) => (
                    <option key={r} value={r}>
                      {r}
                    </option>
                  ))}
                </Select>
              </Field>
              <Field label="SSH Port" hint="Changing it opens the new port in the firewall too; keep a second session open while you test.">
                <Input className="mono" value={port} onChange={(e) => setPort(e.target.value)} disabled={!write} />
              </Field>
            </div>
          </div>
        </Card>
        <Card>
          <CardHeader
            title="Accounts"
            description="Accounts that may log in with a key. Sudo gives passwordless root rights; Locked keeps the account but refuses its logins."
            actions={
              write ? (
                <Button size="sm" onClick={() => setUsers([...users, { name: "", sudo: false, locked: false, keys: "" }])}>
                  <Plus className="size-3.5" /> Add Account
                </Button>
              ) : undefined
            }
          />
          <div className="space-y-4 px-4 pb-4">
            {users.length === 0 && <p className="text-[13px] text-fg-muted">No accounts are managed here.</p>}
            {users.map((u, i) => (
              <div key={i} className="space-y-2 rounded-md border border-line p-3">
                <div className="flex flex-wrap items-center gap-4">
                  <Input className="mono w-56" value={u.name} aria-label="Account name" placeholder="operator" disabled={!write} onChange={(e) => upd(i, { name: e.target.value })} />
                  <label className="flex items-center gap-1.5 text-[13px]">
                    <Switch checked={u.sudo} onCheckedChange={(v) => upd(i, { sudo: v })} disabled={!write} label="Sudo" /> Sudo
                  </label>
                  <label className="flex items-center gap-1.5 text-[13px]">
                    <Switch checked={u.locked} onCheckedChange={(v) => upd(i, { locked: v })} disabled={!write} label="Locked" /> Locked
                  </label>
                  <span className="flex-1" />
                  {write && (
                    <Button size="sm" aria-label="Remove account" onClick={() => setUsers(users.filter((_, j) => j !== i))}>
                      <Trash2 className="size-3.5" /> Remove
                    </Button>
                  )}
                </div>
                <Field label="SSH Public Keys" hint="One per line, like ssh-ed25519 AAAA... comment.">
                  <Textarea className="mono text-[11.5px]" rows={3} value={u.keys} disabled={!write} onChange={(e) => upd(i, { keys: e.target.value })} />
                </Field>
              </div>
            ))}
            <Problems items={problems} />
            <ErrorBox error={save.error} />
            {write && (
              <div className="flex justify-end">
                <Button variant="primary" onClick={() => save.mutate()} loading={save.isPending} disabled={problems.length > 0}>
                  <Save className="size-3.5" /> Save and Apply
                </Button>
              </div>
            )}
          </div>
        </Card>
      </Loading>
      <Follow client={client} change={change} kind="access" what="SSH access change" />
    </SystemTabStack>
  );
}

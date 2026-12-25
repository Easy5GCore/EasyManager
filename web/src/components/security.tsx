import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import {
  Fingerprint,
  KeyRound,
  Pencil,
  ShieldCheck,
  Smartphone,
  Trash2,
} from "lucide-react";
import { renderSVG } from "uqr";
import { api, unwrap, type Schemas } from "@/lib/api";
import { fmtRelative, fmtTime } from "@/lib/utils";
import {
  createPasskey,
  defaultPasskeyName,
  passkeyError,
  passkeysSupported,
} from "@/lib/webauthn";
import {
  Badge,
  Button,
  Callout,
  Card,
  CardHeader,
  Dialog,
  ErrorBox,
  Field,
  Input,
  Spinner,
} from "@/components/ui";

export const securityKey = ["auth", "security"] as const;

export function useSecurity() {
  return useQuery({
    queryKey: securityKey,
    queryFn: () => unwrap(api.GET("/auth/security")),
  });
}

type Passkey = Schemas["Passkey"];

/** Links to the same page on the names passkeys work on. */
function HereCallout({ here }: { here: Schemas["PasskeyHere"] }) {
  const port = location.port ? `:${location.port}` : "";
  const names = here.names.filter(
    (n) =>
      !n.startsWith("*.") &&
      (n !== "localhost" || location.hostname === "localhost"),
  );
  return (
    <Callout tone="warn" title="Passkeys can't be added on this address">
      {here.reason}
      {names.length > 0 && (
        <>
          {" "}
          Open:{" "}
          {names.map((n, i) => (
            <span key={n}>
              {i > 0 && ", "}
              <a
                className="text-accent hover:underline"
                href={`https://${n}${port}${location.pathname}`}
              >
                {n}
              </a>
            </span>
          ))}
          . Your browser must trust the certificate (System → Certificate has
          the CA to install).
        </>
      )}
    </Callout>
  );
}

export function PasskeysCard({ onAdded }: { onAdded?: () => void }) {
  const qc = useQueryClient();
  const sec = useSecurity();
  const [rename, setRename] = useState<Passkey>();
  const [name, setName] = useState("");
  const [remove, setRemove] = useState<Passkey>();
  const [pw, setPw] = useState("");
  const [adding, setAdding] = useState(false);
  const [addPw, setAddPw] = useState("");
  const [addName, setAddName] = useState("");
  const refresh = () => qc.invalidateQueries({ queryKey: securityKey });

  const add = useMutation({
    mutationFn: async () => {
      const o = await unwrap(
        api.POST("/auth/passkeys/options", { body: { password: addPw } }),
      );
      let credential;
      try {
        credential = await createPasskey(o.options);
      } catch (err) {
        throw new Error(passkeyError(err));
      }
      return unwrap(
        api.POST("/auth/passkeys", {
          body: {
            flow: o.flow!,
            name: addName.trim() || defaultPasskeyName(),
            credential,
          },
        }),
      );
    },
    onSuccess: (pk) => {
      toast.success(`Passkey added: ${pk.name}`);
      setAdding(false);
      setAddPw("");
      refresh();
      qc.invalidateQueries({ queryKey: ["users"] });
      onAdded?.();
    },
  });
  const doRename = useMutation({
    mutationFn: () =>
      unwrap(
        api.PATCH("/auth/passkeys/{id}", {
          params: { path: { id: rename!.id } },
          body: { name },
        }),
      ),
    onSuccess: () => {
      setRename(undefined);
      refresh();
    },
  });
  const doRemove = useMutation({
    mutationFn: () =>
      unwrap(
        api.POST("/auth/passkeys/{id}/delete", {
          params: { path: { id: remove!.id } },
          body: { password: pw },
        }),
      ),
    onSuccess: () => {
      toast.success("Passkey removed");
      setRemove(undefined);
      setPw("");
      refresh();
      qc.invalidateQueries({ queryKey: ["users"] });
    },
  });

  const d = sec.data;
  const supported = passkeysSupported();
  return (
    <Card>
      <CardHeader
        title={
          <span className="flex items-center gap-2">
            Passkeys <Badge tone="accent">Recommended</Badge>
          </span>
        }
        description="Sign in with your fingerprint, face or device PIN, or a security key. Passkeys can't be phished or reused on another site."
        actions={
          d &&
          (d.passkeys.length ? (
            <Badge tone="ok">
              <ShieldCheck className="size-3" /> {d.passkeys.length}
            </Badge>
          ) : (
            <Badge>none</Badge>
          ))
        }
      />
      <div className="space-y-3 p-4">
        {sec.isPending && <Spinner />}
        <ErrorBox error={sec.error} />
        {d && !d.here.available && <HereCallout here={d.here} />}
        {d && d.here.available && !supported && (
          <Callout tone="warn">This browser doesn't support passkeys.</Callout>
        )}
        {d && d.passkeys.length > 0 && (
          <ul className="divide-y divide-line rounded-md border border-line">
            {d.passkeys.map((pk) => (
              <li key={pk.id} className="flex items-center gap-3 px-3 py-2.5">
                <KeyRound className="size-4 shrink-0 text-fg-muted" />
                <div className="min-w-0 flex-1">
                  <div className="flex flex-wrap items-center gap-2 text-sm font-medium">
                    {pk.name}
                    <Badge tone={pk.synced ? "info" : "neutral"}>
                      {pk.synced ? "synced" : "this device only"}
                    </Badge>
                    {d.here.available && pk.rp_id !== d.here.rp_id && (
                      <Badge tone="warn">not for this address</Badge>
                    )}
                  </div>
                  <div className="mt-0.5 text-[12px] text-fg-muted">
                    <span className="mono">{pk.rp_id}</span> · added{" "}
                    {fmtTime(pk.created_at)} ·{" "}
                    {pk.last_used_at
                      ? `last used ${fmtRelative(pk.last_used_at)}`
                      : "not used yet"}
                  </div>
                </div>
                <Button
                  size="icon"
                  variant="ghost"
                  title="Rename"
                  onClick={() => {
                    setRename(pk);
                    setName(pk.name);
                    doRename.reset();
                  }}
                >
                  <Pencil className="size-3.5" />
                </Button>
                <Button
                  size="icon"
                  variant="ghost"
                  title="Remove"
                  onClick={() => {
                    setRemove(pk);
                    setPw("");
                    doRemove.reset();
                  }}
                >
                  <Trash2 className="size-3.5" />
                </Button>
              </li>
            ))}
          </ul>
        )}
        <Button
          variant="primary"
          onClick={() => {
            setAdding(true);
            setAddPw("");
            setAddName(defaultPasskeyName());
            add.reset();
          }}
          disabled={!d?.here.available || !supported}
        >
          <Fingerprint className="size-4" /> Add a passkey
        </Button>
      </div>

      <Dialog
        open={adding}
        onOpenChange={(o) => !o && !add.isPending && setAdding(false)}
        title="Add a passkey"
        description="Confirm it's you, then follow your browser's prompt. It can use this device, your phone or a security key."
        footer={
          <>
            <Button
              variant="ghost"
              onClick={() => setAdding(false)}
              disabled={add.isPending}
            >
              Cancel
            </Button>
            <Button
              variant="primary"
              onClick={() => add.mutate()}
              loading={add.isPending}
              disabled={!addPw}
            >
              <Fingerprint className="size-4" /> Continue
            </Button>
          </>
        }
      >
        <form
          className="space-y-3"
          onSubmit={(e) => {
            e.preventDefault();
            if (addPw && !add.isPending) add.mutate();
          }}
        >
          <Field label="Name" hint="To tell your passkeys apart.">
            <Input
              value={addName}
              maxLength={64}
              onChange={(e) => setAddName(e.target.value)}
            />
          </Field>
          <Field label="Your password">
            <Input
              type="password"
              autoComplete="current-password"
              value={addPw}
              onChange={(e) => setAddPw(e.target.value)}
              autoFocus
            />
          </Field>
          <ErrorBox error={add.error} />
          <button type="submit" hidden />
        </form>
      </Dialog>

      <Dialog
        open={!!rename}
        onOpenChange={(o) => !o && setRename(undefined)}
        title="Rename passkey"
        footer={
          <>
            <Button variant="ghost" onClick={() => setRename(undefined)}>
              Cancel
            </Button>
            <Button
              variant="primary"
              onClick={() => doRename.mutate()}
              loading={doRename.isPending}
              disabled={!name.trim()}
            >
              Save
            </Button>
          </>
        }
      >
        <Field label="Name">
          <Input
            value={name}
            maxLength={64}
            onChange={(e) => setName(e.target.value)}
            autoFocus
          />
        </Field>
        <ErrorBox error={doRename.error} />
      </Dialog>

      <Dialog
        open={!!remove}
        onOpenChange={(o) => !o && setRemove(undefined)}
        title={`Remove ${remove?.name ?? "passkey"}?`}
        description="You can't sign in with it any more. Delete it from your device or password manager too."
        footer={
          <>
            <Button variant="ghost" onClick={() => setRemove(undefined)}>
              Cancel
            </Button>
            <Button
              variant="danger"
              onClick={() => doRemove.mutate()}
              loading={doRemove.isPending}
              disabled={!pw}
            >
              Remove
            </Button>
          </>
        }
      >
        <Field label="Your password">
          <Input
            type="password"
            autoComplete="current-password"
            value={pw}
            onChange={(e) => setPw(e.target.value)}
            autoFocus
          />
        </Field>
        <ErrorBox error={doRemove.error} />
      </Dialog>
    </Card>
  );
}

function qrDataURL(text: string) {
  const svg = renderSVG(text, { border: 2, pixelSize: 6 });
  return `data:image/svg+xml;utf8,${encodeURIComponent(svg)}`;
}

export function AuthenticatorAppCard({
  onEnabled,
}: {
  onEnabled?: () => void;
}) {
  const qc = useQueryClient();
  const sec = useSecurity();
  const [enroll, setEnroll] = useState<Schemas["TOTPEnrollment"]>();
  const [code, setCode] = useState("");
  const [enrollPw, setEnrollPw] = useState("");
  const [disablePw, setDisablePw] = useState("");
  const refresh = () => {
    qc.invalidateQueries({ queryKey: securityKey });
    qc.invalidateQueries({ queryKey: ["users"] });
  };
  const begin = useMutation({
    mutationFn: () => unwrap(api.POST("/auth/totp/begin")),
    onSuccess: setEnroll,
  });
  const confirm = useMutation({
    mutationFn: () =>
      unwrap(
        api.POST("/auth/totp/confirm", {
          body: { secret: enroll!.secret, code, password: enrollPw },
        }),
      ),
    onSuccess: () => {
      toast.success("Authenticator app is on");
      setEnroll(undefined);
      setCode("");
      setEnrollPw("");
      refresh();
      onEnabled?.();
    },
  });
  const disable = useMutation({
    mutationFn: () =>
      unwrap(api.POST("/auth/totp/disable", { body: { password: disablePw } })),
    onSuccess: () => {
      toast.success("Authenticator app is off");
      setDisablePw("");
      refresh();
    },
  });
  const on = sec.data?.totp_enabled;

  return (
    <Card>
      <CardHeader
        title="Authenticator app"
        description="A 6-digit code from an app such as Google Authenticator, Microsoft Authenticator or 1Password. Useful as a backup for your passkeys."
        actions={
          sec.data &&
          (on ? (
            <Badge tone="ok">
              <ShieldCheck className="size-3" /> on
            </Badge>
          ) : (
            <Badge>off</Badge>
          ))
        }
      />
      <div className="space-y-3 p-4">
        {on ? (
          <>
            <Field label="Confirm with your password to turn it off">
              <Input
                type="password"
                value={disablePw}
                onChange={(e) => setDisablePw(e.target.value)}
                autoComplete="current-password"
              />
            </Field>
            <ErrorBox error={disable.error} />
            <Button
              variant="danger"
              onClick={() => disable.mutate()}
              loading={disable.isPending}
              disabled={!disablePw}
            >
              Turn off
            </Button>
          </>
        ) : enroll ? (
          <>
            <p className="text-[12.5px] text-fg-muted">
              Scan the code with your authenticator app (or type the key), then
              enter the 6-digit code it shows.
            </p>
            <div className="flex flex-wrap items-start gap-4">
              <img
                src={qrDataURL(enroll.otpauth_url)}
                alt="QR code for the authenticator app"
                className="size-44 rounded-md border border-line bg-white"
              />
              <div className="min-w-0 flex-1 rounded-md border border-line bg-bg px-3 py-2">
                <p className="label-caps">Key</p>
                <code className="mt-1 block break-all text-[13px] tracking-wider text-fg select-all">
                  {enroll.secret.replace(/(.{4})/g, "$1 ").trim()}
                </code>
              </div>
            </div>
            <Field label="Code from the app">
              <Input
                value={code}
                onChange={(e) => setCode(e.target.value.replace(/\D/g, ""))}
                maxLength={8}
                inputMode="numeric"
                autoComplete="one-time-code"
                className="mono w-40 tracking-[0.3em]"
              />
            </Field>
            <Field label="Your password" hint="To confirm it's you.">
              <Input
                type="password"
                autoComplete="current-password"
                value={enrollPw}
                onChange={(e) => setEnrollPw(e.target.value)}
                className="max-w-xs"
              />
            </Field>
            <ErrorBox error={confirm.error} />
            <div className="flex gap-2">
              <Button
                variant="primary"
                onClick={() => confirm.mutate()}
                loading={confirm.isPending}
                disabled={code.length < 6 || !enrollPw}
              >
                Turn on
              </Button>
              <Button variant="ghost" onClick={() => setEnroll(undefined)}>
                Cancel
              </Button>
            </div>
          </>
        ) : (
          <>
            <ErrorBox error={begin.error} />
            <Button onClick={() => begin.mutate()} loading={begin.isPending}>
              <Smartphone className="size-4" /> Set up an authenticator app
            </Button>
          </>
        )}
      </div>
    </Card>
  );
}

import {
  useEffect,
  useRef,
  useState,
  type FormEvent,
  type ReactNode,
} from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Fingerprint, KeyRound } from "lucide-react";
import { api, setCsrf, unwrap, type Schemas } from "@/lib/api";
import { meKey } from "@/lib/auth";
import { getPasskey, passkeyError, passkeysSupported } from "@/lib/webauthn";
import { Button, Callout, ErrorBox, Field, Input } from "@/components/ui";
import { Logo, ThemeToggle } from "@/components/layout/AppShell";

export function AuthFrame({
  title,
  subtitle,
  children,
}: {
  title: string;
  subtitle?: ReactNode;
  children: ReactNode;
}) {
  return (
    <div className="flex min-h-full flex-col items-center justify-center px-4 py-10">
      <div className="absolute top-3 right-3">
        <ThemeToggle />
      </div>
      <div className="w-full max-w-sm">
        <div className="mb-6 flex justify-center">
          <Logo large />
        </div>
        <main className="rounded-xl border border-line bg-surface p-6 shadow-sm">
          <h1 className="text-lg font-semibold">{title}</h1>
          {subtitle && <p className="mt-1 text-sm text-fg-muted">{subtitle}</p>}
          <div className="mt-5">{children}</div>
        </main>
      </div>
    </div>
  );
}

type Challenge = Schemas["MFAChallenge"];

/** Where to go after signing in: the ?next= address, only if it stays on
 * this origin (so a crafted link can't send you to another site). */
function nextPath() {
  const next = new URLSearchParams(location.search).get("next");
  if (!next) return "/";
  try {
    const u = new URL(next, location.origin);
    if (u.origin !== location.origin) return "/";
    return u.pathname + u.search + u.hash;
  } catch {
    return "/";
  }
}

export function LoginPage() {
  const qc = useQueryClient();
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [code, setCode] = useState("");
  const [mfa, setMfa] = useState<Challenge>();
  const [useCode, setUseCode] = useState(false);
  const [error, setError] = useState<string>();
  const [busy, setBusy] = useState<
    "" | "password" | "code" | "passkey" | "passkey-only"
  >("");
  const autoTried = useRef(false);
  const opts = useQuery({
    queryKey: ["sign-in-options"],
    queryFn: () => unwrap(api.GET("/auth/sign-in-options")),
    staleTime: Infinity,
  });
  const canPasskeyOnly = !!opts.data?.passkey_signin && passkeysSupported();

  const done = (res: Schemas["LoginBody"]) => {
    if (!res.me) throw new Error("Sign-in didn't complete.");
    setCsrf(res.me.csrf_token);
    qc.setQueryData(meKey, res.me);
    window.location.assign(nextPath());
  };

  const run = async (
    kind: typeof busy,
    fn: () => Promise<void>,
    quiet = false,
  ) => {
    setBusy(kind);
    setError(undefined);
    try {
      await fn();
    } catch (err) {
      // The automatic passkey prompt may be refused without a click; the
      // button retries, so don't show that as an error.
      if (!quiet) setError(passkeyError(err));
    } finally {
      setBusy("");
    }
  };

  const passkeyStep = (ch: Challenge, auto = false) =>
    run(
      "passkey",
      async () => {
        const o = await unwrap(
          api.POST("/auth/login/passkey/options", {
            body: { ticket: ch.ticket },
          }),
        );
        const credential = await getPasskey(o.options);
        done(
          await unwrap(
            api.POST("/auth/login/passkey", {
              body: { ticket: ch.ticket, credential },
            }),
          ),
        );
      },
      auto,
    );

  const submitPassword = (e: FormEvent) => {
    e.preventDefault();
    void run("password", async () => {
      const res = await unwrap(
        api.POST("/auth/login", { body: { username, password } }),
      );
      if (res.status === "signed_in") return done(res);
      setMfa(res.mfa);
      setUseCode(!res.mfa?.methods.includes("passkey"));
    });
  };

  // Ask for the passkey straight away; the button below retries.
  useEffect(() => {
    if (
      mfa?.methods.includes("passkey") &&
      passkeysSupported() &&
      !autoTried.current
    ) {
      autoTried.current = true;
      void passkeyStep(mfa, true);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [mfa]);

  const submitCode = (e: FormEvent) => {
    e.preventDefault();
    void run("code", async () =>
      done(
        await unwrap(
          api.POST("/auth/login/totp", { body: { ticket: mfa!.ticket, code } }),
        ),
      ),
    );
  };

  const passkeyOnly = () =>
    run("passkey-only", async () => {
      const o = await unwrap(api.POST("/auth/passkey-signin/options"));
      const credential = await getPasskey(o.options);
      done(
        await unwrap(
          api.POST("/auth/passkey-signin", {
            body: { flow: o.flow!, credential },
          }),
        ),
      );
    });

  const restart = () => {
    setMfa(undefined);
    setCode("");
    setPassword("");
    setError(undefined);
    autoTried.current = false;
  };

  if (mfa) {
    const hasPasskey = mfa.methods.includes("passkey");
    const hasCode = mfa.methods.includes("totp");
    const port = location.port ? `:${location.port}` : "";
    return (
      <AuthFrame
        title="Two-factor sign-in"
        subtitle={`Signing in as ${username}.`}
      >
        <div className="flex flex-col gap-3.5">
          {hasPasskey && !useCode && (
            <>
              <p className="text-sm text-fg-muted">
                Confirm with your passkey: your device asks for your
                fingerprint, face, PIN or security key.
              </p>
              <Button
                variant="primary"
                className="w-full"
                onClick={() => void passkeyStep(mfa)}
                loading={busy === "passkey"}
              >
                <Fingerprint className="size-4" /> Use your passkey
              </Button>
            </>
          )}
          {hasCode && useCode && (
            <form onSubmit={submitCode} className="flex flex-col gap-3.5">
              <Field label="One-time code" hint="From your authenticator app.">
                <Input
                  autoFocus
                  inputMode="numeric"
                  autoComplete="one-time-code"
                  value={code}
                  onChange={(e) => setCode(e.target.value.replace(/\D/g, ""))}
                  maxLength={8}
                  className="mono tracking-[0.3em]"
                  required
                />
              </Field>
              <Button
                type="submit"
                variant="primary"
                className="w-full"
                loading={busy === "code"}
                disabled={code.length < 6}
              >
                Verify
              </Button>
            </form>
          )}
          {!hasPasskey && !hasCode && (
            <Callout
              tone="warn"
              title="Your passkeys don't work on this address"
            >
              {mfa.passkey_hosts.length ? (
                <>
                  Passkeys are tied to the name EasyManager was opened by. Yours
                  work on:{" "}
                  {mfa.passkey_hosts.map((h, i) => (
                    <span key={h}>
                      {i > 0 && ", "}
                      <a
                        className="text-accent hover:underline"
                        href={`https://${h}${port}${location.pathname}${location.search}`}
                      >
                        {h}
                      </a>
                    </span>
                  ))}
                  .
                </>
              ) : (
                "Ask an administrator to reset your two-factor sign-in."
              )}
            </Callout>
          )}
          <ErrorBox error={error} />
          <div className="flex flex-wrap justify-between gap-2 text-[12.5px]">
            {hasPasskey && hasCode && (
              <button
                type="button"
                className="text-accent hover:underline"
                onClick={() => {
                  setUseCode(!useCode);
                  setError(undefined);
                }}
              >
                {useCode
                  ? "Use your passkey instead"
                  : "Use an authenticator-app code instead"}
              </button>
            )}
            <button
              type="button"
              className="text-fg-muted hover:underline"
              onClick={restart}
            >
              Start over
            </button>
          </div>
        </div>
      </AuthFrame>
    );
  }

  return (
    <AuthFrame
      title="Sign in"
      subtitle="Use your EasyManager administrator account."
    >
      <form onSubmit={submitPassword} className="flex flex-col gap-3.5">
        <Field label="Username">
          <Input
            autoFocus
            autoComplete="username webauthn"
            value={username}
            onChange={(e) => setUsername(e.target.value)}
            required
          />
        </Field>
        <Field label="Password">
          <Input
            type="password"
            autoComplete="current-password"
            value={password}
            onChange={(e) => setPassword(e.target.value)}
            required
          />
        </Field>
        <ErrorBox error={error} />
        <Button
          type="submit"
          variant="primary"
          className="mt-1 w-full"
          loading={busy === "password"}
        >
          Sign in
        </Button>
      </form>
      {canPasskeyOnly && (
        <>
          <div className="my-4 flex items-center gap-3 text-[11.5px] text-fg-subtle">
            <span className="h-px flex-1 bg-line" /> or{" "}
            <span className="h-px flex-1 bg-line" />
          </div>
          <Button
            className="w-full"
            onClick={() => void passkeyOnly()}
            loading={busy === "passkey-only"}
          >
            <KeyRound className="size-4" /> Sign in with a passkey
          </Button>
        </>
      )}
    </AuthFrame>
  );
}

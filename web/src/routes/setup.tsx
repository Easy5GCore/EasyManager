import { useState, type FormEvent } from "react";
import { useQuery } from "@tanstack/react-query";
import { api, setCsrf, unwrap } from "@/lib/api";
import {
  Button,
  Callout,
  ErrorBox,
  Field,
  Input,
  Spinner,
} from "@/components/ui";
import { AuthFrame } from "./login";

export function SetupPage() {
  const status = useQuery({
    queryKey: ["setup-status"],
    queryFn: () => unwrap(api.GET("/setup/status")),
  });
  const [token, setToken] = useState("");
  const [username, setUsername] = useState("admin");
  const [displayName, setDisplayName] = useState("");
  const [password, setPassword] = useState("");
  const [confirm, setConfirm] = useState("");
  const [error, setError] = useState<string>();
  const [busy, setBusy] = useState(false);

  if (status.isLoading) {
    return (
      <div className="grid h-full place-items-center">
        <Spinner />
      </div>
    );
  }
  if (status.data && !status.data.needs_setup) {
    window.location.replace("/login");
    return null;
  }

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (password !== confirm) {
      setError("The passwords don't match.");
      return;
    }
    setBusy(true);
    setError(undefined);
    try {
      const res = await unwrap(
        api.POST("/setup/admin", {
          body: {
            setup_token: token.trim(),
            username,
            display_name: displayName || undefined,
            password,
          },
        }),
      );
      setCsrf(res.me?.csrf_token);
      window.location.assign("/");
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <AuthFrame
      title="Welcome to EasyManager"
      subtitle="Create the first administrator account. Adopting a cluster comes after the sign-in."
    >
      <form onSubmit={submit} className="flex flex-col gap-3.5">
        <Callout tone="info">
          The setup token is on the EasyManager host in{" "}
          <code>/var/lib/easymanager/setup-token</code>. Read it as root, for
          example <code>sudo cat /var/lib/easymanager/setup-token</code>.
        </Callout>
        <Field label="Setup token">
          <Input
            autoFocus
            value={token}
            onChange={(e) => setToken(e.target.value)}
            className="mono"
            required
          />
        </Field>
        <Field label="Username">
          <Input
            autoComplete="username"
            value={username}
            onChange={(e) => setUsername(e.target.value)}
            required
            minLength={2}
          />
        </Field>
        <Field label="Display name" hint="Optional.">
          <Input
            value={displayName}
            onChange={(e) => setDisplayName(e.target.value)}
          />
        </Field>
        <Field label="Password" hint="At least 12 characters.">
          <Input
            type="password"
            autoComplete="new-password"
            value={password}
            onChange={(e) => setPassword(e.target.value)}
            required
            minLength={12}
          />
        </Field>
        <Field label="Repeat password">
          <Input
            type="password"
            autoComplete="new-password"
            value={confirm}
            onChange={(e) => setConfirm(e.target.value)}
            required
            minLength={12}
          />
        </Field>
        <ErrorBox error={error} />
        <Button
          type="submit"
          variant="primary"
          className="mt-1 w-full"
          loading={busy}
        >
          Create administrator
        </Button>
      </form>
    </AuthFrame>
  );
}

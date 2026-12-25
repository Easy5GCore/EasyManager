import { useQueryClient } from "@tanstack/react-query";
import { LogOut } from "lucide-react";
import { api } from "@/lib/api";
import { fetchMe, meKey, useLogout, useMe } from "@/lib/auth";
import { Logo, ThemeToggle } from "@/components/layout/AppShell";
import { AuthenticatorAppCard, PasskeysCard } from "@/components/security";
import { Button } from "@/components/ui";

/** firstPage is where a user goes once signed in: Adopt while no cluster
 * is adopted (GET /cluster) and the user may adopt, else the Overview. */
async function firstPage(perms: readonly string[] | null | undefined): Promise<string> {
  if (!perms?.includes("cluster.write")) return "/";
  try {
    const { data, response } = await api.GET("/cluster");
    return response.ok && data && !data.adopted ? "/adopt" : "/";
  } catch {
    return "/";
  }
}

/**
 * Shown when the sign-in policy requires two-factor sign-in and the user
 * has none yet: they set up a passkey (preferred) or an authenticator app
 * before they can use EasyManager.
 */
export function SecuritySetupPage() {
  const qc = useQueryClient();
  const { data: me } = useMe();
  const logout = useLogout();

  const continueOn = async () => {
    const fresh = await qc.fetchQuery({
      queryKey: meKey,
      queryFn: fetchMe,
      staleTime: 0,
    });
    if (fresh && !fresh.mfa_setup_required) window.location.assign(await firstPage(fresh.permissions));
  };

  return (
    <div className="min-h-full px-4 py-10">
      <div className="absolute top-3 right-3">
        <ThemeToggle />
      </div>
      <div className="mx-auto w-full max-w-2xl space-y-4">
        <div className="mb-6 flex justify-center">
          <Logo large />
        </div>
        <div>
          <h1 className="text-lg font-semibold">Set up two-factor sign-in</h1>
          <p className="mt-1 text-sm text-fg-muted">
            This system requires a second step at sign-in
            {me ? ` for ${me.username}` : ""}. Add a passkey (recommended) or an
            authenticator app to continue.
          </p>
        </div>
        <PasskeysCard onAdded={continueOn} />
        <AuthenticatorAppCard onEnabled={continueOn} />
        <div className="flex justify-end">
          <Button variant="ghost" onClick={() => void logout()}>
            <LogOut className="size-4" /> Sign out
          </Button>
        </div>
      </div>
    </div>
  );
}

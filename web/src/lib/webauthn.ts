// Passkeys (WebAuthn) in the browser. The API sends options with binary
// fields as base64url strings and takes the credential back the same way
// (the format of PublicKeyCredential.toJSON()).

type Json = Record<string, unknown>;

function fromB64u(s: string): ArrayBuffer {
  const b64 = s.replace(/-/g, "+").replace(/_/g, "/");
  const bin = atob(b64 + "===".slice((b64.length + 3) % 4));
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out.buffer;
}

function toB64u(buf: ArrayBuffer | null | undefined): string | undefined {
  if (!buf) return undefined;
  const bytes = new Uint8Array(buf);
  let bin = "";
  for (const b of bytes) bin += String.fromCharCode(b);
  return btoa(bin).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

function descriptors(list: unknown) {
  return ((list as Json[] | undefined) ?? []).map((d) => ({
    ...d,
    id: fromB64u(d.id as string),
  })) as PublicKeyCredentialDescriptor[];
}

/** True when this browser can use passkeys at all. */
export function passkeysSupported(): boolean {
  return (
    typeof window !== "undefined" &&
    window.isSecureContext &&
    typeof window.PublicKeyCredential === "function" &&
    !!navigator.credentials
  );
}

/** A readable message for errors from navigator.credentials. */
export function passkeyError(err: unknown): string {
  if (err instanceof DOMException) {
    switch (err.name) {
      case "NotAllowedError":
        return "The passkey prompt was closed or timed out.";
      case "InvalidStateError":
        return "This device or passkey provider already has a passkey for your account.";
      case "SecurityError":
        return "The browser refused to use passkeys here. They need EasyManager opened by its host name, with a certificate the browser trusts.";
      case "AbortError":
        return "The passkey request was cancelled.";
    }
    return err.message;
  }
  return err instanceof Error ? err.message : String(err);
}

/** Runs navigator.credentials.create with the API's creation options. */
export async function createPasskey(options: Json): Promise<Json> {
  const pk = options.publicKey as Json;
  const user = pk.user as Json;
  const publicKey = {
    ...pk,
    challenge: fromB64u(pk.challenge as string),
    user: { ...user, id: fromB64u(user.id as string) },
    excludeCredentials: descriptors(pk.excludeCredentials),
  } as unknown as PublicKeyCredentialCreationOptions;
  const cred = (await navigator.credentials.create({
    publicKey,
  })) as PublicKeyCredential | null;
  if (!cred) throw new Error("No passkey was created.");
  const r = cred.response as AuthenticatorAttestationResponse;
  return {
    id: cred.id,
    rawId: toB64u(cred.rawId),
    type: cred.type,
    authenticatorAttachment: cred.authenticatorAttachment ?? undefined,
    response: {
      clientDataJSON: toB64u(r.clientDataJSON),
      attestationObject: toB64u(r.attestationObject),
      transports: r.getTransports?.() ?? [],
    },
    clientExtensionResults: cred.getClientExtensionResults(),
  };
}

/** Runs navigator.credentials.get with the API's request options. */
export async function getPasskey(options: Json): Promise<Json> {
  const pk = options.publicKey as Json;
  const publicKey = {
    ...pk,
    challenge: fromB64u(pk.challenge as string),
    allowCredentials: descriptors(pk.allowCredentials),
  } as unknown as PublicKeyCredentialRequestOptions;
  const cred = (await navigator.credentials.get({
    publicKey,
  })) as PublicKeyCredential | null;
  if (!cred) throw new Error("No passkey was used.");
  const r = cred.response as AuthenticatorAssertionResponse;
  return {
    id: cred.id,
    rawId: toB64u(cred.rawId),
    type: cred.type,
    authenticatorAttachment: cred.authenticatorAttachment ?? undefined,
    response: {
      clientDataJSON: toB64u(r.clientDataJSON),
      authenticatorData: toB64u(r.authenticatorData),
      signature: toB64u(r.signature),
      userHandle: toB64u(r.userHandle),
    },
    clientExtensionResults: cred.getClientExtensionResults(),
  };
}

/** A default name for a new passkey, from the browser's platform. */
export function defaultPasskeyName(): string {
  const ua = navigator.userAgent;
  const os = /iPhone|iPad/.test(ua)
    ? "iPhone or iPad"
    : /Android/.test(ua)
      ? "Android"
      : /Mac OS X/.test(ua)
        ? "Mac"
        : /Windows/.test(ua)
          ? "Windows"
          : /Linux/.test(ua)
            ? "Linux"
            : "";
  return os ? `Passkey on ${os}` : "Passkey";
}

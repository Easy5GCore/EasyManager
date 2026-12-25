// Secret fields: how the reference marks them and how the try-it console
// masks them before showing or remembering anything.
import type { Schema } from "./types.ts";

export const MASK = "••••••••";

// Field names that hold a secret value (not flags such as has_password).
const SECRET_NAMES = new Set([
  "password",
  "passwd",
  "passphrase",
  "new_password",
  "current_password",
  "old_password",
  "secret",
  "client_secret",
  "shared_secret",
  "token",
  "access_token",
  "refresh_token",
  "api_token",
  "api_key",
  "apikey",
  "csrf_token",
  "setup_token",
  "ticket",
  "private_key",
  "privkey",
  "totp_secret",
  "recovery_codes",
  "authorization",
  "cookie",
]);
const SECRET_SUFFIX = /_(password|passphrase|secret|token|private_key|api_key)$/i;

/** isSecretName reports whether a field name holds a secret. */
export function isSecretName(name: string | undefined): boolean {
  if (!name) return false;
  const n = name.toLowerCase();
  return SECRET_NAMES.has(n) || SECRET_SUFFIX.test(n);
}

/**
 * isSecretSchema reports whether a field is secret by its schema
 * (writeOnly, format password, "write-only" in its description) or by
 * its name. Boolean and numeric fields are never secret: they are flags
 * such as "secret: true" or "has_password".
 */
export function isSecretSchema(name: string | undefined, s: Schema | undefined, types: string[] = []): boolean {
  if (types.length && types.every((t) => t === "boolean" || t === "integer" || t === "number")) return false;
  if (s?.writeOnly || s?.format === "password") return true;
  if (s?.description && /write-only|never returned/i.test(s.description)) return true;
  return isSecretName(name);
}

/** Values that are secret wherever they appear (EasyManager API tokens). */
const TOKEN_VALUE = /^emgr_[A-Za-z0-9_-]{8,}$/;

/**
 * maskSecrets returns a deep copy of value with secret string values
 * replaced by MASK. Keys are matched by name, plus any in `extra` (names the
 * schema marks secret); API token values are masked under any key.
 */
export function maskSecrets(value: unknown, extra?: ReadonlySet<string>): unknown {
  const secretKey = (k: string) => isSecretName(k) || !!extra?.has(k);
  const walk = (v: unknown, underSecret: boolean): unknown => {
    if (typeof v === "string") {
      if ((underSecret && v !== "") || TOKEN_VALUE.test(v)) return MASK;
      return v;
    }
    if (Array.isArray(v)) return v.map((x) => walk(x, underSecret));
    if (v && typeof v === "object") {
      const o: Record<string, unknown> = {};
      for (const [k, x] of Object.entries(v)) o[k] = walk(x, secretKey(k));
      return o;
    }
    return v;
  };
  return walk(value, false);
}

/** maskJSONText masks a JSON document's secrets; non-JSON text is returned as is. */
export function maskJSONText(text: string, extra?: ReadonlySet<string>): { text: string; masked: boolean } {
  let parsed: unknown;
  try {
    parsed = JSON.parse(text);
  } catch {
    return { text, masked: false };
  }
  const m = maskSecrets(parsed, extra);
  const out = JSON.stringify(m, null, 2);
  return { text: out, masked: out !== JSON.stringify(parsed, null, 2) };
}

/** maskHeaders hides credentials in request or response headers. */
export function maskHeaders(headers: [string, string][]): [string, string][] {
  return headers.map(([k, v]) => {
    const n = k.toLowerCase();
    if (n === "authorization") return [k, v.replace(/^(\w+)\s+.*/, `$1 ${MASK}`)];
    if (n === "cookie" || n === "set-cookie" || n === "x-csrf-token") return [k, MASK];
    return [k, v];
  });
}

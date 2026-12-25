// Service accounts: helpers for the page's forms (pure, tested in
// serviceaccounts.test.ts).

/** The name rule the API enforces (2-64 letters, digits, '.', '_' or '-'). */
export const NAME_RE = /^[A-Za-z0-9._-]{2,64}$/;

/** Roles a person can't give a service account here, with the reason (none
 * today: every role can be given). */
export const RESERVED_ROLES: Record<string, string> = {};

function v4(s: string): boolean {
  const p = s.split(".");
  return p.length === 4 && p.every((x) => /^\d{1,3}$/.test(x) && Number(x) <= 255 && (x === "0" || !x.startsWith("0")));
}

function v6(s: string): boolean {
  if (!/^[0-9A-Fa-f:.]+$/.test(s) || !s.includes(":")) return false;
  const dbl = s.split("::");
  if (dbl.length > 2) return false;
  const groups = (x: string) => (x === "" ? [] : x.split(":"));
  const all = [...groups(dbl[0]), ...(dbl.length === 2 ? groups(dbl[1]) : [])];
  let n = 0;
  for (let i = 0; i < all.length; i++) {
    const g = all[i];
    if (i === all.length - 1 && g.includes(".")) {
      if (!v4(g)) return false;
      n += 2;
      continue;
    }
    if (!/^[0-9A-Fa-f]{1,4}$/.test(g)) return false;
    n++;
  }
  return dbl.length === 2 ? n < 8 : n === 8;
}

export interface SourceCheck {
  /** The entries as the API gets them (trimmed, empty lines dropped). */
  sources: string[];
  /** One message per bad line, "line 2: …". */
  errors: string[];
}

/**
 * Parses the "allowed sources" box: one address or CIDR per line (commas
 * and spaces separate too). A bare address means that host only (/32 or
 * /128). An empty box means "anywhere".
 */
export function parseSources(text: string): SourceCheck {
  const out: SourceCheck = { sources: [], errors: [] };
  const lines = text.split(/\n/);
  lines.forEach((line, i) => {
    for (const raw of line.split(/[,\s]+/)) {
      const x = raw.trim();
      if (!x) continue;
      const [addr, bits, extra] = x.split("/");
      const isV4 = v4(addr);
      const isV6 = !isV4 && v6(addr);
      if (extra !== undefined || (!isV4 && !isV6)) {
        out.errors.push(`line ${i + 1}: ${x} is not an IPv4 or IPv6 address or CIDR`);
        continue;
      }
      if (bits !== undefined) {
        const max = isV4 ? 32 : 128;
        if (!/^\d{1,3}$/.test(bits) || Number(bits) > max) {
          out.errors.push(`line ${i + 1}: ${x} has a prefix length outside 0-${max}`);
          continue;
        }
        if (Number(bits) === 0) {
          out.errors.push(`line ${i + 1}: ${x} matches every address; leave the box empty for "anywhere" instead`);
          continue;
        }
      }
      if (out.sources.includes(x)) continue;
      out.sources.push(x);
    }
  });
  return out;
}

/** The permissions a set of roles grants (sorted, unique). */
export function permissionsOf(roles: { name: string; permissions?: string[] | null }[], names: string[]): string[] {
  const s = new Set<string>();
  for (const r of roles) if (names.includes(r.name)) for (const p of r.permissions ?? []) s.add(p);
  return [...s].sort();
}

/** A ready-to-run check of a new token against this EasyManager. */
export function curlExample(origin: string, token: string): string {
  return `curl -sS -H 'Authorization: Bearer ${token}' ${origin.replace(/\/$/, "")}/api/v1/auth/me`;
}

/** The token's state word and tone. */
export function tokenState(
  t: { revoked: boolean; expires_at?: string | null },
  now: Date = new Date(),
): { word: "active" | "revoked" | "expired" | "expiring"; tone: "ok" | "err" | "neutral" | "warn"; help: string } {
  if (t.revoked) return { word: "revoked", tone: "neutral", help: "Revoked: every call with it gets 401 auth.token_revoked." };
  if (t.expires_at) {
    const e = new Date(t.expires_at).getTime();
    if (e <= now.getTime()) return { word: "expired", tone: "err", help: "Past its expiry: every call with it gets 401 auth.token_expired. Issue a new token." };
    if (e - now.getTime() < 7 * 24 * 3600 * 1000)
      return { word: "expiring", tone: "warn", help: "Stops working within 7 days. Rotate it, or issue a new one, before then." };
  }
  return { word: "active", tone: "ok", help: "Works now, from the allowed sources, with the listed permissions." };
}

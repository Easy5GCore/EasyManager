// Mirrors internal/secretkey: whether a configuration key names a secret,
// judged on the key's words ("keepalive" and "password_format" are not
// secrets; "hss_key" and "md5secret" are). Keep the lists in step with the
// Go package.

const strongWords = ["password", "passwd", "passphrase", "secret", "apikey", "credential", "requirepass", "masterauth"];
const finalWords = new Set(["pass", "pwd", "token", "psk", "cred", "creds", "ha1", "ha1b", "authtoken", "apitoken", "accesstoken"]);
const passFalse = new Set(["bypass", "compass", "overpass", "surpass", "underpass", "multipass", "onepass", "twopass", "firstpass", "repass"]);
const valueWords = new Set(["hash", "value", "md5", "digest", "hex", "b64", "base64", "plain", "plaintext", "raw", "encrypted", "string"]);
const meta = new Set(
  `format fmt file files filename path paths dir directory folder
  type types mode modes column columns col avp field fields length len min max minimum maximum size bits
  policy policies algorithm algorithms algo alg cipher ciphers encoding charset
  expire expires expiry expiration expired age ttl timeout timeouts interval lifetime period delay duration
  enabled enable disabled disable required require optional prompt name names id ids index header headers
  param params parameter parameters attempts retries retry errors error count counter rounds iterations
  validation validate check checks store storage backend provider source method methods scheme hint
  regex regexp pattern seconds secs sec minutes mins hours days ms msec millis limit limits version cache
  prefix suffix delimiter separator label description desc comment title text message msg
  log logging debug level list table query sql command cmd script program exec helper env var variable
  endpoint host port address addr server location ref reference kind class flag flags option options
  support supported only allowed allow deny auto generation generate rotation rotate refresh renew reuse
  usage use used bucket rate window threshold set changed change reset lock locked lockout history
  strength complexity quality digits chars characters uppercase lowercase special
  passwords secrets tokens keys user username login account owner group realm`.split(/\s+/).filter(Boolean),
);
const notKeyQualifier = new Set(
  "primary foreign sort partition unique index cache map hash lookup group public pub table row column shard routing hot kv dict json match search join composite natural surrogate idempotency dedup cert certificate host".split(" "),
);
const keyWords = new Set(["privatekey", "secretkey", "authkey", "accesskey", "sharedkey", "apikey", "hsskey", "presharedkey", "encryptionkey", "signingkey"]);
const notSecretKeys = new Set(["loadcredential", "loadcredentialencrypted", "importcredential", "setcredentialencrypted", "minpassword", "externpass", "externpassnotify", "tlscred"]);

/** Splits a key into lower-case words at punctuation and lower-to-upper case changes. */
export function keyWordsOf(key: string): string[] {
  return key
    .replace(/([a-z])([A-Z])/g, "$1 $2")
    .split(/[^A-Za-z0-9]+/)
    .filter(Boolean)
    .map((w) => w.toLowerCase());
}

/** Whether a configuration key names a secret value. */
export function isSecretKey(key: string): boolean {
  const w = keyWordsOf(key);
  if (!w.length || notSecretKeys.has(w.join(""))) return false;
  if (w.includes("expired")) return false;
  const last = w[w.length - 1];
  if (meta.has(last)) return false;
  if (finalWords.has(last)) return true;
  if (strongWords.some((s) => last.includes(s))) return true;
  if (last.endsWith("pass") && !passFalse.has(last)) return true;
  if (keyWords.has(last)) return true;
  if (last === "key" && w.length >= 2 && !notKeyQualifier.has(w[w.length - 2])) return true;
  if (valueWords.has(last) && w.length >= 2) return isSecretKey(w.slice(0, -1).join("_"));
  return false;
}

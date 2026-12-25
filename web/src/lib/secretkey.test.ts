// Run: npm --prefix web test. Mirrors internal/secretkey TestClassify (a subset).
import { test } from "node:test";
import assert from "node:assert/strict";
import { isSecretKey } from "./secretkey.ts";

test("secret names are secrets", () => {
  for (const k of ["password", "md5secret", "requirepass", "api_key", "auth_token", "hss_key", "provisioning_key", "ari_password",
    "mysql-pass", "tls-key-file-pass", "basicAuthPassword", "outbound_auth/password", "md5_cred", "DB_PASS", "password_hash", "SetCredential"])
    assert.equal(isSecretKey(k), true, k);
});

test("other names are not", () => {
  for (const k of ["keepalive", "bypass", "dtls-passive", "password_format", "password_column", "secret_file", "token_expiry",
    "max-password-errors", "connect-expired-password", "old-passwords", "key", "primary_key", "public_key", "ari_port", "username",
    "auth_type", "LoadCredential", "minpassword", "externpass"])
    assert.equal(isSecretKey(k), false, k);
});

// Run: npm --prefix web test.
import { test } from "node:test";
import assert from "node:assert/strict";
import { NAME_RE, curlExample, parseSources, permissionsOf, tokenState } from "./serviceaccounts.ts";

test("sources: addresses and CIDRs, one per line, empty means anywhere", () => {
  assert.deepEqual(parseSources(""), { sources: [], errors: [] });
  assert.deepEqual(parseSources("  \n \n"), { sources: [], errors: [] });
  const ok = parseSources("198.51.100.10\n203.0.113.0/24, 2001:db8::/32\n::1\n198.51.100.10");
  assert.deepEqual(ok.errors, []);
  assert.deepEqual(ok.sources, ["198.51.100.10", "203.0.113.0/24", "2001:db8::/32", "::1"]);
  assert.deepEqual(parseSources("::ffff:192.0.2.1").errors, []);
});

test("sources: bad lines are named", () => {
  const bad = parseSources("198.51.100.300\nexample.net\n10.0.0.0/33\n0.0.0.0/0\n01.2.3.4\n1:2:3:4:5:6:7:8:9\n10.0.0.0/8/1");
  assert.equal(bad.sources.length, 0);
  assert.equal(bad.errors.length, 7);
  assert.match(bad.errors[0], /^line 1: 198\.51\.100\.300/);
  assert.match(bad.errors[3], /every address/);
});

test("names follow the API's rule", () => {
  assert.ok(NAME_RE.test("provisioning-bot"));
  assert.ok(NAME_RE.test("crm.prod_1"));
  assert.ok(!NAME_RE.test("a"));
  assert.ok(!NAME_RE.test("has:colon"));
  assert.ok(!NAME_RE.test("has space"));
});

test("permissions of roles are unique and sorted", () => {
  const roles = [
    { name: "a", permissions: ["logs.read", "config.read"] },
    { name: "b", permissions: ["logs.read", "network.write"] },
    { name: "c", permissions: null },
  ];
  assert.deepEqual(permissionsOf(roles, ["a", "b", "c"]), ["config.read", "logs.read", "network.write"]);
  assert.deepEqual(permissionsOf(roles, []), []);
});

test("curl example calls /auth/me with the bearer token", () => {
  assert.equal(
    curlExample("https://manager.example.net:8443/", "emgr_x"),
    "curl -sS -H 'Authorization: Bearer emgr_x' https://manager.example.net:8443/api/v1/auth/me",
  );
});

test("token states", () => {
  const now = new Date("2026-12-17T10:00:00Z");
  assert.equal(tokenState({ revoked: true }, now).word, "revoked");
  assert.equal(tokenState({ revoked: false }, now).word, "active");
  assert.equal(tokenState({ revoked: false, expires_at: "2026-12-17T09:00:00Z" }, now).word, "expired");
  assert.equal(tokenState({ revoked: false, expires_at: "2026-12-20T09:00:00Z" }, now).word, "expiring");
  assert.equal(tokenState({ revoked: false, expires_at: "2027-12-20T09:00:00Z" }, now).word, "active");
});

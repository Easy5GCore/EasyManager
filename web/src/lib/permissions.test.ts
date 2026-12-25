// Run: npm --prefix web test. Cluster permission gating.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { CLUSTER_PERMISSIONS, adoptBlocked, clusterAccess, pagePermission } from "./permissions.ts";

test("cluster access follows the role's permissions", () => {
  assert.deepEqual(clusterAccess(undefined), { read: false, write: false });
  assert.deepEqual(clusterAccess(["cluster.read"]), { read: true, write: false });
  assert.deepEqual(clusterAccess(["cluster.read", "cluster.write"]), { read: true, write: true });
  // Writing without reading is nothing.
  assert.deepEqual(clusterAccess(["cluster.write"]), { read: false, write: false });
});

test("controls say why they are off", () => {
  assert.equal(adoptBlocked(clusterAccess(["cluster.read", "cluster.write"])), "");
  assert.match(adoptBlocked(clusterAccess(["cluster.read"])), /cluster\.write/);
  assert.match(adoptBlocked(clusterAccess([])), /cluster\.read/);
});

test("pages need their permission", () => {
  assert.equal(pagePermission("/cluster"), "cluster.read");
  assert.equal(pagePermission("/adopt"), "cluster.write");
  assert.equal(pagePermission("/clusterx"), "");
  assert.equal(pagePermission("/"), "");
});

test("the sidebar gates the cluster pages", () => {
  const shell = readFileSync(new URL("../components/layout/AppShell.tsx", import.meta.url), "utf8");
  assert.match(shell, /to: "\/cluster",[^}]*perm: CLUSTER_READ/s);
  assert.match(shell, /to: "\/adopt",[^}]*perm: CLUSTER_WRITE/s);
});

test("the cluster permissions are the server's", () => {
  const rbac = readFileSync(new URL("../../../internal/auth/rbac.go", import.meta.url), "utf8");
  assert.deepEqual([...CLUSTER_PERMISSIONS], ["cluster.read", "cluster.write"]);
  for (const p of CLUSTER_PERMISSIONS) assert.ok(rbac.includes(`"${p}"`), p);
});

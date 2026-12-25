// Run: npm --prefix web test. The cluster diagram is one drawing for every
// product's HA page: its files are byte-identical in EasyOpen5GS (the source),
// EasyIMS and EasyDNS. This fails when a copy drifts from the hashes in
// cluster.shared.json. To change the diagram: change it in EasyOpen5GS,
// update the hashes here (the failure prints them), then copy the files
// listed there and the manifest itself to the other two web apps (same
// paths; their web/scripts/sync-cluster-diagram.sh does it).
// SHARED FILE: byte-identical in EasyOpen5GS, EasyIMS, EasyDNS and EasyManager.
import { test } from "node:test";
import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { readFileSync } from "node:fs";

const web = new URL("../../", import.meta.url);
const manifest = JSON.parse(readFileSync(new URL("src/lib/cluster.shared.json", web), "utf8")) as { files: Record<string, string> };

test("the cluster diagram's files are the shared copy, byte for byte", () => {
  const got = Object.fromEntries(Object.keys(manifest.files).map((f) => [f, createHash("sha256").update(readFileSync(new URL(f, web))).digest("hex")]));
  assert.deepEqual(got, manifest.files, `the shared cluster diagram drifted; copy it from EasyOpen5GS. Hashes now: ${JSON.stringify(got, null, 2)}`);
});

test("the shared files cover the drawing, its model and their tests", () => {
  assert.deepEqual(Object.keys(manifest.files).sort(), ["src/components/ha/ClusterDiagram.tsx", "src/lib/cluster.test.ts", "src/lib/cluster.ts", "src/lib/clusterlayout.test.ts", "src/lib/clusterlayout.ts", "src/lib/clustershared.test.ts"]);
});

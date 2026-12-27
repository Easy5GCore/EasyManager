import assert from "node:assert/strict";
import { test } from "node:test";
import { fileState, filePath, keptCount, keptPath, stackFile, type EpdgFile } from "./epdgfiles.ts";

const f = (path: string, o: Partial<EpdgFile> = {}): EpdgFile => ({
  path, kind: "stack", language: "yaml", exists: true, size: 1, sha256: "x", tracked: true, state: "in_sync", new_pending: false, writable: true, ...o,
});

test("builds the forwarder paths without the leading slash", () => {
  assert.equal(filePath("/opt/epdg/compose.yml"), "/api/v1/files/opt/epdg/compose.yml");
  assert.equal(keptPath("/opt/epdg/epdg/epdg.yaml"), "/api/v1/settings/kept/opt/epdg/epdg/epdg.yaml");
  assert.equal(filePath("/etc/systemd/network/20-a b.network"), "/api/v1/files/etc/systemd/network/20-a%20b.network");
});

test("finds the stack files and counts the kept ones", () => {
  const files = [f("/opt/epdg/epdg/epdg.yaml"), f("/opt/epdg/aaa/aaa.config", { language: "erlang", new_pending: true }), f("/opt/epdg/compose.yml", { kind: "compose" })];
  assert.equal(stackFile(files, "epdg")?.path, "/opt/epdg/epdg/epdg.yaml");
  assert.equal(stackFile(files, "aaa")?.language, "erlang");
  assert.equal(keptCount(files), 1);
  assert.equal(stackFile([], "aaa"), undefined);
});

test("labels the states", () => {
  assert.equal(fileState("hand_edited").tone, "warn");
  assert.equal(fileState("whatever").label, "whatever");
});

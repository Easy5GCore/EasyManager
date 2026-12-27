import assert from "node:assert/strict";
import { test } from "node:test";
import { RAW_FILES_PATH, driftCount, withRawFiles, editHint, groupFiles, monacoLanguage, stateBadge, type RenderedFile } from "./rawfiles.ts";

const f = (path: string, o: Partial<RenderedFile> = {}): RenderedFile => ({
  path, kind: "core", language: "yaml", state: "in_sync", drift: false, rendered_sha256: "x", live_exists: true, size: 1, edit: "component_draft", ...o,
});

test("labels and tones every state, and passes an unknown one through", () => {
  assert.deepEqual(stateBadge("hand_edited"), { label: "Hand Edited", tone: "warn" });
  assert.equal(stateBadge("conflict").tone, "err");
  assert.equal(stateBadge("in_sync").tone, "ok");
  assert.deepEqual(stateBadge("future_state"), { label: "future_state", tone: "neutral" });
});

test("maps node languages to Monaco's, Erlang terms to the registered tokenizer", () => {
  assert.equal(monacoLanguage("yaml"), "yaml");
  assert.equal(monacoLanguage("erlang"), "eterm");
  assert.equal(monacoLanguage("plaintext"), "plaintext");
  assert.equal(monacoLanguage("something"), "plaintext");
});

test("counts drift and groups by component with host files apart", () => {
  const files = [
    f("/etc/open5gs/upf.yaml", { component: "upf" }),
    f("/etc/open5gs/amf.yaml", { component: "amf", drift: true, state: "hand_edited" }),
    f("/etc/systemd/network/10-a.network", { kind: "network", edit: "plan", language: "ini" }),
    f("/etc/hosts", { edit: "read_only" }),
  ];
  assert.equal(driftCount(files), 1);
  assert.deepEqual(groupFiles(files).map((g) => g.name), ["amf", "Host Files", "Host Network", "upf"]);
  assert.equal(editHint("read_only"), "Read only");
  assert.match(editHint("plan"), /deploy/);
});

test("adds the console's Raw Files page once, per node, after the product's own pages", () => {
  const own = [{ id: "a", title: "A", items: [{ path: "/", label: "Overview" }] }];
  const out = withRawFiles(own);
  assert.equal(out.length, 2);
  assert.deepEqual(out[1].items, [{ path: RAW_FILES_PATH, label: "Raw Files", scope: "node" }]);
  assert.equal(withRawFiles(out), out);
  assert.equal(own.length, 1);
});

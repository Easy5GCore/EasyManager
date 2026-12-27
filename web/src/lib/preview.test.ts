import assert from "node:assert/strict";
import { test } from "node:test";
import { countChips, filterItems, hiddenCount, isChange, itemPathId, monacoLanguage, partStateLabel, statusLabel, statusTone, totalChanges, type PreviewItemLike } from "./preview.ts";

const mk = (id: string, name: string, status: string, kind = "file", summary = ""): PreviewItemLike => ({ id, group: "files", kind, name, status, diffable: true, summary });
const items = [
  mk("1", "/etc/open5gs/amf.yaml", "changed", "file", "12 lines differ"),
  mk("2", "/etc/open5gs/smf.yaml", "unchanged"),
  mk("3", "Subscribers", "added", "subscribers", "backup 14, now 15"),
  mk("4", "/etc/old.conf", "removed"),
  mk("5", "Listen Address", "kept", "setting"),
];

test("statuses are toned: added green, removed red, changed amber, the rest grey", () => {
  assert.deepEqual(["added", "removed", "changed", "kept", "unchanged"].map(statusTone), ["ok", "err", "warn", "neutral", "neutral"]);
  assert.equal(statusLabel("changed"), "Changed");
});

test("the default filter shows changes only; Show All adds kept and unchanged", () => {
  assert.deepEqual(filterItems(items, { showAll: false, text: "" }).map((i) => i.id), ["1", "3", "4"]);
  assert.equal(filterItems(items, { showAll: true, text: "" }).length, 5);
  assert.equal(hiddenCount(items), 2);
  assert.equal(isChange("kept"), false);
});

test("the text filter matches name, kind, summary and status; every word must match", () => {
  assert.deepEqual(filterItems(items, { showAll: true, text: "OPEN5GS yaml" }).map((i) => i.id), ["1", "2"]);
  assert.deepEqual(filterItems(items, { showAll: false, text: "subscribers" }).map((i) => i.id), ["3"]);
  assert.deepEqual(filterItems(items, { showAll: true, text: "kept" }).map((i) => i.id), ["5"]);
  assert.deepEqual(filterItems(items, { showAll: false, text: "listen" }), []);
});

test("the header chips are in a fixed order with Label: Value text", () => {
  const chips = countChips({ changed: 3, added: 1, removed: 0, kept: 2, unchanged: 9 });
  assert.deepEqual(chips.map((c) => c.label), ["Changed: 3", "Added: 1", "Removed: 0", "Kept: 2", "Unchanged: 9"]);
  assert.equal(countChips(undefined)[0].label, "Changed: 0");
});

test("the diff opens with the item's language, plaintext for text", () => {
  assert.equal(monacoLanguage("yaml"), "yaml");
  assert.equal(monacoLanguage("text"), "plaintext");
  assert.equal(monacoLanguage(undefined), "plaintext");
  assert.equal(monacoLanguage("shell"), "shell");
});

test("an item id is escaped for the URL and part states are named", () => {
  assert.equal(itemPathId("f:/etc/open5gs/amf.yaml"), "f%3A%2Fetc%2Fopen5gs%2Famf.yaml");
  assert.equal(partStateLabel("unsupported").tone, "warn");
  assert.equal(partStateLabel("error").label, "Failed");
  const c = { changed: 1, added: 2, removed: 3, kept: 4, unchanged: 5 };
  assert.equal(totalChanges([{ counts: c }, { counts: c }]), 12);
});

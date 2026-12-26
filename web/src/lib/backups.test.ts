import assert from "node:assert/strict";
import { test } from "node:test";
import {
  backupTone,
  canAdvance,
  defaultParts,
  orderedParts,
  partName,
  partsSummary,
  partTone,
  passphraseProblem,
  restoreWarnings,
  scheduleProblem,
  scheduleWords,
  stepRows,
  type HintLike,
} from "./backups.ts";

const hints: HintLike[] = [
  { kind: "epdg-b", product: "EasyCore-ePDG", restorable: true, impact: "x", warning: "Wi-Fi calling clients reconnect.", order: 4 },
  { kind: "dns", product: "EasyDNS", restorable: true, impact: "x", order: 1 },
  { kind: "core", product: "EasyOpen5GS", restorable: true, impact: "x", warning: "Affects service.", order: 2 },
  { kind: "ims", product: "EasyIMS", restorable: false, reason: "newer", impact: "x", order: 3 },
  { kind: "epdg-a", product: "EasyCore-ePDG", restorable: true, impact: "x", warning: "Wi-Fi calling clients reconnect.", order: 5 },
  { kind: "easymanager", product: "EasyManager", restorable: false, impact: "x", order: 0 },
];

test("parts are named and toned", () => {
  assert.equal(partName("epdg-a"), "ePDG, Node A");
  assert.equal(partName("zzz"), "zzz");
  assert.equal(partTone("ok"), "ok");
  assert.equal(partTone("skipped"), "warn");
  assert.equal(partTone("failed"), "err");
  assert.equal(backupTone("complete"), "ok");
  assert.equal(backupTone("partial"), "warn");
});

test("a partial backup says what is missing", () => {
  assert.equal(partsSummary([{ kind: "core", status: "ok" }, { kind: "ims", status: "skipped" }]), "1 of 2 Parts; Missing: EasyIMS");
  assert.equal(partsSummary([{ kind: "core", status: "ok" }]), "1 of 1 Parts");
});

test("the passphrase needs 12 characters and a matching confirmation", () => {
  assert.match(passphraseProblem("short", "short"), /12/);
  assert.match(passphraseProblem("long enough pass", "long enough pasS"), /match/);
  assert.equal(passphraseProblem("long enough pass", "long enough pass"), "");
});

test("job steps become progress rows, amber and red for parts left out", () => {
  const rows = stepRows([
    { seq: 0, name: "a", status: "succeeded", detail: "Done (1.0 KB)" },
    { seq: 1, name: "b", status: "succeeded", detail: "Not included: not owned" },
    { seq: 2, name: "c", status: "succeeded", detail: "Failed: refused" },
    { seq: 3, name: "d", status: "running" },
    { seq: 4, name: "e", status: "pending" },
    { seq: 5, name: "f", status: "failed", error: "boom" },
  ]);
  assert.deepEqual(rows.map((r) => r.tone), ["ok", "warn", "err", "info", "neutral", "err"]);
  assert.equal(rows[1].state, "Not Included");
  assert.equal(rows[5].note, "boom");
  assert.deepEqual(stepRows(undefined), []);
});

test("a part's step carries its own state: failed is red, skipped is amber and Not Included", () => {
  const rows = stepRows([
    { seq: 0, name: "dns", status: "failed", detail: "Failed: starting the backup: 403", error: "starting the backup: 403" },
    { seq: 1, name: "ims", status: "skipped", detail: "Not included: not owned", error: "not owned" },
  ]);
  assert.deepEqual(rows.map((r) => [r.tone, r.state]), [["err", "Failed"], ["warn", "Not Included"]]);
  assert.match(rows[0].note, /403/);
});

test("the restore wizard only lets a valid choice through", () => {
  const base = { passphrase: "", inspected: false, parts: [] as string[], confirm: "" };
  assert.equal(canAdvance("open", base), false);
  assert.equal(canAdvance("open", { ...base, passphrase: "x", inspected: false }), false);
  assert.equal(canAdvance("open", { ...base, passphrase: "x", inspected: true }), true);
  assert.equal(canAdvance("parts", base), false);
  assert.equal(canAdvance("parts", { ...base, parts: ["core"] }), true);
  assert.equal(canAdvance("confirm", { ...base, parts: ["core"], confirm: "restore" }), false);
  assert.equal(canAdvance("confirm", { ...base, parts: ["core"], confirm: "RESTORE" }), true);
  assert.equal(canAdvance("confirm", { ...base, parts: [], confirm: "RESTORE" }), false);
});

test("the default choice is what can be restored, in the restore order, with each warning once", () => {
  assert.deepEqual(defaultParts(hints), ["epdg-b", "dns", "core", "epdg-a"]);
  assert.deepEqual(orderedParts(hints, ["epdg-a", "core", "dns"]).map((h) => h.kind), ["dns", "core", "epdg-a"]);
  assert.deepEqual(restoreWarnings(hints, ["epdg-a", "epdg-b", "core"]), ["Affects service.", "Wi-Fi calling clients reconnect."]);
});

test("schedule checks and words", () => {
  const key = "age1" + "q".repeat(58);
  const ok = { enabled: true, frequency: "daily", time: "02:30", weekday: 0, keep: 7, recipient: key };
  assert.equal(scheduleProblem(ok), "");
  assert.match(scheduleProblem({ ...ok, recipient: "" }), /age public key/);
  assert.match(scheduleProblem({ ...ok, recipient: "age1short" }), /not an age/);
  assert.match(scheduleProblem({ ...ok, time: "2:30" }), /HH:MM/);
  assert.match(scheduleProblem({ ...ok, keep: 0 }), /1 to 365/);
  assert.equal(scheduleProblem({ ...ok, enabled: false, recipient: "" }), "");
  assert.equal(scheduleWords(ok), "Every day at 02:30 UTC, Keeping 7");
  assert.equal(scheduleWords({ ...ok, frequency: "weekly", weekday: 1 }), "Every Monday at 02:30 UTC, Keeping 7");
  assert.equal(scheduleWords({ ...ok, enabled: false }), "Off");
});

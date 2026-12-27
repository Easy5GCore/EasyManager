// Run: npm --prefix web test. The alert engine's counts, badge and channel form.
import { test } from "node:test";
import assert from "node:assert/strict";
import { badgeText, badgeTone, channelProblem, emptyChannel, engineCounts, silencePrefix, splitList, type EngineAlert } from "./alertengine.ts";

const a = (over: Partial<EngineAlert>): EngineAlert => ({
  rule: "node_alert", rule_title: "A node reports an alert", key: "core-a/disk_low/root", title: "t", detail: "", severity: "warning", source: "EasyOpen5GS node A",
  since: "2026-12-27T10:00:00Z", firing: true, last_sent: "2026-12-27T10:00:00Z", acked: false, silenced: false, ...over,
});

test("the badge counts what is firing and not silenced", () => {
  const c = engineCounts([a({}), a({ severity: "critical" }), a({ silenced: true }), a({ firing: false }), a({ acked: true, severity: "info" })]);
  assert.deepEqual(c, { critical: 1, warning: 1, info: 1, loud: 3, silenced: 1, acked: 1, waiting: 1, total: 5 });
  assert.equal(badgeText(c), "3");
  assert.equal(badgeTone(c), "err");
  assert.equal(badgeText(engineCounts([])), "");
  assert.equal(badgeText({ ...c, loud: 120 }), "99+");
  assert.equal(badgeTone(engineCounts([a({ severity: "info" })])), "info");
  assert.equal(badgeTone(engineCounts(undefined)), "ok");
});

test("a silence covers a node by its key prefix", () => {
  assert.equal(silencePrefix({ key: "core-a/disk_low/root" }), "core-a/");
  assert.equal(silencePrefix({ key: "pair:ims:down" }), "pair:ims:down");
});

test("recipients are split on lines, commas and semicolons", () => {
  assert.deepEqual(splitList("a@example.test, b@example.test;\n c@example.test\n"), ["a@example.test", "b@example.test", "c@example.test"]);
});

test("the channel form checks what the server checks", () => {
  const t = emptyChannel("telegram");
  assert.match(channelProblem(t, false), /name/);
  t.name = "Ops";
  assert.match(channelProblem(t, false), /chat ID/);
  t.chat_id = "-100123";
  assert.match(channelProblem(t, false), /bot token/);
  assert.equal(channelProblem(t, true), "", "a stored secret is kept");
  const e = { ...emptyChannel("email"), name: "Mail", host: "smtp.example.test", from: "alerts@example.test", to: "ops@example.test" };
  assert.equal(channelProblem(e, false), "");
  assert.match(channelProblem({ ...e, username: "u" }, false), /password/);
  const w = { ...emptyChannel("webhook"), name: "Hook", secret: "ftp://x" };
  assert.match(channelProblem(w, false), /http/);
  assert.match(channelProblem({ ...emptyChannel("ntfy"), name: "n", topic: "bad topic" }, false), /topic/);
});

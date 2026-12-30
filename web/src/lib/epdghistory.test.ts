import assert from "node:assert/strict";
import { test } from "node:test";
import { causeWords, EMPTY_FILTER, exportUrl, feedWords, gapLost, lengthWords, moveWords, normCall, normList, normSession, normStatus, queryOf, resultWords, timelineLanes, normTimeline } from "./epdghistory.ts";

test("normalizers fill gaps", () => {
  assert.equal(normSession(null).imsi, "");
  assert.equal(normCall({ qci: 2 }).kind, "video");
  assert.equal(normCall({}).correlated, "pending");
  assert.equal(normCall({ ebi: 0 }).detected, "media");
  assert.equal(normCall({ ebi: 5, qci: 1 }).detected, "bearer");
  assert.equal(causeWords("media_end"), "Media Stopped");
  assert.deepEqual(normList({ items: [{ id: 3 }], total: 9 }, normSession).total, 9);
  assert.equal(normList(undefined, normSession).items.length, 0);
  assert.equal(normStatus({}).retention.days, 30);
});

test("words", () => {
  assert.equal(causeWords("ue"), "Phone Left");
  assert.equal(causeWords("node failure (inferred)", true), "Node Failure (Inferred)");
  assert.equal(causeWords(""), "");
  assert.deepEqual(resultWords("answered"), { word: "Answered", tone: "ok" });
  assert.equal(resultWords("no_answer").word, "No Answer");
  assert.equal(resultWords("failed").tone, "err");
  assert.equal(lengthWords(65), "1 Min 5 s");
  assert.equal(lengthWords(4800), "1 h 20 Min");
  assert.equal(lengthWords(null), "");
  assert.equal(moveWords({ ...normMoveStub(), type: "bucket_move", from: "a", to: "b", reason: "handback" }), "Move: Node A to Node B (Hand Back)");
  assert.equal(gapLost({ ...normMoveStub(), detail: '{"lost":42}' }), 42);
  assert.equal(gapLost({ ...normMoveStub(), detail: "x" }), 0);
});

function normMoveStub() {
  return { id: 1, at: "", node: "", type: "", address: "", from: "", to: "", reason: "", released: 0, skipped_calls: 0, duration_ms: 0, detail: "" };
}

test("queries carry only the filters of the tab", () => {
  const f = { ...EMPTY_FILTER, imsi: " 0010 ", node: "a", result: "busy", type: "bucket_move", open: true };
  assert.deepEqual(queryOf("sessions", f), { offset: 0, limit: 50, imsi: "0010", node: "a", open: true });
  assert.deepEqual(queryOf("calls", f), { offset: 0, limit: 50, imsi: "0010", node: "a", result: "busy", open: true });
  assert.deepEqual(queryOf("moves", f), { offset: 0, limit: 50, node: "a", type: "bucket_move" });
  assert.equal(exportUrl("moves", f), "/api/v1/epdg/history/moves/export?node=a&type=bucket_move");
  assert.equal(exportUrl("sessions", EMPTY_FILTER), "/api/v1/epdg/history/sessions/export");
});

test("timeline lanes clip to the window and keep open rows to now", () => {
  const t = normTimeline({
    imsi: "1", from: "2026-12-28T10:00:00Z", to: "2026-12-28T12:00:00Z",
    sessions: [
      { node: "a", address: "192.0.2.30", up_at: "2026-12-28T09:00:00Z", down_at: "2026-12-28T10:30:00Z", cause: "move" },
      { node: "b", address: "192.0.2.31", up_at: "2026-12-28T10:30:00Z", down_at: "" },
    ],
    calls: [{ node: "b", address: "192.0.2.31", start_at: "2026-12-28T11:00:00Z", end_at: "2026-12-28T11:06:00Z", qci: 1, to: "15550100" }],
  });
  const lanes = timelineLanes(t, Date.parse("2026-12-28T11:00:00Z"));
  assert.deepEqual(lanes.map((l) => l.node), ["a", "b"]);
  assert.equal(lanes[0].sessions[0].left, 0);
  assert.equal(lanes[0].sessions[0].width, 25);
  assert.equal(lanes[1].sessions[0].left, 25);
  assert.equal(lanes[1].sessions[0].width, 25);
  assert.equal(lanes[1].sessions[0].open, true);
  assert.equal(lanes[1].calls[0].left, 50);
  assert.equal(lanes[1].calls[0].width, 5);
});

test("feed words", () => {
  assert.equal(feedWords({ node: "a", feed: "tunnel", state: "standby", error: "", last_ok: "", next: 0, events: 0 }).tone, "neutral");
  assert.equal(feedWords({ node: "a", feed: "tunnel", state: "unreachable", error: "", last_ok: "", next: 0, events: 0 }).tone, "err");
});

import assert from "node:assert/strict";
import { test } from "node:test";
import {
  CALLS_24H_HINT, CALLS_NOW_HINT, FORCE_WORD, answerWords, balance, forceReady, isDual, lastMoveWords, modeOffer, modeOutcome, modeSteps, modeTarget, nodeActionOffer, normBucketsLive, normEpdgState,
  normModeView, pairActionOffer, rollbackText, rowMoveOffer, serveWord, stateView, type Bucket, type EpdgState,
} from "./epdgbuckets.ts";

const bk = (i: number, holder: string, over: Partial<Bucket> = {}): Bucket => ({ index: i, address: `192.0.2.${30 + i}`, preferred: i % 2 ? "b" : "a", holder, state: holder ? "held" : "free", sessions: 0, calls: 0, calls_24h: 0, ...over });
const dual = (over: Partial<EpdgState> = {}): EpdgState => ({
  mode: "dual-active", control_active: "a",
  serving: { a: { ready: true, sessions: 4, calls: 1, calls_24h: 0, held: 2, draining: false }, b: { ready: true, sessions: 3, calls: 0, calls_24h: 0, held: 2, draining: false } },
  buckets: [bk(0, "a"), bk(1, "b"), bk(2, "a"), bk(3, "b")], ...over,
});

test("normalizers: nothing is null, a missing mode is active-standby", () => {
  const e = normEpdgState(null);
  assert.deepEqual(e, { mode: "active-standby", control_active: "", serving: {}, buckets: [] });
  const l = normBucketsLive({ node: "a", supported: true, epdg: { mode: "dual-active", buckets: null, serving: { a: { ready: true } } }, alerts: null, hold_down_until: null });
  assert.equal(l.epdg.buckets.length, 0);
  assert.deepEqual(l.alerts, []);
  assert.equal(l.epdg.serving.a?.ready, true);
  assert.equal(l.epdg.serving.b, undefined);
  assert.equal(normBucketsLive(undefined).supported, false);
});
test("buckets sort by index and keep the last move", () => {
  const e = normEpdgState({ mode: "dual-active", buckets: [{ index: 2, address: "x" }, { index: 0, address: "y", last_move: { at: "2026-01-01T00:00:00Z", from: "b", to: "a", reason: "hand-back" } }] });
  assert.deepEqual(e.buckets.map((b) => b.index), [0, 2]);
  assert.equal(e.buckets[0].last_move?.to, "a");
  assert.equal(e.buckets[1].last_move, undefined);
});
test("active-standby and absent modes are not dual", () => {
  assert.equal(isDual(null), false);
  assert.equal(isDual({ mode: "active-standby" }), false);
  assert.equal(isDual({ mode: "" }), false);
  assert.equal(isDual({ mode: "dual-active" }), true);
});
test("state words and tones: green good, red bad", () => {
  assert.deepEqual(stateView("held"), { word: "Held", tone: "ok" });
  assert.equal(stateView("free").tone, "err");
  assert.equal(stateView("conflict").tone, "err");
  assert.equal(stateView("moving").tone, "warn");
  assert.equal(stateView("weird").word, "Weird");
});
test("balance", () => {
  const ok = balance(dual().buckets);
  assert.deepEqual([ok.a, ok.b, ok.pctA, ok.pctB, ok.balanced, ok.word, ok.tone], [2, 2, 50, 50, true, "Balanced", "ok"]);
  const away = balance([bk(0, "b"), bk(1, "b"), bk(2, "b"), bk(3, "b")]);
  assert.deepEqual([away.pctA, away.pctB, away.balanced, away.word, away.tone], [0, 100, false, "2 Away From Preferred", "warn"]);
  const free = balance([bk(0, ""), bk(1, "b")]);
  assert.equal(free.tone, "err");
  assert.equal(free.pctA + free.pctB <= 100, true);
  assert.equal(balance([]).word, "No Buckets");
});
test("last move in words", () => {
  const age = () => "4 Min Ago";
  assert.equal(lastMoveWords(undefined, 0, age), "None");
  assert.equal(lastMoveWords({ at: "x", from: "b", to: "a", reason: "hand-back" }, 0, age), "Hand Back, Node B to Node A, 4 Min Ago");
});
test("the row Move button: held buckets move to the other serving node", () => {
  const s = dual();
  assert.equal(rowMoveOffer(s, s.buckets[0], true, false).can, true);
  assert.match(rowMoveOffer(s, s.buckets[0], false, false).why, /control permission/);
  assert.match(rowMoveOffer(s, s.buckets[0], true, true).why, /running/);
  assert.match(rowMoveOffer({ ...s, mode: "active-standby" }, s.buckets[0], true, false).why, /not in dual-active/);
  assert.match(rowMoveOffer(s, bk(0, "a", { state: "moving" }), true, false).why, /moving/);
  assert.match(rowMoveOffer(dual({ serving: { ...s.serving, b: { ...s.serving.b!, draining: true } } }), s.buckets[0], true, false).why, /Node B is not serving or is drained/);
  assert.match(rowMoveOffer(s, bk(0, ""), true, false).why, /No node holds/);
});
test("node actions: drain needs the other node serving, undrain a drained node, restart in either mode", () => {
  const s = dual();
  assert.equal(nodeActionOffer(s, "drain", "a", true, false).can, true);
  assert.equal(nodeActionOffer(s, "undrain", "a", true, false).can, false);
  const drained = dual({ serving: { a: { ...s.serving.a!, draining: true }, b: s.serving.b } });
  assert.equal(nodeActionOffer(drained, "undrain", "a", true, false).can, true);
  assert.equal(nodeActionOffer(drained, "drain", "a", true, false).can, false);
  assert.match(nodeActionOffer(drained, "drain", "b", true, false).why, /Node A cannot take the buckets/);
  assert.equal(nodeActionOffer({ ...s, mode: "active-standby" }, "restart", "a", true, false).can, true);
  assert.equal(nodeActionOffer({ ...s, mode: "active-standby" }, "drain", "a", true, false).can, false);
});
test("hand back and rebalance are offered only when something is away from its preferred node", () => {
  assert.equal(pairActionOffer(dual(), true, false).can, false);
  const away = dual({ buckets: [bk(0, "b"), bk(1, "b"), bk(2, "a"), bk(3, "b")] });
  assert.equal(pairActionOffer(away, true, false).can, true);
  assert.equal(pairActionOffer(away, false, false).can, false);
});
test("force needs the typed word exactly", () => {
  assert.equal(forceReady(FORCE_WORD), true);
  for (const t of ["", "force", "Force", "FORCE ", "yes"]) assert.equal(forceReady(t), false);
});
test("answers: skipped because of calls is a warning that names Force", () => {
  assert.equal(answerWords({ accepted: false, reason: "not serving", moved: [], skipped_calls: [] }).tone, "err");
  const w = answerWords({ accepted: true, moved: ["192.0.2.30"], skipped_calls: ["192.0.2.31"] });
  assert.equal(w.tone, "warn");
  assert.match(w.text, /1 bucket moved.*left in place because of calls.*Force/);
  assert.equal(answerWords({ accepted: true, moved: [], skipped_calls: [] }).text, "Done.");
});
test("the Switch Mode offer", () => {
  const v = normModeView({ mode: "active-standby", nodes: [], can_dual_active: true, can_active_standby: false, why_active_standby: "Node A runs in active-standby mode" });
  assert.deepEqual(modeOffer(v, true), { can: true, why: "", target: "dual-active" });
  assert.match(modeOffer(v, false).why, /control permission/);
  assert.match(modeOffer({ ...v, running_job: 7 }, true).why, /running/);
  const bad = normModeView({ mode: "active-standby", why_dual_active: "SWU_BUCKETS is not set" });
  assert.equal(modeOffer(bad, true).why, "SWU_BUCKETS is not set");
  const back = normModeView({ mode: "dual-active", can_active_standby: true });
  assert.deepEqual(modeOffer(back, true), { can: true, why: "", target: "active-standby" });
  assert.match(modeOffer(normModeView({ mode: "mixed" }), true).why, /different modes/);
  assert.equal(modeOffer(undefined, true).can, false);
  assert.equal(modeTarget("dual-active"), "active-standby");
});
test("the steps match the job's and the rollback is written", () => {
  assert.equal(modeSteps("dual-active", false).length, 8);
  assert.equal(modeSteps("dual-active", true).length, 7);
  assert.ok(modeSteps("active-standby", false).includes("Wait for DNS caches"));
  assert.ok(!modeSteps("active-standby", true).includes("Wait for DNS caches"));
  assert.match(rollbackText("dual-active"), /last first/);
  assert.match(rollbackText("active-standby"), /last first/);
});
test("the job's outcome", () => {
  assert.equal(modeOutcome("succeeded", "", "dual-active").tone, "ok");
  assert.match(modeOutcome("rolled_back", "boom", "dual-active").text, /rolled back: boom.*active-standby/);
  assert.match(modeOutcome("partial", "boom", "dual-active").text, /rollback step failed/);
  assert.equal(modeOutcome("running", "", "dual-active").tone, "info");
});
test("a node card says Serving in green, and why not in red or amber", () => {
  assert.deepEqual(serveWord({ ready: true, sessions: 1, calls: 0, held: 2, draining: false }), { word: "Serving", tone: "ok" });
  assert.equal(serveWord({ ready: true, sessions: 1, calls: 0, held: 0, draining: true }).tone, "warn");
  assert.equal(serveWord({ ready: false, sessions: 0, calls: 0, held: 0, draining: false }).tone, "err");
  assert.equal(serveWord(undefined).word, "Not Serving");
});

test("pair mode warning and controller words", async () => {
  const { pairModeWarning, controllerWords, normModeView } = await import("./epdgbuckets.ts");
  const mixed = normModeView({ mode: "mixed", nodes: [{ node: "a", mode: "dual-active", controller: "v0.6.0-aa.2" }, { node: "b", mode: "active-standby", controller: "v0.5.7", controller_stale: true, peer_mode: "dual-active" }] });
  assert.match(pairModeWarning(mixed), /^Pair Mode: Mixed \(Node A: Dual-Active, Node B: Active-Standby\)/);
  assert.equal(pairModeWarning(normModeView({ mode: "dual-active", nodes: [] })), "");
  assert.equal(pairModeWarning(undefined), "");
  assert.equal(controllerWords(mixed.nodes[0]), "Node A: v0.6.0-aa.2");
  assert.equal(controllerWords(mixed.nodes[1]), "Node B: v0.5.7 (Restart Needed)");
  assert.equal(controllerWords({ node: "a", controller: "", controller_stale: false }), "Node A: Not Reported");
  assert.equal(mixed.nodes[1].peer_mode, "dual-active");
});

test("the calls of the last 24 hours are read per node and per bucket, 0 when absent", () => {
  const e = normEpdgState({ mode: "dual-active", serving: { a: { calls: 1, calls_24h: 7 }, b: { calls: 0 } }, buckets: [{ index: 0, address: "x", calls_24h: 3 }, { index: 1, address: "y" }] });
  assert.equal(e.serving.a?.calls_24h, 7);
  assert.equal(e.serving.a?.calls, 1);
  assert.equal(e.serving.b?.calls_24h, 0);
  assert.deepEqual(e.buckets.map((b) => b.calls_24h), [3, 0]);
  assert.match(CALLS_24H_HINT, /last 24 hours/);
  assert.match(CALLS_NOW_HINT, /in progress/);
});

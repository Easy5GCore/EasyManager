// Run: npm --prefix web test. The side panel's behaviour (components/layout/
// SidePanel.tsx, used by every left-hand config-file list): auto width,
// drag and keyboard resizing, collapsing, the narrow overlay and what is
// remembered per page. The component is a thin shell over these functions.
import { test } from "node:test";
import assert from "node:assert/strict";
import {
  clampWidth,
  dragWidth,
  expanded,
  fitWidth,
  initialState,
  keyResize,
  limitsFor,
  loadSaved,
  panelReducer,
  saveState,
  shownWidth,
  splitName,
  toSaved,
  type KV,
  type PanelAction,
  type PanelState,
} from "./sidepanel.ts";

const NAV = { min: 176, max: 480, maxFraction: 0.5 };
const limits = limitsFor(1040, NAV); // a 1280 px window: 1040 px beside the app sidebar

class Mem implements KV {
  m = new Map<string, string>();
  writes = 0;
  getItem(k: string) {
    return this.m.get(k) ?? null;
  }
  setItem(k: string, v: string) {
    this.writes++;
    this.m.set(k, v);
  }
  removeItem(k: string) {
    this.writes++;
    this.m.delete(k);
  }
}

const run = (s: PanelState, ...as: PanelAction[]) => as.reduce(panelReducer, s);

// ---- auto width ----

test("auto width: fits the longest name, measured against its box", () => {
  // Panel 240 px; names flex-1 in rows with an icon and padding: each box is 160 px now.
  const fit = fitWidth(240, [
    { natural: 92.4, visible: 160 }, // named.conf.local
    { natural: 151.2, visible: 160 }, // prometheus-node-exporter: the longest
    { natural: 60.5, visible: 148 }, // db.local, indented
  ]);
  // The longest needs 8.8 px less than it has: the panel can be 232 px (rounded up).
  assert.equal(fit, 232);
});

test("auto width: grows for a name that is cut now", () => {
  assert.equal(fitWidth(240, [{ natural: 289.7, visible: 160 }]), 370);
});

test("auto width: measuring again at the fitted width gives the same width", () => {
  const names = [118.3, 205.9, 77];
  const chrome = 80; // icon, gaps, padding: the panel minus each name box
  let panel = 240;
  for (let i = 0; i < 3; i++) {
    const fit = fitWidth(
      panel,
      names.map((n) => ({ natural: n, visible: panel - chrome })),
    )!;
    panel = fit;
  }
  assert.equal(panel, Math.ceil(205.9 + chrome));
  // Exactly fitting names don't creep wider on every measure.
  assert.equal(fitWidth(286, [{ natural: 206, visible: 206 }]), 286);
});

test("auto width: no names means no fitted width; the default applies", () => {
  assert.equal(fitWidth(240, []), undefined);
  const s = initialState({});
  assert.equal(shownWidth(s, 320, limits), 320);
});

test("auto width: kept between the minimum and the maximum", () => {
  const short = panelReducer(initialState({}), { type: "measured", fit: 120 });
  assert.equal(shownWidth(short, 240, limits), 176);
  const long = panelReducer(initialState({}), { type: "measured", fit: 900 });
  assert.equal(shownWidth(long, 240, limits), 480);
  // A small container lowers the maximum to half of it.
  assert.equal(shownWidth(long, 240, limitsFor(700, NAV)), 350);
  // And never below the minimum.
  assert.deepEqual(limitsFor(200, NAV), { min: 176, max: 176 });
});

test("auto width applies until the user resizes; reset fits again", () => {
  let s = run(initialState({}), { type: "measured", fit: 260 });
  assert.equal(shownWidth(s, 240, limits), 260);
  s = run(s, { type: "resize", width: 330 }, { type: "measured", fit: 280 });
  assert.equal(shownWidth(s, 240, limits), 330, "the user's width wins over a new fit");
  s = run(s, { type: "reset" });
  assert.equal(shownWidth(s, 240, limits), 280, "double-click: fit the names again");
});

// ---- resize ----

test("drag: a left panel widens to the right, a right panel to the left", () => {
  assert.equal(dragWidth("left", { x: 300, width: 240 }, 390, limits), 330);
  assert.equal(dragWidth("left", { x: 300, width: 240 }, 250, limits), 190);
  assert.equal(dragWidth("right", { x: 900, width: 400 }, 850, { min: 280, max: 728 }), 450);
  assert.equal(dragWidth("right", { x: 900, width: 400 }, 990, { min: 280, max: 728 }), 310);
});

test("drag: clamped to the limits", () => {
  assert.equal(dragWidth("left", { x: 300, width: 240 }, 0, limits), 176);
  assert.equal(dragWidth("left", { x: 300, width: 240 }, 2000, limits), 480);
  assert.equal(clampWidth(250.6, limits), 251);
  assert.equal(clampWidth(300, { min: 280, max: 100 }), 280, "a max below the min gives the min");
});

// ---- keyboard resize ----

test("keyboard: arrows move the edge 16 px, 64 with Shift, in their direction", () => {
  assert.deepEqual(keyResize("left", "ArrowRight", false, 240, limits), { width: 256 });
  assert.deepEqual(keyResize("left", "ArrowLeft", false, 240, limits), { width: 224 });
  assert.deepEqual(keyResize("left", "ArrowRight", true, 240, limits), { width: 304 });
  assert.deepEqual(keyResize("right", "ArrowLeft", false, 400, { min: 280, max: 728 }), { width: 416 });
  assert.deepEqual(keyResize("right", "ArrowRight", true, 400, { min: 280, max: 728 }), { width: 336 });
});

test("keyboard: Home and End go to the narrowest and widest; clamped", () => {
  assert.deepEqual(keyResize("left", "Home", false, 300, limits), { width: 176 });
  assert.deepEqual(keyResize("left", "End", false, 300, limits), { width: 480 });
  assert.deepEqual(keyResize("left", "ArrowRight", true, 470, limits), { width: 480 });
  assert.deepEqual(keyResize("left", "ArrowLeft", true, 200, limits), { width: 176 });
});

test("keyboard: Enter collapses; other keys do nothing", () => {
  assert.deepEqual(keyResize("left", "Enter", false, 300, limits), { collapse: true });
  assert.equal(keyResize("left", "a", false, 300, limits), undefined);
  assert.equal(keyResize("left", "ArrowUp", false, 300, limits), undefined);
  assert.equal(keyResize("left", "Tab", false, 300, limits), undefined);
});

// ---- collapse and the narrow layout ----

test("collapse: to the rail and back, keeping the width", () => {
  let s = run(initialState({}), { type: "resize", width: 300 });
  assert.equal(expanded(s), true);
  s = run(s, { type: "collapse" });
  assert.equal(expanded(s), false);
  assert.equal(s.collapsed, true);
  s = run(s, { type: "expand" });
  assert.equal(expanded(s), true);
  assert.equal(shownWidth(s, 240, limits), 300);
  assert.equal(expanded(run(s, { type: "toggle" })), false);
  assert.equal(expanded(run(s, { type: "toggle" }, { type: "toggle" })), true);
});

test("narrow: starts as the rail, opens over the content, and doesn't touch the remembered choice", () => {
  let s = run(initialState({ collapsed: false }), { type: "narrow", narrow: true });
  assert.equal(expanded(s), false, "an 800 px window starts with the rail");
  s = run(s, { type: "expand" });
  assert.equal(expanded(s), true);
  assert.equal(s.open, true);
  assert.equal(s.collapsed, false, "opening the overlay isn't remembered");
  s = run(s, { type: "collapse" });
  assert.equal(s.open, false);
  assert.equal(s.collapsed, false, "closing the overlay isn't remembered either");
  // Back to a wide window: the remembered (expanded) layout.
  s = run(s, { type: "expand" }, { type: "narrow", narrow: false });
  assert.equal(s.open, false);
  assert.equal(expanded(s), true);
  // A panel the user collapsed stays collapsed when the window widens again.
  s = run(initialState({ collapsed: true }), { type: "narrow", narrow: true }, { type: "expand" }, { type: "narrow", narrow: false });
  assert.equal(expanded(s), false);
});

test("unchanged actions return the same state (no re-render)", () => {
  const s = run(initialState({ width: 300 }), { type: "measured", fit: 250 });
  assert.equal(panelReducer(s, { type: "measured", fit: 250 }), s);
  assert.equal(panelReducer(s, { type: "resize", width: 300 }), s);
  assert.equal(panelReducer(s, { type: "expand" }), s);
  assert.equal(panelReducer(s, { type: "narrow", narrow: false }), s);
});

// ---- persistence ----

test("persistence: the width and collapsed state round-trip per page", () => {
  const kv = new Mem();
  let s = initialState(loadSaved(kv, "easymanager.sidenav.config.dns"));
  let prev = toSaved(s);
  s = run(s, { type: "resize", width: 312 }, { type: "collapse" });
  saveState(kv, "easymanager.sidenav.config.dns", prev, toSaved(s));
  assert.equal(kv.getItem("easymanager.sidenav.config.dns.width"), "312");
  assert.equal(kv.getItem("easymanager.sidenav.config.dns.collapsed"), "1");
  // Another page keeps its own.
  assert.deepEqual(loadSaved(kv, "easymanager.sidenav.config.chrony"), {});
  // Reloaded:
  const again = initialState(loadSaved(kv, "easymanager.sidenav.config.dns"));
  assert.equal(again.user, 312);
  assert.equal(again.collapsed, true);
  assert.equal(expanded(again), false);
  // Reset (double-click) forgets the width: auto width again.
  prev = toSaved(again);
  const reset = run(again, { type: "reset" }, { type: "expand" });
  saveState(kv, "easymanager.sidenav.config.dns", prev, toSaved(reset));
  assert.equal(kv.getItem("easymanager.sidenav.config.dns.width"), null);
  assert.equal(kv.getItem("easymanager.sidenav.config.dns.collapsed"), "0");
});

test("persistence: only changes are written; the overlay and the fitted width never are", () => {
  const kv = new Mem();
  const s0 = initialState({});
  const s1 = run(s0, { type: "measured", fit: 260 }, { type: "narrow", narrow: true }, { type: "expand" });
  saveState(kv, "k", toSaved(s0), toSaved(s1));
  assert.equal(kv.writes, 0);
});

test("persistence: bad stored values are ignored; no key or no storage stores nothing", () => {
  const kv = new Mem();
  for (const [w, c] of [
    ["abc", "yes"],
    ["-20", "2"],
    ["", ""],
    ["NaN", "true"],
  ]) {
    kv.m.set("k.width", w);
    kv.m.set("k.collapsed", c);
    assert.deepEqual(loadSaved(kv, "k"), {}, `${w}/${c}`);
  }
  kv.m.set("k.width", "300.4");
  kv.m.set("k.collapsed", "0");
  assert.deepEqual(loadSaved(kv, "k"), { width: 300, collapsed: false });
  // Dialogs pass no key: nothing read or written.
  const none = new Mem();
  assert.deepEqual(loadSaved(none, undefined), {});
  saveState(none, undefined, {}, { width: 300, collapsed: true });
  assert.equal(none.writes, 0);
  assert.deepEqual(loadSaved(undefined, "k"), {});
});

test("persistence: storage errors (private mode, quota) are swallowed", () => {
  const broken: KV = {
    getItem() {
      throw new Error("denied");
    },
    setItem() {
      throw new Error("quota");
    },
    removeItem() {
      throw new Error("denied");
    },
  };
  assert.deepEqual(loadSaved(broken, "k"), {});
  assert.doesNotThrow(() => saveState(broken, "k", {}, { width: 300, collapsed: true }));
  assert.doesNotThrow(() => saveState(broken, "k", { width: 300 }, { width: undefined }));
});

test("persistence: the flow panel's existing keys still read", () => {
  // components/flow stored easymanager.flow.panel.width and .collapsed ("1"/"0") before the shared panel.
  const kv = new Mem();
  kv.m.set("easymanager.flow.panel.width", "455");
  kv.m.set("easymanager.flow.panel.collapsed", "1");
  assert.deepEqual(loadSaved(kv, "easymanager.flow.panel"), { width: 455, collapsed: true });
});

// ---- long names ----

test("long names: cut in the middle, keeping the file name or the extension", () => {
  assert.deepEqual(splitName("named.conf"), { head: "named.conf", tail: "" });
  assert.deepEqual(splitName("/etc/systemd/system/named.service"), { head: "/etc/systemd/system/", tail: "named.service" });
  const long = splitName("db.branch-office.example.net.signed");
  assert.equal(long.head + long.tail, "db.branch-office.example.net.signed");
  assert.equal(long.tail, "example.net.signed");
  const deep = splitName("/etc/x/bind_options_recursive_resolver_overrides.cfg");
  assert.equal(deep.tail, "_overrides.cfg");
  // Whatever the cut, the parts rebuild the name (the accessible name stays whole).
  for (const n of ["a", "named.conf", "zones/db.100.51.198.in-addr.arpa", "/etc/bind/named.conf.options", "README"]) {
    const p = splitName(n);
    assert.equal(p.head + p.tail, n);
  }
});

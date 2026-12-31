// Run: npm --prefix web test. The cluster diagram's model: four pairs always
// (and the Wi-Fi gateway when the stack has one), both nodes of each drawn, the floating addresses on their holder, This
// Host, each node's own health, the pair's state when not simply OK, the
// pairs' own lines and their links to the core; each card's Make Active
// button, the question it asks first and the words that follow it.
// SHARED FILE: byte-identical in EasyOpen5GS, EasyIMS, EasyDNS and EasyManager (see cluster.ts).
import { test } from "node:test";
import assert from "node:assert/strict";
import {
  ageWords,
  agwModesWords,
  ALWAYS_DRAWN,
  BGP_NONE_NOTE,
  CHIP_NAMES,
  CLUSTER_KINDS,
  CLUSTER_PRODUCTS,
  CLUSTER_TITLES,
  clusterView,
  makeActiveConfirm,
  makeActiveProgress,
  makeActiveState,
  clusterSwitchCall,
  clusterSwitchCaps,
  CLUSTER_SWITCHOVER,
  switchNo,
  nodeHealth,
  pairLines,
  pairsOf,
  peerBlock,
  roleView,
  SWITCH_EFFECT,
  SWITCH_NAMES,
  SWITCH_NO,
  upWords,
  type ClusterBGPSession,
  type ClusterHAStatusLike,
  type ClusterModel,
  type ClusterPair,
  type ClusterSwitch,
  type ClusterSwitchPhase,
} from "./cluster.ts";

const AT = "2026-01-01T10:00:00Z";
const NOW = Date.parse(AT) + 3000;

function fixture(): ClusterModel {
  return {
    schema: "easycore.cluster/v1",
    at: AT,
    reporter: "b",
    pairs: [
      {
        kind: "core",
        product: "EasyOpen5GS",
        name: "CORE-00101",
        state: "ok",
        paired: true,
        active: "b",
        degraded: false,
        floating: [1, 2, 3, 4, 5, 6, 7, 8].map((i) => ({ address: `192.0.2.${10 + i}`, purpose: "core-nf", holder: "b" })),
        nodes: [
          { id: "a", hostname: "CORE-00101", management: "198.51.100.10", transit: "203.0.113.10", loopback: "192.0.2.100", link: "192.0.2.200", role: "standby", answering: true, version: "v1" },
          { id: "b", hostname: "CORE-00101-B", management: "198.51.100.11", transit: "203.0.113.11", loopback: "192.0.2.101", link: "192.0.2.201", role: "active", answering: true, version: "v1" },
        ],
        health: { link_up: true, heartbeat_up: true, replication_ok: true, replication_lag_seconds: 0, last_pulse: AT },
        source: "local",
        at: AT,
        switch: { available: true, reason: "" },
      },
      {
        kind: "ims",
        product: "EasyIMS",
        name: "IMS-00101",
        state: "ok",
        paired: true,
        active: "a",
        degraded: false,
        floating: [{ address: "192.0.2.40", purpose: "ims", holder: "a" }],
        nodes: [
          { id: "a", hostname: "IMS-00101", role: "active" },
          { id: "b", hostname: "IMS-00101-B", role: "standby" },
        ],
        health: { link_up: true, heartbeat_up: true, replication_ok: true, last_pulse: AT },
        source: "link",
        at: AT,
        switch: { available: true, reason: "" },
      },
      {
        kind: "epdg",
        product: "EasyCore-ePDG",
        state: "unknown",
        paired: false,
        degraded: false,
        reason: "the ePDG nodes' management addresses are not set",
        floating: [],
        nodes: [],
        source: "none",
      },
      {
        kind: "dns",
        product: "EasyDNS",
        name: "DNS-00101",
        state: "ok",
        paired: true,
        active: "a",
        degraded: false,
        floating: [
          { address: "192.0.2.60", purpose: "dns-auth", holder: "a" },
          { address: "192.0.2.61", purpose: "dns-recursive", holder: "a" },
        ],
        nodes: [
          { id: "a", hostname: "DNS-00101", ns_name: "ns1.dns.example.net.", role: "active", answering: true },
          { id: "b", hostname: "DNS-00101-B", ns_name: "ns2.dns.example.net.", role: "standby", answering: true },
        ],
        health: { heartbeat_up: true, last_pulse: AT },
        source: "owner",
        at: AT,
        switch: { available: true, reason: "" },
      },
    ],
  };
}

test("every pair is drawn, in order, each with both nodes", () => {
  const v = clusterView(fixture(), NOW, { kind: "dns", node: "b" });
  // The four always (the model carries no Wi-Fi gateway here: none is drawn).
  assert.deepEqual(
    v.pairs.map((p) => p.kind),
    ALWAYS_DRAWN,
  );
  for (const p of v.pairs) assert.deepEqual(
    p.nodes.map((n) => n.title),
    ["Node A", "Node B"],
  );
  // A pair the model does not carry, or no model at all: both boxes, greyed, Unknown.
  const none = clusterView(null, NOW);
  assert.equal(none.pairs.length, 4);
  for (const p of none.pairs) {
    assert.equal(p.stateWord, "Unknown");
    for (const n of p.nodes) {
      assert.equal(n.greyed, true);
      assert.equal(n.roleWord, "Unknown");
      assert.equal(n.empty, false);
    }
  }
  const partial = pairsOf({ schema: "easycore.cluster/v1", at: AT, reporter: "", pairs: [fixture().pairs![3], fixture().pairs![0]] });
  assert.deepEqual(
    partial.map((p) => [p.kind, p.state]),
    [
      ["core", "ok"],
      ["ims", "unknown"],
      ["epdg", "unknown"],
      ["dns", "ok"],
    ],
  );
});

test("the floating addresses sit on their holder; the other node says who holds them", () => {
  const v = clusterView(fixture(), NOW);
  const [a, b] = v.pairs[0].nodes;
  assert.equal(b.holds, true);
  assert.equal(b.floatCount, 8);
  assert.equal(b.pills.length, 6);
  assert.equal(b.pillsMore, 2);
  assert.equal(v.pairs[0].twoCol, true);
  assert.equal(a.holds, false);
  assert.equal(a.pillNote, "None: Node B Holds Them");
  // Mixed purposes: one per row, with the purpose written.
  const dns = v.pairs[3];
  assert.equal(dns.twoCol, false);
  assert.deepEqual(
    dns.nodes[0].pills.map((p) => p.purpose),
    ["Authoritative", "Recursive"],
  );
  assert.ok(dns.nodes[0].rows.some((r) => r.k === "NS Name" && r.v === "ns1.dns.example.net."));
});

test("This Host is the node the page is served from, and only that one", () => {
  const v = clusterView(fixture(), NOW, { kind: "ims", node: "b" });
  const here = v.pairs.flatMap((p) => p.nodes.filter((n) => n.here).map((n) => `${p.kind}:${n.id}`));
  assert.deepEqual(here, ["ims:b"]);
  assert.deepEqual(
    clusterView(fixture(), NOW).pairs.flatMap((p) => p.nodes.filter((n) => n.here)),
    [],
  );
});

test("roles: active green, standby blue, a node that does not answer is down", () => {
  assert.deepEqual(roleView("active"), { word: "Active", tone: "ok" });
  assert.deepEqual(roleView("standby"), { word: "Standby", tone: "standby" });
  assert.deepEqual(roleView("single"), { word: "Single", tone: "ok" });
  assert.deepEqual(roleView("active", false), { word: "Down", tone: "err" });
  assert.deepEqual(roleView(""), { word: "Unknown", tone: "neutral" });
  const m = fixture();
  m.pairs![3].nodes![1].answering = false;
  const n = clusterView(m, NOW).pairs[3].nodes[1];
  assert.equal(n.roleWord, "Down");
  assert.equal(n.attach, "down");
});

test("each node's own health: OK when it answers or its pair reports its role, Failing when it does not answer or reports a fault, Not Known otherwise; the pair's state only when it is not simply OK", () => {
  // The fixture's ePDG is not known: its nodes' health neither, its state said.
  const v = clusterView(fixture(), NOW);
  assert.deepEqual(
    v.pairs.flatMap((p) => p.nodes.map((n) => n.health.word)),
    ["OK", "OK", "OK", "OK", "Not Known", "Not Known", "OK", "OK"],
  );
  assert.deepEqual(
    v.pairs.map((p) => p.stateLine),
    [null, null, { text: "State: Unknown", tone: "neutral" }, null],
  );
  assert.deepEqual(nodeHealth({ id: "a", role: "standby", answering: true }, true), { word: "OK", tone: "ok", why: "Answering" });
  assert.deepEqual(nodeHealth({ id: "a", role: "active" }, true), { word: "OK", tone: "ok", why: "Its Pair Reports Its Role" });
  assert.deepEqual(nodeHealth({ id: "a", role: "unknown", answering: false, detail: "connection refused" }, true), { word: "Failing", tone: "err", why: "Not Answering: Connection refused" });
  assert.deepEqual(nodeHealth({ id: "a", role: "fault", answering: true }, true), { word: "Failing", tone: "err", why: "In Fault" });
  assert.deepEqual(nodeHealth({ id: "a", role: "active", answering: true, detail: "two units failed" }, true), { word: "Failing", tone: "err", why: "Two units failed" });
  assert.deepEqual(nodeHealth({ id: "a", role: "unknown" }, true), { word: "Not Known", tone: "neutral", why: "Not Known" });
  assert.deepEqual(nodeHealth({ id: "a", role: "active", answering: true }, false).word, "Not Known");
  assert.deepEqual(nodeHealth(undefined, true).word, "Not Known");
  // A degraded pair, a pair whose nodes are not known and a single node: the state line in their tones; a single node's empty slot has no chip.
  const m = fixture();
  m.pairs![1] = { ...m.pairs![1], state: "degraded", reason: "the standby does not follow" };
  m.pairs![2] = { ...m.pairs![2], state: "unknown", nodes: [] };
  m.pairs![0] = { ...m.pairs![0], paired: false, active: "a", nodes: [{ id: "a", hostname: "CORE-00101", role: "single", answering: true }], health: null };
  const w = clusterView(m, NOW);
  assert.deepEqual(
    w.pairs.map((p) => p.stateLine),
    [{ text: "State: Single Node", tone: "neutral" }, { text: "State: Degraded", tone: "warn" }, { text: "State: Unknown", tone: "neutral" }, null],
  );
  assert.deepEqual(
    w.pairs.map((p) => p.nodes.map((n) => n.health.word)),
    [
      ["OK", ""],
      ["OK", "OK"],
      ["Not Known", "Not Known"],
      ["OK", "OK"],
    ],
  );
});

test("the pair lines: ha0 link, heartbeat and replication from the active node", () => {
  const core = clusterView(fixture(), NOW).pairs[0].lines;
  assert.deepEqual(
    core.map((l) => [l.key, l.detail, l.tone, l.arrow]),
    [
      ["link", "Up", "ok", ""],
      ["heartbeat", "Up", "ok", ""],
      ["replication", "A <- B, In Step", "ok", "up"],
    ],
  );
  assert.equal(core[1].pulseKey, AT);
  // Each end says what is at that end: the node's ha0 address, when the pair last heard it, whether it sends or receives the copy.
  assert.deepEqual(
    core.map((l) => [l.ends, l.endsMono]),
    [
      [["192.0.2.200", "192.0.2.201"], true],
      [["Heard: \u2014", "Heard: \u2014"], false],
      [["Receives", "Sends"], false],
    ],
  );
  const heard: ClusterPair = { ...fixture().pairs![1], nodes: [{ id: "a", role: "active", last_heard: AT }, { id: "b", role: "standby", last_heard: new Date(Date.parse(AT) - 60000).toISOString() }] };
  assert.deepEqual(pairLines(heard, "ims", true, NOW)[1].ends, ["Heard: 3 s Ago", "Heard: 63 s Ago"]);
  assert.deepEqual(
    pairLines(heard, "ims", false, NOW).map((l) => l.ends),
    [
      ["\u2014", "\u2014"],
      ["\u2014", "\u2014"],
      ["\u2014", "\u2014"],
    ],
  );
  // EasyDNS reports no link and no replication: the link is not reported, there is no replication line.
  const dns = clusterView(fixture(), NOW).pairs[3].lines;
  assert.deepEqual(
    dns.map((l) => [l.key, l.detail, l.tone]),
    [
      ["link", "Not Reported", "neutral"],
      ["heartbeat", "Up", "ok"],
    ],
  );
  const down: ClusterPair = { ...fixture().pairs![1], health: { link_up: false, heartbeat_up: false, replication_ok: false, replication_lag_seconds: 12 } };
  assert.deepEqual(
    pairLines(down, "ims", true).map((l) => [l.detail, l.tone, l.dashed]),
    [
      ["Down", "err", true],
      ["Lost", "err", true],
      ["A -> B, 12 s Behind", "err", true],
    ],
  );
  const single: ClusterPair = { ...fixture().pairs![1], paired: false, nodes: [{ id: "a", role: "single", link: "192.0.2.9" }] };
  assert.deepEqual(
    pairLines(single, "ims", true).map((l) => [l.detail, l.ends]),
    [["Single Node", ["192.0.2.9", "\u2014"]]],
  );
});

/** session is one core node's BGP session with a node of another pair, up upS seconds at the model's time (0: not Established); the page reads it 3 s later. */
function session(from: string, pair: string, to: string, state: string, upS = 0, sent = 0): ClusterBGPSession {
  return {
    from: { pair: "core", node: from },
    to: { pair, node: to },
    address: "192.0.2.150",
    state,
    up_since: upS ? new Date(Date.parse(AT) - upS * 1000).toISOString() : null,
    prefixes_sent: sent,
    prefixes_received: 1,
  };
}

test("a single node keeps an empty Node B box", () => {
  const m = fixture();
  m.pairs![0] = { ...m.pairs![0], paired: false, active: "a", nodes: [{ id: "a", hostname: "CORE-00101", role: "single" }], health: null, floating: [{ address: "192.0.2.11", purpose: "core-nf", holder: "a" }] };
  const v = clusterView(m, NOW, { kind: "core", node: "a" });
  const [a, b] = v.pairs[0].nodes;
  assert.equal(a.roleWord, "Single");
  assert.equal(a.here, true);
  assert.equal(a.holds, true);
  assert.equal(b.empty, true);
  assert.equal(b.subtitle, "No Standby: Single Node");
  m.bgp = [session("a", "ims", "a", "Established", 60, 3), session("a", "ims", "b", "Established", 60)];
  const bgp = clusterView(m, NOW).links.find((l) => l.key === "bgp:ims")!;
  assert.deepEqual(
    bgp.sessions.map((c) => [c.title, c.from, c.to, c.live]),
    [
      ["Core A \u2192 IMS A", "a", "a", true],
      ["Core A \u2192 IMS B", "a", "b", false],
    ],
  );
  assert.equal(bgp.live, true);
});

test("the links to the core: a line per BGP session with every pair that takes the UE pools, the ePDG not known, EasyDNS fed", () => {
  const m = fixture();
  m.bgp = [
    session("a", "ims", "a", "Established", 2 * 86400 + 21 * 3600),
    session("a", "ims", "b", "Active"),
    session("b", "ims", "a", "Established", 3600 * 5 + 180, 3),
    session("b", "ims", "b", "Established", 40, 3),
  ];
  const v = clusterView(m, NOW);
  assert.deepEqual(
    v.links.map((l) => l.key),
    ["bgp:ims", "epdg", "bgp:dns", "dns"],
  );
  const by = Object.fromEntries(v.links.map((l) => [l.key, l]));
  const ims = by["bgp:ims"];
  assert.equal(ims.lines[0], "eBGP, Loopback To Loopback: 3 of 4 Established");
  assert.deepEqual(
    ims.sessions.map((c) => [c.key, c.title, c.detail, c.figures, c.tone, c.live]),
    [
      ["aa", "Core A \u2192 IMS A", "Established: Up 2 d 21 h", "Sent: 0, Received: 1", "ok", false],
      ["ab", "Core A \u2192 IMS B", "Down: Active", "Sent: 0, Received: 1", "err", false],
      ["ba", "Core B \u2192 IMS A", "Established: Up 5 h 3 Min", "Sent: 3, Received: 1", "ok", true],
      ["bb", "Core B \u2192 IMS B", "Established: Up 43 s", "Sent: 3, Received: 1", "ok", false],
    ],
  );
  // Each end: the core node's names the session, with the state its FRR reads and what it announces; the other's names its node and address, with what that node announces.
  assert.deepEqual(ims.sessions[1].ends, [
    { title: "Core A \u2192 IMS B", state: "Down: Active", figure: "Announces: 0" },
    { title: "IMS B: 192.0.2.150", state: "Down", figure: "Announces: 1" },
  ]);
  assert.deepEqual(
    ims.sessions[2].ends.map((e) => e.state),
    ["Established: Up 5 h 3 Min", "Established"],
  );
  // The live session: the active core node (b) with EasyIMS's active node (a).
  assert.equal(ims.up, true);
  assert.equal(ims.live, true);
  assert.match(ims.sessions[2].tip, /Prefixes Sent: 3, Received: 1, Neighbor: 192\.0\.2\.150/);
  // EasyDNS takes the pools too: its four lines are drawn, not configured until sessions exist.
  assert.match(by["bgp:dns"].lines[0], /^Not Configured/);
  assert.deepEqual(
    by["bgp:dns"].sessions.map((c) => [c.title, c.detail, c.tone, c.dashed]),
    [
      ["Core A \u2192 DNS A", "Not Configured", "neutral", true],
      ["Core A \u2192 DNS B", "Not Configured", "neutral", true],
      ["Core B \u2192 DNS A", "Not Configured", "neutral", true],
      ["Core B \u2192 DNS B", "Not Configured", "neutral", true],
    ],
  );
  assert.deepEqual(by["bgp:dns"].sessions[0].ends, [
    { title: "Core A \u2192 DNS A", state: "Not Configured", figure: "" },
    { title: "DNS A", state: "Not Configured", figure: "" },
  ]);
  // Under each header: its BGP with the core, its other link, or (the ePDG, by design) why it has none.
  assert.deepEqual(
    v.pairs.map((p) => p.notes.map((n) => [n.text, n.tone])),
    [
      [],
      [["BGP: 3 of 4 Established", "ok"]],
      [
        ["BGP: None Needed, User Plane in GTP to the UPF", "neutral"],
        ["S2b and SWx To the Core: Not Known", "neutral"],
      ],
      [
        ["BGP: Not Configured", "neutral"],
        ["Owned and Fed by the Core: Up", "ok"],
      ],
    ],
  );
  assert.equal(by.epdg.tone, "neutral");
  assert.equal(by.epdg.dashed, true);
  assert.equal(by.dns.up, true);
  assert.equal(by.dns.pulseKey, AT);
  assert.match(v.summary, /Core A \u2192 IMS B Down: Active/);

  // A session the reading core node does not have is not configured; one of a node not read, not known.
  m.bgp = [session("b", "ims", "a", "Established", 10), session("b", "dns", "b", "Idle")];
  const p = Object.fromEntries(clusterView(m, NOW).links.map((l) => [l.key, l]));
  assert.deepEqual(
    p["bgp:ims"].sessions.map((c) => c.detail),
    ["Not Known", "Not Known", "Established: Up 13 s", "Not Configured"],
  );
  assert.equal(p["bgp:ims"].live, true);
  // Sessions configured, none Established: red.
  assert.equal(p["bgp:dns"].tone, "err");
  assert.equal(p["bgp:dns"].lines[0], "eBGP, Loopback To Loopback: 0 of 4 Established");
  // An older core that leaves BGP out; a pair not known.
  delete m.bgp;
  assert.match(clusterView(m, NOW).links[0].lines[0], /^Not Known/);
  assert.deepEqual(
    clusterView(m, NOW).links[0].sessions.map((c) => c.detail),
    ["Not Known", "Not Known", "Not Known", "Not Known"],
  );
  m.bgp = [];
  m.pairs![1] = { kind: "ims", product: "EasyIMS", state: "unknown", paired: false, degraded: false, floating: [], nodes: [], source: "none" };
  assert.match(clusterView(m, NOW).links[0].lines[0], /^Not Known/);

  const d = fixture();
  d.bgp = [session("b", "ims", "a", "Idle"), session("b", "ims", "b", "Connect")];
  d.pairs![3] = { kind: "dns", product: "EasyDNS", state: "absent", paired: false, degraded: false, floating: [], nodes: [], source: "none" };
  const w = Object.fromEntries(clusterView(d, NOW).links.map((l) => [l.key, l]));
  assert.equal(w.dns.title, "EasyDNS: Not Set Up");
  assert.equal(w["bgp:dns"].lines[0], "Not Set Up: No EasyDNS Linked");
  assert.equal(w["bgp:dns"].sessions.length, 0);
  assert.deepEqual(
    clusterView(d, NOW).pairs[3].notes.map((n) => n.text),
    ["BGP: Not Set Up", "The Core Serves Its Own Names"],
  );
  assert.equal(w["bgp:ims"].tone, "err");
  assert.equal(w["bgp:ims"].up, false);
  assert.equal(w["bgp:ims"].live, false);
});

test("upWords: a session's uptime", () => {
  assert.equal(upWords(40), "40 s");
  assert.equal(upWords(12 * 60 + 5), "12 Min");
  assert.equal(upWords(5 * 3600 + 3 * 60), "5 h 3 Min");
  assert.equal(upWords(2 * 86400 + 21 * 3600 + 59), "2 d 21 h");
});

test("the words around the picture", () => {
  const v = clusterView(fixture(), NOW);
  assert.equal(v.footer, "Cluster View: From Core Node B, 3 s Ago");
  assert.equal(v.transit, "L3 Transit: OSPF");
  assert.equal(v.pairs[1].source, "Read: The Link Heartbeat, 3 s Ago");
  assert.equal(v.pairs[2].reason, "The ePDG nodes' management addresses are not set");
  assert.equal(v.pairs[2].source, "Read: Nothing to Read");
  assert.equal(ageWords(AT, Date.parse(AT) + 500), "Now");
  assert.equal(ageWords(AT, Date.parse(AT) + 300_000), "5 Min Ago");
  assert.equal(ageWords("", NOW), "");
  // No " · " separators anywhere in the words.
  const words = JSON.stringify(v);
  assert.equal(words.includes(" · "), false);
});

const OPEN: ClusterSwitch = { denied: null, block: null };

test("Make Active: Active Now on the active node, enabled on a healthy standby this host can switch, none on an empty slot", () => {
  const v = clusterView(fixture(), NOW);
  const core = v.pairs.find((p) => p.kind === "core")!;
  const [a, b] = core.nodes;
  assert.deepEqual(makeActiveState(core, b, OPEN), { show: true, enabled: false, label: "Active Now", word: "", why: "Core Node B is the active node now." });
  assert.deepEqual(makeActiveState(core, a, OPEN), { show: true, enabled: true, label: "Make Active", word: "", why: "Make Core Node A the active node: the other node steps down to standby." });
  // A single node: Active Now (Single Node), its empty slot no button.
  const m = fixture();
  m.pairs = m.pairs!.map((p) => (p.kind === "ims" ? { ...p, paired: false, nodes: [{ id: "a", hostname: "IMS-00101", role: "single" }], health: null } : p));
  const ims = clusterView(m, NOW).pairs.find((p) => p.kind === "ims")!;
  assert.deepEqual(makeActiveState(ims, ims.nodes[0], OPEN), { show: true, enabled: false, label: "Active Now", word: "Single Node", why: "IMS Node A is a single node: it is always the active one." });
  assert.equal(makeActiveState(ims, ims.nodes[1], OPEN).show, false);
});

test("Make Active is disabled, with its reason, when this host has no path to the pair, the user may not, the node cannot take over, or the product's own rule says not now", () => {
  const word = (m: ClusterModel, kind: string, id: "a" | "b", cap: ClusterSwitch | null) => {
    const p = clusterView(m, NOW).pairs.find((x) => x.kind === kind)!;
    const r = makeActiveState(p, p.nodes.find((n) => n.id === id)!, cap);
    assert.ok(r.show && !r.enabled && r.label === "Make Active" && r.why.length > r.word.length, `${kind} ${id}: ${JSON.stringify(r)}`);
    return r.word;
  };
  const no = (w: string) => ({ word: w, why: `${w}: the reason.` });
  const f = fixture();
  const with_ = (kind: string, change: (p: ClusterPair) => ClusterPair) => {
    const m = fixture();
    m.pairs = m.pairs!.map((p) => (p.kind === kind ? change(p) : p));
    return m;
  };
  // No wiring; no permission; the product's own rule.
  assert.equal(word(f, "core", "a", null), "Not Switchable Here");
  assert.equal(word(f, "core", "a", { ...OPEN, denied: no("Needs the Admin Role") }), "Needs the Admin Role");
  assert.equal(word(f, "core", "a", { ...OPEN, block: no("Standby Not Eligible") }), "Standby Not Eligible");
  // This host's switch path, as the model says: none (an older backend) is Not Known; not available, its reason.
  assert.equal(word(with_("core", (p) => ({ ...p, switch: undefined })), "core", "a", OPEN), "Not Known");
  assert.equal(word(with_("ims", (p) => ({ ...p, switch: { available: false, reason: "the link to EasyIMS is down." } })), "ims", "b", OPEN), "The link to EasyIMS is down");
  assert.equal(word(with_("ims", (p) => ({ ...p, switch: { available: false, reason: "" } })), "ims", "b", OPEN), "Not Available");
  const down = clusterView(with_("ims", (p) => ({ ...p, switch: { available: false, reason: "the link to EasyIMS is down" } })), NOW).pairs[1];
  assert.deepEqual(down.switchNo, { word: "The link to EasyIMS is down", why: "This host cannot switch this pair over now: The link to EasyIMS is down." });
  assert.equal(makeActiveState(down, down.nodes[1], OPEN).why, "This host cannot switch this pair over now: The link to EasyIMS is down.");
  // The path before denied before the node's own state before the block.
  assert.equal(word(with_("core", (p) => ({ ...p, switch: { available: false, reason: "P" } })), "core", "a", { denied: no("D"), block: no("B") }), "P");
  assert.equal(word(f, "core", "a", { denied: no("D"), block: no("B") }), "D");
  const node = (id: string, n: object) => (p: ClusterPair) => ({ ...p, nodes: p.nodes!.map((x) => (x.id === id ? { ...x, ...n } : x)) });
  assert.equal(word(with_("core", node("a", { answering: false })), "core", "a", { ...OPEN, block: no("B") }), "Node Not Answering");
  assert.equal(word(with_("core", node("a", { role: "fault" })), "core", "a", OPEN), "Node in Fault");
  assert.equal(word(with_("core", node("a", { detail: "the AMF does not start" })), "core", "a", OPEN), "Node Failing");
  assert.equal(word(with_("core", node("a", { role: "promoting" })), "core", "a", OPEN), "Switching Now");
  assert.equal(word(with_("core", node("a", { role: "unknown" })), "core", "a", OPEN), "Node Not Known");
  assert.equal(word(f, "epdg", "a", OPEN), "Node Not Known");
  // The standby's copy behind (as the pair reports it): not caught up.
  assert.equal(word(with_("core", (p) => ({ ...p, health: { ...p.health, replication_ok: false, replication_lag_seconds: 40 } })), "core", "a", OPEN), "Not Caught Up");
  assert.equal(word(with_("core", (p) => ({ ...p, health: { ...p.health, replication_ok: false, replication_lag_seconds: 0 } })), "core", "a", OPEN), "Not Caught Up");
  // The reason's sentence says what it rests on.
  const p = clusterView(with_("core", node("a", { answering: false, detail: "no route" })), NOW).pairs[0];
  assert.equal(makeActiveState(p, p.nodes[0], OPEN).why, "This node does not answer: it cannot take over. (Not Answering: No route)");
});

test("Make Active asks first: the pair and node, what happens to its users, what the pair does", () => {
  const v = clusterView(fixture(), NOW);
  const q = (kind: string, id: "a" | "b") => {
    const p = v.pairs.find((x) => x.kind === kind)!;
    return makeActiveConfirm(p, p.nodes.find((n) => n.id === id)!);
  };
  assert.deepEqual(q("core", "a"), {
    title: "Make Core Node A Active?",
    effect: "Every UE re-attaches, and the radios reconnect to the new active node (a 5G gNB can take about 4 minutes).",
    what: "Core Node B steps down and becomes the standby; Node A takes over. The pair decides in the end: it refuses when Node A cannot take over.",
    confirm: "Make Active",
  });
  assert.equal(q("ims", "b").title, "Make IMS Node B Active?");
  assert.match(q("ims", "b").effect, /^Calls in progress may drop/);
  assert.equal(q("dns", "b").title, "Make EasyDNS Node B Active?");
  assert.match(q("dns", "b").effect, /^DNS queries move to the other node/);
  for (const k of CLUSTER_KINDS) assert.ok(SWITCH_NAMES[k] && SWITCH_EFFECT[k].endsWith("."), k);
});

test("Make Active's progress: asked, refused with the pair's reason, failed, waiting for the node to report active, done, timed out", () => {
  const v = clusterView(fixture(), NOW);
  const core = v.pairs[0];
  const said = (ph: ClusterSwitchPhase, reason = "", waited = 0) => makeActiveProgress(ph, core, core.nodes[0], reason, waited);
  assert.deepEqual(said("sending"), { text: "Asking the Pair to Switch Over", tone: "info" });
  assert.deepEqual(said("refused", "peer not caught up"), { text: "Refused: Peer not caught up", tone: "err" });
  assert.deepEqual(said("refused"), { text: "Refused", tone: "err" });
  assert.equal(said("failed").tone, "err");
  assert.deepEqual(said("waiting", "", 7), { text: "Switching: Waiting for Core Node A to Report Active (7 s)", tone: "info" });
  assert.deepEqual(said("done"), { text: "Core Node A Is Active: the Radios Reconnect Now (a 5G gNB Can Take About 4 Minutes)", tone: "ok" });
  assert.equal(makeActiveProgress("done", v.pairs[3], v.pairs[3].nodes[1]).text, "EasyDNS Node B Is Active");
  assert.deepEqual(said("timeout"), { text: "Timed Out: Core Node A Has Not Reported Active in 90 s (the Pair May Still Be Switching: Watch It in the Diagram)", tone: "err" });
});

test("the HA status rule every product shares on its own pair: only to a standby that is healthy, attached and eligible (as the active node reads it)", () => {
  const s = (role: string, peer: Partial<ClusterHAStatusLike["peer"]> = {}): ClusterHAStatusLike => ({ role, node: "b", peer: { role: "standby", node: "a", health: { ok: true }, attached: true, eligible: true, ...peer } });
  assert.equal(peerBlock(null), null);
  assert.equal(peerBlock(s("active")), null);
  assert.equal(peerBlock(s("standby")), null);
  assert.equal(peerBlock(s("active", { role: "fault" }))!.word, "Not a Standby");
  assert.equal(peerBlock(s("active", { health: { ok: false } }))!.word, "Standby Not Healthy");
  assert.equal(peerBlock(s("active", { attached: false }))!.word, "Standby Not Attached");
  assert.equal(peerBlock(s("active", { eligible: false }))!.word, "Standby Not Eligible");
});

test("every reason the Make Active button can give is explained: a short word on the card, a sentence in its tooltip", () => {
  const all = [...Object.values(SWITCH_NO), switchNo({ available: false })!];
  for (const peer of [{ role: "fault" }, { health: { ok: false } }, { attached: false }, { eligible: false }])
    all.push(peerBlock({ role: "active", peer: { role: "standby", health: { ok: true }, attached: true, eligible: true, ...peer } })!);
  for (const r of all) {
    assert.match(r.word, /^[A-Z][A-Za-z0-9]*( [A-Za-z0-9]+)*$/, r.word);
    assert.ok(r.why.endsWith(".") && r.why.length > r.word.length + 10, r.word);
    assert.ok(r.word.length <= 24, `${r.word} fits beside the button`);
  }
});

test("every pair switches from every host: the same call (POST /ha/cluster/switchover with the pair and the node), ha.write, and the own pair's standby rule", async () => {
  const st = (eligible: boolean): ClusterHAStatusLike => ({ role: "active", node: "b", peer: { role: "standby", node: "a", health: { ok: true }, attached: true, eligible } });
  for (const own of CLUSTER_KINDS) {
    const c = clusterSwitchCaps(own, st(true), true);
    assert.deepEqual(Object.keys(c), [...CLUSTER_KINDS]);
    for (const k of CLUSTER_KINDS) assert.deepEqual(c[k], { denied: null, block: null }, `${own}: ${k}`);
    const ne = clusterSwitchCaps(own, st(false), true);
    for (const k of CLUSTER_KINDS) assert.equal(ne[k].block?.word ?? "", k === own ? "Standby Not Eligible" : "", `${own}: ${k}`);
    const viewer = clusterSwitchCaps(own, null, false);
    for (const k of CLUSTER_KINDS) assert.deepEqual(viewer[k], { denied: SWITCH_NO.admin, block: null });
  }
  const sent: unknown[] = [];
  const call = clusterSwitchCall(async (path, body) => (sent.push([path, body]), { accepted: true, reason: "" }));
  assert.deepEqual(await call("ims", "b"), { accepted: true, reason: "" });
  await call("epdg", "a");
  assert.equal(CLUSTER_SWITCHOVER, "/ha/cluster/switchover");
  assert.deepEqual(sent, [
    ["/ha/cluster/switchover", { pair: "ims", node: "b" }],
    ["/ha/cluster/switchover", { pair: "epdg", node: "a" }],
  ]);
  // On the diagram: every standby enabled, from any host; the unknown ePDG pair's nodes not (nothing known to switch to).
  const v = clusterView(fixture(), NOW, { kind: "dns", node: "b" });
  const caps = clusterSwitchCaps("dns", null, true);
  const at = (kind: string, id: "a" | "b") => {
    const p = v.pairs.find((x) => x.kind === kind)!;
    const r = makeActiveState(p, p.nodes.find((n) => n.id === id)!, caps[p.kind]);
    return r.enabled ? "enabled" : r.show ? `${r.label}${r.word ? `: ${r.word}` : ""}` : "none";
  };
  assert.deepEqual(
    ALWAYS_DRAWN.map((k) => [k, at(k, "a"), at(k, "b")]),
    [
      ["core", "enabled", "Active Now"],
      ["ims", "Active Now", "enabled"],
      ["epdg", "Make Active: Node Not Known", "Make Active: Node Not Known"],
      ["dns", "Active Now", "enabled"],
    ],
  );
});

// ---- the ePDG pair in dual-active mode (additive: pair.epdg)

function withEpdg(epdg: ClusterPair["epdg"]): ClusterModel {
  const m = fixture();
  m.pairs = m.pairs!.map((p) =>
    p.kind === "epdg"
      ? {
          ...p, name: "EPDG-00101", state: "ok", paired: true, active: "a", reason: "", source: "local", at: AT, switch: { available: true, reason: "" },
          floating: [{ address: "192.0.2.30", purpose: "epdg", holder: "a" }, { address: "192.0.2.31", purpose: "aaa", holder: "a" }],
          nodes: [
            { id: "a", hostname: "EPDG-00101", management: "198.51.100.30", transit: "203.0.113.30", loopback: "192.0.2.130", link: "192.0.2.230", role: "active", answering: true, version: "v1" },
            { id: "b", hostname: "EPDG-00101-B", management: "198.51.100.31", transit: "203.0.113.31", loopback: "192.0.2.131", link: "192.0.2.231", role: "standby", answering: true, version: "v1" },
          ],
          health: { link_up: true, heartbeat_up: true, last_pulse: AT },
          epdg,
        }
      : p,
  );
  return m;
}
const DUAL = {
  mode: "dual-active",
  control_active: "a",
  serving: { a: { ready: true, sessions: 4, calls: 1, held: 2, draining: false }, b: { ready: true, sessions: 3, calls: 0, held: 2, draining: false } },
  buckets: [],
};

test("the ePDG without a mode, or in active-standby, is drawn exactly as before", () => {
  const base = clusterView(withEpdg(undefined), NOW);
  for (const epdg of [null, { mode: "active-standby", control_active: "a" }, { mode: "", control_active: "b" }]) {
    const v = clusterView(withEpdg(epdg as ClusterPair["epdg"]), NOW);
    assert.deepEqual(v.pairs, base.pairs);
    assert.equal(v.summary, base.summary);
  }
});

test("dual-active ePDG: both nodes Serving in green, the control node keeps Active, a bucket row on each card, the mode under the header", () => {
  const v = clusterView(withEpdg(DUAL), NOW);
  const epdg = v.pairs.find((p) => p.kind === "epdg")!;
  const [a, b] = epdg.nodes;
  const ctl = epdg.active === "a" ? a : b;
  const other = ctl === a ? b : a;
  assert.deepEqual([ctl.roleWord, ctl.roleTone, ctl.serving], ["Active", "ok", true]);
  assert.deepEqual([other.roleWord, other.roleTone, other.serving], ["Serving", "ok", true]);
  for (const n of [a, b]) assert.deepEqual(n.rows.find((r) => r.k === "Buckets"), { k: "Buckets", v: "2 Held, Serving", mono: false, tone: "ok" });
  assert.equal(a.rows.length, 6, "the same card height as EasyDNS's");
  assert.equal(epdg.notes[0].text, "Mode: Dual-Active, Control: Node A");
  assert.equal(epdg.notes[0].tone, "ok");
  // the other pairs are untouched
  const base = clusterView(withEpdg(undefined), NOW);
  for (const k of ["core", "ims", "dns"]) assert.deepEqual(v.pairs.find((p) => p.kind === k), base.pairs.find((p) => p.kind === k));
});

test("dual-active ePDG: a draining node is amber, a node that is not ready is red, a node that does not answer stays Down", () => {
  const epdgOf = (m: ClusterModel) => clusterView(m, NOW).pairs.find((p) => p.kind === "epdg")!;
  const standby = (m: ClusterModel) => epdgOf(m).nodes.find((n) => n.role === "standby")!;
  const sb = standby(withEpdg(DUAL)).id;
  const d = withEpdg({ ...DUAL, serving: { ...DUAL.serving, [sb]: { ready: true, held: 0, draining: true } } });
  assert.deepEqual([standby(d).roleWord, standby(d).roleTone, standby(d).serving], ["Draining", "warn", false]);
  const nr = withEpdg({ ...DUAL, serving: { ...DUAL.serving, [sb]: { ready: false, held: 0, draining: false } } });
  assert.deepEqual([standby(nr).roleWord, standby(nr).roleTone], ["Not Ready", "err"]);
  assert.equal(standby(nr).rows.find((r) => r.k === "Buckets")?.tone, "err");
  const gone = withEpdg(DUAL);
  gone.pairs = gone.pairs!.map((p) => (p.kind === "epdg" ? { ...p, nodes: p.nodes!.map((n) => (n.role === "standby" ? { ...n, answering: false } : n)) } : p));
  assert.equal(standby(gone).roleWord, "Down");
  assert.equal(standby(gone).serving, false);
});

test("dual-active ePDG: Make Active still switches the control role", () => {
  const v = clusterView(withEpdg(DUAL), NOW);
  const epdg = v.pairs.find((p) => p.kind === "epdg")!;
  const standby = epdg.nodes.find((n) => n.role === "standby")!;
  const active = epdg.nodes.find((n) => n.role === "active")!;
  assert.equal(makeActiveState(epdg, standby, OPEN).enabled, true);
  assert.equal(makeActiveState(epdg, standby, OPEN).label, "Make Active");
  assert.equal(makeActiveState(epdg, active, OPEN).label, "Active Now");
});

// ---- the Wi-Fi gateway (EasyAGW, kind agw): additive, drawn only when the stack has one

const AGW = { sessions: 12, by_access_mode: { auth_only: 10, tunnel: 2, vlan: 0 }, default_mode: "auth_only", tunnels: 3, aaa: { address: "203.0.113.11", connected: true }, s2a: { peer: "198.51.100.37", echo: "healthy" }, radsec: false };

function agwPair(extra: Partial<ClusterPair> = {}): ClusterPair {
  return {
    kind: "agw",
    product: "EasyAGW",
    name: "EASYAGW-00101",
    state: "ok",
    paired: true,
    active: "a",
    degraded: false,
    floating: [{ address: "192.0.2.50", purpose: "agw", holder: "a" }],
    nodes: [
      { id: "a", hostname: "EASYAGW-00101", management: "198.51.100.50", transit: "203.0.113.50", loopback: "192.0.2.150", link: "192.0.2.250", role: "active", answering: true, version: "v0.2.0" },
      { id: "b", hostname: "EASYAGW-00101-B", management: "198.51.100.51", transit: "203.0.113.51", loopback: "192.0.2.151", link: "192.0.2.251", role: "standby", answering: true, version: "v0.2.0" },
    ],
    health: { link_up: true, heartbeat_up: true, last_pulse: AT },
    source: "poll",
    at: AT,
    switch: { available: true, reason: "" },
    agw: AGW,
    ...extra,
  };
}

/** withAgw is the whole cluster (the ePDG working) with the Wi-Fi gateway pair p added. */
function withAgw(p: ClusterPair = agwPair(), epdg: "ok" | "absent" = "ok"): ClusterModel {
  const m = withEpdg(undefined);
  if (epdg === "absent") m.pairs = m.pairs!.map((x) => (x.kind === "epdg" ? { kind: "epdg", product: "EasyCore-ePDG", state: "absent", paired: false, degraded: false, floating: [], nodes: [], source: "none" } : x));
  m.pairs = [...m.pairs!, p];
  return m;
}
const agwOf = (m: ClusterModel) => clusterView(m, NOW).pairs.find((p) => p.kind === "agw")!;
const rowsOf = (n: { rows: { k: string; v: string; tone?: string }[] }) => n.rows.map((r) => `${r.k}: ${r.v}${r.tone ? ` (${r.tone})` : ""}`);

test("the Wi-Fi gateway: its names, drawn after the four only when the stack has one (absent or not carried: not drawn; not known: drawn greyed)", () => {
  assert.deepEqual(CLUSTER_KINDS, ["core", "ims", "epdg", "dns", "agw"]);
  assert.deepEqual([CLUSTER_TITLES.agw, CHIP_NAMES.agw, CLUSTER_PRODUCTS.agw, SWITCH_NAMES.agw], ["Wi-Fi Gateway", "AGW", "EasyAGW", "Wi-Fi Gateway"]);
  assert.equal(BGP_NONE_NOTE.agw, "BGP: None Needed, User Plane in GTP to the UPF");
  assert.deepEqual(clusterView(withAgw(), NOW).pairs.map((p) => p.kind), CLUSTER_KINDS);
  assert.deepEqual(pairsOf(withAgw()).map((p) => p.kind), CLUSTER_KINDS);
  const absent = withAgw({ kind: "agw", product: "EasyAGW", state: "absent", paired: false, degraded: false, floating: [], nodes: [], source: "none" });
  assert.deepEqual(clusterView(absent, NOW).pairs.map((p) => p.kind), ALWAYS_DRAWN);
  assert.deepEqual(clusterView(absent, NOW), clusterView(withEpdg(undefined), NOW), "an absent Wi-Fi gateway is the drawing without one");
  assert.deepEqual(pairsOf(null).map((p) => p.kind), ALWAYS_DRAWN, "no model: the four, unknown");
  const unk = agwOf(withAgw({ kind: "agw", product: "EasyAGW", state: "unknown", paired: false, degraded: false, reason: "the Wi-Fi gateway nodes' management addresses are not set", floating: [], nodes: [], source: "none" }));
  assert.deepEqual([unk.title, unk.stateWord, unk.greyed, unk.reason], ["Wi-Fi Gateway", "Unknown", true, "The Wi-Fi gateway nodes' management addresses are not set"]);
  for (const n of unk.nodes) assert.deepEqual([n.greyed, n.roleWord, n.empty], [true, "Unknown", false]);
  assert.match(clusterView(withAgw(), NOW).summary, /Wi-Fi Gateway OK: Node A Active holding the floating addresses, Node B Standby/);
});

test("the Wi-Fi gateway's cards: MGMT, Transit, Loopback, ha0 Link, then Sessions, Access Modes, STa and S2a on the active node (empty on the standby: it runs no gateway), Version; RADIUS on the floating address; active green, standby blue", () => {
  const g = agwOf(withAgw());
  const [a, b] = g.nodes;
  assert.deepEqual(rowsOf(a), [
    "MGMT: 198.51.100.50",
    "Transit: 203.0.113.50",
    "Loopback: 192.0.2.150",
    "ha0 Link: 192.0.2.250",
    "Sessions: 12",
    "Access Modes: Auth Only: 10, Tunnel: 2",
    "STa: Connected (ok)",
    "S2a: Healthy (ok)",
    "Version: v0.2.0",
  ]);
  assert.deepEqual(rowsOf(b).slice(4, 8), ["Sessions: —", "Access Modes: —", "STa: —", "S2a: —"]);
  assert.deepEqual([a.roleWord, a.roleTone, b.roleWord, b.roleTone], ["Active", "ok", "Standby", "standby"]);
  assert.deepEqual(a.pills, [{ address: "192.0.2.50", purpose: "RADIUS" }]);
  assert.deepEqual([b.pills, b.pillNote], [[], "None: Node A Holds Them"]);
  assert.deepEqual(g.lines.map((l) => [l.key, l.detail]), [["link", "Up"], ["heartbeat", "Up"]], "no replication: it copies no databases");
  // Down, red: the AAA connection and the S2a echo; any other echo word but unknown is down too.
  const bad = agwOf(withAgw(agwPair({ agw: { ...AGW, aaa: { connected: false }, s2a: { echo: "timeout" } } }))).nodes[0];
  assert.deepEqual(rowsOf(bad).slice(6, 8), ["STa: Down (err)", "S2a: Down (err)"]);
  const unk = agwOf(withAgw(agwPair({ agw: { ...AGW, aaa: {}, s2a: { echo: "unknown" }, sessions: null } }))).nodes[0];
  assert.deepEqual(rowsOf(unk).slice(4, 8), ["Sessions: Not Known (neutral)", "Access Modes: Auth Only: 10, Tunnel: 2", "STa: Not Known (neutral)", "S2a: Not Known (neutral)"]);
  // Not reported (an older producer), or the active node not answering: Not Known.
  for (const m of [withAgw(agwPair({ agw: undefined })), withAgw(agwPair({ agw: null })), withAgw(agwPair({ nodes: agwPair().nodes!.map((n) => (n.id === "a" ? { ...n, answering: false } : n)) }))])
    assert.deepEqual(rowsOf(agwOf(m).nodes[0]).slice(4, 8), ["Sessions: Not Known (neutral)", "Access Modes: Not Known (neutral)", "STa: Not Known (neutral)", "S2a: Not Known (neutral)"]);
  // The standby active now: its card carries the figures and the address.
  const sw = agwOf(withAgw(agwPair({ active: "b", floating: [{ address: "192.0.2.50", purpose: "agw", holder: "b" }], nodes: agwPair().nodes!.map((n) => ({ ...n, role: n.id === "a" ? "standby" : "active" })) })));
  assert.deepEqual([rowsOf(sw.nodes[0])[4], rowsOf(sw.nodes[1])[4], sw.nodes[1].pills.length], ["Sessions: —", "Sessions: 12", 1]);
  // A single node: its figures, an empty Node B slot, State: Single Node.
  const one = agwOf(withAgw(agwPair({ paired: false, health: null, nodes: [{ ...agwPair().nodes![0], role: "single" }] })));
  assert.deepEqual([rowsOf(one.nodes[0])[4], one.nodes[1].empty, one.stateLine?.text], ["Sessions: 12", true, "State: Single Node"]);
});

test("the Wi-Fi gateway's Access Modes: each mode in use with its sessions, else the default mode", () => {
  assert.equal(agwModesWords({ by_access_mode: { auth_only: 10, tunnel: 2, vlan: 0 } }), "Auth Only: 10, Tunnel: 2");
  assert.equal(agwModesWords({ by_access_mode: { auth_only: 1, tunnel: 2, vlan: 3 } }), "Auth Only: 1, Tunnel: 2, VLAN: 3");
  assert.equal(agwModesWords({ by_access_mode: { vlan: 3 } }), "VLAN: 3");
  assert.equal(agwModesWords({ sessions: 0, by_access_mode: { auth_only: 0 }, default_mode: "auth_only" }), "Default: Auth Only");
  assert.equal(agwModesWords({ default_mode: "tunnel" }), "Default: Tunnel");
  assert.equal(agwModesWords({ default_mode: "gre" }), "Default: Gre");
  assert.equal(agwModesWords({}), "None");
});

test("the Wi-Fi gateway's links, under its header: no BGP, S2a to the core and STa to the ePDG's AAA as its active node reports them, else from the pairs' states", () => {
  const notes = (m: ClusterModel) => agwOf(m).notes.map((n) => `${n.text} (${n.tone})`);
  assert.deepEqual(notes(withAgw()), ["BGP: None Needed, User Plane in GTP to the UPF (neutral)", "S2a To the Core: Healthy (ok)", "STa To the ePDG's AAA: Connected (ok)"]);
  const v = clusterView(withAgw(), NOW);
  assert.deepEqual(v.links.filter((l) => l.to === "agw").map((l) => [l.key, l.from, l.bgp, l.up, l.tone]), [["agw:s2a", "core", false, true, "ok"], ["agw:sta", "epdg", false, true, "ok"]]);
  assert.match(v.summary, /Wi-Fi Gateway: S2a To the Core: working; Wi-Fi Gateway: STa To the ePDG's AAA: working/);
  assert.deepEqual(notes(withAgw(agwPair({ agw: { ...AGW, aaa: { connected: false }, s2a: { echo: "down" } } }))).slice(1), ["S2a To the Core: Down (err)", "STa To the ePDG's AAA: Down (err)"]);
  // Not reported: as the ePDG's S2b, from the pairs' states.
  assert.deepEqual(notes(withAgw(agwPair({ agw: null }))).slice(1), ["S2a To the Core: Up (ok)", "STa To the ePDG's AAA: Up (ok)"]);
  // No ePDG in the stack: the AAA is another one; not known unless the gateway says.
  assert.deepEqual(notes(withAgw(agwPair({ agw: null }), "absent")).slice(1), ["S2a To the Core: Up (ok)", "STa To the AAA: Not Known (neutral)"]);
  assert.deepEqual(notes(withAgw(agwPair(), "absent")).slice(1), ["S2a To the Core: Healthy (ok)", "STa To the AAA: Connected (ok)"]);
  // The gateway down: both down, whatever it last said.
  const down = agwPair({ state: "down", reason: "no Wi-Fi gateway node answers its role", nodes: agwPair().nodes!.map((n) => ({ ...n, answering: false })) });
  assert.deepEqual(notes(withAgw(down)).slice(1), ["S2a To the Core: Down (err)", "STa To the ePDG's AAA: Down (err)"]);
  // Not known: neither link known.
  const unk = agwPair({ state: "unknown", agw: null });
  assert.deepEqual(notes(withAgw(unk)).slice(1), ["S2a To the Core: Not Known (neutral)", "STa To the ePDG's AAA: Not Known (neutral)"]);
  // Never a BGP link, even with stray sessions in the model.
  const stray = withAgw();
  stray.bgp = [{ from: { pair: "core", node: "a" }, to: { pair: "agw", node: "a" }, state: "Idle" }];
  assert.equal(clusterView(stray, NOW).links.filter((l) => l.to === "agw" && !l.bgp).length, 2);
});

test("Make Active on the Wi-Fi gateway: from every host, through the same call, enabled on its standby, Active Now on its active node, off with the reason when the host cannot switch it or the node is down", async () => {
  const g = agwOf(withAgw());
  const caps = clusterSwitchCaps("ims", null, true);
  assert.deepEqual(caps.agw, { denied: null, block: null });
  const [a, b] = g.nodes;
  assert.deepEqual([makeActiveState(g, a, caps.agw).label, makeActiveState(g, a, caps.agw).enabled], ["Active Now", false]);
  assert.deepEqual([makeActiveState(g, b, caps.agw).label, makeActiveState(g, b, caps.agw).enabled], ["Make Active", true]);
  assert.match(makeActiveState(g, b, caps.agw).why, /^Make Wi-Fi Gateway Node B the active node/);
  const no = agwOf(withAgw(agwPair({ switch: { available: false, reason: "Wi-Fi Gateway Switchover Key Not Set" } })));
  assert.deepEqual([makeActiveState(no, no.nodes[1], caps.agw).enabled, makeActiveState(no, no.nodes[1], caps.agw).word], [false, "Wi-Fi Gateway Switchover Key Not Set"]);
  const gone = agwOf(withAgw(agwPair({ nodes: agwPair().nodes!.map((n) => (n.id === "b" ? { ...n, answering: false } : n)) })));
  assert.equal(makeActiveState(gone, gone.nodes[1], caps.agw).word, "Node Not Answering");
  const sent: unknown[] = [];
  await clusterSwitchCall(async (path, body) => (sent.push([path, body]), { accepted: true }))("agw", "b");
  assert.deepEqual(sent, [["/ha/cluster/switchover", { pair: "agw", node: "b" }]]);
  const q = makeActiveConfirm(g, b);
  assert.deepEqual([q.title, q.effect], ["Make Wi-Fi Gateway Node B Active?", SWITCH_EFFECT.agw]);
  assert.match(q.what, /^Wi-Fi Gateway Node A steps down/);
  assert.equal(makeActiveProgress("done", g, b).text, "Wi-Fi Gateway Node B Is Active");
});

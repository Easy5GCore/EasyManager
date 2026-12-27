import assert from "node:assert/strict";
import { test } from "node:test";
import { EMPTY_FORMS, filterProblem, fmtSize, hostProblem, ifaceProblem, isIP, jobWords, kindLabel, request, safeName } from "./diag.ts";

const f = (o: Partial<typeof EMPTY_FORMS>) => ({ ...EMPTY_FORMS, ...o });

test("hosts and addresses", () => {
  for (const ok of ["10.0.0.1", "::1", "2001:db8::1", "example.org", "_sip._udp.ims.example.org", "a.b."]) assert.equal(hostProblem(ok), "", ok);
  for (const bad of ["", "-f", "a b", "a;b", "$(id)", "x/y", "fe80::1%eth0", "a..b"]) assert.notEqual(hostProblem(bad), "", bad);
  assert.equal(isIP("300.1.1.1"), false);
  assert.equal(isIP("10.0.0.1"), true);
});

test("interfaces and filters", () => {
  assert.equal(ifaceProblem("eth0"), "");
  assert.notEqual(ifaceProblem("-w"), "");
  assert.equal(ifaceProblem("any", true), "");
  assert.equal(filterProblem("udp port 5060 or (tcp and host 10.0.0.1)"), "");
  for (const bad of ["a;b", "$(x)", "`x`", "a'b", '"x"', "-w x", "a\\b"]) assert.notEqual(filterProblem(bad), "", bad);
});

test("ping body leaves defaults to the server", () => {
  assert.deepEqual(request("ping", f({ host: " 10.0.0.1 " })).body, { host: "10.0.0.1" });
  assert.deepEqual(request("ping", f({ host: "h", count: "3", family: "4", iface: "eth0" })).body, { host: "h", count: 3, family: 4, iface: "eth0" });
  assert.match(request("ping", f({ host: "h", count: "99" })).problem ?? "", /Count/);
  assert.match(request("ping", f({ host: "" })).problem ?? "", /host name/);
});

test("traceroute and mtr", () => {
  assert.deepEqual(request("traceroute", f({ host: "h" })).body, { host: "h" });
  assert.deepEqual(request("traceroute", f({ host: "h", mode: "mtr" })).body, { host: "h", mode: "mtr" });
  assert.deepEqual(request("traceroute", f({ host: "h", method: "tcp", hops: "10" })).body, { host: "h", method: "tcp", max_hops: 10 });
});

test("dig", () => {
  assert.deepEqual(request("dig", f({ name: "ims.example.org", digType: "NAPTR", server: "10.0.0.53", serverPort: "5353", tcp: true })).body, {
    name: "ims.example.org",
    type: "NAPTR",
    server: "10.0.0.53",
    port: 5353,
    tcp: true,
  });
  assert.match(request("dig", f({ name: "example.org", digType: "PTR" })).problem ?? "", /PTR/);
  assert.match(request("dig", f({ name: "x.org", server: "ns.example.org" })).problem ?? "", /IP address/);
});

test("port check", () => {
  assert.deepEqual(request("port", f({ host: "h", port: "5060", proto: "udp", payload: "0a0b" })).body, { host: "h", port: 5060, proto: "udp", payload_hex: "0a0b" });
  assert.match(request("port", f({ host: "h" })).problem ?? "", /port/i);
  assert.match(request("port", f({ host: "h", port: "80", payload: "00" })).problem ?? "", /UDP/);
});

test("journal and sockets", () => {
  assert.match(request("journal", f({})).problem ?? "", /unit/);
  assert.deepEqual(request("journal", f({ unit: "a.service", lines: "50", priority: "err" })).body, { unit: "a.service", lines: 50, priority: "err" });
  assert.deepEqual(request("sockets", f({ sockProto: "tcp", sockPort: "5060" })).body, { proto: "tcp", listening: true, process: true, port: 5060 });
});

test("capture converts MiB to bytes and checks the filter", () => {
  assert.deepEqual(request("capture", f({ iface: "any", filter: "port 5060", maxMB: "2", duration: "10" })).body, {
    iface: "any",
    filter: "port 5060",
    duration_sec: 10,
    max_bytes: 2 << 20,
  });
  assert.match(request("capture", f({ iface: "eth0", filter: "port 80; reboot" })).problem ?? "", /Allowed/);
  assert.match(request("capture", f({ iface: "eth0", duration: "500" })).problem ?? "", /Duration/);
});

test("bundle", () => {
  assert.deepEqual(request("bundle", f({})).body, {});
  assert.deepEqual(request("bundle", f({ noJournal: true, bundleMB: "8", note: " case 4 " })).body, { no_journal: true, max_mb: 8, note: "case 4" });
  assert.match(request("bundle", f({ bundleMB: "1" })).problem ?? "", /Size cap/);
});

test("words", () => {
  const j = { job_id: "01J", kind: "diag.ping", state: "failed", error: "the tool is not installed", progress: 0, created: "" };
  assert.match(jobWords(j), /not installed/);
  assert.equal(safeName(j, "txt"), "diag-ping-01J.txt");
  assert.equal(fmtSize(2048), "2.0 KiB");
  assert.equal(kindLabel("diag.capture"), "capture");
});

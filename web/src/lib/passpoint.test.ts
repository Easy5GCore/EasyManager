import assert from "node:assert/strict";
import { test } from "node:test";
import {
  androidMultipart, androidPpsMo, androidSteps, androidWifiConfig, ciscoSnippet, defaultContext, defaultProfile,
  hostapdSnippet, iosMccMnc, iosMobileconfig, ipAddrTypeAvailability, naiRealmHostapd, normalizeView,
  threeGppRealm, unifiFields, validateProfile, type PasspointContext, type PasspointProfile,
} from "./passpoint.ts";

function fixture(): { p: PasspointProfile; c: PasspointContext } {
  const p = defaultProfile();
  p.domains = ["wifi.example.test"];
  p.venue_name = "EasyCore Lab";
  p.roaming_ois = ["5A03BA", "00A0C90001"];
  p.extra_realms = ["roam.example.test"];
  const c = defaultContext();
  c.radius_address = "203.0.113.50";
  c.mcc = "001";
  c.mnc = "01";
  return { p, c };
}

test("realm pads the MNC and validates", () => {
  assert.equal(threeGppRealm("001", "01"), "wlan.mnc001.mcc001.3gppnetwork.org");
  assert.equal(threeGppRealm("310", "260"), "wlan.mnc260.mcc310.3gppnetwork.org");
  assert.throws(() => threeGppRealm("01", "01"));
  assert.throws(() => threeGppRealm("001", "1"));
});

test("nai_realm uses credential type 2, never 6", () => {
  const both = naiRealmHostapd("wlan.mnc001.mcc001.3gppnetwork.org", { aka: true, akaPrime: true });
  assert.equal(both, "0,wlan.mnc001.mcc001.3gppnetwork.org,23[5:2],50[5:2]");
  assert.ok(!both.includes("[5:6]"));
  assert.equal(naiRealmHostapd("a.test", { aka: false, akaPrime: true }), "0,a.test,50[5:2]");
});

test("ipaddr_type_availability byte", () => {
  assert.equal(ipAddrTypeAvailability(3, 0), "0c");
  assert.equal(ipAddrTypeAvailability(1, 1), "05");
  assert.equal(ipAddrTypeAvailability(7, 2), "1e");
});

test("hostapd lines and secret placeholder", () => {
  const { p, c } = fixture();
  const t = hostapdSnippet(p, c, null);
  for (const l of [
    "ssid=EasyWiFi", "ieee8021x=1", "wpa_key_mgmt=WPA-EAP", "auth_server_addr=203.0.113.50", "auth_server_port=1812",
    "auth_server_shared_secret=<RADIUS shared secret>", "radius_das_client=203.0.113.50 <RADIUS shared secret>",
    "interworking=1", "venue_name=eng:EasyCore Lab", "ipaddr_type_availability=0c", "anqp_3gpp_cell_net=001,01",
    "nai_realm=0,wlan.mnc001.mcc001.3gppnetwork.org,23[5:2],50[5:2]", "nai_realm=0,roam.example.test,23[5:2],50[5:2]",
    "domain_name=wifi.example.test", "roaming_consortium=5a03ba", "roaming_consortium=00a0c90001", "hs20=1",
    "hs20_oper_friendly_name=eng:EasyCore", "hs20_conn_capab=17:4500:1", "hs20_wan_metrics=01:10000:10000:0:0:0", "proxy_arp=0",
  ]) assert.ok(t.split("\n").includes(l), l);
  assert.ok(!t.includes("hessid="));
  assert.ok(!t.includes("dynamic_vlan"));
  p.hessid = "02:00:5e:00:53:01";
  p.extra_plmns = [{ mcc: "315", mnc: "010" }];
  c.default_access_mode = "vlan";
  c.access_vlan = 40;
  const v = hostapdSnippet(p, c, "CHANGE_ME");
  assert.ok(v.includes("hessid=02:00:5e:00:53:01"));
  assert.ok(v.includes("anqp_3gpp_cell_net=001,01;315,010"));
  assert.ok(v.includes("dynamic_vlan=1"));
  assert.ok(v.includes("auth_server_shared_secret=CHANGE_ME"));
  assert.ok(!v.includes("<RADIUS shared secret>"));
  c.default_access_mode = "tunnel";
  c.radsec.enabled = true;
  const t2 = hostapdSnippet(p, c, null);
  assert.match(t2, /does not build the GRE tunnel/);
  assert.match(t2, /no RadSec client/);
});

test("Cisco blocks per mode", () => {
  const { p, c } = fixture();
  const a = ciscoSnippet(p, c, null);
  for (const s of [
    "radius server EASYAGW", " address ipv4 203.0.113.50 auth-port 1812 acct-port 1813", " key <RADIUS shared secret>",
    "aaa group server radius EASYAGW-GRP", "aaa authentication dot1x EASYAGW-AUTH group EASYAGW-GRP",
    "aaa accounting identity EASYAGW-ACCT start-stop group EASYAGW-GRP", "aaa server radius dynamic-author",
    " client 203.0.113.50 server-key <RADIUS shared secret>", "wireless hotspot anqp-server EASYAGW-ANQP",
    " network-type chargeable-public internet-access allowed", " ipv4-address-type single-nat-private",
    " nai-realm wlan.mnc001.mcc001.3gppnetwork.org", " 3gpp-info 001 01", " domain wifi.example.test",
    " roaming-oi 5A03BA beacon", " operator EasyCore eng", " venue EasyCore Lab eng", "wlan EASYAGW-HS20 5 EasyWiFi",
    " security wpa akm dot1x", "wireless profile policy EASYAGW-POLICY", " aaa-override", "wireless tag policy EASYAGW-TAG",
  ]) assert.ok(a.split("\n").includes(s), s);
  assert.ok(a.startsWith("! Catalyst 9800 IOS-XE 17.9 or newer"));
  assert.ok(!/^ vlan /m.test(a));
  assert.ok(!a.includes("eogre"));
  c.default_access_mode = "vlan";
  c.access_vlan = 40;
  assert.ok(ciscoSnippet(p, c, null).includes(" vlan 40"));
  c.default_access_mode = "tunnel";
  c.tunnel.local_ip = "198.51.100.9";
  const t = ciscoSnippet(p, c, "CHANGE_ME");
  assert.ok(t.includes("! tunnel eogre gateway EASYAGW-GW"));
  assert.ok(t.includes("!  ip address 198.51.100.9"));
  assert.ok(t.includes("verify on your release"));
});

test("UniFi rows; TLS row only with RadSec", () => {
  const { p, c } = fixture();
  const rows = (s = unifiFields(p, c, null)) => s.flatMap((x) => x.rows);
  assert.equal(unifiFields(p, c, null).length, 2);
  assert.ok(!rows().some((r) => r.label === "TLS (RadSec)"));
  assert.equal(rows().find((r) => r.label === "Shared Secret")?.value, "<RADIUS shared secret>");
  assert.equal(rows().filter((r) => r.label === "NAI Realm").length, 4);
  assert.ok(rows().some((r) => r.label === "NAI Realm" && r.note?.includes("EAP-AKA'") && r.note.includes("USIM")));
  c.radsec = { enabled: true, address: "203.0.113.50", port: 2083 };
  const tls = rows().find((r) => r.label === "TLS (RadSec)");
  assert.equal(tls?.value, "On: 203.0.113.50:2083");
  c.default_access_mode = "tunnel";
  assert.ok(rows().some((r) => r.note?.includes("use Authentication Only")));
});

test("iOS profile", () => {
  const { p, c } = fixture();
  const o = { uuid1: "11111111-1111-1111-1111-111111111111", uuid2: "22222222-2222-2222-2222-222222222222", identifier: "test.example.passpoint" };
  assert.equal(iosMccMnc("001", "01", "mnc3"), "001001");
  assert.equal(iosMccMnc("001", "01", "mnc2_trailing0"), "001010");
  assert.equal(iosMccMnc("310", "260", "mnc3"), "310260");
  p.ios_eap_types = [23, 50, 18, 99];
  p.operator_name = `A&B <"x">`;
  const x = iosMobileconfig(p, c, o);
  assert.ok(x.startsWith(`<?xml version="1.0" encoding="UTF-8"?>`));
  assert.ok(x.includes(`<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">`));
  for (const t of ["dict", "array"]) {
    assert.equal(x.split(`<${t}>`).length, x.split(`</${t}>`).length, t);
  }
  assert.ok(x.includes("A&amp;B &lt;&quot;x&quot;&gt;"));
  assert.ok(!x.includes("A&B"));
  const eap = x.slice(x.indexOf("AcceptEAPTypes"));
  assert.ok(eap.includes("<integer>23</integer>") && eap.includes("<integer>18</integer>"));
  assert.ok(!eap.includes("<integer>50</integer>") && !eap.includes("<integer>99</integer>"));
  assert.ok(x.includes("<string>001001</string>"));
  assert.ok(x.includes("<string>5A03BA</string>"));
  assert.ok(x.includes("<string>com.apple.wifi.managed</string>"));
  assert.ok(x.includes("<string>wifi.example.test</string>"));
  const x2 = iosMobileconfig({ ...p, ios_mccmnc_padding: "mnc2_trailing0", roaming_ois: [] }, c, o);
  assert.ok(x2.includes("<string>001010</string>"));
  assert.ok(!x2.includes("RoamingConsortiumOIs"));
});

test("Android PPS-MO and wifi-config round trip", () => {
  const { p, c } = fixture();
  p.operator_name = "Easy & Co";
  const xml = androidPpsMo(p, c);
  assert.ok(xml.includes("<DDFName>urn:wfa:mo:hotspot2dot0-perprovidersubscription:1.0</DDFName>"));
  assert.ok(xml.includes("<NodeName>i001</NodeName>"));
  assert.ok(xml.includes("<Value>Easy &amp; Co</Value>"));
  assert.ok(xml.includes("<Value>wifi.example.test</Value>"));
  assert.ok(xml.includes("<Value>5a03ba,00a0c90001</Value>"));
  assert.ok(xml.includes("<Value>wlan.mnc001.mcc001.3gppnetwork.org</Value>"));
  assert.ok(xml.includes("<Value>00101*</Value>"));
  assert.ok(xml.includes("<Value>50</Value>"));
  assert.ok(androidPpsMo(p, c, "001010000000001").includes("<Value>001010000000001</Value>"));
  assert.ok(!androidPpsMo({ ...p, roaming_ois: [] }, c).includes("RoamingConsortiumOI"));
  const utf = androidPpsMo({ ...p, operator_name: "Caf\u00e9" }, c);
  const b = "EasyAGWBoundary";
  const file = androidWifiConfig(utf, b);
  const lines = file.split("\n");
  assert.equal(lines[0], `Content-Type: multipart/mixed; boundary=${b}`);
  assert.equal(lines[1], "Content-Transfer-Encoding: base64");
  assert.equal(lines[2], "");
  const outer = Buffer.from(lines.slice(3).join(""), "base64").toString("utf8");
  assert.equal(outer, androidMultipart(utf, b));
  const parts = outer.split("\n");
  assert.equal(parts[0], `--${b}`);
  assert.equal(parts[1], "Content-Type: application/x-passpoint-profile");
  assert.equal(parts[2], "Content-Transfer-Encoding: base64");
  assert.equal(parts[3], "");
  const end = parts.indexOf(`--${b}--`);
  assert.ok(end > 4);
  assert.ok(parts.slice(4, end).every((l) => l.length <= 76));
  assert.equal(Buffer.from(parts.slice(4, end).join(""), "base64").toString("utf8"), utf);
});

test("Android steps cover the three routes", () => {
  const { p, c } = fixture();
  const s = androidSteps(p, c);
  assert.equal(s.length, 3);
  assert.match(s[0], /wifi-config/);
  assert.match(s[1], /Device Owner/);
  assert.match(s[2], /AKA'/);
});

test("validateProfile", () => {
  const { p, c } = fixture();
  assert.deepEqual(validateProfile(p, c), []);
  c.mcc = "01";
  c.mnc = "1";
  p.domains = [" "];
  p.roaming_ois = ["XYZ", "5A03B"];
  p.extra_plmns = [{ mcc: "3x0", mnc: "010" }];
  p.hessid = "nope";
  const e = validateProfile(p, c).join("\n");
  for (const m of ["Home MCC", "Home MNC", "domain", "XYZ", "5A03B", "Extra PLMN 1: MCC", "HESSID"]) assert.ok(e.includes(m), m);
});

test("normalizeView tolerates junk and never returns null lists", () => {
  for (const x of [null, undefined, 5, "x", {}, { profile: null, context: { clients: null, ssids: null } }]) {
    const v = normalizeView(x);
    assert.ok(Array.isArray(v.profile.domains) && Array.isArray(v.profile.roaming_ois) && Array.isArray(v.profile.extra_plmns));
    assert.ok(Array.isArray(v.context.clients) && Array.isArray(v.context.ssids));
    assert.equal(v.profile.ssid, "EasyWiFi");
    assert.equal(v.context.auth_port, 1812);
  }
  const v = normalizeView({ profile: { domains: ["a.test"], android_eap_type: 23, ios_mccmnc_padding: "mnc2_trailing0" }, context: { mcc: "001", mnc: "01", default_access_mode: "vlan" }, saved_at: "t" });
  assert.deepEqual(v.profile.domains, ["a.test"]);
  assert.equal(v.profile.android_eap_type, 23);
  assert.equal(v.profile.ios_mccmnc_padding, "mnc2_trailing0");
  assert.equal(v.context.default_access_mode, "vlan");
  assert.equal(v.saved_at, "t");
});

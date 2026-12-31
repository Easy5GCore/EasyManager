// Passpoint (Hotspot 2.0) profile generators for the Wi-Fi gateway. Pure functions: no React, no DOM.

export interface PasspointProfile {
  ssid: string;
  operator_name: string;
  domains: string[];
  extra_realms: string[];
  eap_aka: boolean;
  eap_aka_prime: boolean;
  roaming_ois: string[];
  extra_plmns: { mcc: string; mnc: string }[];
  venue_group: number;
  venue_type: number;
  venue_name: string;
  venue_lang: string;
  access_network_type: number;
  internet: boolean;
  ipv4_type: number;
  ipv6_type: number;
  hessid: string;
  anqp_domain_id: number;
  wan_dl_kbps: number;
  wan_ul_kbps: number;
  ios_mccmnc_padding: "mnc3" | "mnc2_trailing0";
  ios_eap_types: number[];
  android_eap_type: 23 | 50;
}

export interface PasspointContext {
  radius_address: string;
  auth_port: number;
  acct_port: number;
  coa_port: number;
  mcc: string;
  mnc: string;
  radsec: { enabled: boolean; address: string; port: number };
  default_access_mode: "auth_only" | "tunnel" | "vlan";
  access_vlan: number;
  tunnel: { enabled: boolean; local_ip: string; gre_key: number; mtu: number; inner_vlan: number };
  clients: { name: string; source: string; access_mode: string }[];
  ssids: { ssid: string; access_mode: string; vlan_id: number }[];
}

export interface PasspointView {
  profile: PasspointProfile;
  context: PasspointContext;
  saved_at?: string;
}

export const SECRET_PLACEHOLDER = "<RADIUS shared secret>";

export function defaultProfile(): PasspointProfile {
  return {
    ssid: "EasyWiFi",
    operator_name: "EasyCore",
    domains: [],
    extra_realms: [],
    eap_aka: true,
    eap_aka_prime: true,
    roaming_ois: [],
    extra_plmns: [],
    venue_group: 2,
    venue_type: 8,
    venue_name: "",
    venue_lang: "eng",
    access_network_type: 2,
    internet: true,
    ipv4_type: 3,
    ipv6_type: 0,
    hessid: "",
    anqp_domain_id: 1,
    wan_dl_kbps: 10000,
    wan_ul_kbps: 10000,
    ios_mccmnc_padding: "mnc3",
    ios_eap_types: [23],
    android_eap_type: 50,
  };
}

export function defaultContext(): PasspointContext {
  return {
    radius_address: "",
    auth_port: 1812,
    acct_port: 1813,
    coa_port: 3799,
    mcc: "",
    mnc: "",
    radsec: { enabled: false, address: "", port: 2083 },
    default_access_mode: "auth_only",
    access_vlan: 0,
    tunnel: { enabled: false, local_ip: "", gre_key: 0, mtu: 0, inner_vlan: 0 },
    clients: [],
    ssids: [],
  };
}

type Rec = Record<string, unknown>;
const rec = (x: unknown): Rec => (x && typeof x === "object" && !Array.isArray(x) ? (x as Rec) : {});
const str = (x: unknown, d = ""): string => (typeof x === "string" ? x : typeof x === "number" ? String(x) : d);
const num = (x: unknown, d = 0): number => (typeof x === "number" && Number.isFinite(x) ? x : d);
const bool = (x: unknown, d: boolean): boolean => (typeof x === "boolean" ? x : d);
const strs = (x: unknown): string[] => (Array.isArray(x) ? x.filter((v): v is string => typeof v === "string") : []);
const nums = (x: unknown): number[] => (Array.isArray(x) ? x.filter((v): v is number => typeof v === "number") : []);

export function normalizeView(x: unknown): PasspointView {
  const r = rec(x);
  const p = rec(r.profile);
  const c = rec(r.context);
  const dp = defaultProfile();
  const dc = defaultContext();
  const profile: PasspointProfile = {
    ssid: str(p.ssid, dp.ssid),
    operator_name: str(p.operator_name, dp.operator_name),
    domains: strs(p.domains),
    extra_realms: strs(p.extra_realms),
    eap_aka: bool(p.eap_aka, dp.eap_aka),
    eap_aka_prime: bool(p.eap_aka_prime, dp.eap_aka_prime),
    roaming_ois: strs(p.roaming_ois),
    extra_plmns: (Array.isArray(p.extra_plmns) ? p.extra_plmns : []).map((e) => ({ mcc: str(rec(e).mcc), mnc: str(rec(e).mnc) })),
    venue_group: num(p.venue_group, dp.venue_group),
    venue_type: num(p.venue_type, dp.venue_type),
    venue_name: str(p.venue_name),
    venue_lang: str(p.venue_lang, dp.venue_lang) || "eng",
    access_network_type: num(p.access_network_type, dp.access_network_type),
    internet: bool(p.internet, dp.internet),
    ipv4_type: num(p.ipv4_type, dp.ipv4_type),
    ipv6_type: num(p.ipv6_type, dp.ipv6_type),
    hessid: str(p.hessid),
    anqp_domain_id: num(p.anqp_domain_id, dp.anqp_domain_id),
    wan_dl_kbps: num(p.wan_dl_kbps, dp.wan_dl_kbps),
    wan_ul_kbps: num(p.wan_ul_kbps, dp.wan_ul_kbps),
    ios_mccmnc_padding: p.ios_mccmnc_padding === "mnc2_trailing0" ? "mnc2_trailing0" : "mnc3",
    ios_eap_types: Array.isArray(p.ios_eap_types) ? nums(p.ios_eap_types) : dp.ios_eap_types,
    android_eap_type: p.android_eap_type === 23 ? 23 : 50,
  };
  const rs = rec(c.radsec);
  const tn = rec(c.tunnel);
  const mode = c.default_access_mode;
  const context: PasspointContext = {
    radius_address: str(c.radius_address),
    auth_port: num(c.auth_port, dc.auth_port),
    acct_port: num(c.acct_port, dc.acct_port),
    coa_port: num(c.coa_port, dc.coa_port),
    mcc: str(c.mcc),
    mnc: str(c.mnc),
    radsec: { enabled: bool(rs.enabled, false), address: str(rs.address), port: num(rs.port, 2083) },
    default_access_mode: mode === "tunnel" || mode === "vlan" ? mode : "auth_only",
    access_vlan: num(c.access_vlan),
    tunnel: {
      enabled: bool(tn.enabled, false),
      local_ip: str(tn.local_ip),
      gre_key: num(tn.gre_key),
      mtu: num(tn.mtu),
      inner_vlan: num(tn.inner_vlan),
    },
    clients: (Array.isArray(c.clients) ? c.clients : []).map((e) => ({
      name: str(rec(e).name),
      source: str(rec(e).source),
      access_mode: str(rec(e).access_mode),
    })),
    ssids: (Array.isArray(c.ssids) ? c.ssids : []).map((e) => ({
      ssid: str(rec(e).ssid),
      access_mode: str(rec(e).access_mode),
      vlan_id: num(rec(e).vlan_id),
    })),
  };
  const view: PasspointView = { profile, context };
  if (typeof r.saved_at === "string") view.saved_at = r.saved_at;
  return view;
}

// ---------- validation and shared helpers ----------

const MCC_RE = /^\d{3}$/;
const MNC_RE = /^\d{2,3}$/;
const OI_RE = /^([0-9a-fA-F]{6}|[0-9a-fA-F]{10})$/;
const MAC_RE = /^([0-9a-fA-F]{2}:){5}[0-9a-fA-F]{2}$/;

export function validateProfile(p: PasspointProfile, ctx: PasspointContext): string[] {
  const e: string[] = [];
  if (!MCC_RE.test(ctx.mcc)) e.push("Home MCC must be exactly 3 digits");
  if (!MNC_RE.test(ctx.mnc)) e.push("Home MNC must be 2 or 3 digits");
  p.extra_plmns.forEach((x, i) => {
    if (!MCC_RE.test(x.mcc)) e.push(`Extra PLMN ${i + 1}: MCC must be exactly 3 digits`);
    if (!MNC_RE.test(x.mnc)) e.push(`Extra PLMN ${i + 1}: MNC must be 2 or 3 digits`);
  });
  if (!p.ssid.trim()) e.push("SSID must not be empty");
  if (p.ssid.length > 32) e.push("SSID must be 32 characters or fewer");
  if (!p.operator_name.trim()) e.push("Operator name must not be empty");
  if (p.domains.filter((d) => d.trim()).length === 0) e.push("At least one domain is required");
  p.roaming_ois.forEach((o) => {
    if (!OI_RE.test(o)) e.push(`Roaming OI ${o || "(empty)"} must be 6 or 10 hex digits`);
  });
  if (!p.eap_aka && !p.eap_aka_prime) e.push("Enable at least one EAP method");
  if (p.venue_group < 0 || p.venue_group > 11) e.push("Venue group must be 0 to 11");
  if (p.venue_type < 0 || p.venue_type > 255) e.push("Venue type must be 0 to 255");
  if (p.access_network_type < 0 || p.access_network_type > 15) e.push("Access network type must be 0 to 15");
  if (p.ipv4_type < 0 || p.ipv4_type > 7) e.push("IPv4 type must be 0 to 7");
  if (p.ipv6_type < 0 || p.ipv6_type > 2) e.push("IPv6 type must be 0 to 2");
  if (p.hessid && !MAC_RE.test(p.hessid)) e.push("HESSID must be a MAC address such as 02:00:5e:00:53:01");
  if (!/^[a-z]{3}$/.test(p.venue_lang)) e.push("Venue language must be a 3-letter code such as eng");
  return e;
}

/** The 3GPP NAI realm: wlan.mnc<3 digits>.mcc<3 digits>.3gppnetwork.org */
export function threeGppRealm(mcc: string, mnc: string): string {
  if (!MCC_RE.test(mcc)) throw new Error(`invalid MCC ${mcc}`);
  if (!MNC_RE.test(mnc)) throw new Error(`invalid MNC ${mnc}`);
  return `wlan.mnc${mnc.padStart(3, "0")}.mcc${mcc}.3gppnetwork.org`;
}

function homeRealm(ctx: PasspointContext): string {
  try {
    return threeGppRealm(ctx.mcc, ctx.mnc);
  } catch {
    return "wlan.mnc<MNC>.mcc<MCC>.3gppnetwork.org";
  }
}

/** All realms, the derived 3GPP one first. */
export function allRealms(p: PasspointProfile, ctx: PasspointContext): string[] {
  return [homeRealm(ctx), ...p.extra_realms.map((r) => r.trim()).filter(Boolean)];
}

function plmns(p: PasspointProfile, ctx: PasspointContext): { mcc: string; mnc: string }[] {
  return [{ mcc: ctx.mcc, mnc: ctx.mnc }, ...p.extra_plmns];
}

function domainList(p: PasspointProfile): string[] {
  return p.domains.map((d) => d.trim()).filter(Boolean);
}

function secretOr(secret: string | null): string {
  return secret ?? SECRET_PLACEHOLDER;
}

/** The mode in force for the profile's SSID: the SSID's own row when present, else the gateway default. */
export function effectiveMode(p: PasspointProfile, ctx: PasspointContext): { mode: "auth_only" | "tunnel" | "vlan"; vlan: number } {
  const s = ctx.ssids.find((x) => x.ssid === p.ssid);
  const raw = s?.access_mode || ctx.default_access_mode;
  const mode = raw === "tunnel" || raw === "vlan" ? raw : "auth_only";
  const vlan = s && s.vlan_id > 0 ? s.vlan_id : ctx.access_vlan;
  return { mode, vlan };
}

// ---------- shared words ----------

export const VENUE_GROUPS = [
  "Unspecified", "Assembly", "Business", "Educational", "Factory and Industrial", "Institutional",
  "Mercantile", "Residential", "Storage", "Utility and Miscellaneous", "Vehicular", "Outdoor",
];
export const ACCESS_NETWORK_TYPES: Record<number, string> = {
  0: "Private Network",
  1: "Private Network With Guest Access",
  2: "Chargeable Public Network",
  3: "Free Public Network",
  4: "Personal Device Network",
  5: "Emergency Services Only Network",
  14: "Test Or Experimental",
  15: "Wildcard",
};
export const IPV4_TYPES = [
  "Not Available", "Public", "Port-Restricted", "Single NATed Private", "Double NATed Private",
  "Port-Restricted And Single NATed", "Port-Restricted And Double NATed", "Unknown",
];
export const IPV6_TYPES = ["Not Available", "Available", "Unknown"];

export function venueWords(p: PasspointProfile): string {
  return `${VENUE_GROUPS[p.venue_group] ?? `Group ${p.venue_group}`}, type ${p.venue_type}`;
}
export function accessNetworkWords(n: number): string {
  return ACCESS_NETWORK_TYPES[n] ?? `Type ${n}`;
}

function eapNames(p: PasspointProfile): string[] {
  const o: string[] = [];
  if (p.eap_aka) o.push("EAP-AKA");
  if (p.eap_aka_prime) o.push("EAP-AKA'");
  return o;
}

// ---------- hostapd ----------

export function naiRealmHostapd(realm: string, eap: { aka: boolean; akaPrime: boolean }): string {
  const m: string[] = [];
  if (eap.aka) m.push("23[5:2]");
  if (eap.akaPrime) m.push("50[5:2]");
  return [`0`, realm, ...m].join(",");
}

export function ipAddrTypeAvailability(ipv4: number, ipv6: number): string {
  const b = (((ipv4 & 0x3f) << 2) | (ipv6 & 3)) & 0xff;
  return b.toString(16).padStart(2, "0");
}

export function hostapdSnippet(p: PasspointProfile, ctx: PasspointContext, secret: string | null): string {
  const s = secretOr(secret);
  const { mode, vlan } = effectiveMode(p, ctx);
  const L: string[] = [];
  L.push("# SSID");
  L.push(`ssid=${p.ssid}`);
  L.push("# 802.1X with WPA2 and protected management frames");
  L.push("ieee8021x=1", "wpa=2", "wpa_key_mgmt=WPA-EAP", "rsn_pairwise=CCMP", "ieee80211w=1", "eap_server=0");
  L.push("# RADIUS: authentication, accounting and disconnect/CoA (DAS) to the gateway");
  if (ctx.radsec.enabled) {
    L.push(`# RadSec (TCP ${ctx.radsec.port}) is enabled on the gateway, but hostapd has no RadSec client:`);
    L.push("# use a RadSec-capable controller or a local radsecproxy; the UDP lines below stay valid.");
  }
  L.push(`auth_server_addr=${ctx.radius_address}`);
  L.push(`auth_server_port=${ctx.auth_port}`);
  L.push(`auth_server_shared_secret=${s}`);
  L.push(`acct_server_addr=${ctx.radius_address}`);
  L.push(`acct_server_port=${ctx.acct_port}`);
  L.push(`acct_server_shared_secret=${s}`);
  L.push("radius_acct_interim_interval=300");
  L.push(`radius_das_port=${ctx.coa_port}`);
  L.push(`radius_das_client=${ctx.radius_address} ${s}`);
  L.push("radius_das_require_event_timestamp=1");
  if (mode === "vlan" && vlan > 0) {
    L.push(`# VLAN mode: the gateway returns the VLAN (${vlan}) in Access-Accept`);
    L.push("dynamic_vlan=1");
  } else if (mode === "tunnel") {
    const ep = ctx.tunnel.local_ip || ctx.radius_address;
    L.push(`# Tunnel mode: hostapd itself does not build the GRE tunnel; the AP or controller must (endpoint ${ep}).`);
  }
  L.push("# 802.11u Interworking");
  L.push("interworking=1");
  L.push(`access_network_type=${p.access_network_type}`);
  L.push(`internet=${p.internet ? 1 : 0}`);
  L.push(`venue_group=${p.venue_group}`);
  L.push(`venue_type=${p.venue_type}`);
  if (p.venue_name) L.push(`venue_name=${p.venue_lang}:${p.venue_name}`);
  if (p.hessid) L.push(`hessid=${p.hessid}`);
  L.push(`ipaddr_type_availability=${ipAddrTypeAvailability(p.ipv4_type, p.ipv6_type)}`);
  L.push(`anqp_3gpp_cell_net=${plmns(p, ctx).map((x) => `${x.mcc},${x.mnc}`).join(";")}`);
  L.push("# NAI realms: 3GPP realm first, EAP-AKA/AKA' with a USIM credential");
  for (const r of allRealms(p, ctx)) L.push(`nai_realm=${naiRealmHostapd(r, { aka: p.eap_aka, akaPrime: p.eap_aka_prime })}`);
  const doms = domainList(p);
  if (doms.length) L.push(`domain_name=${doms.join(",")}`);
  for (const o of p.roaming_ois) L.push(`roaming_consortium=${o.toLowerCase()}`);
  L.push("# Hotspot 2.0");
  L.push("hs20=1", "disable_dgaf=1");
  L.push(`anqp_domain_id=${p.anqp_domain_id}`);
  L.push(`hs20_oper_friendly_name=eng:${p.operator_name}`);
  L.push("hs20_conn_capab=1:0:1", "hs20_conn_capab=6:20:1", "hs20_conn_capab=6:22:1", "hs20_conn_capab=6:80:1", "hs20_conn_capab=6:443:1");
  L.push("# IKEv2 for VoWiFi");
  L.push("hs20_conn_capab=17:500:1", "hs20_conn_capab=17:4500:1");
  L.push(`hs20_wan_metrics=01:${p.wan_dl_kbps}:${p.wan_ul_kbps}:0:0:0`);
  L.push("proxy_arp=0");
  return L.join("\n") + "\n";
}

// ---------- Cisco Catalyst 9800 ----------

const CISCO_NETWORK: Record<number, string> = {
  0: "private", 1: "private-with-guest", 2: "chargeable-public", 3: "free-public",
  4: "personal-device", 5: "emergency-services-only", 14: "test-or-experimental", 15: "wildcard",
};
const CISCO_IPV4 = [
  "not-available", "public", "port-restricted", "single-nat-private", "double-nat-private",
  "port-restricted-single-nat-private", "port-restricted-double-nat-private", "unknown",
];
const CISCO_IPV6 = ["not-available", "available", "unknown"];

export function ciscoSnippet(p: PasspointProfile, ctx: PasspointContext, secret: string | null): string {
  const s = secretOr(secret);
  const { mode, vlan } = effectiveMode(p, ctx);
  const L: string[] = [];
  L.push("! Catalyst 9800 IOS-XE 17.9 or newer; check the EAP method of each NAI realm in the GUI (Configuration > Wireless > Hotspot/OpenRoaming): SIM/USIM with EAP-AKA and EAP-AKA'");
  if (ctx.radsec.enabled) L.push(`! RadSec (TCP ${ctx.radsec.port}) is enabled on the gateway; the 9800 uses the UDP RADIUS below`);
  L.push("radius server EASYAGW");
  L.push(` address ipv4 ${ctx.radius_address} auth-port ${ctx.auth_port} acct-port ${ctx.acct_port}`);
  L.push(` key ${s}`);
  L.push("!");
  L.push("aaa group server radius EASYAGW-GRP");
  L.push(" server name EASYAGW");
  L.push("!");
  L.push("aaa authentication dot1x EASYAGW-AUTH group EASYAGW-GRP");
  L.push("aaa accounting identity EASYAGW-ACCT start-stop group EASYAGW-GRP");
  L.push("aaa server radius dynamic-author");
  L.push(` client ${ctx.radius_address} server-key ${s}`);
  L.push("!");
  L.push("wireless hotspot anqp-server EASYAGW-ANQP");
  L.push(` network-type ${CISCO_NETWORK[p.access_network_type] ?? "wildcard"} internet-access ${p.internet ? "allowed" : "forbidden"}`);
  L.push(` ipv4-address-type ${CISCO_IPV4[p.ipv4_type] ?? "unknown"}`);
  L.push(` ipv6-address-type ${CISCO_IPV6[p.ipv6_type] ?? "unknown"}`);
  for (const r of allRealms(p, ctx)) L.push(` nai-realm ${r}`);
  for (const x of plmns(p, ctx)) L.push(` 3gpp-info ${x.mcc} ${x.mnc}`);
  for (const d of domainList(p)) L.push(` domain ${d}`);
  p.roaming_ois.forEach((o, i) => L.push(` roaming-oi ${o.toUpperCase()}${i < 3 ? " beacon" : ""}`));
  L.push(` operator ${p.operator_name} eng`);
  if (p.venue_name) L.push(` venue ${p.venue_name} ${p.venue_lang}`);
  L.push("!");
  L.push(`wlan EASYAGW-HS20 5 ${p.ssid}`);
  L.push(" security wpa wpa2 ciphers aes");
  L.push(" security wpa akm dot1x");
  L.push(" security dot1x authentication-list EASYAGW-AUTH");
  L.push(" no shutdown");
  L.push("!");
  L.push("wireless profile policy EASYAGW-POLICY");
  L.push(" aaa-override");
  L.push(" accounting-list EASYAGW-ACCT");
  L.push(" hotspot anqp-server EASYAGW-ANQP");
  if (mode === "vlan" && vlan > 0) L.push(` vlan ${vlan}`);
  L.push(" no shutdown");
  L.push("!");
  L.push("wireless tag policy EASYAGW-TAG");
  L.push(" wlan EASYAGW-HS20 policy EASYAGW-POLICY");
  if (mode === "tunnel") {
    const ep = ctx.tunnel.local_ip || ctx.radius_address;
    L.push("!");
    L.push("! Tunnel mode (EoGRE): verify on your release before applying");
    L.push("! tunnel eogre gateway EASYAGW-GW");
    L.push(`!  ip address ${ep}`);
    L.push("! tunnel eogre domain EASYAGW-DOM");
    L.push("!  gateway EASYAGW-GW");
    L.push("! wireless profile tunnel EASYAGW-TUN");
    L.push("!  gateway-radius-proxy");
    L.push("!  dhcp-opt82 enable");
    L.push("!  eogre-domain EASYAGW-DOM");
  }
  return L.join("\n") + "\n";
}

// ---------- UniFi ----------

export interface UnifiRow { label: string; value: string; note?: string }
export interface UnifiSection { section: string; rows: UnifiRow[] }

export function unifiFields(p: PasspointProfile, ctx: PasspointContext, secret: string | null): UnifiSection[] {
  const s = secretOr(secret);
  const { mode, vlan } = effectiveMode(p, ctx);
  const onoff = (b: boolean) => (b ? "On" : "Off");
  const radius: UnifiRow[] = [
    { label: "Profile Name", value: "EasyAGW" },
    { label: "Authentication Server IP", value: ctx.radius_address },
    { label: "Port", value: String(ctx.auth_port) },
    { label: "Shared Secret", value: s },
    { label: "Accounting Server", value: "On", note: "Required for DAS/DAC (CoA)" },
    { label: "Accounting IP", value: ctx.radius_address },
    { label: "Accounting Port", value: String(ctx.acct_port) },
    { label: "Interim Update Interval", value: "300" },
    { label: "RADIUS Assigned VLAN", value: onoff(mode === "vlan"), note: mode === "vlan" ? `The gateway returns VLAN ${vlan}` : "Only used in VLAN mode" },
  ];
  if (ctx.radsec.enabled) {
    radius.push({
      label: "TLS (RadSec)",
      value: `On: ${ctx.radsec.address || ctx.radius_address}:${ctx.radsec.port}`,
      note: "Upload the AP client certificate, its key and the CA",
    });
  }
  const wifi: UnifiRow[] = [
    { label: "Name", value: p.ssid },
    { label: "Network", value: mode === "vlan" && vlan > 0 ? `VLAN ${vlan}` : "The AP's own network", note: mode === "auth_only" ? "Authentication Only: the AP's own network carries the traffic" : undefined },
    { label: "Security Protocol", value: "WPA2 Enterprise", note: "WPA3 Enterprise also works on capable clients" },
    { label: "RADIUS Profile", value: "EasyAGW" },
    { label: "NAS ID", value: "Custom", note: "Optional: set a stable NAS ID per AP" },
    { label: "DAS/DAC (CoA)", value: `On, port ${ctx.coa_port}` },
    { label: "Hotspot 2.0 / Passpoint Type", value: "Passpoint", note: "The option appears only when a Passpoint-capable AP is adopted; Network 8.4.54+ and AP firmware 6.6.77 or 7.0.66+" },
    { label: "Venue Name", value: p.venue_name || "(none)" },
    { label: "Venue Type", value: venueWords(p) },
    { label: "Network Type", value: accessNetworkWords(p.access_network_type) },
    { label: "IPv4 Address Type", value: IPV4_TYPES[p.ipv4_type] ?? String(p.ipv4_type) },
    { label: "IPv6 Address Type", value: IPV6_TYPES[p.ipv6_type] ?? String(p.ipv6_type) },
  ];
  for (const r of allRealms(p, ctx)) {
    for (const m of eapNames(p)) wifi.push({ label: "NAI Realm", value: r, note: `EAP Method: ${m}, Sub-Method: USIM` });
  }
  p.roaming_ois.forEach((o, i) => wifi.push({ label: "Roaming Consortium", value: o.toUpperCase(), note: `Name: Consortium ${i + 1}` }));
  for (const x of plmns(p, ctx)) {
    wifi.push({ label: "3GPP Cellular Network MCC", value: x.mcc });
    wifi.push({ label: "3GPP Cellular Network MNC", value: x.mnc });
  }
  wifi.push({ label: "Domain List", value: domainList(p).join(", ") });
  wifi.push({ label: "Operator Friendly Name", value: p.operator_name });
  wifi.push({ label: "Client Device Isolation", value: "Off" });
  wifi.push({ label: "Multicast and Broadcast Control", value: "Off" });
  if (mode === "tunnel") {
    wifi.push({ label: "Note", value: "Tunnel mode is not possible", note: "UniFi cannot tunnel an SSID to a third-party gateway: use Authentication Only" });
  }
  return [
    { section: "RADIUS Profile (Settings > Profiles > RADIUS)", rows: radius },
    { section: "WiFi (Settings > WiFi > Create New)", rows: wifi },
  ];
}

// ---------- XML and base64 ----------

export function xmlEscape(v: string): string {
  return v.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;").replace(/'/g, "&apos;");
}

export function base64Utf8(text: string): string {
  const bytes = new TextEncoder().encode(text);
  let bin = "";
  for (let i = 0; i < bytes.length; i += 0x8000) bin += String.fromCharCode(...bytes.subarray(i, i + 0x8000));
  return btoa(bin);
}

function wrap76(b64: string): string {
  return (b64.match(/.{1,76}/g) ?? []).join("\n");
}

// ---------- iOS ----------

export function iosMccMnc(mcc: string, mnc: string, padding: "mnc3" | "mnc2_trailing0"): string {
  if (mnc.length >= 3) return mcc + mnc.slice(0, 3);
  return mcc + (padding === "mnc2_trailing0" ? mnc + "0" : "0" + mnc);
}

export function iosMobileconfig(p: PasspointProfile, ctx: PasspointContext, opts: { uuid1: string; uuid2: string; identifier: string }): string {
  const e = xmlEscape;
  const s = (k: string, v: string) => `\t\t\t<key>${k}</key>\n\t\t\t<string>${e(v)}</string>\n`;
  const arr = (k: string, items: string[]) => `\t\t\t<key>${k}</key>\n\t\t\t<array>\n${items.map((i) => `\t\t\t\t<string>${e(i)}</string>\n`).join("")}\t\t\t</array>\n`;
  const eaps = p.ios_eap_types.filter((t) => t === 18 || t === 23);
  const doms = domainList(p);
  let inner = "";
  inner += s("PayloadType", "com.apple.wifi.managed");
  inner += "\t\t\t<key>PayloadVersion</key>\n\t\t\t<integer>1</integer>\n";
  inner += s("PayloadIdentifier", `${opts.identifier}.wifi`);
  inner += s("PayloadUUID", opts.uuid2);
  inner += s("PayloadDisplayName", `${p.operator_name} Wi-Fi`);
  inner += "\t\t\t<key>AutoJoin</key>\n\t\t\t<true/>\n";
  inner += "\t\t\t<key>IsHotspot</key>\n\t\t\t<true/>\n";
  inner += "\t\t\t<key>ServiceProviderRoamingEnabled</key>\n\t\t\t<true/>\n";
  inner += s("DisplayedOperatorName", p.operator_name);
  inner += s("DomainName", doms[0] ?? "");
  inner += arr("NAIRealmNames", allRealms(p, ctx));
  inner += arr("MCCAndMNCs", plmns(p, ctx).map((x) => iosMccMnc(x.mcc, x.mnc, p.ios_mccmnc_padding)));
  if (p.roaming_ois.length) inner += arr("RoamingConsortiumOIs", p.roaming_ois.map((o) => o.toUpperCase()));
  inner += s("EncryptionType", "WPA2");
  inner += s("SSID_STR", p.ssid);
  inner += `\t\t\t<key>EAPClientConfiguration</key>\n\t\t\t<dict>\n\t\t\t\t<key>AcceptEAPTypes</key>\n\t\t\t\t<array>\n${eaps.map((t) => `\t\t\t\t\t<integer>${t}</integer>\n`).join("")}\t\t\t\t</array>\n\t\t\t</dict>\n`;
  return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
\t<key>PayloadType</key>
\t<string>Configuration</string>
\t<key>PayloadVersion</key>
\t<integer>1</integer>
\t<key>PayloadIdentifier</key>
\t<string>${e(opts.identifier)}</string>
\t<key>PayloadUUID</key>
\t<string>${e(opts.uuid1)}</string>
\t<key>PayloadDisplayName</key>
\t<string>${e(p.operator_name + " Passpoint")}</string>
\t<key>PayloadContent</key>
\t<array>
\t\t<dict>
${inner}\t\t</dict>
\t</array>
</dict>
</plist>
`;
}

// ---------- Android ----------

export function androidPpsMo(p: PasspointProfile, ctx: PasspointContext, imsiPrefix?: string): string {
  const e = xmlEscape;
  const node = (name: string, value: string) => `<Node><NodeName>${name}</NodeName><Value>${e(value)}</Value></Node>`;
  const doms = domainList(p);
  const imsi = imsiPrefix || `${ctx.mcc}${ctx.mnc}*`;
  const home =
    node("FriendlyName", p.operator_name) +
    node("FQDN", doms[0] ?? "") +
    (p.roaming_ois.length ? node("RoamingConsortiumOI", p.roaming_ois.map((o) => o.toLowerCase()).join(",")) : "");
  const sim = node("IMSI", imsi) + node("EAPType", String(p.android_eap_type));
  const cred = node("Realm", homeRealm(ctx)) + `<Node><NodeName>SIM</NodeName>${sim}</Node>`;
  return (
    `<MgmtTree xmlns="syncml:dmddf1.2"><VerDTD>1.2</VerDTD>` +
    `<Node><NodeName>PerProviderSubscription</NodeName>` +
    `<RTProperties><Type><DDFName>urn:wfa:mo:hotspot2dot0-perprovidersubscription:1.0</DDFName></Type></RTProperties>` +
    `<Node><NodeName>i001</NodeName>` +
    `<Node><NodeName>HomeSP</NodeName>${home}</Node>` +
    `<Node><NodeName>Credential</NodeName>${cred}</Node>` +
    `</Node></Node></MgmtTree>\n`
  );
}

/** The MIME multipart body that sits inside the outer base64 of the x-wifi-config file. */
export function androidMultipart(ppsMoXml: string, boundary: string): string {
  return [
    `--${boundary}`,
    "Content-Type: application/x-passpoint-profile",
    "Content-Transfer-Encoding: base64",
    "",
    wrap76(base64Utf8(ppsMoXml)),
    `--${boundary}--`,
    "",
  ].join("\n");
}

/** The application/x-wifi-config file: outer headers, then the multipart as base64. */
export function androidWifiConfig(ppsMoXml: string, boundary: string): string {
  return [
    `Content-Type: multipart/mixed; boundary=${boundary}`,
    "Content-Transfer-Encoding: base64",
    "",
    wrap76(base64Utf8(androidMultipart(ppsMoXml, boundary))),
    "",
  ].join("\n");
}

export function androidSteps(p: PasspointProfile, ctx: PasspointContext): string[] {
  const eap = p.android_eap_type === 50 ? "AKA'" : "AKA";
  return [
    `Install file route: download the .wifi-config file on the phone (or scan the QR code) and open it in Chrome or the Files app. Android's system installer adds the Passpoint profile for ${p.operator_name}. Some OEM builds replace the handler, and a privacy prompt about sharing the IMSI may appear.`,
    "Device Owner or Profile Owner route: a normal app cannot add a SIM-based Passpoint credential, because Android refuses it without carrier privileges. Use a device-management app with Device Owner or Profile Owner rights if the file route is not available.",
    `Manual test without Passpoint: Settings > Wi-Fi > Add network, SSID ${p.ssid}, Security WPA2-Enterprise or WPA3-Enterprise, EAP method ${eap}, and let it use the SIM. There is no ANQP auto-selection, but it proves the RADIUS path from ${ctx.radius_address || "the gateway"}.`,
  ];
}

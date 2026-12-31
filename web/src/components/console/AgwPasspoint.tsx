import { useEffect, useMemo, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { renderSVG } from "uqr";
import { ApiError, appHeaders } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { CLUSTER_CONTROL } from "@/lib/permissions";
import {
  ACCESS_NETWORK_TYPES, IPV4_TYPES, IPV6_TYPES, VENUE_GROUPS,
  allRealms, androidPpsMo, androidSteps, androidWifiConfig, ciscoSnippet, hostapdSnippet, iosMobileconfig,
  normalizeView, unifiFields, validateProfile, threeGppRealm, effectiveMode,
  type PasspointProfile, type PasspointView,
} from "@/lib/passpoint";
import { Badge, Button, Callout, Card, CardHeader, ErrorBox, Field, Input, PageActionBar, Segmented, Select, Spinner, Switch, Textarea } from "@/components/ui";

async function emFetch<T>(method: string, path: string, body?: unknown): Promise<T> {
  const headers = new Headers({ Accept: "application/json" });
  appHeaders(method, headers);
  let payload: BodyInit | undefined;
  if (body !== undefined) {
    headers.set("Content-Type", "application/json");
    payload = JSON.stringify(body);
  }
  const r = await fetch(path, { method, headers, body: payload, credentials: "same-origin" });
  if (!r.ok) {
    let detail = r.statusText || `HTTP ${r.status}`;
    let code = "";
    try {
      const p = (await r.json()) as { detail?: string; code?: string };
      detail = p.detail || detail;
      code = p.code ?? "";
    } catch {
      /* not JSON */
    }
    throw new ApiError(r.status, detail, code);
  }
  return (await r.json()) as T;
}

const BASE = "/api/v1/agw/passpoint";
type Tool = "unifi" | "cisco" | "hostapd" | "ios" | "android";
interface Share { url: string; expires_at: string }

const lines = (s: string) => s.split("\n").map((x) => x.trim()).filter(Boolean);

function download(name: string, type: string, text: string) {
  const url = URL.createObjectURL(new Blob([text], { type }));
  const a = document.createElement("a");
  a.href = url;
  a.download = name;
  a.click();
  URL.revokeObjectURL(url);
}

async function copy(text: string) {
  try {
    await navigator.clipboard.writeText(text);
    toast.success("Copied");
  } catch {
    toast.error("Copy failed");
  }
}

function Row({ k, v }: { k: string; v: React.ReactNode }) {
  return (
    <div className="flex flex-wrap gap-x-2 text-sm">
      <span className="text-fg-muted">{k}:</span>
      <span className="mono break-all">{v}</span>
    </div>
  );
}

function ShareBox({ share }: { share: Share }) {
  const svg = renderSVG(share.url, { border: 2, pixelSize: 6 });
  return (
    <div className="flex flex-wrap items-center gap-4">
      <img alt="QR code" className="size-40 rounded bg-white" src={`data:image/svg+xml;utf8,${encodeURIComponent(svg)}`} />
      <div className="min-w-0 text-sm">
        <Row k="Link" v={share.url} />
        <Row k="Expires" v={new Date(share.expires_at).toLocaleString()} />
        <p className="mt-1 text-xs text-fg-subtle">Scan with the phone camera. The link is short-lived and needs no sign-in.</p>
      </div>
    </div>
  );
}

export function PasspointPage() {
  const qc = useQueryClient();
  const can = useCan()(CLUSTER_CONTROL);
  const q = useQuery({ queryKey: ["agw-passpoint"], queryFn: async () => normalizeView(await emFetch<unknown>("GET", BASE)) });
  const [draft, setDraft] = useState<PasspointProfile | null>(null);
  const [tool, setTool] = useState<Tool>("unifi");
  const [real, setReal] = useState(false);
  const [client, setClient] = useState("");
  const [secret, setSecret] = useState<string | null>(null);
  const [share, setShare] = useState<Share | null>(null);

  useEffect(() => {
    if (q.data) setDraft((d) => d ?? q.data.profile);
  }, [q.data]);

  const view: PasspointView | undefined = q.data;
  const dirty = !!(view && draft) && JSON.stringify(view.profile) !== JSON.stringify(draft);

  const save = useMutation({
    mutationFn: (p: PasspointProfile) => emFetch<unknown>("PUT", BASE, { profile: p }),
    onSuccess: (raw) => {
      const v = normalizeView(raw);
      qc.setQueryData(["agw-passpoint"], v);
      setDraft(v.profile);
      toast.success("Passpoint profile saved");
    },
    onError: (e) => toast.error(e instanceof Error ? e.message : "Save failed"),
  });
  const reveal = useMutation({
    mutationFn: (c: string) => emFetch<{ secret: string }>("POST", `${BASE}/secret`, c ? { client: c } : {}),
    onSuccess: (r) => setSecret(r.secret),
    onError: (e) => {
      setReal(false);
      setSecret(null);
      toast.error(e instanceof Error ? e.message : "Could not read the secret");
    },
  });
  const sharer = useMutation({
    mutationFn: (a: { kind: "ios" | "android"; content: string }) => emFetch<Share>("POST", `${BASE}/share`, a),
    onSuccess: (r) => setShare(r),
    onError: (e) => toast.error(e instanceof Error ? e.message : "Could not create the link"),
  });

  const ctx = view?.context;
  const p = draft;
  const useSecret = real ? secret : null;
  const problems = useMemo(() => (p && ctx ? validateProfile(p, ctx) : []), [p, ctx]);

  const out = useMemo(() => {
    if (!p || !ctx) return null;
    return {
      cisco: ciscoSnippet(p, ctx, useSecret),
      hostapd: hostapdSnippet(p, ctx, useSecret),
      unifi: unifiFields(p, ctx, useSecret),
    };
  }, [p, ctx, useSecret]);

  if (q.isLoading || (q.data && !p)) return <div className="flex justify-center p-10"><Spinner /></div>;
  if (q.error || !ctx || !p || !out) return <ErrorBox error={q.error ?? new Error("No data")} />;

  const set = <K extends keyof PasspointProfile>(k: K, v: PasspointProfile[K]) => setDraft({ ...p, [k]: v });
  const dis = !can;
  const mode = effectiveMode(p, ctx);
  let realm = "";
  try {
    realm = threeGppRealm(ctx.mcc, ctx.mnc);
  } catch {
    realm = "Set the home PLMN in the gateway's site settings";
  }
  const realms = allRealms(p, ctx);

  const toggleReal = (on: boolean) => {
    setReal(on);
    setSecret(null);
    if (on) reveal.mutate(client);
  };

  const iosContent = () => iosMobileconfig(p, ctx, { uuid1: crypto.randomUUID(), uuid2: crypto.randomUUID(), identifier: profileIdentifier(p.domains) });
  const androidContent = () => androidWifiConfig(androidPpsMo(p, ctx), `EasyAGW${crypto.randomUUID().replace(/-/g, "")}`);
  const mcc = (v: string) => v.replace(/\D/g, "").slice(0, 3);

  const eapIos = (t: number, on: boolean) => {
    const s = new Set(p.ios_eap_types);
    if (on) s.add(t);
    else s.delete(t);
    set("ios_eap_types", [...s].sort((a, b) => a - b));
  };

  return (
    <div className="flex flex-col gap-4">
      <Callout title="What Passpoint Needs">
        The access point advertises the realm, the home PLMN, the domain and the roaming OIs over ANQP before a phone joins. The phone only joins
        automatically when it holds a matching profile; SIM-based phones such as our test SIMs need a profile installed first. Fill in the profile
        below, apply the output to your access points or controller, and send the phone profile with the QR code.
      </Callout>

      <Card>
        <CardHeader title="From The Gateway" description="Read-only values taken from the gateway's own settings." />
        <div className="grid gap-1 p-4 sm:grid-cols-2">
          <Row k="RADIUS Address" v={ctx.radius_address || "Not set"} />
          <Row k="Ports" v={`Auth ${ctx.auth_port}, Accounting ${ctx.acct_port}, CoA ${ctx.coa_port}`} />
          <Row k="Home PLMN" v={ctx.mcc && ctx.mnc ? `${ctx.mcc}-${ctx.mnc}` : "Not set"} />
          <Row k="3GPP Realm" v={realm} />
          <Row k="Access Mode" v={mode.mode === "vlan" ? `VLAN ${mode.vlan}` : mode.mode === "tunnel" ? "Tunnel" : "Authentication Only"} />
          <Row k="RadSec" v={ctx.radsec.enabled ? <Badge tone="ok">{`On, ${ctx.radsec.address || ctx.radius_address}:${ctx.radsec.port}`}</Badge> : <Badge>Off</Badge>} />
          <Row k="Tunnel Endpoint" v={ctx.tunnel.enabled ? ctx.tunnel.local_ip || ctx.radius_address : "None"} />
        </div>
      </Card>

      {!can && <Callout tone="warn">Editing and revealing secrets need the cluster control permission.</Callout>}
      {problems.length > 0 && (
        <Callout tone="err" title="Check These Fields">
          <ul className="list-disc pl-5">{problems.map((e) => <li key={e}>{e}</li>)}</ul>
        </Callout>
      )}

      <Card>
        <CardHeader title="Network" />
        <div className="grid gap-4 p-4 md:grid-cols-2">
          <Field label="SSID" hint="The Passpoint network name the phone sees. Default: EasyWiFi. It is also the SSID in the iOS profile so it can be joined by hand.">
            <Input disabled={dis} value={p.ssid} onChange={(e) => set("ssid", e.target.value)} />
          </Field>
          <Field label="Operator Name" hint="The Hotspot 2.0 operator friendly name shown to the user (HS2.0 Operator Friendly Name ANQP element).">
            <Input disabled={dis} value={p.operator_name} onChange={(e) => set("operator_name", e.target.value)} />
          </Field>
          <Field label="Domains" hint="One per line, home domain first (Domain Name ANQP element). A phone matches its profile FQDN against this list.">
            <Textarea disabled={dis} rows={3} value={p.domains.join("\n")} onChange={(e) => set("domains", lines(e.target.value))} />
          </Field>
          <Field label="Extra Realms" hint="One per line. Additional NAI realms besides the derived 3GPP realm. Leave empty unless you serve a non-SIM or partner realm.">
            <Textarea disabled={dis} rows={3} value={p.extra_realms.join("\n")} onChange={(e) => set("extra_realms", lines(e.target.value))} />
          </Field>
          <Field label="EAP-AKA" hint="Advertise EAP-AKA (method 23) in the NAI realm list. Default: on.">
            <Switch disabled={dis} checked={p.eap_aka} onCheckedChange={(v) => set("eap_aka", v)} label="EAP-AKA" />
          </Field>
          <Field label="EAP-AKA'" hint="Advertise EAP-AKA' (method 50). Default: on. Turn off only if the AAA cannot do AKA'.">
            <Switch disabled={dis} checked={p.eap_aka_prime} onCheckedChange={(v) => set("eap_aka_prime", v)} label="EAP-AKA prime" />
          </Field>
        </div>
      </Card>

      <Card>
        <CardHeader title="Venue" />
        <div className="grid gap-4 p-4 md:grid-cols-2">
          <Field label="Venue Group" hint="IEEE 802.11u venue group, 0 to 11. Default: 2 (Business). Informational for the phone's network list.">
            <Select disabled={dis} value={p.venue_group} onChange={(e) => set("venue_group", Number(e.target.value))}>
              {VENUE_GROUPS.map((g, i) => <option key={g} value={i}>{`${i}: ${g}`}</option>)}
            </Select>
          </Field>
          <Field label="Venue Type" hint="Type within the group, 0 to 255. Default: 8. Look the number up in IEEE 802.11 Table 9-65 if you care about the exact label.">
            <Input disabled={dis} type="number" min={0} max={255} value={p.venue_type} onChange={(e) => set("venue_type", Number(e.target.value))} />
          </Field>
          <Field label="Venue Name" hint="Free text shown with the network (Venue Name ANQP element), for example the site name. Empty omits it.">
            <Input disabled={dis} value={p.venue_name} onChange={(e) => set("venue_name", e.target.value)} />
          </Field>
          <Field label="Venue Language" hint="Three-letter ISO 639 code for the venue name. Default: eng.">
            <Input disabled={dis} maxLength={3} value={p.venue_lang} onChange={(e) => set("venue_lang", e.target.value.toLowerCase())} />
          </Field>
          <Field label="Access Network Type" hint="What kind of network this is (Interworking element). Default: 2, chargeable public. Use 3 for free public or 0 for private.">
            <Select disabled={dis} value={p.access_network_type} onChange={(e) => set("access_network_type", Number(e.target.value))}>
              {Object.entries(ACCESS_NETWORK_TYPES).map(([k, v]) => <option key={k} value={k}>{`${k}: ${v}`}</option>)}
            </Select>
          </Field>
          <Field label="Internet" hint="The Internet bit: tells the phone this network reaches the Internet. Default: on.">
            <Switch disabled={dis} checked={p.internet} onCheckedChange={(v) => set("internet", v)} label="Internet" />
          </Field>
          <Field label="HESSID" hint="Optional homogeneous ESS identifier in MAC form, shared by all APs of the same service. Empty means none.">
            <Input disabled={dis} placeholder="02:00:5e:00:53:01" value={p.hessid} onChange={(e) => set("hessid", e.target.value.trim())} />
          </Field>
          <Field label="ANQP Domain ID" hint="Change this number when the ANQP data changes so phones refetch it instead of using their cache. Default: 1.">
            <Input disabled={dis} type="number" min={0} value={p.anqp_domain_id} onChange={(e) => set("anqp_domain_id", Number(e.target.value))} />
          </Field>
        </div>
      </Card>

      <Card>
        <CardHeader title="Addressing" />
        <div className="grid gap-4 p-4 md:grid-cols-2">
          <Field label="IPv4 Address Type" hint="802.11u IP address type availability for IPv4. Default: single NATed private, which fits a gateway that NATs the clients.">
            <Select disabled={dis} value={p.ipv4_type} onChange={(e) => set("ipv4_type", Number(e.target.value))}>
              {IPV4_TYPES.map((t, i) => <option key={t} value={i}>{`${i}: ${t}`}</option>)}
            </Select>
          </Field>
          <Field label="IPv6 Address Type" hint="802.11u IP address type availability for IPv6. Default: 0, not available.">
            <Select disabled={dis} value={p.ipv6_type} onChange={(e) => set("ipv6_type", Number(e.target.value))}>
              {IPV6_TYPES.map((t, i) => <option key={t} value={i}>{`${i}: ${t}`}</option>)}
            </Select>
          </Field>
          <Field label="WAN Downlink (kbps)" hint="Advertised downlink speed in the WAN Metrics element. Informational. Default: 10000.">
            <Input disabled={dis} type="number" min={0} value={p.wan_dl_kbps} onChange={(e) => set("wan_dl_kbps", Number(e.target.value))} />
          </Field>
          <Field label="WAN Uplink (kbps)" hint="Advertised uplink speed in the WAN Metrics element. Informational. Default: 10000.">
            <Input disabled={dis} type="number" min={0} value={p.wan_ul_kbps} onChange={(e) => set("wan_ul_kbps", Number(e.target.value))} />
          </Field>
        </div>
      </Card>

      <Card>
        <CardHeader title="Roaming" />
        <div className="grid gap-4 p-4 md:grid-cols-2">
          <Field label="Roaming Consortium OIs" hint="One per line, hex, 6 or 10 digits (3 or 5 octets). Phones with a matching OI join without realm matching. Empty advertises none.">
            <Textarea disabled={dis} rows={3} className="mono" value={p.roaming_ois.join("\n")} onChange={(e) => set("roaming_ois", lines(e.target.value))} />
          </Field>
          <Field label="Extra PLMNs" hint="Additional MCC and MNC pairs advertised in the 3GPP Cellular Network element, besides the home PLMN. Keep MNC leading zeros.">
            <div className="flex flex-col gap-2">
              {p.extra_plmns.map((x, i) => (
                <div key={i} className="flex items-center gap-2">
                  <Input disabled={dis} className="w-20" placeholder="MCC" value={x.mcc} onChange={(e) => set("extra_plmns", p.extra_plmns.map((y, j) => (j === i ? { ...y, mcc: mcc(e.target.value) } : y)))} />
                  <Input disabled={dis} className="w-20" placeholder="MNC" value={x.mnc} onChange={(e) => set("extra_plmns", p.extra_plmns.map((y, j) => (j === i ? { ...y, mnc: mcc(e.target.value) } : y)))} />
                  <Button size="sm" disabled={dis} onClick={() => set("extra_plmns", p.extra_plmns.filter((_, j) => j !== i))}>Remove</Button>
                </div>
              ))}
              <div><Button size="sm" disabled={dis} onClick={() => set("extra_plmns", [...p.extra_plmns, { mcc: "", mnc: "" }])}>Add PLMN</Button></div>
            </div>
          </Field>
        </div>
      </Card>

      <Card>
        <CardHeader title="Phones" />
        <div className="grid gap-4 p-4 md:grid-cols-2">
          <Field label="iOS MNC Padding" hint="iOS wants MCCAndMNCs as exactly 6 digits. For a 2-digit MNC 01: Leading Zero writes 001001, Trailing Zero writes 001010 (unverified on devices). Default: leading zero.">
            <Select disabled={dis} value={p.ios_mccmnc_padding} onChange={(e) => set("ios_mccmnc_padding", e.target.value === "mnc2_trailing0" ? "mnc2_trailing0" : "mnc3")}>
              <option value="mnc3">Leading Zero (001001)</option>
              <option value="mnc2_trailing0">Trailing Zero (001010)</option>
            </Select>
          </Field>
          <Field label="iOS EAP Types" hint="AcceptEAPTypes in the iOS profile. Default: 23 (AKA). iOS documents only 18 (SIM) and 23 (AKA); there is no 50.">
            <div className="flex gap-4 text-sm">
              {[18, 23].map((t) => (
                <label key={t} className="flex items-center gap-1.5">
                  <input type="checkbox" disabled={dis} checked={p.ios_eap_types.includes(t)} onChange={(e) => eapIos(t, e.target.checked)} />
                  {t === 18 ? "18 (SIM)" : "23 (AKA)"}
                </label>
              ))}
            </div>
          </Field>
          <Field label="Android EAP Type" hint="EAPType in the Android PPS-MO SIM credential. Default: 50 (AKA'). Use 23 if the phone or AAA only does plain AKA.">
            <Select disabled={dis} value={p.android_eap_type} onChange={(e) => set("android_eap_type", e.target.value === "23" ? 23 : 50)}>
              <option value={50}>50 (AKA')</option>
              <option value={23}>23 (AKA)</option>
            </Select>
          </Field>
        </div>
      </Card>

      <PageActionBar>
        <Button disabled={!dirty || save.isPending} onClick={() => setDraft(view!.profile)}>Reset</Button>
        <Button variant="primary" loading={save.isPending} disabled={!dirty || dis} onClick={() => save.mutate(p)}>Save</Button>
      </PageActionBar>

      <Card>
        <CardHeader
          title="Output"
          description={`Generated from the profile above${dirty ? " (unsaved changes included)" : ""}. Realms: ${realms.join(", ")}`}
          actions={<Segmented<Tool> value={tool} onChange={(t) => { setTool(t); setShare(null); }} options={[
            { value: "unifi", label: "UniFi" }, { value: "cisco", label: "Cisco 9800" }, { value: "hostapd", label: "hostapd" },
            { value: "ios", label: "iOS" }, { value: "android", label: "Android" },
          ]} />}
        />
        <div className="flex flex-col gap-4 p-4">
          <div className="flex flex-wrap items-center gap-3">
            <Switch disabled={dis} checked={real} onCheckedChange={toggleReal} label="Include The Real Secret" />
            <span className="text-sm">Include The Real Secret</span>
            {ctx.clients.length > 0 && (
              <Select className="w-56" disabled={dis} value={client} onChange={(e) => { setClient(e.target.value); if (real) { setSecret(null); reveal.mutate(e.target.value); } }}>
                <option value="">Shared Secret</option>
                {ctx.clients.map((c) => <option key={c.name} value={c.name}>{`Client: ${c.name}`}</option>)}
              </Select>
            )}
            {reveal.isPending && <Spinner />}
          </div>
          {real && <Callout tone="warn">The real RADIUS secret is in the output below and in anything you copy or download. The reveal is audited. Do not share the file.</Callout>}

          {tool === "unifi" && out.unifi.map((s) => (
            <div key={s.section}>
              <h4 className="mb-1 text-sm font-semibold">{s.section}</h4>
              <table className="w-full text-sm">
                <thead><tr className="text-left text-xs text-fg-muted"><th className="py-1 pr-3">Label</th><th className="py-1 pr-3">Value</th><th className="py-1">Note</th></tr></thead>
                <tbody>
                  {s.rows.map((r, i) => (
                    <tr key={`${r.label}-${i}`} className="border-t border-line align-top">
                      <td className="py-1 pr-3">{r.label}</td>
                      <td className="py-1 pr-3"><span className="mono break-all">{r.value}</span>{" "}<Button size="sm" onClick={() => void copy(r.value)}>Copy</Button></td>
                      <td className="py-1 text-xs text-fg-muted">{r.note}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          ))}

          {(tool === "cisco" || tool === "hostapd") && (() => {
            const text = tool === "cisco" ? out.cisco : out.hostapd;
            return (
              <div className="flex flex-col gap-2">
                <div className="flex gap-2">
                  <Button size="sm" onClick={() => void copy(text)}>Copy</Button>
                  <Button size="sm" onClick={() => download(tool === "cisco" ? "easyagw-9800.txt" : "easyagw-hostapd.conf", "text/plain", text)}>Download</Button>
                </div>
                <pre className="mono max-h-[32rem] overflow-auto rounded-md border border-line bg-surface-2 p-3 text-xs">{text}</pre>
              </div>
            );
          })()}

          {tool === "ios" && (
            <div className="flex flex-col gap-3">
              <div className="flex flex-wrap gap-2">
                <Button onClick={() => download("easyagw-passpoint.mobileconfig", "application/x-apple-aspen-config", iosContent())}>Download .mobileconfig</Button>
                <Button loading={sharer.isPending} disabled={dis} onClick={() => sharer.mutate({ kind: "ios", content: iosContent() })}>Share To A Phone</Button>
              </div>
              {share && <ShareBox share={share} />}
              <p className="text-xs text-fg-subtle">Open the file on the phone, then install it in Settings under Profile Downloaded. The profile holds no secret.</p>
            </div>
          )}

          {tool === "android" && (
            <div className="flex flex-col gap-3">
              <div className="flex flex-wrap gap-2">
                <Button onClick={() => download("easyagw-passpoint.wifi-config", "application/x-wifi-config", androidContent())}>Download .wifi-config</Button>
                <Button loading={sharer.isPending} disabled={dis} onClick={() => sharer.mutate({ kind: "android", content: androidContent() })}>Share To A Phone</Button>
              </div>
              {share && <ShareBox share={share} />}
              <ol className="list-decimal space-y-1 pl-5 text-sm">
                {androidSteps(p, ctx).map((s) => <li key={s}>{s}</li>)}
              </ol>
            </div>
          )}
        </div>
      </Card>
    </div>
  );
}

/** profileIdentifier is the iOS profile's PayloadIdentifier: the first home domain in reverse-DNS order. */
function profileIdentifier(domains: string[]): string {
  const rev = (domains[0] ?? "").split(".").filter(Boolean).reverse().join(".");
  return `${rev || "net.example"}.passpoint`;
}

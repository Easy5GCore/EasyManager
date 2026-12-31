# The Wi-Fi gateway (EasyAGW): Hotspot 2.0 with EasyManager

EasyAGW is the cluster's trusted Wi-Fi access gateway (TWAG). It lets phones join a Wi-Fi network with their SIM, with
no password and no captive portal, and it places each phone on the packet core as if the phone came over the radio.
EasyManager adds the gateway, owns it node by node and drives it entirely through the gateway's management API. The
gateway has no web UI of its own.

## How Hotspot 2.0 works here

```
 phone ──Wi-Fi (WPA2/WPA3-Enterprise, EAP-AKA')──> access point
 access point ──RADIUS or RadSec──> TWAG_IP (the gateway pair's floating address)
 gateway ──STa (Diameter)──> AAA_IP (the ePDG pair's AAA) ──> HSS
 gateway ──S2a (GTPv2-C / GTP-U)──> the core's PGW-C / PGW-U
```

1. **Discovery.** The access point advertises Hotspot 2.0 (Passpoint) in its beacons. A phone with a matching profile
   asks the access point over ANQP for:
   - the NAI realms (the 3GPP realm of the PLMN, `wlan.mnc001.mcc001.3gppnetwork.org` for 001/01)
   - the 3GPP cellular networks
   - the home domains
   - the roaming consortium OIs

   The phone joins on its own when one of these is its home.
2. **Authentication.** The phone runs EAP-AKA or EAP-AKA' with its SIM. The access point is only a RADIUS client: it
   relays the EAP to the gateway's RADIUS address. The gateway asks the AAA over **STa** for the vectors and checks the
   phone's answers. This AAA sits on the ePDG pair and also serves Wi-Fi Calling. On success, a RADIUS Access-Accept
   carries the keys to the access point.
3. **Session.** The gateway opens the phone's session on the packet core over **S2a**: a Create Session Request to the
   PGW-C, for the APN of the SSID. From then on the core knows the phone, gives it its address and applies its policy.
4. **Traffic.** Who carries the phone's packets depends on the access mode (see the next section).
5. **End.** RADIUS accounting Stop ends the S2a session. So do a **Release** on the Sessions page and a **Disconnect**.
   The access point then gets a Disconnect-Request.

The packet core must accept S2a from the gateway's addresses. It does so through its TWAG section: `twag.nodes` plus a
DNN with the Wi-Fi purpose. EasyManager fills that section in when it adds the gateway.

## The three access modes

| Mode | The access points | The gateway | Use it when |
|---|---|---|---|
| **Authentication Only** (default) | authenticate the phone, keep its traffic on their own network | RADIUS, STa and the S2a session; no user plane on the access side | any access point that does WPA2/WPA3-Enterprise against an external RADIUS server; nothing changes on the switches |
| **Tunnel** | send each SSID's traffic to the gateway in SoftGRE or EoGRE | ends the tunnels, runs DHCP, carries the traffic over S2a | access points that can tunnel an SSID to a third-party gateway |
| **VLAN** | put the phones on a VLAN that reaches the gateway | the VLAN's router and DHCP server, carries the traffic over S2a | a switched site where the gateway can sit on the access VLAN |

A session's mode is chosen in this order:

1. the SSID's own mode
2. else its access point group's mode
3. else the gateway's default (`ACCESS_MODE`)

One VLAN setting serves the whole gateway; there are no per-site VLANs.

Each SSID also has a **Wi-Fi mode**:

- **Internet Via ePDG** (the default): the phone gets internet on the Wi-Fi APN, and Wi-Fi Calling runs through the
  ePDG as on any Wi-Fi.
- **Native IMS**: the IMS APN goes over S2a directly.

## Add the gateway in EasyManager

On **Adopt and Own**, the card **Add Product: Wi-Fi Gateway** takes:

1. **One or two hosts.** Each node is claimed in one of two ways:
   - **Owner code** (`eagw-owner1:...`): read it on the node with `easyagw-api owner-code -json`, or through the
     hypervisor's guest agent.
   - **Preseed**: EasyManager makes the preseed before the node is installed, and the install runs
     `deploy/install.sh ... --owner-preseed FILE`. No code is read out at all.
2. **The site settings.**
   - Keys both nodes share:
     - `TWAG_IP` (the RADIUS address)
     - `AAA_IP`
     - `PGW_GTPC_IP` and `PGW_GTPU_IP`
     - `MCC` and `MNC`
     - `DEFAULT_APN`
     - `ACCESS_MODE`
     - `RADIUS_SECRET`
     - `AP_SUBNETS`
     - `S2A_SOURCE` and `STA_IDENTITY`
   - Keys each node has on its own:
     - `NODE_NAME` (for example `EASYAGW-00101` and `EASYAGW-00101-B`)
     - `MGMT_IP`
     - `TRANSIT_IF`, `TRANSIT_IP` and `TRANSIT_GW`
     - `NODE_LOOPBACK`
3. **The kit's Git ref**, and optionally the commit it must resolve to.
4. **For a pair**: each node's loopback, pair link address, upstream router ID and WireGuard port.
5. **The packet core**: add the gateway's S2a addresses to the core's TWAG section. This needs EasyManager to own the
   core, and it runs the core's plan preview and deploy.

One job (`POST /api/v1/cluster/pairs/agw/setup`) then runs every step over the nodes' API:

1. checks the nodes
2. brings the kit to the ref
3. writes the site keys that changed, then applies and confirms them
4. waits for the gateway daemon
5. pairs the nodes
6. updates the core

Running it again is safe.

## Configure the access points

The **Passpoint Profiles** page fills in every value below from the gateway's own settings:

- the RADIUS address and ports
- the access point group's secret (revealed on request; each reveal is audited)
- the PLMN and the realm
- the access mode

Use its output. The steps here say where each value goes.

### UniFi (Network 8.4 or newer)

1. **Settings, Profiles, RADIUS**: create a profile.
   - **Authentication server**: the gateway's RADIUS address (`TWAG_IP`), port 1812, with the access point group's
     shared secret.
   - **Accounting**: on, same address, port 1813, interim update 300 s.
   - For VLAN mode, turn on **RADIUS Assigned VLAN**.
   - For RadSec, turn on TLS and upload the access point's client certificate, key and CA.
2. **Settings, WiFi, Create New**:
   - **Security**: **WPA2 Enterprise** (or WPA3 Enterprise), with the RADIUS profile above.
   - **DAS/DAC (CoA)**: on, port 3799, so that Release and Disconnect reach the access point.
   - **Hotspot 2.0 / Passpoint**: Passpoint. This option needs:
     - a Passpoint-capable access point, adopted
     - Network 8.4.54 or newer
     - recent access point firmware
   - Fill in the values the Passpoint page lists:
     - venue name and type
     - network type
     - IPv4 and IPv6 address types
     - NAI realms, with EAP-AKA and EAP-AKA' on USIM
     - roaming consortium OIs
     - 3GPP cellular network MCC and MNC
     - domain list
     - operator friendly name
   - **Client device isolation** and **multicast control**: off.
3. UniFi cannot tunnel an SSID to a third-party gateway. Use **Authentication Only** (or VLAN) for UniFi sites.

### Cisco Catalyst 9800 (IOS-XE 17.9 or newer)

The Passpoint page writes the configuration lines. Enter them in this order:

1. **AAA**:
   - a `radius server` with the gateway's RADIUS address and the group's secret (`auth-port 1812 acct-port 1813`)
   - an `aaa group server radius` that contains it
   - the `aaa authentication dot1x` and `aaa accounting` method lists, pointing at that group
   - `aaa server radius dynamic-author`, with the gateway as a client (CoA port 3799)
2. **ANQP server** (`wireless hotspot anqp-server ...`), with:
   - the NAI realms (EAP-AKA and EAP-AKA' on USIM)
   - the 3GPP cellular networks
   - the domains
   - the operator name
   - the venue
   - the roaming consortium OIs
3. **WLAN**:
   - WPA2/WPA3 with 802.1X, using the AAA method list above
   - accounting on
   - `hotspot anqp-server` attached
4. **Policy profile and tag**:
   - For Authentication Only: local switching on the access point's VLAN.
   - For VLAN mode: the access VLAN the gateway serves.
   - Map the WLAN to the policy in a policy tag, then apply the tag to the access points.
5. In the GUI, check the EAP method of each NAI realm as well (**Configuration, Wireless, Hotspot/OpenRoaming**).

### hostapd

The Passpoint page writes the `hostapd.conf` lines:

- `hs20=1` and `interworking=1`
- `nai_realm`
- `anqp_3gpp_cell_net`
- `domain_name`
- `roaming_consortium`
- the venue
- the RADIUS servers

## Put the profile on the phones

Phones that ship with the operator's carrier settings may already carry a Passpoint profile. For the other phones, the
Passpoint Profiles page makes:

- **iOS**: a `.mobileconfig` file.
- **Android**: an `x-wifi-config` file (Passpoint R1 PPS-MO).

Open the file on the phone, or scan its QR code. Each download link works for 15 minutes.

## Operate it

Every page lives under **Wi-Fi Gateway** in EasyManager.

- **Monitoring**:
  - Overview
  - Sessions, with Release and Disconnect
  - Access Points
  - Authentication
  - Tunnels
  - Data Plane
  - History, with a timeline per subscriber
  - Logs
- **Configuration**:
  - Gateway Settings
  - Access Mode
  - SSIDs and Policy
  - AP Secrets
  - RadSec
  - Tunnels
  - Passpoint Profiles
  - Managed Files
  - Site Settings
  - Certificates
- **System**:
  - Services
  - Backups
  - High Availability: the shared diagram, Make Active, Pair The Nodes
  - Upgrade: standby first, then a switchover, then the other node; Rollback

Live settings go through the same review-then-apply flow on every node, the standby first. Each node answers with its
validation and a diff, with the secrets masked.

Alerts cover:

- STa down
- S2a unreachable
- the authentication failure rate
- no access point traffic
- RadSec certificate expiry

## The API

- EasyManager's own calls:
  - `/api/v1/agw/...`
  - `/api/v1/agw-live/{what}`
  - `/api/v1/cluster/pairs/agw/...`
- A gateway node's management API is forwarded at `/api/v1/agw/{a|b}/api/v1/...`.

The whole list is in the API reference (`/docs/api`, tag **wi-fi gateway**).

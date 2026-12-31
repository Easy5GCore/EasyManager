---
title: Wi-Fi Gateway (EasyAGW)
summary: The trusted Wi-Fi gateway for Hotspot 2.0 and Passpoint, how EasyManager adds and owns it, the three access modes, and every page of the Wi-Fi Gateway group, from Sessions and Access Points to RadSec, Passpoint Profiles, High Availability and Upgrade.
order: 9
routes: [/c/agw/$]
tags: [EasyAGW, Wi-Fi Gateway, TWAG, Hotspot 2.0, Passpoint, RADIUS, RadSec, STa, S2a, EAP-AKA, access mode, SSID, access point, UniFi, Cisco 9800]
---

The **Wi-Fi Gateway** (EasyAGW) lets phones join a Wi-Fi network with their SIM, without a password or a captive portal. It is a trusted WLAN access gateway (TWAG). The access points send the phones' EAP-AKA or EAP-AKA' authentication to the gateway over RADIUS. The gateway asks the AAA of the ePDG pair over **STa** (Diameter) and opens each phone's session on the packet core over **S2a** (GTPv2-C and GTP-U). Hotspot 2.0 (Passpoint) lets the phones pick the network on their own.

EasyManager owns the gateway the same way it owns the ePDG: node by node, with each node's own owner token, entirely through the gateway's management API. The gateway has no web UI of its own: every page below is EasyManager's.

## How It Fits The Cluster

| Link | From | To | What |
|---|---|---|---|
| RADIUS (UDP 1812/1813, CoA 3799) or RadSec (TCP 2083) | access points | the gateway's floating RADIUS address (`TWAG_IP`) | EAP, accounting, Disconnect and CoA |
| STa (Diameter) | each gateway node | the ePDG pair's AAA address (`AAA_IP`) | EAP-AKA/AKA' vectors, the subscriber's profile |
| S2a (GTPv2-C, GTP-U) | each gateway node's loopback, or `TWAG_IP` | the core's PGW-C and PGW-U (`PGW_GTPC_IP`, `PGW_GTPU_IP`) | one session per phone |
| OSPF | each node's transit | the upstream router | the loopback and the floating address |

The packet core must accept S2a from the gateway's addresses: that is the core's TWAG section (`twag.nodes`), which EasyManager fills in when it adds the gateway (see [TWAG (Packet Core)](#twag-packet-core)).

## The Three Access Modes

The access mode decides who carries a phone's traffic once it is authenticated.

| Mode | The access points | The gateway | When |
|---|---|---|---|
| **Authentication Only** (the default) | authenticate the phone against the gateway and keep its traffic on their own network | answers RADIUS, opens the S2a session so the core knows the phone; no user plane on the access side | any access point that does WPA2/WPA3-Enterprise with an external RADIUS server; nothing changes on the switches |
| **Tunnel** | send each SSID's traffic to the gateway in SoftGRE or EoGRE tunnels | ends the tunnels, hands out addresses, carries the traffic over S2a | access points that can tunnel an SSID to a third-party gateway |
| **VLAN** | put the phones on a VLAN that reaches the gateway's access interface | is the VLAN's router and DHCP server, carries the traffic over S2a | a switched site where the gateway sits on the access VLAN |

The mode is chosen in this order: an SSID's own mode, else its access point group's, else the gateway's default (`ACCESS_MODE`). There are no per-site VLANs: one VLAN mode setting serves the whole gateway.

## Adding The Gateway

On [Adopt and Own](/adopt), the card **Add Product: Wi-Fi Gateway** walks through:

1. **Hosts**: one node, or two for a pair. Each node is claimed with its own owner code (`eagw-owner1:...`, read on the node with `easyagw-api owner-code -json` or through the hypervisor's guest agent), or with a **preseed** EasyManager makes before the node is installed (`deploy/install.sh ... --owner-preseed FILE`): then no code is read out at all.
2. **Site Settings**: the keys both nodes share (the RADIUS address, the AAA, the core's S2a addresses, the PLMN, the default APN, the default access mode, the RADIUS secret, the access point subnets) and each node's own (name, management, transit, loopback).
3. **Kit**: the Git ref of the gateway kit, and optionally the commit it must resolve to.
4. **Pair**: for two nodes, each node's loopback, pair link address, upstream router ID and WireGuard port.
5. **Packet Core**: add the gateway's S2a addresses to the core's TWAG section (needs EasyManager to own the core).

One EasyManager job then runs every step through the nodes' API:

- it checks the nodes
- brings the kit to the ref
- writes only the site keys that changed, then applies and confirms them
- waits for the gateway daemon
- pairs the nodes
- updates the core's plan

Running it again changes nothing that is already right.

> [!NOTE]
> A node's name carries the PLMN: the first node is, for example, `EASYAGW-00101`, the second `EASYAGW-00101-B`.

## Monitoring

Every monitoring page is live: the views are pushed over the websocket every 2 seconds (topics `status:agw`, `status:agw-sessions`, `status:agw-aps`, `status:agw-tunnels`, `status:agw-auth`, `status:agw-dataplane`), and read every 3 seconds while the socket is down. They show the active node; a single node shows itself.

### Overview

The pair at a glance:

- its state and why
- the sessions by access mode
- STa to the AAA and S2a to the core
- the tunnels, RadSec
- the floating RADIUS address and which node holds it

Below are the health tiles and one card per node: role (active green, standby blue), kit version, daemon, STa, S2a echo, the GTP device and the RADIUS address. **Make Active** on the standby's card switches the pair over through the nodes' own switchover; the same button is on every High Availability diagram of the cluster.

### Sessions

The phones attached through the gateway, with IMSI, MSISDN, MAC, address, SSID, access point, APN, Wi-Fi mode, access mode and state, filtered by access mode or searched.

- **Release** ends a session by IMSI: S2a Delete Session, the cached authentication dropped, and a RADIUS Disconnect-Request to the access point.
- **Disconnect** does the same by MAC.

### Access Points

The access points the gateway has heard, which are its RADIUS clients. For each one: its group, NAS identity, SSID, BSSID, first and last heard, requests, accepts, rejects and challenges, sessions, and the Disconnect and CoA results (ack, nak, timeout, error).

### Authentication

- EAP results and the causes of failures.
- Attaches by Wi-Fi mode.
- STa's state, and its request count and latency (average, p50, p95).
- The EAP methods seen, the RADIUS packets dropped, and the latest authentication events.

### Tunnels

The SoftGRE or EoGRE tunnels from the access points in Tunnel mode, with their peers, counters and sessions. Empty when the Tunnel mode is off.

### Data Plane

S2a and the user plane:

- the GTP echo to the core and the error indications
- Create Session results by cause and their latency, and Delete Session
- the DHCP counters, the tunnel events
- the traffic of the gateway's interfaces (`gtp0`, the access bridge, the tunnels) as rates

### History

EasyManager reads every node's event ring every 5 seconds and keeps it: authentications, attaches, detaches, recoveries, administrative actions, HA and configuration events. Filter by type, result, subscriber, node and time, and open one subscriber's timeline. Retention (days, megabytes) is set on the page; the default keeps 90 days and at most 512 MB.

### Logs

One node's journal (the gateway daemon `easyagw` and its management API), tailed or followed.

## Configuration

### Gateway Settings

The daemon's live settings:

- the log level
- DHCP option 120 (the P-CSCF for phones on the gateway's own access network)
- on a kit with the typed live API, the S2a echo timers (a change restarts the daemon)

The read-only list below them shows which of the daemon's keys belong to the site file, and the setting that owns each.

Every change follows one flow. **Review** sends it to each node, which answers its validation, a diff with the secrets masked, and what needs a restart. **Apply** changes the standby first, then the active node, with the plan each node made. A node whose file changed meanwhile refuses, and the review says why.

### Access Mode

The three modes explained, the gateway's default (`ACCESS_MODE`, saved and applied on both nodes), and the mode of each access point group and each SSID with the mode that results.

### SSIDs And Policy

The SSID table, where `*` matches every SSID no other entry names. Each SSID has:

- its APN
- its Wi-Fi mode: **Internet Via ePDG** gives internet on the Wi-Fi and Wi-Fi Calling through the ePDG; **Native IMS** gives the IMS APN over S2a
- its VLAN (VLAN mode)
- its access mode
- its APN-AMBR

### AP Secrets

The access point groups the gateway accepts RADIUS from (an address or a subnet each), with their shared secrets and access modes.

- Secrets are never shown. **Reveal** asks EasyManager for one, and the reveal is audited.
- An empty secret in an edit keeps the current one.
- A new group needs a secret.

### RadSec

RADIUS over TLS for access points that support it. RadSec is per node:

- the server certificate, with its subject, names, expiry and SHA-256 fingerprint
- the client CAs it trusts
- stage a new certificate (issue or upload), drop it, or activate it

The listen address and turning RadSec on are site settings. An alert warns before the certificate expires.

### Tunnels

The Tunnel mode's settings: SoftGRE or EoGRE, the local address and key, the address pool and the MTU. They are site settings, saved and applied on both nodes.

### Passpoint Profiles

One Hotspot 2.0 profile:

- the SSID, operator name, home domains and NAI realms
- the EAP methods and roaming consortium OIs
- the venue, network type and address types

It is written out for:

- **UniFi**: the RADIUS profile and Wi-Fi settings, field by field
- **Cisco Catalyst 9800**: the configuration lines
- **hostapd**: the configuration lines
- **iOS**: a `.mobileconfig` file
- **Android**: an `x-wifi-config` file

Each phone profile is also a QR code and a 15-minute download link. EasyManager keeps the profile and copies it to each node.

### Managed Files, Site Settings, Certificates

The same pages as the ePDG's:

- **Managed Files**: the files the kit wrote, with hand edits and kept versions.
- **Site Settings**: the kit's `site.env`, saved, applied and confirmed; a network change reverts unless kept.
- **Certificates**: the management API's own certificate, rotated through EasyManager's pin roll so EasyManager keeps trusting the node.

## System

- **Services**: the kit's units on one node: start, stop, restart.
- **Backups**: an encrypted full backup of one node, downloaded or restored. The gateway's nodes are also parts `agw-a` and `agw-b` of the cluster backup (see [Backup and Restore](/docs/operations/backup-restore)).
- **High Availability**: the cluster diagram every page shares, each node's HA state with Make Active and Maintenance, and **Pair The Nodes** for two single nodes.
- **Upgrade**: the kit by Git ref (and the commit it must be). It upgrades the standby first, then switches over, then upgrades the other node, then checks that STa is open. **Rollback** returns both nodes to the build kept before.

## Operating System

The ePDG's operating system pages (host name and time, updates and power, storage, SSH access, firewall, management network, log destinations), shown once the gateway kit serves the operating system API. Until then the pages say so.

## Related

### STa (ePDG AAA Settings)

The ePDG's AAA Settings page lists the gateway nodes as STa peers, with each node's STa state.

### TWAG (Packet Core)

The core's trusted Wi-Fi section:

- whether it is on
- the S2a sources it accepts
- the Wi-Fi DNN
- which gateway addresses are missing

**Add The Gateway Nodes To The Core** runs the core's plan preview and deploy for exactly that change.

## Alerts

The Wi-Fi gateway adds these rules to [Alerts](/docs/operations/alerts):

- **STa down**: the active node's STa to the AAA is not open.
- **S2a unreachable**: the GTP echo to the core is unhealthy.
- **Authentication failure rate**: over the last 15 minutes, above the threshold (50% by default, at least 5 attempts).
- **No access point traffic**: no RADIUS request for longer than the threshold (60 minutes by default).
- **RadSec certificate expiry**: fewer days left than the threshold (30 by default).

A pair that is degraded or has no standby raises the same node and pair alerts as every other pair.

## Best Practices

- Start with **Authentication Only**: it needs nothing from the switches, and the access points keep their own network.
- Give every access point group its own secret, and prefer RadSec where the access points support it.
- Keep the `*` SSID last as the catch-all, and name the Passpoint SSID explicitly.
- Upgrade from the Upgrade page, never node by node: the order keeps one node serving.

## See Also

- [Ownership](/docs/cluster/ownership)
- [The Console](/docs/cluster/console)
- [Backup and Restore](/docs/operations/backup-restore)
- [Upgrades](/docs/operations/upgrades)
- [Alerts](/docs/operations/alerts)

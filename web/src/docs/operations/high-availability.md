---
title: High availability
summary: Running EasyManager as an active/standby pair, adding the second node, Make Active, maintenance mode, what the standby serves and how the products follow a switchover.
order: 6
routes: [/system]
tags: [high availability, HA, pair, cluster mode, second node, join code, standby, switchover, make active, maintenance, failover, service address, install.sh --join]
---

EasyManager can run as an **active/standby pair**, like the packet core, EasyIMS, the ePDG and EasyDNS. The standby takes over by itself when the active node stops, and you can switch over on purpose to upgrade one node at a time. EasyManager is never in the cluster's data path, so a failover changes where you sign in and which node polls the cluster, not the traffic.

Open it at [System > High Availability](/system?tab=ha).

## The pair

- Node A and node B, one **active** (green) and one **standby** (blue).
- The **service /32** floats: only the active node holds and announces it. Each node keeps its own management address, transit address (its OSPF router ID) and own loopback /32.
- A WireGuard **pair link** (`ha0`) carries heartbeats and replication. MariaDB is replicated from the active node, so users, tokens, the adopted cluster and the audit log are on the standby already.
- The standby's web UI and API answer only `/healthz`, the pair's status and a standby page that points to the active node.

> [!NOTE]
> There is no fencing and nothing reaches a hypervisor. A pair avoids two active nodes with the OSPF view (a node is active only while it is attached to the upstream router and no other router announces the service /32), route costs, an egress guard and watchdogs.

## Add the second node

1. Install the new node with the same release: `sudo ./install.sh --join`. It prints a one-time **join code** (15 minutes, works once).
2. On the running node, under Add Second Node, enter the new node's management address, the code, both nodes' loopbacks, the new node's transit address and the upstream router's ID, then press **Check** and **Add Second Node**.
3. Follow the steps. The running node keeps serving; its transit link and OSPF restart once and MariaDB restarts once, each for a few seconds.

The same is `POST /api/v1/ha/pair` (see the [API reference](/docs/api)). The L3 network ([the L3 network](/docs/operations/network)) must be set up first.

## Make Active and maintenance

**Make Active** hands over to the standby (`POST /api/v1/ha/switchover`, audited). It is refused, with the reason, while the standby is not seeded, not caught up, not attached to the upstream router, or the pair is in **maintenance mode**. In maintenance mode neither node takes over on its own: use it while you upgrade one node (standby first, then switch over, then the other).

## What the products see

The owner record lists both nodes with their certificate pins, the service /32 as EasyManager's address and every address the owner token may be used from. After a switchover the new active node sends it again.

## Leaving the pair

**Leave the Pair** turns a node back into a single node and keeps its data. Power the other node off first: two single nodes would both announce the service /32. On the standby, the API does it with an API token that holds `system.write` as the bearer token and the body `{"confirm":"LEAVE"}`; no sign-in is needed there.

**Re-seed** (`POST /api/v1/ha/reseed`, `system.write`) rebuilds the standby's data from the active node: the standby archives its data first, and cannot take over until it is seeded again.

**A standby core, IMS or DNS node.** The console's page for a standby node of a product pair shows what the node serves to its owner: status, services (restart only), time and host name, certificate, and a reboot. EasyManager calls that scope with the product's owner token.

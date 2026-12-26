# High availability: EasyManager as a pair

EasyManager can run as an active/standby pair of two nodes, the same way the packet core, EasyIMS, the ePDG and EasyDNS do. The pair is for the day you do not want one VM to be the only place the cluster is managed from: the standby takes over by itself when the active node stops, and you can switch over on purpose, for example to upgrade one node at a time. A single node stays a fully supported setup; nothing here is needed for it.

EasyManager is never in the cluster's data path, so a failover of the pair does not touch calls or sessions. What a failover changes is where you sign in, and which node polls the cluster and holds the owner tokens.

Everything below is an API call as well as a button. Nothing needs SSH to a node except installing it.

## What the pair is

| Part | How it works |
|---|---|
| Roles | Node A and node B. One is **active**, the other **standby**. The roles come from the same controller as the other products (EasyCore-HA): heartbeats over the pair link and management, and each node's OSPF database. |
| Service /32 | The one address that floats. Only the active node puts it on `svc0` and announces it into OSPF; the standby announces nothing. The products and the diagram see EasyManager at this /32. |
| Own addresses | Each node keeps its own management address, its own transit address (its OSPF router ID) and its own loopback /32. There is no shared management address. |
| Pair link | A WireGuard tunnel (`ha0`, link addresses `169.254.59.1` and `.2` by default) between the nodes. Heartbeats, replication and the peer's certificate pin use it. It is never announced. |
| Data | MariaDB on each node, replicated (GTID) from the active node to the standby. Users, roles, API tokens, the adopted cluster, owner tokens and the audit log are all in it, so the standby has them when it takes over. |
| Secrets | The key-encryption key is the same on both nodes (sealed on each host with `systemd-creds`), so the replicated secrets open on either. |
| The standby's web UI and API | They answer only what needs no database write: `/healthz`, the pair's role and status, and a standby page that points to the active node. Every other call answers `503 ha.standby`. |

### Fencing

There is **no fencing**: nothing in the pair reaches a hypervisor or a power switch to turn the other node off. A pair avoids two active nodes with these rules instead, the same as the other products:

- a node is active only while its OSPF database shows it attached to the upstream router and no router outside the pair announcing the service /32;
- the standby's floating /32 costs 65535 and the active node's costs 60000 minus its term, so the routers always prefer the node with the newer term;
- an egress guard on a node that is not active drops traffic from the service /32;
- the controller feeds a systemd watchdog and the kernel softdog: a node whose controller hangs reboots within 45 seconds;
- a node that boots is never active until the controller promotes it (the active marker lives under `/run`).

If both nodes are cut off from each other and from the routers at once, neither takes over, and the active node stops serving when it loses its upstream router: the pair prefers no service to two services.

## Adding the second node

You need: the L3 network on the first node (System > Network), a second VM on the same transit network, and for each node a management address, a transit address and an own loopback /32 (not the service /32). The examples use the documentation ranges.

| Node | Management | Transit (router ID) | Loopback | Pair link |
|---|---|---|---|---|
| A (running) | `192.0.2.20` | `198.51.100.2` | `203.0.113.31` | `169.254.59.1` |
| B (new) | `192.0.2.21` | `198.51.100.3` | `203.0.113.32` | `169.254.59.2` |
| Service /32 (floats) | | | `203.0.113.30` | |

1. **Install the new node** with the same release as the running one:

   ```sh
   sudo ./install.sh --join
   ```

   The new node needs no L3 options: its network comes from the active node with the pair. The installer prints a one-time **join code** (valid 15 minutes, works once; five wrong proofs burn it) and the node's certificate fingerprint. Make another with `runuser -u easymanager -- easymanagerctl ha join-code`, or in its web UI under System > High Availability > Use This Node as the Second Node.

2. **On the running node**, open System > High Availability > **Add Second Node** and enter the new node's management address, the join code, both nodes' loopbacks, the new node's transit address and the upstream router's ID (the form suggests the OSPF neighbour that is Full). Press **Check**: it proves the code and the version, and that this node's OSPF view reaches the upstream router and no router outside the pair announces the service /32. Then **Add Second Node**.

   The same from the API:

   ```sh
   curl -sk -X POST https://192.0.2.20:8443/api/v1/ha/pair \
     -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
     -d '{"peer_address":"192.0.2.21","code":"ABCDE-FGHIJ-KLMNO-PQRST",
          "own_loopback":"203.0.113.31","peer_transit":"198.51.100.3",
          "peer_loopback":"203.0.113.32","upstream_rid":"198.51.100.1"}'
   ```

3. **Follow the progress** on the page (or `GET /api/v1/ha/status`, `progress`). The steps, in order: check both nodes and the routers; identity, keys and host settings; the service /32 written under `/run`; the network for the pair; MariaDB for replication; the controller resumes as active; the sealed bundle goes to the new node; the new node joins and is seeded.

What is interrupted on the running node, and for how long:

- the transit link and OSPF restart once (a few seconds of lost routes); the service /32 stays on the node throughout, because it is written to `/run` before it leaves the persistent file;
- MariaDB restarts once to switch on its binary log (a few seconds; the web UI retries).

The join code never leaves a node: the new node proves it knows it (HMAC over nonces, its certificate fingerprint and its pair-link key), and the running node seals the pair's secrets (pair key, key-encryption key, database passwords, the new node's network) under a key derived from it. A run that stops part-way is safe to run again: every step finds what is done and goes on.

## Switchover and maintenance

**Make Active** on the active node's page (`POST /api/v1/ha/switchover`, permission `cluster.control`, audited) hands over to the standby: the active node stops serving, the standby takes the service /32 and the data, caught up first. The controller refuses it, and says why, while the standby is not seeded, not caught up, not attached to the upstream router, or the pair is in **maintenance mode**.

**Maintenance mode** (`POST /api/v1/ha/maintenance`) stops both nodes from taking over on their own. Use it while you work on one node.

After a switchover your browser session continues on the new active node: sessions are in the replicated database. The standby page refreshes by itself and shows the app again when the node becomes active.

## What the products see

EasyManager owns the products through tokens it holds in its database. In a pair the owner record lists both nodes with their certificate pins (the standby's pin is read over the pair link, so a renewed certificate follows), the service /32 as EasyManager's address, and every address the token may be used from: both management addresses, both transit addresses, both loopbacks and the service /32. The active node re-sends the record after a switchover.

## Upgrading

Upgrade one node at a time, with the pair in maintenance mode, the standby first:

1. Turn maintenance mode on.
2. Run the installer on the standby. It restarts the standby's API; the controller keeps running the version it started with.
3. Restart the controller on the standby: `systemctl restart easymanager-ha`.
4. Make Active (switchover) to the upgraded node.
5. Repeat on the other node, then turn maintenance mode off.

The installer never restarts the controller of a node that is part of a pair by itself.

## Leaving the pair

`POST /api/v1/ha/leave` (`LEAVE` typed in the page) turns a node back into a single node: it keeps its data, the controller stops and the identity and keys are removed, and the network is rendered for one node (the service /32 back in `svc0`'s own file). Power the other node off first; two single nodes would both announce the service /32 (the page refuses while the other node is still heard, unless forced).

On a standby node the same call takes an API token (a service account with `system.write`) as the bearer token, with the body `{"confirm":"LEAVE"}` (and `"force": true` when the other node is still heard): the standby has no sessions, so no sign-in and no CSRF token are needed. The token is checked against the standby's read-only replica without recording its use; the attempt is audited to the journal and the audit spool, which the API imports once the node can write its database again.

## Re-seeding the standby

`POST /api/v1/ha/reseed` (`system.write`) asks the controller to rebuild the standby's database from the active node: the standby archives its data first, then the active node seeds it again. The standby cannot take over until it is seeded again. Answers 409 `ha.reseed_refused` with the controller's reason when it does not accept (no standby, not attached). Audited as `ha.reseed`.

## A standby node of a product pair

A standby core, EasyIMS or EasyDNS node serves no pages and no sessions, but it answers a defined scope of its API to its owner token (status, services and their logs with restart only, time, host name, reboot, TLS). EasyManager forwards that scope as `/api/v1/standby/{core|ims|dns}/{a|b}/api/v1/...` (reads need `cluster.read`, writes `cluster.control`; audited as `standby.call`), and the console's page for a standby node shows it. See the product's high-availability guide for the scope list.

## Failure behaviour

| Situation | What happens |
|---|---|
| The active node stops or loses its upstream router | The standby, if it is seeded, caught up and attached, becomes active after the peer-lost time and takes the service /32. |
| The standby stops | Nothing changes for the cluster; the active node reports the peer as lost. |
| The pair link fails | Heartbeats continue over management; the replication waits. |
| Both nodes lose each other and the routers | Neither takes over. |
| A node boots | It starts as standby, never active, and resumes its role from the controller. |

## Files and units

| What | Where |
|---|---|
| Node identity | `/etc/easymanager/node.yaml` |
| Pair key, database passwords | `/etc/easymanager/ha/` (root only) |
| WireGuard key | `/etc/systemd/network/easymanager-ha0.key` |
| Controller | `easymanager-ha.service` (`easymanagerctl ha run`) |
| Request helper | `easymanager-ha-request.path` / `.service` (`easymanagerctl ha process`) |
| Request and progress | `/var/lib/easymanager/ha/request.json`, `progress.json` |
| Peer's certificate pin | `/var/lib/easymanager/ha/peer.pin` |

The console tool offers the same actions: `easymanagerctl ha status|switchover|maintenance on|off|leave|join-code`.

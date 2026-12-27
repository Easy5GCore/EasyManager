---
title: Make Active and alerts
summary: Switching any pair over from EasyManager, how it reaches the packet core's active node, the second node's certificate, and the Alerts page.
order: 3
routes: [/alerts]
tags: [Make Active, switchover, failover, cluster.control, ha.write, 503, standby, core node, certificate, pin, alerts, severity, audit]
---

EasyManager switches the cluster's pairs over and watches the result:

- the **packet core** and **EasyIMS** through the packet core;
- the **ePDG** through the active ePDG node's own management API when EasyManager owns it, otherwise through the packet core, which holds the ePDG's switchover key;
- **EasyDNS** through the packet core while the core owns it. Once EasyManager owns EasyDNS it switches it itself with its owner token (the same Make Active and `POST /api/v1/cluster/switchover`); the core, as EasyDNS's delegate, may still switch it, so Make Active works from every host's diagram;
- **EasyManager's own pair** with its own controller ([High availability](/docs/operations/high-availability)).

## Make Active

On the [Cluster](/cluster) page every standby node has a **Make Active** button in the diagram (needs `cluster.control`; the admin and operator roles have it). Pressing it opens a question that names the pair and the node, says what the switchover does to the pair's users, and asks you to confirm. Only then does EasyManager send it:

1. EasyManager calls the core's `POST /api/v1/ha/cluster/switchover` with `{pair, node}`, using the stored token and the pinned certificate (for an owned ePDG: the active node's switchover). The token needs `ha.write` on the core: the owner token has it, a read-only adoption token does not.
2. The pair checks the target: it must be the standby, heard, eligible and caught up. If it refuses, the dialog shows the pair's reason and nothing changed.
3. When the core accepts, the dialog follows the pair: EasyManager reads the core every 2 seconds and the dialog turns **done** when the node reports active. If it has not after 90 seconds the dialog says so and the diagram keeps showing the truth.

A request is sent once. EasyManager never repeats a switchover by itself: **Try Again** is yours to press.

Every call is in the [audit log](/audit) as `cluster.switchover`: who, the pair and node, the core node it went through, and the result.

## The core's two nodes

The core is a pair, and a standby core answers `503` to everything but the cluster view. EasyManager therefore keeps both core nodes' API addresses (taken from the cluster view when it adopts) and:

- reads and switches through the **active** core node;
- moves to the other node when the one in use answers `503` (it is the standby) or does not answer at all;
- for a switchover, asks the other node only when the first answered `503` or could not be reached, so a request that reached a node is never repeated on the other.

**Core Access** on the Cluster page shows both nodes, which one EasyManager reads from, and whether each certificate is pinned. The node you adopted through is pinned at adoption. The other node's certificate is confirmed once, the same way: **Confirm Certificate** connects (nothing else is sent, the token stays here), shows the SHA-256 fingerprint, and **Trust and Pin** stores it. Until then EasyManager sends nothing to that node. This needs `cluster.write`.

## Alerts

The [Alerts](/alerts) page and the Overview list what needs attention, read-only, refreshed with the poller:

- the alerts each pinned core node raises (its HA alerts);
- what the cluster view shows: a pair degraded, down or not readable, a node in fault or not answering, the two nodes of a pair on different versions, a BGP session that is not established;
- EasyManager's own: it cannot read the core.

Each row has a **severity** (critical, warning, info), the **product**, the **node**, **since** when it has stood and **Open**, a link to the product's own page for it. Critical alerts come first.

> [!NOTE]
> EasyManager is the alert engine of the cluster: channels (Telegram, email, webhook, Slack, ntfy), rules, acknowledge and silence are on the [Alerts](/alerts) page. See [Alerts](/docs/operations/alerts).

## See also

- [The cluster view](/docs/cluster/cluster-view)
- [Users, roles and tokens](/docs/operations/users-roles-and-tokens)

## Pairing the ePDG

With both single ePDG nodes owned (node A and node B, each claimed with its owner code, or at birth with `install.sh --owner-preseed`), the ePDG **High Availability** page offers **Pair the Nodes**. You give each node its loopback, its pair link address and the upstream router's ID; EasyManager then runs one job (`POST /api/v1/cluster/pairs/epdg/bootstrap`, needs `cluster.control`) through the nodes' management APIs, in the kit's order: the HA controller on both nodes, the pair key from A to B encrypted to a one-use recipient (EasyManager carries ciphertext only), the pair settings, apply and confirm, init, the HA check, `easycore-ha` started on A and then B, and last the pair's switchover key given to the core. The ePDG serves nothing from the point the single-node stack stops until the pair starts. The job stops at the first failed step and says why; run it again after fixing the cause. A paired node's page also has **Reseed**, **Rekey** and **Leave the Pair**.

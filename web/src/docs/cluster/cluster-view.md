---
title: The cluster view
summary: The Cluster page's live diagram of every pair, EasyManager's own card, the node cards, and the Overview's figures.
order: 2
routes: [/cluster]
tags: [cluster, diagram, HA, pairs, nodes, active, standby, health, versions, live view, poll, Make Active, Overview]
---

The [Cluster](/cluster) page shows the adopted cluster as the packet core reports it, refreshed every 10 seconds (needs `cluster.read`).

## The diagram

The diagram is the same live HA diagram every product draws on its own HA page: the packet core, EasyIMS, the ePDG and EasyDNS, Node A over Node B, each node with its role (active green, standby blue, down red, not known grey), its health, its addresses and version; the floating addresses on the node that holds them; each pair's link, heartbeat and replication; and the core's BGP sessions with the other pairs. Zoom, drag, Fit and Expand work as on the products' pages.

**Make Active** is on every standby of every pair. It asks first, then switches the pair over through the packet core and follows it until the node reports active. See [Make Active and alerts](/docs/cluster/control).

## EasyManager and the nodes

Under the diagram, the **Nodes** list holds EasyManager first, then every node pair by pair. Selecting one opens its card:

- **EasyManager**: this host, one node, not paired: its host name, management address, version, uptime, whether its database answers, whether the last poll of the core worked, and which core node it reads from.
- **A node**: its role and health, host name, product, management, transit and /32 addresses, ha0 link, version, the API address EasyManager stores for it, when it was last heard, and whether the facts come from the core's live view or from the last good poll.

The list's width fits the longest name; drag its edge to resize it, or fold it to a rail.

## The Overview

| Card | Counts |
|---|---|
| **Pairs Healthy** | Pairs whose state is OK, of the pairs in the stack. |
| **Nodes Up** | Nodes whose health is OK in the live view. Without a live view nothing counts as up. |
| **Versions** | Whether both nodes of every pair run the same version; **Versions** lists them per product. |
| **Active Alerts** | Alerts now, by severity; the card opens the [Alerts](/alerts) page. |
| **Live View** | When EasyManager last read the core, or how many polls failed. |

## When the core does not answer

The page says **Core Not Answering** with the number of failed polls, and the cards show what EasyManager stored at the last good poll. EasyManager moves to the core's other node when the one it reads from does not answer or is the standby, once that node's certificate is confirmed (**Core Access** on the Cluster page). Only when neither answers does the view wait.

## See also

- [Adopt a cluster](/docs/cluster/adopt-a-cluster)

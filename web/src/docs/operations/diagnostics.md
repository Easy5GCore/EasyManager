---
title: Diagnostics
summary: Run ping, traceroute, DNS lookups, port checks, dumps, journal reads and packet captures on any node, and collect one support bundle of the whole cluster, by API.
order: 12
routes: [/diagnostics]
tags: [diagnostics, ping, traceroute, dig, tcpdump, capture, journal, support bundle, diag.run, cluster bundle]
---

Troubleshooting needs no shell. Every node (EasyManager, both nodes of the core, EasyIMS and EasyDNS, and the ePDG) serves the same diagnostics API, and EasyManager runs it on any of them. The page is [Diagnostics](/diagnostics) in the sidebar. It needs the `diag.run` permission (admin and operator).

## Run a tool on a node

Pick the node, then a tool: ping, traceroute (or mtr), DNS lookup (dig), TCP or UDP port check, address, link, route, rule and neighbour dumps, listening sockets, a journal read of one of the node's own units, or a packet capture. Every tool runs as a root job on that node with fixed limits: ping at most 20 packets, a capture at most 120 seconds, 200 000 packets or 64 MiB, one capture at a time per node. Arguments are checked and never reach a shell. Journal output and bundles have secrets masked.

A standby node is reached through its standby scope, so a standby can be diagnosed like the active node. A capture holds the traffic it saw: capture as little as you need, download it, then delete it from the node. Every start and download is in the [audit log](/audit).

## The cluster support bundle

One job asks every node for its own support bundle (versions, unit status, recent journals, configuration with secrets masked, HA state, network state, disk use), downloads each and packs them into one tar.gz whose last member is `manifest.json`. A node that is not owned, not reachable or fails is left out; the bundle is then Partial and the manifest says why. The newest five bundles are kept.

## By API

On any node: `GET /api/v1/diag`, `POST /api/v1/diag/{ping,traceroute,dig,port,dump,sockets,journal,capture}`, `GET /api/v1/diag/jobs[/{id}]`, `GET` and `DELETE /api/v1/diag/captures/{id}`, `POST /api/v1/support/bundle`, `GET` and `DELETE /api/v1/support/bundle/{id}`. On another node, put the forwarder in front: `/api/v1/products/core-a/api/v1/...`, `/api/v1/standby/core/b/api/v1/...` or `/api/v1/epdg/a/api/v1/...`. The cluster bundle: `POST /api/v1/diag/cluster-bundle`, `GET /api/v1/diag/cluster-bundles`, `GET` and `DELETE /api/v1/diag/cluster-bundles/{id}`.

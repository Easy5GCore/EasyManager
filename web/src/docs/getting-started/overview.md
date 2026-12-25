---
title: EasyManager overview
summary: What EasyManager is, what it owns in an Easy5GCore cluster, what runs on its host, and where everything is in the web interface.
order: 1
routes: [/]
tags: [overview, introduction, architecture, vCenter, cluster, pairs, nodes, EasyOpen5GS, EasyIMS, EasyCore-ePDG, EasyDNS, easymanager-api, single VM, L3, Easy5GCore]
---

EasyManager is the manager of an Easy5GCore cluster: one place to see and, in later releases, configure and control every system of the stack. Think of it as vCenter for the Easy stack. It runs on a single VM, is never paired, and is never in the cluster's data path: the cluster keeps working while EasyManager is down or being upgraded.

## The cluster it manages

An Easy5GCore cluster is four active/standby pairs, eight hosts in all, routed (L3) by default:

| Pair | Product | What it does |
|---|---|---|
| Packet Core | EasyOpen5GS | The 4G/5G core. It is the cluster's hub: it reads every pair's state and serves the cluster view EasyManager reads. |
| IMS | EasyIMS | Voice and SMS over IMS (VoLTE, VoNR, VoWiFi). |
| ePDG | EasyCore-ePDG | Wi-Fi calling: the untrusted non-3GPP gateway, with its EasyCore-HA controller. |
| DNS | EasyDNS | The cluster's DNS, owned and fed by the core. |

EasyManager is the ninth host, drawn on its own: a single node beside the pairs.

## What this release does

This release **adopts an existing cluster** and shows and controls it live:

- **Adopt** ([/adopt](/adopt)): give EasyManager a core node's address and an API token; it shows the core's certificate for you to confirm, pins it, stores the token encrypted and reads the cluster. Nothing on the cluster changes. See [Adopt a cluster](/docs/cluster/adopt-a-cluster).
- **Cluster** ([/cluster](/cluster)): the same live HA diagram every product shows, with all eight hosts, EasyManager's own card and a card per node, and **Make Active** on every pair. See [The cluster view](/docs/cluster/cluster-view) and [Make Active and alerts](/docs/cluster/control).
- **Alerts** ([/alerts](/alerts)): what the core's nodes raise and what the cluster view shows, read-only.
- **Overview** ([/](/)): pairs healthy, nodes up and versions, this host, the latest jobs.

Deploying a cluster from EasyManager and configuring every system come in later releases.

You don't have to use EasyManager: every product keeps its own web interface and API, and a cluster deployed without EasyManager can be adopted at any time.

## What runs on the host

| Unit | Role |
|---|---|
| `easymanager-api` | The web interface and the REST API (`/api/v1`), sign-in and permissions, the audit log, jobs, live updates and the cluster poller. Runs as the unprivileged user `easymanager`. |
| `mariadb` | EasyManager's database: users, the audit log, jobs and the cluster model. |
| `chrony` | Keeps the host's clock right (sessions, certificates and the audit log need it). |

## The web interface

| Section | Pages |
|---|---|
| Monitoring | **Overview**, **Cluster**, **Jobs** |
| Cluster | **Adopt** |
| System | **System**: the host, the GUI's certificate, the software versions |
| Administration | **Users**, **Service Accounts**, **Audit Log** |

The book icon in the top bar opens this documentation; [the API reference](/docs/api) lists every endpoint.

## See also

- [Install](/docs/getting-started/install)
- [First setup](/docs/getting-started/first-setup)

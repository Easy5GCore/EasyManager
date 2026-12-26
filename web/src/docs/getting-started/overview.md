---
title: EasyManager overview
summary: What EasyManager is, how it owns an Easy5GCore cluster, what runs on its host, and where everything is in the web interface.
order: 1
routes: [/]
tags: [overview, introduction, architecture, vCenter, cluster, pairs, nodes, EasyOpen5GS, EasyIMS, EasyCore-ePDG, EasyDNS, easymanager-api, single VM, pair, ownership, console, L3, Easy5GCore, deployment]
---

EasyManager is the manager of an Easy5GCore cluster: one place to see, configure and control every system of the stack, and the start point of every deployment. Think of it as vCenter for the Easy stack. It runs on one VM by default, or on two as an active/standby pair, and is never in the cluster's data path: the cluster keeps working while EasyManager is down or being upgraded.

## The cluster it manages

An Easy5GCore cluster is four active/standby pairs, eight hosts, routed (L3) by default:

| Pair | Product | What it does |
|---|---|---|
| Packet Core | EasyOpen5GS | The 4G/5G core. It reads every pair's state and serves the cluster view EasyManager reads. |
| IMS | EasyIMS | Voice and SMS over IMS (VoLTE, VoNR, VoWiFi). |
| ePDG | EasyCore-ePDG | Wi-Fi calling: the untrusted non-3GPP gateway, with its EasyCore-HA controller and the kit's management API. |
| DNS | EasyDNS | The cluster's DNS, fed with the zones by the core. |

EasyManager is the ninth host (the tenth with an EasyManager pair), drawn on its own beside the pairs.

## What it does

- **Adopt** ([Adopt and Own](/adopt)): give EasyManager a core node's address and a read-only API token; it shows the core's certificate for you to confirm, pins it, stores the token encrypted and reads the cluster. Nothing on the cluster changes. See [Adopt a cluster](/docs/cluster/adopt-a-cluster).
- **Own**: take ownership of each pair by API: the packet core and IMS with their owner codes, EasyDNS by a transfer from the core, each ePDG node with the code its management API makes. An owned product refuses configuration from anyone else and shows **Managed by EasyManager**. See [Take ownership](/docs/cluster/ownership).
- **Cluster** ([/cluster](/cluster)): the same live HA diagram every product shows, with every host, EasyManager's own card and a card per node, and **Make Active**. See [The cluster view](/docs/cluster/cluster-view) and [Make Active and alerts](/docs/cluster/control).
- **Subsystems**: each product's own pages inside EasyManager, signed in as yourself, and EasyManager's own ePDG pages. See [The single console](/docs/cluster/console).
- **Alerts** ([/alerts](/alerts)): what the core's nodes raise and what the cluster view shows.
- **Its own network and pair** ([System](/system)): EasyManager's routed (L3) network and its second node. See [The L3 network](/docs/operations/network) and [High availability](/docs/operations/high-availability).

In a new deployment EasyManager is installed first and takes ownership last, once the cluster is deployed and verified: the deployment workflows guide in the EasyManager repository gives the order. Creating the cluster's VMs from EasyManager is not built yet. The unified cluster backup (EasyManager > Backups) backs up the whole cluster in one encrypted file.

You don't have to use EasyManager: every product keeps its own web interface and API, and a cluster deployed without EasyManager (the packet core is then its hub) can be adopted at any time.

## What runs on the host

| Unit | Role |
|---|---|
| `easymanager-api` | The web interface and the REST API (`/api/v1`), sign-in and permissions, the audit log, jobs, live updates, the cluster poller and the console proxy. Runs as the unprivileged user `easymanager`. |
| `mariadb` | EasyManager's database: users, the audit log, jobs, the cluster model and the owner records. |
| `chrony` | Keeps the host's clock right (sessions, certificates and the audit log need it). |
| `frr` | OSPF for EasyManager's own L3 network, once it is applied. |
| `easymanager-ha` | The pair's controller, on both nodes of an EasyManager pair. |

## The web interface

| Section | Pages |
|---|---|
| Cluster | **Overview**, **Cluster**, **Alerts**, **Jobs** |
| Subsystems | **Packet Core**, **IMS**, **DNS**, **ePDG**: each product's own menu beside the page |
| EasyManager | **Adopt and Own**, **System** (Host, Network, High Availability, Certificate, About), **Users**, **Service Accounts**, **Audit Log** |

The book icon in the top bar opens this documentation; [the API reference](/docs/api) lists every endpoint.

## See also

- [Install](/docs/getting-started/install)
- [First setup](/docs/getting-started/first-setup)

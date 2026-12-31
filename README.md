<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/logo/easymanager-dark.svg">
  <img src="docs/images/logo/easymanager-light.svg" alt="EasyManager" width="420">
</picture>

**The manager of an Easy5GCore cluster: one web GUI and API to see, configure and control every system of the stack, and the start point of every deployment. Think vCenter for the Easy stack.**

![Ubuntu 26.04](https://img.shields.io/badge/Ubuntu-26.04%20LTS-E95420?logo=ubuntu&logoColor=white)
![Single node or pair](https://img.shields.io/badge/deploy-single%20node%20or%20HA%20pair-2D7FC1)
![L3 routed](https://img.shields.io/badge/cluster-L3%20by%20default-2E8B57)
![Owns every pair](https://img.shields.io/badge/owns-core%2C%20IMS%2C%20DNS%2C%20ePDG-0B7A75)
![Status](https://img.shields.io/badge/status-active%20development-orange)

[Deployment workflows](docs/guides/deployment-workflows.md) ·
[Install](docs/guides/installation.md) ·
[Adopt a cluster](docs/guides/adopt-a-cluster.md) ·
[Ownership](docs/guides/ownership.md) ·
[Dashboards](docs/guides/dashboards.md) ·
[L3 network](docs/guides/network.md) ·
[OS settings](docs/guides/os-settings.md) ·
[Built-in docs](web/src/docs/README.md)

</div>

## What EasyManager is

An Easy5GCore cluster is four active/standby pairs on one routed network: the
[EasyOpen5GS](https://github.com/Easy5GCore/EasyOpen5GS) packet core,
[EasyIMS](https://github.com/Easy5GCore/EasyIMS), the ePDG for Wi-Fi calling
([EasyCore-ePDG](https://github.com/Easy5GCore/EasyCore-ePDG)) and
[EasyDNS](https://github.com/Easy5GCore/EasyDNS). Each product has its own GUI and API; EasyManager is
the one place above them, and the ninth host of the cluster (the tenth with an EasyManager pair).

- **The start point.** A deployment begins with EasyManager and ends with EasyManager owning every
  pair: [Deployment workflows](docs/guides/deployment-workflows.md) gives the order for every setup.
- **It owns the cluster when it is used.** It adopts a running cluster through the core, then takes
  ownership of each pair by API: the core and EasyIMS with their owner codes, EasyDNS by a transfer
  from the core, each ePDG node through the kit's management API. Owned products refuse
  configuration from anyone else and show **Managed by EasyManager**.
- **One console.** Every product's own pages open inside EasyManager (the left column is the
  subsystems, the second column the product's own menu), with live status, Make Active on every pair
  and Grafana.
- **Unified dashboards.** Cluster, Dashboards lists every Grafana dashboard of the packet core, IMS
  and DNS, on every node, found live through each product's Grafana and shown in kiosk mode behind
  EasyManager's own login, with a time range, a search box, a per-node switch and a side-by-side
  Overview.
- **One node or a pair.** A single VM is the default; a second node makes it an active/standby pair
  with the same HA module as the products. It is never in the cluster's data path: the cluster keeps
  running and failing over while EasyManager is down or being upgraded.
- **Optional.** Without EasyManager the cluster runs as before, with the packet core as its hub; you
  can adopt it into EasyManager at any time.
- **The same look as the family.** The sign-in page, theme, sidebar, page layout and the live HA
  diagram are the ones every Easy product uses.

> **Status (December 2026):** under active development, not yet released. This release adopts a
> cluster and owns it: the core, EasyIMS, EasyDNS and both ePDG nodes, the single console, Make Active,
> alerts, its own L3 network and the EasyManager pair. A unified cluster backup is being built.
> Creating the cluster's VMs from EasyManager (Proxmox, VMware) is not built yet: until then the
> cluster is deployed through each product's API, as the deployment workflows describe.

## How EasyManager takes a cluster

1. **Adopt (read-only).** Give EasyManager a core node's management address
   (`https://192.0.2.10:8443`) and a core API token that may read the cluster (`ha.read`). EasyManager
   shows the core's certificate; you compare the SHA-256 fingerprint and confirm it, and it is pinned
   for every later call. EasyManager then reads `GET /api/v1/ha/cluster` every 3 seconds.
2. **Own.** Paste each product's owner code (`POST /api/v1/cluster/own`): the core (`eo5gs-owner1:...`),
   EasyIMS (`eims-owner1:...`), and each ePDG node (`eepdg-owner1:...`). EasyDNS is transferred from
   the core (`POST /api/v1/cluster/own/dns/transfer`). The owner tokens are stored encrypted and never
   shown.

See [Adopt a cluster](docs/guides/adopt-a-cluster.md) and [Ownership](docs/guides/ownership.md).

## Architecture

The HA cluster in L3 with EasyManager, the recommended setup (the same diagrams in every Easy5GCore repository):

| Logical | Physical |
|---|---|
| ![EasyCore HA L3 logical](docs/images/architecture/ha-l3-logical.png) | ![EasyCore HA L3 physical](docs/images/architecture/ha-l3-physical.png) |

The single-node managed cluster: one host per product, all L3, EasyManager owning all four, no failover:

| Logical | Physical |
|---|---|
| ![Single-node managed cluster L3 logical](docs/images/architecture/managed-single-l3-logical.png) | ![Single-node managed cluster L3 physical](docs/images/architecture/managed-single-l3-physical.png) |

The diagrams are drawn from one model in
[EasyOpen5GS docs/diagrams](https://github.com/Easy5GCore/EasyOpen5GS/tree/main/docs/diagrams).

## Quick start

On a fresh **Ubuntu 26.04 LTS (amd64)** VM with at least **4 GB of memory** and **8 GB free on `/`**:

```sh
# On a build machine (Go 1.27+, Node.js 22+), from main
make dist
scp dist/easymanager-*-linux-amd64.tar.gz admin@manager:

# On the VM
tar -xzf easymanager-*-linux-amd64.tar.gz && cd easymanager-*-linux-amd64
sudo ./install.sh                 # --listen ADDRESS, --port PORT, --yes
# or with its own routed (L3) network, as in the cluster:
sudo ./install.sh --l3 --transit-if ens19 --transit 198.51.100.2/24 --gateway 198.51.100.1 --service 203.0.113.30/32
```

The installer sets up MariaDB, chrony and EasyManager, then prints the web GUI's address and a
one-time setup token. Open the address, create the first administrator, then **Adopt and Own**.
Full walkthrough: **[Installation guide](docs/guides/installation.md)**.

## Guides

| Guide | What it covers |
|---|---|
| [Deployment workflows](docs/guides/deployment-workflows.md) | The start point: every supported setup (HA or standalone, L3 or L2, with or without EasyManager), the order of operations, the API calls, the mistakes to avoid, and what the deploy phase will add |
| [Installation](docs/guides/installation.md) | One VM from a base OS to a signed-in EasyManager: requirements, building, installing, the first administrator, the certificate, upgrades, troubleshooting |
| [Unattended install](docs/guides/unattended-install.md) | `install.sh --answers FILE` from cloud-init, and claim at birth: the owner preseed for the nodes EasyManager creates |
| [Adopt a cluster](docs/guides/adopt-a-cluster.md) | Reading an existing cluster: the core token, the certificate check, what is stored, the live view, the API calls, forgetting a cluster |
| [Ownership](docs/guides/ownership.md) | Owning the packet core and EasyIMS (owner codes), EasyDNS (transfer from the core) and each ePDG node (the kit's management API): the claim, EasyManager's record, Open (one-time sign-in), rotating and releasing |
| [Control](docs/guides/control.md) | Make Active on every pair, the core's two nodes, alerts |
| [The L3 network](docs/guides/network.md) | EasyManager's own transit address, service /32 and OSPF |
| [OS settings](docs/guides/os-settings.md) | Host name, time, updates, power, storage, SSH access, firewall and the management NIC of every node, by API |
| [High availability](docs/guides/high-availability.md) | EasyManager as an active/standby pair: adding the second node, switchover, upgrades, leaving |
| [Central logging](docs/guides/central-logging.md) | Every node's log in one place, live: how each node's log arrives (API reads, ePDG syslog on TCP 5514), sources and repair, retention, shipping to your syslog servers, the API and topics |
| [Wi-Fi gateway](docs/guides/wifi-gateway.md) | EasyAGW, the trusted Wi-Fi gateway for Hotspot 2.0: how it works with the AAA and the core, the three access modes, adding and owning it, UniFi, Cisco 9800 and hostapd steps, phone profiles, the pages and the API |
| [The single console](docs/guides/console.md) | Each product's own pages inside EasyManager: the proxy, the one-time sign-in as yourself, the sidebar trees, the ePDG group |
| [Built-in documentation](web/src/docs/README.md) | The manual shipped in the GUI |

## Repository layout

| Path | Contents |
|---|---|
| `cmd/` | The API server (`easymanager-api`) and the local maintenance tool (`easymanagerctl`) |
| `internal/` | Go packages: the fleet (adoption, ownership, certificate pinning, the poller), the console proxy, the shared cluster model, the host network, the pair (HA), auth, audit, jobs, secrets, TLS |
| `migrations/` | MariaDB schema |
| `web/` | The React GUI and the built-in documentation (`web/src/docs`) |
| `packaging/` | The installer, the systemd unit and the default configuration |
| `api/openapi.json` | The REST API description (also served by the GUI) |
| `docs/` | The guides (`docs/guides`) and images |

## Development

```sh
make build        # web UI (web/dist) + bin/easymanager-api + bin/easymanagerctl
make test         # go test ./...
make vet          # go vet ./...
make dist         # dist/easymanager-<version>-linux-amd64.tar.gz
make openapi      # regenerate api/openapi.json and web/src/api/schema.d.ts
cd web && npm ci && npm run lint && npm run build && npm test   # GUI only
```

Go tests that need a database start a private `mariadbd` on a Unix socket (`internal/testdb`).

## Related projects

- [EasyOpen5GS](https://github.com/Easy5GCore/EasyOpen5GS): the packet core (the cluster's hub when there is no EasyManager).
- [EasyIMS](https://github.com/Easy5GCore/EasyIMS): the IMS.
- [EasyCore-ePDG](https://github.com/Easy5GCore/EasyCore-ePDG): the ePDG and AAA for Wi-Fi calling.
- [EasyDNS](https://github.com/Easy5GCore/EasyDNS): the cluster's DNS.
- [EasyCore-HA](https://github.com/Easy5GCore/EasyCore-HA): the shared HA module EasyManager's pair uses.
- [Easy5GCore-Skill](https://github.com/Easy5GCore/Easy5GCore-Skill): the Claude Code skill that deploys the cluster by these workflows.

## Contributing

Work on feature branches and open pull requests into `main`. Use short commit messages of the form
`Area: summary`.

## Licence

This repository does not yet carry a licence file; one will be added before the first release.

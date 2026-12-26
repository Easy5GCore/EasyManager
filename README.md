<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/logo/easymanager-dark.svg">
  <img src="docs/images/logo/easymanager-light.svg" alt="EasyManager" width="420">
</picture>

**The manager of an Easy5GCore cluster: one web GUI and API to see, and in later releases configure, control and deploy, every system of the stack. Think vCenter for the Easy stack.**

![Ubuntu 26.04](https://img.shields.io/badge/Ubuntu-26.04%20LTS-E95420?logo=ubuntu&logoColor=white)
![Single VM](https://img.shields.io/badge/deploy-single%20VM-2D7FC1)
![L3 routed](https://img.shields.io/badge/cluster-L3%20by%20default-2E8B57)
![Read-only adoption](https://img.shields.io/badge/P1-read--only%20adoption-0B7A75)
![Status](https://img.shields.io/badge/status-active%20development-orange)

[Install](docs/guides/installation.md) ·
[Adopt a cluster](docs/guides/adopt-a-cluster.md) ·
[L3 network](docs/guides/network.md) ·
[Built-in docs](web/src/docs/README.md)

</div>

## What EasyManager is

An Easy5GCore cluster is four active/standby pairs on one routed network: the
[EasyOpen5GS](https://github.com/Easy5GCore/EasyOpen5GS) packet core,
[EasyIMS](https://github.com/Easy5GCore/EasyIMS), the ePDG for Wi-Fi calling
([EasyCore-ePDG](https://github.com/Easy5GCore/EasyCore-ePDG)) and
[EasyDNS](https://github.com/Easy5GCore/EasyDNS). Each product has its own GUI and API; EasyManager is
the one place above them.

- **One VM, never paired.** EasyManager is not in the cluster's data path: the cluster keeps running
  while it is down or being upgraded.
- **Optional.** You can deploy and run the cluster without it, and adopt the cluster into
  EasyManager at any time.
- **The same look as the family.** The sign-in page, theme, sidebar, page layout and the live HA
  diagram are the ones every Easy product uses.

> **Status (December 2026):** under active development, not yet released. This release adopts an
> existing cluster, shows it live and controls it: Overview, Cluster (the shared HA diagram with all
> eight hosts, EasyManager's own card, a card per node and **Make Active** on every pair), Alerts,
> Adopt, Jobs, and the administration pages. Deploying and configuring come in later releases. See
> [Control](docs/guides/control.md).

## How adoption works

1. Give EasyManager a core node's management address (`https://192.0.2.10:8443`) and an API token of
   the core that may read the cluster (`ha.read`).
2. EasyManager connects, shows the core's certificate and sends nothing else. You compare the
   SHA-256 fingerprint and confirm it; it is pinned for every later call.
3. EasyManager reads `GET /api/v1/ha/cluster`, stores the cluster with its pairs and nodes, stores the
   token encrypted, and polls the core every 10 seconds. It only sends `GET` requests.

See [Adopt a cluster](docs/guides/adopt-a-cluster.md). To let EasyManager configure and open the core and EasyIMS too, take ownership with their owner codes: [Ownership](docs/guides/ownership.md).

## Quick start

On a fresh **Ubuntu 26.04 LTS (amd64)** VM with at least **4 GB of memory** and **8 GB free on `/`**:

```sh
# On a build machine (Go 1.27+, Node.js 22+)
make dist
scp dist/easymanager-*-linux-amd64.tar.gz admin@manager:

# On the VM
tar -xzf easymanager-*-linux-amd64.tar.gz && cd easymanager-*-linux-amd64
sudo ./install.sh                 # --listen ADDRESS, --port PORT, --yes
```

The installer sets up MariaDB, chrony and EasyManager, then prints the web GUI's address and a
one-time setup token. Open the address, create the first administrator, then **Cluster > Adopt**.
Full walkthrough: **[Installation guide](docs/guides/installation.md)**.

## Guides

| Guide | What it covers |
|---|---|
| [Installation](docs/guides/installation.md) | One VM from a base OS to a signed-in EasyManager: requirements, building, installing, the first administrator, the certificate, upgrades, troubleshooting |
| [Adopt a cluster](docs/guides/adopt-a-cluster.md) | Reading an existing cluster: the core token, the certificate check, what is stored, the live view, the API calls, forgetting a cluster |
| [Ownership](docs/guides/ownership.md) | Taking the packet core and EasyIMS with their owner codes: the claim, EasyManager's record, Open (one-time sign-in), rotating and releasing |
| [The single console](docs/guides/console.md) | Each product's own pages inside EasyManager: the proxy, the one-time sign-in as yourself, the sidebar trees, the ePDG group |
| [Built-in documentation](web/src/docs/README.md) | The manual shipped in the GUI |

## Repository layout

| Path | Contents |
|---|---|
| `cmd/` | The API server (`easymanager-api`) and the local maintenance tool (`easymanagerctl`) |
| `internal/` | Go packages: the fleet (adoption, certificate pinning, the poller), the shared cluster model, auth, audit, jobs, secrets, TLS |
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

- [EasyOpen5GS](https://github.com/Easy5GCore/EasyOpen5GS): the packet core, the cluster's hub.
- [EasyIMS](https://github.com/Easy5GCore/EasyIMS): the IMS.
- [EasyCore-ePDG](https://github.com/Easy5GCore/EasyCore-ePDG): the ePDG and AAA for Wi-Fi calling.
- [EasyDNS](https://github.com/Easy5GCore/EasyDNS): the cluster's DNS.

## Contributing

Work on feature branches and open pull requests into `main`. Use short commit messages of the form
`Area: summary`.

## Licence

This repository does not yet carry a licence file; one will be added before the first release.

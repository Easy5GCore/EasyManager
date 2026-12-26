# Deployment workflows

This guide is the start point for deploying Easy5GCore and the top source of truth for the order of operations.
Every Easy5GCore repository links here. It says which setups are supported, the order of operations for each one,
why that order, and the mistakes to avoid. The product guides hold the detail of each step; the
[Easy5GCore-Skill](https://github.com/Easy5GCore/Easy5GCore-Skill) follows this guide step by step.

The examples use documentation addresses (RFC 5737) and the service plan of the reference architecture: one /24 per
product, handed out from `.30`. They are examples: use your own.

## The rule: API first, SSH only where no API exists

Everything is deployed and configured through APIs:

| What | Through |
|---|---|
| Virtual machines | The hypervisor's API: the Proxmox VE API (API token) or the vSphere API (vCenter or ESXi) |
| EasyManager | Its own API: first administrator, tokens, its network, its pair, adoption, ownership, Make Active, the ePDG nodes |
| The packet core, EasyIMS, EasyDNS | Each product's own API (`https://<management>:8443/api/v1`, OpenAPI in each repository's `api/openapi.json`) |
| The ePDG nodes | The kit's management API, `easycore-epdg-api` (HTTPS 8443 on the management address), once it is installed |

The goal: once EasyManager runs, nothing on any node needs a shell. A few steps have no product API yet. They run
on the host **through the hypervisor's API**, with the QEMU guest agent (Proxmox `POST /nodes/{node}/qemu/{vmid}/agent/exec`,
the skill's `proxmox.sh guest-exec`) or vSphere guest operations, which run a command in the VM as root without SSH.
Each such step is marked **Guest agent** below; it is a gap in the product APIs to close.

| Step | Why there is no product API today | Path today |
|---|---|---|
| Each product's first install (`install.sh`) | No product runs yet | Guest agent: the VM downloads the tarball over HTTPS from a place it can reach (a release asset, or the operator's machine serving its `make dist` output on the management network), checks its SHA-256, runs `install.sh` |
| Upgrading the core, EasyIMS, EasyDNS, the ePDG or EasyManager | `POST /api/v1/releases` (a verified release or ePDG bundle), then `POST /api/v1/cluster/upgrade {product, release, confirm}`: standby first, Make Active, the other node; EasyManager's own node through the root helper. See [Upgrades](upgrades.md). | None: no node needs internet or a shell |
| The ePDG kit's first install (`network.sh`, `install.sh`, optionally `--owner-preseed`) | No node runs yet; `easycore-epdg-api` is installed by `install.sh`. The pairing is an API now: `POST /api/v1/cluster/pairs/epdg/bootstrap` | Guest agent for the install only; `install.sh --owner-preseed` makes the node's owner claim at birth, so nothing runs on it afterwards |
| The ePDG's switchover key for the core | `GET /api/v1/ha/switchover-key` on an ePDG node (owner only, audited); the bootstrap hands it to the core with `PUT /api/v1/ha/cluster/epdg/switchover-key` | None |
| An ePDG node's owner code (`easycore-epdg-api owner-code --json`) | By design it is made on the node only (as root over the node's root socket, or `POST /api/v1/owner/code` from the node itself); with `install.sh --owner-preseed` there is no code to carry | Guest agent, output to a mode-600 file, or the preseed at install time |

**SSH: unavoidable today** is left for two cases:

- **Installing the guest agent itself on Proxmox.** Proxmox's built-in cloud-init sets the user, the SSH key and the
  address but installs no package, and the Ubuntu cloud image has no `qemu-guest-agent`. One SSH command at first boot
  installs it; everything after that goes through the API. The API-only alternative, a NoCloud seed ISO uploaded
  through the Proxmox storage API (`POST /nodes/{node}/storage/{storage}/upload`, content `iso`) that installs the agent,
  is not in the skill's scripts yet. On VMware, guest operations use `open-vm-tools`, which the cloud-init user data
  in `guestinfo` can install.
- **Bare metal or a hypervisor without an API**: there is no guest agent, so the steps above run over SSH.

## The setups at a glance

| Setup | Status | Hosts | Use it when |
|---|---|---|---|
| **HA cluster, L3, with EasyManager** | **Primary, recommended** | 9: four pairs (core, EasyIMS, ePDG, EasyDNS) and EasyManager; 10 with an EasyManager pair | Any production or lab deployment with a router that runs OSPF |
| **Single-node managed cluster, L3** | Supported | 5: one core, one EasyIMS, one EasyDNS, one ePDG, and EasyManager owning all four | A small site that wants one console and the same API-driven operation, without failover. Any host can be paired later. |
| HA cluster, L3, without EasyManager | Supported (the older model) | 8 | You do not want a manager VM. The core is the hub. You can adopt the cluster into EasyManager later. |
| HA cluster, L2 | **Not supported** | | Every pair refuses an L2 plan: a pair decides who is active from the routers' OSPF view, and its floating addresses are /32s announced into OSPF. Use L3, or standalone L2. |
| Standalone, L3, without EasyManager | Secondary | 3 or 4 (core, EasyIMS, ePDG, optionally EasyDNS) | A small site without a manager VM: each host can be paired, and the cluster adopted, later |
| Standalone, L2 | Secondary | 3 or 4, plus an optional EasyManager | A single LAN that cannot route /32s. Less exercised than L3. The ePDG kit's host network is L3 only, and Wi-Fi calling in L2 is not verified. |

Diagrams: [the HA cluster in L3](../images/architecture/ha-l3-logical.png) ([physical](../images/architecture/ha-l3-physical.png))
and [the single-node managed cluster](../images/architecture/managed-single-l3-logical.png)
([physical](../images/architecture/managed-single-l3-physical.png)).

EasyManager runs as one node (the default) or as an active/standby pair. It is never in the cluster's data path:
the products serve traffic and fail over by themselves while EasyManager is down. See
[High availability](high-availability.md).

## Who owns what

**With EasyManager**, EasyManager owns every pair directly, through each product's owner API. An owned product
refuses configuration writes from anyone but its owner (`409 managed_by_easymanager`), and its pages show
**Managed by EasyManager**. Subscribers, local users, alert acknowledgement, maintenance mode, diagnostics and
reads are never owned.

| Pair | How EasyManager becomes its owner | Make Active |
|---|---|---|
| Packet core (EasyOpen5GS) | The core's owner code (`POST /api/v1/owner/code` on the core, `eo5gs-owner1:...`), one per pair | Through the core |
| EasyIMS | EasyIMS's owner code (`eims-owner1:...`), one per pair | Through the core |
| EasyDNS | A transfer from the core: the core adopted EasyDNS first and becomes its **delegate** (`core-delegate`), which keeps feeding the zones | `POST /cluster/switchover` for `dns`: EasyManager asks the active EasyDNS node itself with its owner token. The core, as delegate, may switch it too (the one HA operation EasyDNS's delegate scope holds), so Make Active also works from the core's and EasyIMS's diagrams |
| ePDG | Each node's owner code from `easycore-epdg-api` (`eepdg-owner1:...`), one per node; both nodes = **Owned** | The owned active node runs its own switchover; otherwise through the core's switchover key |

**Without EasyManager** the older model applies, and still works unchanged: the packet core is the hub. It owns the
EasyDNS pair (owner codes), feeds it the zones, holds the ePDG's switchover key and switches every pair from its HA
page. EasyIMS and the ePDG configure themselves (their own API; the ePDG kit's scripts on each node). All control
between the products is by API: the core reaches EasyDNS with its owner token, EasyIMS through the link, the ePDG
through its signed switchover call.

## Recommended: the HA cluster in L3, with EasyManager

### 0. Plan

- **Addresses.** One /24 per product for its service /32s (core, EasyIMS, ePDG, EasyDNS, EasyManager), and one /24
  for each node B (its loopback and pair link). Hand out from a start address (`.30` recommended), never `.1`: `.1`
  to `.29` stay with the site. Preview every /32 the plan consumes before anything exists. The skill's `plan.py`
  does this and refuses overlaps and duplicates.
- **The router.** OSPF area 0 on one transit VLAN, broadcast, the router as DR, an MTU that matches the hosts
  (9000; the ePDG runs 3000). It learns every service /32 and never the UE pools. Nothing else: no BGP, no static
  routes to the UE pools.
- **Each host.** Ubuntu 26.04 LTS, two NICs (management, transit), the same interface names on both nodes of a pair.

| Example | Value |
|---|---|
| Management | `198.51.100.0/24` (never advertised) |
| Transit | `192.0.2.0/24`, router `.1` |
| Service /24s | core `10.10.51.0/24`, EasyIMS `10.10.50.0/24`, ePDG `10.10.52.0/24`, EasyDNS `10.10.57.0/24`, EasyManager `10.10.59.0/24` |
| Node B /24s | core `10.10.53.0/24`, EasyIMS `10.10.54.0/24`, ePDG `10.10.55.0/24`, EasyDNS `10.10.58.0/24` |
| UE pools | `10.45.0.0/24` internet, `10.46.0.0/24` ims, `10.47.0.0/24` xcap (never in OSPF) |
| BGP AS numbers | core 65030, EasyIMS 65010, EasyDNS 65020 (the products' defaults; any private AS works) |

### 1. The VMs (hypervisor API)

Create every VM through the hypervisor's API, EasyManager's first: Proxmox `POST /nodes/{node}/qemu` with an Ubuntu
26.04 cloud image and cloud-init (user, SSH key, static management address), a second NIC on the transit VLAN; or
the vSphere API (an OVA import with cloud-init in `guestinfo`). Enable the guest agent (`agent=1` on Proxmox) and,
at first boot, install `qemu-guest-agent` in each VM (**SSH: unavoidable today** on Proxmox, one command; see
[the rule](#the-rule-api-first-ssh-only-where-no-api-exists)). Put node A and node B of a pair on different
hypervisor hosts when you have more than one.

| VM | vCPU | RAM | Disk |
|---|---|---|---|
| `EASYMANAGER-00101` (and `-B` for a pair) | 4 | 4 GB | 32 GB |
| `EASYOPEN5GS-00101`, `-B` | 16 | 16 GB | 64 GB |
| `EASYIMS-00101`, `-B` | 8 | 16 GB | 64 GB |
| `EPDG-00101`, `-B` | 8 | 16 GB | 64 GB |
| `EASYDNS-00101`, `-B` | 4 | 6 GB | 40 GB |

`00101` is the PLMN (MCC 001, MNC 01). A second node is `-B`, never a second PLMN number.

### 2. EasyManager first

1. **Install** with its own L3 network (**Guest agent**: no API before the install):
   `sudo ./install.sh --yes --l3 --transit-if ens19 --transit 192.0.2.51/24 --gateway 192.0.2.1 --service 10.10.59.30/32`.
   It prints the web address and the one-time setup token.
2. **First administrator and a token**: `POST /api/v1/setup/admin {setup_token, username, password}`, sign in,
   `POST /api/v1/tokens {name, permissions}`. Then trust its CA (`GET /api/v1/system/tls/ca.pem`).
3. **Check** that its OSPF adjacency with the router is Full: `GET /api/v1/system/network` (live OSPF state).
4. **Optional, a pair**: install the second VM with `sudo ./install.sh --yes --join` (it prints a join code; or
   `POST /api/v1/ha/join/code` on it), then on the first node `POST /api/v1/ha/pair` with the join code, both
   loopbacks, the new node's transit address and the router's ID. Follow `GET /api/v1/ha/status`.

EasyManager owns nothing yet. Why first:

- It is small and fast, and nothing depends on it, so it cannot break the cluster while the rest is built.
- Its own OSPF adjacency is the first end-to-end test of the transit VLAN, the router's OSPF and the MTU, minutes
  before the long core build. A wrong MTU (stuck in ExStart) or a router that is not the DR shows here first.
- It is where the operator ends up: each pair appears in its live cluster view as soon as the cluster is adopted.

Form the EasyManager pair now, before it holds any owner token, so every product receives the pair's owner record
(both nodes, the floating service /32) at its claim. Adding the second node later also works: the active node
re-sends the record.

### 3. The core pair

On each node: install (**Guest agent**), `sudo ./install.sh --yes --listen <management>`,
then the first administrator (`POST /api/v1/setup/admin`) and an API token. On node A, through its API:

1. SUCI keys first when the SIMs exist already (`POST /api/v1/core/suci/keys/import`).
2. The core plan: `GET /api/v1/core/site`, edit, `PUT /api/v1/core/site` (L3, PLMN, every NF /32 sent explicitly,
   data networks), `POST /api/v1/core/preview`, `POST /api/v1/core/deploy {expect, acknowledge_risks}`, and confirm
   the network change within 180 seconds (`POST /api/v1/network/transactions/{id}/confirm`).
3. The BGP loopback `dummy-bgp`, announced into OSPF, through the network model (`POST /api/v1/network/apply`).
4. Pair node B: `POST /api/v1/ha/pairing/offer` on B, `POST /api/v1/ha/pairing/session` and
   `POST /api/v1/ha/pairing/session/confirm` on A. Check `GET /api/v1/ha/cluster`: the core pair `ok`.

### 4. The EasyDNS pair (through the core)

Install both EasyDNS nodes (**Guest agent**), the first administrator on each, an owner
code on each (`POST /api/v1/owner/code` on EasyDNS). Then one call on the core does the rest:
`POST /api/v1/easydns/adopt {"codes":{"a":"<code A>","b":"<code B>"},"addresses":{...}}` (the L3 addresses; left out
or partial, the job reads what it can and waits for `POST /api/v1/easydns/retry` with the rest). The core claims both servers, gives them their
L3 network, forms the pair, registers itself as their source, sets up the BGP sessions (UE pools only) and the DNS
plan. Then the handover from the core's own BIND: `GET /api/v1/easydns/handover` (preview),
`POST /api/v1/easydns/handover/apply {"confirm": true}`.

The core, not EasyManager, adopts EasyDNS: only the core's adoption builds EasyDNS's network, pair, source and BGP.
EasyManager takes EasyDNS over from the core in step 10.

### 5. The EasyIMS pair

Install both nodes (**Guest agent**). On node A, through its API: the network model
(transit, the service /32s, the BGP loopback, OSPF, BGP to both core loopbacks), the IMS site
(`PUT /api/v1/ims/site`, `POST /api/v1/ims/deploy`), the packet-core profile and Wi-Fi settings; pair node B
(`/api/v1/ha/pairing/*`, as for the core). On the core, the EasyIMS BGP neighbours (four sessions, loopback to
loopback) and the subscriber link (`POST /api/v1/link/pairing-codes` on the core, `POST /api/v1/packet-core/link/pair`
on EasyIMS).

### 6. The ePDG pair

The deploy kit of [EasyCore-ePDG](https://github.com/Easy5GCore/EasyCore-ePDG/blob/main/deploy/README.md) builds the
whole host. Only the first install runs through the **Guest agent**: on each node `/etc/epdg/site.env`, then
`deploy/network.sh`, `deploy/install.sh --owner-preseed` (it installs `easycore-epdg-api`, which claims the node for
EasyManager at birth; give both nodes the same single-node stack settings), and claim both nodes in EasyManager
(`POST /cluster/own`, node `a` and node `b`). The pairing is one EasyManager job:
`POST /api/v1/cluster/pairs/epdg/bootstrap` (the ePDG High Availability page: Pair the Nodes), with each node's
loopback, pair link address and upstream router ID. It follows the kit's order through the nodes' management APIs:
the HA controller is built on both; node B makes a one-use recipient, node A makes the pair key and gives it to B
age-encrypted (EasyManager carries ciphertext only); each site file gets its pair settings; the single-node stack is
stopped; apply and confirm; `pair.sh init`; the HA check; `easycore-ha` is started on A, then B; B becomes a standby
that can take over. The ePDG serves nothing from the stop until the pair starts. The last step gives the core the
switchover key (see Links). The job stops at the first failed step and says why; running it again picks up where the
nodes are. Afterwards the node is managed through `easycore-epdg-api`: its settings (the ePDG, the AAA and the
site file: `PUT /api/v1/settings/{kind}`, then `POST /api/v1/settings/apply` and `/confirm`), services, logs,
backups, certificates, upgrades and switchover, plus Reseed, Rekey and Leave (`/api/v1/ha/reseed`, `/ha/pair/keys`
and `/ha/pair/key` with `rotate`, `/ha/rekey`, `/ha/leave`).

### 7. Links

- The core gets the ePDG's switchover key from the bootstrap job (`PUT /api/v1/ha/cluster/epdg/switchover-key`; the key
  comes from `GET /api/v1/ha/switchover-key` on an ePDG node; `no_core` leaves it out, and a Rekey needs it again). Keep it even with EasyManager: Make Active for the ePDG from the
  core's, EasyIMS's and EasyDNS's diagrams goes through the core.
- The core's VoWiFi settings (in the core plan): the AAA peers, the ePDG address, the ePDG's DNS names.

### 8. Subscribers and SUCI keys

SUCI keys (step 3), then the core's subscribers (`POST /api/v1/subscribers/import`), then EasyIMS's from the core
over the link (`GET /api/v1/packet-core/link/subscribers/preview`, `POST /api/v1/packet-core/link/subscribers/import`;
only subscribers with an MSISDN). Never print keys.

### 9. Verify

Every pair one active, one standby (`GET /ha/role` on each node, no sign-in); `GET /api/v1/ha/cluster` on the core:
every pair `ok`, the eight BGP sessions Established; the core deployed and every NF active; EasyDNS answering on ns1,
ns2 and the floating addresses; EasyIMS `POST /api/v1/packet-core/checks` Ready; the ePDG's listeners on the active
node. Then the radios and phones. One Make Active per pair, and back, while no phone is attached.

### 10. Hand the cluster to EasyManager

All through EasyManager's API (base `https://<EasyManager>:8443/api/v1`) and the products' APIs:

1. **Adopt.** On the core: a service account (`POST /api/v1/service-accounts {"name":"easymanager","roles":["automation-readonly"]}`)
   and a token for it (`POST /api/v1/service-accounts/{id}/tokens` with `allowed_sources` = EasyManager's addresses).
   On EasyManager: `POST /cluster/adopt {core_url, token}` returns the core's certificate; check the fingerprint and
   send the same body with `fingerprint`. `GET /cluster` then reads 4 pairs and 8 nodes.
2. **The core.** `POST /api/v1/owner/code` on the core, then `POST /cluster/own {"product":"core","code":"eo5gs-owner1:..."}`.
   The read-only adoption token is deleted once the owner token reads the cluster; the second core node is pinned
   from the core's own node list.
3. **EasyIMS.** `POST /api/v1/owner/code` on EasyIMS, then `POST /cluster/own {"product":"ims","code":"eims-owner1:..."}`.
4. **EasyDNS.** `POST /cluster/own/dns/transfer` (the core asks EasyDNS for a one-use transfer code; it stays inside
   EasyManager) returns the EasyDNS node's fingerprint; check it, then
   `POST /cluster/own {"product":"dns","fingerprint":"..."}`. The core becomes EasyDNS's delegate.
5. **The ePDG.** Nothing to do: both nodes were claimed in step 6, before the pairing job (it needs them owned).
   A node installed without `--owner-preseed` is claimed with its owner code (`easycore-epdg-api owner-code --json` as
   root, through the **Guest agent**), then `POST /cluster/own {"product":"epdg","node":"a","code":"eepdg-owner1:..."}`.
6. **Check** `GET /cluster`: `ownership[]` is `owned` for `core`, `ims`, `dns` and `epdg`, and `live.ok` is true
   (the skill's `verify.sh --manager` checks both).
   Every product's HA diagram now draws EasyManager.

Why the hand-over comes last: an owned product refuses configuration writes from its own administrators and tokens
(`409 managed_by_easymanager`). The deployment steps before it are plain product API calls, so the cluster never depends
on EasyManager to be built. **After the hand-over the skill and any automation configure through EasyManager**: the
[API forwarder](api-forwarder.md) takes an EasyManager service-account token and forwards
`/api/v1/products/{core|ims|dns}[-a|-b]/api/v1/...` to the product with EasyManager's owner token (the ePDG nodes:
`/api/v1/epdg/{a|b}/...`), audited as `product.call`. Anything that works as a call to a product API before the
hand-over works as a call to the forwarder after it, with the product's own path.

### 11. Day two, through EasyManager

| Task | How |
|---|---|
| Make Active | `POST /cluster/switchover` with the pair (`core`, `ims`, `epdg` or `dns`) and the node (`a` or `b`) at a quiet moment; once EasyManager owns EasyDNS it switches it itself |
| The core's, EasyIMS's and EasyDNS's settings, subscribers, plans, anything their APIs do | `/api/v1/products/{core|ims|dns}[-a|-b]/api/v1/<the product API path>` with a service-account token: reads need `cluster.read`, writes `cluster.control` or `products.write` ([API forwarder](api-forwarder.md)) |
| The ePDG's settings, services, logs, backups, certificates, upgrade | `/api/v1/epdg/a/...` and `/api/v1/epdg/b/...` (the node API path) (reads need `cluster.read`, writes `cluster.control`) |
| EasyManager's own network and pair | `/api/v1/system/network`, `/api/v1/ha/*` |
| The core's, EasyIMS's and EasyDNS's own pages | The single console: each product's pages inside EasyManager ([The single console](console.md)) |
| Product upgrades | Upload the release (`POST /api/v1/releases`), then `POST /api/v1/cluster/upgrade {product, release, confirm: true}` as one job: standby first, Make Active, then the other node; a single node is upgraded in place. The ePDG takes a bundle (`POST /api/v1/epdg/upgrade {release, confirm: true}`) or a git ref (`{ref, expected_commit, confirm: true}`). See [Upgrades](upgrades.md) |
| Backups | The unified cluster backup: `POST /api/v1/backups` makes one encrypted file with every product's own full backup (the ePDG per node) and EasyManager's database; restore with `POST /api/v1/backups/{id}/restore`. See [Backup and restore](backup-restore.md). |

## The single-node managed cluster (L3)

One host per product, every one L3, and EasyManager owning all four by API: the same console, the same ownership
and the same order as the HA cluster, without failover. The address plan is the HA plan's node A half (no node B
/24s, no ha0 links).

| Step | What changes from the HA cluster |
|---|---|
| 0. Plan | One service /24 per product; no node B /24s. `plan.py --mode single --manager-net 10.10.59.0/24`. |
| 1. VMs | Five VMs, no `-B` |
| 2. EasyManager | The same: installed first with `--l3`, first administrator, token. No second node. |
| 3. The core | The core plan and the BGP loopback; no pairing step. Its cluster view lists the core as a **Single Host**. |
| 4. EasyDNS | One EasyDNS: one owner code, `POST /api/v1/easydns/adopt {"codes":{"a":"<code>"}}` (a single core takes one code), then the handover |
| 5. EasyIMS | No pairing step. One eBGP session per peer: core to EasyIMS, core to EasyDNS. |
| 6. The ePDG | The kit without `--ha`: `deploy/network.sh`, `deploy/install.sh` (it starts `easycore-epdg.service` and installs `easycore-epdg-api`); no `pair.sh`, no EasyCore-HA controller (**Guest agent**, as for the pair) |
| 7. Links | No ePDG switchover key (there is nothing to switch) |
| 8, 9 | The same; no Make Active test |
| 10. Hand-over | The same calls: adopt, own the core, own EasyIMS, transfer EasyDNS, own the ePDG's only node (`"node":"a"`). Every ownership row reads **Owned**. |
| 11. Day two | The same, without Make Active. Upgrades and restarts interrupt service: do them in a maintenance window. |

Pairing later: install the second node of any product, pair it through that product's API (the core and EasyIMS:
`/api/v1/ha/pairing/*`; EasyDNS: the core's adoption of the second node; the ePDG: install the second node with
`--owner-preseed` or claim it with its owner code, then `POST /api/v1/cluster/pairs/epdg/bootstrap`, the job of step 6). Plan the node B
/24s at the start if you expect to pair.

## Mistakes the reference lab made, and how to avoid them

| Mistake | What happens | Avoid it |
|---|---|---|
| Claiming a product before its deployment is done | Every configuration write answers `409 managed_by_easymanager` | Hand over in step 10, after the verification |
| Claiming a fresh EasyDNS pair from EasyManager directly | No network, pair, source or BGP: the core's adoption builds those | Adopt EasyDNS from the core (step 4), then transfer it (step 10) |
| Installing from the old `v0.1.0` release tarballs | They predate the HA pairs, EasyDNS and ownership | Build each product from `main` with `make dist` until a newer release exists |
| Not confirming a network change in time | The product reverts it, and the deploy job fails (180 s on the core; 120 s on EasyManager and the ePDG API) | Confirm as soon as the host answers again |
| `systemctl reload frr` | On Ubuntu 26.04 with FRR 10.5 systemd kills FRR two minutes later | Restart FRR at a quiet moment; the products and the kit restart it themselves |
| An MTU mismatch on the transit | OSPF sticks in ExStart | One MTU on the VLAN and the hosts (9000; the ePDG 3000 with `mtu-ignore`) |
| A BGP loopback that is not in OSPF | The BGP session stays Active | Announce each loopback first; check the router learns it |
| A pair with different interface names or versions | The pairing check refuses | The same names and the same build on both nodes |
| The ePDG without its Wi-Fi route on the active node | ESP security associations are built on the management address and no traffic matches | `WIFI_ROUTES` in the site file: the controller adds them with the ePDG address as source |
| A Diameter peer that connected before OSPF converged | It left from the management address | Restart that network function at a quiet moment |
| An ePDG switchover while the standby shows `Image Missing` | The standby cannot take over | Wait for the image sync (about a minute) |
| The DNS handover, a switchover or an NF restart with phones attached | Phones lose service or change resolvers | Do them at a quiet moment or in an owner window |
| Editing a product-managed live file by hand to work around a bug | The next deployment merges or flags it, and the bug stays | Fix the product; hand edits are respected, never blanket-overwritten |
| Leaving an EasyManager pair with the other node still running | Two single nodes announce the same service /32 | Power the other node off first |

## Without EasyManager

Follow steps 0 and 1 without the EasyManager VM, then steps 3 to 9 exactly as above. The core is the hub: it owns
EasyDNS, holds the ePDG's switchover key and switches every pair (`POST /api/v1/ha/cluster/switchover` on the core).
You can adopt the cluster into EasyManager at any time with step 2 and step 10; nothing in the cluster changes until
the claims.

## Standalone

- **L3.** With EasyManager, this is [the single-node managed cluster](#the-single-node-managed-cluster-l3). Without
  it, the same order without step 2 and step 10: the core, EasyDNS (optional: the core's own BIND answers until a
  handover; a single core claims a single EasyDNS with one owner code), EasyIMS, the ePDG, the links, subscribers,
  verification. The core is the hub. Adopt the cluster into EasyManager later with step 2 and step 10.
- **L2.** The core and EasyIMS in L2 mode (their host addresses on one subnet, no OSPF, no BGP unless the neighbour is
  directly connected; the router reaches the UE pools by static routes). EasyDNS works with an L2 core (the phones'
  DNS moves to EasyDNS's floating recursive address at the handover). The ePDG kit's host network is L3 only: on a
  LAN, set the ePDG's two addresses yourself and skip `network.sh`; Wi-Fi calling in L2 is not verified. EasyManager
  can still adopt and own an L2 cluster (it reaches every product over the management network) and runs
  management-only; it is not exercised in L2.

## The workflow evaluated

| Option | Verdict |
|---|---|
| **A. The skill deploys EasyManager first, then the cluster through each product's API, then hands the cluster to EasyManager (steps 0 to 11)** | **Recommended today.** Every step is an existing API call: the products', EasyManager's, or the hypervisor's (the guest agent, for the steps no product API covers yet). SSH only installs the guest agent on Proxmox. EasyManager is up first, as the owner wants, and ends up owning everything. |
| B. EasyManager first, and each product claimed as soon as it exists | Possible now through the [API forwarder](api-forwarder.md) (a service-account token, every product call forwarded with the owner token and audited); not yet the recommended order, because the skill's scripts call the products directly and the forwarder adds a hop to every step. |
| C. The skill creates only EasyManager and calls EasyManager's deploy API; EasyManager creates the VMs, installs, configures and owns the cluster | **The target (P4, not built yet).** EasyManager becomes the single implementation of the workflow, and the skill stays a thin client of one API. |
| D. No EasyManager: the skill drives each product, the core is the hub | Supported, for sites that do not want a manager VM. |

### What P4 should implement

1. **Providers**: the Proxmox VE API (API token) and the vSphere API (vCenter or ESXi), with the address planner
   (start address asked, never `.1`, a preview of every address consumed).
2. **VMs without SSH**: each VM boots with a cloud-init seed EasyManager writes (on Proxmox a NoCloud ISO uploaded
   with the storage upload API, on VMware `guestinfo`). The seed installs the guest agent and a one-shot bootstrap that
   fetches the product's tarball from EasyManager over HTTPS, checks its SHA-256, runs `install.sh`, and reports the
   setup token (or the ePDG's owner code) back to EasyManager with a one-time enrolment secret.
3. **Builds**: each product from its Easy5GCore repository at a chosen ref (`make dist` on EasyManager, or a release
   asset when the tag has one), so every node runs a known commit.
4. **Claim as it goes**: EasyManager makes each product's first administrator itself, claims it straight away and
   does every later write with the owner token. The order stays: core pair, EasyDNS pair (the core's adoption, then
   the transfer), EasyIMS pair, ePDG pair, links, SUCI keys and subscribers, verification.
5. **The missing APIs this needs**: a token-authenticated forwarder for owned products (like
   `/api/v1/epdg/a/...`, for the core, EasyIMS and EasyDNS), the ePDG pairing through `easycore-epdg-api`, and an
   upgrade API (done: [Upgrades](upgrades.md)).
6. **Deploy from a backup**: the unified cluster backup as the source of a new cluster (same addresses, a new
   hypervisor side).

Until P4 ships, the skill runs option A.

## See also

- [Installation](installation.md), [Adopt a cluster](adopt-a-cluster.md), [Ownership](ownership.md),
  [The L3 network](network.md), [High availability](high-availability.md), [Control](control.md), [API forwarder](api-forwarder.md)
- The reference architecture and diagrams:
  [EasyOpen5GS reference architecture](https://github.com/Easy5GCore/EasyOpen5GS/blob/main/docs/guides/reference-architecture.md)
- [Easy5GCore-Skill](https://github.com/Easy5GCore/Easy5GCore-Skill): this workflow as one Claude Code skill

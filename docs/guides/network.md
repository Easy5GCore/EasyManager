# The L3 network: EasyManager on the routed transit

By default EasyManager reaches the cluster over its management network only. In **L3 mode** it also has its
own routed network, like every other host of the stack: an address on the OSPF transit link, a service /32
announced into OSPF, and routes to the products' service addresses. The products show EasyManager's transit
address and service /32 on their cluster diagrams.

The model is the one of a single routed host (the ePDG deploy kit): systemd-networkd for the interfaces and
policy routing, FRR (`ospfd` only) for OSPF.

## What it writes

| File | Content |
|---|---|
| `/etc/systemd/networkd.conf.d/10-keep-foreign.conf` | `ManageForeignRoutes=no`, `ManageForeignRoutingPolicyRules=no`: networkd never flushes FRR's routes and rules |
| `/etc/systemd/network/10-svc0.netdev`, `10-svc0.network` | the `svc0` dummy interface holding the service /32 (`ConfigureWithoutCarrier=yes`) |
| `/etc/systemd/network/20-<transit>.network` | the transit address (`LinkLocalAddressing=no`, `IPv6AcceptRA=no`), a default route via the transit gateway in table 200 and the policy rules |
| `/etc/systemd/network/20-<transit>.network.d/40-mtu.conf` | the MTU, when one is set |
| `/etc/frr/frr.conf`, `/etc/frr/daemons` | OSPF (`ospfd=yes`, the other daemons off) |

Policy rules (the management default route in the main table is never touched):

| Rule | Table | Priority |
|---|---|---|
| `To=<each service network>` | main | 90 |
| `To=<the transit network>` | main | 91 |
| `From=<service /32>` | 200 (default via the transit gateway) | 100 |

So replies from the service address leave through the transit router, and the OSPF routes in the main table
still win for traffic to the service networks.

FRR: OSPF area 0 on the transit interface as a broadcast network, `priority 0` (never the DR), `mtu-ignore`,
no authentication, default timers; `svc0` is passive and announced; management is never announced; the router ID
is the transit address. From OSPF only `/32`s inside the service networks are installed
(`ip protocol ospf route-map OSPF-IMPORT`, a `SVC-NETS` prefix-list with `ge 32`, `set src <service /32>`);
a default route, management and UE pools are denied.

## Configuration

`/etc/easymanager/easymanager.yaml`:

```yaml
network:
  mode: l3                       # l3 | management-only (default)
  transit:
    interface: ens19
    address: 198.51.100.2/24
    gateway: 198.51.100.1
    mtu: 0                       # 0 leaves the interface's MTU as it is
  service_address: 203.0.113.30/32
  service_networks:              # /32s inside these are imported from OSPF
    - 203.0.113.0/24
  ospf:
    area: 0.0.0.0                # the default
    # optional, on the transit interface: MD5 authentication (key id 1), timers in seconds, cost
    # auth_key: s3cret-key       # 1-16 letters, digits, . - _ ; the API shows it as ********
    # hello: 10
    # dead: 40                   # larger than hello
    # cost: 10
```

Rules: the service address is an IPv4 /32 outside the management and transit networks; the gateway is inside the
transit network; each service network is 8 to 30 bits and overlaps neither management nor the transit; the
transit interface is not the one that holds the web UI's address or the default route. In L3 mode `owner.transit`
and `owner.address` default to the transit address and the service address.

Settings saved in the web UI (System, Network) are stored in `/var/lib/easymanager/network/settings.json` and win
over the file.

## Install on a new host

```sh
sudo ./install.sh --l3 --transit-if ens19 --transit 198.51.100.2/24 --gateway 198.51.100.1 \
  --service 203.0.113.30/32 [--mtu 1500] [--service-networks 203.0.113.0/24,192.0.2.0/24] [--ospf-area 0.0.0.0]
```

`--service-networks` defaults to the /24 of the service address. The installer installs FRR, writes the `network:`
section (checking it first; the old file is kept as `easymanager.yaml.pre-l3`), and applies it **without** the
confirm window, because the installer runs at the console or over SSH on management. Without `--l3` an existing
host's network is not touched, and a fresh install is `mode: management-only` with a hint printed at the end.

## Apply from the web UI

System, Network: change the settings, **Save**, then **Apply**. A dialog explains whether the change can cut off
your browser. After the apply, **Keep These Settings?** counts down 120 seconds; **Keep Settings** confirms, and
**Revert Now** or the countdown reaching zero restores the previous files and restarts again. If the browser is
cut off nothing can confirm, so the host returns to its previous network by itself.

The API runs as the unprivileged user `easymanager` and has no capabilities. It writes
`/var/lib/easymanager/network/request.json`; the path unit `easymanager-network.path` starts the root oneshot
`easymanager-network.service` (`easymanagerctl network process`), which answers in
`/var/lib/easymanager/network/state.json`. The helper keeps its base copies and backups in
`/var/lib/easymanager-net` (root only). The API reads the live OSPF state through `vtysh`; the installer adds
`easymanager` to the `frrvty` group for it.

## `easymanagerctl network`

| Command | Does |
|---|---|
| `render [--out DIR]` | prints (or writes under DIR) the files the settings give; changes nothing, needs no root |
| `apply [--adopt] [--no-confirm]` | writes the files that differ; restarts networkd and FRR only when their files changed; arms the 120 s revert unless `--no-confirm`; `--adopt` replaces files EasyManager never wrote (kept as `<file>.pre-kit`) |
| `confirm` | keeps the applied change |
| `revert` | restores the files of the last apply |
| `status [--json]` | the live state: transit, `svc0`, OSPF neighbours and routes |
| `process` | runs the request the API queued (used by the unit) |

A file you edited by hand after EasyManager wrote it is kept, and the new version is written as `<file>.new`.
FRR is always restarted, never reloaded: a networkd reconfigure of the transit interface makes the kernel drop
FRR's nexthop groups, and only a restart brings the OSPF routes back. Expect the adjacency to drop for a few
seconds.

## API

| Operation | Permission |
|---|---|
| `GET /api/v1/system/network` | `system.read` |
| `PUT /api/v1/system/network` | `system.write` |
| `POST /api/v1/system/network/apply`, `/confirm`, `/revert` | `system.write` |

All four writes are audited (`network.save`, `network.apply`, `network.confirm`, `network.revert`).

## Loopback and the pair

`network.loopback` (a /32, for example `203.0.113.31/32`) gives the node its own address on `loop0`, announced into OSPF, and makes it the source address of OSPF-learned routes. It is set by the pairing (High availability) and is not needed on a single node. On a node of a pair the service /32 is not in `svc0`'s persistent file: it is added while the node is active and removed when it is not, and the node's own transit address and loopback are kept apart per node. See [high-availability.md](high-availability.md).

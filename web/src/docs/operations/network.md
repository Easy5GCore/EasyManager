---
title: The L3 network
summary: Giving EasyManager its own routed network, a transit interface in OSPF and a service /32, the settings, Apply with its automatic revert, and what the live state shows.
order: 5
routes: [/system]
tags: [network, L3, OSPF, FRR, transit, service address, svc0, policy routing, table 200, networkd, apply, confirm, revert, install.sh --l3, system.write]
---

EasyManager is a single VM that is never in the cluster's data path. By default it reaches the cluster over its **management network** only. In **L3 mode** it also has its own place on the cluster's routed network, like every other host of the stack: an address on the OSPF **transit** link, a **service /32** announced into OSPF, and routes to the products' service addresses. The products then see EasyManager at that /32 on their diagrams, and its calls and the products' answers use the routed path.

## How it works

The model is the one the ePDG host uses. EasyManager writes these files:

| What | File | Content |
|---|---|---|
| Transit interface | `/etc/systemd/network/20-<interface>.network` | the transit address, `LinkLocalAddressing=no`, `IPv6AcceptRA=no`, a default route via the transit gateway in **table 200**, and the policy rules below |
| MTU | `/etc/systemd/network/20-<interface>.network.d/40-mtu.conf` | only when an MTU is set |
| Service address | `/etc/systemd/network/10-svc0.{netdev,network}` | a `svc0` dummy interface holding the service /32 |
| Foreign routes | `/etc/systemd/networkd.conf.d/10-keep-foreign.conf` | `ManageForeignRoutes=no`, so networkd never flushes FRR's routes and rules |
| OSPF | `/etc/frr/frr.conf` | OSPF area 0 on the transit link |

Policy routing keeps the management default route in the main table untouched:

- `To=<each service network>` goes to the main table, priority 90 (the OSPF routes);
- `To=<the transit network>` goes to the main table, priority 91;
- `From=<service /32>` uses table 200, priority 100, so replies from the service address leave through the transit router.

FRR runs `ospfd` only: area 0 on the transit link as a **broadcast** network, **priority 0** (EasyManager never becomes the DR), `mtu-ignore`, no authentication, default timers. `svc0` is passive and announced; management is never announced. The router ID is the transit address. From OSPF it imports only **/32s inside the configured service networks** (with the service /32 as the source address), and denies everything else: a default route, management, UE pools.

## The settings

Open [System, Network](/system?tab=network). The same settings live in the `network:` section of `/etc/easymanager/easymanager.yaml`; what you save in the GUI wins over the file.

| Setting | Default | Meaning |
|---|---|---|
| Mode | Management Only | **L3 (Routed)** adds the transit and the service /32. **Management Only** leaves EasyManager on its management network. |
| Transit Interface | none | The NIC on the OSPF transit network. The interface that holds the web UI's address is not offered: it cannot be the transit. |
| Transit Address | none | IPv4 with its prefix length (8 to 30), like `198.51.100.2/24`. It is also the OSPF router ID. |
| Transit Gateway | none | The transit network's router, inside the transit network. |
| Transit MTU | unchanged | 576 to 9216. OSPF ignores a mismatch with the neighbours (`mtu-ignore`). |
| Service Address | none | EasyManager's /32. It must be outside the management and the transit networks. |
| Service Networks | none | The networks whose /32s are imported from OSPF, 8 to 30 bits, never a default route, never overlapping management or the transit. Usually the /24 each product's service addresses come from. |
| OSPF Area | 0.0.0.0 | A number or a dotted area id. |

With L3 mode on, EasyManager tells every product it owns its transit address and service /32 (the owner record), so they show on each product's cluster diagram. `owner.transit` and `owner.address` in the file override this.

## Apply, and the automatic revert

**Save** checks the settings and stores them; nothing changes on the host. **Apply** asks the root helper to write the files, restart only what changed and then wait for you.

1. The helper writes the files that differ. A file you edited by hand since EasyManager wrote it is **kept**, and the new version is written next to it as `<file>.new`.
2. systemd-networkd is reloaded, and restarted when `networkd.conf.d` changed. **FRR is restarted, never reloaded**: changing the transit interface makes the kernel drop FRR's routes, and only a restart brings the OSPF routes back. The adjacency drops for a few seconds.
3. A dialog asks **Keep These Settings?** and counts down 120 seconds. **Keep Settings** confirms. **Revert Now**, or the countdown reaching zero, restores the previous files and restarts again.

> [!WARNING]
> A change to the transit can cut off the browser, for example when you reach EasyManager through the transit or the service address. Nothing can press Keep then, so the helper reverts on its own after 120 seconds, and you reconnect on the management address. The API never runs as root: it only writes a request file, which `easymanager-network.path` hands to the root helper `easymanagerctl network`.

If a step fails (for example FRR rejects the configuration), the helper restores the previous files at once and the **Last Change** card shows the error.

## Live state

The page reads the host every few seconds:

- **Transit Interface** and **Transit Address**: present, up, and the addresses it holds.
- **Service /32**: on `svc0` and announced into OSPF (green) or not (red).
- **OSPF Neighbours**: each neighbour's router ID, address, interface and **state**. **Full** is good (green); 2-Way or Init is a warning; Down is an error. With priority 0, a neighbour that is not the DR or BDR can stay in 2-Way with other non-DR routers: that is normal.
- **Routes Learned From OSPF**: the /32s imported.

## Best practices and mistakes

- Pick the transit NIC, not the management one. EasyManager refuses an interface that holds the web UI's address or the default route.
- Keep the service /32 inside the same plan as the products' service addresses and list that network under Service Networks, or the products' /32s are not imported.
- Do not edit the files by hand unless you must. If you do, the next Apply keeps your edit and leaves the new version as `.new`.

## From the command line

```sh
sudo easymanagerctl network status          # live state
sudo easymanagerctl network render          # the files the settings give, changes nothing
sudo easymanagerctl network apply           # apply, with the 120 second revert
sudo easymanagerctl network confirm         # keep it
sudo easymanagerctl network revert          # restore the previous files
```

## See also

- [Install](/docs/getting-started/install): `install.sh --l3`.
- [Take ownership](/docs/cluster/ownership): what the products show for EasyManager.
- [Users, roles and tokens](/docs/operations/users-roles-and-tokens): `system.write` is needed to change the network.

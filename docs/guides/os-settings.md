# OS settings

Every operating-system setting of an Easy5GCore node is set through its API: host name, time, updates, reboot and
shutdown, disks, swap, kernel parameters, SSH access, the firewall and the management NIC. EasyManager's own node has them
under **System**, the ePDG nodes under **ePDG** (Node A and Node B), and the packet core, EasyIMS and EasyDNS offer the same
routes, which EasyManager's [API forwarder](api-forwarder.md) reaches (also on a standby node). Nothing needs a shell.

## How a change is made

The API runs without privileges. A change is a typed request (an EasyCore-HA `hostjob`) written into
`/var/lib/easymanager/hostjobs`; `easymanager-upgrade.path` starts the root helper (`easymanagerctl hostjob process`), which
runs the kind. The kinds are a closed list: there is no way to run a command through the API.

Every change answers `202` with `{job_id, kind, state, confirm_required, confirm_seconds, confirm_on}`. Read the job with
`GET /system/hostjobs/{id}`. Send an `Idempotency-Key` header and a retried request returns the first job.

### The 120 second confirm

A change that can cut you off (`/system/firewall`, `/system/access`, `/system/network/management`) is applied and then waits.
Unless `POST /system/hostjobs/{id}/confirm` arrives within 120 s, the old settings come back on their own. The revert is a
systemd timer, so it still fires if the API has died, and a boot guard (`easymanager-hostjob-guard.service`) reverts an
unconfirmed change after a reboot. `POST /system/hostjobs/{id}/revert` undoes it at once.

| Change | Protection |
|---|---|
| Firewall | One nftables table (`easycore_fw`); a `scoped` firewall with no management networks is refused; the node's own ports and the pair link stay open |
| Access | `sshd -t` runs before the reload; password login off with no key anywhere is refused |
| Management NIC | See below |

## The endpoints

| Endpoint | What |
|---|---|
| `GET/PUT /system/host` | Host name, domain, `/etc/hosts` lines, time zone |
| `GET/PUT /system/time`, `POST /system/time/set`, `POST /system/time/sync` | Chrony sources, zone, set the clock, step it now |
| `GET /system/os-updates`, `POST .../apply`, `POST .../restart`, `GET/PUT .../policy` | Updates (the product's pinned packages are held; never an automatic reboot) |
| `POST /system/reboot`, `POST /system/shutdown` | `system.power`; the active node of a pair needs `switch_first` (hand over, wait for the peer) or `force` |
| `GET /system/storage`, `POST /system/storage/grow` | Disks; grow the root file system into the free space |
| `GET/PUT /system/swap`, `GET/PUT /system/sysctl` | Swap file; operator kernel parameters (`net.`, `vm.`, `fs.`, `kernel.`; the ones that run a program are refused) |
| `GET/PUT /system/access` | SSH and the operator accounts with their keys |
| `GET/PUT /system/firewall` | `off`, `appliance` or `scoped` |
| `GET/PUT /system/network/management` | The management NIC and the resolvers |
| `GET/PUT /system/settings` | `easymanager.yaml`: `owner.*`, `log`, `fleet` |
| `GET /services`, `POST /services/{name}/{action}` | Managed units |
| `GET /logs`, `GET/PUT /logs/destinations` | Journal; ship the logs to syslog servers |
| `GET /system/hostjobs`, `GET .../{id}`, `POST .../{id}/confirm`, `/revert`, `/cancel` | The jobs |

The OSPF authentication key and the hello, dead and cost values of the transit interface are part of `PUT /system/network`
(`ospf.auth_key`, `ospf.hello`, `ospf.dead`, `ospf.cost`). A saved key is returned as `********`; send that back to keep it.

## Changing the management address

`PUT /system/network/management` moves the NIC the web UI and API are served on. The order matters, because every product
accepts EasyManager's owner token only from the addresses in its owner record:

1. EasyManager reads the NIC, works out the change and, when the address changes, tells **every owned product** the new
   address first (`caller_addresses`, next to the old one). A product that does not accept it stops the change; nothing is
   touched.
2. The root helper arms the revert timer, adopts the NIC into systemd-networkd (netplan stops owning it; its file is kept as
   a backup), and the API listens on the old **and** the new address.
3. You confirm, from the **new** address: `POST https://<new-address>:<port>/api/v1/system/hostjobs/{id}/confirm` (the job's
   `confirm_on` lists it). A confirm on the old address proves nothing about the new path and is refused.
4. After the confirm `http.listen` follows, the node file of a pair follows and the old address leaves the callers. No
   confirm in 120 s: everything is put back.

A pair keeps working over its pair link, which does not change. The other node's own record of this node's management
address (`peer.management` in its node file) is updated too: after the confirm the re-addressed node tells its peer over
the pair link, `POST /api/v1/ha/peer-address` with its node id and new address. The pair link is a WireGuard tunnel that
only the peer's key can use, so the request is accepted only from the other node's pair-link address, and the peer then
rewrites its `peer.management` line with a root job (`ha.peer-address`). If the peer is down or busy, the announcement stays
in `/var/lib/easymanager/ha/peer-address.json` and is retried every 10 seconds, also after a restart, until the peer has
taken it; meanwhile System > High availability lists "The other node has not been told this node's new management address"
as an alert.

## On a standby node

The standby of an EasyManager pair serves the same routes to an API token with the right permissions (no sessions, no
database writes; the audit goes to the spool file the active node imports). The packet core, EasyIMS and EasyDNS standby
nodes are reached through `/api/v1/standby/{product}/{node}/...`, which is an alias of `/api/v1/products/{product}-{node}/...` (that form reaches a standby too, limited to the standby scope) and forwards the same list.

## Limits

- The HA controller (`easymanager-ha`) reads the node file when it starts, so the management path of its heartbeat uses
  a re-addressed node's new address (on that node and on its peer) only after the controller's next restart. The pair
  link carries the heartbeat and everything else meanwhile, so nothing stops; restart the controller one node at a time
  with the pair in maintenance mode, at a quiet moment.

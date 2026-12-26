# Ownership: taking the packet core, EasyIMS, EasyDNS and the ePDG

Adopting a cluster only watches it. **Taking ownership** makes EasyManager the owner of a product (the
packet core, EasyIMS or EasyDNS): it configures it, opens its web UI for the signed-in user, and the product
refuses configuration writes from anyone else (`409 managed_by_easymanager`). It is optional and per
product.

| Pair | Ownership in EasyManager |
|---|---|
| Packet core (EasyOpen5GS) | Owned with the core's owner code; the code covers the core pair |
| EasyIMS | Owned with EasyIMS's owner code; covers the IMS pair |
| EasyDNS | Owned with EasyDNS's owner code, or taken over from the core (below); until then **Owned Through the Core** |
| ePDG | Owned node by node through the kit's management API (**Owned**, **Partly Owned**), otherwise **Through Core**: reached by the core's switchover key |

## Take ownership

1. [Adopt the cluster](adopt-a-cluster.md) (step 1).
2. On the product, open **Administration, Owner** and make an owner code (`eo5gs-owner1:...` for the
   core, `eims-owner1:...` for EasyIMS).
3. On EasyManager's **Adopt and Own** page, paste it in the product's card and select **Take Ownership**.

```sh
curl -sk -X POST https://MANAGER:8443/api/v1/cluster/own \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"product":"core","code":"eo5gs-owner1:..."}'
```

What happens, as the job **Take ownership**:

1. EasyManager connects to the address in the code, pinned to the certificate fingerprint in it, and
   runs the claim (`github.com/Easy5GCore/EasyCore-HA/ownerclaim`: two round trips, the one-time
   secret never crosses the network, the token comes back sealed).
2. The owner token is stored encrypted; it is never logged, shown or returned (only its prefix).
3. EasyManager sends its record: `PUT /api/v1/owner` with its name, version, web URL, its API URL with
   its certificate's SHA-256 pin, and its caller addresses. It sends it again when its version or
   address changes, and at every poll while the product has not accepted it.
4. The owner token is used for that product from then on. For the core, the token adopted with is
   deleted once the owner token reads the cluster.

### Claim at birth (no code)

A node EasyManager creates is claimed without an owner code: `POST /api/v1/cluster/preseeds` makes the node's owner
preseed (EasyManager keeps the one-time secret sealed; the seed carries a verifier), and `POST /api/v1/cluster/own` with
`"via":"preseed"` claims it once it is up, learning its certificate fingerprint from the authenticated hello reply.
See [Unattended install](unattended-install.md).

## EasyDNS: take it over from the core

A new cluster has the core own EasyDNS. EasyManager owns every subsystem itself, so take EasyDNS over by API
(needs the core owned first):

```sh
# 1. The core asks EasyDNS for a one-use transfer code (valid 1 hour); the code stays in EasyManager.
curl -sk -X POST https://MANAGER:8443/api/v1/cluster/own/dns/transfer -H "Authorization: Bearer $TOKEN"
#    -> {"fingerprint":"AB:CD:...","address":"192.0.2.53:8443","node":"a","expires_at":"..."}
# 2. Check the fingerprint against the EasyDNS node, then claim with it. No code is typed.
curl -sk -X POST https://MANAGER:8443/api/v1/cluster/own \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"product":"dns","fingerprint":"AB:CD:..."}'
```

EasyManager claims only if the fingerprint you confirmed is the one the transfer named, pinned from then on.
EasyDNS makes EasyManager its owner and the core a **delegate**: the core keeps managing the DNS plan (zones,
records, the appliances and telecom DNS) with the token it already has, and EasyDNS's network, high
availability, upgrades, users and owner settings answer `409 managed_by_easymanager`. EasyDNS lists no nodes;
EasyManager learns the second node's address and pin from the core. The console opens EasyDNS with its own
owner SSO, no longer through the core. If EasyDNS has no owner, make an owner code on it (`edns-owner1:...`)
and paste it as for the others. `DELETE /api/v1/cluster/own/dns` releases it: the core owns EasyDNS again.
See the EasyDNS guide "EasyManager owns EasyDNS" for the other side.

## The ePDG: owned node by node

The ePDG kit (EasyCore-ePDG) runs a small management API on each node, `easycore-epdg-api` (HTTPS on the management
address, port 8443, a self-signed certificate made at install). EasyManager owns the ePDG through it the way it owns
the core and EasyIMS, with the same claim protocol (a one-use code carrying the node's address and certificate
fingerprint). **Each node of the pair has its own code and its own owner token**; nothing is copied between the
nodes, so a claim never depends on the other node being up.

On each ePDG node, as root:

```sh
sudo deploy/api.sh status               # the service and the certificate fingerprint (compare with the code's pin)
sudo easycore-epdg-api owner-code       # the code, eepdg-owner1:..., one use, one hour
```

On **Adopt and Own**, paste each node's code in its row (or `POST /api/v1/cluster/own` with
`{"product":"epdg","node":"a","code":"eepdg-owner1:..."}`).

| State | Meaning |
|---|---|
| **Owned** (green) | EasyManager holds both nodes' tokens |
| **Partly Owned** (amber) | One node of a pair only: the other is still to claim. A single (unpaired) ePDG with its only node claimed reads **Owned** |
| **Through Core** (blue) | Not claimed: Make Active goes through the core's switchover key, and the ePDG pages here are read-only |

While an owner exists the kit's scripts on the node (`install.sh`, `network.sh`, `pair.sh keys|controller|render|init`,
`install.sh --restore`) refuse with *Managed by EasyManager ... Make this change there*, so a hand run cannot undo
what EasyManager set. Root can take the node back with `--release-owner` or `easycore-epdg-api owner-release`.

Once a node is owned, the **ePDG** group manages it: Overview, Settings (the whole site file, typed and validated,
with Review and Apply; a change to the host network waits 120 s for your confirm and is reverted by the node if you
do not give it), Services, Logs, Backups (back up and download, restore), HA (status, check, maintenance), Certificates
and Upgrade (a pinned ref, or a git bundle with its sha256). Every write runs on the node as one job at a time, is
audited there (a JSONL file and syslog) and by EasyManager (`epdg.call`, with the path and the status, never the body).
`GET`s need `cluster.read`; every write needs `cluster.control`. The API is
`/api/v1/epdg/{a|b}/<the node's API path>`. The core, EasyIMS and EasyDNS have the same for automation: see [the API forwarder](api-forwarder.md).

**Make Active** for the ePDG: when EasyManager owns the active node, it asks that node to run its own switchover
(`easycore-ha switchover`) and follows it. If it does not own the active node, it goes through the core, which keeps
the ePDG's switchover key, so Make Active also works from every other diagram. Both paths stay.

## Configuration

The owner token works only from the **caller addresses**. By default EasyManager sends the address it
listens on. To change what it sends, set in `/etc/easymanager/easymanager.yaml`:

```yaml
owner:
  web_url: https://manager.example.net:8443   # where people open EasyManager (default: the listen address)
  caller_addresses: [192.0.2.50]              # the addresses it calls the products from
  transit: 198.51.100.50                      # its transit address, on its card in the cluster diagrams (empty until it has its own routed network)
  address: 203.0.113.50                       # its service /32, likewise
```

## Open

`POST /api/v1/cluster/open {product, node?, return_to}` (any signed-in user) asks the owned product for a
one-time sign-in URL (`POST /api/v1/owner/sso`) with the user's name and role (admin, operator and viewer
map to the same roles; anything else is viewer), and returns it. The UI opens it in a new tab. Without
ownership, and for the ePDG, it returns the product's plain address; EasyDNS opens through the core until EasyManager owns it.

## TLS keys: renewals and deliberate changes

A node's TLS certificate renews on its own (30 days before it ends) and **keeps its key**. EasyManager therefore pins the node's key (SPKI, the SHA-256 of its public key), not only the certificate's fingerprint: the first good connection to a node pinned by fingerprint teaches EasyManager its key (`GET /api/v1/cluster/pins` shows `migrated: true`), and from then on a renewal changes nothing. A node installed before this change is migrated the same way, with no action, as long as EasyManager connects to it before its first renewal (about 11 months after its install; it connects every few seconds).

A key changes only deliberately, in two steps that lose nobody: `POST /api/v1/cluster/pins/roll {"node": "core-a", "activate": true}` asks the node to stage a next key (`POST /system/tls/stage` on the node), records the next key as a second accepted pin, acknowledges it (`POST /owner/pins/ack`) and activates it (`POST /system/tls/activate`, which the node refuses before the acknowledgement unless `force`). Without `activate` it stops after staging and acknowledging, so you pick the moment. Once EasyManager has seen the new key served, the old key is refused. A key staged from a node's own page is recorded and acknowledged by EasyManager within 30 seconds. The ePDG has the same calls under `/api/v1/tls` (and `PUT /api/v1/certs` for its own IKEv2 certificates).

## Rotate and release

- `POST /api/v1/cluster/own/{product}/rotate` rotates the owner token.
- `DELETE /api/v1/cluster/own/{product}` makes EasyManager forget the token. Release is a local-admin
  action on the product: press **Release** on its Owner page as well. If the product also accepts an
  owner-initiated release, EasyManager asks it first.
- Forgetting the cluster forgets the owner tokens.

`GET /api/v1/cluster` lists each pair's `ownership` (state, label, since, token prefix, whether the
product accepted the record).

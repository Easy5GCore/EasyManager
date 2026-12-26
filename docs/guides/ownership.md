# Ownership: taking the packet core, EasyIMS and EasyDNS

Adopting a cluster only watches it. **Taking ownership** makes EasyManager the owner of a product (the
packet core, EasyIMS or EasyDNS): it configures it, opens its web UI for the signed-in user, and the product
refuses configuration writes from anyone else (`409 managed_by_easymanager`). It is optional and per
product.

| Pair | Ownership in EasyManager |
|---|---|
| Packet core (EasyOpen5GS) | Owned with the core's owner code; the code covers the core pair |
| EasyIMS | Owned with EasyIMS's owner code; covers the IMS pair |
| EasyDNS | Owned with EasyDNS's owner code, or taken over from the core (below); until then **Owned Through the Core** |
| ePDG | **Controlled Through the Core**: reached by the core's switchover key |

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

## Rotate and release

- `POST /api/v1/cluster/own/{product}/rotate` rotates the owner token.
- `DELETE /api/v1/cluster/own/{product}` makes EasyManager forget the token. Release is a local-admin
  action on the product: press **Release** on its Owner page as well. If the product also accepts an
  owner-initiated release, EasyManager asks it first.
- Forgetting the cluster forgets the owner tokens.

`GET /api/v1/cluster` lists each pair's `ownership` (state, label, since, token prefix, whether the
product accepted the record).

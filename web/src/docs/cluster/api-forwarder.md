---
title: API forwarder for automation
summary: How scripts and the Claude skill drive every product setting through EasyManager's API with a service-account token, once the products are owned.
order: 6
tags: [API, forwarder, automation, token, service account, products.write, cluster.control, owner token, audit, product.call, streaming, skill]
---

After the hand-over, a product refuses configuration writes from anyone but EasyManager (`409 managed_by_easymanager`).
Automation, such as the Claude deployment skill or a script, therefore drives every product setting **through
EasyManager's API**, with an EasyManager service-account token. The console's `/p/{core|ims|dns}[-a|-b]/...` proxy is for
browser sessions (it signs a person in with the product's SSO) and does not take a bearer token; the forwarder does.

```text
{METHOD} https://<EasyManager>:8443/api/v1/products/{core|ims|dns}[-a|-b]/api/v1/<the product API path>
Authorization: Bearer <an EasyManager API token>
```

| Part | Meaning |
|---|---|
| `core`, `ims`, `dns` | The packet core (EasyOpen5GS), EasyIMS, EasyDNS. `-a` or `-b` names a node; without it, the pair's active node |
| the path | The product's own API path. The leading `api/v1/` is optional: `.../products/core/api/v1/subscribers` and `.../products/core/subscribers` are the same call |
| the ePDG | Its own forwarder, unchanged: `/api/v1/epdg/{a|b}/<the node API path>` |

EasyManager calls the product node with **its owner token** over the node's pinned certificate; the owner token never
leaves EasyManager. Query strings, request bodies and response bodies are passed on **streaming**: a full backup, a
download or an upload is never held whole in memory.

## Permissions

| Call | Needs |
|---|---|
| `GET`, `HEAD` | `cluster.read` |
| `POST`, `PUT`, `PATCH`, `DELETE` | `cluster.control` or `products.write` |
| `GET` of backups, secrets, service accounts, users, tokens or the audit log of the product | the write permission above (these hold material a plain reader must not reach with the owner token) |

`products.write` is the permission for automation that changes settings but does not switch pairs over; `admin` holds it. Create
the account and its token with `POST /api/v1/service-accounts` and `POST /api/v1/service-accounts/{id}/tokens` (bind
`allowed_sources` to the automation host) and give it a role that holds the permissions above.

## What is refused

- Anything not below the product's `/api/v1`: an escape (`..`, `%`, `?`, `#`, `\`, `//`) is `404 cluster.product_path`.
- The product's **owner endpoints** (`/api/v1/owner...`): EasyManager makes those calls itself, and nobody can use the
  forwarder to take a node away from it.
- Websocket upgrades.
- A product EasyManager does not own: `409 cluster.product_not_owned` (take ownership first). EasyDNS is forwarded only
  once EasyManager owns it directly.

Product answers pass on with their status and body. A `401` from the product means EasyManager's owner token was
rotated or released on the node: it is returned as `502 cluster.product_token`, never as your token's 401. Node
`X-Easy-Product-Node` in the response names the node that answered.

## Audit

Every write, and every read of a sensitive path, is audited as **`product.call`** in EasyManager's audit log: who (the
account and its token), the product (`core`, `ims-b`), the method, the path, the node and the product's status, never a
request or response body. A call refused for a missing permission is audited as a failure.

## Example

```sh
EM=https://198.51.100.5:8443/api/v1
# read the core's HA status through EasyManager
curl -sS $EM/products/core/api/v1/ha/status -H "Authorization: Bearer $EM_TOKEN"
# add a subscriber through the owned core (a write: audited as product.call)
curl -sS -X POST $EM/products/core/api/v1/subscribers -H "Authorization: Bearer $EM_TOKEN" \
  -H 'Content-Type: application/json' -d '{"imsi":"001010000000001"}'
# switch EasyDNS: EasyManager owns it, so it asks the active EasyDNS node itself
curl -sS -X POST $EM/cluster/switchover -H "Authorization: Bearer $EM_TOKEN" \
  -H 'Content-Type: application/json' -d '{"pair":"dns","node":"b"}'
```

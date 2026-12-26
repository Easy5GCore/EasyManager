---
title: Take ownership
summary: Claiming the packet core and EasyIMS with their owner codes, what EasyManager stores and sends, the Open buttons, rotating the token and releasing a product.
order: 4
routes: [/adopt]
tags: [own, ownership, owner code, owner token, claim, release, rotate, SSO, open, managed by EasyManager, EasyDNS, ePDG, caller addresses, cluster.write]
---

Adopting a cluster only watches it. **Taking ownership** makes EasyManager the owner of a product: it can configure it and open its web UI for you, and the product tells every other caller that it is managed by EasyManager. It is optional and per product, on [Adopt and Own](/adopt), step 2.

## What you need

- The cluster adopted first (step 1).
- An **owner code** from the product: open its **Administration**, **Owner** page and make one. The code starts with `eo5gs-owner1:` (the packet core) or `eims-owner1:` (EasyIMS). It carries the node's address and its certificate's fingerprint and a one-time secret; it works once and expires.
- The `cluster.write` permission in EasyManager.

## What the claim does

1. EasyManager connects to the address in the code, **pinned to the certificate fingerprint in the code**. Another certificate stops the claim before anything is sent.
2. It proves it knows the code (two round trips; the secret never crosses the network) and receives the **owner token**, sealed under a key only the code's holder can derive.
3. The token is stored encrypted and never logged, shown or returned by the API; only its prefix is shown.
4. EasyManager sends its **record** to the product (`PUT /api/v1/owner`): its name, version, web URL, its API address with its own certificate's pin, and the addresses it calls from. It sends the record again whenever its version or address changes, and retries a refused one at every poll.
5. From then on EasyManager uses the owner token for that product. For the core it also deletes the token you adopted with, once the owner token reads the cluster.

The claim runs as the job **Take ownership**. The core's code covers the core pair (the record is shared by both nodes), EasyIMS's covers the IMS pair.

> [!NOTE]
> **EasyDNS** shows as **Owned Through the Core** until you take it over. On **Adopt and Own**, the EasyDNS card has **Ask the Core for a Transfer**: the core asks EasyDNS for a one-use code, EasyManager shows the certificate fingerprint EasyDNS presents, and **This Is the Node: Pin It and Take Ownership** claims EasyDNS directly. EasyDNS then makes EasyManager its owner and the core a delegate that keeps only the DNS plan (zones, records, the appliances and telecom DNS); EasyDNS's network, high availability and upgrades are managed here. If EasyDNS has no owner, paste an owner code from its Integrations, Owner page instead. The **ePDG** pair is reached through the core with its switchover key: **Controlled Through the Core**, and takes no code.

## EasyManager's address

The product accepts the owner token only from the **caller addresses** in the record. By default that is EasyManager's own address (the one it listens on). If EasyManager is reached or calls from another address, set `owner.caller_addresses` (and `owner.web_url`, the address people open it at) in `/etc/easymanager/easymanager.yaml`.

The products show EasyManager's card in their cluster diagrams with its management address, and with `owner.transit` (its transit address) and `owner.address` (its service /32) once it has its own routed network.

## Open

The **Open** buttons on [Cluster](/cluster) (each pair on the Ownership card and each node card) open a product in a new tab. For an owned product EasyManager asks it for a **one-time sign-in link** for you: your name and your role (admin, operator or viewer in EasyManager are admin, operator and viewer there; any other role is viewer) go with the request, the link works once for about a minute, and the product records the session as you, via EasyManager. For a product you do not own, Open goes to its own sign-in page.

## Rotate and release

- **Rotate Token** asks the product for a new owner token; EasyManager stores and uses it at once.
- **Release** makes EasyManager forget the token. Releasing is a local-admin action on the product: also press **Release** on its Owner page, and it runs on, standalone, with its configuration intact. If the product also lets the owner release it, EasyManager does that first and says so. After releasing the core, EasyManager cannot read it: forget the cluster and adopt it again with a read-only token.

Forgetting the cluster also forgets the owner tokens.

## Errors

| Code | Meaning |
|---|---|
| `cluster.invalid` (422) | The code is not an owner code of this product (check its prefix and that all of it was pasted). |
| `cluster.owner_refused` (422) | The product refused the claim: a wrong, used, expired or revoked code, or a clock too far from EasyManager's (check NTP on both). |
| `cluster.owner_refused` (502) | The product has no owner endpoints (an older release) or refused the owner token. |
| `cluster.core_unreachable` (502) | The product did not answer, or its certificate is not the one in the code (a renewed certificate needs a new code). |
| `cluster.owned` (409) | EasyManager owns this product already. |
| `cluster.not_owned` (404) | EasyManager does not own it. |

## See also

- [Adopt a cluster](/docs/cluster/adopt-a-cluster)
- [Make Active and alerts](/docs/cluster/control)

---
title: Adopt a cluster
summary: How EasyManager reads an existing cluster through its packet core, the certificate it pins, the token it stores, and how to forget a cluster.
order: 1
routes: [/adopt]
tags: [adopt, adoption, cluster, core URL, token, ha.read, certificate, fingerprint, TOFU, pin, trust on first use, read-only, forget, cluster.write]
---

Adopting a cluster gives EasyManager a live view of a cluster that already runs: deployed by hand, by the deploy skill, or by each product's own wizard. Adopting changes nothing on the cluster; EasyManager only sends `GET` requests to the packet core. Make Active, when you use it, is a separate, confirmed action: see [Make Active and alerts](/docs/cluster/control).

## What you need

- **A core node's address**: `https://<management address>:8443`, as you open the core's web UI, for example `https://192.0.2.10:8443`.
- **An API token of the core** that may read the cluster (`ha.read`): on the core, **Service Accounts**, create an account with the `automation-readonly` role and issue it a token. To use Make Active from EasyManager the token needs `ha.write` on the core (the admin role). Bind the token to EasyManager's address under **Allowed Sources**.
- The `cluster.write` permission in EasyManager (the admin and operator roles have it).

## The three steps

1. **The packet core.** On [Adopt](/adopt), enter the core URL and the token and select **Connect**. EasyManager opens a TLS connection to the core and reads its certificate. It sends nothing else: the token is not sent yet.
2. **Confirm the certificate.** EasyManager shows the core's certificate: its SHA-256 fingerprint, subject, issuer, validity and names. Compare the fingerprint with the one the core shows (its **System** page, **Certificate** section), then select **Trust and Adopt**. This is trust on first use: from now on EasyManager accepts only this certificate from the core, and the core's own CA plays no part.
3. **The result.** EasyManager reads `GET /api/v1/ha/cluster` with the token, checks the answer (the cluster model `easycore.cluster/v1`, with the core pair in it), stores the cluster with its pairs and nodes, and stores the token encrypted. It runs as the job **Cluster Adoption**, listed on [Jobs](/jobs).

The token is never logged, never in the job's input or log, never in the audit log and never returned by the API.

## After adoption

EasyManager polls the core's cluster view every 3 seconds. The [Cluster](/cluster) page and the Overview show it live; when the core does not answer, they show what EasyManager stored at the last good poll, and say so.

Each node's API address is stored too (the products on port 8443; the ePDG nodes' controller role port 7846 until their claim names the kit's management API on 8443).

Adoption only reads. To configure and control the cluster, [take ownership](/docs/cluster/ownership) of each pair next. In a new deployment both steps come last, once the cluster is deployed and verified.

## Errors

| Code | Meaning |
|---|---|
| `cluster.invalid` (422) | The URL is not `https://host[:port]`, the token is missing, or the core's answer is not a cluster model. |
| `cluster.core_unreachable` (502) | The core did not answer, or refused the token (401 or 403: a wrong token or one without `ha.read`). |
| `cluster.fingerprint_changed` (409) | The core's certificate changed between the two steps. Start again and compare the new fingerprint. |
| `cluster.adopted` (409) | EasyManager already holds a cluster: forget it first. |

## Forgetting a cluster

**Forget** on [Adopt and Own](/adopt) deletes what EasyManager stored about the cluster, the pinned certificate, the token and any owner tokens, and stops polling. Nothing on the cluster changes; adopt it again at any time.

## See also

- [Take ownership](/docs/cluster/ownership)
- [The cluster view](/docs/cluster/cluster-view)
- [Jobs](/docs/operations/jobs)

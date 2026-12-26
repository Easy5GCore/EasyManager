# Adopting a cluster

Adopting gives EasyManager a **read-only** view of a cluster that already runs, however it was
deployed. EasyManager reads it through the packet core, which already knows every pair: the core,
EasyIMS, the ePDG and EasyDNS. Nothing on the cluster changes: EasyManager sends only `GET`
requests to the core.

Adoption is the first of two steps. The second, [taking ownership](ownership.md) of each pair, lets
EasyManager configure and control the cluster. In a new deployment both come last, once the cluster
is deployed and verified: see [Deployment workflows](deployment-workflows.md#10-hand-the-cluster-to-easymanager).

The examples use documentation addresses: EasyManager at `192.0.2.5`, the core's Node A at
`192.0.2.10`.

## What you need

- A signed-in EasyManager user with `cluster.write` (the admin and operator roles have it).
- **A core node's address**, as you open the core's GUI: `https://192.0.2.10:8443`.
- **An API token of the core** that may read the cluster (`ha.read`). On the core's GUI:
  1. **Service Accounts**, **Create Service Account**, name `easymanager`, role
     `automation-readonly`;
  2. **Issue Token**, allowed sources `192.0.2.5` (EasyManager's address), and copy the token.

## Step 1: connect

On EasyManager, **Cluster > Adopt**: enter the core URL and the token, then **Connect**.

EasyManager opens a TLS connection to the core and reads its certificate. **It sends nothing
else:** the token is not sent until you have confirmed the certificate.

## Step 2: confirm the certificate

EasyManager shows the core's certificate: the SHA-256 fingerprint, subject, issuer, validity and
names. Compare the fingerprint with the one the core shows on its **System** page, **Certificate**
tab. Then **Trust and Adopt**.

This is trust on first use. From now on EasyManager accepts only this certificate from the core,
whatever CA issued it, and does not follow redirects. If the core's certificate changes (it was
re-issued), the live view stops with an error; forget and adopt the cluster again to pin the new one.

## Step 3: the result

EasyManager runs the job **Cluster Adoption** (on **Jobs**):

1. **Read the cluster view from the core**: `GET https://192.0.2.10:8443/api/v1/ha/cluster` with
   `Authorization: Bearer <token>`, over the pinned connection. The answer must be the cluster
   model `easycore.cluster/v1` with the core pair in it.
2. **Store the cluster, its pairs and nodes**: one cluster, a pair per kind (`core`, `ims`, `epdg`,
   `dns`), and each node with its letter (`a` or `b`), host name, management, transit, loopback and
   ha0 link addresses, version, role and an API address (the products on port 8443; for the ePDG nodes
   the EasyCore-HA controller's role port 7846, until a claim names their management API on 8443).
   The token is stored encrypted.
3. **Start the live view**: EasyManager polls the core every 3 seconds.

A full cluster reads as **4 pairs and 8 nodes**. The **Cluster** page then shows the live HA
diagram, EasyManager's own card and a card per node; the **Overview** shows pairs healthy, nodes up
and versions.

## What is stored, and what never is

| Stored | Where |
|---|---|
| The cluster, its pairs and nodes | The `clusters`, `pairs` and `nodes` tables |
| The core URL and the pinned fingerprint | The `clusters` row |
| The core's token | The secret store, encrypted with the key sealed by `systemd-creds` |

The token is never logged, never in the job's input or log, never in the audit log, and never
returned by the API (it is write-only in the API schema).

## The API

The same flow with `curl`, using an EasyManager API token in `$EASYMANAGER_TOKEN` and the core's
token in `$CORE_TOKEN`:

```sh
EM=https://192.0.2.5:8443/api/v1

# 1. Connect: returns {"status":"confirm","certificate":{"fingerprint":"..."}}
curl -sS --cacert easymanager-ca.pem -X POST "$EM/cluster/adopt" \
  -H "Authorization: Bearer $EASYMANAGER_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"core_url\":\"https://192.0.2.10:8443\",\"token\":\"$CORE_TOKEN\"}"

# 2. Confirm: the same body with the fingerprint you checked
curl -sS --cacert easymanager-ca.pem -X POST "$EM/cluster/adopt" \
  -H "Authorization: Bearer $EASYMANAGER_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"core_url\":\"https://192.0.2.10:8443\",\"token\":\"$CORE_TOKEN\",\"fingerprint\":\"<fingerprint>\"}"

# The model and the last live view
curl -sS --cacert easymanager-ca.pem "$EM/cluster" -H "Authorization: Bearer $EASYMANAGER_TOKEN"

# Forget the cluster
curl -sS --cacert easymanager-ca.pem -X DELETE "$EM/cluster" -H "Authorization: Bearer $EASYMANAGER_TOKEN"
```

Calling the API with a session instead also needs the session's CSRF token on writes. A browser
session is what the GUI uses.

| Operation | Permission |
|---|---|
| `GET /cluster` | `cluster.read` |
| `POST /cluster/adopt` | `cluster.write` |
| `DELETE /cluster` | `cluster.write` |

## Errors

| Code | Status | Meaning |
|---|---|---|
| `cluster.invalid` | 422 | The URL is not `https://host[:port]`, the token is missing, or the core's answer is not a cluster model |
| `cluster.core_unreachable` | 502 | The core did not answer, or refused the token (a wrong token, or one without `ha.read`) |
| `cluster.fingerprint_changed` | 409 | The core's certificate changed between the two steps: connect again and compare |
| `cluster.adopted` | 409 | EasyManager already holds a cluster: forget it first |
| `cluster.not_adopted` | 404 | Nothing to forget |

## When the core does not answer

The Cluster page and the Overview say **Core Not Answering** with the number of failed polls, and
show what EasyManager stored at the last good poll. EasyManager reads the core node named at
adoption; while that node is down the view waits for it.

## Forgetting a cluster

**Forget** on the Adopt page (or `DELETE /api/v1/cluster`) deletes the cluster, its pairs and nodes,
the pinned fingerprint and the token, and stops polling. Nothing on the cluster changes. Revoke the
token on the core as well if you will not adopt again.

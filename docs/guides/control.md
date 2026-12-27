# Control: Make Active, the core's two nodes and alerts

EasyManager switches the pairs of the cluster over, follows the result, keeps reaching the core when
one of its nodes is the standby or down, and lists the cluster's alerts.

| Pair | Make Active goes |
|---|---|
| Packet core, EasyIMS | through the packet core (`POST /api/v1/ha/cluster/switchover` on the core) |
| ePDG | to the active ePDG node's own management API when EasyManager owns that node (it runs `easycore-ha switchover`); otherwise through the core, which holds the ePDG's switchover key |
| EasyDNS | through the core while the core owns EasyDNS. Once EasyManager owns EasyDNS, it switches it **itself** with its owner token (`POST /api/v1/cluster/switchover` with pair `dns`: the same Make Active route as the other pairs); the core, now the delegate, may still switch it too, so Make Active works from the core's and EasyIMS's diagrams |
| EasyManager's own pair | its own controller (`POST /api/v1/ha/switchover`), see [High availability](high-availability.md) |

## Make Active

On **Cluster**, every standby node has **Make Active** in the HA diagram. It needs
`cluster.control` (the admin and operator roles have it). The dialog names the pair and the node and
says what the switchover does to its users; it is sent only after you confirm, **once**, and the
dialog then follows the pair until the node reports active (it times out after 90 seconds and the
diagram keeps showing the truth). EasyManager never retries a switchover by itself.

For the core, EasyIMS, and an ePDG or EasyDNS not owned by EasyManager, the call EasyManager makes is
the core's own:

```sh
curl -k https://192.0.2.10:8443/api/v1/ha/cluster/switchover \
  -H "Authorization: Bearer $CORE_TOKEN" -H 'Content-Type: application/json' \
  -d '{"pair":"epdg","node":"b"}'
# {"accepted":true,"reason":"..."}  or  {"accepted":false,"reason":"already active"}
```

The core's token must be an admin account's (`ha.write`): the owner token is, a read-only adoption
token is not (the cluster still shows; Make Active then answers with the core's `403`).

### API

```sh
curl -sk https://192.0.2.5:8443/api/v1/cluster/switchover \
  -H "Authorization: Bearer $EASYMANAGER_TOKEN" -H 'Content-Type: application/json' \
  -d '{"pair":"epdg","node":"b"}'
```

| Answer | Meaning |
|---|---|
| `200 {"accepted":true,"reason":...,"via":"https://192.0.2.10:8443"}` | The pair started the switchover. Poll `GET /cluster` (every 2 s for about 100 s) until the node's role is `active`. |
| `200 {"accepted":false,"reason":...}` | The pair refused (not caught up, not eligible, already active): nothing changed. |
| `502 cluster.core_refused` | The core refused the token (401, 403: it needs `ha.write`) or the call. |
| `502 cluster.core_unreachable` | No pinned core node could be reached. |
| `404 cluster.not_adopted` | No cluster is adopted. |

Every call is audited as `cluster.switchover` (who, pair, node, the core node it went through, the
result).

| Operation | Permission |
|---|---|
| `POST /cluster/switchover` | `cluster.control` |
| `POST /cluster/core-node` | `cluster.write` |
| `GET /cluster/alerts` | `cluster.read` |

## The core's two nodes

The core is a pair; a standby core answers `503` to everything but the cluster view. At adoption
EasyManager records both core nodes' API addresses from the cluster view (the adoption URL's port on
the other node's management address) and then:

- reads and switches through the **active** core node;
- moves to the other node on `503`, a failed connection or a `502` or `504` while reading;
- for a switchover, asks the other node only after a `503` or a connection that was never made.

The other node's certificate is pinned the same way as the first, once, in two steps:

```sh
# 1. A TLS handshake only: the answer holds the certificate to compare
curl -sk https://192.0.2.5:8443/api/v1/cluster/core-node -H "Authorization: Bearer $EASYMANAGER_TOKEN" \
  -H 'Content-Type: application/json' -d '{"node":"b"}'
# 2. The same with the fingerprint you compared
curl -sk https://192.0.2.5:8443/api/v1/cluster/core-node -H "Authorization: Bearer $EASYMANAGER_TOKEN" \
  -H 'Content-Type: application/json' -d '{"node":"b","fingerprint":"3F:9A:...:C2"}'
```

Until it is pinned nothing is sent to that node. **Core Access** on the Cluster page shows both nodes,
the one being read and each pin; **Reading From** also shows on EasyManager's own node card.

## Alerts

**Alerts** (under Monitoring) and the Overview list the cluster's active alerts, read-only, refreshed
with the poller: each pinned core node's HA alerts (`GET /api/v1/ha/status`), and what the cluster
view shows (a pair degraded, down or unreadable, a node in fault or silent, mixed versions, a BGP
session not established), plus EasyManager's own (the core cannot be read). Each row has severity,
product, node, since, and **Open** to the product's own page. `GET /cluster/alerts` serves the same.

EasyManager is the cluster alert engine: Telegram, email, webhook, Slack and ntfy channels, rules, acknowledge and silence are described in [Alerts](alerts.md).

## EasyManager's own node

The node card for EasyManager (Cluster, Nodes list) shows its version, uptime, whether its database
answers, whether the last poll of the core worked, and which core node it reads from.

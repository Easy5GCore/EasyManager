# Central logging

EasyManager keeps one log of the whole cluster: every core, EasyIMS, EasyDNS and ePDG node, and EasyManager's own host. The **Logs** page shows it live, filtered by product, node, unit, function, priority and text (with quick filters for a SIP Call-ID, a subscriber and an IP address), and it can be shipped on to your own syslog servers.

## How each node's log arrives

| Node | How | What |
|---|---|---|
| Core, EasyIMS, EasyDNS (both nodes, active and standby) | EasyManager reads the node's own log through its API with the owner token, about once a second (`GET /api/v1/logs?fn=system&after=<cursor>`), and resumes from where it stopped after a restart | The node's whole journal: every product function, every other unit (`system`), and the kernel |
| ePDG (each node) | The node's rsyslog sends to EasyManager by syslog, TCP port **5514** (LF-framed or octet-counted, RFC 3164 or RFC 5424) | Everything rsyslog sees on the node |
| EasyManager | EasyManager follows its own host's journal | Every unit and the kernel |

Nothing is set up by hand:

- **Core, EasyIMS and EasyDNS**: nothing is changed on the nodes. EasyManager needs to **own** the product (see [Ownership](ownership.md)); a product it does not own is listed with the reason and is not read. A node of an earlier release that has no `system` function is read with what it offers (its own services) and says so on its source.
- **ePDG**: for every node EasyManager has claimed, it keeps a destination named `easymanager` in the node's log shipping (`GET/PUT /api/v1/logs/destinations` on the node's management API): EasyManager's management address, port 5514, TCP. Your own destinations on the node are kept as they are. When the node is released, EasyManager removes its destination first.
- **Firewall**: EasyManager opens TCP 5514 in its own firewall to the ePDG nodes' addresses only (management, transit and loopback), and follows them when they change. A sender that is not an ePDG node of the cluster is refused at once and counted.

## Sources

The **Sources** tab lists every node with its state: **Receiving** (read in the last 15 seconds; an ePDG node: connected, or a message in the last 5 minutes), **Silent**, **Error** (with the last error) or **Pending**, the rate per minute, the entries received and dropped, and a note when something was repaired. **Repair** applies EasyManager's side again at once: on an ePDG node it checks and sets the `easymanager` destination; on a core, EasyIMS or EasyDNS node it reads the log now.

## Storage and retention

The log is kept in its own database on EasyManager's disk (`/var/lib/easymanager/central-log`), separate from EasyManager's main database. Entries are stored in daily buckets with a text index; retention drops the oldest buckets whole:

| Setting | Default | Limits |
|---|---|---|
| Maximum size | 2048 MiB | At least 64 MiB, and never more than the disk can hold while keeping a reserve free (10 percent of the disk, at least 1 GiB). A size that would fill the disk is refused. |
| Maximum age | 30 days | 1 to 3650 days |

The **Settings** tab shows the size in use, the entries, the oldest and newest, and the disk's free space. If the disk gets nearly full anyway (less than half the reserve free), new entries are dropped and counted until there is room again; EasyManager itself keeps running.

On an EasyManager pair, the log is kept by the active node: after a switchover, the new active node starts its own log from the nodes' newest entries.

## Shipping to your syslog servers

The **Shipping** tab sends the merged log on to syslog servers, each with its own filter (products, nodes, highest priority):

| Field | Values |
|---|---|
| Transport | `udp` (one datagram per message, RFC 5426), `tcp` (octet-counted, RFC 6587), `tls` (RFC 5425, with an optional CA bundle and client certificate for mutual TLS) |
| Format | `rfc5424` (each entry's own host name and program, with its product, node, function and unit as structured data `easymanager@32473`), `rfc3164`, or `json` (one object per message) |
| Facility | Written into every message, or each entry's own |
| Backlog | Entries kept waiting while a server is unreachable (default 200,000); past that the oldest are skipped and counted as dropped |

A new destination starts with what arrives from then on. **Test** sends one message at once and shows the server's answer. The TLS material is write-only: it is stored encrypted and never shown again. A destination on EasyManager's own address and port 5514 is refused (it would ship the log into itself).

Shipping here sends every node's entries. The log destinations on the **System** page ship only EasyManager's own host, by its rsyslog.

## API

| Call | What |
|---|---|
| `GET /api/v1/logs/central` | A page of entries, oldest first: the newest by default, `before=<cursor>` to scroll back, `after=<cursor>` to catch up. Filters `product`, `node`, `host`, `unit`, `fn`, `prio`, `since`, `until` (RFC 3339 or a time back from now such as `15m`, `1h`, `7d`), `q` (with `re=1`: an RE2 expression), `callid`, `sub`, `ip`; `limit` 1 to 5000 |
| `GET /api/v1/logs/central/export` | The same filters, as JSON lines (`format=jsonl`) or RFC 5424 text (`format=syslog`) |
| `GET /api/v1/logs/central/facets` | The products, nodes, hosts, units and functions seen in the last 24 hours |
| `GET /api/v1/logs/central/sources`, `POST .../sources/{id}/repair` | Every node's feed; repair one |
| `GET/PUT /api/v1/logs/central/settings` | Retention |
| `GET/POST /api/v1/logs/shipping`, `GET/PUT/DELETE /api/v1/logs/shipping/{id}`, `POST .../{id}/test` | Shipping destinations |

Live over the WebSocket (`/api/v1/ws`):

| Topic | Events |
|---|---|
| `logs.central:?<the query's filter>` | Type `entries`, data `{entries: [...], skipped: N}`, at most every 250 ms; `skipped` counts matching entries left out to keep up (read them with the query) |
| `logs.sources` | Type `sources`, every node's feed every 2 seconds |
| `logs.shipping` | Type `shipping`, the destinations with their status every 2 seconds |

Reading needs `system.read`; repair, settings and shipping need `system.write`. Every change is audited (never the TLS material).

## Example

Errors and worse from both EasyIMS nodes in the last hour, mentioning a subscriber:

```
curl -s -H "Authorization: Bearer $TOKEN" \
  "https://203.0.113.5:8443/api/v1/logs/central?product=ims&prio=3&since=1h&sub=001010000000001"
```

Ship everything of the ePDG nodes to a syslog server over TLS:

```
curl -s -X POST -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  https://203.0.113.5:8443/api/v1/logs/shipping \
  -d '{"name":"siem","host":"198.51.100.20","port":6514,"transport":"tls","products":["epdg"],"enabled":true,"ca_pem":"-----BEGIN CERTIFICATE-----\n..."}'
```

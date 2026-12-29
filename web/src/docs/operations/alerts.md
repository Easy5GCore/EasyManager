---
title: Alerts
summary: One alert engine for the whole cluster: every node's alerts, the cluster rules, Telegram and other channels, acknowledge and silence.
order: 10
routes: [/alerts]
tags: [alerts, Telegram, email, SMTP, webhook, Slack, ntfy, channels, rules, silence, acknowledge, hold-down, badge, status:alerts]
---

The alert engine watches the whole cluster from EasyManager and sends what it finds through the channels you set up. It reads every 5 seconds, so a problem is listed within seconds; a change is pushed live to the Alerts page and to the badge on the Alerts entry of the side menu (the number of alerts firing and not silenced, coloured by the worst severity).

## What it watches

| Rule | What |
|---|---|
| A node reports an alert | Every core, IMS, DNS and ePDG node serves its own `GET /api/v1/alerts/active` (service down, health, HA, disk, certificate expiry, NF metrics, IKE or SWm errors). The alert keeps the severity its node gave it. |
| Node does not answer | A node of a pair is in fault, or does not answer EasyManager. |
| Pair split, degraded or down | A pair is down, degraded or unreadable, or both nodes claim to be active. |
| BGP session not up | A core BGP session is not Established. |
| Owner record failing | EasyManager cannot write its owner record to a product it owns. |
| Certificate pin mismatch | A node presents a certificate other than its pin. |
| Backup failed | The latest cluster backup failed; it clears when a later one succeeds. |
| Upgrade failed | An upgrade job failed or was rolled back (one message). |
| Switchover happened | The active node of a pair changed (one message). |
| EasyManager's own alert | EasyManager cannot read the core, a disk is 85 percent full (95: critical), or its certificate expires in under 30 days (7: critical). |
| A network function is down (metrics) | The core's Prometheus cannot scrape a network function (`up == 0` for an `open5gs` target). |
| Radio network lost | No gNB is connected to the AMF (`gnb`), or no eNB to the MME (`enb`), although one was within the last hour. |
| Registrations or sessions dropped | The AMF's registered UEs (`fivegs_amffunction_rm_registeredsubnbr`) or the SMF's PDU sessions (`fivegs_smffunction_sm_sessionnbr`) fell by more than the **threshold** (default 50 percent) within 5 minutes. |
| A host's disk is nearly full (metrics) | A file system of an EasyIMS node is fuller than the **threshold** (default 90 percent). The core, DNS and ePDG nodes and EasyManager raise their own disk alert, so this rule does not repeat it. |
| A host's memory is nearly full | A host's used memory (`node_memory_MemAvailable_bytes`) is above the **threshold** (default 90 percent). |
| DNS answers SERVFAIL | BIND answers SERVFAIL (`bind_response_rcodes_total`) faster than the **threshold** (default 30 a minute), over 5 minutes. |

The last six are **metric rules**: EasyManager evaluates a query on the core's Prometheus (through the core's `GET /api/v1/observability/query`) every few seconds, and the rule's **threshold** is set beside its hold-down in the Rules section (or in `PUT /alerts/rules`). The hosts without a Prometheus of their own (the ePDG nodes and EasyManager's host) are read through their APIs and fed to the core's Prometheus, so the disk and memory rules cover them too.

Each rule has its own severity, **hold-down** (how long the condition must last before it is sent), **repeat** (a reminder while it lasts), a **resolved** message and the channels it uses (none chosen: every enabled channel). One alert is sent once: the same condition does not send again until its reminder is due.

## Channels

**Telegram**, **email (SMTP)**, **webhook**, **Slack** and **ntfy**. A channel's secret (the Telegram bot token, the SMTP password, a webhook URL) is write-only: it is stored encrypted, never shown again and never written to the audit or a log. **Test** sends a message and shows what the channel answered. **History** lists every delivery and whether the channel accepted it.

## Acknowledge and silence

**Acknowledge** stops the reminders of an alert until it clears (the resolved message is still sent). **Silence** holds back every message of the alerts it matches for a while (1 hour to 30 days): one alert, everything of a node (the key starts with `core-a/`, `ims-b/`, `epdg-a/` and so on), or a whole rule. Silenced alerts stay in the list, marked.

## Needs

Reading needs `cluster.read`; changing channels and rules, testing, acknowledging and silencing need `cluster.write`. A node's alerts are read with EasyManager's owner token, so a product EasyManager does not own yet is not read (its alerts show nothing, and its node-down state still comes from the cluster view). A core, IMS or DNS release that does not serve `/alerts/active` yet is skipped, and the core's own HA alerts stand in for it.

## API

`GET /api/v1/alerts/active`, `/alerts/history`, `/alerts/rules` (GET, PUT), `/alerts/channels` (GET, POST), `/alerts/channels/{id}` (PUT, DELETE), `/alerts/channels/{id}/test`, `/alerts/ack`, `/alerts/silences` (GET, POST) and `/alerts/silences/{id}` (DELETE). `GET /cluster/alerts` still serves the cluster view's own list (the Overview card).

## See also

- [The cluster view](/docs/cluster/cluster-view)
- [Control](/docs/cluster/control)
- [Users, roles and tokens](/docs/operations/users-roles-and-tokens)

---
title: Central logging
summary: Every node's logs shipped to EasyManager in real time, the Logs page, retention, and forwarding the merged stream to your own syslog servers.
order: 13
routes: [/logs]
tags: [logs, syslog, shipping, tls, retention, live, sources, rfc5424, rfc5425, call-id]
---

[Logs](/logs) shows the logs of every node EasyManager owns (the packet core, EasyIMS, EasyDNS and both ePDG nodes) and of EasyManager itself, in one place and in real time. Nothing has to be set up on a node by hand. EasyManager reads the packet core, EasyIMS and EasyDNS nodes itself through their APIs (about once a second, with its owner token), and the ePDG nodes send to it by syslog on TCP port 5514, through a destination named `easymanager` that EasyManager keeps on each ePDG node.

## Live

The **Live** section is a log viewer. New lines arrive at the bottom and the view follows them. Scroll up to read and it stops following; **Paused, N New** counts what has arrived since, and pressing it jumps to the end.

- **Product**, **Node**, **Unit** and **Function** (pick from what was seen in the last 24 hours, or type any name) and **Severity** narrow the stream. Severity shows the chosen level and everything worse.
- **Text** searches the message; the regex button treats it as a regular expression. **Call-ID**, **Subscriber** and **IP Address** find one call, one phone or one address across every node.
- **Time** set to a range turns the view into history: scroll up to go further back. Set it back to Live to follow again.
- A click on a line opens all its fields, with buttons to copy it. **Export** downloads what the filter matches as JSON Lines or syslog text.

The page keeps the newest 5,000 lines in the browser, so a long session stays fast; use history to go further back.

## Sources

One row per node, with **Receiving** (green) or **Silent** (red), the time of its last message, its rate, what was dropped and its last error. **Repair** applies EasyManager's side again at once: on an ePDG node it checks and sets the `easymanager` destination (for example after someone removed it); on a packet core, EasyIMS or EasyDNS node it reads the log right now.

## Shipping

**Shipping** forwards the whole merged stream to your own syslog servers: all nodes and EasyManager, each line keeping its real host name and unit. A destination has a server, port, transport (UDP, TCP or TLS), a format (RFC 5424, RFC 3164 or JSON), a facility, the products to send and the least severe priority to send. For TLS, the CA certificate, client certificate and client key are write-only: they are never shown again, and leaving a field empty keeps what is stored. **Test** sends one message; the table shows live status, lines sent, dropped and the backlog kept while the server is away.

The destinations in System, Logs send only EasyManager's own host journal; the ones here send the merged stream.

## Settings

The store keeps at most the **Size Limit** and **Keep For** days you set, and prunes the oldest lines past either. It is a separate database, not part of the cluster backup, and a size that would crowd the disk is refused. For example, a server at `203.0.113.10` port `6514` over TLS receives the same lines you see in Live.

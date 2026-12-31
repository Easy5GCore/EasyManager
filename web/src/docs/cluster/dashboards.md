---
title: Unified dashboards
summary: Every Grafana dashboard of the packet core, IMS and DNS, on every node, in one Cluster page.
order: 8
routes: [/cluster/dashboards]
tags: [dashboards, grafana, metrics, prometheus, kiosk, node A, node B, standby, search, folder, overview, time range]
---

**Cluster, Dashboards** lists every Grafana dashboard of the cluster in one place and shows the one you pick at full size inside EasyManager. It needs `cluster.read`, like the rest of the Cluster section. The Cluster section has a second column with its pages: **Cluster View** and **Dashboards**.

## Where the dashboards come from

The packet core, IMS and EasyDNS each run their own Grafana (with Prometheus) behind the product's own web UI. EasyManager reaches each one through its product proxy, signed in as you, over the product's pinned certificate (see [The single console](/docs/cluster/console)). Nothing is opened outside the proxy and Grafana's own login is never shown.

The list is not written anywhere: EasyManager asks each node's Grafana for its dashboards (its search) every 5 seconds, so a dashboard a product adds, renames or removes shows up by itself. The tree is **product, then Grafana folder, then dashboard**. The search box above it filters by title, folder and tag.

- **Packet Core, IMS, DNS**: each has a status chip, green **Live** with the number of dashboards, or red **Unreachable** with the reason when its Grafana does not answer, or red **No Active Node** when no node of the pair can serve. One product being down never hides the others. A product EasyManager does not own yet says so and links to [Adopt and Own](/adopt).
- **ePDG and EasyManager** have no Grafana of their own. Their host metrics are pushed into the packet core's Prometheus (job `cluster_hosts`), and the list says so.

## Nodes

A pair's **Node A / Node B** switch is above the dashboard. A node that is the pair's **standby** serves no pages (the same rule as the console), so its button is disabled and says why; the active node's Grafana is the pair's. After a switchover the page follows the roles within a few seconds. A single-node cluster shows one node per product and no switch. If a dashboard has a variable that chooses a node or host (named `node`, `host`, `hostname`, `nodename` or `server`), the page sets it to the selected node's host name; the provided dashboards choose a network function's instance with `instance`, which is left alone.

## Viewing

The dashboard is shown in Grafana's kiosk mode, in EasyManager's current theme (dark or light), with a **time range** control (15 minutes to 30 days) that sets Grafana's `from` and `to`. **Open in New Tab** opens the same dashboard in Grafana's own page (with its menu), through the same proxy and your session.

**Overview** shows each product's main dashboard on every node side by side: green tiles with the live dashboard, a blue **Standby** tile for a standby, and a red tile for a Grafana that does not answer. **Open** on a tile goes to that dashboard.

The address keeps the selection (`?p=core&n=a&d=<uid>&range=6h`), so it can be bookmarked or shared with someone who has the same permission.

> [!NOTE]
> Each node's Prometheus holds only its own metrics, so a standby's history is on the standby until it becomes active. The page does not copy metrics between nodes.

## See also

- [The single console](/docs/cluster/console)
- [The cluster view](/docs/cluster/cluster-view)

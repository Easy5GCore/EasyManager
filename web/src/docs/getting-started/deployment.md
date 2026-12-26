---
title: Deployment workflows
summary: The order to deploy an Easy5GCore cluster with EasyManager, all by API, and which setups are supported.
order: 4
tags: [deploy, deployment, workflow, order, HA, standalone, L3, L2, API, SSH, skill, Proxmox, VMware, P4, hand-over]
---

EasyManager is the start point of a deployment and ends up owning every pair. Every step is an API call: the hypervisor's API for the VMs, EasyManager's API, then each product's API. The full guide, with the calls, the reasons and the mistakes to avoid, is `docs/guides/deployment-workflows.md` in the EasyManager repository; the Easy5GCore Claude Code skill follows it. After the hand-over, automation configures every product through EasyManager's [API forwarder](/docs/cluster/api-forwarder) with a service-account token.

## The setups

| Setup | Status |
|---|---|
| HA cluster, L3, with EasyManager | **Recommended**: four pairs and EasyManager, nine hosts (ten with an EasyManager pair) |
| HA cluster, L3, without EasyManager | Supported: the packet core is the hub; adopt into EasyManager at any time |
| HA cluster, L2 | Not supported: every pair needs the routed network to decide who is active |
| Standalone, L3 or L2 | Secondary: one host per product, paired later if needed; EasyManager optional |

## The order

1. **Plan**: one service /24 per product (and one per node B), handed out from a start address such as `.30`; the router runs OSPF area 0 on the transit VLAN.
2. **VMs** through the hypervisor's API, EasyManager's first.
3. **EasyManager**: install with its own L3 network, the first administrator, an API token, and optionally [the second node](/docs/operations/high-availability).
4. **The packet core pair**, then **EasyDNS** (adopted by the core, which builds its network, pair and BGP), then the **IMS pair**, then the **ePDG pair** (the deploy kit), each through its own API.
5. **Links, SUCI keys and subscribers**, then **verify** every pair and the BGP sessions.
6. **Hand over to EasyManager**: [adopt](/docs/cluster/adopt-a-cluster), then [take ownership](/docs/cluster/ownership) of the core, IMS, EasyDNS (the transfer) and each ePDG node. Check that [Adopt and Own](/adopt) shows every pair **Owned**.

Ownership comes last because an owned product refuses configuration writes from its own administrators and tokens, and EasyManager does not yet forward token calls to the core, IMS or EasyDNS.

> [!NOTE]
> A few steps have no product API yet and run on the host through the hypervisor's guest agent API (no SSH): each product's first install, product upgrades (except the ePDG's), the ePDG kit's first install (its pairing is `POST /cluster/pairs/epdg/bootstrap`, and `install.sh --owner-preseed` claims the node at birth) and an ePDG node's owner code when no preseed was used (by design local to the node). On Proxmox one SSH command at first boot installs the guest agent itself. Creating the cluster's VMs from EasyManager is not built yet.

## See also

- [Install](/docs/getting-started/install)
- [Adopt a cluster](/docs/cluster/adopt-a-cluster)
- [Take ownership](/docs/cluster/ownership)

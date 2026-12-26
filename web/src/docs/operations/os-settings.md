---
title: OS settings
summary: The operating system of the EasyManager host and of the ePDG nodes from the GUI - host name and time, updates, reboot and shutdown, storage, SSH access, firewall, management network, services, logs and settings - with the automatic revert that keeps a mistake from locking you out.
order: 9
routes: [/system]
tags: [os, host name, time, ntp, chrony, updates, apt, reboot, shutdown, storage, swap, sysctl, ssh, firewall, management network, resolvers, services, logs, syslog, easymanager.yaml, system.write, system.power, confirm, revert]
---

EasyManager is the one place where the operating system of the hosts it owns is set. The same pages exist for EasyManager's own host (**System**) and for each ePDG node (the **Operating System** group of [the ePDG](/c/epdg), with its **Node A / Node B** switch). Both show the same panels, so what you learn once applies to both.

## How a change works

Every change is a **job**: the page sends the request, then follows the job once a second and shows its state, its progress and the tail of its log.

| State | Meaning |
|---|---|
| Queued, Running | The job has not finished. |
| Waiting for Confirm | The change is applied and counting down; keep it or revert it. |
| Done | The change is in place. |
| Failed | The host refused or could not apply it; nothing was left half-done and the error is shown. |
| Reverted, Canceled | The change was undone, by you or by the countdown. |

Three changes can cut you off from the host, so they wait for you: **SSH access**, **the firewall** and **the management network**. After they are applied a dialog asks **Keep These Settings?** and counts down 120 seconds. **Keep Settings** makes the change permanent; **Revert Now**, or the countdown reaching zero, restores the previous settings by itself. If the page stopped answering, wait for the countdown.

> [!WARNING]
> When the management address changes, the confirm must arrive on the **new** address: it proves the new path works. The dialog then shows a link to the same page on the new address (`https://<new address>:<port>/system?tab=network`). Open it and press Keep there; the pending change is shown on that page. If you never do, the old address returns when the countdown ends.

What each control needs: you see every page with `system.read`; saving needs `system.write`; reboot and shutdown need `system.power`. Controls you cannot use are shown off. See [Users, roles and tokens](/docs/operations/users-roles-and-tokens).

## Host name and time

[System, Host Name and Time](/system?tab=identity). **Host Name** is one DNS label; **Domain** gives the full name; **Time Zone** is an IANA zone. **Extra Hosts** are lines added to `/etc/hosts`; the loopback lines stay as they are.

**Time** shows the clock, whether it is synchronized and the offset. Settings: **Use the Ubuntu Pools**, the **NTP Servers** (each can be a pool, use NTS, or be preferred), the **Allowed Networks** that may use this host as an NTP server, and the **Local Stratum** (0 turns the local-clock fallback off). **Sync Now** asks chrony to synchronize right away. **Set the Clock** is for a host with no NTP source only.

## Updates and power

[System, Updates and Power](/system?tab=updates). The card lists the upgradable packages, the security ones, the held packages, whether a reboot is required and which services still run an old library. **Install Security Updates Automatically** is the policy. **Install Updates** runs in the background and can take minutes; **Restart Outdated Services** restarts the services that need it.

**Reboot** and **Shut Down** need `system.power`. A node that is the active one of a pair must hand over first: turn on **Switch Over First**, which makes the other node active before the power change starts (the page turns it on for you when the node refuses). **Force** skips the pair's safety check; use it only when the other node cannot take over.

> [!CAUTION]
> A shutdown is only offered once you type the host name, because the host can only be started again by its hypervisor.

## Storage

[System, Storage](/system?tab=storage). **Disks** shows size and free space. **Grow the Root File System** extends the partition and the file system into space the hypervisor added; the commands are shown first, and a root on LVM is not grown here. **Swap** is a swap file (at least 64 MB, leaving 512 MB free on the root) and the swappiness (0 to 100). **Kernel Parameters** are extra `sysctl` values written to a file of their own; the values the product sets itself are refused.

## Access

[System, Access](/system?tab=access). **SSH**: password login, root login (`prohibit-password`, `no`, `yes` or `forced-commands-only`) and the port. **Accounts** lists the accounts with their SSH public keys, `Sudo` and `Locked`. The change waits for a confirm for 120 seconds.

The page refuses to save when password login is off and no unlocked account has a key, because nobody could log in. Test a new login in a second window before you press Keep.

## Firewall

[System, Firewall](/system?tab=firewall). Modes: **Off** (no rules), **Appliance** (only the product's own ports are open, shown in the table) and **Scoped** (the management ports answer only the **Management Networks** you list). **Extra Open Ports** add rules by protocol, ports and source networks. The change waits for a confirm for 120 seconds.

A scoped mode with no management network is refused: the management API and SSH would answer nobody. Include the network you are connected from.

## Management network

[System, Network](/system?tab=network), below the L3 settings, and **Management Network** in the ePDG group. Addresses with their prefix length (or DHCP), gateway, MTU, DNS servers and search domains of the management NIC. The NIC itself cannot be changed. The change waits for a confirm for 120 seconds; see the warning above for a new address.

The same page holds the OSPF key, timers and cost of the transit link; see [The L3 network](/docs/operations/network).

## Services and logs

[System, Services and Logs](/system?tab=services) lists the host's services with **Start**, **Stop**, **Restart**, **Enable** and **Disable** (each runs as a job), a log viewer (service, number of lines, priority, since, optional follow) and the **Log Destinations**: syslog servers (UDP or TCP) every log is also sent to. On an ePDG node, **Log Destinations** also shows the audit and build log files.

## Settings

[System, Settings](/system?tab=settings) edits the keys of `/etc/easymanager/easymanager.yaml` the GUI may change: **Owner Web URL**, **Owner Caller Addresses**, **Log Level**, **Write Logs as JSON** and the **Fleet Service Interval**. Where the API listens is shown and never changed here.

## Best practices

- Keep a second session open when you change access, the firewall or the management network, and test before you press Keep.
- Change one thing at a time: a revert undoes the whole pending change.
- Set the management networks of a scoped firewall before you switch to it.
- Do the standby node of a pair first, then switch over, then the other node.

## See also

- [The L3 network](/docs/operations/network): the transit interface, OSPF and its authentication.
- [Jobs](/docs/operations/jobs): EasyManager's own background jobs.
- [Users, roles and tokens](/docs/operations/users-roles-and-tokens): `system.read`, `system.write` and `system.power`.
- [High availability](/docs/operations/high-availability): the pair and Make Active.

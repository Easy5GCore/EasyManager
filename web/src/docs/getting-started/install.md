---
title: Install
summary: The host EasyManager needs, how to install it from a release tarball, and what the installer sets up.
order: 2
routes: [/]
tags: [install, install.sh, tarball, release, Ubuntu 26.04, MariaDB, chrony, systemd-creds, KEK, setup token, upgrade]
---

EasyManager installs on one fresh Ubuntu 26.04 host (amd64) from a release tarball built from `main`. One VM is all it needs; a second VM makes it an active/standby pair ([High availability](/docs/operations/high-availability)).

## The host

| | Minimum |
|---|---|
| OS | Ubuntu 26.04 LTS, amd64 |
| CPU and memory | 2 vCPUs, 4 GB |
| Disk | 8 GB free on `/` |
| Network | A management address that reaches every cluster host's management address (TCP 8443 to the products and to the ePDG nodes' management API, 7846 to the ePDG controller's role port) |

## Installing

```sh
tar xzf easymanager-<version>-linux-amd64.tar.gz
cd easymanager-<version>-linux-amd64
sudo ./install.sh
```

The installer:

1. checks the host (release, memory, disk) and picks the web UI's address: `--listen ADDRESS`, or the address of the interface that holds the default route. EasyManager never listens on every address by default;
2. sets the OS update policy: security updates install by themselves, nothing restarts or reboots by itself;
3. installs MariaDB, chrony and FRR from the Ubuntu archive, and sets up crash recording;
4. creates the `easymanager` user, installs `easymanager-api` and `easymanagerctl`, writes `/etc/easymanager/easymanager.yaml`, and seals a fresh key-encryption key with `systemd-creds` (to the TPM when there is one): it encrypts the secrets EasyManager stores, the cluster's API token among them;
5. creates the database, starts `easymanager-api` and waits for it;
6. prints the web UI's address and the one-time **setup token**.

Options: `--port PORT` (default 8443), `--yes` (no question), `--force-os` (another release, unsupported).

## The routed (L3) network

A fresh install is **management-only**. To put EasyManager on the cluster's routed transit network at install time, add the transit options (all of the first four are needed; the installer applies them without the 120 second confirm, because it runs at the console or over SSH on management):

```sh
sudo ./install.sh --l3 --transit-if ens19 --transit 198.51.100.2/24 --gateway 198.51.100.1 \
  --service 203.0.113.30/32 [--mtu 1500] [--service-networks 203.0.113.0/24] [--ospf-area 0.0.0.0]
```

Without `--l3` an existing host's network is not touched. You can also set it up later in [System, Network](/system?tab=network); see [The L3 network](/docs/operations/network). The installer installs FRR (OSPF only) on every host so that the switch is possible.

## Upgrading

Run the new release's `install.sh` the same way. Configuration, the database and the key are kept; only `easymanager-api` restarts, and the cluster is not touched.

## See also

- [First setup](/docs/getting-started/first-setup)

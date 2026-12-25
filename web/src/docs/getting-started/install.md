---
title: Install
summary: The host EasyManager needs, how to install it from a release tarball, and what the installer sets up.
order: 2
routes: [/]
tags: [install, install.sh, tarball, release, Ubuntu 26.04, MariaDB, chrony, systemd-creds, KEK, setup token, upgrade]
---

EasyManager installs on one fresh Ubuntu 26.04 host (amd64) from a release tarball. One VM is all it needs: it is never paired.

## The host

| | Minimum |
|---|---|
| OS | Ubuntu 26.04 LTS, amd64 |
| CPU and memory | 2 vCPUs, 4 GB |
| Disk | 8 GB free on `/` |
| Network | A management address that reaches every cluster host's management address (TCP 8443 to the products, 7846 to the ePDG controller) |

## Installing

```sh
tar xzf easymanager-<version>-linux-amd64.tar.gz
cd easymanager-<version>-linux-amd64
sudo ./install.sh
```

The installer:

1. checks the host (release, memory, disk) and picks the web UI's address: `--listen ADDRESS`, or the address of the interface that holds the default route. EasyManager never listens on every address by default;
2. sets the OS update policy: security updates install by themselves, nothing restarts or reboots by itself;
3. installs MariaDB and chrony from the Ubuntu archive, and sets up crash recording;
4. creates the `easymanager` user, installs `easymanager-api` and `easymanagerctl`, writes `/etc/easymanager/easymanager.yaml`, and seals a fresh key-encryption key with `systemd-creds` (to the TPM when there is one): it encrypts the secrets EasyManager stores, the cluster's API token among them;
5. creates the database, starts `easymanager-api` and waits for it;
6. prints the web UI's address and the one-time **setup token**.

Options: `--port PORT` (default 8443), `--yes` (no question), `--force-os` (another release, unsupported).

## Upgrading

Run the new release's `install.sh` the same way. Configuration, the database and the key are kept; only `easymanager-api` restarts, and the cluster is not touched.

## See also

- [First setup](/docs/getting-started/first-setup)

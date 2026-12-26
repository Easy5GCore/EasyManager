# Installing EasyManager

This guide takes one VM from a base Ubuntu install to a signed-in EasyManager, ready to
[adopt a cluster](adopt-a-cluster.md). EasyManager is never in the cluster's data path. One VM is the
default; a second VM makes it an active/standby pair ([High availability](high-availability.md)). Where
EasyManager fits in a whole deployment, and in which order: [Deployment workflows](deployment-workflows.md).

The examples use documentation addresses: EasyManager at `192.0.2.5`, the packet core's nodes at
`192.0.2.10` and `192.0.2.11`.

## 1. Requirements

| | Minimum |
|---|---|
| OS | Ubuntu 26.04 LTS, amd64, freshly installed |
| CPU and memory | 2 vCPUs, 4 GB (recommended: 4 vCPUs) |
| Disk | 8 GB free on `/` (recommended: a 32 GB disk) |
| Access | `sudo` on the VM |
| Network | A management address that reaches every cluster host's management address; for the L3 network, a second NIC on the cluster's transit VLAN |

EasyManager talks to the cluster over its management network only:

| From | To | Port | What |
|---|---|---|---|
| Operators' browsers and scripts | EasyManager | TCP 8443 | The GUI and the API |
| EasyManager | The packet core nodes | TCP 8443 | The cluster view (`GET /api/v1/ha/cluster`), the owner calls, the console |
| EasyManager | EasyIMS and EasyDNS nodes | TCP 8443 | The owner claim, the owner calls, the console |
| EasyManager | The ePDG nodes | TCP 8443 | `easycore-epdg-api`, the kit's management API (the claim, then every ePDG call) |
| EasyManager | The ePDG nodes | TCP 7846 | The EasyCore-HA controller's read-only role, stored at adoption |
| The two EasyManager nodes of a pair | each other | UDP 51844, UDP 7843, TCP 8443 | The pair link (WireGuard), the heartbeat, joining |

## 2. Build the release

On a build machine with Go 1.27 or newer and Node.js 22 or newer:

```sh
git clone https://github.com/Easy5GCore/EasyManager.git
cd EasyManager      # main: there is no release yet
make dist
ls dist/    # easymanager-<version>-linux-amd64.tar.gz
```

`make dist` builds the GUI, embeds it in `easymanager-api`, builds `easymanagerctl`, and packs both
with the installer, the systemd unit and the default configuration.

## 3. Install

Copy the tarball to the VM and run the installer:

```sh
scp dist/easymanager-*-linux-amd64.tar.gz admin@192.0.2.5:
ssh admin@192.0.2.5
tar -xzf easymanager-*-linux-amd64.tar.gz && cd easymanager-*-linux-amd64
sudo ./install.sh
```

| Option | Meaning |
|---|---|
| `--listen ADDRESS` | The address the GUI listens on. Default: the address of the interface holding the default route. EasyManager never listens on every address by default. |
| `--port PORT` | The GUI's port (default 8443). |
| `--yes` | Don't ask for confirmation. |
| `--force-os` | Install on another Ubuntu release (unsupported). |
| `--l3 --transit-if IF --transit CIDR --gateway IP --service IP/32` | Also give EasyManager its own routed (L3) network: see [network.md](network.md). Optional: `--mtu N`, `--service-networks LIST` (default: the /24 of the service address), `--ospf-area AREA`. Applied without the confirm window. Without `--l3` an existing host's network is not touched. The recommended setup for a cluster. |
| `--answers FILE` | Unattended install from a JSON answer file (address, host name, time zone, a preseeded setup token hash, the L3 values, `join`). Implies `--yes`; flags win. See [Unattended install](unattended-install.md). |
| `--join` | Install this VM as the second node of an EasyManager pair: no L3 options (the running node brings the network); prints a one-time join code. See [High availability](high-availability.md). |

The installer:

1. checks the host and picks the GUI's address;
2. sets the OS update policy: security updates install by themselves, but needrestart only lists
   the services to restart and unattended-upgrades never reboots;
3. installs MariaDB, chrony and FRR (OSPF only; it has no configuration until the L3 network is applied) from the Ubuntu archive, and makes `systemd-coredump` record crashes
   within size caps;
4. creates the `easymanager` system user, installs `/usr/bin/easymanager-api` and
   `/usr/bin/easymanagerctl`, writes `/etc/easymanager/easymanager.yaml`, and seals a new
   key-encryption key with `systemd-creds` (to the TPM when there is one) into
   `/etc/easymanager/credentials/easymanager-kek.cred`. The key encrypts every secret EasyManager
   stores, the cluster's API token among them;
5. creates the `easymanager` database and its account (Unix-socket authentication, no password);
6. starts `easymanager-api`, waits for it and prints the GUI's address and the setup token.

The install log is `/var/log/easymanager-install.log`.

## 4. The first administrator

Open the printed address (`https://192.0.2.5:8443/`). The browser warns about the certificate until
you trust EasyManager's CA (step 5).

The **Welcome to EasyManager** page asks for the setup token, a username and a password (at least 12
characters). The installer printed the token; it is also on the VM, readable by root only:

```sh
sudo cat /var/lib/easymanager/setup-token
```

The file is deleted once the administrator exists. Then open **Profile & security** and add a
passkey or an authenticator app.

## 5. The certificate

EasyManager starts with a certificate from its own CA. On **System**, **Certificate**:

- **Download CA** and trust it in your browser or OS once; or
- **Issue From the EasyManager CA** for the names and addresses you use; or
- **Upload Your Own** certificate chain and key.

## 6. Next

- An API token for scripts and the skill: **Service Accounts**, or `POST /api/v1/tokens` with your session.
- Optional: the second node ([High availability](high-availability.md)).
- When the cluster is deployed: [Adopt a cluster](adopt-a-cluster.md), then [Ownership](ownership.md). The order of the
  whole deployment is in [Deployment workflows](deployment-workflows.md).

## Upgrading

Build the new release and run its `install.sh` the same way. The configuration, the database and
the key are kept, the schema is migrated, and only `easymanager-api` restarts. The cluster is not
touched. A pair is upgraded one node at a time, standby first: see [High availability](high-availability.md#upgrading).

## Troubleshooting

| Symptom | Check |
|---|---|
| The installer stops at "the web UI did not come up" | `journalctl -u easymanager-api -n 50` |
| `database unreachable` in the header | `systemctl status mariadb`; the account is `easymanager` over `/run/mysqld/mysqld.sock` |
| Lost the setup token before creating the administrator | Restart `easymanager-api`: while no administrator exists it writes a new token if the file is gone |
| Locked out | `sudo easymanagerctl user unlock USER`, `sudo easymanagerctl user reset-password USER`, `sudo easymanagerctl user disable-mfa USER` |
| Audit log integrity | `sudo easymanagerctl audit verify` |

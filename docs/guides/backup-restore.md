# Cluster backup and restore

EasyManager makes one backup of the whole cluster: every product's own full backup plus EasyManager's own database, sealed into a single encrypted file. You can store, download, inspect and schedule it, and restore chosen parts of it onto the running cluster. Deploying a brand new cluster from a backup belongs to the Deploy phase (P4) and is not built yet; every backup already carries the plan Deploy will read.

Open **Backups** in the EasyManager sidebar (it needs the `backup.full` permission, which only the admin role has by default: the file holds every key and subscriber of the cluster).

## What is in the file

`easycore-<cluster>-<UTC time>.easycore-backup` is a tar encrypted with [age](https://age-encryption.org) (a passphrase, or an age public key for scheduled runs). Inside:

| Entry | What |
|---|---|
| `manifest.json` | File format version, cluster name, creation time, EasyManager version, the cluster plan (pairs, nodes with host names, letters, management, transit and service addresses, product versions), and per part: product, node, file name, size, SHA-256 and the product's own backup format version. |
| `parts/dns.backup` | EasyDNS's full backup from its active node. |
| `parts/core.backup` | The packet core's (EasyOpen5GS) full backup from its active node: plan, network, subscribers, SUCI keys, links, secrets and its key-encryption key. |
| `parts/ims.backup` | EasyIMS's full backup from its active node: HSS, Kamailio, MMTel, SMSC, Asterisk and its key-encryption key. |
| `parts/epdg-a.backup`, `parts/epdg-b.backup` | The ePDG is per node, so both nodes are included: site settings, certificates, rendered configuration and HA keys. |
| `parts/easymanager.sql.gz` | EasyManager's own database (users, roles, tokens, owner tokens, schedules, audit, the cluster model). Job logs and sessions are left out. |

A part is only in the file when the product is part of the cluster, EasyManager owns it (it takes its backup with the owner token) and it answered. Otherwise the backup is **partial**: the part is listed in the manifest with its status (`skipped` or `failed`) and the reason, and the list shows it in amber. Nothing is silently missing.

### Passphrases

The outer passphrase (12 characters or more) encrypts the file and is never stored or logged. Each product's own backup inside is made under its own **random one-time passphrase** that EasyManager generates; it is kept only inside the encrypted manifest. This is safer than reusing the outer passphrase: the outer passphrase is never sent to five products, never appears in their job inputs or audit logs, and the copy a product keeps on its own disk (EasyManager deletes it after downloading) could not be opened with it. One passphrase still opens everything, because the part passphrases are inside the envelope.

### EasyManager's own database and its key

Owner tokens, provider credentials and API token material inside the database dump are encrypted at rest under EasyManager's key-encryption key (the KEK). The dump alone is useless without it. The KEK is a systemd credential, `/etc/easymanager/credentials/easymanager-kek.cred`, encrypted to the host (TPM-bound when there is one), so that file does not open on another machine. To keep the option of restoring EasyManager's database onto a **fresh** EasyManager, export the KEK once as root on this host, `systemd-creds decrypt --name=easymanager-kek /etc/easymanager/credentials/easymanager-kek.cred -`, and store the 64 hex digits next to the backup passphrase (never inside the backup). On the new host, encrypt it back with `systemd-creds encrypt --name=easymanager-kek`. Without the KEK, install a fresh EasyManager and claim the products again with new owner codes. EasyManager's own database is never restored onto the running EasyManager by the Restore wizard.

## Back up now

1. Backups, **Back Up Now**.
2. Type a passphrase twice (12 characters or more).
3. The progress card shows one row per part and updates live: Done, Not Included (amber) or Failed (red). The finished file appears in the list as Complete or Partial.

Only one backup or restore runs at a time.

## Inspect, download, delete, upload

- **Inspect** decrypts the file, checks every part's size and SHA-256, and shows the manifest: parts with versions, the cluster plan, and what a restore would do now. A wrong passphrase is refused. Nothing changes.
- **Download** saves the encrypted file as stored (compare its SHA-256 with `X-Backup-SHA256`).
- **Delete** removes it from this EasyManager.
- **Upload and Inspect** takes a file made elsewhere. After inspecting it, **Add to Stored Backups** keeps it in the list so you can restore from it.

## Schedule

Backups, **Schedule**: a daily or weekly run (UTC), how many scheduled backups to keep (manual and imported ones are never deleted), and an **age public key**. Scheduled files are encrypted to that key, so no passphrase is stored on EasyManager. Make a pair with `age-keygen`, paste the public key (`age1...`) and keep the private key (`AGE-SECRET-KEY-...`) safe: it is what opens the scheduled backups. To inspect or restore one, paste the private key text where the passphrase goes.

## Restore

**Restore** on a backup opens a wizard:

1. **Open the backup**: the passphrase (or age private key) is checked at once; a wrong one stops here, before anything changes.
2. **Choose the parts**. For each part you see what it changes, a warning, and the version check. Parts that cannot be restored say why (not in this backup, product not in the cluster now, or the backup was made by a newer version than the running one).
3. **Confirm** by typing `RESTORE`.

The restore is a job. Parts run in a safe order whatever you choose: EasyDNS, the packet core, EasyIMS, then the ePDG's standby node and then its active node. Each product's own restore is used (upload, verify, restore, follow), and each product makes a safety copy of itself first. The job **stops at the first part that fails**, so a later product is never restored on top of a half-restored one.

Before a part runs, the running product version must be the backup's or newer: a backup from a newer version is refused (upgrade first), an older one is migrated by the product.

> Restoring the core's subscribers and keys, or EasyIMS, while the cluster is live affects service: UEs may drop and re-attach, and registered users are interrupted. Do it in a quiet period. The standby node of a core, IMS or EasyDNS pair follows its active node by the pair's own replication; the ePDG standby is restored itself, first.

The restore signs everyone out of the restored product (its own behaviour); EasyManager keeps working with its owner token. Restoring a core onto a different host name than the one in the backup is refused by the product (it asks for the host name).

## Mock restore

**Mock Restore** on a stored backup (and after **Upload and Inspect**) shows what a restore would change, without restoring anything. Enter the passphrase; EasyManager sends each product's part, with its one-time passphrase from inside the file, to that product's active node (each ePDG node's part to that node) for a staged inspect, and the product lists its items: files, database records and secrets, each `changed`, `added` (in the backup, not on the host), `removed` (on the host, not in the backup, so a restore removes it), `kept` (the restore keeps the host's own) or `unchanged`.

The view has a section per part with counts, a table (item, kind, status, summary) showing only the changes by default (**Show All** adds kept and unchanged, and there is a text filter), and a click on a row opens a read-only side-by-side diff: **Now** on the left, **Backup** on the right.

- Secrets (keys, password hashes, tokens) are never shown. Each becomes `«secret 1a2b3c4d»` on both sides: the start of an HMAC-SHA256 under a key made for that preview and held in memory, so a changed secret differs and an equal one matches, and nothing about the value leaves the host.
- EasyManager's own database part is read from its dump as text and compared with a fresh read-only dump of the live database; nothing is loaded into a database. It shows users and roles, service accounts, API tokens, alert rules and channels, other settings, the cluster and node records and the stored secrets. It is not restored onto the running EasyManager; the comparison is for information.
- A part that fails (product unreachable, wrong part passphrase) shows its error and the others go on. A product too old to list items shows "Preview not supported by this version: upgrade it".
- Closing the view deletes every product stage. A preview also expires after 30 minutes; a new preview replaces your earlier one. It does not run while a backup or restore runs (409).

API: `POST /api/v1/backups/preview` `{id or upload, passphrase, parts?}` starts a job (`backup.preview`) and returns `{preview, job_id}`; `GET /api/v1/backups/preview/{preview}` returns the parts with counts and items; `GET .../preview/{preview}/parts/{part}/items/{id}` returns one diff (escape the id); `DELETE /api/v1/backups/preview/{preview}` discards it. All need `backup.full`; start and delete are audited.

## Deploy from a backup (P4)

The Deploy phase will take a backup as its source: the plan comes from the manifest (`plan` in the manifest and in the inspect answer: pairs, nodes with names, letters, addresses and versions), the operator changes only the hypervisor side, and each product is installed and then restored from its part instead of being set up fresh. The Backups page shows this as **Coming with Deploy (P4)**.

## API

All operations need `backup.full` and are audited (never with a secret).

| Operation | |
|---|---|
| `GET /api/v1/backups` | The stored backups with size, SHA-256, status and parts. |
| `POST /api/v1/backups` `{passphrase}` | Back up now: a job (`backup.cluster`), 202 with `job_id`. |
| `GET /api/v1/backups/{id}/download` | The encrypted file. |
| `DELETE /api/v1/backups/{id}` | Delete. |
| `POST /api/v1/backups/upload` | Raw body: a file made elsewhere; returns an upload id (kept an hour). |
| `POST /api/v1/backups/inspect` `{id or upload, passphrase}` | The manifest, verification and per-part restore hints. |
| `POST /api/v1/backups/import` `{upload, passphrase}` | Add an uploaded backup to the stored ones. |
| `GET`/`PUT /api/v1/backups/schedule` | The schedule. |
| `POST /api/v1/backups/{id}/restore` `{passphrase, parts, confirm:"RESTORE"}` | Restore chosen parts: a job (`backup.restore`). |

The websocket topic `backups` says when the list or the schedule changed; a job's progress is on `job:<id>`.

## What each product must allow

EasyManager calls each product's `POST /backups/full` (with a passphrase), `GET /jobs/{id}`, `GET /backups/full/{name}/download`, `DELETE /backups/full/{name}`, `POST /backups/full/inspect`, `POST /backups/full/upload` and `POST /backups/full/restore` with the owner token (`GET /backups/restore/status` takes the restore's own token). The owner account holds every permission on the packet core, EasyIMS and EasyDNS; the ePDG's management API takes `POST /api/v1/backups/full` (streamed) and `POST /api/v1/restore` (multipart) with its owner token.

Addresses in this guide's examples follow RFC 5737 (192.0.2.0/24, 198.51.100.0/24, 203.0.113.0/24).

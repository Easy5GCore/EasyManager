---
title: Backup and restore
summary: One encrypted backup of the whole cluster, its schedule, and restoring chosen parts onto the running cluster.
order: 7
routes: [/backups]
tags: [backup, restore, age, passphrase, schedule, partial, manifest, sha-256, inspect, download, upload, backup.full, backup.cluster, backup.restore, RESTORE]
---

[Backups](/backups) makes one backup of the whole cluster: each product's own full backup (the packet core, EasyIMS, EasyDNS and both ePDG nodes, taken from the active node through EasyManager's owner token) plus EasyManager's own database, sealed into one `.easycore-backup` file. It needs `backup.full`, which only admin has by default: the file holds every key and subscriber of the cluster.

## Back up

**Back Up Now**, type a passphrase twice (12 characters or more; it is never stored), and watch the progress card: one row per part, live. A product that is not part of the cluster, not owned or not reachable is left out and the backup is **Partial**, with the reason on its row. The passphrase is the only thing that opens the file; keep it apart from the file.

Inside, every product's backup uses its own random passphrase kept only in the encrypted manifest, so the outer passphrase is never sent to a product.

## Inspect, download, delete, upload

**Inspect** opens the file with the passphrase, checks every part's SHA-256 and shows the manifest: the parts with their versions, the plan (pairs, nodes, addresses) and what a restore would do. **Download** saves the encrypted file. **Upload and Inspect** reads a file made elsewhere; **Add to Stored Backups** keeps it in the list.

## Schedule

A daily or weekly run (UTC), keeping the newest N scheduled backups, encrypted to an **age public key** so no passphrase is kept here. Make the key pair with `age-keygen` and keep the private key: it opens scheduled backups (paste it where the passphrase goes).

## Restore

**Restore** opens a wizard: open the backup (a wrong passphrase stops here), choose the parts (each shows what it changes, a warning and the version check), type `RESTORE`. Parts run in a safe order: EasyDNS, the packet core, EasyIMS, then the ePDG's standby node and its active node. The job stops at the first part that fails. A backup made by a newer product version than the running one is refused.

Restoring the core's subscribers and keys, or EasyIMS, while the cluster is live affects service: do it in a quiet period.

EasyManager's own database is part of the file for disaster recovery and is not restored onto the running EasyManager. Its owner tokens are encrypted under EasyManager's key-encryption key (a systemd credential bound to the host): restoring the database onto a fresh EasyManager needs that key exported and stored safely too (see the Backup and restore guide), or the products are claimed again.

Deploying a new cluster from a backup comes with the Deploy phase (P4).

## See also

- [Jobs](/docs/operations/jobs)
- [Users, roles and tokens](/docs/operations/users-roles-and-tokens)

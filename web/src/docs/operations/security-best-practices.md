---
title: Security best practices
summary: How EasyManager protects the cluster's credentials, and the practices that keep the manager safe.
order: 4
routes: [/system]
tags: [security, hardening, TLS, certificate, CA, KEK, systemd-creds, TPM, secrets, token, pin, fingerprint, firewall, management network]
---

EasyManager holds the keys to the cluster's management: protect it like the cluster itself.

## How EasyManager protects the cluster's credentials

- **Encrypted at rest.** The core's API token is stored encrypted with a key-encryption key that `systemd-creds` seals to the host (to the TPM when there is one). The database alone does not reveal it.
- **Never shown, never logged.** The token is write-only in the API, scrubbed from job logs, absent from job input and from the audit log.
- **Pinned certificates.** EasyManager talks to the core only when it presents the certificate you confirmed at adoption; redirects are not followed.
- **Read-only.** This release sends only `GET` requests to the cluster.
- **Unprivileged.** `easymanager-api` runs as the `easymanager` user under a strict systemd sandbox; nothing in EasyManager runs as root.

## Practices

- **Keep EasyManager on the management network**, reachable only from operators' networks. It never listens on every address by default (`--listen`).
- **Give EasyManager its own core token**, from a service account with `automation-readonly`, bound to EasyManager's address, and rotate it.
- **Trust the GUI's certificate properly**: install the EasyManager CA, or issue or upload a certificate for the names you use (**System**, **Certificate**).
- **Require two-factor sign-in** and use personal accounts.
- **Verify the audit chain** periodically.

## See also

- [Adopt a cluster](/docs/cluster/adopt-a-cluster)
- [Users, roles and API tokens](/docs/operations/users-roles-and-tokens)

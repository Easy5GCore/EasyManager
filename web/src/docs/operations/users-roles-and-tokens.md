---
title: Users, roles and API tokens
summary: Accounts, the built-in and custom roles and their permissions, two-factor sign-in, sessions, service accounts and API tokens for automation, with least-privilege advice.
order: 2
routes: [/users, /service-accounts, /profile]
tags: [users, service account, automation-readonly, rotate, allowed sources, roles, permissions, RBAC, admin, operator, viewer, API token, emgr_, bearer, two-factor, MFA, TOTP, passkey, WebAuthn, password, session, lockout, least privilege, easymanagerctl, cluster.read, cluster.write, cluster.control]
---

Everyone who uses EasyManager signs in with their own account; what they may do is set by roles made of permissions. Scripts use API tokens, ideally issued to a service account. All of it is under Administration: **Users** (its Users, Roles and API Tokens sections) and **Service Accounts**.

## Permissions

| Permission | Allows |
|---|---|
| `system.read` | View the host, its certificate and versions |
| `system.write` | Issue or upload the GUI's certificate |
| `users.manage` | Manage users, roles, service accounts and API tokens |
| `audit.read` | Read and verify the audit log |
| `jobs.read` | View jobs and their logs |
| `cluster.read` | View the adopted cluster: pairs, nodes, roles, versions, the live view |
| `cluster.write` | Adopt a cluster (pin the core's certificate, store its token), confirm the core's second node's certificate, and forget it |
| `cluster.control` | Make Active: switch any pair over, through the packet core |

## Roles

The built-in roles can't be changed or deleted.

| Role | For | Permissions |
|---|---|---|
| **admin** | Full control | All |
| **operator** | Day-to-day operation | `system.read`, `audit.read`, `jobs.read`, `cluster.read`, `cluster.write`, `cluster.control` |
| **viewer** | Read-only access | `system.read`, `jobs.read`, `cluster.read` |
| **automation-readonly** | Machines: read everything, change nothing | Every `.read` permission |

In the **Roles** section, **New Role** makes a custom role from a name, a description and permissions.

## Users

The **Users** section (needs `users.manage`) lists each user with their roles, two-factor method, status and last sign-in; each row's menu edits roles and name, sets a password, resets two-factor, unlocks, disables and deletes. You can't delete or disable yourself, and the last active admin is protected.

- **Passwords**: at least 12 characters, stored as argon2id hashes.
- **Two-factor sign-in**: passkeys (recommended) or an authenticator app. The **Sign-in policy** can require it, and allow signing in with a passkey alone; its **History** puts an earlier policy back.
- **Sessions** last 12 hours and end after 30 minutes idle.
- **Lockout**: 10 failed sign-ins lock the account for 15 minutes.

On the host, as root:

```sh
easymanagerctl user list
easymanagerctl user disable-mfa USER
easymanagerctl user reset-password USER
easymanagerctl user unlock USER
easymanagerctl user create USER admin
```

## API tokens and service accounts

A token looks like `emgr_<8 hex>_<secret>`; only its hash is stored and it is shown once. Send it as `Authorization: Bearer emgr_…` to `/api/v1` (see [the API reference](/docs/api)).

A **service account** is an account for a machine: roles like a user, no password, only tokens. **Issue Token** sets a name, fewer permissions if wanted, an expiry, and **allowed sources** (addresses or CIDRs such as `192.0.2.10` or `198.51.100.0/24`). **Rotate** issues a new secret and revokes the old one at once or after a grace period; **Revoke** stops a token at once.

## Best practices

- One account per person; keep `admin` for the few who manage users.
- Require two-factor sign-in, and prefer passkeys.
- Give integrations a service account with `automation-readonly` or a narrow role, tokens bound to their source addresses, and rotate them.

## See also

- [Audit log](/docs/operations/audit)
- [Security best practices](/docs/operations/security-best-practices)

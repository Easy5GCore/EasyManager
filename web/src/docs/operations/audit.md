---
title: Audit log
summary: What the tamper-evident audit log records, how to search it and verify its hash chain.
order: 3
routes: [/audit]
tags: [audit, audit log, hash chain, tamper-evident, actor, action, verify, denied, cluster.adopt, cluster.forget]
---

The audit log records every change and every sign-in: who did what, to what, from where, and whether it worked. Each record is chained to the previous one with a SHA-256 hash, and the database refuses updates and deletions of audit records, so a deleted or altered record is detectable.

## What it records

Each record holds the time, the **actor** (a user, an API token or the system, with name and source address), the **action**, the **target**, the **result** (success, failure or denied), an error if any, and details. Secret values are never recorded.

| Area | Actions |
|---|---|
| Sign-in and access | `auth.login`, `auth.logout`, `auth.password_change`, `auth.policy_set`, `auth.totp_enable`, `auth.totp_disable`, `auth.passkey_add`, `auth.passkey_remove`, `auth.mfa_reset`, `setup.admin` |
| Users, roles, tokens | `user.*`, `role.*`, `token.*`, `service_account.*` |
| Cluster | `cluster.adopt` (with the core URL, the pinned fingerprint, the job and the counts; never the token), `cluster.forget` |
| System | `system.start`, `tls.issue`, `tls.upload`, `auth.rollback` |

Denied attempts are recorded too, with the result **denied**.

## The Audit Log page

[/audit](/audit) (needs `audit.read`) shows the newest records first, with filters on the action prefix (such as `cluster.`), the actor and the result. **Verify Chain** checks every record's hash; on the host:

```sh
easymanagerctl audit verify
```

## See also

- [Users, roles and API tokens](/docs/operations/users-roles-and-tokens)

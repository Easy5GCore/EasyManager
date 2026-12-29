---
title: First setup
summary: Creating the first administrator with the setup token, signing in, trusting the certificate and the next steps.
order: 3
routes: [/, /profile]
tags: [first setup, setup token, administrator, sign in, passkey, two-factor, certificate, CA]
---

## The first administrator

Open the address the installer printed. The **Welcome to EasyManager** page asks for the setup token, a username and a password (at least 12 characters). The token is on the host in `/var/lib/easymanager/setup-token`, readable by root only:

```sh
sudo cat /var/lib/easymanager/setup-token
```

It is deleted once the administrator exists. If the file is gone before that, restarting `easymanager-api` writes a new one.

## Your profile

**Profile & security** (bottom of the sidebar) changes your password and adds a passkey or an authenticator app. Add one now: turning on **Require two-factor sign-in** (Users page, Sign-in policy) needs it.

## The certificate

The GUI starts with a certificate from EasyManager's own CA. On **System**, **Certificate** section, download the CA and trust it in your browser or OS once, or issue a certificate for the names you reach EasyManager by, or upload your own.

## Next

- [Adopt a cluster](/docs/cluster/adopt-a-cluster): read an existing Easy5GCore cluster.
- [Users, roles and API tokens](/docs/operations/users-roles-and-tokens): accounts for your colleagues and your scripts.

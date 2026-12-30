---
title: Upgrades
summary: Upload a release once, upgrade each product pair standby-first by API, and upgrade EasyManager itself.
order: 8
routes: [/upgrades]
tags: [mmtel, upgrade, release, rollback, standby, make active, bundle, signature, sha-256, maintenance, cluster.control, hostjob]
---

EasyManager upgrades every product pair, and itself, by API: you upload a release once, it is verified, pushed to both nodes (they need no internet), the standby is upgraded first, Make Active moves the service, and the other node is upgraded. Nothing is run on a node by hand. The page is [Upgrades](/upgrades) in the EasyManager sidebar; every step is also an API call (see the end).

## The release store

A release is the tarball a product's `make dist` (or CI) builds. It carries `release.json`, a manifest listing every file with its SHA-256 (EasyCore-HA's release format: product, version, commit, `min_upgrade_from`, `pair_order`, `requires`), and usually `release.sig`, a detached ed25519 signature of that manifest.

`POST /api/v1/releases` streams the tarball to disk (up to 2 GiB) and verifies it:

- the manifest must list every file and nothing else (a tampered or extra file is refused);
- the release must be **signed** by a key in `/etc/easymanager/release-keys.d` (the signature inside the tarball, or sent in `X-Release-Signature`), or, **unsigned**, you pin its SHA-256 in `X-Release-SHA256` (a build you made yourself). Without either it is refused;
- `?product=` refuses a release for another product. The product comes from the manifest: `core` (EasyOpen5GS), `ims` (EasyIMS), `dns` (EasyDNS), `epdg` (the ePDG bundle) or `manager` (EasyManager).

A stored release has the id `<product>-<version>`. `GET /api/v1/releases` lists them, `DELETE /api/v1/releases/{id}` deletes one (not while an upgrade runs). Needs `cluster.control` (`cluster.read` to list).

## Upgrading a pair

On **Upgrades**, pick the release on the product's card and press **Upgrade Pair**. The card shows each node's role and installed release, the live service (sessions, registrations, calls, from the Overview) and what the switchover does to it. The confirm asks you to accept the interruption; you can set a ceiling ("stop if more are up than") that the job checks again just before the switch.

`POST /api/v1/cluster/upgrade {product, release, confirm: true, max_sessions?, max_calls?}` starts the job and answers `202 {job_id}`; follow it at `GET /api/v1/jobs/{id}` or the websocket topic `job:<id>`. The steps:

1. **Check both nodes and the release**: both nodes are read and healthy, one active and one standby, the release is for this product, is not a downgrade and passes `min_upgrade_from`.
2. **Push the release to the nodes**: uploaded to both nodes through their standby-scope API (the nodes verify it again themselves). Both or none.
3. **Turn maintenance on**: pair maintenance, so the pair does not switch by itself meanwhile.
4. **Upgrade the first node**: the standby. Its install runs detached and the node's API restarts; the job waits for it, and when the job record is lost in the restart it reconciles from the installed version.
5. **Check the first node**, then **check the quiet moment** (the ceiling above).
6. **Make Active**: the upgraded node takes over; the job waits for the service to come back.
7. **Upgrade the other node**, then **final checks and maintenance off**.

The first failure stops the job and leaves the pair in **maintenance** with the reason in the step: nothing is switched back by itself. Look at the step, fix it, and run the upgrade again: a node that already runs the release is skipped. A release whose manifest says `pair_order: active-first` upgrades the active node first and says so as an outage. A **single node** is upgraded in place and its service is down meanwhile (the confirm says so).

**Roll Back** (`POST /api/v1/cluster/upgrade/rollback`) uses the same order with each node's own rollback to its previous release.

Products that reach the nodes through EasyManager's owner token need it: **Adopt and Own** the product first. The calls count is not reported by the products yet, so the calls ceiling is not enforced for them.

## The ePDG bundle

The ePDG kit is a git checkout, so an ePDG release is a **bundle**: `make bundle` in the EasyCore-ePDG repo builds one tarball with the kit (a git bundle), the `docker save` images, the API binary, the controller binary (easycore-ha) and the manifest. Upload it like any release and choose it on the ePDG's upgrade page (**Upgrade From: Release Bundle**), or `POST /api/v1/epdg/upgrade {release, confirm: true}`. The nodes need no internet and no GitHub. The order is the kit's own (active node first, Make Active, other node); at the end, when the bundle carries a new controller, EasyManager restarts the controller on the old active node (now standby), a step of its own.

## EasyManager itself

`POST /api/v1/cluster/upgrade {product: "manager", ...}` upgrades EasyManager. A release is installed by the root helper, not by the API: the API queues a request in `/var/lib/easymanager/hostjobs`, `easymanager-upgrade.path` starts `easymanagerctl hostjob process` as root, and the install (`install.sh --yes --upgrade --offline` from the staged release) runs in its own unit and outlives the API's restart. It backs up the binaries (and a dump of the database), and if the API is not healthy on the new version afterwards it puts the old binaries back by itself. `GET /api/v1/system/upgrade` shows it as `{running_version, last}` (the shape the products answer; `last` carries `job_id`, `state`, `step`, `progress`, `log_tail`, `result`, `error`), `POST /api/v1/system/upgrade/rollback` puts the previous release back. The products' own `/system/releases` and `/system/upgrade` (core, EasyIMS, EasyDNS) are the calls EasyManager makes to their nodes, with the owner token, on the standby too.

- **Single EasyManager**: upgraded in place. The web UI is unavailable for about a minute; the cluster keeps running (EasyManager is never in its data path).
- **EasyManager pair**: the standby is upgraded first (through its token-gated `/system/releases` and `/system/upgrade`), then Make Active. The old active node is a read-only standby after that and cannot carry the job, so **the job ends at the switch** and says which node is left: run the upgrade again, on the new active node, to upgrade it. Because the other node is reached by API, give a bearer token, or `peer_token` (a service account with `system.write`; the database is replicated, so it is valid on the standby too). The token is used for this job only and never stored.

## The MMTel Server alone

The MMTel server (`easyims-mmtel`) is a component of EasyIMS with its own repository, [EasyCore-MMTel](https://github.com/Easy5GCore/EasyCore-MMTel). A new tag of it can be installed without an EasyIMS release. It runs on the **active** IMS node only, as one of the pair's active-only units; the standby has the build installed and the service stopped.

On **IMS**, **MMTel Server** shows each node's installed, running, previous and pinned build (tag, commit, schema), the service state and a picker of the tags of the repository. Tags of another schema are marked and cannot be picked: they arrive with an EasyIMS upgrade, because the schema is the one of `mmtel.yaml` and the store (`v0.N.x` reads schema N, a patch never changes it).

| Call | Does |
|---|---|
| `GET /api/v1/ims/mmtel` | Both nodes' installed, previous, pinned and running build, the service state, each node's role, and the tags (each marked `compatible` or not) |
| `POST /api/v1/ims/mmtel/upgrade {ref, expected_commit, confirm: true}` | Upgrade to a tag, as a job (`202 {job_id}`) |
| `POST /api/v1/ims/mmtel/rollback {confirm: true}` | Back to each node's previous build, as a job |

Follow the job at `GET /api/v1/jobs/{id}`. One job runs at a time (`409 cluster.mmtel_running`); `confirm` must be true (`422`). The upgrade runs in this order:

1. **Check every node and the tag**: both nodes are read and healthy, the tag is compatible, and its commit equals `expected_commit`.
2. **The standby first**: it builds the tag from the repository (about 30 s) and installs it. The service is stopped there, so nothing restarts.
3. **The active node, in place**: it builds and installs, and its MMTel service restarts once, for about 1 s. There is no Make Active. Calls in progress are not touched, because the TAS asks the server at call setup.
4. **Final checks**: each node reports the new build, and the active node's service is running.

A failure on the standby stops the job and leaves the active node untouched. A node whose restart fails switches back to its previous build by itself. Rollback uses the same order and takes a few seconds, because it only switches links.

Each node builds with the pinned Go toolchain and needs to reach github.com, go.dev and proxy.golang.org. An EasyManager component upgrade always builds from the repository; only an EasyIMS release install uses the build bundled in the release.

## Trusting keys

Put each trusted release public key in `/etc/easymanager/release-keys.d/` (one file per key). Each product node and the ePDG verify an uploaded release against their own key directory too (the ePDG: `/etc/easycore-epdg/release-keys.d`), so install the same public key there. `easymanagerctl release manifest|sign` writes `release.json` and `release.sig` for a tree (`make dist` runs the first).

## The API

| Call | Does |
|---|---|
| `GET/POST /api/v1/releases`, `DELETE /api/v1/releases/{id}` | The release store |
| `GET /api/v1/cluster/upgrade` | Every product's nodes, installed releases, live load and the running job |
| `POST /api/v1/cluster/upgrade` | Upgrade a product, as a job (`202 {job_id}`; one at a time, `409` otherwise) |
| `POST /api/v1/cluster/upgrade/rollback` | Roll a product back, as a job |
| `GET/POST /api/v1/system/upgrade`, `POST /api/v1/system/upgrade/rollback` | This EasyManager node's own install and rollback |
| `GET /api/v1/ims/mmtel`, `POST /api/v1/ims/mmtel/upgrade`, `POST /api/v1/ims/mmtel/rollback` | The MMTel server of the IMS pair, alone |
| `POST /api/v1/epdg/upgrade {release \| ref+expected_commit, confirm}` | The ePDG pair, from a bundle or a git ref |

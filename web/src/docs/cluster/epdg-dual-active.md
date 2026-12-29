---
title: ePDG dual-active mode and buckets
summary: Running both ePDG nodes at once, the SWu address buckets and which node holds each, the Buckets page, Switch Mode and its rollback, the Load Balancing settings (weights, hand-back, limits, overrides), the History of sessions, calls and moves, and how the dual-active pair is upgraded.
order: 7
routes: [/c/epdg/$]
tags: [ePDG, dual-active, active-active, buckets, SWu, drain, undrain, hand back, rebalance, switch mode, Wi-Fi Calling, serving, control role, AAA]
---

By default the ePDG pair is **active-standby**: one node serves every Wi-Fi Calling tunnel and the other waits to take over. In **dual-active** mode both nodes serve. The ePDG's SWu addresses are split into **buckets** (one address each, 2 to 16, an even number), each bucket is held by one node, and a phone reaches the ePDG through whichever address DNS gave it. The **control role** (the AAA address and `epdg-aaa`) stays active/standby: that node keeps the **Active** badge, and **Make Active** still switches it, from any host's diagram.

Nothing here changes an active-standby pair: a pair without a mode, or in active-standby, looks and behaves exactly as before.

## The Buckets page

Open [ePDG > Buckets](/c/epdg/buckets). It is live (at most a few seconds old).

- **Mode**: Active-Standby or Dual-Active, who holds the control role, and **Switch Mode**.
- **Node cards**: for each node, Ready, Sessions, Calls, Held (buckets) and Draining. **Serving** is green; Draining is amber; Not Ready is red.
- **Balance**: a bar of who holds how many buckets. Balanced means every bucket is on its preferred node.
- **Buckets table**: Address, Preferred node, Holder, State (Held, Adopting, Releasing, Moving, Free, Conflict, Pinned), Sessions, Calls and the Last Move, with a row action to move the bucket to the other node.
- **Page actions** (bottom bar): Drain Node, Undrain Node, **Hand Back Now** (every bucket back to its preferred node, now), **Rebalance Now** and **Restart ePDG**.

The 8-host diagram shows the mode under the ePDG header (`Mode: Dual-Active, Control: Node A`), **Serving** on the node that does not hold the control role, and a **Buckets** row on each card.

## Moves keep calls

Every move and drain is **call-free** by default: a bucket with an active call (or one that shares a subscriber with a call) stays where it is, and the answer lists it as left in place because of calls. **Force** moves it anyway and drops the calls; it needs the word `FORCE` typed in the dialog. Restart ePDG is **drained**: each node's buckets move to the other node first, the ePDG restarts, and the buckets come back.

Every action is audited as `epdg.bucket.<action>` and needs the **cluster control** permission. The API is `POST /epdg/buckets/{move,drain,undrain,handback,rebalance}` and `POST /epdg/restart`; the state is `GET /epdg/buckets`.

## Switch Mode

**Switch Mode** runs one EasyManager job that drives both nodes and the core plan; its steps are listed in the dialog before it starts, and the **preflight** shows for each node whether its kit has buckets, its mode, its control role, its health and `SWU_BUCKETS`. It needs EasyManager to own both nodes, a kit with buckets on both, the same `SWU_BUCKETS` on both (the first is `EPDG_IP`), and a healthy pair.

To dual-active: the control standby renders dual-active and serves; **Make Active** moves the control role to it (the tunnels reconnect once); the old control node renders dual-active; Hand Back Now returns each bucket to its preferred node; the **core plan** gets `ims.epdg_swu` (through the core's preview and deploy with `expect`) so DNS answers every bucket; final checks.

Back to active-standby: the core plan loses `ims.epdg_swu`, the job waits for DNS caches (default 5 minutes), drains the node that does not hold the control role, renders active-standby on it, makes it active, then renders active-standby on the other node.

**Rollback**: a failed step stops the job and the steps already done are undone in reverse order (the core plan is put back, the control role moves back, each node is rendered in its old mode). A step that fails undoes itself first. Check the job log, and both nodes on the Buckets page, afterwards.

## Upgrading a dual-active pair

The [Upgrade](/c/epdg/upgrade) page upgrades a dual-active pair node by node: the node without the control role first (drain, upgrade, wait until it serves, undrain, hand back), then the control role moves to it and the other node follows. Kits with and without buckets never mix in dual-active: the preflight refuses a node whose kit has none. Switching mode and upgrading never run at the same time.

## Switch Mode needs the new HA controller

Both nodes must run HA controller v0.6.0-aa.2 or newer (the Mode card lists each node's version); an older or stale controller blocks the switch with the reason. Each mode is rendered on the control standby only, with a controller restart, and every step waits for its conditions on both nodes before the next one starts. Make Active is asked only once the node that holds the role sees its peer standby, eligible, caught up and with the same identity. A pair whose nodes run different modes shows **Pair Mode: Mixed**: normal while Switch Mode runs.

## Load Balancing

Open [ePDG > Load Balancing](/c/epdg/load-balancing). It is the weighting of the two nodes and needs the pair in dual-active mode.

**How it works:** a call runs on the node that holds the phone's tunnel, and the tunnel lands on the node that holds the SWu address the phone connected to. So the weights act **when a phone attaches**: they decide how many buckets each node prefers, and so how many addresses each node holds. They never move a call in progress. A later release adds DNS steering and rebalancing toward the weights.

- **Weight Node A and Weight Node B** (0 to 100, a slider and a number). Node A prefers round(buckets x A / (A + B)) buckets, at least one per node with a weight above 0, none for a weight of 0. The page shows how many buckets each node will prefer before you save. The weights must not both be 0.
- **Auto Hand-Back**: off keeps the buckets where they are after a failover until you press Hand Back Now.
- **Hold-Down** (1 minute to 24 hours): how long a preferred node waits before it takes a bucket back.
- **Max Moves Per 10 Min** (1 to 100): bucket moves allowed across the pair, hand-backs and operator moves (not Force).
- **Call Quiet Window** (1 to 3600 seconds) and **Call Media Threshold** (bytes per second): how a bucket is found call-free.
- **Preferred Node Per Bucket**: choose a node for every bucket to replace the weights' split, or leave all on By Weight.

**Review & Deploy** shows what changes, writes the values on Node A and then Node B and applies them live: no restart, no dropped tunnel. The Buckets page shows each node's Weight, Target Share against Actual Share and the pair's Session Balance (target against actual, and how many points apart).

## History

Open [ePDG > History](/c/epdg/history). EasyManager reads both nodes' event feeds every second and keeps them in its own database, so the history survives a node restart (the nodes keep only a short in-memory ring).

- **Sessions**: one row per tunnel with the node and the SWu address it landed on, start, end, length and why it ended.
- **Calls**: one row per voice or video bearer, with the node, and **From**, **To** and **Result** taken from the matching EasyIMS call record (matched by the subscriber's number and the time overlap; Looking Up means EasyIMS has not reported it yet).
- **Moves**: every bucket event, with a gap row when a node's ring overwrote events before they were read.
- **Timeline**: pick a subscriber (or click one in a list) to see which node held the phone when, and its calls.

Filter by IMSI, MSISDN (looked up in the core's subscribers), node, address and time, and download any list as CSV. A tunnel whose end was never seen because its node failed or restarted is closed by EasyManager and marked Inferred. The **History Storage** card sets how many days and how many MB are kept (the oldest rows go first) and shows the state of each node's feeds; a node without a daemon (a control standby in active-standby mode) is shown as standby, which is normal.

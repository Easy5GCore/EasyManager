---
title: Jobs
summary: The long-running actions EasyManager records, their steps, events and logs.
order: 1
routes: [/jobs, /jobs/$id]
tags: [jobs, job log, steps, events, cluster.adopt, download log]
---

Every long-running action runs as a **job**: a list of steps, each with its events, from start to finish. [Jobs](/jobs) lists them, newest first (needs `jobs.read`); a job's page shows its status, who started it, its steps as a timeline with their events, and its input and result.

| Kind | What |
|---|---|
| `cluster.adopt` | Adopting a cluster: reading the core's view, storing the cluster, starting the live view. |

Secret values never reach a job: they are scrubbed from its events and never part of its input. **Download Log** saves the job's whole log as text.

## See also

- [Adopt a cluster](/docs/cluster/adopt-a-cluster)

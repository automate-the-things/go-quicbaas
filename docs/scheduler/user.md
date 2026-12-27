# Scheduler — User Guide

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Task-oriented guide to creating, inspecting and controlling scheduled jobs.
> Handler contracts and clustering internals live in `engineering.md` and
> `architecture.md`.

The scheduler runs work on a timetable: once at a moment, repeatedly on a cron
expression, or after a delay. Jobs are stored server-side and survive restarts,
and in a cluster each due run of a job starts on one node only.

## Prerequisites

- A running server with the scheduler enabled:

  ```yaml
  scheduler:
    enabled: true
  ```

  or `QUICBAAS_ENABLE_SCHEDULER=true` in its environment.
- A **registered job handler** for whatever the job is supposed to do. The
  scheduler does not run shell commands. A handler is either built into the
  server ([engineering.md](engineering.md#writing-a-handler)) or run by your own
  worker under a name that starts with `remote:`
  ([remote handlers](architecture.md#remote-handlers)). Creating a job whose
  handler is not registered succeeds, and the job then fails when it fires.
- Credentials carrying the per-verb permissions (`scheduler:create`,
  `scheduler:read`, `scheduler:trigger`, …). `api.md` maps each route to its
  exact `resource:action` pair.

## First run

```bash
# Create a recurring job.
quicbaas scheduler job create nightly-report --type recurring --schedule "0 2 * * *" --handler remote:reports.nightly

# See what is scheduled.
quicbaas scheduler job list

# Look at one job.
quicbaas scheduler job get <job-id>

# Run it right now without waiting for its schedule.
quicbaas scheduler job trigger <job-id>

# See what happened.
quicbaas scheduler job history <job-id>
```

Every verb after `create` takes a **job id**, not the job name. `list` is where
you get the id.

## Common tasks

### Check whether the scheduler is actually running

```bash
quicbaas scheduler status
```

It shows whether the engine of the node that answers is running, its counts and
its last tick. It does not show which node leads.

### Stop a job temporarily, then restart it

```bash
quicbaas scheduler job pause <job-id>
quicbaas scheduler job resume <job-id>
```

`pause` leaves the job in place and stops future runs. It works on a pending job;
a job that is running at that moment is refused, so try again when the run ends.

### End a job but keep its record

```bash
quicbaas scheduler job cancel <job-id> --reason "no longer needed"
```

No command stops a run in progress: it ends by itself or at the job's timeout.

| Verb | While the job runs | Future runs | Job still exists |
|---|---|---|---|
| `pause` | refused | none until `resume` | yes |
| `cancel` | refused | none; `resume` does not bring it back | yes |
| `delete` | refused without `--force` | none | no |

### Remove a job

```bash
quicbaas scheduler job delete <job-id>
```

## Where a job runs

The job's `node_affinity`, set through the [API](api.md#create), decides which node
runs it:

- **No node affinity (the default).** The job is cluster-wide and fires only on
  the leader node.
- **Node affinity set.** Only that node runs the job, leader or not. Use it for
  work that is local to one machine, such as its disk or a device.

A single node runs every job itself.

## Ownership and tenancy

A job carries an owner type — `system`, `tenant` or `delegated` — and, for
tenant-scoped jobs, a target tenant. One tenant cannot list, read or trigger
another tenant's jobs. A job you create as a tenant belongs to your tenant; only
a system caller creates `system` or `delegated` jobs. The owner type cannot be
changed later.

## Troubleshooting

| Symptom | Likely cause |
|---|---|
| Job never fires | The scheduler is disabled (`scheduler.enabled`), the job is paused, or its node affinity names a node that is down. Check `scheduler status` and `job get`. |
| Job fires and immediately errors | No handler is registered under the job's handler name. The scheduler accepts an unknown handler at create time and only discovers it at fire time. |
| Work was done twice | The run failed or was cut short by a server shutdown, and was repeated. Make the handler safe to run again. |
| A one-shot job stays `running`, then fails | Its handler starts with `remote:` and no worker reported a result before the timeout. |
| `job create` is denied for a handler name | The handler is one of the platform's own. |
| `job get` says `invalid job ID format` | You passed the job **name**; every verb after `create` takes the **id** from `job list`. |
| History is empty for a job that has clearly run | History is per job id. If the job was deleted and recreated, the new id has its own, empty, history. |
| `--transport quic` cannot connect | HTTP/3 uses the REST port over UDP and needs TLS. See [the multi-protocol API](../multiprotocol-api/architecture.md). |

## What this feature does not do

- **It does not execute arbitrary commands.** A job calls a handler:
  no shell and no container. Agent work runs through the
  [software factory](../software-factory/user.md).
- **It is not a workflow engine.** No job waits for another. A
  failed run is repeated until the firing has had `--max-retries` runs, the
  first one included.

## Placing workloads

The scheduler can also decide which node a workload runs on. You run the
workload; the scheduler picks the node and keeps the books.

1. **Register your nodes** with what they offer and anything you will want
   to select on: `scheduler node register n1 --capacity cpu_millis=8000
   --label zone=a --ttl 30`. Keep each node alive with `node renew` (or by
   registering again) inside the TTL; a node that stops renewing drops out.
2. **Place a workload**: `scheduler placement place web-1 --group web
   --resource cpu_millis=500`. Add constraints, affinity and spread with
   `--spec`. Asking again for the same workload returns the same answer.
3. **Run it** on the node the answer names.
4. **Release it** when it stops: `scheduler placement release web-1`.

To take a node out of service, `node cordon` it (no new workloads), or
`node drain` it and move each workload it lists: stop it, release it, place
it again. `node uncordon` puts it back.

| Symptom | Cause |
|---|---|
| "no feasible node" | Every node failed a filter; the message lists each node's reason. |
| "already placed on node … release it" | The workload's node is draining or its lease expired. Release, then place again. |
| A placement shows `orphaned: true` | Its node stopped renewing, or re-registered after its lease lapsed (a new incarnation, which is not running the workload). Release it and place it again. |
| Re-registering a node fails with `invalid request: node … is live with ttl_seconds N` | A live node keeps the TTL it registered with. Re-register with that TTL, or deregister (its placements become orphaned) and register with the new one. |
| Placement calls are denied | They need `placement:read`, `placement:place` or `placement:manage`, not the `scheduler:*` job permissions. |

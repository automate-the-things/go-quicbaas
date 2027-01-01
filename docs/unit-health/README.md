# Unit health

> **Status: NORMATIVE** · Last verified: 2027-01-01
> Planned. Only the part under [On main](#on-main) exists. Plan: [3536](../plans/3536.md).

## Scope

Probes and restart policy for unit containers. Readiness gates registration in the service registry and membership of the service address; liveness and startup probes drive restart or replacement by the rollout controller.

## On main

- The manifest of `pkg/serviceplane` carries `livenessProbe`, `readinessProbe` and `startupProbe` on a `main` or `sidecar` container, and `restartPolicy` (`Always`, `OnFailure` or `Never`) on the unit. A wrong probe is refused with a `ProbeError`.
- The node runs the readiness and startup probes of a service's containers (`pkg/server`). A service that sets one enters the registry at its first ready report, leaves it while it is not ready and returns when it is ready again. The instance of a filled rollout slot is probed too, and a slot switch waits up to five minutes for it to report ready; a slot that is not ready by then is not switched to, and the active instance keeps the name. A monitor started over a running instance, after the node starts again, reports the first threshold its readiness probe reaches, so a stale ready record is corrected. An `httpGet` or `tcpSocket` probe names the manifest's first port and needs a network policy other than `egress-none`.
- A container that exits, or fails its startup or liveness probe, makes its instance a failed one. The node withdraws the service's name from the registry, then does what `restartPolicy` says, `Always` when the manifest names none:

  | `restartPolicy` | Exit with code 0 | Any other exit, or a failed probe |
  |---|---|---|
  | `Always` | restarted | restarted |
  | `OnFailure` | halted | restarted |
  | `Never` | halted | halted |

  A restart replaces that one container in the instance's sandbox; the other containers, the endpoint and the identity stay. An instance whose sandbox is gone is launched again whole. Each attempt counts in the record's `restarts`, and a halted service carries the reason. The name returns as it does after a launch: at once, or at the first ready report when a readiness or startup probe is set.
- A failed probe is acted on at once. An exit that no probe notices is found by the node's recovery pass, which runs every minute, so a container that exits at once is restarted about once a minute.
- The deploy is refused, before anything is stored, for a network probe the node cannot reach and for any probe of a job.

## Acceptance

This feature is done when all of the following hold.

Liveness, readiness and startup probes run per container; an unready instance leaves the service registry and the service address; a failed instance is restarted or replaced as its restart policy says

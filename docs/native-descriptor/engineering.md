# Unit and native descriptor schema

> **Status: NORMATIVE** · Last verified: 2026-12-27
> Planned. What a service manifest holds today is under [On main](#on-main). Plan: [3533](../plans/3533.md).

The schema of the service manifest and of every other native descriptor. Rows
`services`, `native-descriptor`, `service-scale`, `unit-composition`,
`unit-health`, `service-jobs`, `unit-config`, `unit-identity`,
`unit-isolation`, `unit-supervision`, `static-units`, `writer-class` and
`plugin-kinds` cite it and do not restate it. The `quicbaas`
descriptor command, the import and the API front of plugin `quicbaas.kube`,
and plugin `quicbaas.delivery` will produce documents in this schema, and the
service plane will store nothing else.

Related contracts: the policy model ([service-policy/engineering.md](../service-policy/engineering.md));
the evidence and key-release protocol (planned in [go-xkms](https://github.com/automate-the-things/go-xkms/blob/main/docs/README.md));
the workload identity contract ([go-xkms workload identity](https://github.com/automate-the-things/go-xkms/blob/main/docs/workload-identity/engineering.md));
the plugin manifest ([plugin-manifest/engineering.md](../plugin-manifest/engineering.md)),
the extension host ([plugin-host/engineering.md](../plugin-host/engineering.md))
and the capability grant ([plugin-capabilities/engineering.md](../plugin-capabilities/engineering.md)).

## On main

The service plane takes the signed JSON `Manifest` of `pkg/serviceplane`. It
has no envelope, and its field names differ from §3 and §4.

| Field | Holds |
|---|---|
| `tenant`, `name`, `namespace` | The service. `namespace` is `default` when empty |
| `containers` | A list of `{name, role, image}`; the role is `main`, `init` or `sidecar`, and `image` is `{reference, digest, provenance}`, all three required. A `main` or `sidecar` container may have the probes of §4.1 |
| `restartPolicy` | `Always`, `OnFailure` or `Never`; `Always` when empty |
| `env` | A list of `{name, value}` or `{name, valueFrom}` |
| `volumes` | A list of `{name, mount_path, size_bytes}`, or a volume filled from `secret` or `parameters` |
| `policy` | `sandbox`, `mount` and `network`, each a policy name |
| `resources` | `milli_cpu` and `memory_bytes` |
| `ports` | As §3, but `protocol` is `tcp` or `udp` in lower case, and required |
| `role`, `placement`, `scale`, `rollout` | As §3 |
| `class` | `standard` or `broker`: the `privilegeClass` of §4 |

- The launcher runs the `init`, `main` and `sidecar` containers of a unit, and
  refuses more than one container when the engine has no sandbox. It delivers
  literal `env` values. It delivers parameter references and parameter volumes
  only to a unit of one container, on a node that measures its launches. It
  refuses secret references in `env`, secret volumes, probes and a restart
  policy.
- A change of a parameter marked `rollOnChange` rolls the service's current
  release again, when the service was rolled out as a signed `Release`.
- The plane serves one replica with `ab-switch` and refuses other values of
  `scale` and `rollout`.
- A policy name is a built-in one: `default` for `sandbox`; `ro-root` or
  `rw-root` for `mount`; `egress-none` or `egress-allow` for `network`.
- `JobManifest` holds a signed job (§5). `Plane.DeployJob` records it and files a
  scheduler job, whose built-in `service-job` handler runs it. No API or command
  deploys a job.
- `Release` (§8) is `kind`, `version`, `manifest`, `policy_digest`,
  `reference_values` and `provenance`, signed as one object.
- `pkg/writerclass` implements §1.4.
- `pkg/descriptor` holds the envelope of §1, the kind registry of §2, the
  signature check, and apply, diff and prune against a desired state kept in
  go-qrdb. `sdk/go/descriptor` exports the envelope and the registry. No server
  code uses the package yet: no built-in kind is registered, and no transport
  or command takes a descriptor.

There is no `quicbaas apply`, isolation class, unit class `process`, exposure or
static set. The node runs a manifest's probes and applies its `restartPolicy`
([unit-health](../unit-health/README.md#on-main)).

## 1. Envelope

Every descriptor is one JSON or YAML document with four top-level fields.

| Field | Type | Rule |
|---|---|---|
| `apiVersion` | string | `<group>/<version>`; the first version is `v1`. The service plane publishes the list of groups and versions it serves; a document with a group or a version not on the list is refused |
| `kind` | string | A kind in the kind registry of §2: built-in or registered. An unregistered kind is refused with a typed error naming the kind |
| `metadata` | object | §1.1 |
| `spec` | object | By kind, §3 to §7. An unknown field anywhere in the document is refused, never ignored |

A descriptor is not a Kubernetes object and no Kubernetes API serves it. Where
a field has the name of a Pod specification field it has that field's meaning;
§10 lists them.

**Versions.** Until the production release of the stack's version 1 the
schema may change, in a release candidate too, with no compatibility code.
From that release, a served
version changes only by adding optional fields with defaults that keep the
old meaning; removing or renaming a field, changing a default or tightening
validation needs a new version. A version stays served for the deprecation
period its release notes state, which adds to the minimum of SPEC row
`public-surface-stability` and never shortens it. A compatibility test in CI applies the
stored documents of every served version (SPEC row
`public-surface-stability`).

### 1.1 `metadata`

| Field | Type | Default | Validation |
|---|---|---|---|
| `name` | string | required | A DNS label: lower-case letters, digits and `-`, 1 to 63 characters, starting and ending with a letter or digit |
| `namespace` | string | `default` | A DNS label. Namespaces beginning `sys-` and `ext-` are reserved: `sys-` for the system tenant's services, `ext-` for plugin instances. A tenant's own descriptor that names one is refused |
| `labels` | map of string to string | empty | Keys and values as Kubernetes label keys and values. Labels are policy subjects ([policy model](../service-policy/engineering.md)) and are copied to every instance |
| `annotations` | map of string to string | empty | Free text for tools; never read by the service plane, never a policy subject |

The tenant is not a field: it is the tenant the document is applied in, and a
document cannot name another.

### 1.2 Names

- An object's full name is `<name>.<namespace>`, unique per kind in a tenant.
- A service's registered name is `<name>.<namespace>`.
- A service's workload identity is `spiffe://<tenant>/svc/<name>.<namespace>`:
  the tenant is the trust domain and `<name>.<namespace>` is one path segment.
  On main the form is
  `spiffe://<trust domain>/tenant/<tenant>/svc/<name>.<namespace>`, with one
  trust domain for the deployment.
- The identity name of a service is always its `<name>.<namespace>`. A
  workload imported from Kubernetes keeps its service account name as the
  service's `name`, so its identity is the same on every entry path; two
  workloads that shared a service account become one service or are refused
  by the importer.
- An instance's name is `<name>-<ordinal>.<namespace>`; ordinals start at 0.

### 1.3 Signature

A descriptor is applied only as a signed document, signed over its bytes as
submitted. The signer is one of two: the tenant's release signing key through
go-xkms (row `release-signing-key`); or, for a document inside an installed
package, the publisher key of that package, when the tenant's admission
policy names the publisher (row `plugin-admission`). No algorithm is fixed here: the signature scheme is an
identified parameter inside what is signed, negotiated per the cryptographic agility contract (planned in [go-xkms](https://github.com/automate-the-things/go-xkms/blob/main/docs/README.md)), and a
verifier never accepts a scheme outside the tenant's policy. Default envelope:
DSSE, the form in which the cluster manifest and image provenance are signed
(`pkg/provenance`). The same rule holds for every digest in this schema: a
digest string carries its algorithm identifier; default SHA-256. The
service plane verifies the envelope before it parses `spec`, stores the
envelope with the document, and refuses an unsigned document, a signature that
does not verify, and a signer that is neither the tenant's key nor a
publisher key its admission policy names. A descriptor set is a
list of signed documents; each is verified on its own.

### 1.4 Writer class

Every stored object records its writer class (row `writer-class`) in one
record type:

| Class | Written by | Who may change or delete it |
|---|---|---|
| `seed` | the signed seed, at first boot | nothing after first boot |
| `api` | an API client, such as an infrastructure-as-code provider | the API class |
| `descriptor` | an applied descriptor | apply and prune |
| `controller` | a reconciler, for an object it owns | that reconciler; deleting the owner deletes it |

The record carries an owner reference: the kind and full name of the object a
`controller`-class object was created for; it is empty in the other classes.
An object has one manager, and a write from another class is refused with a
typed error. Prune removes only objects of class `descriptor`.

## 2. Kinds

The kind set is a registry, not a list in code. A built-in kind is in the
platform's API group. A registered kind is in the API group of the plugin
that registered it, with a closed schema (row `plugin-kinds`), and is writable
in a tenant only while that plugin is enabled there; while the plugin is
disabled its objects stay readable. Parsing, apply, diff and
prune dispatch through the registry from the first kind built, so a
registered kind takes the same path as a built-in one.

The platform's API group is `quicbaas` and its first version is `v1`: a
document of a built-in kind says `apiVersion: quicbaas/v1`. The built-in kind
names are `Service`, `Job`, `Policy`, `Volume` and `Exposure`. A kind whose
row has not landed is not registered, and its documents are refused by name.

| Kind | `spec` | Row that serves it |
|---|---|---|
| `Service` | §3, with the unit template of §4 | `services` |
| `Job` | §5, with the unit template of §4 | `service-jobs` |
| `Policy` | A policy document: `kind`, `version` and `spec` of the [policy model](../service-policy/engineering.md) | `service-policy` |
| `Volume` | §6 | `orchestration-volumes` |
| `Exposure` | §7 | `native-descriptor`; enforced by the network under the node: `unit-network`, or go-trusted-platform |
| The package manifest | The [plugin manifest](../plugin-manifest/engineering.md) | `plugin-manifest`; a static set (§7a) is a package read from the node package, never applied through the API |

## 3. Service `spec`

| Field | Type | Default | Validation | Served by |
|---|---|---|---|---|
| `template` | unit template (§4) | required | §4 | `services` |
| `scale.replicas` | integer | 1 | 0 or more. Mutually exclusive with `scale.perNode` | `service-scale` |
| `scale.perNode` | list of placement constraints (§3.1) | absent | One instance on every node the constraints match | `service-scale` |
| `scale.stableIdentity` | boolean | false | Ordinal names are stable and each ordinal keeps its volumes; the rollout proceeds in ordinal order | `service-scale` |
| `scale.minAvailable` | integer | 0 | 0 to `replicas`. Honoured during drain and rollout | `service-scale` |
| `rollout.strategy` | string | `ab-switch` | `ab-switch` or `rolling` | `service-scale` |
| `rollout.maxSurge`, `rollout.maxUnavailable` | integer | 1, 0 | 0 or more, not both 0. Read only by `rolling` | `service-scale` |
| `placement` | object (§3.1) | empty | §3.1 | `services` |
| `role` | string | required | The name of a stored role of the tenant, built-in or not; deploy grants its RBAC to the service identity. A plugin instance's role is the role of its grant ([capability grant](../plugin-capabilities/engineering.md)) | `services` |
| `ports` | list of `{name, port, protocol}` | empty | `name` a DNS label unique in the list; `port` 1 to 65535; `protocol` `TCP` or `UDP`, default `TCP` | `services` |
| `policies` | list of policy names | empty | Each names a stored policy document of this tenant; a name that does not resolve fails the deploy | `services` |
| `declarations` | list of declaration digests | empty | Each is the digest of a signed declaration (go-xkms `manifest-declarations`). The list is bound into the descriptor digest; a declaration not listed is not attached to the release | `application-manifest-claims` |
| `manifestPolicy` | `{callers, callees, nodes}` | absent | Each member is the name of a stored manifest policy of this tenant; a name that does not resolve fails the deploy. `callers` and `callees` are the call policy; `nodes` constrains placement | `manifest-call-policy`, `manifest-placement` |

A service with `scale.replicas` 0 is deployed and stopped.

### 3.1 `placement`

Placement is declared in the placement engine's own terms
(`pkg/scheduler/placement`, `PlacementRequest`) with the engine's field names.
It is applied once per instance: the workload is the instance, the group is
the service's full name, and the labels are the metadata labels. The fleet
`PlacementSpec` of row `declarative-placement` is not used.

| Field | Type | Default | Validation |
|---|---|---|---|
| `constraints` | list of `{key, operator, values}` | empty | `operator` is `In`, `NotIn`, `Exists` or `DoesNotExist`; `values` is empty for the last two. A key may name a node label or an attested attribute |
| `affinity` | list of `{group, required, weight}` | empty | `group` is another service's full name |
| `anti_affinity` | list of `{group, required, weight}` | empty | The same |
| `spread` | `{topology_key, max_skew, required}` | absent | `max_skew` 1 or more |
| `strategy` | string | `spread` | `binpack` or `spread` |

Resources for placement are the sum of the template's container requests
(§4.2). Placement alone does not bind a workload to a hardware class: the
key-release policy of the secrets and volumes it uses does.

## 4. Unit template

One sandbox: one address, one identity, one network namespace.

| Field | Type | Default | Validation | Served by |
|---|---|---|---|---|
| `containers` | list (§4.1) | required | At least one container with role `main`; names unique | `unit-composition` |
| `volumes` | list (§4.3) | empty | Names unique | `services` |
| `class` | string | `container` | `container` or `process` (§4.5) | `unit-process-class` |
| `isolationClass` | string | `node` | `node` or `confidential-vm`; the hardware a `confidential-vm` unit runs on is selected by attested platform class, a value from go-xkms's registry of evidence formats, never a list in this schema; the aliases of row `unit-isolation` resolve to `confidential-vm` | `unit-isolation` |
| `restartPolicy` | string | `Always` for a service, `OnFailure` for a job | `Always`, `OnFailure` or `Never`; a job refuses `Always` | `unit-health` |
| `privilegeClass` | string | empty | Empty or `broker`; `broker` is admitted only for an operator's own services | `services` |
| `hostname` | string | the instance name | A DNS label | `services` |

### 4.1 Container

| Field | Type | Default | Validation | Served by |
|---|---|---|---|---|
| `name` | string | required | A DNS label | `services` |
| `role` | string | `main` | `main`, `init` or `sidecar`. `init` containers run in list order, each to completion, before any other starts; `sidecar` containers start with `main` and stop after it | `unit-composition` |
| `image` | string | required | A repository name with a digest (`name@sha256:...`). A tag without a digest is refused | `services` |
| `provenance` | string | empty | The digest of the image's provenance referrer; when empty it is looked up through the referrers API | `services` |
| `command`, `args` | list of string | the image's | none | `services` |
| `env` | list of `{name, value}` or `{name, valueFrom}` | empty | Names unique. `valueFrom` is §4.4 | A literal `value`: `services`; `valueFrom`: `unit-config` |
| `workingDir` | string | the image's | An absolute path | `services` |
| `resources.requests`, `resources.limits` | map of resource name to quantity | empty | Names `cpu`, `memory`, `pids`; quantities as Kubernetes writes them; a limit not below its request | `services` |
| `volumeMounts` | list of `{name, mountPath, readOnly}` | empty | `name` is a volume of the template; `mountPath` absolute and unique in the container | `services` |
| `livenessProbe`, `readinessProbe`, `startupProbe` | probe | absent | One of `exec`, `httpGet`, `tcpSocket`, with `periodSeconds`, `timeoutSeconds`, `failureThreshold`, `successThreshold`, `initialDelaySeconds` | `unit-health` |
| `securityContext.runAsUser`, `runAsGroup` | integer | the image's user, never host uid 0 outside a privilege class | 1 or more outside a privilege class | `services` |
| `securityContext.readOnlyRootFilesystem` | boolean | false | none | `services` |
| `securityContext.capabilities.add`, `drop` | list of string | empty | `add` only inside a privilege class | `services` |

A unit container always runs with no-new-privileges. `privileged`,
`hostNetwork`, `hostPID`, `hostIPC`, `hostPath` and host ports are not fields.

### 4.2 Resources

The placement resources of an instance are the sums of its containers'
requests, with an `init` container counted as the larger of itself and the
sum of the others. Limits become the container's runtime limits; the sum of
the limits is the sandbox's cgroup limit.

### 4.3 Volume

| Field | Type | Default | Validation | Served by |
|---|---|---|---|---|
| `name` | string | required | A DNS label | `services` |
| `claim` | string | absent | The name of a volume object (§6) of this tenant. With `scale.stableIdentity`, each ordinal gets its own volume, named `<claim>-<ordinal>` | `services` |
| `share` | string | absent | The name of a share of this tenant (row `file-service`). Every instance mounts the same share; the service's principal holds a grant on it | `file-mount` |
| `emptyDir` | `{medium, sizeLimit}` | absent | `medium` empty (node disk) or `Memory` | `services` |
| `secret` | secret reference (§4.4) | absent | Delivered as files, read-only | `unit-config` |
| `parameters` | parameter reference (§4.4) | absent | Delivered as files, read-only | `unit-config` |

Exactly one of `claim`, `share`, `emptyDir`, `secret` and `parameters` is set.

### 4.4 References to parameters and secrets

| Field | Type | Rule |
|---|---|---|
| `parameterRef.path` | string | A path in the tenant's parameter store |
| `secretRef.path` | string | A path in the tenant's secret store |
| `secretRef.version` | integer | Optional; the current version when absent |
| `rollOnChange` | boolean | Default false. When true a change of the referenced value starts a rollout |

A reference is resolved at launch, for that instance, after its launch is
measured. A secret is released to instances of the service only: against the
instance's launch measurement through go-xkms `attested-key-release` (row
`unit-identity`), and only when the service's role holds the RBAC grant on
the secret's path. A reference that does not resolve
fails the launch; nothing is started with a missing value.

The instance's identity certificate, key and trust bundle are not declared:
every unit, native or Pod, receives them at the path, under the file names
and with the renewal the workload identity contract fixes ([go-xkms workload identity](https://github.com/automate-the-things/go-xkms/blob/main/docs/workload-identity/engineering.md)). The node agent delivers
and renews them; a container never asks for them.

### 4.5 Unit class `process`

A unit of class `process` runs a signed binary as a host process under the
node agent's supervisor (rows `unit-process-class`, `unit-supervision`). It
has one container entry, whose fields change meaning as follows.

| Field | In a `process` unit |
|---|---|
| `image` | Not set |
| `binary.path` | Required: the absolute path of the binary in the node image or the node package |
| `binary.digest` | Required: the digest of the binary, with its algorithm identifier; the launch is refused when the file does not match |
| `command`, `args`, `env`, `workingDir`, `resources` | As for a container |
| `securityContext` | The capabilities, seccomp profile, uid, gid and the paths the unit sees come only from the unit's signed policy; the unit's view of the file system holds its program and those paths, read-only unless the policy says otherwise; a template that asks for more than the policy grants is refused at admission |
| `volumeMounts`, probes | Not set; readiness and watchdog use the supervisor's notify socket |

A `process` unit is a service or a job of the system tenant; any other
tenant's is refused. Its signed policy is a document of kind `process-unit`
([policy model](../service-policy/engineering.md) §2). It has loopback and no
other network interface unless its policy grants it the node's network. Its
program is one the node's signed list of programs names with its digest; a node
with no list that verifies refuses the class. Its cgroup is one leaf under the
agent's unit hierarchy. Its launch
measurement is the binary digest, the configuration hash and the policy hash,
recorded as a container's is. `isolationClass` must be `node`.

### 4.6 Supervision

Fields of the unit template read by the supervisor (row `unit-supervision`).

| Field | Type | Default | Validation |
|---|---|---|---|
| `supervision.restartBackoffSeconds` | `{initial, max}` | set by the agent | `initial` 1 or more, `max` not below `initial` |
| `supervision.restartBudget` | `{count, windowSeconds}` | set by the agent | A unit that restarts more than `count` times in the window is left down and reported |
| `supervision.watchdogSeconds` | integer | absent | When set, a unit that does not report on the notify socket within the interval is restarted |
| `supervision.after` | list of unit names | empty | Units of the same node that must be ready first; a cycle is refused |
| `supervision.cleanup` | list of strings | absent | The arguments with which the unit's own program is run when the unit is left down |
| `supervision.holdsProcesses` | boolean | false | The unit may hand the agent processes to hold; refused at admission unless the signed policy allows it |

The clean-up step runs under the unit's policy, one at a time, and is repeated
with the restart backoff until it exits with success or the unit starts again.
For a unit stopped because its value is no longer listed, the agent runs the
step of the newest release of the unit whose value the signed set lists; while
there is none, the unit's status is down and not cleaned.

A held process belongs to a unit and is no unit. The unit passes its pidfd on
the notify socket with a name that is unique in the unit; the agent moves it to
a control group leaf beside the unit's, writes the name, pid and start time to
the unit's state file, and gives the unit the names and pidfds of its held
processes at each start. The agent does not restart, measure or list a held
process as a unit. It ends one when its unit asks, when its unit is removed, and
at node shutdown, when the unit is given the time to end them first.

Stop, start and restart act on one unit and never on another unit or on the
agent.

### 4.7 Unit runtime contract

Every unit, of class `process` or `container`, native or Pod, first party or
not, receives the same three endpoints from the node agent, the inspection
bundle while its tenant has inspection switched on, and nothing else from the
host. This is the whole interface between a unit and its node; it is
stated here once (rows `unit-supervision`, `unit-process-class`,
`unit-identity`).

| Endpoint | What it is | Rule |
|---|---|---|
| Notify socket | A Unix datagram socket named in the unit's environment | The unit writes its readiness line and its watchdog reports to it; `supervision.watchdogSeconds` reads them |
| Identity files | The instance's key, certificate and trust bundle | At the path, under the file names and with the renewal the workload identity contract fixes ([go-xkms workload identity](https://github.com/automate-the-things/go-xkms/blob/main/docs/workload-identity/engineering.md)) |
| Inspection bundle | The tenant's inspection authority certificate, as a file of its own beside the identity files, present only while the tenant has inspection switched on for the unit (`traffic-inspection`). It holds no key and is never added to the trust bundle | The unit accepts an inspected outside host's certificate because it chains to this file; a host that is not inspected (the bypass list, a destination outside the tenant's document) presents its own certificate, which the unit checks against the roots it already uses for outside hosts, as with inspection off. The node agent places the file when inspection is switched on and removes it when it is switched off, and at once, with no wait for a refresh, when a control-plane member tells it on the node link that the tenant's inspection authority is destroyed |
| Host socket | A Unix socket, one per unit, served by the node agent | The only path from a unit to the host API. The unit connects with mutual TLS under its own identity; the SDK client reads the socket path and the identity files from the unit's environment |

A unit holds no other credential for the host and no in-process handle on it:
a first-party service reaches the host API through its host socket under its
own principal in every deployment mode, the all-in-one mode included (row
`system-units`).

## 5. Job `spec`

Served by row `service-jobs`.

| Field | Type | Default | Validation |
|---|---|---|---|
| `template` | unit template (§4) | required | `restartPolicy` is `OnFailure` or `Never` |
| `completions` | integer | 1 | 1 or more |
| `parallelism` | integer | 1 | 1 to `completions` |
| `backoffLimit` | integer | 6 | 0 or more |
| `activeDeadlineSeconds` | integer | absent | 1 or more |
| `schedule` | string | absent | A cron expression of the scheduler; when absent the job runs once on apply |
| `placement` | object (§3.1) | empty | The group is the job's full name |
| `role`, `policies` | as §3 | | |

## 6. Volume `spec`

The fields of `orchestration.VolumeClaim`, with one addition.

| Field | Type | Default | Validation | Served by |
|---|---|---|---|---|
| `sizeBytes` | integer | required | Above 0; a later apply may only grow it | `orchestration-volumes` |
| `fsType` | string | the provider's | A filesystem the node agent can make | `orchestration-volumes` |
| `replicas` | integer | 1 | 1 or more | `orchestration-volumes` |
| `encryptionClass` | string | `luks2` | `luks2` or `none`. A `luks2` volume is opened by the node agent as LUKS2 with a key of the tenant's own go-xkms store, obtained through go-xkms `luks-key-release`. `none` is written out by the tenant, and every read shows it. The class is fixed when the volume is made | `orchestration-volumes`; the `luks2` class with go-xkms `luks-key-release` |
| `releasePolicy` | string | the policy made with the volume's key | The name of a key-release policy in the tenant's own go-xkms store; refused with `none`. The policy made with the key releases it only to the node the volume is attached to, on that node's evidence | as `luks2` |

## 7. Exposure `spec`

Stored and served here; enforced by the network under the node. On a node
with no platform that is the node agent's path (row `unit-network`): `cluster`
and `headless` by the name lookup, `loadBalancer` ports and `routes` by the
host's listener. On a node with go-trusted-platform it is the platform's
`service-vip` and `service-ingress`. The document is the same on both.

A route's `host` is at or under one of the tenant's trusted domains (row
`trusted-domains`). An exposure the network under the node cannot serve is
refused with a typed error naming the field.

| Field | Type | Default | Validation |
|---|---|---|---|
| `service` | string | required | A service's full name in this tenant |
| `address` | string | `cluster` | `cluster` (a stable address in the tenant's network), `headless` (names resolve to ready instances) or `loadBalancer` |
| `ports` | list of `{name, port, targetPort}` | every port of the service | `targetPort` names a port of the service |
| `routes` | list of `{host, path, port}` | empty | HTTP routes by host and path prefix; `port` names a port of the service; `host` is one exact name. The proxy (row `reverse-proxy`) checks no caller on a route: a route that no `workload-network` document opens to a peer outside the tenant is refused |

## 7a. Static set

The units a node agent starts before the store is reachable (row
`static-units`). The static set ships in the node package as a package: its
manifest is the package manifest of the
[plugin manifest contract](../plugin-manifest/engineering.md), the same type
an installed plugin carries, and its units are service descriptors with the
unit template of §4. There is no second manifest type for the bootstrap set.

| In the package manifest | For a static set |
|---|---|
| identity | The node role the set is for, as the plugin id of the set; the agent starts only the id its configuration names. The publisher is the first-party publisher |
| units | Unit templates of class `process` or `container`; a container unit's image must be present in the node image, since no registry is reachable |
| start order | The order of the unit list; `supervision.after` also applies |

Rules:

- The manifest is signed by its publisher key as the plugin manifest contract
  says and verified against the publisher key pinned in the node's measured
  configuration. A manifest that fails verification starts nothing.
- On disk the package is a directory in the OCI image layout. It holds the
  images of its container units; every blob is read by digest.
- The agent's configuration names the set: `static_units.path`,
  `static_units.id` and `static_units.trust`, which is one public key or the
  two keys of a hybrid pair. Every key given must have signed.
- The digest of the signed manifest and the digest of the pinned keys are one
  entry of the measurement log, written before any unit starts. Each static
  unit is measured before it starts.
- One refused descriptor refuses the set. Refused in a static set: a secret or
  parameter reference, a volume claim, an image or a policy the package does
  not hold, and more than one instance on the node. An agent whose set is
  refused enrols and reports the reason.
- A static unit runs under the node's identity: the node answers for it in its
  log and its report. The unit receives no key or certificate of the node, no
  tenant secret and no service identity before the store and the Verifier are
  reachable. It gets its own identity when it is adopted, with no restart.
- Once the store is reachable the controller reconciles each static unit to
  its stored manifest: an equal unit is adopted without a restart, a
  different one is rolled out as any release is; one the store has stopped, or
  gives no instance on this node, is stopped. A static unit with no stored
  manifest keeps running and is reported; the node stores nothing.
- The image signature, provenance and cluster manifest checks of a launch are
  made when the unit is adopted; until then the set's signature is the
  approval.
- The last applied desired state of a static unit is kept on the node, so a
  unit that the store's reachability depends on restarts without the store. It
  is kept as the signed package it came from and verified again at each start.
  A kept package older than the one in the node image is not started, and a
  release the pinned publisher did not sign is not kept.

## 8. Release and instance records

These are stored records, written by the service plane, never by a descriptor.

**Release.** Immutable and signed as one object:

| Field | Holds |
|---|---|
| `service`, `namespace` | The service's name |
| `generation` | An integer that rises by one with every release of the service |
| `template` | The unit template as deployed, every image by digest |
| `policies` | The digest of every policy document in force for the service |
| `referenceValues` | The names of the reference values its launch measurements are appraised against |
| `provenance` | The provenance digest of every image |
| `descriptor` | The signed envelope of the document the release was made from, unchanged. When the platform's controller makes the release, the signature over the whole object is the controller's own and names it; the tenant's approval is this envelope |

One `Release` object serves service redeploys and node upgrades. The cluster
manifest lists the releases a cluster may run.

**Instance.** One record per running unit:

| Field | Holds |
|---|---|
| `service`, `namespace`, `ordinal` | Whose instance it is |
| `generation` | The release generation it runs |
| `node` | The node the placement engine chose |
| `sandbox` | The sandbox identifier |
| `address` | The address the sandbox network attachment returned |
| `identity` | The SPIFFE ID and the serial of its current certificate |
| `launchMeasurements` | One per container start, in order |
| `attestationResult` | The identifier of the node attestation result its identity was issued on (row `unit-identity`) |
| `manifestHead` | The digest of the attestation manifest head in force for the instance, as go-xkms issued it (row `unit-manifest-claims`) |
| `ready` | Whether the instance is registered; without probes, true once every `main` and `sidecar` container runs |
| `labels` | The metadata labels of the service |

The rollout controller acts on sets of instances by `generation`. The A/B
switch is two generations: the new generation starts and is appraised, the
registered name switches, and the previous generation is kept for rollback.

## 9. Validation and errors

- Validation runs on apply and on deploy, before anything is stored. It fails
  the whole document on the first violation; nothing is partly applied.
- A violation is an `InputValidationError` (`pkg/orchestration`) whose `Field`
  is the JSON path of the offending field (for example
  `spec.template.containers[1]`). Every transport maps it to its
  invalid-argument status.
- A field the running build does not serve is refused when it is present
  with a non-default value, never dropped; the error names the row that
  serves it.
- An unknown field, an unregistered kind and an `apiVersion` not on the
  served list are refused.
- Field names match in their exact letter case, and a field given twice in one
  object is refused, in JSON and in YAML.
- One submission is one UTF-8 document, at most 64 levels deep and 100000
  values with its YAML aliases expanded. A YAML merge key, a field name that is
  not a string, a tag JSON has no type for and a second document are refused;
  a YAML date is the text that was written.
- A namespace beginning `sys-` or `ext-` in a tenant's own descriptor is
  refused.
- A signature failure is refused before validation, with a
  `SignatureError` of `pkg/descriptor`.

## 10. Fields that are Pod specification fields

The names and meanings below are those of a Kubernetes Pod specification, so
a Pod translates field for field: `containers[].name`, `image` (always by
digest here), `command`, `args`, `env`, `workingDir`, `resources.requests`,
`resources.limits`, `volumeMounts`, `livenessProbe`, `readinessProbe`,
`startupProbe`, `securityContext.runAsUser`, `runAsGroup`,
`readOnlyRootFilesystem`, `capabilities`; `volumes[].name`, `emptyDir`;
`restartPolicy`; `hostname`.

| Pod specification | Here |
|---|---|
| `initContainers` | `containers` with role `init`, in the same order |
| a sidecar (an init container that keeps running) | role `sidecar` |
| `serviceAccountName` | none: the service is the identity |
| `nodeSelector`, `affinity`, `topologySpreadConstraints` | `placement` |
| `runtimeClassName` | `isolationClass` |
| a config map or secret volume, `envFrom` | `parameters`, `secret`, `valueFrom` |
| `persistentVolumeClaim` | `claim` |
| `privileged`, `hostNetwork`, `hostPID`, `hostIPC`, `hostPath`, `hostPort` | not expressible; the importer refuses them by name |

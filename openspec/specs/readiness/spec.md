# Readiness Specification

## READINESS-001__PURPOSE

Define the status conditions of the CR, what each condition measures, how fresh it is relative to the CR generation and what counts as degradation. Pod availability, client Service availability, rollout completion and JetStream availability are separate conditions with separate inputs.

## Requirements

### Requirement READINESS-002 READINESS-002__CONDITION-SET

The CR status SHALL contain `observedGeneration` and a list of conditions in the Kubernetes condition format (`type`, `status`, `reason`, `message`, `lastTransitionTime`, `observedGeneration`). The condition types SHALL be exactly:

| Type | Measures | Defined by |
|---|---|---|
| `Reconciled` | The last reconcile applied the desired objects without error or conflict | [RECONCILIATION-005](../reconciliation/spec.md#requirement-reconciliation-005-reconciliation-005__partial-reconcile-and-retry), [RECONCILIATION-006](../reconciliation/spec.md#requirement-reconciliation-006-reconciliation-006__name-conflict) |
| `PodsReady` | Server pods ready according to their readiness probe | READINESS-004 |
| `ClientServiceAvailable` | The client Service has ready endpoints | READINESS-005 |
| `RolloutComplete` | All pods run the current template revision and the reported NATS version | READINESS-006 |
| `JetStreamAvailable` | The JetStream meta group has a current leader reachable by a majority of servers; present only when JetStream is enabled | READINESS-007 |
| `Degraded` | At least one server or replica is not healthy although the cluster may still serve | READINESS-008 |
| `Ready` | Aggregate of the conditions above | READINESS-009 |

`lastTransitionTime` SHALL change only when `status` changes. The reasons of each condition are defined by [READINESS-012](#requirement-readiness-012-readiness-012__condition-reasons).

Basis: Upstream (Kubebuilder) — status conditions following Kubernetes API conventions ([EV-KB-02](../../traceability.md#traceability-002__pinned-evidence)); Proposed — the set.
Verification: test T-READINESS-002 (envtest: after reconcile the status contains exactly these types; a reconcile without status change keeps `lastTransitionTime`).

#### Scenario: Conditions present after first reconcile

- **WHEN** a three-server CR with JetStream is reconciled for the first time
- **THEN** the status SHALL contain the seven condition types, each with `observedGeneration` equal to `metadata.generation`

### Requirement READINESS-003 READINESS-003__FRESHNESS

The operator SHALL set `status.observedGeneration` and every condition's `observedGeneration` to the generation it evaluated. A consumer SHALL treat a condition whose `observedGeneration` is lower than `metadata.generation` as unknown. The health-derived conditions (`JetStreamAvailable`, `Degraded`) SHALL be re-evaluated at least every 60 seconds ([RECONCILIATION-009](../reconciliation/spec.md#requirement-reconciliation-009-reconciliation-009__reconcile-triggers)) and their message SHALL include the time of a NATS health read. While nothing else in the status changes, the operator SHALL rewrite that time only when it is at least 60 seconds old, so it may be older than the last read; a change of a condition is written at once.

Basis: Proposed.
Verification: test T-READINESS-003 (envtest: change the spec while the operator is paused; `Ready` keeps the old `observedGeneration`; after resume all conditions carry the new generation; unit: the time is kept for 60 seconds and rewritten after them).

#### Scenario: Spec changed

- **GIVEN** a CR at generation 4 with `Ready` `True` and `observedGeneration: 4`
- **WHEN** a client changes `spec.version` and the generation becomes 5
- **THEN** until the operator reconciles generation 5, every condition SHALL still show `observedGeneration: 4`
- **AND** after that reconcile every condition SHALL show `observedGeneration: 5`

### Requirement READINESS-004 READINESS-004__PODS-READY

`PodsReady` SHALL be `True` when the StatefulSet's `status.observedGeneration` equals its `metadata.generation` and `status.readyReplicas` equals `spec.replicas`; otherwise `False` with reason `PodsNotReady` and a message `<ready>/<desired> pods ready`, or `StoragePending` per [STORAGE-008](../storage/spec.md#requirement-storage-008-storage-008__storage-failure-reporting). It measures the pod readiness probe only ([READINESS-010](#requirement-readiness-010-readiness-010__pod-probes)).

Basis: Kubernetes — StatefulSet ready replica counts; Proposed.
Verification: test T-READINESS-004 (unit test with a StatefulSet status fixture: 3/3 -> True; 2/3 -> False `2/3 pods ready`).

#### Scenario: One pod not ready

- **GIVEN** a three-server CR
- **WHEN** the StatefulSet reports `readyReplicas: 2`
- **THEN** `PodsReady` SHALL be `False` with message `2/3 pods ready`

### Requirement READINESS-005 READINESS-005__CLIENT-SERVICE-AVAILABLE

`ClientServiceAvailable` SHALL be `True` when the client Service exists, is a managed object, and its EndpointSlices list at least one ready endpoint for port `nats`. It SHALL be `False` with reason `NoReadyEndpoints` otherwise. Fewer ready endpoints than servers SHALL NOT make it `False`; that case is reported by `Degraded`.

Basis: Proposed.
Verification: test T-READINESS-005 (unit test with EndpointSlice fixtures: 0, 1 and 3 ready endpoints).

#### Scenario: No ready endpoint

- **GIVEN** a CR whose pods are all not ready
- **WHEN** the operator evaluates conditions
- **THEN** `ClientServiceAvailable` SHALL be `False` with reason `NoReadyEndpoints`

### Requirement READINESS-006 READINESS-006__ROLLOUT-COMPLETE

`RolloutComplete` SHALL be `True` when the StatefulSet's `status.observedGeneration` equals its `metadata.generation`, its `currentRevision` equals its `updateRevision`, `updatedReplicas` equals `spec.replicas`, the partition is `0`, and every server reports the version in `status.version` equal to `spec.version` ([LIFECYCLE-005](../lifecycle/spec.md#requirement-lifecycle-005-lifecycle-005__version-verification)). During a rollout it SHALL be `False` with reason `RollingUpdate` and a message `replacing <pod>, <updated>/<desired> updated`, or `<updated>/<desired> updated` while no server is being replaced, for example when the cluster is created. When a rollout is held it SHALL be `False` with reason `RolloutBlocked` and a message that names why: the failing preconditions or the missing Secret ([LIFECYCLE-002](../lifecycle/spec.md#requirement-lifecycle-002-lifecycle-002__rollout-precondition)), or the server ([LIFECYCLE-004](../lifecycle/spec.md#requirement-lifecycle-004-lifecycle-004__rollout-halt-on-unavailable)).

Basis: Kubernetes — revisions, partition and updated replica counts of a StatefulSet rolling update ([EV-K8S-03](../../traceability.md#traceability-002__pinned-evidence)); Proposed.
Verification: test T-READINESS-006 (unit test with StatefulSet fixtures and a fake `/varz` source, the message during a step included).

#### Scenario: Message during a step

- **GIVEN** a three-server CR whose `X-2` was replaced
- **WHEN** the operator replaces `X-1`
- **THEN** `RolloutComplete` SHALL be `False` with reason `RollingUpdate` and the message `replacing X-1, 1/3 updated`

#### Scenario: Version mismatch after rollout

- **GIVEN** the StatefulSet reports all replicas updated and equal revisions
- **WHEN** one server's `/varz` still reports the previous version
- **THEN** `RolloutComplete` SHALL be `False` with reason `VersionMismatch` naming that server

### Requirement READINESS-007 READINESS-007__JETSTREAM-AVAILABLE

When JetStream is enabled, `JetStreamAvailable` SHALL be `True` only when a majority of the `spec.replicas` servers (1 of 1, 2 of 3, 3 of 5) answer `GET /healthz?js-meta-only=true` on the monitor port with HTTP 200 within 5 seconds. Otherwise it SHALL be `False` with reason `NoMetaQuorum`, or `HealthUnreachable` when the operator cannot reach the servers, with the NATS error text of each failing server in the message. `HealthUnreachable` SHALL be used only when no server that answered reports an error; when one server reports that it has no meta leader and the others are unreachable, the reason SHALL be `NoMetaQuorum`. Pod readiness, StatefulSet counts and endpoint counts SHALL NOT be inputs of this condition. When JetStream is disabled the condition SHALL be absent.

Basis: Upstream (NATS) — `js-meta-only` returns success only when the server has contact with a current meta leader and its meta layer has no write error and is not recovering ([EV-NATS-01](../../traceability.md#traceability-002__pinned-evidence)); Upstream (chart) — the readiness probe uses `js-server-only`, which skips every JetStream check ([EV-CHART-06](../../traceability.md#traceability-002__pinned-evidence)); Proposed — the majority rule. Crewlet input: Crewlet's `Available` is `True` as soon as one StatefulSet replica is ready, with reason `PartiallyReady`, and checks nothing in NATS ([EV-CREWLET-03](../../traceability.md#traceability-002__pinned-evidence)).
Verification: test T-READINESS-007 (unit tests with a fake health source for every row; e2e: stop two of three servers' JetStream by deleting pods; condition becomes `False/NoMetaQuorum` while the remaining pod is ready).

#### Scenario: Pods ready but no meta leader

- **GIVEN** a three-server CR whose three pods are ready
- **WHEN** two servers answer `js-meta-only` with HTTP 503 and the text `JetStream has not established contact with a meta leader`
- **THEN** `JetStreamAvailable` SHALL be `False` with reason `NoMetaQuorum` and the message SHALL contain that text for both servers
- **AND** `PodsReady` SHALL stay `True`

#### Scenario: One of three servers down

- **GIVEN** a three-server CR with a meta leader
- **WHEN** one server does not answer and two answer HTTP 200
- **THEN** `JetStreamAvailable` SHALL be `True` and `Degraded` SHALL be `True`

### Requirement READINESS-008 READINESS-008__DEGRADED

`Degraded` SHALL be `True` when at least one server does not answer full `GET /healthz` on the monitor port with HTTP 200 within 5 seconds, or `PodsReady` is `False`, or a referenced Secret of a running cluster is missing ([SECURITY-005](../security/spec.md#requirement-security-005-security-005__secret-deleted-while-running)). Its message SHALL name each failing server and the NATS error, for example `JetStream stream '<account> > <stream>' is not current`. It SHALL be `False` with reason `AllHealthy` when every server answers full healthz with HTTP 200.

Basis: Upstream (NATS) — full healthz checks, for each stream and consumer assigned to the server, that it is current ([EV-NATS-01](../../traceability.md#traceability-002__pinned-evidence)); Proposed.
Verification: test T-READINESS-008 (unit tests with a fake health source; e2e: R3 stream with one replica catching up after a pod restart reports the stream name until it is current).

#### Scenario: Replica catching up

- **GIVEN** a three-server cluster where server `X-2` has just restarted and an R3 stream replica on it is behind
- **WHEN** the operator reads full healthz of `X-2` and receives HTTP 503 with `is not current`
- **THEN** `Degraded` SHALL be `True` with a message naming `X-2` and the stream

### Requirement READINESS-009 READINESS-009__READY-AGGREGATE

`Ready` SHALL be `True` only when, for the current generation, `Reconciled`, `PodsReady`, `ClientServiceAvailable` and `RolloutComplete` are `True`, `JetStreamAvailable` is `True` or absent, and `Degraded` is `False`. Otherwise it SHALL be `False` with the reason of the first failing condition in that order.

Basis: Proposed.
Verification: test T-READINESS-009 (unit table test over condition combinations).

#### Scenario: Degraded cluster is not ready

- **GIVEN** all conditions are `True` except `Degraded`, which is `True`
- **WHEN** the operator evaluates `Ready`
- **THEN** `Ready` SHALL be `False` with reason `Degraded`

### Requirement READINESS-010 READINESS-010__POD-PROBES

Server pods SHALL use three probes on the monitor port. Their paths, periods and failure thresholds SHALL come from the values of the operator's Helm chart, `natsDefaults.probes.startup`, `natsDefaults.probes.readiness` and `natsDefaults.probes.liveness`, each with `path`, `periodSeconds` and `failureThreshold`; the CR has no probe fields. The chart SHALL pass these values to the controller so that a changed value restarts the operator, and the controller SHALL render them into the pod template of every CR it manages. The chart's default values SHALL be:

| Probe | `path` | `periodSeconds` | `failureThreshold` |
|---|---|---|---|
| startup | `/healthz` | 10 | 90 |
| readiness | `/healthz?js-server-only=true` | 10 | 3 |
| liveness | `/healthz?js-server-only=true` | 30 | 3 |

The operator SHALL accept any path in these values, `js-enabled-only` for the liveness probe included; the README warning below is the only guard. With the default liveness path the liveness probe does not depend on JetStream being enabled: a server whose JetStream is turned off keeps serving core NATS and is reported through `JetStreamAvailable` and `Degraded` ([READINESS-007](#requirement-readiness-007-readiness-007__jetstream-available), [READINESS-008](#requirement-readiness-008-readiness-008__degraded)), not restarted by kubelet.

Changing any of these values is a dangerous change. An operator upgrade that changes them changes the pod template of every CR in the watched namespaces, so every NATS server pod of every managed cluster is restarted. Each cluster restarts one server at a time under [LIFECYCLE-003](../lifecycle/spec.md#requirement-lifecycle-003-lifecycle-003__rollout-step-gating) and not at all while it is `Degraded` ([LIFECYCLE-002](../lifecycle/spec.md#requirement-lifecycle-002-lifecycle-002__rollout-precondition)); the clusters are not ordered among themselves.

Other chart values and the operator version can restart the servers in the same way ([LIFECYCLE-015](../lifecycle/spec.md#requirement-lifecycle-015-lifecycle-015__operator-uninstall)).

The README of the operator chart SHALL describe this behaviour and its reasons: the default values and where they come from; that changing any of them restarts every NATS server pod of every managed cluster on the next operator upgrade and is therefore a dangerous change; why the default liveness path is `js-server-only` and not the official chart's `js-enabled-only`, with the observed consequence below; and why the values live in the operator chart and not in the CR. The comment of `natsDefaults.probes` in the chart's `values.yaml` and the release notes of every operator version that changes a default SHALL carry the same warning.

Basis: Upstream (chart) — the startup and readiness paths and all timings ([EV-CHART-06](../../traceability.md#traceability-002__pinned-evidence)); Proposed (DECISION-14, accepted 2026-12-21) — the default liveness path differs from the chart's `js-enabled-only`; Proposed (DECISION-15, accepted 2026-12-21) — the values come from the operator chart, the restart behaviour and the README; Upstream (NATS) — `js-server-only` checks only that the server accepts connections; `js-enabled-only` additionally requires JetStream to be enabled; the plain path runs the full check ([EV-NATS-01](../../traceability.md#traceability-002__pinned-evidence)). Observed consequence of the `js-enabled-only` liveness probe: on full JetStream volumes kubelet restarts every server, each restart ends in a fatal `Can't start JetStream … no space left on device`, and the whole cluster, including core NATS, goes to `CrashLoopBackOff` ([EV-ORB-02](../../traceability.md#traceability-002__pinned-evidence)); a `max_file_store` equal to the volume size did not prevent it on an 8 MiB volume ([EV-ORB-03](../../traceability.md#traceability-002__pinned-evidence)).
Verification: test T-READINESS-010 (unit test of the rendered pod template with the default values and with changed values; chart test that the README, the `values.yaml` comment and the release notes template carry the warning; e2e: fill the JetStream volumes as in T-STORAGE-008 and check that the containers are not restarted and core NATS clients still connect; e2e: upgrade the operator with a changed probe period and check that every server of two CRs is restarted one at a time per cluster).

#### Scenario: Rendered probes

- **GIVEN** the operator installed with the chart's default values
- **WHEN** a CR is reconciled
- **THEN** the NATS container SHALL have the three probes with the default paths, periods and thresholds above
- **AND** no probe of the NATS container SHALL use `js-enabled-only`

#### Scenario: Probe value changed on operator upgrade

- **GIVEN** two `Ready` CRs `events` and `orders` with three servers each, managed by the operator with default values
- **WHEN** the operator is upgraded with `natsDefaults.probes.liveness.periodSeconds` set to `60`
- **THEN** the pod template of both StatefulSets SHALL carry a liveness period of 60 s
- **AND** every server of both clusters SHALL be restarted, one server at a time within each cluster

#### Scenario: JetStream turned off on a full volume

- **GIVEN** a `Ready` three-server CR with JetStream whose JetStream volumes become full
- **WHEN** the servers turn JetStream off
- **THEN** kubelet SHALL NOT restart the NATS containers for a failed liveness probe and core NATS clients SHALL still connect
- **AND** the CR SHALL report `JetStreamAvailable` `False` and `Degraded` `True` with the NATS error text

### Requirement READINESS-011 READINESS-011__POD-READINESS-IS-NOT-DATA-EVIDENCE

No requirement, condition or test of this contract SHALL use pod readiness, `PodsReady` or StatefulSet counts as evidence of JetStream availability or of data preservation. JetStream availability is evidenced only by [READINESS-007](#requirement-readiness-007-readiness-007__jetstream-available); data preservation only by NATS reads such as [STORAGE-009](../storage/spec.md#requirement-storage-009-storage-009__r3-write-and-read-after-recovery).

Basis: Upstream (NATS, chart) — the readiness probe path skips JetStream checks ([EV-NATS-01](../../traceability.md#traceability-002__pinned-evidence), [EV-CHART-06](../../traceability.md#traceability-002__pinned-evidence)); Proposed.
Verification: test T-READINESS-011 (review gate: every row of [traceability](../../traceability.md#traceability-003__requirement-matrix) whose requirement concerns JetStream or data names a NATS-level observation).

#### Scenario: Ready pod with lost stream quorum

- **GIVEN** an R3 stream on a three-server cluster where two servers lost their PVC data
- **WHEN** all pods pass the readiness probe
- **THEN** the acceptance evidence for the stream SHALL still be a NATS stream-info and read check, and `PodsReady` `True` SHALL not satisfy it

### Requirement READINESS-012 READINESS-012__CONDITION-REASONS

The conditions of [READINESS-002](#requirement-readiness-002-readiness-002__condition-set) SHALL use exactly these reasons. When several cases of one condition hold at the same time, the reason SHALL be the first of them in the order of the table:

| Condition | Status | Reason | When |
|---|---|---|---|
| `Reconciled` | `False` | `ReadFailed` | A read that protects data failed ([RECONCILIATION-005](../reconciliation/spec.md#requirement-reconciliation-005-reconciliation-005__partial-reconcile-and-retry)) |
| `Reconciled` | `False` | `ApplyFailed` | A managed object could not be written or removed |
| `Reconciled` | `False` | `SecretNotFound` | A mounted Secret or key is missing ([SECURITY-004](../security/spec.md#requirement-security-004-security-004__missing-secret)) |
| `Reconciled` | `False` | `NameConflict` | A foreign object has the name of a managed object ([RECONCILIATION-006](../reconciliation/spec.md#requirement-reconciliation-006-reconciliation-006__name-conflict)) |
| `Reconciled` | `False` | `StaleStorage` | PVCs of another cluster exist ([STORAGE-007](../storage/spec.md#requirement-storage-007-storage-007__stale-storage-guard)) |
| `Reconciled` | `False` | `ConfigurationPending` | A configuration change or a stage of it is not written or not loaded by every server ([LIFECYCLE-016](../lifecycle/spec.md#requirement-lifecycle-016-lifecycle-016__configuration-change-application)) |
| `Reconciled` | `False` | `SecretRotationPending` | A changed certificate or CA is not used by every server ([SECURITY-007](../security/spec.md#requirement-security-007-security-007__rotation-applied-signal)) |
| `Reconciled` | `True` | `Applied` | None of the above |
| `PodsReady` | `False` | `StoragePending` | A PVC is `Pending` ([STORAGE-008](../storage/spec.md#requirement-storage-008-storage-008__storage-failure-reporting)) |
| `PodsReady` | `False` | `PodsNotReady` | Fewer ready pods than `spec.replicas` |
| `PodsReady` | `True` | `PodsReady` | All pods ready |
| `ClientServiceAvailable` | `False` | `NoReadyEndpoints` | No ready endpoint for port `nats` |
| `ClientServiceAvailable` | `True` | `EndpointsReady` | At least one ready endpoint |
| `RolloutComplete` | `False` | `ScaleDownBlocked` | A condition of a scale-down is not met ([LIFECYCLE-010](../lifecycle/spec.md#requirement-lifecycle-010-lifecycle-010__scale-down-guard)) |
| `RolloutComplete` | `False` | `PeerRemovalPending` | Removed servers are still in the meta group ([LIFECYCLE-010](../lifecycle/spec.md#requirement-lifecycle-010-lifecycle-010__scale-down-guard)) |
| `RolloutComplete` | `False` | `UnsupportedUpgradePath`, `DowngradeNotAllowed` | The version path is not allowed ([LIFECYCLE-006](../lifecycle/spec.md#requirement-lifecycle-006-lifecycle-006__rollback)) |
| `RolloutComplete` | `False` | `RolloutBlocked` | A rollout is held before its first step or stopped at a server ([LIFECYCLE-002](../lifecycle/spec.md#requirement-lifecycle-002-lifecycle-002__rollout-precondition), [LIFECYCLE-004](../lifecycle/spec.md#requirement-lifecycle-004-lifecycle-004__rollout-halt-on-unavailable)) |
| `RolloutComplete` | `False` | `VersionMismatch` | All pods are replaced and a server reports another version or none |
| `RolloutComplete` | `False` | `RollingUpdate` | A rollout or the creation of the pods is in progress |
| `RolloutComplete` | `True` | `RolloutComplete` | [READINESS-006](#requirement-readiness-006-readiness-006__rollout-complete) |
| `JetStreamAvailable` | `False` | `NoMetaQuorum`, `HealthUnreachable` | [READINESS-007](#requirement-readiness-007-readiness-007__jetstream-available) |
| `JetStreamAvailable` | `True` | `MetaQuorum` | A majority reports the meta leader |
| `Degraded` | `True` | `ServersUnhealthy` | [READINESS-008](#requirement-readiness-008-readiness-008__degraded) |
| `Degraded` | `False` | `AllHealthy` | Every server answers full healthz |
| `Ready` | `False` | the reason of the first failing condition, or `Degraded` | [READINESS-009](#requirement-readiness-009-readiness-009__ready-aggregate) |
| `Ready` | `True` | `Ready` | All conditions hold |

The message of `Ready` SHALL start with the type of the condition its reason comes from and contain the message of that condition. After `ReadFailed` the other conditions SHALL keep the values and the `observedGeneration` of the last complete reconcile, and `Ready` SHALL be `False` with reason `ReadFailed`.

A reason in this table SHALL NOT be renamed or removed within one version of the API, because alerts and scripts match on it.

Basis: Proposed.
Verification: test T-READINESS-012 (unit test: the reasons in the code are exactly those of the table; the order of the reasons of `Reconciled`; envtest: `ScaleDownBlocked` before a held rollout, `DowngradeNotAllowed` before a rollout held by a missing Secret).

#### Scenario: Scale-down blocked while a rollout is held

- **GIVEN** a degraded five-server CR with JetStream
- **WHEN** `spec.version` and `spec.replicas` change in one update, without an acknowledgement
- **THEN** `RolloutComplete` SHALL be `False` with reason `ScaleDownBlocked`

#### Scenario: Ready repeats the first failing condition

- **GIVEN** a CR whose Secret is missing and whose pods are not ready
- **WHEN** the operator evaluates `Ready`
- **THEN** `Ready` SHALL be `False` with reason `SecretNotFound` and a message that starts with `Reconciled:`

### Requirement READINESS-013 READINESS-013__HEALTH-READS

The operator SHALL read each server at its pod IP, not through a Service, so that a server that is not ready is read too. A pod without an IP, or one that has ended, counts as a server that does not answer. All servers of one CR SHALL be read at the same time. For each server the reads are sequential: full `/healthz`, `/healthz?js-meta-only=true` with JetStream, `/varz`. Each call, a TLS handshake for [SECURITY-007](../security/spec.md#requirement-security-007-security-007__rotation-applied-signal) included, SHALL end after at most 5 seconds. These handshakes are made only for a Secret that is not applied yet, after the reads, server by server, and stop at the first server that does not answer or presents another certificate.

The operator SHALL reconcile up to `maxConcurrentReconciles` CRs at the same time ([API-014](../api/spec.md#requirement-api-014-api-014__operator-release-values)), and one CR never twice at the same time, so that a cluster whose servers do not answer delays the others only when at least that many clusters are in this state. With the default of 4 and fewer than 4 such clusters, the refresh interval of [READINESS-003](#requirement-readiness-003-readiness-003__freshness) SHALL hold for every other CR.

Basis: Proposed.
Verification: test T-READINESS-013 (envtest with a health source that does not answer for three CRs: their nine servers are read at the same time, and a fourth CR is still read again at every resync).

#### Scenario: Unreachable clusters do not delay another one

- **GIVEN** three CRs whose servers do not answer and a fourth `Ready` CR
- **WHEN** 60 seconds pass
- **THEN** the health conditions of the fourth CR SHALL have been evaluated again within that time

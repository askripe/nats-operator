# Lifecycle Specification

## LIFECYCLE-001__PURPOSE

Define rollout and version checks, rollback, graceful shutdown, pod failure, scaling, deletion of the CR, PVC retention, recreation under the same name, operator uninstall, how configuration changes reach running servers, and the minimum diagnostics.

## Requirements

### Requirement LIFECYCLE-002 LIFECYCLE-002__ROLLOUT-PRECONDITION

A change that alters the pod template (version, image, the fields of [LIFECYCLE-019](#requirement-lifecycle-019-lifecycle-019__server-pod), listeners, options that need a restart, Secret references) SHALL start rolling only when, for the previous generation, `PodsReady` is `True`, `Degraded` is `False` and, with JetStream, `JetStreamAvailable` is `True`. Otherwise the operator SHALL apply the new StatefulSet template with the partition equal to `spec.replicas`, so that no pod is replaced, and set `RolloutComplete` to `False` with reason `RolloutBlocked` naming every failing precondition, in the order `PodsReady`, `Degraded`, `JetStreamAvailable`. The held rollout SHALL start without a change of the CR as soon as the preconditions hold.

`spec.rollout.force: true` SHALL skip this precondition for one generation. It SHALL NOT skip the version paths of [LIFECYCLE-006](#requirement-lifecycle-006-lifecycle-006__rollback) or the check for missing Secrets ([SECURITY-005](../security/spec.md#requirement-security-005-security-005__secret-deleted-while-running)): while a referenced Secret is missing, the operator SHALL NOT write the StatefulSet and a pending change SHALL be reported as `RolloutBlocked` naming the Secret, or with the reason of LIFECYCLE-006 when its version path is not allowed.

Basis: Kubernetes — a partition greater than or equal to the replica count holds the template for all pods ([EV-K8S-03](../../traceability.md#traceability-002__pinned-evidence)); Proposed.
Verification: test T-LIFECYCLE-002 (e2e: make pod `X-1` unschedulable so it stays not ready, change the version; no pod is replaced; condition `RolloutBlocked`; unit test that the message names every failing precondition).

#### Scenario: Version change while degraded

- **GIVEN** a three-server CR with `Degraded` `True` because `X-1` is not ready
- **WHEN** `spec.version` changes
- **THEN** the StatefulSet partition SHALL equal 3 and no pod SHALL be recreated
- **AND** `RolloutComplete` SHALL be `False` with reason `RolloutBlocked` and a message naming `PodsReady` and `Degraded`
- **WHEN** `X-1` becomes ready and `Degraded` becomes `False`
- **THEN** the rollout SHALL start without a change of the CR

### Requirement LIFECYCLE-003 LIFECYCLE-003__ROLLOUT-STEP-GATING

A rollout SHALL replace one server at a time from the highest ordinal down. The operator SHALL lower the StatefulSet partition to the next ordinal only after the replaced server is ready, reports the target version in `/varz`, and every server answers full `/healthz` with HTTP 200 ([READINESS-008](../readiness/spec.md#requirement-readiness-008-readiness-008__degraded)). A server counts as replaced when its pod runs the StatefulSet's `updateRevision`, which the operator SHALL use only while `status.observedGeneration` equals `metadata.generation`; before that the status still names the previous revision, and the not yet replaced server would pass the gate.

Basis: Kubernetes — rolling updates replace pods one at a time from the largest ordinal; the partition controls which ordinals are updated ([EV-K8S-03](../../traceability.md#traceability-002__pinned-evidence)); Upstream (NATS) — full healthz confirms that streams and consumers assigned to a server are current ([EV-NATS-01](../../traceability.md#traceability-002__pinned-evidence)); Proposed — the gate.
Verification: test T-LIFECYCLE-003 (e2e: three servers with an R3 stream under continuous publish; upgrade; at every step at most one pod is not ready, no publish is lost, partition decreases only after full healthz on all servers).

#### Scenario: Upgrade of three servers under load

- **GIVEN** a three-server CR on version V1 with an R3 stream receiving one publish per 100 ms
- **WHEN** `spec.version` changes to V2
- **THEN** `X-2`, then `X-1`, then `X-0` SHALL be replaced, each only after the previous one runs V2 and all servers answer full healthz with HTTP 200
- **AND** every publish that received an acknowledgement SHALL be readable after the rollout
- **AND** `RolloutComplete` SHALL become `True` with `status.version` V2

### Requirement LIFECYCLE-004 LIFECYCLE-004__ROLLOUT-HALT-ON-UNAVAILABLE

When, during a rollout, a replaced server does not become ready and healthy within `spec.rollout.stepTimeout` (default 10 minutes), or another server becomes unavailable, the operator SHALL stop lowering the partition, keep the pods not yet replaced on the old revision, and set `RolloutComplete` to `False` with reason `RolloutBlocked` naming the server. Another server is any server except the one being replaced, including those already replaced; its pod becoming not ready SHALL be reported on the next reconcile, without waiting for `stepTimeout`. The rollout SHALL resume without a change of the CR when that server is ready again.

Basis: Proposed; Kubernetes — pods below the partition stay on the previous revision even if deleted ([EV-K8S-03](../../traceability.md#traceability-002__pinned-evidence)).
Verification: test T-LIFECYCLE-004 (e2e: upgrade to an image that fails to start; `X-2` fails, `X-1` and `X-0` stay on V1; condition `RolloutBlocked` naming `X-2`; unit test that a failure of the already replaced `X-2` during the step of `X-1` names `X-2`, and that the step resumes).

#### Scenario: New version does not start

- **GIVEN** a three-server CR on V1
- **WHEN** `spec.image` is changed to an image whose server exits at start
- **THEN** only `X-2` SHALL be replaced
- **AND** `X-0` and `X-1` SHALL keep running V1 and the cluster SHALL keep its meta quorum

#### Scenario: Replaced server fails later

- **GIVEN** a three-server rollout in which `X-2` was replaced and `X-1` is being replaced
- **WHEN** the pod `X-2` becomes not ready
- **THEN** on the next reconcile `RolloutComplete` SHALL be `False` with reason `RolloutBlocked` and a message naming `X-2`
- **WHEN** `X-2` is ready again
- **THEN** the rollout SHALL continue with `X-1`

### Requirement LIFECYCLE-005 LIFECYCLE-005__VERSION-VERIFICATION

The operator SHALL read the `version` reported by `/varz` of every server and publish `status.version` only when all servers report the same value. When the values differ, or a server did not answer, it SHALL leave `status.version` unset, publish in `status.versions` a map from server name to version of the servers that answered, and keep `RolloutComplete` `False`.

Basis: Proposed.
Verification: test T-LIFECYCLE-005 (unit test with a fake `/varz` source; e2e as part of T-LIFECYCLE-003).

#### Scenario: Mixed versions during rollout

- **GIVEN** `X-2` runs V2 and `X-0`, `X-1` run V1
- **WHEN** the operator updates status
- **THEN** `status.versions` SHALL be `{X-0: V1, X-1: V1, X-2: V2}` and `status.version` SHALL be unset

#### Scenario: One server does not answer

- **GIVEN** three servers run V1 and `X-1` does not answer `/varz`
- **WHEN** the operator updates status
- **THEN** `status.versions` SHALL be `{X-0: V1, X-2: V1}` and `status.version` SHALL be unset

### Requirement LIFECYCLE-006 LIFECYCLE-006__ROLLBACK

Reverting `spec.version` or `spec.image` SHALL be handled as a new rollout under [LIFECYCLE-002](#requirement-lifecycle-002-lifecycle-002__rollout-precondition) and [LIFECYCLE-003](#requirement-lifecycle-003-lifecycle-003__rollout-step-gating), with the precondition skipped when `spec.rollout.force` is `true`. When a pod is stuck on a revision that never becomes ready, recovery requires a manual step, which the README of the operator chart SHALL describe: revert the spec, then delete the stuck pod.

Version paths relative to the lowest version the servers report (`status.version`, or the lowest value in `status.versions` when it is unset; without any reported version the path is not checked). The lowest version is used so that a revert of a half-finished minor upgrade is not a downgrade:

- a change of the patch component within the same minor version SHALL be allowed in both directions;
- a minor upgrade SHALL be allowed by exactly one minor version (`2.14.x` to `2.15.y`); for a larger step the operator SHALL NOT start the rollout and SHALL set `RolloutComplete` to `False` with reason `UnsupportedUpgradePath`;
- a minor downgrade SHALL start only when `spec.rollout.allowDowngrade` is `true`; otherwise the operator SHALL NOT start the rollout and SHALL set `RolloutComplete` to `False` with reason `DowngradeNotAllowed`. The field description SHALL state that, after the downgrade, streams and consumers that require a higher JetStream API level than the older server supports, or whose configuration has fields the older server does not know, are reported as unsupported and go offline until the version is raised again; their data is not deleted.

Basis: Kubernetes — after reverting a template, pods that already run the broken revision must be deleted manually ([EV-K8S-03](../../traceability.md#traceability-002__pinned-evidence)); Upstream (NATS) — streams and consumers record their required JetStream API level, and a server with a lower level, or one that cannot strictly decode their configuration, marks them unsupported and offline without deleting them ([EV-NATS-14](../../traceability.md#traceability-002__pinned-evidence)); Proposed — the paths, the one-minor rule (no upstream rule against skipping a minor version was found) and the reasons.
Verification: test T-LIFECYCLE-006 (e2e: continue T-LIFECYCLE-004 by reverting the image with `force: true`; delete `X-2`; it returns on V1 and the cluster becomes `Ready`; envtest: a minor downgrade without `allowDowngrade` leaves the partition at the replica count with reason `DowngradeNotAllowed`; unit: the same with `force: true` while one server does not answer, and a revert while the servers run two minor versions is allowed).

#### Scenario: Revert after failed rollout

- **GIVEN** the rollout is blocked with `X-2` failing on the new image
- **WHEN** the administrator reverts `spec.image`, sets `spec.rollout.force: true` and deletes pod `X-2`
- **THEN** `X-2` SHALL be recreated on the previous image and `Ready` SHALL become `True`

#### Scenario: Skipping a minor version

- **GIVEN** a `Ready` CR with `status.version` `2.13.9` and an operator release that supports `2.14.x` and `2.15.x`
- **WHEN** `spec.version` is set to `2.15.3`
- **THEN** no pod SHALL be replaced and `RolloutComplete` SHALL be `False` with reason `UnsupportedUpgradePath`

#### Scenario: Forced downgrade while a server does not answer

- **GIVEN** a three-server CR on `2.15.3` where `X-1` does not answer `/varz`
- **WHEN** `spec.version` is set to `2.14.6` with `spec.rollout.force: true` and without `spec.rollout.allowDowngrade`
- **THEN** no pod SHALL be replaced and `RolloutComplete` SHALL be `False` with reason `DowngradeNotAllowed`

### Requirement LIFECYCLE-007 LIFECYCLE-007__GRACEFUL-SHUTDOWN

Every server container SHALL have a preStop hook that sends the lame duck signal (`nats-server -sl=ldm=<pid file>`), the configuration SHALL set `lame_duck_grace_period` and `lame_duck_duration` from the spec, and the pod's `terminationGracePeriodSeconds` SHALL be at least grace period plus duration plus 20 seconds.

Basis: Upstream (NATS) — lame duck mode stops accepting clients, transfers Raft leadership away from the server and then drains clients ([EV-NATS-05](../../traceability.md#traceability-002__pinned-evidence)); Upstream (chart) — preStop hook, defaults 10 s and 30 s, termination grace 60 s and the documented formula ([EV-CHART-07](../../traceability.md#traceability-002__pinned-evidence)).
Verification: test T-LIFECYCLE-007 (unit test of the rendered pod; e2e: deleting the stream leader's pod moves stream leadership before the server exits; no acknowledged publish lost).

#### Scenario: Leader pod deleted

- **GIVEN** a three-server cluster where `X-0` leads an R3 stream
- **WHEN** pod `X-0` is deleted
- **THEN** another server SHALL become stream leader before `X-0` exits, according to the stream info read by a client during shutdown

### Requirement LIFECYCLE-008 LIFECYCLE-008__POD-FAILURE-RECOVERY

When a server pod fails or is deleted, the StatefulSet SHALL recreate it with the same name and PVC ([STORAGE-006](../storage/spec.md#requirement-storage-006-storage-006__restart-with-existing-pvc)). The operator SHALL NOT recreate, delete or modify the pod itself, and SHALL report the failure through `PodsReady`, `Degraded` and, if quorum is lost, `JetStreamAvailable`.

Basis: Kubernetes — stable identity and storage of replacement pods ([EV-K8S-04](../../traceability.md#traceability-002__pinned-evidence), [EV-K8S-05](../../traceability.md#traceability-002__pinned-evidence)); Proposed.
Verification: test T-LIFECYCLE-008 (e2e, combined with T-STORAGE-009).

#### Scenario: One pod killed

- **GIVEN** a `Ready` three-server CR
- **WHEN** the container of `X-1` is killed
- **THEN** `Degraded` SHALL become `True` and `JetStreamAvailable` SHALL stay `True`
- **AND** after `X-1` returns, `Degraded` SHALL become `False` and `Ready` `True`

### Requirement LIFECYCLE-009 LIFECYCLE-009__SCALE-UP

Increasing `spec.replicas` from `3` to `5` SHALL render routes for five servers, update the configuration of the existing servers ([LIFECYCLE-016](#requirement-lifecycle-016-lifecycle-016__configuration-change-application)) and add the new pods. `JetStreamAvailable` SHALL evaluate the majority of the new size. A scale-up SHALL NOT wait for the preconditions of [LIFECYCLE-002](#requirement-lifecycle-002-lifecycle-002__rollout-precondition), so that an owner can add servers to a cluster that lost one.

PVCs that an earlier scale-down of the same CR left behind are mounted again by the new pods. The servers then rejoin with their old store: messages of existing streams are kept and a stream deleted meanwhile does not come back. NATS admits a server removed from the meta group again only 5 minutes after its removal; until then the meta group keeps its smaller size, the CR MAY already be `Ready`, and a stream with five replicas cannot be created.

Basis: Upstream (chart) — routes are rendered for every ordinal up to the replica count ([EV-CHART-05](../../traceability.md#traceability-002__pinned-evidence)); Upstream (NATS) — return of removed servers with their old store ([EV-DOCKER-07](../../traceability.md#traceability-002__pinned-evidence)); Proposed — no precondition.
Verification: test T-LIFECYCLE-009 (e2e: scale 3 to 5; meta group lists five peers; existing streams keep their data).

#### Scenario: Three to five

- **GIVEN** a `Ready` three-server CR with JetStream
- **WHEN** `spec.replicas` becomes 5
- **THEN** `/jsz` SHALL report a meta group of five peers and `Ready` SHALL become `True` for the new generation

### Requirement LIFECYCLE-010 LIFECYCLE-010__SCALE-DOWN-GUARD

With JetStream enabled, decreasing `spec.replicas` (from `5` to `3`) SHALL NOT reduce the StatefulSet replicas until all of these hold:

- no stream has more replicas than the target size, and no stream has a replica only on servers to be removed, as read from `/jsz` with stream details on the servers;
- every server, those to be removed included, answers full `/healthz` with HTTP 200. NATS answers 503 while a stream replica on that server is behind, and when the only replica that stays is behind the removed ones, the messages it does not have yet are lost although they were acknowledged. The operator SHALL read this last, right before it reduces the replicas;
- `spec.scaleDown.acknowledge` equals the target size ([API-012](../api/spec.md#requirement-api-012-api-012__system-account-and-scale-down-fields));
- `spec.systemAccount.secretRef` names an existing Secret with non-empty keys `user` and `password`.

The operator SHALL read every account of every server. A server that does not answer, that answers that JetStream is disabled, or whose answer exceeds 32 MiB SHALL fail the first condition, with the server and the cause in the message, because its streams are unknown.

While any of them fails, the operator SHALL set `RolloutComplete` to `False` with reason `ScaleDownBlocked` and a message naming the streams, the server with the text of its health error, or the missing acknowledgement, Secret or key, and SHALL apply every other change of the spec at the current number of servers. It SHALL check the conditions again at every reconcile, so the reduction starts without a change of the CR as soon as they hold. When all hold, the operator SHALL reduce the StatefulSet replicas, wait until the pods of the removed ordinals have terminated, and then, one server at a time from the highest ordinal, send `$JS.API.SERVER.REMOVE` for that server name as the `$SYS` user of the referenced Secret, waiting for each removal to complete before the next, and sending a request again when the server is still in the meta group 60 seconds after it. A request SHALL wait at most 10 seconds for its answer. With client TLS the operator SHALL connect over TLS and send the `$SYS` credentials only after the server presented exactly the certificate in `tls.crt` of `spec.tls.client.secretRef` (DECISION-16); otherwise it SHALL send nothing and keep `PeerRemovalPending` with the mismatch in the message. Without client TLS the credentials travel over the pod network unencrypted. Scale-down is complete when a `/jsz` answer contains the meta group and reports exactly the target size; an answer without a meta group is not evidence of completion. Until then `RolloutComplete` SHALL be `False` with reason `PeerRemovalPending`. PVCs of removed ordinals follow `whenScaled` ([LIFECYCLE-013](#requirement-lifecycle-013-lifecycle-013__pvc-retention-policy)).

Without JetStream the servers hold no data, and the operator SHALL reduce the replicas at once, without these conditions and without the removal from the meta group.

Basis: Upstream (NATS) — a server leaving permanently stays in the meta group until it is removed through `$JS.API.SERVER.REMOVE` ([EV-NATS-07](../../traceability.md#traceability-002__pinned-evidence)); the API answers only requests from the system account and refuses a second removal while one is in progress, and the Raft quorum is half the group size plus one, counting offline peers ([EV-NATS-12](../../traceability.md#traceability-002__pinned-evidence)); stream replicas cannot exceed the available servers ([EV-NATS-08](../../traceability.md#traceability-002__pinned-evidence)); `/jsz` lists 1024 accounts unless a limit is given, and a server with JetStream disabled answers without streams ([EV-DOCKER-08](../../traceability.md#traceability-002__pinned-evidence)); full healthz requires every assigned stream to be current ([EV-NATS-01](../../traceability.md#traceability-002__pinned-evidence)), and acknowledged messages are lost when the only replica that stays is behind ([EV-DOCKER-09](../../traceability.md#traceability-002__pinned-evidence)); Proposed — the guard, the acknowledgement and the sequence.
Verification: test T-LIFECYCLE-010 (e2e: five servers with an R5 stream; scale to 3 is blocked; after the stream is changed to R3 it stays blocked until `acknowledge: 3`; then the meta group becomes 3 peers and stopping one server keeps JetStream available; e2e: no acknowledged message of an R3 stream is lost while a client publishes during the scale-down; unit and envtest for a server that is not healthy or does not answer, a Secret without `password`, more than 1024 accounts, an answer above the limit, a server with JetStream disabled, and a `/jsz` answer without a meta group).

#### Scenario: R5 stream blocks scale-down

- **GIVEN** a five-server CR with an R5 stream `AUDIT`
- **WHEN** `spec.replicas` becomes 3
- **THEN** the StatefulSet SHALL keep 5 replicas
- **AND** `RolloutComplete` SHALL be `False` with reason `ScaleDownBlocked` and a message naming `AUDIT`

#### Scenario: Acknowledged scale-down from five to three

- **GIVEN** a five-server CR whose streams all have at most 3 replicas, `spec.systemAccount.secretRef` naming an existing Secret, and `spec.replicas` changed to 3
- **WHEN** `spec.scaleDown.acknowledge` is set to 3
- **THEN** pods `X-4` and `X-3` SHALL terminate, and the operator SHALL remove server `X-4` and then server `X-3` from the meta group
- **AND** `/jsz` SHALL report a meta group of 3 peers and `RolloutComplete` SHALL become `True`
- **AND** with pod `X-2` stopped, `JetStreamAvailable` SHALL stay `True`

#### Scenario: Scale-down without acknowledgement

- **GIVEN** a five-server CR whose streams all have at most 3 replicas
- **WHEN** `spec.replicas` is changed to 3 and `spec.scaleDown.acknowledge` is not set
- **THEN** the StatefulSet SHALL keep 5 replicas and `RolloutComplete` SHALL be `False` with reason `ScaleDownBlocked` and a message naming `spec.scaleDown.acknowledge`

#### Scenario: System account Secret without a password

- **GIVEN** a five-server CR that meets every other condition, whose `spec.systemAccount.secretRef` names a Secret with only the key `user`
- **WHEN** `spec.replicas` becomes 3 with `spec.scaleDown.acknowledge: 3`
- **THEN** the StatefulSet SHALL keep 5 replicas and the `ScaleDownBlocked` message SHALL name the missing key `password`

#### Scenario: JetStream disabled on one server

- **GIVEN** a five-server CR whose server `X-3` turned JetStream off because its volume is full
- **WHEN** `spec.replicas` becomes 3 with `spec.scaleDown.acknowledge: 3`
- **THEN** the StatefulSet SHALL keep 5 replicas and the `ScaleDownBlocked` message SHALL name `X-3`

#### Scenario: Replica that stays is behind

- **GIVEN** a five-server CR with an R3 stream `ORDERS` on `X-0`, `X-3` and `X-4`, whose replica on `X-0` is not current
- **WHEN** `spec.replicas` becomes 3 with `spec.scaleDown.acknowledge: 3`
- **THEN** the StatefulSet SHALL keep 5 replicas and the `ScaleDownBlocked` message SHALL name `X-0` and `ORDERS`
- **WHEN** every server answers full `/healthz` with HTTP 200
- **THEN** the scale-down SHALL start without a change of the CR

### Requirement LIFECYCLE-011 LIFECYCLE-011__SINGLE-TO-CLUSTER-BOUNDARY

While JetStream is enabled, a change of `spec.replicas` between `1` and a larger value SHALL be rejected at admission. Without JetStream the change SHALL be accepted. To move from a single JetStream server to a cluster, the owner creates a new CR with 3 or 5 servers and moves the data with NATS tools; the operator takes no part in the move.

Basis: Upstream (NATS) — a server restarted in clustered mode recovers its single-server streams from disk, finds no stream assignment for them in the new meta group, treats them as orphans and deletes them with their files ([EV-NATS-13](../../traceability.md#traceability-002__pinned-evidence)), observed in an isolated Docker run with nats-server 2.15.3: the stream was deleted about 30 seconds after the new meta group bootstrapped ([EV-DOCKER-01](../../traceability.md#traceability-002__pinned-evidence)); Kubernetes — the rejection is a CRD transition rule on `spec`, evaluated on updates only ([EV-K8S-09](../../traceability.md#traceability-002__pinned-evidence)); Proposed — the rejection.
Verification: test T-LIFECYCLE-011 (envtest: `1 -> 3` with JetStream rejected; without JetStream accepted).

#### Scenario: One to three with JetStream

- **GIVEN** a CR with `spec.replicas: 1` and JetStream enabled
- **WHEN** a client sets `spec.replicas: 3`
- **THEN** the API server SHALL reject the update with a message that the transition between a single JetStream server and a cluster is not supported

### Requirement LIFECYCLE-012 LIFECYCLE-012__CR-DELETION

When the CR is deleted, the operator SHALL let all managed objects be removed by garbage collection and SHALL NOT delete PVCs itself. PVCs SHALL be removed only if `spec.jetstream.fileStore.retention.whenDeleted` is `Delete`, by the StatefulSet's retention policy. The operator SHALL NOT put a finalizer on the CR, so deleting the CR, or its namespace, completes whether or not the operator is running. While the CR has `metadata.deletionTimestamp`, which a deletion with foreground propagation sets until the managed objects are gone, the operator SHALL write neither managed objects nor the status, so it does not create again what garbage collection deletes.

Basis: Kubernetes — owner-reference garbage collection; StatefulSet deletion does not delete volumes by default and gives no termination order guarantee unless scaled to 0 first ([EV-K8S-02](../../traceability.md#traceability-002__pinned-evidence), [EV-K8S-04](../../traceability.md#traceability-002__pinned-evidence)), while with `Parallel` pod management a scale to 0 also terminates all pods at once ([EV-K8S-06](../../traceability.md#traceability-002__pinned-evidence)); Upstream (Kubebuilder) — a finalizer keeps an object until its controller removes the finalizer ([EV-KB-04](../../traceability.md#traceability-002__pinned-evidence)); Proposed — no finalizer. Crewlet input: Crewlet sets no PVC retention policy, so its PVCs always survive CR deletion ([EV-CREWLET-04](../../traceability.md#traceability-002__pinned-evidence)).
Verification: test T-LIFECYCLE-012 (e2e: delete a CR with `Retain`; managed objects gone, three PVCs present; repeat with `Delete`; PVCs gone after pods terminate; envtest: nothing is created again while the CR has a deletion timestamp; e2e: a deletion with `--cascade=foreground` completes).

#### Scenario: CR deleted with retained PVCs

- **GIVEN** a three-server CR with `whenDeleted: Retain`
- **WHEN** the CR is deleted
- **THEN** the StatefulSet, Services, ConfigMap and PodDisruptionBudget SHALL be deleted
- **AND** PVCs `js-X-0`, `js-X-1`, `js-X-2` SHALL still exist with their data

#### Scenario: CR deleted with PVC deletion

- **GIVEN** a three-server CR with `whenDeleted: Delete`
- **WHEN** the CR is deleted
- **THEN** after all pods have terminated, the three PVCs SHALL be deleted by garbage collection

#### Scenario: CR deleted while the operator is not installed

- **GIVEN** a three-server CR and an uninstalled operator release
- **WHEN** the CR is deleted
- **THEN** the CR SHALL disappear without waiting for any controller, and its StatefulSet, Services, ConfigMap and PodDisruptionBudget SHALL be removed by garbage collection
- **AND** the CR SHALL have no entry in `metadata.finalizers` that the operator set

#### Scenario: Foreground deletion

- **GIVEN** a reconciled three-server CR
- **WHEN** the CR is deleted with `--cascade=foreground`
- **THEN** no Service or StatefulSet deleted by garbage collection SHALL be created again, and the CR SHALL disappear

### Requirement LIFECYCLE-013 LIFECYCLE-013__PVC-RETENTION-POLICY

`spec.jetstream.fileStore.retention.whenDeleted` and `.whenScaled` SHALL map one to one to the StatefulSet's `persistentVolumeClaimRetentionPolicy`, each `Retain` (default) or `Delete`. Because `Retain` for both is the Kubernetes behaviour without the field, the operator SHALL set the field only when at least one of them is `Delete`. On an API server that does not support the field (Kubernetes before 1.27, where the `StatefulSetAutoDeletePVC` gate is off by default), the operator SHALL NOT send it and SHALL append to the `Reconciled` message that the `Delete` is not applied, with the API server version (DECISION-19).

Basis: Kubernetes — the policy, its defaults and that it applies only to StatefulSet deletion and scale-down, not to pod replacement ([EV-K8S-04](../../traceability.md#traceability-002__pinned-evidence)); Kubernetes — the gate stages ([EV-K8S-14](../../traceability.md#traceability-002__pinned-evidence)); Proposed — the mapping.
Verification: test T-LIFECYCLE-013 (unit test of the rendered StatefulSet for the four combinations).

#### Scenario: Policy rendered

- **GIVEN** a CR with `whenDeleted: Delete` and `whenScaled: Retain`
- **WHEN** the StatefulSet is rendered
- **THEN** its `persistentVolumeClaimRetentionPolicy` SHALL be `{whenDeleted: Delete, whenScaled: Retain}`

### Requirement LIFECYCLE-014 LIFECYCLE-014__RECREATE-SAME-NAME

Creating a CR with the name of a deleted CR SHALL NOT reuse retained PVCs unless the guard of [STORAGE-007](../storage/spec.md#requirement-storage-007-storage-007__stale-storage-guard) is resolved.

Basis: Proposed.
Verification: test T-LIFECYCLE-014 (covered by T-STORAGE-007).

#### Scenario: Same name, new UID

- **GIVEN** retained PVCs of a deleted CR `events`
- **WHEN** a CR `events` is created
- **THEN** the operator SHALL report `StaleStorage` and create no pod

### Requirement LIFECYCLE-015 LIFECYCLE-015__OPERATOR-UNINSTALL

Uninstalling the operator release SHALL NOT delete the CRD, any CR, StatefulSet, pod, Service or PVC. NATS clusters SHALL keep running without management, and a reinstalled operator of the same version with the same `natsDefaults` values SHALL resume reconciliation without restarting pods ([RECONCILIATION-003](../reconciliation/spec.md#requirement-reconciliation-003-reconciliation-003__idempotent-convergence)). To keep the CRD on uninstall, the operator chart SHALL ship the CRD in its `crds/` directory and not among its templates. Removing the CRD deletes every CR and, through garbage collection, every managed object; it is a separate destructive action documented as such.

Because `helm upgrade` does not change a CRD that already exists, an operator release whose CRD differs from the installed one SHALL be upgraded in two documented steps: first the new CRD is applied from the chart's `crds/` directory with `kubectl apply --server-side`, then `helm upgrade` runs. The release notes of every operator version SHALL state whether its CRD changed.

An operator upgrade restarts every server of every managed cluster, under the gate of [LIFECYCLE-003](#requirement-lifecycle-003-lifecycle-003__rollout-step-gating) in each cluster, when it changes any value of `natsDefaults` ([API-014](../api/spec.md#requirement-api-014-api-014__operator-release-values)) or when the new version renders a different pod template. The README of the operator chart and the comments of these values in `values.yaml` SHALL say so. The release notes of every operator version SHALL state whether its pod template or a default of `natsDefaults` changed.

Basis: Upstream (Helm) — CRDs in a chart's `crds/` directory are installed on `helm install` and skipped with a warning when they already exist, and Helm does not upgrade or delete them ([EV-HELM-01](../../traceability.md#traceability-002__pinned-evidence)); Proposed — the rest.
Verification: test T-LIFECYCLE-015 (e2e: uninstall the release; StatefulSet and PVC UIDs unchanged, pods not restarted; reinstall; no pod restart; upgrade to a version with a changed CRD by the two documented steps: the stored CRD equals the chart's `crds/` file and no pod restarts; chart test: README, `values.yaml` and the release notes template name every value that restarts the servers).

#### Scenario: Operator removed and reinstalled

- **GIVEN** two `Ready` CRs in two namespaces
- **WHEN** the operator release is uninstalled
- **THEN** both CRs, their StatefulSets and PVCs SHALL still exist and clients SHALL still publish
- **WHEN** the operator release is installed again
- **THEN** no pod of either cluster SHALL restart and both CRs SHALL become `Ready` for their current generation

#### Scenario: Operator upgrade with a changed CRD

- **GIVEN** an installed operator release and a new operator version whose release notes state that its CRD changed and its pod template did not
- **WHEN** the new CRD is applied from the chart's `crds/` directory with `kubectl apply --server-side` and then `helm upgrade` runs
- **THEN** the stored CRD SHALL equal the new chart's `crds/` file
- **AND** no NATS server pod SHALL restart because of the operator upgrade

### Requirement LIFECYCLE-016 LIFECYCLE-016__CONFIGURATION-CHANGE-APPLICATION

A change of the rendered configuration or of a referenced Secret's content SHALL reach every running server, and the operator SHALL report it applied only after it observed the effect. The operator SHALL compare the previous and the new rendered configuration:

- when every changed option belongs to the set NATS reloads (TLS blocks and the certificate files they reference, `authorization`, `users`, `nkeys`, `accounts` including the included `auth.conf`, `routes`, the reloadable parts of `cluster`, `client_advertise`, `max_payload`, `max_connections`, logging levels), the change SHALL be delivered without restarting pods: kubelet updates the mounted ConfigMap and Secrets, and a reloader sidecar in each server pod sends the reload signal;
- otherwise (ports, enabling or disabling a listener, the `websocket` block, JetStream limits, `store_dir`, `lame_duck_*`, `cluster.no_advertise`, any other option), the operator SHALL change a pod template annotation that holds the hash of the options that need a restart, and only of them, and the servers SHALL restart through the gated rollout of [LIFECYCLE-003](#requirement-lifecycle-003-lifecycle-003__rollout-step-gating).

NATS refuses a reload as a whole when the file differs from the running configuration in an option that needs a restart, so a new password or certificate in the same reload is refused too. The operator SHALL therefore write options that need a restart into the ConfigMap only when the rollout that applies them starts. While that rollout is held, the ConfigMap SHALL keep their previous values, and changes of reloadable options and of Secret content SHALL still reach the servers. During the rollout itself a server that is not replaced yet refuses reloads and takes over all changes at its own restart.

Adding, removing or renaming a Secret reference changes the volumes of the pod template and SHALL restart the servers through the gated rollout. The configuration and the volumes SHALL change in two stages:

- when a reference is added, the operator SHALL first roll out the pod template with the new volume and the previous configuration, and SHALL write the configuration that names its files only after every server runs that template;
- when a reference is removed, the operator SHALL first write the configuration without its files, wait until every server applied it, and only then roll out the pod template without the volume.

When the configuration written in a stage changes an option that needs a restart, that stage is a gated rollout of its own. This is the case for client TLS while the `websocket` or `leafnodes` listener is enabled, because their blocks name the client certificate: the servers are then restarted twice.

At no time SHALL `nats.conf` name a file that a running server pod does not mount: such a server refuses the reload, and does not start again when its container restarts. A server with TLS on its routes and one without do not connect ([EV-DOCKER-05](../../traceability.md#traceability-002__pinned-evidence)), so while the servers load a configuration that enables or disables route TLS, the ones that have loaded it and the ones that have not are separated. This lasts from the first to the last reload, which kubelet delivers with no fixed bound, 33 and 62 seconds in the recorded run. During that time a client connected to the smaller part cannot use JetStream and streams may change their leader; acknowledged messages are kept. The README of the operator chart SHALL say so.

From the first stage until the last one is applied, `Ready` SHALL be `False`: `RolloutComplete` is `False` during the rollout, and `Reconciled` is `False` with reason `ConfigurationPending` while a stage is still to be written or loaded.

The operator SHALL detect a change by the content of the rendered configuration and of `auth.conf`; a change of the Secret's metadata, or a Secret created again with the same content, is not a configuration change. A configuration change is applied when all servers answer `/varz` and one of the following holds:

- every server reports a `config_digest` or a `config_load_time` that differs from the one recorded for that server before the change (the record is kept from the last reconcile, so a Secret that the servers loaded while no operator was running is applied at once; a change that does not alter the parsed configuration, such as a comment, keeps the digest);
- the content equals the last applied content, and every server reports the digest recorded for it when that content was applied (for example, an invalid `auth.conf` was replaced by the previous one).

The operator SHALL NOT compare the digests of different servers: `server_name` is part of the parsed configuration, so servers with the same `nats.conf` report different digests ([EV-NATS-16](../../traceability.md#traceability-002__pinned-evidence)).

A server that was not running when the change was recorded has no recorded values and SHALL satisfy the first case. A reload started by a simultaneous certificate change also changes `config_load_time`, so in that case the change MAY be reported as applied before the servers loaded it. A certificate change is applied as defined by [SECURITY-007](../security/spec.md#requirement-security-007-security-007__rotation-applied-signal). Until then `Reconciled` SHALL be `False` with reason `ConfigurationPending`.

The rendered ConfigMap and every referenced Secret SHALL be mounted into the server and reloader containers as whole volumes, never with `subPath`, because kubelet does not update files mounted with `subPath`.

The pod template SHALL set `shareProcessNamespace: true`. The reloader reads the PID of the server from the PID file on a shared volume and signals that PID, and without a shared process namespace the PID names a process of the reloader container, so the server never reloads.

Basis: Upstream (NATS) — the reloadable option set and the `config reload not supported` error for the rest, TLS rotation on reload, and `config_digest` in `/varz` computed from the parsed configuration including included files ([EV-NATS-06](../../traceability.md#traceability-002__pinned-evidence), [EV-NATS-11](../../traceability.md#traceability-002__pinned-evidence)), and `config_load_time`, which a successful reload sets and a refused one does not ([EV-NATS-16](../../traceability.md#traceability-002__pinned-evidence)); one option that needs a restart makes NATS refuse the whole reload ([EV-DOCKER-06](../../traceability.md#traceability-002__pinned-evidence)); a server with TLS on its routes and one without do not connect, and a server whose configuration names a missing file does not start ([EV-DOCKER-05](../../traceability.md#traceability-002__pinned-evidence)); a server accepts a reload of `no_advertise` but sends the addresses to clients only after a restart ([EV-DOCKER-03](../../traceability.md#traceability-002__pinned-evidence)); Upstream (chart) — reloader sidecar with a shared process namespace, and config checksum annotation ([EV-CHART-09](../../traceability.md#traceability-002__pinned-evidence)); Kubernetes — kubelet updates mounted Secret and ConfigMap files eventually, with a delay of up to the kubelet sync period plus the cache propagation delay and no fixed bound, and does not update files mounted with `subPath` ([EV-K8S-10](../../traceability.md#traceability-002__pinned-evidence), [EV-K8S-11](../../traceability.md#traceability-002__pinned-evidence)); Proposed — the classification and the applied signal, which is observed rather than timed for that reason.
Verification: test T-LIFECYCLE-016 (unit test of the classification for every option in the two lists; unit test that no volume mount of the rendered pod template has `subPath` and that the pod shares its process namespace; e2e for both paths below; envtest with simulated servers for the order of the two stages and for a held rollout, during which the ConfigMap keeps the options that need a restart; e2e: route TLS enabled and disabled on a running three-server cluster with an R3 stream under publish, and a new password while a rollout is held).

#### Scenario: Reloadable change without restart

- **GIVEN** a `Ready` three-server CR
- **WHEN** `spec.advertise.clientAdvertise` changes
- **THEN** each server SHALL send the new address as `host` and `port` of its INFO and report a new `config_digest` in `/varz`
- **AND** no pod SHALL restart, and `Reconciled` SHALL become `True` only after all three servers report a new digest

#### Scenario: Non-reloadable change restarts servers one at a time

- **GIVEN** a `Ready` three-server CR
- **WHEN** `spec.lameDuck.duration` changes
- **THEN** the pod template annotation SHALL change and the servers SHALL be restarted one at a time under [LIFECYCLE-003](#requirement-lifecycle-003-lifecycle-003__rollout-step-gating)
- **AND** after the rollout every server SHALL report a new `config_digest` in `/varz`

#### Scenario: Route TLS enabled on a running cluster

- **GIVEN** a `Ready` three-server CR with JetStream and without TLS
- **WHEN** `spec.tls.routes.secretRef` is set to an existing Secret
- **THEN** the servers SHALL be restarted one at a time while `nats.conf` has no TLS block for the routes
- **AND** only after the last restart the ConfigMap SHALL contain that block, and every server SHALL load it without a further restart
- **AND** `/routez` on each server SHALL report routes to the two other servers and `Ready` SHALL become `True`

#### Scenario: Credentials change while a rollout is held

- **GIVEN** a three-server CR whose change of `spec.lameDuck.duration` is held with reason `RolloutBlocked`
- **WHEN** `auth.conf` gets a new password
- **THEN** the ConfigMap SHALL still contain the previous `lame_duck_duration` and every running server SHALL accept the new password

#### Scenario: Return to the applied credentials

- **GIVEN** a `Ready` three-server CR whose `auth.conf` was replaced by text that NATS cannot parse, with `Reconciled` `False` and reason `ConfigurationPending`
- **WHEN** `auth.conf` is replaced by its previous content
- **THEN** `Reconciled` SHALL become `True` although no `config_digest` changed, and no pod SHALL restart

#### Scenario: Mounts without subPath

- **GIVEN** a CR with client TLS from `events-tls` and auth from `events-auth`
- **WHEN** the operator renders the StatefulSet
- **THEN** the ConfigMap, `events-tls` and `events-auth` SHALL be mounted as volumes whose `volumeMounts` carry no `subPath`

### Requirement LIFECYCLE-017 LIFECYCLE-017__DIAGNOSTICS

The operator SHALL emit Kubernetes Events on the CR for `NameConflict`, `StaleStorage`, `RolloutBlocked`, `ScaleDownBlocked`, `SecretNotFound` and every condition transition of `Ready` (Normal `Ready`, Warning `NotReady`). `NameConflict`, `StaleStorage` and `SecretNotFound` SHALL be emitted on every reconcile while the problem lasts, so that the Event does not expire before the problem is solved; the others SHALL be emitted once per transition.

The operator SHALL expose two Prometheus metrics on its metrics endpoint, each with the labels `namespace` and `name` of the CR: the counter `nats_operator_reconcile_errors_total` and the histogram `nats_operator_reconcile_duration_seconds`. The series of a CR SHALL disappear when the CR is deleted. NATS server metrics are out of the operator's scope.

Basis: Upstream (Kubebuilder) — events and controller metrics ([EV-KB-08](../../traceability.md#traceability-002__pinned-evidence)); Proposed.
Verification: test T-LIFECYCLE-017 (envtest: each listed situation produces its Event; metrics endpoint exposes the error counter).

#### Scenario: Conflict produces an event

- **WHEN** reconciliation hits a name conflict
- **THEN** a Warning Event with reason `NameConflict` SHALL be recorded for the CR

### Requirement LIFECYCLE-018 LIFECYCLE-018__POD-MANAGEMENT-POLICY

The StatefulSet SHALL have `podManagementPolicy: Parallel` and `updateStrategy` `RollingUpdate` without `maxUnavailable`, so the StatefulSet replaces one pod at a time by default on every Kubernetes version; the operator SHALL NOT send `maxUnavailable`, because API servers before 1.37 drop it and every apply of a dropped field is a write (DECISION-19). The CR SHALL have no field that changes either. Rollout order and pace are controlled by the operator through the partition ([LIFECYCLE-003](#requirement-lifecycle-003-lifecycle-003__rollout-step-gating)).

Basis: Kubernetes — with `OrderedReady` a pod is created only after its predecessor is Running and Ready, with `Parallel` all pods are created at once ([EV-K8S-06](../../traceability.md#traceability-002__pinned-evidence)); rolling updates replace one pod at a time ([EV-K8S-03](../../traceability.md#traceability-002__pinned-evidence)); Upstream (NATS, chart) — the startup probe is full `/healthz`, which in clustered JetStream succeeds only with a meta leader, that is with a quorum of servers ([EV-NATS-01](../../traceability.md#traceability-002__pinned-evidence), [EV-CHART-06](../../traceability.md#traceability-002__pinned-evidence)), and the chart uses `Parallel` ([EV-CHART-03](../../traceability.md#traceability-002__pinned-evidence)); Kubernetes — while a startup probe is configured, liveness and readiness probes are not run until it succeeds, so with `OrderedReady` the first server would never become Ready without a quorum and the next pod would never be created ([EV-K8S-12](../../traceability.md#traceability-002__pinned-evidence)); Kubernetes — `podManagementPolicy` cannot be changed on an existing StatefulSet ([EV-K8S-08](../../traceability.md#traceability-002__pinned-evidence)); Proposed — fixed values.
Verification: test T-LIFECYCLE-018 (unit test of the rendered StatefulSet; e2e: first start of three servers with JetStream reaches `Ready`).

#### Scenario: First start of three servers

- **GIVEN** a new three-server CR with JetStream enabled
- **WHEN** the StatefulSet is created
- **THEN** pods `X-0`, `X-1` and `X-2` SHALL be created without waiting for each other's readiness
- **AND** `JetStreamAvailable` and `Ready` SHALL become `True`

### Requirement LIFECYCLE-019 LIFECYCLE-019__SERVER-POD

Every server pod SHALL have two containers: `nats` with the image `<natsDefaults.imageRepository>:<spec.version>-alpine`, or `spec.image` when set, and `reloader` with the image `natsDefaults.reloaderImage` ([API-014](../api/spec.md#requirement-api-014-api-014__operator-release-values)). Each probe of the `nats` container ([READINESS-010](../readiness/spec.md#requirement-readiness-010-readiness-010__pod-probes)) SHALL have an initial delay of 10 seconds and a timeout of 5 seconds.

The CR SHALL have these optional fields, without defaults, which the operator SHALL copy into the pod template unchanged, except `spec.resources`, which is combined with the chart defaults as described below:

| Field | Applies to |
|---|---|
| `spec.resources` | container `nats` |
| `spec.nodeSelector`, `spec.tolerations`, `spec.affinity` | pod |
| `spec.imagePullSecrets`, names of Secrets in the CR namespace | pod |
| `spec.podSecurityContext` | pod |
| `spec.securityContext` | both containers |

Rules for them:

- The resources of the container `nats` SHALL be `natsDefaults.resources` overridden by `spec.resources` value by value: each request and each limit (`requests.cpu`, `requests.memory`, `limits.cpu`, `limits.memory`, and so on) set in the CR is used, and each one the CR does not set comes from `natsDefaults.resources`. When the result has a request above the limit of the same resource, the one that comes from `natsDefaults.resources` SHALL be set to the value from the CR. The container `reloader` SHALL always get `natsDefaults.reloaderResources`. The defaults of the reloader have equal requests and limits, so the pod gets the QoS class `Guaranteed` when `spec.resources` does too. A container `nats` without requests is among the first evicted when a node runs out of memory.
- When the container `nats` has a memory limit from either source, the operator SHALL set its environment variable `GOMEMLIMIT` to 80 % of that limit, in bytes.
- With more than one server, the pod SHALL have a topology spread constraint on `kubernetes.io/hostname` with `maxSkew: 1` and `whenUnsatisfiable: ScheduleAnyway` over the server pods of the CR: servers are placed on different nodes when possible and still start when it is not.
- The operator SHALL NOT read the Secrets of `spec.imagePullSecrets`; [SECURITY-004](../security/spec.md#requirement-security-004-security-004__missing-secret) does not apply to them.
- In a namespace that enforces the Pod Security level `restricted`, the pods are admitted only when `spec.podSecurityContext` and `spec.securityContext` are set accordingly.

A change of any of these fields changes the pod template and is a gated rollout ([LIFECYCLE-002](#requirement-lifecycle-002-lifecycle-002__rollout-precondition)). The README of the operator chart SHALL state that with memory storage the memory limit must be larger than `spec.jetstream.memoryStore.size`, which the operator does not check, and SHALL give values of the two security fields that the level `restricted` admits.

Basis: Upstream (chart) — `GOMEMLIMIT` at about 80 % of the memory limit and spreading over `kubernetes.io/hostname` are the recommended production values ([EV-CHART-14](../../traceability.md#traceability-002__pinned-evidence)); image tag `-alpine` ([EV-CHART-01](../../traceability.md#traceability-002__pinned-evidence)); Proposed — the fields, the combination of the two resource sources and the soft constraint.
Verification: test T-LIFECYCLE-019 (unit test of the rendered pod template with and without each field and with the chart defaults; envtest: a pod of the template with the README values is admitted in a namespace that enforces `restricted`; e2e: a three-server CR with resources and the `restricted` values becomes `Ready`, the pods have the requested QoS class and run on three nodes, and a configuration reload works; three servers whose placement allows only two nodes all start).

#### Scenario: Resources in the CR

- **GIVEN** the operator installed with `natsDefaults.resources` that has requests of `100m` CPU and `256Mi` memory
- **WHEN** a CR is created with `spec.resources` that has only a memory request and limit of `1Gi`
- **THEN** the container `nats` SHALL have the CPU request `100m` from the chart, the memory request and limit of `1Gi` from the CR, and `GOMEMLIMIT` `858993459`

#### Scenario: Request of the CR above the limit of the chart

- **GIVEN** the operator installed with `natsDefaults.resources` that has a CPU limit of `500m`
- **WHEN** a CR is created with `spec.resources` that has only a CPU request of `1`
- **THEN** the container `nats` SHALL have the CPU request `1` and the CPU limit `1`

#### Scenario: Fewer nodes than servers

- **GIVEN** a Kubernetes cluster with two schedulable nodes
- **WHEN** a three-server CR is created
- **THEN** all three pods SHALL be scheduled

#### Scenario: Namespace with the level restricted

- **GIVEN** a namespace that enforces the Pod Security level `restricted`
- **WHEN** a CR is created there with the values of the README
- **THEN** its pods SHALL be created and the CR SHALL become `Ready`

### Requirement LIFECYCLE-020 LIFECYCLE-020__POD-DISRUPTION-BUDGET

With more than one server the operator SHALL create a PodDisruptionBudget with `maxUnavailable: 1` that selects the server pods of the CR, so that a planned node drain stops at most one server at a time and a cluster of three or five servers keeps its quorum. With one server the operator SHALL NOT create one, because it would keep the node from being drained; the server is then unavailable while it moves. The CR SHALL have no field for it.

Basis: Upstream (chart) — `maxUnavailable: 1`, enabled by default ([EV-CHART-08](../../traceability.md#traceability-002__pinned-evidence)); Proposed — none for a single server, no field.
Verification: test T-LIFECYCLE-020 (unit test for 1, 3 and 5 servers; e2e: while one server of three is not ready, an eviction of another one is refused).

#### Scenario: Second eviction refused

- **GIVEN** a `Ready` three-server CR
- **WHEN** pod `X-2` is evicted and, before it is ready again, an eviction of `X-1` is requested
- **THEN** the API server SHALL refuse the eviction of `X-1`

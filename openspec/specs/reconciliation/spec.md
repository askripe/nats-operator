# Reconciliation Specification

## RECONCILIATION-001__PURPOSE

Define how the operator creates, restores and removes the managed objects of a CR, which objects it may change, how it reports conflicts and failures, and which events start a reconcile.

## Requirements

### Requirement RECONCILIATION-002 RECONCILIATION-002__CONTROLLER-OWNER-REFERENCE

Every object the operator creates SHALL carry a controller owner reference to the CR's UID and the labels of [API-013](../api/spec.md#requirement-api-013-api-013__kind-group-and-object-names) (`app.kubernetes.io/managed-by: nats-operator`, `app.kubernetes.io/instance: <CR name>`). The label `nats.askripe.github.io/cluster-uid: <CR uid>` SHALL also be placed on the StatefulSet's claim templates so that every PVC the StatefulSet creates carries it.

Basis: Upstream (Kubebuilder) — owned secondary resources and garbage collection through owner references ([EV-KB-07](../../traceability.md#traceability-002__pinned-evidence)); Kubernetes — PVCs are created from the claim templates ([EV-K8S-01](../../traceability.md#traceability-002__pinned-evidence)); Proposed — the label set.
Verification: test T-RECONCILIATION-002 (envtest: every managed object has exactly one controller reference with the CR UID and both labels; PVC template carries the UID label).

#### Scenario: Managed objects are marked

- **GIVEN** a CR with `uid` U and `spec.replicas: 3`
- **WHEN** reconciliation completes
- **THEN** the ConfigMap, both Services, the PodDisruptionBudget and the StatefulSet SHALL each have one owner reference with `controller: true` and `uid: U`
- **AND** every PVC created for the StatefulSet SHALL carry the label `nats.askripe.github.io/cluster-uid: U`

### Requirement RECONCILIATION-003 RECONCILIATION-003__IDEMPOTENT-CONVERGENCE

Repeated reconciliation of an unchanged CR whose managed objects already match the desired state SHALL issue no write to the API server: the `resourceVersion` of every managed object and of the CR status SHALL stay unchanged, except for a status condition whose measured input changed and for the time of the health read, which the operator rewrites at most once per 60 seconds ([READINESS-003](../readiness/spec.md#requirement-readiness-003-readiness-003__freshness)). A server that loaded its configuration again or restarted is such an input too: its new `config_digest` and `config_load_time` are recorded in the annotations of the ConfigMap ([RECONCILIATION-011](#requirement-reconciliation-011-reconciliation-011__state-in-annotations)).

Basis: Upstream (Kubebuilder) — reconciliation must be idempotent ([EV-KB-02](../../traceability.md#traceability-002__pinned-evidence)); Proposed — "no write" as the observable criterion.
Verification: test T-RECONCILIATION-003 (envtest with a fake NATS health source: run reconcile 5 times; compare resourceVersions; for 1 and 3 servers).

#### Scenario: One-server cluster reconciled again

- **GIVEN** a CR with `spec.replicas: 1` whose conditions are all `True` for the current generation
- **WHEN** the operator reconciles the CR five more times within 60 seconds with no spec change
- **THEN** the `resourceVersion` of the CR and of every managed object SHALL be the same as before the first of those reconciles

#### Scenario: Three-server cluster reconciled again

- **GIVEN** a CR with `spec.replicas: 3` and JetStream enabled whose conditions are all `True` for the current generation
- **WHEN** the operator restarts and reconciles the CR from an empty cache
- **THEN** no managed object SHALL be updated, recreated or deleted, and no pod SHALL restart

### Requirement RECONCILIATION-004 RECONCILIATION-004__RESTORE-DELETED-OR-CHANGED-OBJECT

When a managed object is deleted, or a field the operator sets is changed by another client, the operator SHALL restore it on the next reconcile. Fields the operator does not set SHALL be preserved.

Exception for the port list of a managed Service: when its ports differ from the rendered ports in name or number, the operator SHALL replace the whole `spec.ports` list with the rendered one, because server-side apply keys Service ports by number and protocol and would otherwise add the rendered port next to the changed one. Ports added by other clients are removed, and a `nodePort` not set by the operator is allocated again. This is a dangerous behaviour: the README of the operator chart SHALL describe it and warn not to edit the ports of a managed Service.

Basis: Upstream (Kubebuilder) — owned objects trigger reconcile of the owner ([EV-KB-07](../../traceability.md#traceability-002__pinned-evidence)); Proposed — restore set fields, preserve others (field ownership by server-side apply is described in the design), and replace the Service port list.
Verification: test T-RECONCILIATION-004 (envtest: delete the client Service; change its port; add a foreign annotation; check restore and preservation).

#### Scenario: Client Service deleted

- **GIVEN** a reconciled CR
- **WHEN** an administrator deletes the client Service
- **THEN** the operator SHALL create it again with the same name, ports and selector
- **AND** the pods SHALL not restart

#### Scenario: Foreign annotation preserved

- **GIVEN** a reconciled CR
- **WHEN** another client adds annotation `example.com/team: a` to the client Service and changes its port 4222 to 4333
- **THEN** after the next reconcile the port SHALL be 4222 and the annotation SHALL still be present

#### Scenario: Foreign port added to the client Service

- **GIVEN** a reconciled CR
- **WHEN** another client adds port `9000` named `extra` to the client Service and changes port 4222 to 4333
- **THEN** after the next reconcile the client Service SHALL have exactly the rendered ports

### Requirement RECONCILIATION-005 RECONCILIATION-005__PARTIAL-RECONCILE-AND-RETRY

When a reconcile fails after some objects were written, the operator SHALL leave the written objects in place, set condition `Reconciled` to `False` with a reason that names the failed step and the object, and retry with a growing delay of at most 30 seconds. A failed write SHALL count as a reconcile error in the metrics of [LIFECYCLE-017](../lifecycle/spec.md#requirement-lifecycle-017-lifecycle-017__diagnostics). A later successful reconcile SHALL converge to the same state as an uninterrupted one and set `Reconciled` to `True` for the current generation.

When one reconcile finds several problems, `Reconciled` SHALL carry the reason of the first one in this order: `ReadFailed`, `ApplyFailed`, `SecretNotFound`, `NameConflict`, `StaleStorage`, `ConfigurationPending`, `SecretRotationPending`. With several problems its message SHALL list every one in the same order, each preceded by its reason. `ReadFailed` ends the reconcile, so problems that are checked later are not listed with it.

When a read that protects data fails with anything but "not found" — the referenced Secrets, the ConfigMap, the PVCs of [STORAGE-007](../storage/spec.md#requirement-storage-007-storage-007__stale-storage-guard), the StatefulSet, the servers' pods, or the system account Secret before a scale-down ([LIFECYCLE-010](../lifecycle/spec.md#requirement-lifecycle-010-lifecycle-010__scale-down-guard)) — the operator SHALL NOT write the StatefulSet, SHALL set `Reconciled` to `False` with reason `ReadFailed` naming the object, and SHALL retry until the read succeeds.

A failed read that only the status needs SHALL NOT end the reconcile and is not reported on its own: without the client Service or its EndpointSlices `ClientServiceAvailable` SHALL be `False`, and without the StatefulSet read after the write `PodsReady` SHALL be `False`, until the next reconcile, at most 30 seconds later, reads them; without the phase of a PVC the reason of `PodsReady` is not `StoragePending`.

Basis: Upstream (Kubebuilder) — a returned error requeues with backoff ([EV-KB-02](../../traceability.md#traceability-002__pinned-evidence)); Proposed — the condition, the reasons and their order, the bound of the delay.
Verification: test T-RECONCILIATION-005 (envtest with an injected API error on the StatefulSet write: ConfigMap present, condition `False/ApplyFailed` naming the StatefulSet; remove the fault; full convergence; a failed read of a PVC, a Secret, the ConfigMap and the StatefulSet gives `ReadFailed` and no StatefulSet write; a failed write together with a missing Secret gives `ApplyFailed` and a message with both).

#### Scenario: StatefulSet write fails

- **GIVEN** a new CR and an API server that rejects writes of the StatefulSet
- **WHEN** the operator reconciles
- **THEN** the ConfigMap and Services SHALL exist
- **AND** `Reconciled` SHALL be `False` with reason `ApplyFailed` and a message naming the StatefulSet
- **WHEN** the API server accepts the write again
- **THEN** the StatefulSet SHALL be created and `Reconciled` SHALL become `True` with `observedGeneration` equal to the CR generation

#### Scenario: Read of the StatefulSet fails before a scale-down

- **GIVEN** a five-server CR with JetStream, `spec.replicas` changed to 3 and no acknowledgement
- **WHEN** the operator reconciles and the read of the StatefulSet fails with a timeout
- **THEN** the StatefulSet SHALL keep 5 replicas and `Reconciled` SHALL be `False` with reason `ReadFailed`

#### Scenario: Two problems in one reconcile

- **GIVEN** a cluster without cert-manager
- **WHEN** a CR `events` with `spec.tls.certManager.enabled: true` is created
- **THEN** `Reconciled` SHALL be `False` with reason `ApplyFailed`
- **AND** its message SHALL name the `Certificate` `events-tls` and `SecretNotFound` for the Secret `events-tls`

### Requirement RECONCILIATION-006 RECONCILIATION-006__NAME-CONFLICT

When an object the operator would create already exists without a controller owner reference to this CR, the operator SHALL NOT modify, adopt or delete it. It SHALL set `Reconciled` to `False` with reason `NameConflict`, name the kind and name of the object in the condition message, emit a Warning event on the CR, and continue with objects that do not depend on the conflicting one. A StatefulSet SHALL NOT be created while its headless Service or ConfigMap is in conflict.

Basis: Proposed. Crewlet input: Crewlet applies every object with server-side apply and `ForceOwnership`, which takes over fields of an existing same-named object ([EV-CREWLET-05](../../traceability.md#traceability-002__pinned-evidence)).
Verification: test T-RECONCILIATION-006 (envtest: pre-create a Service with the client Service name and different labels; check the Service is byte-identical afterwards, condition and event present, no StatefulSet when the headless Service conflicts).

#### Scenario: Foreign Service with the same name

- **GIVEN** a Service named like the client Service of CR `events` exists in the namespace without an owner reference
- **WHEN** CR `events` is created
- **THEN** the existing Service SHALL keep its `resourceVersion`
- **AND** `Reconciled` SHALL be `False` with reason `NameConflict` and a message containing `Service/<name>`
- **AND** a Warning event with reason `NameConflict` SHALL be recorded on the CR

#### Scenario: Conflict removed

- **GIVEN** the CR is in `NameConflict` because of a foreign Service
- **WHEN** an administrator deletes the foreign Service
- **THEN** the operator SHALL create its own Service and set `Reconciled` to `True`

### Requirement RECONCILIATION-007 RECONCILIATION-007__DISABLED-OBJECT-REMOVAL

When a spec change makes a managed object no longer desired (a feature is disabled, or `spec.replicas` becomes `1` so the PodDisruptionBudget of [LIFECYCLE-020](../lifecycle/spec.md#requirement-lifecycle-020-lifecycle-020__pod-disruption-budget) is not rendered), the operator SHALL delete that object in the same reconcile that applies the change. It SHALL delete only objects that carry a controller owner reference to this CR. A disabled listener is removed from the rendered configuration, the container ports and the Service ports as defined in [NETWORKING-007](../networking/spec.md#requirement-networking-007-networking-007__optional-listener-disable).

Basis: Proposed. Crewlet input: the Crewlet builders return nothing for a disabled resource and the controller never deletes, so the object stays until the CR is deleted ([EV-CREWLET-01](../../traceability.md#traceability-002__pinned-evidence)).
Verification: test T-RECONCILIATION-007 (envtest: scale 3 to 1 under the rules of [LIFECYCLE-011](../lifecycle/spec.md#requirement-lifecycle-011-lifecycle-011__single-to-cluster-boundary) without JetStream; PDB deleted in the same reconcile; a foreign PDB with the same labels kept).

#### Scenario: PodDisruptionBudget removed when not needed

- **GIVEN** a CR without JetStream with `spec.replicas: 3` and its managed PodDisruptionBudget
- **WHEN** `spec.replicas` is changed to `1`
- **THEN** after reconciliation of that generation the managed PodDisruptionBudget SHALL not exist
- **AND** a PodDisruptionBudget in the namespace without an owner reference to the CR SHALL still exist

### Requirement RECONCILIATION-008 RECONCILIATION-008__MODIFICATION-SCOPE

The operator SHALL write only: the CR status, managed objects, Events, and the Lease of its leader election in its own namespace ([RECONCILIATION-010](#requirement-reconciliation-010-reconciliation-010__single-active-writer)). It SHALL NOT create, update or delete pods, PVCs, PersistentVolumes or referenced Secrets. Pods and PVCs are changed only by the StatefulSet controller and the garbage collector as a result of the StatefulSet spec.

Basis: Proposed; enforced by the RBAC of [SECURITY-010](../security/spec.md#requirement-security-010-security-010__minimal-rbac).
Verification: test T-RECONCILIATION-008 (e2e: API audit log of the operator ServiceAccount over the lifecycle suite contains no write to pods, PVCs, PVs or Secrets).

#### Scenario: Audit of operator writes

- **GIVEN** the lifecycle test suite ran against a cluster with API audit logging for the operator ServiceAccount
- **WHEN** the audit log is filtered to verbs `create`, `update`, `patch` and `delete`
- **THEN** no entry SHALL target `pods`, `persistentvolumeclaims`, `persistentvolumes` or `secrets`

### Requirement RECONCILIATION-009 RECONCILIATION-009__RECONCILE-TRIGGERS

A reconcile of a CR SHALL start on: a change of the CR's `spec` (a change of its labels, annotations or status does not start one); a change or deletion of any of its managed objects except the `Certificate`, which the periodic resync restores, because cert-manager is optional and the operator does not start when it watches a kind the API server does not have; a change of the StatefulSet's pods' readiness; a change, creation or deletion of any Secret referenced by the CR; and a periodic resync every 30 seconds that refreshes the NATS health conditions. A change of a referenced Secret SHALL start the reconcile within 30 seconds.

Basis: Upstream (Kubebuilder) — non-owned resources need an explicit watch with a mapping to the owner ([EV-KB-06](../../traceability.md#traceability-002__pinned-evidence)); Proposed — the trigger list and bounds. Crewlet input: Crewlet registers `Owns` for Secrets only, so a change of a user-referenced Secret does not start a reconcile ([EV-CREWLET-02](../../traceability.md#traceability-002__pinned-evidence)).
Verification: test T-RECONCILIATION-009 (envtest: update a referenced TLS Secret; a reconcile for the CR is observed within 30 seconds; an unrelated Secret change does not reconcile the CR).

#### Scenario: Referenced Secret changes

- **GIVEN** a CR that references Secret `events-tls`
- **WHEN** the data of `events-tls` changes
- **THEN** within 30 seconds the operator SHALL reconcile the CR and record the new Secret `resourceVersion` as observed in `status.secrets` ([SECURITY-006](../security/spec.md#requirement-security-006-security-006__rotation-trigger))

#### Scenario: Unrelated Secret changes

- **WHEN** a Secret in the namespace that no CR references changes
- **THEN** no CR SHALL be reconciled because of that change

### Requirement RECONCILIATION-010 RECONCILIATION-010__SINGLE-ACTIVE-WRITER

At most one operator instance SHALL write managed objects and status at a time, coordinated by a leader-election Lease in the operator namespace. Because of that single writer, the operator SHALL write the CR status as a merge patch without a `resourceVersion` check, so a status write computed from a cache that has not yet seen the previous write is not refused with a conflict, and SHALL delete a managed object only with a UID precondition, so a stale read never deletes a newer object of the same name (DECISION-18).

Basis: Proposed.
Verification: test T-RECONCILIATION-010 (e2e: two operator replicas; only the Lease holder appears as field manager on writes; failover after deleting the leader pod).

#### Scenario: Two operator replicas

- **GIVEN** the operator release runs two replicas
- **WHEN** a CR is created
- **THEN** all writes to its managed objects SHALL come from the replica that holds the Lease

### Requirement RECONCILIATION-011 RECONCILIATION-011__STATE-IN-ANNOTATIONS

The operator SHALL keep every state that must survive its restart in annotations with the prefix `nats.askripe.github.io/` on the managed objects, and none only in memory, so that another operator instance continues a rollout, a configuration change or a scale-down where the previous one stopped:

| Object | Annotation | Content |
|---|---|---|
| StatefulSet | `template-hash` | Hash of the pod template the last rollout was started for |
| StatefulSet | `rollout-pending` | `true` while a rollout is held before its first step |
| StatefulSet | `rollout-step-started` | Start time of the current step, input of `stepTimeout` |
| StatefulSet | `rollout-forced-generation` | Generation for which `spec.rollout.force` was used |
| StatefulSet | `scaled-down-from` | Number of servers before a scale-down whose servers are not all removed from the meta group |
| StatefulSet | `peer-removal-requested` | Server name and time of the last removal request |
| Pod template | `restart-hash` | Hash of the options that need a restart |
| ConfigMap | `config-stage` | The options that need a restart and the Secret references the written `nats.conf` was rendered with ([LIFECYCLE-016](../lifecycle/spec.md#requirement-lifecycle-016-lifecycle-016__configuration-change-application)) |
| ConfigMap | `config-input`, `config-pending`, `config-before` | Hash of `nats.conf` and `auth.conf`; whether the servers still have to load them; what each server reported in the last reconcile before the change |
| ConfigMap | `config-applied-input`, `config-applied-digests` | The last content every server loaded, with the digest of each server |
| ConfigMap | `ca-input`, `ca-pending`, `ca-before` | The same for `ca.crt` ([SECURITY-007](../security/spec.md#requirement-security-007-security-007__rotation-applied-signal)) |

These annotations are internal: the README of the operator chart SHALL warn not to edit them. When an annotation is missing, the operator SHALL treat the state it holds as not started and write it again: without `template-hash` a template change made before the next reconcile is rolled out by the StatefulSet controller without the gate of [LIFECYCLE-002](../lifecycle/spec.md#requirement-lifecycle-002-lifecycle-002__rollout-precondition); without `config-stage` the written configuration is taken as rendered from the current spec.

Basis: Proposed.
Verification: test T-RECONCILIATION-011 (envtest with a new reconciler instance at every reconcile: a rollout with the start time of its step, a held rollout, the stages of a configuration change and a peer removal go on; unit test that every annotation the code writes is in the table).

#### Scenario: Operator restarted during a rollout

- **GIVEN** a three-server rollout in which `X-2` was replaced and the step of `X-1` started 9 minutes ago
- **WHEN** the operator restarts and `X-1` stays not ready for 2 more minutes
- **THEN** `RolloutComplete` SHALL be `False` with reason `RolloutBlocked` naming `X-1`, because the start of the step was kept

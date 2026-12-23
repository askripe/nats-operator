# Storage Specification

## STORAGE-001__PURPOSE

Define JetStream enablement and storage: the separation of server replicas, stream replicas and storage type, the per-server PVC, first start, restart and reattachment of existing volumes, storage failures, and the criteria for writing and reading after recovery.

## Requirements

### Requirement STORAGE-002 STORAGE-002__SERVER-STREAM-STORAGE-DISTINCTION

The CR SHALL control only server replicas (`spec.replicas`), whether JetStream is enabled, the storage the servers offer (`spec.jetstream.storage`: `file` with a PVC per server, or `memory`) and its limits. Stream replicas and the storage type of each stream SHALL be chosen by the NATS client that creates the stream and SHALL NOT appear in the CR. The operator SHALL NOT create, change or delete streams, consumers or accounts, and SHALL NOT depend on NACK. A stream with more replicas than there are JetStream servers, or more than 5, is refused by NATS, not by the operator.

Basis: Upstream (NATS) — at most 5 stream replicas and the error `no suitable peers for placement` (code 10005) when the cluster cannot place the requested replicas ([EV-NATS-08](../../traceability.md#traceability-002__pinned-evidence)); Proposed — no stream management in the operator.
Verification: test T-STORAGE-002 (e2e on three servers: an R3 file stream is created by a client; creating an R5 stream fails with the NATS error; the CR and managed objects are unchanged).

#### Scenario: Stream replicas larger than the cluster

- **GIVEN** a three-server CR with JetStream enabled
- **WHEN** a client creates a stream with 5 replicas
- **THEN** NATS SHALL reject the request with error code 10005 and a description that starts with `no suitable peers for placement`
- **AND** no managed object and no CR status condition SHALL change because of the request

### Requirement STORAGE-003 STORAGE-003__FILE-STORE-PVC

With JetStream file storage, the StatefulSet SHALL have one claim template, access mode `ReadWriteOnce`, size `spec.jetstream.fileStore.size` and the storage class `spec.jetstream.fileStore.storageClassName` (cluster default when empty), mounted at the JetStream store directory `/data`. The rendered configuration SHALL set `store_dir` to that directory and `max_file_store` to the PVC size.

Basis: Upstream (chart) — RWO claim template, `/data`, `max_file_store` equal to the PVC size when no explicit maximum is set ([EV-CHART-10](../../traceability.md#traceability-002__pinned-evidence)); Kubernetes — one PVC per ordinal from the claim template ([EV-K8S-01](../../traceability.md#traceability-002__pinned-evidence)).
Verification: test T-STORAGE-003 (unit test of the rendered StatefulSet and configuration; e2e: `/jsz` reports the configured maximum file storage).

#### Scenario: Three PVCs for three servers

- **GIVEN** a three-server CR with `fileStore.size: 20Gi`
- **WHEN** all pods are running
- **THEN** three PVCs SHALL exist, one per ordinal, each requesting `20Gi` with `ReadWriteOnce`
- **AND** `/jsz` on each server SHALL report a maximum file storage of `20Gi`

### Requirement STORAGE-004 STORAGE-004__MEMORY-STORE

With JetStream memory storage the StatefulSet SHALL have no JetStream claim template and the configuration SHALL set `max_file_store: 0` and `max_memory_store` to `spec.jetstream.memoryStore.size`. The CR status SHALL state in condition `JetStreamAvailable`'s message that stream data does not survive a server restart.

Basis: Upstream (chart) — `max_file_store: 0` when the file store is disabled, `max_memory_store` from the memory size ([EV-CHART-10](../../traceability.md#traceability-002__pinned-evidence)); Proposed — the status hint.
Verification: test T-STORAGE-004 (unit test of the rendered objects; e2e: a memory stream on a one-server cluster is empty after a pod restart).

#### Scenario: Memory data lost on restart

- **GIVEN** a one-server CR with memory storage and a memory stream holding 10 messages
- **WHEN** the pod is deleted and recreated
- **THEN** the stream SHALL not exist or SHALL hold 0 messages after the server is ready

### Requirement STORAGE-005 STORAGE-005__FIRST-START

On the first start with empty PVCs, JetStream SHALL bootstrap a new meta group from the configured routes. The operator SHALL report `JetStreamAvailable` `True` only when the conditions of [READINESS-007](../readiness/spec.md#requirement-readiness-007-readiness-007__jetstream-available) hold.

Basis: Upstream (NATS) — with no stored peer state the server bootstraps the meta group from its active peers; with stored state it recovers ([EV-NATS-03](../../traceability.md#traceability-002__pinned-evidence)).
Verification: test T-STORAGE-005 (e2e: fresh three-server cluster; `/jsz?leader-only=true` returns a meta leader; meta cluster size 3).

#### Scenario: Fresh three-server cluster

- **GIVEN** a new three-server CR with JetStream file storage and no existing PVCs
- **WHEN** all three servers have started
- **THEN** exactly one server SHALL report itself as meta leader and the meta group SHALL list three peers
- **AND** `JetStreamAvailable` SHALL become `True`

### Requirement STORAGE-006 STORAGE-006__RESTART-WITH-EXISTING-PVC

A server pod that is recreated for any reason other than deletion of its PVC SHALL mount the same PVC, recover its JetStream state from it and rejoin the meta group under the same server name.

Basis: Kubernetes — a replacement pod keeps the existing PVC ([EV-K8S-04](../../traceability.md#traceability-002__pinned-evidence)); Upstream (NATS) — recovery from stored peer state, peer identity from server name ([EV-NATS-03](../../traceability.md#traceability-002__pinned-evidence), [EV-NATS-04](../../traceability.md#traceability-002__pinned-evidence)).
Verification: test T-STORAGE-006 (e2e: record PVC UID of `X-1`, delete pod `X-1`; the new pod mounts the PVC with the same UID; meta peer list unchanged).

#### Scenario: Pod recreated on another node

- **GIVEN** a three-server cluster and the UID of PVC `js-X-1`
- **WHEN** pod `X-1` is deleted and rescheduled on another node
- **THEN** the new pod SHALL mount the PVC with the recorded UID
- **AND** the meta group SHALL list the same three peers as before

### Requirement STORAGE-007 STORAGE-007__STALE-STORAGE-GUARD

Before creating a StatefulSet, the operator SHALL look for PVCs in the namespace whose names match its claim templates. If any such PVC carries a `nats.askripe.github.io/cluster-uid` label different from the CR's UID, or no such label, the operator SHALL NOT create the StatefulSet, SHALL set `Reconciled` to `False` with reason `StaleStorage` naming the PVCs, and SHALL emit a Warning event. It SHALL proceed only after the administrator deletes those PVCs or sets `spec.jetstream.fileStore.adoptExisting: true`; adoption relabels nothing and the servers then recover the old JetStream state.

Basis: Upstream (NATS) — a server with stored meta state recovers it instead of bootstrapping ([EV-NATS-03](../../traceability.md#traceability-002__pinned-evidence)); Kubernetes — PVCs survive StatefulSet deletion by default ([EV-K8S-02](../../traceability.md#traceability-002__pinned-evidence)); Proposed — the guard. Crewlet input: Crewlet's PVC template comment records that stale JetStream metadata survives recreation of a cluster and prevents electing a meta leader ([EV-CREWLET-04](../../traceability.md#traceability-002__pinned-evidence)).
Verification: test T-STORAGE-007 (e2e: delete a CR with retained PVCs, create a CR with the same name; no StatefulSet, condition `StaleStorage`; set `adoptExisting`; the old streams are present).

#### Scenario: Recreated CR finds retained PVCs

- **GIVEN** CR `events` with UID U1 was deleted and its PVCs `js-events-0`, `js-events-1`, `js-events-2` were retained
- **WHEN** a new CR `events` with UID U2 is created
- **THEN** no StatefulSet SHALL be created
- **AND** `Reconciled` SHALL be `False` with reason `StaleStorage` and a message listing the three PVCs

#### Scenario: Administrator adopts the old data

- **GIVEN** the CR is in `StaleStorage`
- **WHEN** the administrator sets `spec.jetstream.fileStore.adoptExisting: true`
- **THEN** the StatefulSet SHALL be created, the pods SHALL mount the retained PVCs, and streams that existed under U1 SHALL be listed by `/jsz`

### Requirement STORAGE-008 STORAGE-008__STORAGE-FAILURE-REPORTING

When a PVC of a server stays `Pending`, the operator SHALL set `PodsReady` to `False` with reason `StoragePending` naming the PVC. When a server's health reports a JetStream write error, the operator SHALL set `JetStreamAvailable` or `Degraded` according to [READINESS-007](../readiness/spec.md#requirement-readiness-007-readiness-007__jetstream-available) and [READINESS-008](../readiness/spec.md#requirement-readiness-008-readiness-008__degraded) and include the server name and the NATS error text in the message.

Basis: Upstream (NATS) — full healthz reports stream and meta write errors ([EV-NATS-01](../../traceability.md#traceability-002__pinned-evidence)); a full volume produces `no space left on device` write errors and 503 from full healthz, and in clustered mode the server also disables JetStream ([EV-DOCKER-02](../../traceability.md#traceability-002__pinned-evidence)); Proposed — reasons and messages.
Verification: test T-STORAGE-008 (envtest: a PVC with a non-existent storage class stays `Pending`; condition `StoragePending`; e2e: fill the JetStream volume of one server with a filler file through `kubectl exec`, publish with acknowledgements until they fail, then check the conditions and the NATS error text in their messages).

#### Scenario: Storage class does not exist

- **GIVEN** a CR whose `storageClassName` names a class that does not exist
- **WHEN** the StatefulSet creates the PVCs
- **THEN** `PodsReady` SHALL be `False` with reason `StoragePending` and a message naming `js-X-0`

### Requirement STORAGE-009 STORAGE-009__R3-WRITE-AND-READ-AFTER-RECOVERY

For a three-server cluster, the operator's acceptance criteria for data availability SHALL be checked through NATS, never through pod readiness. An R3 file stream SHALL accept acknowledged writes while two of three servers are available and SHALL return every acknowledged message after the third server returns. The recovered replica is current when stream info reports all three peers current with no lag.

Basis: Upstream (NATS) — clustered streams keep accepting writes with quorum and a new stream leader is elected on step-down or loss ([EV-NATS-10](../../traceability.md#traceability-002__pinned-evidence)); Proposed — this sequence as the acceptance criterion. See also [READINESS-011](../readiness/spec.md#requirement-readiness-011-readiness-011__pod-readiness-is-not-data-evidence).
Verification: test T-STORAGE-009 (e2e, below).

#### Scenario: One server lost and recovered

- **GIVEN** a three-server CR with JetStream file storage and an R3 file stream `ORDERS` holding 1000 acknowledged messages
- **WHEN** pod `X-2` is deleted
- **THEN** stream info SHALL report a leader and two current peers, and 100 further publishes SHALL each receive an acknowledgement
- **WHEN** pod `X-2` returns with its PVC
- **THEN** within the test timeout stream info SHALL report three current peers with zero lag
- **AND** a consumer reading from sequence 1 SHALL receive all 1100 messages in order

#### Scenario: Quorum lost

- **GIVEN** the same stream on three servers
- **WHEN** pods `X-1` and `X-2` are both unavailable
- **THEN** publishes to `ORDERS` SHALL not be acknowledged
- **AND** `JetStreamAvailable` SHALL be `False` even if pod `X-0` is ready

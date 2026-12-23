# API Specification

## API-001__PURPOSE

Define the namespaced CR that describes one NATS cluster, its validation and defaults, the installation boundary between the operator release and application charts, and the connection contract for applications that use an existing NATS without a CR. The kind, API group and generated object names are defined by API-013.

## Requirements

### Requirement API-002 API-002__NAMESPACED-CLUSTER-RESOURCE

The CRD SHALL have scope `Namespaced`. One CR SHALL describe exactly one NATS cluster, and every object the operator creates for it SHALL be created in the CR's namespace.

Basis: Upstream (Kubebuilder) — CRD scope is selected per API ([EV-KB-05](../../traceability.md#traceability-002__pinned-evidence)); Proposed — one CR per cluster, same-namespace objects.
Verification: test T-API-002 (envtest: CRD scope; objects created only in the CR namespace).

#### Scenario: CR creates objects only in its namespace

- **GIVEN** the operator is running and a CR named `events` exists in namespace `app-a`
- **WHEN** reconciliation completes
- **THEN** every managed object SHALL have `metadata.namespace` equal to `app-a`
- **AND** no object with a controller owner reference to this CR SHALL exist in any other namespace

#### Scenario: Cluster-scoped request is rejected

- **WHEN** a client creates the CR without a namespace through the cluster-scoped API path
- **THEN** the API server SHALL reject the request because the resource is namespaced

### Requirement API-003 API-003__SEPARATE-OPERATOR-RELEASE

The CRD, the operator Deployment, its ServiceAccount and its RBAC SHALL be installed by one dedicated Helm release that is separate from every application release. Application charts SHALL create only CRs and the Secrets they reference, and SHALL NOT contain the CRD. Removing an application release SHALL affect only the CRs that release created. Operator uninstall behaviour is defined by [LIFECYCLE-015](../lifecycle/spec.md#requirement-lifecycle-015-lifecycle-015__operator-uninstall).

Basis: Proposed.
Verification: test T-API-003 (e2e: install operator release, install and uninstall two application releases; the other application's CR and objects are unchanged).

#### Scenario: Application release removed

- **GIVEN** the operator release is installed and application releases `a` and `b` each created one CR
- **WHEN** release `a` is uninstalled
- **THEN** the CR of release `a` and its managed objects SHALL be removed according to [LIFECYCLE-012](../lifecycle/spec.md#requirement-lifecycle-012-lifecycle-012__cr-deletion)
- **AND** the CR of release `b` SHALL keep its `metadata.uid` and `metadata.generation`; its `metadata.resourceVersion` changes on its own, because the operator refreshes the time of the health read in the status
- **AND** the StatefulSet and the PVCs of release `b` SHALL keep their `metadata.uid` and `metadata.resourceVersion`

#### Scenario: Application chart without the CRD

- **GIVEN** the operator release is not installed
- **WHEN** an application chart that contains a CR is installed
- **THEN** the installation SHALL fail with the API server error that the kind is not known, and no NATS object SHALL be created

### Requirement API-004 API-004__MINIMAL-PROFILE-AND-DEFAULTS

A CR with only `metadata.name` and an empty `spec` SHALL be accepted. The API server SHALL persist these defaults in the stored object:

| Field | Default |
|---|---|
| `spec.replicas` | `1` |
| `spec.version` | the NATS version the operator release declares as default (`2.15.3` for the pinned sources) |
| `spec.jetstream.enabled` | `false`, fixed at creation ([API-007](#requirement-api-007-api-007__immutable-storage-fields)) |
| `spec.jetstream.storage` | `file` |
| `spec.jetstream.fileStore.size` | `10Gi` when file storage is enabled |
| `spec.jetstream.memoryStore.size` | `1Gi` |
| `spec.jetstream.fileStore.retention.whenDeleted` | `Retain` |
| `spec.jetstream.fileStore.retention.whenScaled` | `Retain` |
| `spec.service.type` | `ClusterIP` |
| `spec.advertise.clientURLs` | `false` (servers do not advertise cluster-internal addresses to clients) |
| `spec.lameDuck.gracePeriod` / `spec.lameDuck.duration` | `10s` / `30s` |
| `spec.rollout.stepTimeout` | `10m` |

The other fields of `spec` are optional and have no default; the fields of the server pod are listed in [LIFECYCLE-019](../lifecycle/spec.md#requirement-lifecycle-019-lifecycle-019__server-pod).

Basis: Upstream (chart) — default image `2.15.3`, file store enabled with PVC size `10Gi`, memory store `maxSize` `1Gi`, JetStream disabled, `noAdvertise: true`, lame duck `10s`/`30s` ([EV-CHART-01](../../traceability.md#traceability-002__pinned-evidence), [EV-CHART-07](../../traceability.md#traceability-002__pinned-evidence)); Upstream (Kubebuilder) — schema defaults are applied by the API server ([EV-KB-01](../../traceability.md#traceability-002__pinned-evidence)); Kubernetes — PVC retention default `Retain` ([EV-K8S-04](../../traceability.md#traceability-002__pinned-evidence)); Proposed — the default set.
Verification: test T-API-004 (envtest: create the minimal CR, read it back, compare every field in the table).

#### Scenario: Minimal CR is defaulted

- **WHEN** a client creates a CR with an empty `spec`
- **THEN** the stored CR SHALL contain every default from the table
- **AND** the operator SHALL reconcile a one-server cluster without JetStream

### Requirement API-005 API-005__REPLICA-VALIDATION

`spec.replicas` SHALL accept only `1`, `3` and `5`. Any other value SHALL be rejected by the API server at admission, before the operator sees it. A change that crosses between `1` and a larger value is governed by [LIFECYCLE-011](../lifecycle/spec.md#requirement-lifecycle-011-lifecycle-011__single-to-cluster-boundary).

Basis: Upstream (NATS) — a JetStream meta group needs a majority to elect a leader, and a stream has at most 5 replicas ([EV-NATS-08](../../traceability.md#traceability-002__pinned-evidence)); Upstream (chart) — the chart only requires 2 or more servers with JetStream ([EV-CHART-02](../../traceability.md#traceability-002__pinned-evidence)), so an even size is allowed there; Proposed — odd sizes only, so that one or two server losses keep quorum.
Verification: test T-API-005 (envtest: values `0`, `2`, `4`, `6`, `7` rejected; `1`, `3`, `5` accepted).

#### Scenario: Even size rejected

- **WHEN** a client creates or updates a CR with `spec.replicas: 2`
- **THEN** the API server SHALL reject the request with a validation error that names `spec.replicas`
- **AND** the stored CR SHALL keep its previous value

### Requirement API-006 API-006__VERSION-FIELD

`spec.version` SHALL be a patch release of a minor version the operator release supports. Each operator release SHALL support every patch release of two minor versions, the current and the previous one (for the pinned sources `2.14.x` and `2.15.x`), and SHALL default to the newest version it was built for. A version of another minor version, or a string that is not a release version, SHALL be rejected at admission. The check covers the form of the version only: a patch release that does not exist is accepted, its image cannot be pulled, a new cluster with it does not start, and a rollout to it stops at its first server ([LIFECYCLE-004](../lifecycle/spec.md#requirement-lifecycle-004-lifecycle-004__rollout-halt-on-unavailable)). `spec.image` MAY override the image reference; the version check still applies to `spec.version`. The version that runs is reported separately by [LIFECYCLE-005](../lifecycle/spec.md#requirement-lifecycle-005-lifecycle-005__version-verification). Upgrade paths and downgrade are defined by [LIFECYCLE-006](../lifecycle/spec.md#requirement-lifecycle-006-lifecycle-006__rollback).

Basis: Proposed.
Verification: test T-API-006 (envtest: unsupported version rejected; supported version accepted).

#### Scenario: Unsupported version

- **GIVEN** the operator release supports `2.14.x` and `2.15.x`
- **WHEN** a client sets `spec.version: 2.13.0`
- **THEN** the API server SHALL reject the request with a validation error that names `spec.version`

### Requirement API-007 API-007__IMMUTABLE-STORAGE-FIELDS

Any change of `spec.jetstream.enabled` after creation SHALL be rejected at admission by a transition rule. While `spec.jetstream.enabled` is `true`, these transitions SHALL also be rejected: a change of `spec.jetstream.storage` between `file` and `memory`, a change of `spec.jetstream.fileStore.storageClassName`, and any change of `spec.jetstream.fileStore.size`. An owner who needs JetStream, or more storage, creates a new CR with the wanted settings and moves the data with NATS tools; the operator takes no part in the move and never writes PVCs ([RECONCILIATION-008](../reconciliation/spec.md#requirement-reconciliation-008-reconciliation-008__modification-scope)).

Basis: Kubernetes — StatefulSet claim templates create PVCs once per ordinal and a template change does not alter existing PVCs ([EV-K8S-01](../../traceability.md#traceability-002__pinned-evidence)); Upstream (chart) — the StatefulSet claim templates are immutable, so enabling or disabling file storage on an existing StatefulSet cannot be applied in place ([EV-CHART-11](../../traceability.md#traceability-002__pinned-evidence)); Kubernetes — the API server rejects any change of `volumeClaimTemplates` on an existing StatefulSet ([EV-K8S-08](../../traceability.md#traceability-002__pinned-evidence)); Kubernetes — CRD transition rules with `oldSelf` apply to updates only and not to an update that sets or unsets an optional field, so the rules sit on the parent `spec` node ([EV-K8S-09](../../traceability.md#traceability-002__pinned-evidence)); Proposed — reject instead of accepting a change that cannot take effect.
Verification: test T-API-007 (envtest: each transition rejected, including `jetstream.enabled` in both directions; the same fields accepted on create).

#### Scenario: Storage class change rejected

- **GIVEN** a CR with JetStream file storage and `storageClassName: fast`
- **WHEN** a client updates `storageClassName` to `slow`
- **THEN** the API server SHALL reject the update with a message that the field is immutable

#### Scenario: Enabling JetStream on an existing CR rejected

- **GIVEN** a CR created without `spec.jetstream.enabled`
- **WHEN** a client sets `spec.jetstream.enabled: true`
- **THEN** the API server SHALL reject the update with a message that `spec.jetstream.enabled` is fixed at creation
- **AND** the StatefulSet SHALL keep its `resourceVersion`

### Requirement API-008 API-008__SAME-NAMESPACE-REFERENCES

Every Secret reference in the spec SHALL be a name, optionally with a key, of a Secret in the CR's namespace. The schema SHALL have no namespace field in any reference.

Basis: Proposed.
Verification: test T-API-008 (schema review in envtest: a reference with a `namespace` field is rejected as an unknown field).

#### Scenario: Cross-namespace reference impossible

- **WHEN** a client sets `spec.tls.client.secretRef: {name: certs, namespace: other}`
- **THEN** the API server SHALL reject the unknown field `namespace` in strict field validation, or prune it, and the operator SHALL read only `certs` in the CR's namespace

### Requirement API-009 API-009__STATUS-SUBRESOURCE

The CRD SHALL enable the status subresource. A change under `spec` SHALL increment `metadata.generation`; a status write SHALL NOT. Clients other than the operator SHALL NOT be able to change status through the main resource endpoint.

Basis: Upstream (Kubebuilder) — status subresource and generation semantics ([EV-KB-01](../../traceability.md#traceability-002__pinned-evidence)).
Verification: test T-API-009 (envtest: spec update increments generation; status update does not; status in a main-endpoint update is ignored).

#### Scenario: Status written through the main endpoint

- **WHEN** a client updates the CR through the main endpoint with a changed `status`
- **THEN** the stored `status` SHALL be unchanged

### Requirement API-010 API-010__EXTERNAL-NATS-CONNECTION

An application that uses an existing NATS SHALL be configurable through its own chart values with a server URL and the name of an existing credentials Secret in the application namespace. This path SHALL NOT require a CR, the operator, the CRD or any of Flux, Argo CD and NACK. For a cluster created from a CR, the application uses the same two values: the client URL of [NETWORKING-008](../networking/spec.md#requirement-networking-008-networking-008__status-client-url) and a credentials Secret that the application owner keeps. The operator SHALL NOT write a connection Secret.

Basis: Proposed.
Verification: test T-API-010 (e2e on a cluster without the CRD: an application connects to an external NATS with a URL and an existing Secret).

#### Scenario: External NATS without the operator

- **GIVEN** a cluster where the CRD is not installed and a NATS server reachable at `nats://nats.shared.svc:4222`
- **WHEN** an application is installed with that URL and the name of an existing credentials Secret
- **THEN** the application SHALL connect and publish a message
- **AND** no CR, CRD or operator object SHALL exist in the cluster

### Requirement API-011 API-011__NAME-LENGTH

The CR name SHALL be a DNS label that starts with a letter and has at most 52 characters, rejected at admission otherwise. The length keeps the StatefulSet name, pod names and the `controller-revision-hash` label derived from it within 63 characters. The first letter is required because the CR name is also the name of the client Service, and Kubernetes 1.26 refuses a Service name that starts with a digit.

Basis: Kubernetes — the StatefulSet controller names each revision `<StatefulSet name>-<hash>`, where the hash has at most 10 characters, and sets that name as the pod label `controller-revision-hash`, whose value may have at most 63 characters; 63 − 1 − 10 = 52 ([EV-K8S-07](../../traceability.md#traceability-002__pinned-evidence)); Kubernetes — a 1.26 API server refuses a Service named `1abc` ([EV-K8S-15](../../traceability.md#traceability-002__pinned-evidence)); Proposed — rejecting such names at admission.
Verification: test T-API-011 (envtest: a 53-character name is rejected; a 52-character name produces a StatefulSet whose pods start; a name that starts with a digit is rejected).

#### Scenario: Name too long

- **WHEN** a client creates a CR whose name has 53 characters
- **THEN** the API server SHALL reject it with a validation error on `metadata.name`

#### Scenario: Name starts with a digit

- **WHEN** a client creates a CR named `1abc`
- **THEN** the API server SHALL reject it with a validation error on `metadata.name`

### Requirement API-012 API-012__SYSTEM-ACCOUNT-AND-SCALE-DOWN-FIELDS

The spec SHALL have two optional fields: `spec.systemAccount.secretRef`, a reference to a Secret in the CR namespace that holds, in the keys `user` and `password`, the credentials of a user of the NATS system account `$SYS`, created by the application owner, where that user is defined in the `auth.conf` fragment of [SECURITY-003](../security/spec.md#requirement-security-003-security-003__credentials-secret-reference); and `spec.scaleDown.acknowledge`, an integer that, when set, SHALL be one of `1`, `3`, `5`. Neither has a default. Their use is defined by [LIFECYCLE-010](../lifecycle/spec.md#requirement-lifecycle-010-lifecycle-010__scale-down-guard) and [SECURITY-008](../security/spec.md#requirement-security-008-security-008__secret-readers).

Basis: Proposed.
Verification: test T-API-012 (envtest: both fields optional; `acknowledge: 2` rejected; `acknowledge: 3` accepted).

#### Scenario: Invalid acknowledgement

- **WHEN** a client sets `spec.scaleDown.acknowledge: 2`
- **THEN** the API server SHALL reject the request with a validation error that names `spec.scaleDown.acknowledge`

### Requirement API-013 API-013__KIND-GROUP-AND-OBJECT-NAMES

The CRD SHALL define kind `NatsServerCluster`, plural `natsserverclusters`, short name `nsc`, in API group `nats.askripe.github.io`, version `v1alpha1`. For a CR named `X` the operator SHALL name its objects as follows:

| Object | Name |
|---|---|
| StatefulSet, client Service, PodDisruptionBudget | `X` |
| Headless Service | `X-headless` |
| ConfigMap | `X-config` |
| JetStream claim template | `js`, so the PVCs are `js-X-0`, `js-X-1`, … |
| `Certificate` and its Secret, only with `spec.tls.certManager.enabled` ([SECURITY-012](../security/spec.md#requirement-security-012-security-012__certificates-through-cert-manager)) | `X-tls` |

`kubectl get nsc` SHALL show the columns `Ready` (status of the condition), `Replicas` (`spec.replicas`), `Version` (`status.version`) and `Age`.

Every managed object SHALL carry the labels `app.kubernetes.io/name: nats`, `app.kubernetes.io/instance: X` and `app.kubernetes.io/managed-by: nats-operator`; the claim template SHALL also carry `nats.askripe.github.io/cluster-uid: <CR uid>` ([RECONCILIATION-002](../reconciliation/spec.md#requirement-reconciliation-002-reconciliation-002__controller-owner-reference)).

Basis: Upstream (chart) — main name plus `-headless` and `-config` suffixes for the same objects ([EV-CHART-03](../../traceability.md#traceability-002__pinned-evidence), [EV-CHART-04](../../traceability.md#traceability-002__pinned-evidence)); Proposed — the group, the kind chosen to differ from `NatsCluster`, which Crewlet (`nats.crewlet.cloud`) already uses ([EV-CREWLET-04](../../traceability.md#traceability-002__pinned-evidence)), and the labels.
Verification: test T-API-013 (envtest: CRD names, group and columns; unit test of the rendered object names and labels for CR `events`).

#### Scenario: Objects of CR events

- **GIVEN** a three-server `NatsServerCluster` named `events` with JetStream file storage
- **WHEN** reconciliation completes
- **THEN** the namespace SHALL contain StatefulSet `events`, Services `events` and `events-headless`, ConfigMap `events-config`, PodDisruptionBudget `events` and PVCs `js-events-0`, `js-events-1`, `js-events-2`
- **AND** `kubectl get nsc` SHALL list `events`

### Requirement API-014 API-014__OPERATOR-RELEASE-VALUES

The operator release of [API-003](#requirement-api-003-api-003__separate-operator-release) SHALL install the CRD from the chart's `crds/` directory, one Deployment, its ServiceAccount, the RBAC of [SECURITY-010](../security/spec.md#requirement-security-010-security-010__minimal-rbac) and, with metrics enabled, one Service with the name of the Deployment and the suffix `-metrics`. The Deployment has the name of the release when that contains `nats-operator`, and `<release name>-nats-operator` otherwise. It SHALL be configured by these chart values:

| Value | Default | Meaning |
|---|---|---|
| `watchNamespaces` | `["*"]` | Watched namespaces ([SECURITY-011](../security/spec.md#requirement-security-011-security-011__watch-scope)) |
| `image.repository`, `image.tag`, `image.digest`, `image.pullPolicy`, `imagePullSecrets` | the released image, the chart's `appVersion`, empty, `IfNotPresent`, empty | Operator image; with `digest` set, `tag` is ignored |
| `replicaCount` | `1` | Operator pods; more than one is safe ([RECONCILIATION-010](../reconciliation/spec.md#requirement-reconciliation-010-reconciliation-010__single-active-writer)) |
| `maxConcurrentReconciles` | `4` | CRs reconciled at the same time ([READINESS-013](../readiness/spec.md#requirement-readiness-013-readiness-013__health-reads)) |
| `natsDefaults.probes` | see [READINESS-010](../readiness/spec.md#requirement-readiness-010-readiness-010__pod-probes) | Probes of every NATS container |
| `natsDefaults.imageRepository`, `natsDefaults.reloaderImage` | `nats`, `natsio/nats-server-config-reloader:0.25.0` | Images of every server pod ([LIFECYCLE-019](../lifecycle/spec.md#requirement-lifecycle-019-lifecycle-019__server-pod)) |
| `natsDefaults.resources`, `natsDefaults.reloaderResources` | empty; request and limit of `50m` CPU and `32Mi` memory | Resources of every NATS container, overridden value by value by `spec.resources` of the CR, and of every reloader container ([LIFECYCLE-019](../lifecycle/spec.md#requirement-lifecycle-019-lifecycle-019__server-pod)) |
| `metrics.enabled`, `metrics.port`, `metrics.service.enabled` | `true`, `8080`, `true` | Metrics over plain HTTP inside the cluster ([LIFECYCLE-017](../lifecycle/spec.md#requirement-lifecycle-017-lifecycle-017__diagnostics)) |
| `resources`, `nodeSelector`, `tolerations`, `affinity`, `podAnnotations` | request of `10m` CPU and `64Mi` memory, limits of `500m` and `128Mi`; the others empty | The operator pod itself |

A change of any value under `natsDefaults` restarts the servers of every managed cluster ([LIFECYCLE-015](../lifecycle/spec.md#requirement-lifecycle-015-lifecycle-015__operator-uninstall)).

The operator pod SHALL run as a non-root user with a read-only root file system, without capabilities or privilege escalation and with the `RuntimeDefault` seccomp profile. It SHALL serve a liveness and a readiness probe on port `8081`. It SHALL always use leader election through the Lease `94bfdea1.askripe.github.io` in the release namespace.

The operator SHALL read the version of the API server once, at its start. After a Kubernetes upgrade, behaviour that depends on this version ([LIFECYCLE-013](../lifecycle/spec.md#requirement-lifecycle-013-lifecycle-013__pvc-retention-policy)) changes only after the operator restarts; the version in the `Reconciled` message is the one read at the start.

Basis: Proposed.
Verification: test T-API-014 (chart test: rendered objects and arguments for the default values and for changed values; the resource defaults of the chart equal those of the operator).

#### Scenario: Default installation

- **WHEN** the operator chart is rendered with its default values
- **THEN** it SHALL contain one Deployment with one replica, a ServiceAccount, a ClusterRole with its binding, a Role with its binding for the Lease, and a metrics Service on port `8080`
- **AND** the operator container SHALL run as non-root with a read-only root file system

#### Scenario: Metrics disabled

- **WHEN** the chart is rendered with `metrics.enabled: false`
- **THEN** no metrics Service SHALL be rendered and the operator SHALL open no metrics port

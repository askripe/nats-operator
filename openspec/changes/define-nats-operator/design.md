# Design: define the NATS operator contract

This document is non-normative. It records the upstream inputs, the options for the open decisions of the [proposal](proposal.md) and the criteria for choosing. Evidence IDs resolve in [traceability](../../traceability.md#traceability-002__pinned-evidence).

## Upstream chart map

What the official chart `nats` 2.15.3 renders, with the owner and lifecycle that Helm gives each object. "Release" means the Helm release owns the object through the release manifest.

| Chart input (values) | Rendered object | Owner in the chart | What updates it | On `helm uninstall` | Evidence |
|---|---|---|---|---|---|
| `config.*`, `configMap.*` | ConfigMap with `nats.conf` | Release | Any value under `config` | Deleted | EV-CHART-03 |
| `config.cluster.enabled`, `.replicas` | StatefulSet `replicas`; routes in `nats.conf` | Release | Replica value | Deleted | EV-CHART-03, EV-CHART-05 |
| `statefulSet.*`, `podTemplate.*`, `container.*` | StatefulSet with `podManagementPolicy: Parallel`, NATS container, probes, preStop | Release | Image, resources, probes, merge/patch values | Deleted | EV-CHART-03, EV-CHART-06, EV-CHART-07 |
| `reloader.enabled` (default `true`) | Reloader sidecar; `shareProcessNamespace: true` | Release | Reloader values | Deleted | EV-CHART-09 |
| `podTemplate.configChecksumAnnotation` (default `false`) | `checksum/config` pod annotation; a config change restarts pods | Release | Config change | Deleted | EV-CHART-09 |
| `config.jetstream.fileStore.pvc.*` | StatefulSet claim template, RWO, `10Gi`; `max_file_store` from its size | Release (template); PVCs created by the StatefulSet controller | Template is immutable in the StatefulSet; changes need the documented workaround | PVCs retained (no retention policy rendered) | EV-CHART-10, EV-CHART-11, EV-K8S-02 |
| `service.*` | Client Service with the ports enabled per protocol | Release | Port or protocol values | Deleted | EV-CHART-04 |
| `headlessService.*` | Headless Service, `publishNotReadyAddresses: true` | Release | Protocol values | Deleted | EV-CHART-04 |
| `podDisruptionBudget.enabled` (default `true`) | PDB `maxUnavailable: 1` | Release | Toggle | Deleted | EV-CHART-08 |
| `config.*.tls`, `tlsCA` | Secret volumes and TLS blocks referring to existing Secrets | Release (volumes); Secrets are external | Secret name values | Volumes deleted with the StatefulSet; Secrets untouched | EV-CHART-13 |
| `natsBox.*`, `promExporter.*`, `podMonitor.*`, `ingress.*`, `serviceAccount.*` | nats-box Deployment, exporter sidecar, PodMonitor, Ingress, ServiceAccount | Release | Their values | Deleted | file list of the chart at the pinned tag |

Observations that shape the contract:

- The chart's readiness probe uses `js-server-only`, so a ready pod says nothing about JetStream ([EV-NATS-01](../../traceability.md#traceability-002__pinned-evidence), [EV-CHART-06](../../traceability.md#traceability-002__pinned-evidence)).
- The chart allows 2 servers with JetStream; two servers cannot keep a meta quorum after losing one ([EV-CHART-02](../../traceability.md#traceability-002__pinned-evidence)).
- The chart sets no PVC retention policy, so PVCs always survive; nothing protects a reinstalled release from stale JetStream state.
- Helm rolls the StatefulSet with the Kubernetes rolling update and has no NATS-aware gate between pods.

## Rendering in the controller or reusing the chart (`DECISION-03`)

Accepted: option A. The controller renders the objects of a NATS cluster itself; the official chart `nats` 2.15.3 is a reference for defaults, probes, ports and graceful shutdown values, cited in the specifications. The table below keeps the comparison that informed the choice.

| Criterion | A. Controller renders objects (accepted) | B. Controller drives the official chart through the Helm SDK per CR | C. No operator; applications install the chart |
|---|---|---|---|
| Who changes objects | The operator only, from the CR | The Helm release inside the operator; Helm 3-way merge decides | Each application's release |
| Drift and restore ([RECONCILIATION-004](../../specs/reconciliation/spec.md#requirement-reconciliation-004-reconciliation-004__restore-deleted-or-changed-object)) | Every reconcile | Only on a Helm upgrade; drift between upgrades stays | Only on the next application release |
| Name conflict handling ([RECONCILIATION-006](../../specs/reconciliation/spec.md#requirement-reconciliation-006-reconciliation-006__name-conflict)) | Explicit check of the controller reference | Helm refuses objects it does not own, error text only | Same as B |
| Removal of disabled objects ([RECONCILIATION-007](../../specs/reconciliation/spec.md#requirement-reconciliation-007-reconciliation-007__disabled-object-removal)) | Explicit, same reconcile | Helm removes objects missing from the new manifest | Same as B |
| Rollout gating on NATS health ([LIFECYCLE-003](../../specs/lifecycle/spec.md#requirement-lifecycle-003-lifecycle-003__rollout-step-gating)) | Partition controlled by the operator | Needs the operator to patch the partition behind Helm, creating a second writer | Not available |
| Data responsibility (PVC retention, stale guard) | In the operator ([STORAGE-007](../../specs/storage/spec.md#requirement-storage-007-storage-007__stale-storage-guard)) | Split: Helm renders the template, the operator guards | With each application owner |
| Upstream chart upgrades | Manual port of relevant changes | Automatic, including breaking immutable-field changes ([EV-CHART-11](../../traceability.md#traceability-002__pinned-evidence)) | Each application upgrades on its own |
| RBAC of the operator | The table of [SECURITY-010](../../specs/security/spec.md#requirement-security-010-security-010__minimal-rbac) | Plus Secrets write for Helm release storage and every kind the chart can render | None |
| Test surface | Unit tests of builders plus envtest | Chart rendering plus Helm state | Chart only |

Conclusion for the decision: in A the responsibility for objects and for data sits in one place, the operator, and every guarantee in the specifications has a single writer. In B, responsibility for objects is split between Helm and the operator, rollout gating and drift correction require the operator to write the same StatefulSet behind Helm, and the operator needs write access to Secrets. C provides none of the gating or guards. The chart remains the reference for defaults, probes, ports and graceful shutdown values, cited in the specifications.

## Operator scope (`DECISION-02`)

Accepted: both forms are supported by one release through `watchNamespaces`; the default `["*"]` is cluster-wide ([SECURITY-010](../../specs/security/spec.md#requirement-security-010-security-010__minimal-rbac), [SECURITY-011](../../specs/security/spec.md#requirement-security-011-security-011__watch-scope)). With one release the CRD always has a single owner. The table below keeps the comparison that informed the choice.

| Aspect | Explicit namespace list | Cluster-wide (default) |
|---|---|---|
| Installation | One operator release per namespace or per listed set of namespaces; `WATCH_NAMESPACE` with the list | One release for the cluster |
| RBAC object | A Role and RoleBinding in each watched namespace with the rules of [SECURITY-010](../../specs/security/spec.md#requirement-security-010-security-010__minimal-rbac); a Role for the Lease in the operator namespace | One ClusterRole and ClusterRoleBinding with the same rules in every namespace |
| Secret read scope | Watched namespaces only | Every namespace |
| CRD | Cluster-scoped object in both cases; must be installed once, so several namespace-scoped releases need one owner of the CRD (a separate CRD release or one designated release) | Shipped by the single release |
| Adding a namespace | Upgrade the release with the new list (adds a Role) | Nothing to do |
| Operator upgrade | Each release upgraded separately; versions can differ between releases, while the CRD is shared | One upgrade |
| Blast radius of a faulty operator | Its namespaces | All CRs |
| Monitoring and support | Several operator Deployments to watch | One |

Criteria: who may grant Secret read in which namespaces, how many tenants share the cluster, and whether one CRD version can serve releases of different versions.

## Configuration and Secret change application (`DECISION-04`)

Accepted: reloadable changes go through the reloader sidecar without restart; all other changes go through the checksum annotation and the gated rolling restart. The reloadable set is taken from `diffOptions` in `server/reload.go` at v2.15.3 ([EV-NATS-11](../../traceability.md#traceability-002__pinned-evidence)) and must be re-read for every new supported NATS version. Configuration is confirmed by `config_digest` and `config_load_time` in `/varz` (extended 2026-12-22: with the digest alone, a return to the previous `auth.conf` stayed pending forever); certificates by the TLS handshake serial. The table below keeps the comparison that informed the choice.

| Option | How | Observable "applied" | Trade-off |
|---|---|---|---|
| Reloader sidecar (accepted for reloadable changes) | Kubelet updates mounted ConfigMap and Secret files; the sidecar sends the reload signal to the server | TLS handshake serial ([SECURITY-007](../../specs/security/spec.md#requirement-security-007-security-007__rotation-applied-signal)); `/varz` values for configuration | No restart; requires `shareProcessNamespace` and a second image; propagation time of mounted files is not covered by the pinned sources |
| Checksum annotation, gated rolling restart (accepted for all other changes) | The operator stamps a hash of the configuration and Secret versions on the pod template; the rollout gate of [LIFECYCLE-003](../../specs/lifecycle/spec.md#requirement-lifecycle-003-lifecycle-003__rollout-step-gating) applies | StatefulSet revision plus the same handshake check | Every rotation restarts all servers; simplest and always correct |
| Operator sends reload itself | Reload over the system account or exec | Same | Needs exec or system credentials in the operator; rejected by [SECURITY-010](../../specs/security/spec.md#requirement-security-010-security-010__minimal-rbac) |

At v2.15.3, `lame_duck_grace_period` and `lame_duck_duration` fall into the default branch of `diffOptions` and are not reloadable.

## Scale-down and peer removal (`DECISION-05`)

Accepted: option 1. Reason recorded for the choice: without removal the meta group keeps the removed servers as offline peers, so a five-to-three scale-down leaves a quorum of 3 of 5 that any single further failure breaks ([EV-NATS-12](../../traceability.md#traceability-002__pinned-evidence)).

- Option 1 (accepted): after the guard of [LIFECYCLE-010](../../specs/lifecycle/spec.md#requirement-lifecycle-010-lifecycle-010__scale-down-guard) passes, the operator lowers the replicas, waits for the pods to terminate and calls `$JS.API.SERVER.REMOVE` for each removed server name, but only when `spec.scaleDown.acknowledge` equals the target size. Needs system-account credentials for the operator.
- Option 2: the operator stops after the pods are gone and reports the server names to remove; an administrator runs the peer removal. No NATS credentials in the operator.
- Criteria: whether the operator may hold system-account credentials; how often scale-down happens.

## Other decisions

| ID | Options | Criteria |
|---|---|---|
| `DECISION-01` | Accepted: `NatsServerCluster` in `nats.askripe.github.io/v1alpha1`, chart-style object names. Rejected alternative: kind `NatsCluster` | `NatsCluster` is used by Crewlet and the legacy operator, and the same plural in two groups makes `kubectl get natsclusters` ambiguous; the group is a domain the repository owner controls |
| `DECISION-06` | Accepted: not supported. Rejected alternative: a documented migration by the operator | nats-server v2.15.3 deletes single-server streams as orphans after a restart in clustered mode ([EV-NATS-13](../../traceability.md#traceability-002__pinned-evidence)), so an in-place change of `spec.replicas` would destroy the data |
| `DECISION-07` | Accepted: plain garbage collection, no finalizer. Rejected alternative: a finalizer that scales to 0 first | Scale to 0 gives an order only with `OrderedReady`; with `Parallel` all pods stop at once ([EV-K8S-02](../../traceability.md#traceability-002__pinned-evidence), [EV-K8S-06](../../traceability.md#traceability-002__pinned-evidence)); a finalizer blocks deletion of the CR and its namespace while the operator is absent, which conflicts with [LIFECYCLE-015](../../specs/lifecycle/spec.md#requirement-lifecycle-015-lifecycle-015__operator-uninstall) |
| `DECISION-08` | Accepted: two minor versions per release; one-minor upgrades; downgrade with `allowDowngrade` | On downgrade nats-server keeps data but takes newer-level streams and consumers offline ([EV-NATS-14](../../traceability.md#traceability-002__pinned-evidence)); the one-minor rule is our caution, not an upstream requirement |
| `DECISION-09` | Accepted: immutable size; growth through a new CR. Rejected alternative: the operator expands each PVC and recreates the StatefulSet without cascading deletion | The alternative needs PVC write and StatefulSet delete rights, a storage class with volume expansion (not covered by the pinned sources) and a restart for `max_file_store`, which NATS does not reload ([EV-NATS-11](../../traceability.md#traceability-002__pinned-evidence)) |
| `DECISION-10` | Accepted: configuration fragment in a Secret. Rejected alternatives: structured users in the CR referencing password keys; JWT resolver | The application owner owns the credential lifecycle; NATS validates the fragment and keeps the old configuration on a failed reload ([EV-NATS-11](../../traceability.md#traceability-002__pinned-evidence)); a structured API would also need accounts and nkeys; the JWT resolver needs its own PVC and is out of scope |
| `DECISION-11` | Accepted: off by default, fixed at creation. Rejected alternative: on by default | A minimal CR should not allocate storage; enabling or disabling file storage later changes the immutable claim templates ([EV-CHART-11](../../traceability.md#traceability-002__pinned-evidence)) |
| `DECISION-12` | Accepted: plain HTTP within the pod network, a documented ingress rule, no NetworkPolicy from the operator. Rejected alternatives: monitor TLS; an operator-created NetworkPolicy | Monitoring has no authentication in NATS and HTTPS adds no client authentication ([EV-NATS-15](../../traceability.md#traceability-002__pinned-evidence)); a NetworkPolicy selecting the NATS pods isolates them for every unlisted client |
| `DECISION-13` | Accepted: no connection Secret; URL derived from the CR name and published in status. Rejected alternative: an operator-written connection Secret per CR | The alternative needs Secret write access in every namespace and makes applications wait for the operator; a Helm chart cannot read the status of a CR it creates in the same release |
| `DECISION-14` | Accepted: liveness `/healthz?js-server-only=true`. Rejected alternative: the chart's `js-enabled-only` | With `js-enabled-only` a full JetStream volume made kubelet restart every server, each restart ended in a fatal JetStream start, and the whole cluster including core NATS went to `CrashLoopBackOff`; a `max_file_store` equal to the volume did not prevent it on an 8 MiB volume ([EV-ORB-02](../../traceability.md#traceability-002__pinned-evidence), [EV-ORB-03](../../traceability.md#traceability-002__pinned-evidence)). Cost: after the cause is fixed the pod is restarted by hand (`kubectl delete pod`); re-enabling without restart is not verified |
| `DECISION-15` | Accepted: probe values in the operator chart (`natsDefaults.probes`), one set for all managed clusters, a change documented as dangerous. Rejected alternatives: values fixed in the controller; a probe field in the CR | Fixed values cannot be adjusted without a new operator build; a CR field is an API change and lets each cluster drift from the tested defaults. Cost: a changed value restarts every NATS server pod of every managed cluster on the operator upgrade, one server at a time per cluster, so it is documented as a dangerous change with its reasons in the chart README, the `values.yaml` comment and the release notes |
| `DECISION-16` | Accepted: exact match with `tls.crt`. Rejected alternatives: TLS without verification (what postgres-operator v2.0.3 does with `sslmode=require`); verification by the CA of `spec.tls.ca` (needs a CA the user may not have); refusing removal with TLS; certificates issued by the operator itself (needs Secret write in every namespace). Compared in the working notes against postgres-operator v2.0.3 and dragonfly-operator v1.9.0 | No new rights: the operator already reads `tls.crt` for the serial number of SECURITY-007. Cost: during a certificate rotation the servers present the old certificate, so a removal waits until the rotation is applied |
| `DECISION-17` | Accepted: a `Certificate` created by the operator from `spec.tls.certManager.issuerRef`. Rejected alternative: cert-manager annotations on the Service | cert-manager v1.22.0 handles the issuer annotations only on Ingress, Gateway and ListenerSet ([EV-CM-01](../../traceability.md#traceability-002__pinned-evidence)). The operator gets write access to `certificates.cert-manager.io`, not to Secrets: cert-manager writes the Secret |
| `DECISION-18` | Accepted: `Status().Patch` with `client.MergeFrom`, deletes with `Preconditions{UID}`, as dragonfly-operator v1.9.0 (`internal/controller/dragonfly_instance.go` L346–348, L453–462). Rejected alternatives: `Status().Update` (the Kubebuilder v4.16.0 `deploy-image` template; on test cluster A 2026-12-21 it gave three `the object has been modified` reconcile errors in 40 s after a create); ignoring the conflict as a warning, as postgres-operator v2.0.3 does (`pkg/cluster/sync.go` L60–65); retry with an uncached read | The version check protects against a second writer, which leader election already excludes. Lists in the status (conditions, secrets) are replaced as a whole; the operator recomputes them in full on every reconcile |
| `DECISION-19` | Accepted: omit `maxUnavailable`; send the PVC retention policy only for a `Delete` on Kubernetes 1.27+ (version read once at operator start). Rejected: always sending both fields, as before | On test cluster A (v1.26.6) both fields were dropped and every reconcile rewrote the StatefulSet ([EV-K8S-14](../../traceability.md#traceability-002__pinned-evidence)); `maxUnavailable` is dropped on every API server before 1.37. The pace of a rollout is set by the operator's partition, so the field adds nothing; `Retain`/`Retain` is the behaviour without the field |
| `DECISION-20` | Accepted: two stages for Secret references, held back options that need a restart. Rejected alternatives: only describing the previous order, in which both changed at once; refusing to switch route TLS on an existing cluster; restarting all servers at the same time; describing that no rotation works while a rollout is held | A server refuses a reload of a configuration that names a file it does not mount, and does not start with it when its container restarts ([EV-DOCKER-05](../../traceability.md#traceability-002__pinned-evidence)); one option that needs a restart makes NATS refuse the whole reload, a new password included ([EV-DOCKER-06](../../traceability.md#traceability-002__pinned-evidence)). The price is a second rollout in one case, client TLS together with `websocket` or `leafnodes` |
| `DECISION-21` | Accepted: seven optional fields, copied into the pod template; resources merged value by value. Rejected alternatives: only `spec.resources`; `spec.resources` and the spreading over nodes without the other fields | Every cluster needs its own resources; without requests the pods are among the first evicted. A namespace that enforces the Pod Security level `restricted` refuses pods without the security contexts, and a private registry needs the pull secrets |
| `DECISION-22` | Accepted: `ApplyFailed` before `SecretNotFound`, all problems in the message. Rejected alternatives: this order only for the `Certificate`; all problems in the message with the previous order | Without cert-manager the `Certificate` cannot be written, and its Secret is therefore missing: the missing Secret alone does not show the cause |

## Reconcile mechanics (for implementation)

- Builders render the desired objects from the CR; applying uses server-side apply with a fixed field manager and forced ownership, accepted 2026-12-21: without it a field changed by another client could not be restored ([RECONCILIATION-004](../../specs/reconciliation/spec.md#requirement-reconciliation-004-reconciliation-004__restore-deleted-or-changed-object)). Ownership is forced only on objects that carry the controller reference; a foreign object is never applied. The port list of a managed Service is replaced as a whole when it differs (RECONCILIATION-004). Before apply the operator reads the live object and stops with `NameConflict` when it lacks the controller reference ([RECONCILIATION-006](../../specs/reconciliation/spec.md#requirement-reconciliation-006-reconciliation-006__name-conflict)).
- Removal of disabled objects lists objects of each managed kind by the instance label and deletes those that carry the CR's controller reference and are not desired.
- Watches: `For` the CR; `Owns` StatefulSet, Services, ConfigMap, PDB; `Watches` Secrets with an index from Secret name to CRs that reference it; `Watches` pods of the StatefulSet for readiness changes; periodic requeue for health ([RECONCILIATION-009](../../specs/reconciliation/spec.md#requirement-reconciliation-009-reconciliation-009__reconcile-triggers)).
- Health client: HTTP to `<pod IP>:8222`, the IP taken from the pod object, timeout 5 s per call, run concurrently for all servers; a pod without an IP is reported at once, without a call. DNS names are not used for these reads: on test cluster A on 2026-12-22 (CoreDNS `ttl 30`, `cache 30`) a recreated server that was already ready was read as unreachable, and the CR showed it so for a minute. The certificate serial of [SECURITY-007](../../specs/security/spec.md#requirement-security-007-security-007__rotation-applied-signal) is read from the pod IP as well.

## Comparison findings from Crewlet

| Question | What Crewlet does at `e2b16bc` | New contract |
|---|---|---|
| When are disabled resources removed | Never; builders return nil and only apply is called | [RECONCILIATION-007](../../specs/reconciliation/spec.md#requirement-reconciliation-007-reconciliation-007__disabled-object-removal) |
| What starts a reconcile when a source Secret changes | Nothing; only owned Secrets are watched | [RECONCILIATION-009](../../specs/reconciliation/spec.md#requirement-reconciliation-009-reconciliation-009__reconcile-triggers), [SECURITY-006](../../specs/security/spec.md#requirement-security-006-security-006__rotation-trigger) |
| What `Available` checks | One ready StatefulSet replica is enough | [READINESS-007](../../specs/readiness/spec.md#requirement-readiness-007-readiness-007__jetstream-available) |
| How operator rights are limited; PVC on CR deletion | ClusterRole with Secret write in all namespaces; no retention policy, PVCs always retained | [SECURITY-010](../../specs/security/spec.md#requirement-security-010-security-010__minimal-rbac), [LIFECYCLE-012](../../specs/lifecycle/spec.md#requirement-lifecycle-012-lifecycle-012__cr-deletion), [LIFECYCLE-013](../../specs/lifecycle/spec.md#requirement-lifecycle-013-lifecycle-013__pvc-retention-policy) |

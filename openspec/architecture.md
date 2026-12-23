# NATS operator architecture

## ARCHITECTURE-001__OVERVIEW

The operator turns one namespaced CR into one NATS cluster in the same namespace. It renders the Kubernetes objects for the cluster, lets the StatefulSet controller run the pods and create their volumes, reads the NATS monitoring endpoints and writes the outcome into the CR status. [Capability specifications](project.md#project-007__capabilities) define the contract. The controller renders these objects itself; the official Helm chart is a reference for values and practices only ([design](changes/define-nats-operator/design.md)).

## ARCHITECTURE-002__COMPONENTS-AND-BOUNDARIES

| Component | Installed by | Responsibility |
|---|---|---|
| Operator release | The platform team, one Helm release | CRD, operator Deployment, its ServiceAccount, RBAC and leader-election Lease. Watches CRs in the namespaces of `watchNamespaces`, all namespaces by default. [SECURITY-011](specs/security/spec.md#requirement-security-011-security-011__watch-scope) [API-003](specs/api/spec.md#requirement-api-003-api-003__separate-operator-release) |
| Application chart | The application owner | Creates the CR and the referenced Secrets in the application namespace, or passes an external NATS address and credentials to the application. It never ships the CRD. [API-003](specs/api/spec.md#requirement-api-003-api-003__separate-operator-release), [API-010](specs/api/spec.md#requirement-api-010-api-010__external-nats-connection) |
| Operator controller | Operator release | Renders and reconciles managed objects, gates rollouts, evaluates NATS health, writes status. [reconciliation](specs/reconciliation/spec.md) |
| StatefulSet controller | Kubernetes | Creates pods and PVCs from templates, performs the rolling update one pod at a time, applies the PVC retention policy. [EV-K8S-01](traceability.md#traceability-002__pinned-evidence) |
| cert-manager | The platform team; needed only for `spec.tls.certManager` | Issues the Secret `X-tls` from the `Certificate` the operator creates. [SECURITY-012](specs/security/spec.md#requirement-security-012-security-012__certificates-through-cert-manager) |
| Kubelet | Kubernetes | Mounts the ConfigMap and referenced Secrets into the pods, runs probes and the preStop hook. |
| NATS server | Pods | Serves clients, forms routes and the JetStream meta group, reports health on the monitor port. |

## ARCHITECTURE-003__RESOURCE-PATH-AND-OWNERSHIP

```text
CR (namespace N, name X, uid U)
 ├─ ConfigMap  X-config        nats.conf                     ┐
 ├─ Service    X               client port 4222              │ managed objects:
 ├─ Service    X-headless      nats, cluster, monitor ports  │ controller owner reference -> U,
 ├─ PodDisruptionBudget X      maxUnavailable 1 (replicas>1) │ written only by the operator
 ├─ Certificate X-tls          only with tls.certManager     │
 └─ StatefulSet X              replicas, pod template,       ┘
     │                         volumeClaimTemplates, PVC retention policy
     ├─ Pod X-0 … X-(n-1)      owner: StatefulSet
     └─ PVC js-X-0 … js-X-(n-1) created by StatefulSet controller from the template;
                               labelled with U; owner reference only per retention policy
Referenced Secrets (TLS, credentials)  owned by the application owner; read-only for the operator
Secret X-tls (with tls.certManager)    written by cert-manager; read-only for the operator
Status of CR <- operator: StatefulSet status, EndpointSlices, /healthz and /varz of each server
```

Object names follow [API-013](specs/api/spec.md#requirement-api-013-api-013__kind-group-and-object-names).

| Resource | Created by | Owner | What triggers its update | Fate on CR deletion |
|---|---|---|---|---|
| ConfigMap | Operator | CR (controller reference) | Change of the rendered `nats.conf` (spec change), in the order of [LIFECYCLE-016](specs/lifecycle/spec.md#requirement-lifecycle-016-lifecycle-016__configuration-change-application) | Deleted by garbage collection |
| Client Service | Operator | CR | Spec change of ports or Service type; drift | Deleted by garbage collection |
| Headless Service | Operator | CR | Change of `spec.replicas` across 1 and of TLS; drift | Deleted by garbage collection |
| PodDisruptionBudget | Operator, only when replicas > 1 | CR | Replica change across 1; disabled -> deleted ([RECONCILIATION-007](specs/reconciliation/spec.md#requirement-reconciliation-007-reconciliation-007__disabled-object-removal)) | Deleted by garbage collection |
| `Certificate` | Operator, only with `spec.tls.certManager.enabled` | CR | Change of the issuer reference; drift, restored by the periodic resync; disabled -> deleted | Deleted by garbage collection |
| StatefulSet | Operator | CR | Spec change of version, replicas, resources, scheduling and security fields, listeners, Secret references; `natsDefaults` of the operator release ([LIFECYCLE-015](specs/lifecycle/spec.md#requirement-lifecycle-015-lifecycle-015__operator-uninstall)); rollout gating changes the partition ([LIFECYCLE-003](specs/lifecycle/spec.md#requirement-lifecycle-003-lifecycle-003__rollout-step-gating)) | Deleted by garbage collection; no finalizer ([LIFECYCLE-012](specs/lifecycle/spec.md#requirement-lifecycle-012-lifecycle-012__cr-deletion)) |
| Pods | StatefulSet controller | StatefulSet | Template revision; operator never edits pods | Terminated with the StatefulSet |
| PVCs | StatefulSet controller | None by default; the StatefulSet when the retention policy is `Delete` | Never updated by the operator | Retained by default; deleted only when `spec.jetstream.fileStore.retention.whenDeleted` is `Delete` ([LIFECYCLE-013](specs/lifecycle/spec.md#requirement-lifecycle-013-lifecycle-013__pvc-retention-policy)) |
| Referenced Secrets | Application owner | Application owner | Owner's rotation | Untouched |
| Secret `X-tls` | cert-manager | cert-manager | Issue and renewal | Untouched by the operator |
| CR status | Operator | CR | A changed condition or field; the time of the health read once per 60 seconds ([READINESS-003](specs/readiness/spec.md#requirement-readiness-003-readiness-003__freshness)) | Removed with the CR |

## ARCHITECTURE-004__STATUS-PATH

The operator writes status only through the status subresource. Each condition carries the generation it was computed for. The inputs are separate so that pod readiness is never read as JetStream availability:

1. StatefulSet status -> `PodsReady`, `RolloutComplete` ([READINESS-004](specs/readiness/spec.md#requirement-readiness-004-readiness-004__pods-ready), [READINESS-006](specs/readiness/spec.md#requirement-readiness-006-readiness-006__rollout-complete));
2. EndpointSlices of the client Service -> `ClientServiceAvailable` ([READINESS-005](specs/readiness/spec.md#requirement-readiness-005-readiness-005__client-service-available));
3. `/healthz` of every server, reached at the pod IP on the monitor port -> `JetStreamAvailable`, `Degraded` ([READINESS-007](specs/readiness/spec.md#requirement-readiness-007-readiness-007__jetstream-available), [READINESS-008](specs/readiness/spec.md#requirement-readiness-008-readiness-008__degraded));
4. `/varz` of every server -> `status.version` ([LIFECYCLE-005](specs/lifecycle/spec.md#requirement-lifecycle-005-lifecycle-005__version-verification)).

How the servers are read is defined by [READINESS-013](specs/readiness/spec.md#requirement-readiness-013-readiness-013__health-reads); the state the operator keeps between reconciles by [RECONCILIATION-011](specs/reconciliation/spec.md#requirement-reconciliation-011-reconciliation-011__state-in-annotations).

## ARCHITECTURE-005__EXTERNAL-NATS-PATH

An application that uses an existing NATS receives a URL and a reference to an existing credentials Secret through its own chart values. No CR is created and the operator is not involved. [API-010](specs/api/spec.md#requirement-api-010-api-010__external-nats-connection)

## ARCHITECTURE-006__RESPONSIBILITY-FOR-CHANGES-AND-DATA

- The application owner changes the CR and the referenced Secrets. The operator changes only managed objects and the CR status.
- Data lives in PVCs that the StatefulSet controller creates. The operator never deletes a PVC itself. Deletion happens only through the StatefulSet retention policy that the CR selects, or through an administrator.
- Stream replicas, stream storage type and stream contents are chosen by NATS clients, not by the CR. [STORAGE-002](specs/storage/spec.md#requirement-storage-002-storage-002__server-stream-storage-distinction)
- A retained PVC from an earlier CR of the same name is not reused silently. [STORAGE-007](specs/storage/spec.md#requirement-storage-007-storage-007__stale-storage-guard)

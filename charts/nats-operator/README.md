# nats-operator chart

Installs the operator that manages NATS server clusters described by `NatsServerCluster` resources: the CRD,
the operator Deployment, its ServiceAccount, its RBAC and the leader-election Role. Application charts create
only `NatsServerCluster` resources and the Secrets they reference; they never contain the CRD (API-003).

```bash
helm install nats-operator charts/nats-operator -n nats-operator-system --create-namespace
```

## Values

| Value | Default | Meaning |
|---|---|---|
| `watchNamespaces` | `["*"]` | Namespaces whose resources the operator reconciles. `["*"]`: every namespace, rights through one ClusterRole. A list of names: only those namespaces, rights through a Role in each. A list that mixes `*` with names, or an empty list, fails the installation before any object is created (SECURITY-011). |
| `image.repository`, `image.tag`, `image.digest` | `ghcr.io/askripe/nats-operator`, the chart `appVersion`, empty | The operator image. When `digest` is set, the image is pulled by digest and `tag` is ignored. |
| `replicaCount` | `1` | Operator replicas. Only the holder of the leader-election Lease writes (RECONCILIATION-010). |
| `maxConcurrentReconciles` | `4` | How many clusters are reconciled at the same time. A cluster whose servers do not answer can take about 15 seconds; with fewer of them than this value the others are not delayed (READINESS-013). |
| `natsDefaults.probes` | see below | Probes of the NATS container in every managed cluster (READINESS-010). |
| `natsDefaults.imageRepository` | `nats` | Repository of the NATS server image. The tag is `<spec.version>-alpine`, for example `nats:2.15.3-alpine`: a mirror needs the images with this tag. |
| `natsDefaults.reloaderImage` | `natsio/nats-server-config-reloader:0.25.0` | Config reloader sidecar. |
| `natsDefaults.resources` | `{}` | Resources of the NATS container, overridden value by value by `spec.resources` of a `NatsServerCluster` (LIFECYCLE-019). |
| `natsDefaults.reloaderResources` | request and limit of `50m` CPU and `32Mi` memory | Resources of the reloader container of every server pod. |
| `metrics.enabled`, `metrics.port`, `metrics.service.enabled` | `true`, `8080`, `true` | Operator metrics (`nats_operator_reconcile_errors_total` and `nats_operator_reconcile_duration_seconds` with the labels `namespace` and `name` of the `NatsServerCluster`, LIFECYCLE-017) over plain HTTP, and a Service for them. |
| `resources` | request of `10m` CPU and `64Mi` memory, limits of `500m` and `128Mi` | The operator pod itself, see below. |

## Values that restart every NATS server

**Changing any value under `natsDefaults` restarts every NATS pod of every managed cluster.** All of them are
part of the pod template of each StatefulSet, so a new value changes every template on the next upgrade of the
operator release. Each cluster restarts one server at a time under the operator's rollout gate, and not at all
while it is not healthy; the clusters are not ordered among themselves. A new operator version that builds the pod
template differently has the same effect: its release notes say so.

An upgrade with the same `natsDefaults` to a version with the same pod template restarts no NATS pod, and neither
does uninstalling and installing the same version again with the same values (LIFECYCLE-015).

## Memory of the operator

The operator keeps a copy of every Secret, Pod, ConfigMap, Service and PVC of the watched namespaces in memory, so
its memory grows with these namespaces and not with the number of NATS clusters. Before a scale-down it also reads
the list of all streams, at most 32 MiB per answer. For comparison: on a cluster with 249 Secrets, watching every
namespace, it used 69 MiB. When the operator pod is `OOMKilled`, raise `resources.limits.memory` or restrict
`watchNamespaces` (SECURITY-008).

## Probes of the NATS container

| Probe | Path | `periodSeconds` | `failureThreshold` |
|---|---|---|---|
| startup | `/healthz` | 10 | 90 |
| readiness | `/healthz?js-server-only=true` | 10 | 3 |
| liveness | `/healthz?js-server-only=true` | 30 | 3 |

**Changing any of these values restarts every NATS pod of every managed cluster**, as described above. Change them
only in a window when every managed cluster may roll.

The defaults are those of the official NATS Helm chart, except the path of the liveness probe.

Why the liveness probe is `js-server-only` and not the full `/healthz` or `js-enabled-only`:

- The full `/healthz` also fails while JetStream catches up or has lost the meta leader. A liveness probe on it
  would restart servers exactly when the cluster is recovering, and a restart makes the recovery longer.
- `js-enabled-only` fails when JetStream itself stops, for example on a full volume. A restart does not free the
  volume: in our checks every server was restarted, each start then failed with `no space left on device`, and the
  whole cluster stayed in `CrashLoopBackOff`. A server that keeps running without JetStream still serves core
  NATS clients, and its readiness and the CR status show the problem.
- `js-server-only` restarts the server only when the server process itself does not answer.

The operator accepts any path, including `js-enabled-only`; the choice is yours, the consequences above are not.

Why the values are here and not in the `NatsServerCluster`: a field in the resource would let each cluster drift from
the tested defaults, and values fixed in the operator could not be adjusted without a new build. The price is that
one change reaches every managed cluster.

## Resources, scheduling and security of the servers

These fields of a `NatsServerCluster` go into the pods of that cluster only (LIFECYCLE-019). A change restarts its
servers one at a time.

| Field | Meaning |
|---|---|
| `spec.resources` | Resources of the NATS container. Each request and limit overrides the same value of `natsDefaults.resources`; the others come from there |
| `spec.nodeSelector`, `spec.tolerations`, `spec.affinity` | Placement. In addition the operator asks the scheduler to put the servers on different nodes when it can |
| `spec.imagePullSecrets` | Secrets of the namespace for a private registry |
| `spec.podSecurityContext`, `spec.securityContext` | Security settings of the pod and of both containers |

With a memory limit the operator sets `GOMEMLIMIT` of the server to 80 % of it. With `spec.jetstream.storage: memory`
the memory limit must be larger than `spec.jetstream.memoryStore.size`: the operator does not check this, and a
server that fills its streams is killed otherwise.

A namespace that enforces the Pod Security level `restricted` admits the server pods with these values:

```yaml
spec:
  podSecurityContext:
    runAsNonRoot: true
    runAsUser: 1000
    runAsGroup: 1000
    fsGroup: 1000
    seccompProfile:
      type: RuntimeDefault
  securityContext:
    allowPrivilegeEscalation: false
    capabilities:
      drop: ["ALL"]
```

## Two limits of the server configuration

- With `spec.jetstream.storage: file` a client cannot create a stream with memory storage: the servers reserve no
  memory for streams, and NATS answers `insufficient memory resources available`.
- `spec.tls.ca` does not make the servers ask clients for a certificate. Clients are identified by `auth.conf`.
  Between the servers the certificates of both sides of a route are always checked (NETWORKING-010).

## A rollout that is stuck

When a server does not become ready with a new version or image, the operator replaces no further server:
`RolloutComplete` is `False` with reason `RolloutBlocked` and names it. Correcting the spec alone is not enough,
because Kubernetes does not replace a pod that never became ready. To return to the previous version (LIFECYCLE-006):

1. Set `spec.version` or `spec.image` back to the previous value and, in the same change, `spec.rollout.force: true`.
   Without it the operator holds the change, because the cluster is not healthy.
2. Delete the pod of the stuck server, here `X-2` of the cluster `X`. It starts again with the previous version:

```bash
kubectl -n <namespace> delete pod X-2
```

3. When the cluster is `Ready`, remove `spec.rollout.force`.

## Adding or removing TLS and credentials

A new certificate or `auth.conf` in the same Secret reaches the servers without a restart. Adding, removing or
renaming a Secret reference in the `NatsServerCluster` changes the volumes of the pods and restarts the servers one at
a time; when `websocket` or `leafnodes` is enabled, adding or removing the client certificate restarts them twice
(LIFECYCLE-016). Clients need the CA before client TLS is switched on.

Switching route TLS on or off on a running cluster interrupts a part of the clients: servers with and without it do not
connect to each other, and they load the change at different moments, up to about a minute apart. Until the last one has
loaded it, clients of the separated server cannot use JetStream, and streams may change their leader. Acknowledged
messages are kept. Do it in a maintenance window, or create the cluster with route TLS from the start.

To replace a CA without an outage, add the new CA to `ca.crt` next to the old one, wait until `status.secrets` shows
the same `observedResourceVersion` and `appliedResourceVersion` for that Secret, and only then replace the
certificates (SECURITY-007).

## Do not edit the annotations of managed objects

The operator keeps the progress of a rollout, of a configuration change and of a scale-down in annotations with the
prefix `nats.askripe.github.io/` on the StatefulSet and the ConfigMap. Do not edit or delete them: without them a
change can restart servers without the health checks between the steps (RECONCILIATION-011).

## Do not edit the ports of a managed Service

The operator owns the whole port list of the client and headless Services it creates. A port added or changed by
anyone else is removed on the next reconcile, which breaks every client that uses it (RECONCILIATION-004). To
expose NATS another way, create a separate Service of your own. The same holds for annotations a load balancer needs:
the `NatsServerCluster` has no field for them. Such a Service selects the servers of the cluster `X` with the labels
`app.kubernetes.io/name: nats`, `app.kubernetes.io/instance: X` and `app.kubernetes.io/managed-by: nats-operator`.

## Names in TLS certificates

With `spec.tls.certManager` the operator requests a certificate with every name below. A certificate you create
yourself for the resource `X` in the namespace `N` needs the names its clients use:

| Secret | Names |
|---|---|
| `spec.tls.client.secretRef` | the host clients connect to: `X.N.svc` for the client Service, `*.X-headless.N.svc` for a single server, and every external name |
| `spec.tls.routes.secretRef` | `*.X-headless`, the host names of the routes between the servers. Without it the servers refuse each other's certificate and the cluster does not form |

The certificate of the routes is used for both sides of a connection: when it has an extended key usage, it must
allow server and client authentication.

## Namespaces with a default-deny NetworkPolicy

The operator creates no NetworkPolicies. It connects from its own namespace straight to every NATS pod: to port
`8222` for health, to `4222` for the server removal after a scale-down and for the client certificate check, and to
`6222` for the route certificate check. In a namespace that denies ingress by default these connections need a rule,
otherwise the resource reports `JetStreamAvailable` `False` with reason `HealthUnreachable` (NETWORKING-009):

```yaml
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: allow-nats-operator
spec:
  podSelector:
    matchLabels:
      app.kubernetes.io/name: nats
      app.kubernetes.io/managed-by: nats-operator
  policyTypes: ["Ingress"]
  ingress:
    - from:
        - namespaceSelector:
            matchLabels:
              kubernetes.io/metadata.name: nats-operator-system
      ports:
        - port: 8222
        - port: 4222
        - port: 6222
```

Replace `nats-operator-system` with the namespace of the operator release. The rule covers only the operator. The
NATS servers also need ingress from each other on port `6222`, and the applications need ingress on port `4222`.

## Upgrade and uninstall

Read the release notes first: they say whether the version restarts every NATS server and whether its CRD changed.
After an upgrade of Kubernetes itself, restart the operator: it reads the version of the API server only at its
start (API-014).

Helm installs the CRD from `crds/` but never upgrades or deletes it. When the release notes of a new operator
version say its CRD changed, upgrade in two steps:

```bash
kubectl apply --server-side -f charts/nats-operator/crds/
```

```bash
helm upgrade nats-operator charts/nats-operator -n nats-operator-system
```

Add `--reset-then-reuse-values` when you change a value with `--set` and want to keep the others. Do not use
`--reuse-values` for a new operator version: Helm then ignores the defaults of the new chart, and the reloader
containers, for example, get no resources.

Uninstalling the release leaves the CRD, every `NatsServerCluster` and every NATS StatefulSet, pod, Service and
PVC in place; the clusters keep running without management. Deleting the CRD deletes every `NatsServerCluster`
and, through garbage collection, every NATS object of every cluster: it is a separate, destructive action.

## Rights

The operator never writes Secrets, pods, PVCs or PersistentVolumes. It reads Secrets, pods, PVCs and
EndpointSlices, writes StatefulSets, Services, ConfigMaps, PodDisruptionBudgets and cert-manager `Certificate`
resources, writes Events and the status of its resources, and holds a Lease in its own namespace (SECURITY-010).

# nats-operator

A Kubernetes operator that creates and maintains [NATS](https://nats.io) server clusters. One `NatsServerCluster`
resource describes one cluster of one, three or five servers in its namespace, with or without JetStream. The API
version is `v1alpha1`: it can still change.

It is a new project. It is not compatible with the API of the archived `nats-io/nats-operator`.

## What it does

- Creates the StatefulSet, the client and headless Services, the ConfigMap and the PodDisruptionBudget, and corrects
  them when somebody changes or deletes them.
- Replaces servers one at a time, and goes on only when every server is healthy again.
- Applies a new password or certificate to the running servers without a restart, and reports when every server uses it.
- Before it removes servers, checks that every stream keeps an up-to-date replica on the others, and then takes the
  removed ones out of the JetStream meta group.
- Takes TLS certificates and credentials from Secrets you create, or requests a certificate from
  [cert-manager](https://cert-manager.io).
- Keeps the volumes when a cluster is deleted, unless the resource says otherwise.
- Reports the state in conditions: `Ready`, `Reconciled`, `PodsReady`, `ClientServiceAvailable`, `RolloutComplete`,
  `JetStreamAvailable` and `Degraded`.

It does not manage streams, consumers, accounts or users, does not back up JetStream data, and does not configure
gateways or superclusters.

## Requirements

- Kubernetes; tested on 1.26 and 1.35. Deleting the volumes together with a cluster needs 1.27 or newer.
- Helm 3.
- A StorageClass for JetStream with file storage.
- cert-manager only for `spec.tls.certManager`.

Every release supports two minor versions of NATS, now 2.14 and 2.15.

## Install the operator

There is no public image yet. Build one and push it to your registry:

```bash
docker build --platform linux/amd64 -t <registry>/nats-operator:dev .
```

```bash
docker push <registry>/nats-operator:dev
```

Install the chart. It contains the CRD:

```bash
helm install nats-operator charts/nats-operator -n nats-operator-system --create-namespace --set image.repository=<registry>/nats-operator --set image.tag=dev
```

The [README of the chart](charts/nats-operator/README.md) describes the values, the upgrade, TLS, network policies and
what to do when a rollout is stuck.

## Create a cluster

Three servers with JetStream on volumes of 10Gi:

```yaml
apiVersion: v1
kind: Secret
metadata:
  name: events-auth
stringData:
  auth.conf: |
    accounts {
      APP {
        jetstream: enabled
        users: [ { user: app, password: "change-me" } ]
      }
    }
---
apiVersion: nats.askripe.github.io/v1alpha1
kind: NatsServerCluster
metadata:
  name: events
spec:
  replicas: 3
  jetstream:
    enabled: true
    fileStore:
      size: 10Gi
  auth:
    secretRef:
      name: events-auth
```

Without `spec.auth` every pod that reaches the Service can connect. Wait until the cluster is ready:

```bash
kubectl -n <namespace> wait nsc/events --for=condition=Ready --timeout=5m
```

Applications in the cluster connect to `nats://events.<namespace>.svc:4222`. The same address is in
`status.endpoints.client`. When something is wrong, the conditions name the cause:

```bash
kubectl -n <namespace> describe nsc events
```

`replicas` can change between 3 and 5. With JetStream, going back to 3 also needs `spec.scaleDown.acknowledge: 3` and
`spec.systemAccount.secretRef`, and a single server cannot become a cluster: it would lose its streams. Whether
JetStream is enabled, the kind of storage, the StorageClass and the size of the volumes are fixed at creation.

## Documentation

- [Operator chart](charts/nats-operator/README.md): values, operation and limits.
- [Contract](openspec/project.md): what the operator guarantees, requirement by requirement.
- [Architecture](openspec/architecture.md): the components and who owns which object.
- [Traceability](openspec/traceability.md): the evidence and the test behind every requirement.

## Development

Built with [Kubebuilder](https://book.kubebuilder.io). It needs Go 1.26, Docker and, for the chart tests, Helm.

| Command | What it does |
|---|---|
| `make test` | Regenerates the CRD and the code, runs the unit tests and the tests against a local API server |
| `make manifests generate` | Regenerates the CRD, also the copy in the chart, after a change in `api/` |
| `make help` | Lists every target |

A change of behaviour changes the [contract](openspec/AGENTS.md) first.

## License

[Apache License 2.0](LICENSE)

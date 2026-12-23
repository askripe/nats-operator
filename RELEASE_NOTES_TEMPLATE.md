# nats-operator <version>

Fill in the table. Keep a section below only when it applies to this version. Delete this line.

| Question | Answer |
|---|---|
| Does the upgrade restart every NATS server of every managed cluster? | yes / no |
| The pod template of the servers changed | yes / no |
| A default of `natsDefaults` changed | yes / no |
| The CRD changed | yes / no |

## Dangerous change: every NATS server restarts

This version changes the pod template of the servers: <what changed>.

This version changes a default of `natsDefaults` (`natsDefaults.probes`, `natsDefaults.imageRepository`,
`natsDefaults.reloaderImage`, `natsDefaults.resources`, `natsDefaults.reloaderResources`):

| Value | Before | Now |
|---|---|---|
| | | |

The upgrade changes the pod template of every managed cluster, so it restarts every NATS server pod of every
managed cluster: one server at a time within each cluster, and not at all while the cluster is `Degraded`. The
clusters are not ordered among themselves. Upgrade in a window when every managed cluster may roll. A changed default
can be avoided by setting the previous value explicitly; a changed pod template cannot. The reasons are in the
[chart README](charts/nats-operator/README.md#values-that-restart-every-nats-server).

## The CRD changed

Helm does not upgrade a CRD. Apply the new one before `helm upgrade`:

```bash
kubectl apply --server-side -f charts/nats-operator/crds/
```

## Changes

-

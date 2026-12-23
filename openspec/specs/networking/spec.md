# Networking Specification

## NETWORKING-001__PURPOSE

Define the client Service, the headless Service and the routes between servers, the endpoints servers advertise, the behaviour when an optional listener is disabled, and the client URL the operator publishes.

## Requirements

### Requirement NETWORKING-002 NETWORKING-002__CLIENT-SERVICE

The operator SHALL create one client Service of type `spec.service.type` (`ClusterIP`, the default, `NodePort` or `LoadBalancer`; any other value is rejected at admission) that selects all server pods of the CR and exposes port `4222` named `nats`, plus a port for every enabled optional client listener (`websocket` `8080`, `leafnodes` `7422`). The client Service SHALL NOT expose the cluster route port `6222` or the monitor port `8222`. `appProtocol` SHALL be `tls` for a TLS-enabled TCP listener and `tcp` otherwise, `https` or `http` for websocket. The CR SHALL have no field for annotations of the Service; an owner who needs them creates a separate Service, as the README of the operator chart describes.

Basis: Upstream (chart) — port numbers, names and `appProtocol` rules ([EV-CHART-04](../../traceability.md#traceability-002__pinned-evidence)); Proposed — no route or monitor port on the client Service (the chart decides per port through `service.ports`).
Verification: test T-NETWORKING-002 (unit test: rendered Service ports for the default CR and for websocket enabled; envtest: the three types are accepted and `ExternalName` is rejected).

#### Scenario: Default client Service

- **WHEN** a minimal CR is reconciled
- **THEN** the client Service SHALL have exactly one port, `nats`, `4222`, `appProtocol: tcp`, and a selector that matches the CR's server pods only

### Requirement NETWORKING-003 NETWORKING-003__HEADLESS-SERVICE

The operator SHALL create a headless Service (`clusterIP: None`) with `publishNotReadyAddresses: true` that is the StatefulSet's `serviceName` and exposes the ports `nats` (`4222`), `cluster` (`6222`, only with more than one server) and `monitor` (`8222`). It SHALL NOT list the ports of the optional listeners. `appProtocol` SHALL be `tls` for `nats` and `cluster` when the listener uses TLS and `tcp` otherwise, and `http` for `monitor`. Each server pod SHALL be resolvable as `<pod>.<headless service>.<namespace>.svc` before it is ready.

Basis: Kubernetes — a StatefulSet requires a headless Service for stable network identity ([EV-K8S-05](../../traceability.md#traceability-002__pinned-evidence)); Upstream (chart) — `publishNotReadyAddresses: true` on the headless Service ([EV-CHART-04](../../traceability.md#traceability-002__pinned-evidence)).
Verification: test T-NETWORKING-003 (e2e: with readiness forced to fail, `X-1.<headless>` resolves from `X-0`).

#### Scenario: Not-ready pod is resolvable

- **GIVEN** a three-server CR whose pod `X-2` is not ready
- **WHEN** server `X-0` resolves `X-2.<headless service>.<namespace>.svc`
- **THEN** the name SHALL resolve to the pod IP of `X-2`

### Requirement NETWORKING-004 NETWORKING-004__ROUTES-AND-SERVER-IDENTITY

With `spec.replicas` greater than `1`, the rendered configuration SHALL set `server_name` to the pod name, `cluster.name` to the CR name, `cluster.port` to `6222`, and `cluster.routes` to one URL per ordinal `0` to `replicas-1` of the form `nats://<pod>.<headless service>:6222` (`tls://` when route TLS is enabled). The server name SHALL stay stable across pod restarts.

Basis: Upstream (NATS) — JetStream in clustered mode refuses to start without `server_name` and `cluster.name` ([EV-NATS-02](../../traceability.md#traceability-002__pinned-evidence)), and a server's Raft peer ID is derived from its server name ([EV-NATS-04](../../traceability.md#traceability-002__pinned-evidence)); Upstream (chart) — routes per ordinal, cluster name from the StatefulSet name, `server_name` from the pod name ([EV-CHART-05](../../traceability.md#traceability-002__pinned-evidence), [EV-CHART-12](../../traceability.md#traceability-002__pinned-evidence)); Kubernetes — stable pod names ([EV-K8S-05](../../traceability.md#traceability-002__pinned-evidence)).
Verification: test T-NETWORKING-004 (unit test of the rendered `nats.conf` for 3 and 5 servers; e2e: `/routez` on each server lists the other servers after start).

#### Scenario: Three servers form a full mesh

- **GIVEN** a CR with `spec.replicas: 3`
- **WHEN** all pods are running
- **THEN** `/routez` on each server SHALL report routes to the two other server names
- **AND** `/varz` on pod `X-1` SHALL report `server_name` `X-1` and cluster name `X`

#### Scenario: Restarted pod keeps its identity

- **GIVEN** a running three-server cluster
- **WHEN** pod `X-1` is deleted and recreated
- **THEN** the recreated server SHALL report `server_name` `X-1`

### Requirement NETWORKING-005 NETWORKING-005__SINGLE-SERVER-WITHOUT-CLUSTER

With `spec.replicas: 1` the rendered configuration SHALL contain no `cluster` block, and neither Service SHALL expose port `6222`.

Basis: Upstream (chart) — the cluster block is rendered only when clustering is enabled ([EV-CHART-03](../../traceability.md#traceability-002__pinned-evidence)); Proposed.
Verification: test T-NETWORKING-005 (unit test of the rendered configuration and Services).

#### Scenario: One server

- **WHEN** a CR with `spec.replicas: 1` is reconciled
- **THEN** the rendered `nats.conf` SHALL not contain `cluster` and `/routez` SHALL report zero routes

### Requirement NETWORKING-006 NETWORKING-006__ADVERTISED-ENDPOINTS

By default the rendered configuration SHALL set `cluster.no_advertise: true`, so servers do not send pod addresses to clients as reconnect URLs. When `spec.advertise.clientURLs` is `true`, the configuration SHALL set `no_advertise: false`; a change of this field restarts the servers one at a time ([LIFECYCLE-016](../lifecycle/spec.md#requirement-lifecycle-016-lifecycle-016__configuration-change-application)). When `spec.advertise.clientAdvertise` is set, the configuration SHALL set `client_advertise` to that value on every server.

Basis: Upstream (NATS) — options `no_advertise` and `client_advertise` ([EV-NATS-09](../../traceability.md#traceability-002__pinned-evidence)); Upstream (chart) — default `noAdvertise: true` with the reason that clients behind a load balancer should not get pod addresses ([EV-CHART-02](../../traceability.md#traceability-002__pinned-evidence)); Proposed — field names.
Verification: test T-NETWORKING-006 (e2e: client INFO `connect_urls` is empty by default and lists the advertised addresses when enabled).

#### Scenario: Default advertisement

- **GIVEN** a three-server CR with defaults
- **WHEN** a client connects through the client Service
- **THEN** the server INFO SHALL contain no `connect_urls` with pod IP addresses

### Requirement NETWORKING-007 NETWORKING-007__OPTIONAL-LISTENER-DISABLE

When an optional listener (`websocket`, `leafnodes`) is disabled, the operator SHALL, in the same reconcile, remove its block from the rendered configuration, its container port and its port on the client Service. The block is part of the configuration that needs a restart, so the ConfigMap follows the order of [LIFECYCLE-016](../lifecycle/spec.md#requirement-lifecycle-016-lifecycle-016__configuration-change-application). The servers SHALL stop accepting connections on that port after the change is applied, and clients on the `nats` port SHALL stay connected or reconnect.

Basis: Upstream (chart) — listener port, config block and Service port are rendered from the same `enabled` flag ([EV-CHART-04](../../traceability.md#traceability-002__pinned-evidence)); Proposed — same-reconcile removal and the client expectation.
Verification: test T-NETWORKING-007 (e2e: enable websocket, connect a websocket client, disable it; the port is gone from the client Service and the container, a websocket connect fails, a `nats` client keeps publishing).

#### Scenario: Websocket disabled

- **GIVEN** a CR with `spec.listeners.websocket.enabled: true` and a connected websocket client
- **WHEN** the field is set to `false`
- **THEN** after the change is applied the client Service SHALL NOT list port `8080`
- **AND** a new websocket connection to any server SHALL be refused
- **AND** a client connected on port `4222` SHALL publish successfully within its reconnect window

### Requirement NETWORKING-008 NETWORKING-008__STATUS-CLIENT-URL

The client Service has the name of the CR ([API-013](../api/spec.md#requirement-api-013-api-013__kind-group-and-object-names)), so that an application chart can compute `nats://<CR name>.<namespace>.svc:4222`, or `tls://` when client TLS is enabled, from the CR name alone. The operator SHALL also publish that URL as `status.endpoints.client`. The scheme follows the spec, not the servers: when client TLS is switched on or off, the URL changes at the next reconcile, while the servers change over later and one after another ([LIFECYCLE-016](../lifecycle/spec.md#requirement-lifecycle-016-lifecycle-016__configuration-change-application)); it is right for every server when `Ready` is `True` for the current generation. The operator SHALL NOT write a Secret with the URL or with client credentials; client credentials stay in a Secret the application owner keeps next to `auth.conf` ([SECURITY-003](../security/spec.md#requirement-security-003-security-003__credentials-secret-reference)), and the operator does not read them.

Basis: Proposed; no Secret write access is needed ([SECURITY-010](../security/spec.md#requirement-security-010-security-010__minimal-rbac)).
Verification: test T-NETWORKING-008 (e2e: a test pod connects with the URL read from status; an application chart installed in the same release as the CR connects with the URL computed from the CR name; the namespace has no Secret created by the operator).

#### Scenario: Client uses the published URL

- **GIVEN** a reconciled CR in namespace `app-a`
- **WHEN** a pod reads `status.endpoints.client` and connects
- **THEN** the connection SHALL succeed and the URL SHALL be `nats://<CR name>.app-a.svc:4222`

#### Scenario: Application chart computes the URL

- **GIVEN** an application chart that creates CR `events` in `app-a` and an application Deployment in the same release
- **WHEN** the chart sets the application's NATS URL from the CR name by the naming rule and the client credentials from the owner's Secret
- **THEN** the application SHALL connect once the CR is `Ready`, without reading the CR status
- **AND** no Secret in `app-a` SHALL carry an owner reference to the CR

### Requirement NETWORKING-009 NETWORKING-009__MONITOR-ENDPOINT

The monitor listener on port `8222` SHALL always be enabled, because probes and operator health evaluation use it. It SHALL be reachable through the headless Service and SHALL serve plain HTTP; the CR SHALL have no field for monitor TLS. The operator SHALL reach every server pod directly on port `8222` (`/healthz`, `/varz`, `/jsz`), on port `4222` (the `$SYS` connection of [LIFECYCLE-010](../lifecycle/spec.md#requirement-lifecycle-010-lifecycle-010__scale-down-guard) and the TLS handshake of [SECURITY-007](../security/spec.md#requirement-security-007-security-007__rotation-applied-signal)) and on port `6222` (the route TLS handshake of SECURITY-007). The operator SHALL NOT create NetworkPolicies. The operator release documentation SHALL give the ingress rule that a namespace with a default-deny policy needs: allow traffic from the operator namespace to ports `8222`, `4222` and `6222` of the NATS pods. When a server is unreachable, the operator SHALL set `JetStreamAvailable` to `False` with reason `HealthUnreachable` ([READINESS-007](../readiness/spec.md#requirement-readiness-007-readiness-007__jetstream-available)) with the pod and port in the message.

Basis: Upstream (chart) — probes are only rendered when the monitor listener is enabled ([EV-CHART-06](../../traceability.md#traceability-002__pinned-evidence)); Upstream (NATS) — the monitoring handlers have no authentication, and HTTPS monitoring reuses the server TLS configuration without client certificates ([EV-NATS-15](../../traceability.md#traceability-002__pinned-evidence)); Proposed — plain HTTP, the port list and no NetworkPolicy, because a policy that selects the NATS pods isolates them for every source it does not list.
Verification: test T-NETWORKING-009 (envtest: the schema has no field to disable monitoring or enable monitor TLS; e2e: the operator reads `/healthz` of each pod; with a default-deny policy the condition names the pod and port, and with the documented rule it becomes `True`).

#### Scenario: Operator reads health

- **GIVEN** a reconciled three-server CR
- **WHEN** the operator evaluates health
- **THEN** it SHALL obtain a `/healthz` response from each of `X-0`, `X-1` and `X-2` on port `8222`

#### Scenario: Default-deny policy without the documented rule

- **GIVEN** a three-server CR with JetStream in a namespace whose NetworkPolicy denies all ingress except from the application
- **WHEN** the operator evaluates health
- **THEN** `JetStreamAvailable` SHALL be `False` with reason `HealthUnreachable` and a message naming `X-0:8222`, `X-1:8222` and `X-2:8222`
- **AND** the namespace SHALL contain no NetworkPolicy created by the operator

### Requirement NETWORKING-010 NETWORKING-010__RENDERED-CONFIGURATION

The key `nats.conf` of ConfigMap `X-config` SHALL contain exactly these options:

| Option | Value | Present |
|---|---|---|
| `server_name`, `pid_file` | the pod name, `/var/run/nats/nats.pid` | always |
| `port`, `http_port` | `4222`, `8222` | always |
| `lame_duck_grace_period`, `lame_duck_duration` | `spec.lameDuck` | always |
| `jetstream` | with `file` storage `store_dir: /data`, `max_file_store` equal to `fileStore.size` and `max_memory_store: 0`; with `memory` storage `max_file_store: 0` and `max_memory_store` equal to `memoryStore.size` | with JetStream |
| `cluster` | `name`, `port`, `no_advertise`, `routes` ([NETWORKING-004](#requirement-networking-004-networking-004__routes-and-server-identity), [NETWORKING-006](#requirement-networking-006-networking-006__advertised-endpoints)) and the route TLS block | with more than one server |
| `client_advertise` | `spec.advertise.clientAdvertise` | when set |
| `tls` | the client TLS block | with client TLS |
| `websocket` | `port: 8080` and the client TLS block, or `no_tls: true` without client TLS | when enabled |
| `leafnodes` | `port: 7422`, `no_advertise: true` and the client TLS block with client TLS | when enabled |
| `include` | `auth.conf` of the mounted Secret | with `spec.auth` |

The files SHALL be mounted at these paths: `nats.conf` in `/etc/nats-config`, the client certificate in `/etc/nats-certs/nats`, the route certificate in `/etc/nats-certs/cluster`, the CA in `/etc/nats-ca-cert`, `auth.conf` in `/etc/nats-auth`, the JetStream volume at `/data`. A TLS block SHALL name `cert_file` and `key_file`, and `ca_file` when a CA is referenced.

Two consequences SHALL be stated in the README of the operator chart:

- with `file` storage the servers reserve no memory for streams, so a client cannot create a stream with memory storage;
- a CA does not make the servers ask clients for a certificate: the blocks of the client, websocket and leafnodes listeners contain no `verify`. Between servers NATS always checks the certificate of both sides of a route.

Which options reach running servers by a reload and which need a restart is defined by [LIFECYCLE-016](../lifecycle/spec.md#requirement-lifecycle-016-lifecycle-016__configuration-change-application).

Basis: Upstream (chart) — option names, file store and memory store values, TLS keys ([EV-CHART-04](../../traceability.md#traceability-002__pinned-evidence), [EV-CHART-10](../../traceability.md#traceability-002__pinned-evidence), [EV-CHART-13](../../traceability.md#traceability-002__pinned-evidence)); Proposed — the set of options, the paths and `max_memory_store: 0` with file storage.
Verification: test T-NETWORKING-010 (unit test: the options, TLS blocks and limits of the rendered text for every combination of the fields, and the mount paths; Docker: the configuration check of the pinned `nats-server` accepts every combination, and a stream with memory storage is refused; chart test: the README names both consequences).

#### Scenario: Three servers with JetStream and client TLS

- **GIVEN** a three-server CR `events` with JetStream file storage of `10Gi`, client TLS and the websocket listener
- **WHEN** the operator renders the ConfigMap
- **THEN** `nats.conf` SHALL contain `max_file_store: 10737418240`, `max_memory_store: 0`, three routes and a `websocket` block with the client certificate
- **AND** it SHALL contain no `verify` and no `leafnodes` block

#### Scenario: Memory stream on file storage

- **GIVEN** a `Ready` CR with JetStream file storage
- **WHEN** a client creates a stream with memory storage
- **THEN** NATS SHALL refuse it with an error about insufficient memory resources

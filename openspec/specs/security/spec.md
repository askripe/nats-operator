# Security Specification

## SECURITY-001__PURPOSE

Define how TLS material and credentials are referenced, which component reads them, how a change is detected and confirmed as applied, how missing or deleted Secrets are handled, namespace isolation, and the minimal RBAC of the operator in each installation scope.

## Requirements

### Requirement SECURITY-002 SECURITY-002__TLS-SECRET-REFERENCE

TLS for the client listener and for routes SHALL be enabled by `spec.tls.client.secretRef` and `spec.tls.routes.secretRef`, each naming a Secret in the CR namespace with keys `tls.crt` and `tls.key`, and optionally `spec.tls.ca.secretRef` with key `ca.crt`. The Secrets SHALL be mounted into the server pods, and the configuration SHALL point `cert_file`, `key_file` and `ca_file` at the mounted files. The operator SHALL NOT generate certificates.

Basis: Upstream (chart) — TLS from an existing Secret with keys `tls.crt`, `tls.key` and a CA bundle key `ca.crt` ([EV-CHART-13](../../traceability.md#traceability-002__pinned-evidence)); Proposed — field names and no generation.
Verification: test T-SECURITY-002 (unit test of rendered volumes and configuration; e2e: a client with the CA connects over `tls://`; a plain client is refused).

#### Scenario: Client TLS enabled

- **GIVEN** Secret `events-tls` with `tls.crt`, `tls.key` and `ca.crt`, and a CR referencing it for client TLS
- **WHEN** the cluster is `Ready`
- **THEN** a client that trusts `ca.crt` SHALL connect to `status.endpoints.client`, which starts with `tls://`
- **AND** a client without TLS SHALL be refused

### Requirement SECURITY-003 SECURITY-003__CREDENTIALS-SECRET-REFERENCE

Client authentication SHALL be configured by `spec.auth.secretRef`, a Secret in the CR namespace whose key `auth.conf` holds a NATS configuration fragment, included by the rendered configuration. The fragment MAY contain `authorization`, `accounts` and `system_account` blocks with users, passwords, tokens and nkeys; the JWT resolver is not supported. The operator SHALL check only that the Secret and the key exist, SHALL NOT parse or validate the fragment, SHALL NOT generate or rotate credentials and SHALL NOT copy their content into any other object. An invalid fragment is detected by NATS: on a reload the server keeps its previous configuration and the operator reports `ConfigurationPending` ([LIFECYCLE-016](../lifecycle/spec.md#requirement-lifecycle-016-lifecycle-016__configuration-change-application)); on a restart the server does not start and the rollout halts ([LIFECYCLE-004](../lifecycle/spec.md#requirement-lifecycle-004-lifecycle-004__rollout-halt-on-unavailable)). Without `spec.auth` the servers SHALL run without client authentication, and any pod with network access to the client Service can connect.

Basis: Upstream (NATS) — the `authorization`, `users`, `nkeys` and `accounts` options are reloadable and a rejected reload leaves the running configuration in place ([EV-NATS-11](../../traceability.md#traceability-002__pinned-evidence)); Proposed — the single model and the no-parsing rule.
Verification: test T-SECURITY-003 (e2e: a user from the fragment connects; a wrong password is refused; the ConfigMap contains an include path but no credential; an invalid fragment leaves the old users working with `ConfigurationPending`).

#### Scenario: Credentials stay in the Secret

- **GIVEN** a CR referencing Secret `events-auth`
- **WHEN** the operator renders the ConfigMap
- **THEN** the ConfigMap SHALL contain an `include` of the mounted `auth.conf` and no user name or password from the Secret

#### Scenario: Invalid fragment on reload

- **GIVEN** a `Ready` three-server CR whose `events-auth` defines user `app`
- **WHEN** `auth.conf` in `events-auth` is replaced with text that NATS cannot parse
- **THEN** user `app` SHALL still connect to every server
- **AND** `Reconciled` SHALL be `False` with reason `ConfigurationPending` and no pod SHALL restart

### Requirement SECURITY-004 SECURITY-004__MISSING-SECRET

When a referenced Secret that is mounted into the server pods (client TLS, route TLS, CA, `auth.conf`) or one of its keys does not exist, the operator SHALL NOT create or update the StatefulSet with a reference to it, and SHALL NOT write a `nats.conf` that names its files while server pods run without them ([LIFECYCLE-016](../lifecycle/spec.md#requirement-lifecycle-016-lifecycle-016__configuration-change-application)). It SHALL set `Reconciled` to `False` with reason `SecretNotFound` naming the Secret and key, emit a Warning event, and reconcile again when the Secret appears ([RECONCILIATION-009](../reconciliation/spec.md#requirement-reconciliation-009-reconciliation-009__reconcile-triggers)).

This requirement, [SECURITY-005](#requirement-security-005-security-005__secret-deleted-while-running) and [SECURITY-006](#requirement-security-006-security-006__rotation-trigger) do not apply to the Secret of `spec.systemAccount`: the servers run without it, and it is checked before a scale-down ([LIFECYCLE-010](../lifecycle/spec.md#requirement-lifecycle-010-lifecycle-010__scale-down-guard)).

Basis: Proposed.
Verification: test T-SECURITY-004 (envtest: CR referencing a missing Secret; no StatefulSet; condition and event; create the Secret; StatefulSet created within 30 seconds; a missing `spec.systemAccount` Secret leaves `Reconciled` `True`).

#### Scenario: Secret created after the CR

- **GIVEN** a new CR whose `spec.tls.client.secretRef` names `events-tls`, which does not exist
- **WHEN** the operator reconciles
- **THEN** no StatefulSet SHALL exist and `Reconciled` SHALL be `False` with reason `SecretNotFound`
- **WHEN** `events-tls` is created
- **THEN** within 30 seconds the StatefulSet SHALL be created

### Requirement SECURITY-005 SECURITY-005__SECRET-DELETED-WHILE-RUNNING

When a referenced Secret that is mounted into the server pods is deleted while the cluster runs, the operator SHALL NOT change the StatefulSet or restart pods because of the deletion. It SHALL set `Reconciled` to `False` with reason `SecretNotFound`, set `Degraded` to `True` with a message that names the missing Secret, and block any rollout until the Secret exists again: a pending change of the pod template SHALL set `RolloutComplete` to `False` with reason `RolloutBlocked` and a message naming the Secret ([LIFECYCLE-002](../lifecycle/spec.md#requirement-lifecycle-002-lifecycle-002__rollout-precondition)), also with `spec.rollout.force: true`. When the version path of that change is not allowed, its reason comes first ([READINESS-012](../readiness/spec.md#requirement-readiness-012-readiness-012__condition-reasons)). A pod that is recreated while the Secret is missing does not start.

Basis: Kubernetes — no container of a new pod starts until every non-optional Secret it references exists; kubelet retries and records an Event ([EV-K8S-10](../../traceability.md#traceability-002__pinned-evidence)); a running pod keeps the files of a deleted Secret with their last content, stays Ready and only receives `FailedMount` Warning events, while a pod recreated without the Secret stays in `ContainerCreating` until the Secret exists again ([EV-K8S-13](../../traceability.md#traceability-002__pinned-evidence), [EV-ORB-01](../../traceability.md#traceability-002__pinned-evidence)); Proposed — the rest.
Verification: test T-SECURITY-005 (e2e: delete the TLS Secret; no pod restart, StatefulSet `resourceVersion` unchanged, conditions set; version change is blocked; envtest: `RolloutComplete` is `False` with reason `RolloutBlocked` naming the Secret, and with `DowngradeNotAllowed` when the pending change is also a downgrade).

#### Scenario: TLS Secret deleted

- **GIVEN** a `Ready` three-server CR with client TLS from `events-tls`
- **WHEN** `events-tls` is deleted
- **THEN** the StatefulSet `resourceVersion` SHALL be unchanged and no pod SHALL restart
- **AND** `Reconciled` SHALL be `False` with reason `SecretNotFound` and `Degraded` SHALL be `True`
- **WHEN** `spec.version` changes while `events-tls` is missing
- **THEN** `RolloutComplete` SHALL be `False` with reason `RolloutBlocked` and a message naming `events-tls`

### Requirement SECURITY-006 SECURITY-006__ROTATION-TRIGGER

A change of a referenced Secret SHALL start a reconcile ([RECONCILIATION-009](../reconciliation/spec.md#requirement-reconciliation-009-reconciliation-009__reconcile-triggers)). The operator SHALL record, per Secret name, the `resourceVersion` it observed in `status.secrets[].observedResourceVersion`, and then apply the change by the mechanism of [LIFECYCLE-016](../lifecycle/spec.md#requirement-lifecycle-016-lifecycle-016__configuration-change-application).

One Secret MAY be named by several references, for example route TLS and the CA. `status.secrets` SHALL then have one entry for it, and the Secret SHALL hold the keys of all its references.

Basis: Upstream (Kubebuilder) — watching non-owned resources ([EV-KB-06](../../traceability.md#traceability-002__pinned-evidence)); Proposed. Crewlet input: a change of a user-referenced Secret does not start a Crewlet reconcile ([EV-CREWLET-02](../../traceability.md#traceability-002__pinned-evidence)).
Verification: test T-SECURITY-006 (envtest: update `events-tls`; `status.secrets` shows the new `resourceVersion` within 30 seconds; one Secret named by two references gives one entry, for every pair of references).

#### Scenario: Certificate renewed

- **GIVEN** a CR with client TLS from `events-tls` at `resourceVersion` 100
- **WHEN** `events-tls` is updated with a new certificate and gets `resourceVersion` 200
- **THEN** within 30 seconds `status.secrets` SHALL show `observedResourceVersion: "200"` for `events-tls`

#### Scenario: One Secret for routes and CA

- **GIVEN** a CR whose `spec.tls.routes.secretRef` and `spec.tls.ca.secretRef` both name `events-routes`
- **WHEN** the operator reconciles
- **THEN** `status.secrets` SHALL have exactly one entry named `events-routes` and the status SHALL contain every condition

### Requirement SECURITY-007 SECURITY-007__ROTATION-APPLIED-SIGNAL

The operator SHALL set `status.secrets[].appliedResourceVersion` to the observed version only after it verified the effect on every server: for TLS, a TLS handshake with each server's client or route port returns a leaf certificate whose serial number equals the one in the Secret's `tls.crt`; for a CA, every server loaded the `nats.conf` that names `ca.crt`, and loaded its configuration again after `ca.crt` changed; for credentials, every server loaded the content of `auth.conf`, as defined by [LIFECYCLE-016](../lifecycle/spec.md#requirement-lifecycle-016-lifecycle-016__configuration-change-application). A Secret named by several references is applied only when the checks of all of them passed. Until then `Reconciled` SHALL be `False` with reason `SecretRotationPending`, or `ConfigurationPending` while the content of `auth.conf` is not loaded.

The signal for a CA lets an owner replace a CA without an outage: add the new CA to `ca.crt`, wait until it is applied, then replace the certificates.

When `tls.crt` cannot be parsed, the message SHALL say that `tls.crt` of the named Secret cannot be parsed, instead of that the servers are awaited.

Basis: Upstream (NATS) — reload replaces the TLS configuration and certificate of a running server ([EV-NATS-06](../../traceability.md#traceability-002__pinned-evidence)); Proposed — the handshake check and status fields.
Verification: test T-SECURITY-007 (e2e: rotate `events-tls`; the operator's applied version changes only after a handshake with each of three servers presents the new serial; envtest: a changed `ca.crt` is applied only after every server reports a new `config_load_time`, also when it is in the Secret of the certificate; a CA that is added to the CR is not applied before every server loaded the `nats.conf` that names it; an unparsable `tls.crt` is named in the message).

#### Scenario: New certificate served by all servers

- **GIVEN** `status.secrets` shows observed 200 and applied 100 for `events-tls`
- **WHEN** a TLS handshake with each of `X-0`, `X-1` and `X-2` presents the serial number of the certificate at version 200
- **THEN** `appliedResourceVersion` SHALL become `"200"` and `Reconciled` SHALL return to `True`

#### Scenario: CA extended

- **GIVEN** a `Ready` three-server CR with route TLS whose CA Secret `events-ca` is applied
- **WHEN** a second certificate is added to `ca.crt` of `events-ca`
- **THEN** `Reconciled` SHALL be `False` with reason `SecretRotationPending` until each of the three servers reports a new `config_load_time`
- **AND** only then `appliedResourceVersion` of `events-ca` SHALL equal its observed version

### Requirement SECURITY-008 SECURITY-008__SECRET-READERS

Kubelet SHALL be the only component that delivers Secret content to the server process, through volume mounts. The operator SHALL use the content of referenced Secrets only to check that the referenced keys exist, to record their `resourceVersion`, to detect a change of `auth.conf` and `ca.crt`, for TLS to read the certificate serial number, for `tls.crt` of `spec.tls.client.secretRef` to compare it with the certificate a server presents before the operator sends credentials to it, and for `spec.systemAccount.secretRef` to authenticate as the `$SYS` user for the server removal of [LIFECYCLE-010](../lifecycle/spec.md#requirement-lifecycle-010-lifecycle-010__scale-down-guard) and for nothing else. It SHALL NOT write Secret content into the CR status, a ConfigMap, Events or logs. A SHA-256 hash of content is not content: the operator keeps hashes of the rendered configuration and `auth.conf`, and of `ca.crt`, in annotations of the ConfigMap.

The operator MAY hold every Secret, Pod, ConfigMap, Service and PVC of the watched namespaces in its cache; it SHALL use the content only of the Secrets a CR references. The memory the operator needs therefore grows with the watched namespaces and not with the number of CRs. The README of the operator chart SHALL say so and name the chart value of the memory limit.

Basis: Proposed.
Verification: test T-SECURITY-008 (e2e: operator logs, Events, ConfigMap and CR YAML of a TLS and auth cluster contain no substring of the Secret values).

#### Scenario: No leak into status or logs

- **GIVEN** a CR with client TLS and auth
- **WHEN** the operator log, the CR, its Events and the ConfigMap are searched for the base64 or plain text of `tls.key` and of `auth.conf`
- **THEN** no match SHALL be found

### Requirement SECURITY-009 SECURITY-009__NAMESPACE-ISOLATION

The operator SHALL use Secrets and create objects for a CR only in the CR's namespace ([API-008](../api/spec.md#requirement-api-008-api-008__same-namespace-references)). A CR in namespace A SHALL have no effect on objects in namespace B.

Basis: Proposed.
Verification: test T-SECURITY-009 (e2e: two CRs with the same name in two namespaces; each has its own objects; deleting one leaves the other unchanged).

#### Scenario: Same name in two namespaces

- **GIVEN** CR `events` in `app-a` and CR `events` in `app-b`
- **WHEN** CR `events` in `app-a` is deleted
- **THEN** every object of `app-b` SHALL keep its `metadata.uid`

### Requirement SECURITY-010 SECURITY-010__MINIMAL-RBAC

The operator's permissions SHALL be limited to:

| API group | Resources | Verbs |
|---|---|---|
| operator group | the CR | get, list, watch |
| operator group | the CR `/status` | get, update, patch |
| `apps` | statefulsets | get, list, watch, create, update, patch, delete |
| `""` | services, configmaps | get, list, watch, create, update, patch, delete |
| `policy` | poddisruptionbudgets | get, list, watch, create, update, patch, delete |
| `""` | secrets, pods, persistentvolumeclaims | get, list, watch |
| `discovery.k8s.io` | endpointslices | get, list, watch |
| `""`, `events.k8s.io` | events | create, patch |
| `cert-manager.io` | certificates | get, list, watch, create, update, patch, delete |
| `coordination.k8s.io` | leases, in the operator namespace only | get, list, watch, create, update, patch, delete |

It SHALL have no write access to Secrets, pods, PVCs, PersistentVolumes, RBAC objects or any cluster-scoped resource. The rules except the Lease row SHALL be granted by one ClusterRole and ClusterRoleBinding when `watchNamespaces` is `["*"]` (the default), and by a Role and RoleBinding in each listed namespace otherwise ([SECURITY-011](#requirement-security-011-security-011__watch-scope)); the Lease row is always a Role in the operator namespace. The verbs are the same in both forms.

Basis: Upstream (Kubebuilder) — RBAC markers generate a Role with `namespace=` or a ClusterRole without it ([EV-KB-03](../../traceability.md#traceability-002__pinned-evidence)); Proposed — the table. Crewlet input: Crewlet uses a ClusterRole with create, update, patch and delete on Secrets in every namespace ([EV-CREWLET-04](../../traceability.md#traceability-002__pinned-evidence)).
Verification: test T-SECURITY-010 (e2e in both forms: `kubectl auth can-i --list` for the operator ServiceAccount equals the table in each watched namespace; with an explicit list, no permission outside the listed namespaces and the operator namespace; the full lifecycle suite passes with these rules).

#### Scenario: Operator cannot write Secrets

- **GIVEN** the operator ServiceAccount
- **WHEN** `kubectl auth can-i update secrets --as=<operator service account> -n app-a` is evaluated
- **THEN** the answer SHALL be `no`

### Requirement SECURITY-011 SECURITY-011__WATCH-SCOPE

The operator release SHALL take a value `watchNamespaces`, a list that is either exactly `["*"]` (the default) or one or more namespace names. With `["*"]` the operator SHALL reconcile CRs in every namespace (cluster-wide). With a list of names it SHALL reconcile only CRs in those namespaces and SHALL ignore CRs elsewhere without changing them. A list that combines `*` with names, or an empty list, SHALL make the release installation fail before any object is created. The CRD is installed by the same release in both forms ([API-003](../api/spec.md#requirement-api-003-api-003__separate-operator-release)).

Basis: Upstream (Kubebuilder) — cluster-scoped and namespace-scoped managers, `WATCH_NAMESPACE` and cache restriction ([EV-KB-03](../../traceability.md#traceability-002__pinned-evidence)); Proposed — the value, its default and its validation.
Verification: test T-SECURITY-011 (e2e in both forms; chart test: `["*", "app-a"]` and `[]` fail at install).

#### Scenario: Cluster-wide by default

- **GIVEN** the operator release is installed without setting `watchNamespaces`
- **WHEN** CRs are created in `app-a` and `app-c`
- **THEN** both CRs SHALL be reconciled and the operator's RBAC SHALL be one ClusterRole and ClusterRoleBinding

#### Scenario: CR outside an explicit list

- **GIVEN** the operator release is installed with `watchNamespaces: ["app-a"]`
- **WHEN** a CR is created in `app-c`
- **THEN** the CR SHALL get no status and no managed objects
- **AND** the operator SHALL have no Role or RoleBinding in `app-c`

#### Scenario: Mixed list rejected

- **WHEN** the operator release is installed with `watchNamespaces: ["*", "app-a"]`
- **THEN** the installation SHALL fail with a message naming `watchNamespaces` and no object of the release SHALL be created

### Requirement SECURITY-012 SECURITY-012__CERTIFICATES-THROUGH-CERT-MANAGER

`spec.tls.certManager` SHALL be an optional alternative to the TLS Secrets of [SECURITY-002](#requirement-security-002-security-002__tls-secret-reference): `enabled` (default `false`) and `issuerRef` with `name` (required), `kind` (`Issuer` or `ClusterIssuer`, default `Issuer`) and `group` (default `cert-manager.io`). With `enabled: true`, `spec.tls.client` and `spec.tls.routes` SHALL NOT be set, which the API server SHALL reject at admission. The operator SHALL then create a managed `Certificate` (`cert-manager.io/v1`) named `X-tls` with `secretName: X-tls`, the given `issuerRef` and the DNS names `X`, `X.<namespace>`, `X.<namespace>.svc`, `*.X-headless` (the host names of the routes, [NETWORKING-004](../networking/spec.md#requirement-networking-004-networking-004__routes-and-server-identity)) and `*.X-headless.<namespace>.svc`, and SHALL use the Secret `X-tls` that cert-manager writes as the certificate of the client listener and, with more than one server, of the routes, with `ca.crt` of the same Secret as `ca_file`. Until that Secret exists with its keys, [SECURITY-004](#requirement-security-004-security-004__missing-secret) applies. A Secret `X-tls` that already exists with these keys is used at once, before cert-manager issues its own. The operator SHALL NOT issue or sign certificates itself and SHALL NOT create the issuer. When `enabled` becomes `false`, the operator SHALL delete the `Certificate` ([RECONCILIATION-007](../reconciliation/spec.md#requirement-reconciliation-007-reconciliation-007__disabled-object-removal)); the Secret `X-tls` is left to its owner, cert-manager. When the `Certificate` cannot be written because cert-manager is not installed, `Reconciled` SHALL be `False` with reason `ApplyFailed` naming the `Certificate`, also while `X-tls` does not exist ([RECONCILIATION-005](../reconciliation/spec.md#requirement-reconciliation-005-reconciliation-005__partial-reconcile-and-retry)).

Basis: Upstream (cert-manager) — the issuer annotations are handled only on Ingress, Gateway and ListenerSet, so a Service cannot request a certificate by annotation; a `Certificate` carries `dnsNames`, `secretName` and `issuerRef`, and the issued Secret holds `tls.crt`, `tls.key` and `ca.crt` ([EV-CM-01](../../traceability.md#traceability-002__pinned-evidence)); Upstream (NATS) — a server verifies the certificate of a route against the host name of the route URL ([EV-DOCKER-04](../../traceability.md#traceability-002__pinned-evidence)); Proposed — the field, the names and the use of the Secret (DECISION-17).
Verification: test T-SECURITY-012 (unit: rendered `Certificate`, configuration and mounts; envtest with the `Certificate` CRD: created with the issuer reference, deleted when disabled, `client` together with `certManager` rejected; e2e with cert-manager and a `SelfSigned` issuer: servers present the issued certificate and routes connect; envtest with the kind `Certificate` refused as unknown: `Reconciled` is `False` with reason `ApplyFailed` naming the `Certificate` and the missing Secret).

#### Scenario: Certificate requested from cert-manager

- **GIVEN** a `ClusterIssuer` named `internal-ca` exists
- **WHEN** a three-server CR `events` in namespace `app-a` is created with `spec.tls.certManager: {enabled: true, issuerRef: {name: internal-ca, kind: ClusterIssuer}}`
- **THEN** a `Certificate` `events-tls` SHALL exist with `secretName: events-tls`, that issuer reference and the DNS names `events`, `events.app-a`, `events.app-a.svc`, `*.events-headless` and `*.events-headless.app-a.svc`
- **AND** after cert-manager writes `events-tls`, the servers SHALL use it for clients and routes and `status.endpoints.client` SHALL start with `tls://`

# NATS Operator OpenSpec

## PROJECT-001__OVERVIEW

The NATS operator is a Kubernetes controller that creates and maintains a NATS server cluster described by a namespaced custom resource (CR). The operator and its CustomResourceDefinition (CRD) are installed by a dedicated Helm release. An application owner either creates a CR in the application's namespace, usually from the application's own Helm chart, or connects the application to an existing NATS deployment by address and existing credentials without any CR.

This corpus is the contract of the operator. The controller, its CRD, its Helm chart and its tests live in the same repository and implement it; [traceability](traceability.md) records which test proves each requirement and where it passed. A change of behaviour changes the contract first.

## PROJECT-002__START-HERE

- [Architecture](architecture.md) describes component boundaries and the path from a CR to the StatefulSet, Services, PVCs and status, with the owner of every resource.
- [Authoring rules](AGENTS.md) describe how to edit and verify specifications.
- [Traceability](traceability.md) records the pinned evidence, the source of every requirement, the observable proof, the test and its recorded runs.
- [Changes](changes/) holds proposals awaiting acceptance. [define-nats-operator](changes/define-nats-operator/proposal.md) is the open proposal for the first contract, with its [design options](changes/define-nats-operator/design.md) and [implementation tasks](changes/define-nats-operator/tasks.md).

## PROJECT-003__AUTHORITY-AND-SCOPE

The active requirements in the capability specifications define the contract submitted for acceptance. Adjacent design notes and the open change explain options and implementation choices and are not normative. A scenario is not itself an implemented test: the tests, their code and their passing runs are recorded in [traceability](traceability.md#traceability-003__requirement-matrix).

In scope:

- a namespaced CR that describes one NATS cluster of one, three or five servers in the CR's namespace;
- the Kubernetes objects the operator renders for it: StatefulSet, client Service, headless Service, ConfigMap, PodDisruptionBudget, a cert-manager `Certificate` when requested, and the PVCs the StatefulSet creates from its claim templates;
- JetStream server enablement with file or memory storage;
- TLS and credentials supplied by reference to existing Secrets, or a certificate requested from cert-manager;
- status conditions, rollout, scaling, deletion and operator uninstall behaviour;
- the connection contract for an application that uses an existing NATS without a CR.

Out of scope:

- API compatibility with the legacy `nats-io/nats-operator`;
- managing JetStream streams, consumers, accounts or users as Kubernetes objects; NACK is not a dependency;
- any dependency on Flux, Argo CD or NACK; they are not external components of this system;
- gateways, superclusters, leaf node topologies across clusters, MQTT, and the JWT resolver; these are candidates for later changes;
- backup and restore of JetStream data.

Statements in the specifications use three bases, named on every requirement:

- **Upstream** — behaviour of NATS Server, the official NATS Helm chart, Kubernetes or Kubebuilder, confirmed by code, tests or documentation at the pinned revision in [traceability](traceability.md#traceability-002__pinned-evidence);
- **Kubernetes** — a platform guarantee or limitation from the pinned Kubernetes documentation;
- **Proposed** — behaviour of the new operator that this contract asks to accept.

Specifications are maintained as Markdown and can be reviewed without installing OpenSpec tooling.

## PROJECT-004__TERMS

| Term | Meaning |
|---|---|
| CR | One `NatsServerCluster` object of API group `nats.askripe.github.io`, version `v1alpha1` ([API-013](specs/api/spec.md#requirement-api-013-api-013__kind-group-and-object-names)). Specifications call it "the CR". |
| Server replicas | The number of NATS server processes, equal to `spec.replicas` and to the StatefulSet replicas. |
| Stream replicas | The JetStream replication factor of one stream, chosen by the client that creates the stream, at most 5 and at most the number of JetStream servers. |
| Storage type | Where a stream keeps its data: `file` (on the server's store directory, a PVC here) or `memory`. |
| Meta group | The JetStream metadata Raft group formed by all JetStream servers of a cluster. It needs a majority (quorum) to have a leader. |
| R3 stream | A stream with three replicas. It accepts writes while two of its three replicas form a quorum. |
| Managed object | A Kubernetes object that carries a controller owner reference to the CR's UID. |
| Foreign object | An object in the CR's namespace that has the name the operator would use but no controller owner reference to this CR. |
| Referenced Secret | A Secret named in the CR spec, created and owned by the application owner, never by the operator; with `spec.tls.certManager` also the Secret `X-tls` that cert-manager writes. |
| Generation | `metadata.generation` of the CR, incremented by the API server on every spec change. |
| Full healthz | `GET /healthz` on a server's monitor port without query flags. In JetStream clustered mode it checks the meta layer and every stream and consumer assigned to that server. |

## PROJECT-005__SPECIFICATION-CONVENTIONS

- Under `openspec/`, use lowercase names for Markdown files. The only exception is `AGENTS.md`.
- Each capability has one `spec.md` with a purpose section and an unnumbered `## Requirements` heading. Use `## <prefix>-001__PURPOSE`. Leave document titles and section headings in `design.md`, `proposal.md` and `tasks.md` unnumbered.
- Use `### Requirement <short-id> <full-id>`.
- Every active requirement has at least one `#### Scenario:` section with testable GIVEN/WHEN/THEN statements.
- `SHALL` and `MUST` are mandatory. `SHOULD` is used only when a documented exception is valid. `MAY` is optional behaviour. Every `SHALL` and `SHOULD` has an observable verification condition.
- Every requirement ends its prose with a `Basis:` line (Upstream, Kubernetes, Proposed, or a combination with the part each covers) and a `Verification:` line that names the test, "future" until a passing run is recorded.
- A requirement states observable behaviour, inputs, outputs, constraints or error handling. Package names, libraries and internal algorithms belong in `design.md`.
- Cross-capability behaviour is defined once by its owning identifier and linked by other capabilities.
- Exact field paths, condition types, reasons, label keys, ports and file paths are normative when tests or downstream charts rely on them.
- Field paths under `spec` and `status` are the field names of `v1alpha1`.

## PROJECT-006__IDENTIFIER-POLICY

The four top-level Markdown documents in `openspec/` number their level-two sections in file order from `001`. Section headings contain the full ID in the form `FILE-NNN__SECTION-TITLE`. Section links use the lowercase full ID as the fragment.

The uppercase prefix of a capability is derived from its directory under `openspec/specs/`: `API`, `RECONCILIATION`, `NETWORKING`, `STORAGE`, `READINESS`, `LIFECYCLE`, `SECURITY`. `001` is reserved for the purpose section; requirements are numbered in file order from `002`. The full form adds `__` and the uppercase, hyphenated title to the short form.

- In requirement headings, write the short ID followed by the full ID.
- In specification and design prose, including scenario text, use the short ID.
- In Go and YAML references to requirements, including comments and test names, use the full ID.

List every requirement ID explicitly with its prefix, including consecutive requirements. Update all references when renumbering. Open decisions use `DECISION-NN` and evidence entries use `EV-<SOURCE>-NN`; tests use `T-<requirement short ID>`.

No IDs are reserved yet.

## PROJECT-007__CAPABILITIES

- [api](specs/api/spec.md) — the CR, its validation and defaults, installation boundaries and the external-NATS connection contract.
- [reconciliation](specs/reconciliation/spec.md) — ownership, idempotency, conflicts, removal of disabled objects and watch triggers.
- [networking](specs/networking/spec.md) — client and headless Services, routes, advertised endpoints and optional listeners.
- [storage](specs/storage/spec.md) — server replicas, stream replicas and storage type, PVC behaviour and recovery criteria.
- [readiness](specs/readiness/spec.md) — status conditions, their freshness and what each one measures.
- [lifecycle](specs/lifecycle/spec.md) — rollout, version checks, scaling, pod failure, deletion and operator uninstall.
- [security](specs/security/spec.md) — Secret references, rotation, namespace isolation and RBAC.

## PROJECT-008__PINNED-SOURCES

| Source | Pinned revision | Used for |
|---|---|---|
| [nats-io/nats-server](https://github.com/nats-io/nats-server/tree/2a9066eb57ff4aa50d8e6a979bdfbd6a8b9db251) | tag `v2.15.3`, `2a9066eb57ff4aa50d8e6a979bdfbd6a8b9db251` | Health checks, JetStream clustering requirements, lame duck mode, reload, stream replica limits, peer removal. |
| [nats-io/k8s, chart `nats`](https://github.com/nats-io/k8s/tree/a74f69e8424e865781c03b93431f3fa2642aba27/helm/charts/nats) | tag `nats-2.15.3` (chart 2.15.3, appVersion 2.15.3), `a74f69e8424e865781c03b93431f3fa2642aba27` | Generated resources, probes, routes, PVC template, PDB, reloader, graceful shutdown values. |
| [kubernetes-sigs/kubebuilder](https://github.com/kubernetes-sigs/kubebuilder/tree/4d01fcdf146e4d832fc973ef95684a00bcf0f0c0) | tag `v4.16.0`, `4d01fcdf146e4d832fc973ef95684a00bcf0f0c0` | Reconcile idempotency, conditions, manager scope and RBAC, finalizers, watches of non-owned resources. |
| [kubernetes/website](https://github.com/kubernetes/website/tree/ee8a16e892f40c5da58832f70c85c5cc31f852ca/content/en/docs) | `main` at `ee8a16e892f40c5da58832f70c85c5cc31f852ca` (read 2026-12-07 and 2026-12-18) | StatefulSet: rolling update, partition, forced rollback, deletion limitations, PVC retention policy, pod management policies. CRD transition rules and defaulting. Secret and ConfigMap volume updates. Startup probe. |
| [kubernetes/kubernetes](https://github.com/kubernetes/kubernetes/tree/bc998a1c03da86cbfa27d4904077a94ac827033f) | tag `v1.38.0`, `bc998a1c03da86cbfa27d4904077a94ac827033f` | StatefulSet update validation, revision naming and the `controller-revision-hash` label, label value length. |
| [helm/helm-www](https://github.com/helm/helm-www/tree/2d0f2c5e541affdbffb8c2bc43497e81c8b20902) | `main` at `2d0f2c5e541affdbffb8c2bc43497e81c8b20902` (read 2026-12-18) | CRDs in the chart `crds/` directory. |
| [cert-manager/cert-manager](https://github.com/cert-manager/cert-manager/tree/33474b711d73750e9b912e0a4f5daf22cb9aff4d) | tag `v1.22.0`, `33474b711d73750e9b912e0a4f5daf22cb9aff4d` (read 2026-12-21) | Which kinds the annotation shim handles, the `Certificate` fields and the Secret keys cert-manager writes. |
| [crewlet/nats-operator](https://github.com/crewlet/nats-operator/tree/e2b16bc8bbc93a989e4456f5371f723b358d150b) | `e2b16bc8bbc93a989e4456f5371f723b358d150b` | Comparison input only. Its API, defaults and architecture are not adopted. |
| [Fission-AI/OpenSpec](https://github.com/Fission-AI/OpenSpec/tree/1cd87c4e811dbfe6f3bd380fe111aafa2fee017e) | tag `v2.3.0`, `1cd87c4e811dbfe6f3bd380fe111aafa2fee017e` | Document structure: proposal, design, tasks and spec templates under `schemas/spec-driven/templates/`. |

The source code of these repositories was read at the pinned revisions and not executed. Behaviour of the published NATS images was also observed in isolated Docker runs, on a local cluster and on test clusters; the entries of [traceability](traceability.md#traceability-002__pinned-evidence) say which evidence is static and which was observed.

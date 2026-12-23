# Tasks

The tasks started after the contract and the open decisions of the [proposal](proposal.md) were accepted.

## 1. Decisions

- [x] 1.1 Accept the contract as a whole; all decisions `DECISION-01` to `DECISION-13` are answered and recorded in the owning specifications. Accepted 2026-12-10.
- [x] 1.2 Close the open evidence items in [traceability](../../traceability.md#traceability-004__open-evidence-items), with an isolated Docker check where a static reading is not enough and the check is approved. Static items closed 2026-12-18; the single-to-cluster and write-error items closed by Docker runs and the deleted-Secret item by a local cluster run, all 2026-12-19.

## 2. API and project scaffold

- [x] 2.1 Scaffold the Kubebuilder project with the chosen scope and group; generate the CRD with schema defaults, enums and transition rules for [API-004](../../specs/api/spec.md#requirement-api-004-api-004__minimal-profile-and-defaults), [API-005](../../specs/api/spec.md#requirement-api-005-api-005__replica-validation), [API-006](../../specs/api/spec.md#requirement-api-006-api-006__version-field), [API-007](../../specs/api/spec.md#requirement-api-007-api-007__immutable-storage-fields), [API-011](../../specs/api/spec.md#requirement-api-011-api-011__name-length), [LIFECYCLE-011](../../specs/lifecycle/spec.md#requirement-lifecycle-011-lifecycle-011__single-to-cluster-boundary). Done 2026-12-21 with Kubebuilder v4.16.0 built from the pinned source.
- [x] 2.2 Write envtest tests T-API-002, T-API-004, T-API-005, T-API-006, T-API-007, T-API-008, T-API-009, T-API-011, T-API-012, T-API-013. Written 2026-12-21; all pass. T-API-002 and T-API-013 completed in phase 3; T-API-011 pods started on test cluster A 2026-12-21.

## 3. Controller

- [x] 3.1 Builders for ConfigMap, Services, PDB and StatefulSet; unit tests T-NETWORKING-002, T-NETWORKING-004, T-NETWORKING-005, T-STORAGE-003, T-STORAGE-004, T-READINESS-010, T-LIFECYCLE-007, T-LIFECYCLE-013, T-LIFECYCLE-018. Done 2026-12-21; all pass; the rendered nats.conf also validated with nats-server 2.15.3 -t.
- [x] 3.2 Apply, conflict check, removal of disabled objects, watches; envtest T-RECONCILIATION-002, T-RECONCILIATION-003, T-RECONCILIATION-004, T-RECONCILIATION-005, T-RECONCILIATION-006, T-RECONCILIATION-007, T-RECONCILIATION-009. Done 2026-12-21; all pass.
- [x] 3.3 Health client and conditions; unit tests T-READINESS-002, T-READINESS-003, T-READINESS-004, T-READINESS-005, T-READINESS-006, T-READINESS-007, T-READINESS-008, T-READINESS-009, T-LIFECYCLE-005. Done 2026-12-21; all pass.
- [x] 3.4 Rollout gate, scale-down guard, stale-storage guard, Secret handling; envtest T-LIFECYCLE-002, T-STORAGE-007, T-SECURITY-004, T-SECURITY-006. Done 2026-12-21; all pass, including the removal of servers from the JetStream meta group (LIFECYCLE-010), also checked against a real nats-server cluster in Docker.
- [x] 3.5 Certificates through cert-manager ([SECURITY-012](../../specs/security/spec.md#requirement-security-012-security-012__certificates-through-cert-manager)): the `Certificate` builder, TLS from the issued Secret, removal when disabled; unit and envtest T-SECURITY-012. Done 2026-12-21; all pass.

## 4. Operator release

- [x] 4.1 Helm chart of the operator with the CRD, RBAC per the chosen scope and leader election; test T-SECURITY-010, T-SECURITY-011, T-RECONCILIATION-010. Chart written 2026-12-21 under `charts/nats-operator` (CRD in `crds/`, copied by `make manifests`; RBAC in both forms; `--watch-namespaces` in the operator); the scope refusals pass as a chart test; T-SECURITY-010, T-SECURITY-011 and T-RECONCILIATION-010 passed on test cluster A 2026-12-21.
- [x] 4.2 Probe values `natsDefaults.probes` in the operator chart, and the chart README section with the restart warning and the reasons of [READINESS-010](../../specs/readiness/spec.md#requirement-readiness-010-readiness-010__pod-probes), and the warning not to edit the ports of a managed Service of [RECONCILIATION-004](../../specs/reconciliation/spec.md#requirement-reconciliation-004-reconciliation-004__restore-deleted-or-changed-object); chart part of T-READINESS-010. Done 2026-12-21 in `charts/nats-operator/values.yaml` and `README.md`.

## 5. End-to-end verification

- [x] 5.1 One-server and three-server create and repeat-reconcile: T-RECONCILIATION-003 on a real cluster. Passed on test cluster A 2026-12-21 after DECISION-19, with T-STORAGE-005 and T-NETWORKING-004.
- [x] 5.2 Name conflict, disabled resource, Secret rotation: T-RECONCILIATION-006, T-RECONCILIATION-007, T-SECURITY-007. Passed on test cluster A 2026-12-21 and 2026-12-22 (rotation of client TLS, after `shareProcessNamespace: true` was added to the pod template); rotation of `auth.conf` and of route TLS passed on test cluster A 2026-12-22 with 5.6.
- [x] 5.3 Rollout, halt and rollback: T-LIFECYCLE-003, T-LIFECYCLE-004, T-LIFECYCLE-006. Passed on test cluster A 2026-12-22; the envtest of the version paths in T-LIFECYCLE-006 passed 2026-12-22.
- [x] 5.4 Pod failure and JetStream read after recovery with an R3 stream: T-LIFECYCLE-008, T-STORAGE-009, T-READINESS-007. Passed on test cluster A 2026-12-22.
- [x] 5.5 Deletion with retained and deleted PVCs, recreation under the same name, operator uninstall: T-LIFECYCLE-012, T-STORAGE-007, T-LIFECYCLE-015. Passed 2026-12-22 on test cluster A (v1.26.6); PVC deletion with `whenDeleted: Delete` passed on test cluster B (v1.35.5), because Kubernetes before 1.27 does not support it.
- [x] 5.6 Remaining e2e tests named in [traceability](../../traceability.md#traceability-003__requirement-matrix). Passed on test cluster A and test cluster B 2026-12-22.
- [x] 5.7 Record every passing run in the traceability matrix. Done 2026-12-22: all 75 rows have a passing run of each kind their requirement names.

## 6. Comparison of the code with the contract

Both were compared in full on 2026-12-22, from the code to the contract and back. The findings are closed by these works.

- [x] 6.1 Correct the existing requirements, the architecture and the project index. Done 2026-12-22.
- [x] 6.2 Write the requirements [API-014](../../specs/api/spec.md#requirement-api-014-api-014__operator-release-values), [RECONCILIATION-011](../../specs/reconciliation/spec.md#requirement-reconciliation-011-reconciliation-011__state-in-annotations), [NETWORKING-010](../../specs/networking/spec.md#requirement-networking-010-networking-010__rendered-configuration), [READINESS-012](../../specs/readiness/spec.md#requirement-readiness-012-readiness-012__condition-reasons), [READINESS-013](../../specs/readiness/spec.md#requirement-readiness-013-readiness-013__health-reads), [LIFECYCLE-019](../../specs/lifecycle/spec.md#requirement-lifecycle-019-lifecycle-019__server-pod) and [LIFECYCLE-020](../../specs/lifecycle/spec.md#requirement-lifecycle-020-lifecycle-020__pod-disruption-budget). Done 2026-12-22.
- [x] 6.3 Fields of the server pod and the name rule, T-LIFECYCLE-019, T-API-011. Done 2026-12-22.
- [x] 6.4 Failed reads, order of the problems, one entry per Secret, deletion of the CR, T-RECONCILIATION-005, T-SECURITY-006, T-LIFECYCLE-012. Done 2026-12-22.
- [x] 6.5 Configuration changes in two stages, version paths, a replaced server that fails again, T-LIFECYCLE-016, T-LIFECYCLE-006, T-LIFECYCLE-004. Done 2026-12-22.
- [x] 6.6 Complete reads of `/jsz` and the keys of the system account before a scale-down, T-LIFECYCLE-010. Done 2026-12-22.
- [x] 6.7 Values and README of the operator chart, release notes template, T-API-014. Done 2026-12-22.
- [x] 6.8 Traceability and all local tests. Done 2026-12-22.
- [x] 6.9 End-to-end checks of the changed behaviour on test cluster A. Passed 2026-12-22.
- [x] 6.10 Second comparison in both directions. Done 2026-12-23.
- [x] 6.11 Close its findings: the health of every server before a scale-down ([LIFECYCLE-010](../../specs/lifecycle/spec.md#requirement-lifecycle-010-lifecycle-010__scale-down-guard)), the signal for an added CA ([SECURITY-007](../../specs/security/spec.md#requirement-security-007-security-007__rotation-applied-signal)), the order of the reasons of a held rollout ([READINESS-012](../../specs/readiness/spec.md#requirement-readiness-012-readiness-012__condition-reasons)), texts and missing tests. Done 2026-12-23; the end-to-end checks passed on test cluster A.

# OpenSpec authoring rules

## AGENTS-001__OVERVIEW

Start with the [project index](project.md), [architecture](architecture.md) and [traceability](traceability.md). The open proposal is [define-nats-operator](changes/define-nats-operator/proposal.md).

## AGENTS-002__EDITING

- Treat `spec.md` as the normative contract and adjacent `design.md` files as non-normative explanation.
- Keep every requirement self-contained and give it at least one meaningful scenario with GIVEN/WHEN/THEN.
- End every requirement's prose with a `Basis:` line and a `Verification:` line. Keep the three bases distinct in wording: what NATS does (Upstream), what Kubernetes guarantees (Kubernetes) and what the new operator does (Proposed).
- Never present a scenario as an implemented test. A test is named `T-<short ID>` and stays "future" until code and a passing run exist; then [traceability](traceability.md) records the run.
- Follow the [identifier policy](project.md#project-006__identifier-policy). List IDs individually with their prefixes.
- Define shared behaviour once in its owning capability and link to it elsewhere.
- Keep decisions that are not yet accepted in [changes](changes/). A requirement that depends on an open decision names the `DECISION-NN` and states the behaviour that applies until the decision is taken.
- Do not cite chat answers, sessions or review rounds as normative authority.

## AGENTS-003__EVIDENCE

- Every Upstream or Kubernetes basis points to an `EV-*` entry in [traceability](traceability.md#traceability-002__pinned-evidence). An entry is a link to a pinned revision with a file path and, where useful, a line, function or test name.
- When sources disagree, record both versions in the evidence entry and raise a `DECISION-NN` in the proposal.
- Do not run code from third-party repositories. A dynamic check needs separate approval and runs only in an isolated Docker environment.

## AGENTS-004__CHECKING-A-CHANGE

1. Every requirement ID appears exactly once as a heading and exactly once as a row in [traceability](traceability.md#traceability-003__requirement-matrix).
2. Every `EV-*`, `DECISION-NN` and requirement ID mentioned anywhere resolves to its definition.
3. Every link between Markdown files resolves, including section fragments.
4. For a behaviour change, update the affected scenarios, the traceability row and, when the basis changes, the evidence entry.

The corpus is maintained as Markdown and can be reviewed without installing the OpenSpec CLI.

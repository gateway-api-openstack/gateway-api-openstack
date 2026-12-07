# Architecture decision records

Architecture decision records (ADRs) record decisions that change the project's public or safety contract or are expensive to reverse.
Each record explains the problem, alternatives, chosen boundary, and required evidence.
Issues and pull requests can carry the detailed discussion.
Acceptance records project approval, not implementation quality, release readiness, or upstream endorsement.

## When an ADR is required

Write an ADR before changing:

- the OpenStack ownership boundary or immutable identity
- the writer and resource mapping for a Gateway graph
- member mode, credentials, or provider capability semantics
- the controller name, module ownership, or API domain
- a public CRD, flag, annotation, report format, or compatibility policy
- shared mutation of an object owned by another controller or the operator
- certificate identity and lifecycle
- adoption, deletion recovery, or finalizer guarantees

A cleanup that preserves these contracts does not need an ADR.
When the boundary is unclear, state the design question before implementing it.

## Process

1. Open a design issue describing the problem, current behavior, constraints, and alternatives.
2. Copy [the template](0000-template.md) to the next available four-digit number and choose a descriptive name.
3. Open a pull request with status `Proposed` and link the design issue.
4. Collect implementation, operator, and upstream feedback, keeping the proposal open for at least five working days unless it corrects an obvious mistake or the owner explicitly approves a scoped exception.
5. Record the approver and set the status to `Accepted` when the decision and its safety, compatibility, and evidence requirements are clear.
6. Merge implementation separately and validate it against the accepted decision.

For the Phase 3 development change, the repository owner directed implementation followed by documentation and excluded Phase 2 migration compatibility.
ADRs 0001 and 0002 record that scoped approval without claiming a public review issue or independent consensus.
Their release evidence remains a separate gate.
ADR 0003 records the owner's subsequent repository transfer and explicit choice of the project organization's API domain.
ADR 0004 records the scoped Phase 4 implementation request and the decision to leave managed backend security for later design.
ADR 0006 records the owner's approval of explicit forwarding environments, backend groups, and direct policy attachment while leaving physical mappings and certificate ownership open.
ADR 0007 permits local Endpoint mode development before the test network is ready, retaining live verification as a support gate.
ADR 0008 records the owner's HTTP response ownership and certificate publication directions, and the conclusion that member normalization cannot provide the complete weighted backend behavior.

Use one of these statuses:

- `Proposed` while the decision is under review
- `Accepted` after project approval
- `Rejected` when the proposal will not be pursued
- `Superseded` when a later ADR replaces it

Do not silently change an accepted decision to make its history look current.
Use a new ADR for a changed contract and link both records.
Clarifications and implementation evidence may be added without changing the original decision.

## Index

| ADR | Status | Decision |
| --- | --- | --- |
| [0001](0001-gateway-graph-writer.md) | Accepted | Use one writer and durable route fragments for each Gateway graph. |
| [0002](0002-class-configuration.md) | Accepted, identity superseded by 0003 | Define class configuration, frozen Gateway topology, and worker NodePort eligibility. |
| [0003](0003-project-organization.md) | Accepted | Use the project organization for the repository, Go module, API group, and default controller identity. |
| [0004](0004-network-access-and-recovery.md) | Accepted for development | Define referenced security groups, conditional Floating IP recovery, and redacted read-only diagnostics. |
| [0005](0005-core-resource-mapping.md) | HTTP mapping and bindings accepted for development, remainder proposed | Define child identity, listener grouping, parent bindings, and remaining HTTP action, backend, and certificate gates. |
| [0006](0006-core-model-boundaries.md) | Accepted for development | Define forwarding scope, per-Gateway concurrency, backend groups, and direct policy boundaries. |
| [0007](0007-direct-endpoint-members.md) | Accepted for development | Add opt-in IPv4 endpoint members with frozen mode, incremental membership, and pending live verification. |
| [0008](0008-http-response-and-certificate-boundaries.md) | Accepted for development | Define HTTP response ownership, preserve weighted backend outcomes, and require verifiable PKCS12 certificate ownership. |

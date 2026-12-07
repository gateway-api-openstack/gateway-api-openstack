# Roadmap

This roadmap sets the order of work and completion criteria for gateway-api-openstack.
It is a planning document, not a release promise.
The target is an OpenStack implementation listed upstream as Conformant for GATEWAY-HTTP.
Phase 5 requires the pinned profile's complete Core suite and every declared Extended feature to pass.
An eligible partial report may support an earlier Partially Conformant listing, but does not satisfy that milestone.

Phase 4 connectivity features are implemented, with live validation and Core design work remaining.
Phase 5 development can proceed for an accepted design while unrelated Phase 4 work and Octavia reviews remain open.
The project remains pre-alpha.
The [compatibility record](docs/providers/compatibility.md) describes the evidence available for the current implementation.

Each controller release pins its Gateway API version.
The current baseline is Gateway API v1.6.1 Standard Channel.

## Product contract

The controller provisions Octavia Amphora resources directly for HTTP and planned terminated HTTPS traffic.
One Gateway owns one load balancer and its dependent graph.
One deployment uses one OpenStack cloud, region, authenticated project, and credential scope.
The controller does not adopt existing resources, modify OCCM graphs, or manage tenant network topology.
Unsupported behavior is rejected through standard Gateway API status.
The [architecture](docs/design/architecture.md) defines the ownership and reconciliation rules that every phase must preserve.

## Phase overview

| Phase | Status | Outcome | Exit gate |
| --- | --- | --- | --- |
| 0: Feasibility | Historical | Establish Amphora primitives and ownership boundaries | Retain the probe and resolve design decisions in the phases that need them |
| 1: HTTP slice | Implemented and development-tested | One Gateway, listener, route, and NodePort backend | Published evidence is required for release compatibility claims |
| 2: Reconciliation | Development milestone complete | Reliability foundations for the HTTP and NodePort path | Baseline OpenStack E2E passed, with remaining work carried into Phase 3 |
| 3: Class API | Implemented, with validation remaining | Typed topology configuration, one graph writer, and worker members | Broader live coverage and artifacts for outside testing |
| 4: Connectivity and Core design | Connectivity implemented, Core blocked | Safe connectivity and validated Core mappings | Accepted designs, resolved Core API blockers, and scoped OpenStack evidence |
| 5: HTTP/HTTPS conformance | In progress, overlapping scoped Phase 4 work | Complete GATEWAY-HTTP Core implementation | All Core and declared Extended tests pass, with safe resource lifecycle |
| 6: Production candidate | Later | Repeatable operations and community evidence | Two independent clouds, hardened releases, and an eligible successful conformance report |
| 7: Stable | Later | Supported, upgradeable Amphora contract | Stable API, adopter upgrades, upstream Conformant listing, and release evidence |

Version milestones below are planning targets, not published releases.
Community maturity, independent review, and maintainers from more than one organization are separate release requirements.
A Kubernetes SIG or OpenInfra home is a later community decision, not an engineering milestone.

## Evidence and compatibility rules

Compatibility applies to a particular release and environment.
Use the [compatibility record](docs/providers/compatibility.md) for environment requirements and the [test evidence policy](CONTRIBUTING.md#test-evidence-and-publication) for publication rules.
Keep exact build details, raw logs, and private environment configuration local during development.

`Probed` means an API primitive worked in one environment.
`Verified` means a controller revision passed named tests in a recorded environment.
`Supported` means a release and environment are covered by a maintained compatibility and support policy.
`Conformant` means the pinned upstream suite passed for the claimed profile and declared features.

GatewayClass `supportedFeatures` is a runtime declaration consumed by the suite.
Declare a feature only after its complete required behavior and combinations pass the pinned tests.
Gateway and HTTPRoute declarations cover each resource's full Core behavior, not a controller-specific subset.

Every phase must preserve these invariants:

- Repeated reconciliation converges without further OpenStack mutations or semantic status changes.
- Deletion resumes after a restart and cannot remove foreign resources.
- Unsupported input is reported before cloud mutation.
- Missing evidence remains explicitly unverified.
- Public APIs follow their declared compatibility policy.

## Phase 0 - Feasibility and ownership discovery

**Status:** Historical baseline.

**Milestone:** `phase-0-initialize`

The capability probe established the initial Octavia and Neutron primitives and the separate ownership boundary with cloud-provider-openstack.
It remains useful for environment discovery but does not replace controller E2E.
Unresolved design decisions remain gates for the phases that depend on them.

## Phase 1 - Constrained HTTP implementation

**Status:** Implementation complete, with formal release evidence pending.

**Milestone:** `v0.1.0`

Phase 1 introduced the HTTP and NodePort path described in the [current implementation](README.md#current-implementation).
It established exact controller selection, immutable cloud identity, finalizers, standard status, and the Gophercloud adapter boundary.
Development E2E covered traffic, status, restart, converged no-op behavior, ordered deletion, and cleanup.
Formal compatibility claims still require reviewed evidence for the release and environment.

## Phase 2 - Safe and efficient reconciliation

**Status:** Development milestone complete.

**Milestone:** `v0.2.0`

Phase 2 established the reliability foundations for the Phase 1 path.
It added classified provider outcomes, bounded asynchronous progress, drift observation, resumable finalization, indexed dependency watches, and the read-only ownership audit.
The baseline OpenStack E2E passed.
The complete graph writer moved into Phase 3 under [ADR 0001](docs/design/adr/0001-gateway-graph-writer.md).
The [architecture](docs/design/architecture.md#reconciliation-model) describes the resulting control loop.

### Work carried into Phase 3

| Work | Status and remaining gate |
| --- | --- |
| Complete graph writer and durable route lifecycle | Implemented under ADR 0001, with controller, adapter, race, and envtest coverage |
| Class configuration and worker selection | Implemented under ADR 0002, with schema and API server tests |
| Event handling and model efficiency | Local read budgets, burst tests, and benchmarks are available. Measure cloud convergence before increasing concurrency |
| Backend transitions and class isolation | Development E2E covers selected scenarios. Broader topology isolation and traffic continuity need evidence |
| External deletion, quota, rate limiting, timeouts, and Octavia failures | Reproducible fault procedures and live results remain outstanding |
| Blocked finalization and operator recovery | Validate the recovery workflow and ownership audit in an approved test environment |
| Conformance gaps | Known Core gaps and Octavia API blockers are documented. Full-profile validation depends on Phases 4 and 5 |
| Release artifacts and scheduled E2E | Publish an immutable image and configure a dedicated test environment with leak checks |
| Project readiness for outside testing | Review governance, support, security contacts, and release responsibilities |

Use the [compatibility record](docs/providers/compatibility.md#development-validation) for current live results and the [conformance guide](docs/testing-conformance.md) for the supported test scope.
These development checks do not replace release evidence.

## Phase 3 - Class configuration and topology API

**Status:** Implementation complete, with broader validation and release work remaining.

**Milestone:** `v0.3.0`

Phase 3 introduces OpenStackGatewayClassConfig and freezes resolved settings on each Gateway before cloud creation.
It adds eligible worker selection and the shared graph writer.
[ADR 0002](docs/design/adr/0002-class-configuration.md) defines the class API, frozen bindings, and worker rules.
[ADR 0003](docs/design/adr/0003-project-organization.md) defines the organization and API domain.
The [class configuration reference](docs/reference/class-configuration.md) describes the schema and operator workflow.

Selectors resolve to exactly one permitted resource.
Read-only capability checks validate the selected Amphora API and topology, while live tests establish permissions, quota, and backend connectivity.
The Go types, DeepCopy methods, and CRD are maintained together and checked by schema tests and envtest.
This development API provides no Phase 2 migration or rollback promise.

### Phase 3 validation and release gates

Local tests cover frozen bindings, separate class topologies, worker eligibility, ownership conflicts, event bursts, and one mutation per graph pass.
Release archives include the matching CRD, RBAC, Kustomize resources, and examples.
The remaining work is:

- Extend live coverage across distinct class topologies and validate backend traffic continuity.
- Complete the fault and recovery evidence listed above.
- Keep the Core gap analysis and diagnostic scope current as implementation changes.
- Measure rate limiter wait, Octavia pending duration, and convergence before increasing concurrency.
- Publish an immutable pre-alpha image for evaluation.
- Configure scheduled E2E and leak checks in an approved dedicated environment.

## Phase 4 - Core design, network, address, and security automation

**Status:** Base connectivity implementation complete.
Local regression coverage and E2E preparation are in place.
Unaccepted Core mappings, upstream API blockers, and live evidence prevent phase completion.

**Milestone:** `v0.4.0`

Phase 4 validates the designs needed for full GATEWAY-HTTP Core support and reduces manual network configuration without taking ownership of the cluster's network topology.
[ADR 0004](docs/design/adr/0004-network-access-and-recovery.md) defines the implemented security modes, address recovery, and read-only diagnostics.
The initial target is Gateway API v1.6.1 Standard Channel.
Reassess the requirements when changing the pinned Gateway API version.

### Core feasibility before implementation

The [feasibility assessment](docs/design/conformance-feasibility.md) records the Octavia API blockers and proof cases.
The reviewed API lacks arbitrary request header modification, the required HTTP 404 and 500 responses, and redirects that retain an arbitrary request hostname.
Develop and verify the required Octavia API and Amphora changes alongside the corresponding controller behavior.
Record the released version and capability checks before claiming support or closing Phase 4.
The HTTPRoute compiler has explicit unsupported functions and upstream TODOs for those missing primitives.
Tests verify that these paths create neither bindings nor cloud resources.
They do not count as Core implementations, and Phase 4 cannot close while the blockers remain.

[ADR 0006](docs/design/adr/0006-core-model-boundaries.md) accepts explicit forwarding environments, the complete logical Gateway model, backend groups, and direct policy attachment.
[ADR 0005](docs/design/adr/0005-core-resource-mapping.md) retains the proposed physical mappings and their acceptance gates.
The [conformance guide](docs/testing-conformance.md#prepare-the-suite) explains the pinned Core inventory and local verification.

Before implementing the corresponding Phase 5 features, accept designs for:

- the concrete endpoint member mode and initial CNI, routing, security, and address-family profile, without modifying user Services or OCCM graphs
- physical listener grouping, fragment identity, cross-namespace inventory, route precedence, partial validity, status, and cleanup
- an Octavia pool mapping that preserves backend groups, weights, health behavior, and invalid backend shares, including the required HTTP actions
- TLS Secret validation, ReferenceGrant revocation, SNI, and cloud certificate publication and recovery

Validate the [proof cases](docs/design/conformance-feasibility.md#phase-4-proof-cases) through API review and model tests before live testing.
Member mode, resource mapping, capability requirements, and certificate ownership changes require accepted ADRs.
A proxy, synthetic error backend, or direct Amphora configuration change would require a separate product decision.
Live proofs require an approved resource scope and cleanup evidence.

### Develop and verify one feature at a time

Phase completion gates do not require all development to run sequentially.
Start independent compiler, reference, and status work after accepting its scoped design, without waiting for every Octavia extension or every Phase 4 live test.
ADR 0005 records the accepted HTTP mapping and the remaining physical API questions.
[ADR 0008](docs/design/adr/0008-http-response-and-certificate-boundaries.md) settles HTTP response ownership, the backend mapping direction, and the certificate publication boundary.
Its development approval does not remove the external implementation dependencies.

Begin with listener and route attachment, deterministic forwarding rules, and backend reference authorization using existing Octavia primitives.
[ADR 0007](docs/design/adr/0007-direct-endpoint-members.md) permits local Endpoint mode implementation while the development network is prepared.
Prove its forwarding path before claiming an environment is verified, and settle Barbican ownership before implementing certificate creation.
Secret validation and reference authorization can be developed independently of certificate publication.
Keep Service groups and their endpoint membership separate in the desired model.
Before choosing a pool layout, verify unequal endpoint counts, overlapping endpoints, weight zero, rounding, health changes, and mixed invalid and empty backends.
If the current API cannot express that model, scope the necessary upstream primitive from the failed proof rather than adding approximate forwarding behavior.
Cross-action ordering and API input limits remain design questions until their proof cases establish the required behavior.
Do not assume that each gap needs a separate Octavia API extension.
The [upstream work list](docs/design/conformance-feasibility.md#upstream-work) separates the existing REJECT-code reviews from additional behavior and conditional extensions.
Review action ordering before dependent HTTP actions, and evaluate weighted selection independently.
Certificate ownership and SNI selection have separate proofs, so a successful certificate upload does not establish the complete HTTPS mapping.

Retain one logical writer per Gateway as concurrency grows.
First measure and tune bounded workers for different Gateway UIDs under one active leader and a shared OpenStack request budget.
Same-Gateway parent and route work remains serialized through the common coordinator.
Active controller sharding is later work requiring a separate ownership and handoff design, not a second writer for the same load balancer.

For each feature:

1. Define the Gateway API behavior, resource identity, dependencies, and verification cases in the scoped design.
2. Implement the controller model, adapter calls, status, and lifecycle together, with focused unit, adapter, and API server tests where needed.
3. Verify actual requests through the Gateway on the selected Octavia build, including input changes, affected traffic, and cleanup.
4. Run applicable upstream tests when their setup dependencies are available, then add combination tests as related features become available.
5. Record remaining API, environment, and conformance gaps before starting work that depends on the result.

Use existing released Octavia APIs whenever they can express the behavior.
For an unreleased extension, keep the dependent integration work in a development branch until the API contract and required checks are settled.
The scoped design must specify how the development build verifies that API and rejects unavailable capabilities before mutation.
Use the normal controller and OpenStack adapter boundaries rather than a second controller or direct Amphora configuration changes.
Validate revisions that depend on unreleased extensions against an isolated OpenStack deployment with pinned Octavia, octavia-lib, and Amphora builds.
A project in a shared cloud does not isolate its Octavia service.
Do not replace that service or its Amphora images for a controller test.

The [incremental E2E plan](docs/testing-openstack-e2e.md#validate-changes-incrementally) defines the initial live baseline and the checks to repeat for a change.
Keep exact build inputs and raw evidence under the existing publication policy, and identify unreleased dependencies in the public result summary.
Development traffic tests can guide upstream reviews but do not establish released compatibility or close the phase gates.

### Connectivity implementation and validation

The implemented behavior follows [ADR 0004](docs/design/adr/0004-network-access-and-recovery.md):

- Allocate and recover owned Floating IPs with revision-conditional reassociation and complete graph validation.
- Support frontend `OctaviaManaged` and `Referenced` security groups and backend `Referenced` and `Unmanaged` modes.
- Validate referenced rules and worker associations without changing them, and retry after operator repairs.
- Provide read-only diagnostics for authentication, capabilities, topology, security prerequisites, quota, and optional Barbican metadata.

The [class reference](docs/reference/class-configuration.md) defines configuration and capability requirements.
The [recovery design](docs/design/architecture.md#failure-and-recovery) defines identity checks and traffic restoration ordering.
Managed backend security remains excluded under ADR 0004 because it would change foreign worker ports.
Any later proposal must define explicit opt-in, conditional preservation of foreign associations, ownership, and restart and uninstall recovery.

The [compatibility matrix](docs/providers/compatibility.md#evidence-matrix) tracks local evidence and outstanding live validation.
Run approved coverage for Floating IP recovery and deletion, referenced security, Node lifecycle, topology isolation, and fault recovery.
Record IP family, Amphora topology, and kube-proxy or replacement behavior rather than assuming portability.
The [E2E guide](docs/testing-openstack-e2e.md) describes optional scenarios and the recurring Cluster and Local profiles.
Activating scheduled validation still requires an approved dedicated environment and an immutable controller image.

### Phase 4 exit criteria

- Every required Core behavior has a reviewed mapping and a corresponding verification case.
  No unresolved public API blocker is treated as supported or deferred out of Core.
- ADRs cover the selected Service forwarding path, listener and route mapping, backend behavior, capability checks, and certificate lifecycle before their implementation.
- Any required Octavia extensions are available in a named release and have focused evidence for the selected Amphora environment.
  A proposal, development branch, or capability probe alone does not close this gate.
- Network selection never chooses arbitrarily and does not mutate OpenStack when resolution is ambiguous.
- The controller safely recovers from Floating IP detachment and resumes after the operator repairs referenced security rules.
  It does not create or repair security rules in this phase.
- Frontend `OctaviaManaged` and `Referenced` modes and backend `Referenced` and `Unmanaged` modes have documented results from an OpenStack environment.
- Keep managed backend security outside this phase under ADR 0004.
  The operator remains responsible for referenced groups, source rules, and worker associations.
- No network, subnet, router, CAPO resource, or OCCM resource is adopted or deleted.
- The recurring environment job exercises both claimed NodePort traffic policies, endpoint changes, and leak detection without an unbounded burst of Kubernetes or OpenStack API calls.

## Phase 5 - Complete GATEWAY-HTTP conformance

**Status:** In progress, with the [logical HTTP model](docs/design/architecture.md#logical-http-model), HTTP listener mapping, per-Gateway Route bindings, and opt-in IPv4 Endpoint mode implemented locally.
The controller supports multiple valid HTTP listeners, multiple parent Gateways, namespace-based attachment, and authorized Service references across namespaces.
It retains one selected Route per Gateway and one rule per Route until the required error responses and action ordering are available.
The expanded mapping and Endpoint mode still need live traffic verification.

**Milestone:** `v0.5.0`

### Development scope

Complete the pinned GATEWAY-HTTP Core profile, including Gateway, HTTPRoute, ReferenceGrant, and HTTPS termination, in one documented IPv4 Amphora environment.
Use the existing Endpoint mode for the required Service inputs and Kubernetes TLS Secrets as the certificate source.
Preserve the existing NodePort contract without requiring a second conformance environment for this milestone.
Additional Extended features, network profiles, and policy APIs are separate follow-up work.
Every feature that the controller does declare still needs its full conformance coverage.

Accept each unresolved physical mapping from [ADR 0005](docs/design/adr/0005-core-resource-mapping.md) before implementing it.
This does not require unrelated Phase 4 work to finish first.
The three directions in ADR 0008 are approved for development and do not need to be chosen again.
Reuse the logical model, input collection, and reference watches already implemented under ADRs 0006 and 0007.
The logical compiler includes Core request header and redirect filters and validates supplied TLS Secrets.
The HTTP lowerer and adapter cover multiple listeners, Routes, and rules in local tests, while runtime activation of concurrent Routes and rules still requires the error handling below.

### Remaining work

Finish work that uses existing APIs through local implementation and live validation without waiting for unrelated upstream extensions.
Track external dependencies separately, including client libraries as well as OpenStack services.
Completing the independent work does not close the full Core milestone.

HTTP listener grouping, ordinary forwarding, per-Gateway Route bindings, cross-namespace inventory, reference watches, and listener partial validity already have local coverage.
The HTTP graph source lowers the admitted Routes together using shared backend and Node inputs.
Concurrent Routes and rules remain disabled because their required failure behavior is not representable yet.
Do not count the implemented forwarding model as unfinished local work or remove that runtime restriction without its prerequisite.

#### Local implementation

The independent local implementation scope is complete.
Its live checks and external dependencies remain separate below.

- [x] Implement the scoped fixed-hostname redirect mapping under ADR 0005.
  Local tests cover listener-derived origins, 301 and 302, pool-free lifecycle, forwarding transitions, restart, identity preservation, and no-op reconciliation.
  The controller requires API version 2.9 or later, and the `httpRedirect` E2E scenario is ready for live validation.
- [x] Prove L7 key and value length boundaries and predicate-count limits using the actual shared translation.
  The [feasibility assessment](docs/design/conformance-feasibility.md#l7-representation-limits) records valid Gateway API inputs outside the current mapping.
  Both controller admission and the adapter enforce the translated limits.
- [x] Prepare reusable redirect E2E coverage and [operator procedures](docs/testing-openstack-e2e.md#operator-driven-validation) for the remaining lifecycle and recovery cases.
  Node lifecycle, topology isolation, broader faults, and bundle transitions use those procedures rather than a new automatic fault framework.
  Procedure preparation is complete, but the checks remain unrun until their environment and resource scope are approved.

#### External dependencies

The [feasibility assessment](docs/design/conformance-feasibility.md#upstream-work) records the API evidence and proposed upstream work.
Each row includes controller integration that remains after the dependency is available.
Neither a logical model nor a rejection test completes that integration.

| Feature | Missing dependency | Remaining controller work |
| --- | --- | --- |
| HTTP responses and general Route precedence | Select a winning match independently of its action and express unmatched 404 and rule-specific 500 responses. The REJECT-code proposal alone is insufficient. | Implement the response graph under ADR 0008, safe action transitions, concurrent Routes and rules, rule partial validity, and the required error response after Service grant revocation. |
| RequestHeaderModifier | Route-scoped header add, set, and remove operations. | Lower validated filters, reconcile their configuration, and preserve match-before-transformation ordering. |
| RequestRedirect without a replacement hostname | Redirect operations that retain request fields that the filter does not replace. | Connect the logical redirect to the API and verify it with forwarding and error actions. Fixed-hostname mapping is tracked separately above. |
| Weighted Service backends | Selection that preserves forwarding and error shares, including empty and invalid groups. The evaluated single-pool normalization is excluded by ADR 0008. | Map backend groups, preserve weight zero and invalid shares, and reconcile endpoint and health changes without altering unrelated groups. |
| Managed Secret-based HTTPS | A maintained Go PKCS12 codec that can write and verify complete ownership attributes, detect duplicate markers, and bound decoding work. This is not an established requirement for a Barbican server extension. | Implement durable revision intent, publication and discovery, lost-response recovery, listener references, rotation, grant revocation, and cleanup under ADR 0008. |

Use the [pinned specification's precision allowance](https://github.com/kubernetes-sigs/gateway-api/blob/v1.6.1/apis/v1/shared_types.go#L300) for weighted distribution and a documented test tolerance.
The backend proof must include unequal endpoint counts, overlapping endpoints, empty groups, and health changes.
Certificate lifecycle code belongs in this repository, but the complete feature cannot be counted as independent of the codec dependency.
Basic TLS termination and Barbican storage already exist.
Treat atomic initial Barbican metadata as an alternative only if payload ownership proves insufficient.
SNI hostname-to-certificate selection remains a mapping proof below, not a confirmed requirement for a new API.
The completed L7 boundary proofs also leave a full Core mapping gap for long paths, header values, and escaped hostnames.
An alternative representation or an upstream limit change still needs a scoped design, so the local proof does not mark those inputs as supported.

#### Live validation

The [compatibility record](docs/providers/compatibility.md) distinguishes earlier development results from evidence for the revision under test.
Local and Cluster member transitions, Floating IP recovery and replacement, referenced security checks, restarts, and cleanup have previous live results.
Repeat affected checks when the implementation, dependencies, or environment changes rather than treating every earlier run as missing.

- [ ] Run `httpRouting` for shared-port HTTP listeners, multiple parents, hostname and path matches, exact headers, listener isolation, cross-namespace forwarding, and reference changes.
  Verify listener conditions, `attachedRoutes`, observed generations, replacement, and deletion within the current one-Route and one-rule limit.
  Grant revocation checks can establish that unauthorized forwarding stops, but cannot establish the missing HTTP 500 behavior.
- [ ] Run `httpRedirect` to verify 301 and 302 responses, `Location`, retained path and query, updates, and deletion.
  Keep these results separate from general precedence between redirect and forwarding actions.
- [ ] Run `endpointBackends` for ClusterIP, headless, and manually managed EndpointSlice backends in one approved IPv4 environment.
  Verify forward and return routing, resolved ports, endpoint replacement, draining, and cleanup under ADR 0007.
- [ ] Run the remaining Phase 4 lifecycle, isolation, and fault checks once the approved environment and fault mechanisms are available.
  Enable recurring Cluster and Local runs and leak checks in an approved dedicated environment using an immutable controller image.
- [ ] Prove hostname-to-certificate selection against existing Octavia APIs with overlapping SANs and exact and wildcard listeners sharing a port.
  Propose an SNI API extension only if the existing mapping fails the required cases.
  This experiment does not require enabling controller-managed certificate publication.
- [ ] After resolving the codec dependency and implementing certificate lifecycle, verify Barbican discovery and recovery, real TLS traffic, rotation, reference revocation, restart, and cleanup.
  Record interruption limits and verify that unrelated listener traffic remains correct.
- [ ] Use the existing conformance runner for diagnostics that the implemented profile can exercise.
  Resolve missing suite setup requirements without weakening fixtures or advertising unverified features.
  Run all Core tests and all declared Extended tests after the external dependencies and their controller integration are complete.
  Retain the unmodified report and reproducible configuration.

Close each local implementation item only with its applicable offline checks, and close its live item only with traffic and lifecycle evidence for the tested revision.
Keep external blockers open explicitly while completing the independent work.

### Optional follow-up work

The following items do not block Phase 5 unless they are explicitly added to the release scope:

- Requested VIP addresses through `Gateway.spec.addresses`.
  Define subnet validation and the interaction with the class Floating IP allocation policy before adding this Extended feature.
- OpenStackBackendPolicy for Service health monitor settings.
  Use the Direct Policy Attachment direction in ADR 0006 only after a concrete use case and API review settle whole-Service and port-specific conflicts.
  Policy inheritance, field merging, session persistence, and additional pool controls remain separate proposals.
- References to operator-managed Barbican certificates.
  Define authorization and project scope without changing the external certificate or its ACL.
  This optional input cannot replace Kubernetes Secret support for Core HTTPS.
- Other Extended HTTP behavior, including method and query matching, response or backendRef header modification, URLRewrite, mirroring, retries, timeouts, and `GatewayHTTPListenerIsolation`.
  Each additional claim requires its own complete conformance results.

### Phase 5 exit criteria

- The pinned GATEWAY-HTTP profile passes all Core tests and all tests for declared Extended features using the supported controller configuration.
  No required test is skipped, and fixture changes do not remove or weaken behavior under test.
- The full upstream setup works with the required Service inputs and namespace relationships.
- Multiple HTTP and terminated HTTPS listeners and routes share one Gateway without ownership conflicts or unstable policy order.
- Route precedence and PathPrefix matching by complete path elements pass unit tests, conformance tests, and tests in OpenStack.
- Cross-namespace Service and Secret access is granted and revoked exactly as Gateway API specifies.
- Certificate creation, rotation, restart recovery, and deletion leave no orphaned Barbican resources.
- Every reported `supportedFeatures` entry has a matching pinned conformance result.
- The suite produces an unmodified successful profile report with reproducible instructions and an immutable implementation version.
- The final run uses the named released Octavia dependencies required by Phase 4.
  Results from development patches remain integration evidence and must be revalidated on those releases.
  This is a project release gate, separate from upstream implementation-list eligibility.
- Any unresolved Core API limitation keeps this phase incomplete.
  Publish the blocker and diagnostic evidence without weakening the completion condition.
- Experimental backend policies or additional member modes, if shipped, have a separate contract and evidence.

### Upstream implementation listing

During Phase 5 development, consider a Partially Conformant listing only while upstream accepts that status and an immutable evaluation release can produce an eligible profile report.
This is a temporary option because upstream plans to remove partial conformance in Gateway API v1.8.
The required setup must succeed in the reusable report runner first.
The current adapted single-test diagnostic is not a submission artifact.
Recheck the upstream version window, skip limits, feature declaration requirements, and implementation-list generator at submission time.
The [conformance publication guide](docs/testing-conformance.md#publish-results) records those requirements.
An early listing does not close Phase 4 or Phase 5 and does not claim production readiness.

After the full Phase 5 gate passes, submit the successful report and implementation metadata for a Conformant listing without waiting for Phase 6 operational maturity.
Upstream review remains an external process, and the stable release still requires the accepted listing.

## Phase 6 - Production candidate and community evidence

**Status:** Later

**Milestone:** `v1.0.0-beta.1`

Phase 6 validates installation, operation, troubleshooting, upgrades, and removal outside the original development environment.

### Repeatable test environments

- Run scheduled E2E in at least two independently operated Amphora clouds with documented version and network differences.
- Cover the required Service inputs in every conformance environment.
  Test each member mode where that mode is claimed.
- Include paths with and without a Floating IP and an HTTPS environment with Barbican enabled.
- Exercise controller restart, leader change, credential rotation, Octavia failure, version upgrade, rollback, finalization, and leak detection.
- Publish measured scale results and behavior under bursts of EndpointSlice updates, including OpenStack API call budgets.
- Measure concurrent Gateway updates and leader handoff before raising worker limits.
  Consider active controller sharding only if a measured bottleneck remains, with disjoint graph ownership, complete dependency watches, safe handoff, and an aggregate project request budget.
- Publish Gateway creation and route update latency, Amphora instance and quota cost per Gateway topology, and the conditions that make direct Amphora a better fit than an Octavia L4 load balancer in front of an in-cluster proxy.

### Operations and security

- Publish metrics with bounded label values, alert guidance, dashboards, and useful Events.
- Keep controller control-plane metrics separate from traffic metrics exposed by Octavia or Amphora.
  Document which system is the source for each alert.
- Harden and validate the Phase 2 guidance for troubleshooting, recovery from blocked finalization, ownership audits, and checks before uninstalling.
- Document the minimum required Keystone roles for Octavia, Neutron, and Barbican, along with credential rotation and revocation.
- Complete a threat model, Kubernetes RBAC review, tests that secrets are redacted, and dependency and container vulnerability scanning.
- Test backup, restore, storage version migration, and rollback for every project CRD.

### Releases and installation

- Publish a versioned controller image for each supported architecture and an OCI Helm chart in addition to Kustomize manifests.
- Produce reproducible artifacts with checksums, SBOMs, provenance, and signatures under a documented identity and promotion policy.
- Test clean install, upgrade between supported minor versions, rollback, and safe uninstall from the exact release artifacts.
- Publish an Amphora compatibility matrix, limitations, support window, and upgrade notes for each release.

### Community evidence

- Maintain contributor, governance, reviewer, release, support, and security documentation with roles that reflect actual project responsibility.
- Keep design decisions and compatibility reports public.
  Maintain a reliable development setup and publish focused `good first issue` and `help wanted` tasks.
- Collect feedback and publishable upgrade evidence from at least two external adopters.
- Develop at least two release-capable maintainers from different organizations.
  Record independent review of real pull requests and design decisions, and make release and security response possible when one maintainer is unavailable.
- Maintain the Phase 5 upstream submission and refresh its report, reproduction instructions, and implementation metadata for eligible supported Gateway API releases.
  A Partially Conformant listing does not satisfy the project target or release gate.

An eventual Kubernetes SIG or OpenInfra home is a community decision, not an engineering milestone this repository can promise.
Consider that step only after the project has neutral governance, maintainers from more than one organization, adopter evidence, and sustained upstream participation.

### Phase 6 exit criteria

- Scheduled E2E and upgrade tests pass in two independent Amphora environments.
- Tests at the published scale limits and API budgets handle the measured endpoint churn without leaks or a burst of OpenStack API calls.
- Common failures are diagnosable without database access or private cloud knowledge.
- Release images and charts are reproducible, signed, scanned, and documented.
- All Core and declared Extended tests pass against the release artifacts, and an eligible, unmodified successful conformance report is published.
- No unresolved critical lifecycle or security defect blocks the release candidate.

## Phase 7 - Stable release

**Status:** Later

**Milestone:** `v1.0.0`

Stable means the supported contract can be operated and upgraded without depending on repository internals or maintainer intervention.

The stable milestone requires a Conformant upstream implementation listing and a successful report for the supported release configuration.
A documented development subset may be released earlier, but it does not satisfy the stable milestone.

The stable release requires all of the following:

- The class configuration API is at least `v1beta1`, with tested conversion, storage, defaulting, compatibility, and deprecation rules.
- Any experimental backend policy remains clearly versioned.
  A stable controller release does not make an experimental policy stable.
- At least two external adopters have completed an upgrade between supported minor versions and provided publishable evidence.
- At least two release-capable maintainers from different organizations have a record of independent review, and the release and security procedures do not depend on one person.
- The supported Kubernetes, Gateway API, OpenStack, Octavia, and CNI version policies and the release support window are public.
- The upstream conformance report and entry in the implementation list match the features the controller actually advertises.
- Scale limits, known limitations, troubleshooting, security and vulnerability response, and deprecation processes are public.
- Install, upgrade, rollback, credential rotation, and uninstall are reproducible using released artifacts.

Maintain full GATEWAY-HTTP Core conformance and pass all declared Extended features for each claimed Gateway API version.
If Amphora cannot express a required semantic safely, keep the milestone open until a supported solution is available.

## Deferred or out of scope

The following do not belong to the core roadmap unless a later proposal with supporting evidence changes the product contract:

- OVN or any non-Amphora Octavia provider
- Services of type `LoadBalancer`, Ingress, or migration of OCCM resources
- adoption of existing load balancers, Floating IPs, certificates, security groups, or other cloud resources
- creation or ownership of tenant networks, subnets, routers, and routes
- Traefik, Envoy, or another in-cluster proxy data plane
- TCPRoute, UDPRoute, TLSRoute, GRPCRoute, ListenerSet, GAMMA, service mesh, and multi-cluster Gateway
- managing several OpenStack projects or credential scopes from one controller deployment
- arbitrary annotations or extension fields that bypass a reviewed API
- HTTP transformation or traffic behavior that the public Octavia API cannot represent with Gateway API semantics

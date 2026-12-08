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

Phase 3 delivered the graph writer, frozen class bindings, indexed dependency watches, and worker selection.
The remaining [validation and release gates](#phase-3-validation-and-release-gates) cover recovery, topology isolation, concurrency measurements, and outside testing.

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

- Repeat the [failure recovery checks](docs/providers/compatibility.md#evidence-matrix) on release artifacts and complete the outstanding operator-driven tests.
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

[ADR 0005](docs/design/adr/0005-core-resource-mapping.md) accepts the current HTTP listener mapping and per-Gateway Route bindings.
[ADR 0006](docs/design/adr/0006-core-model-boundaries.md) defines the backend groups, concurrency boundaries, and direct policy scope.
[ADR 0007](docs/design/adr/0007-direct-endpoint-members.md) defines opt-in IPv4 Endpoint forwarding on an operator-provided network.
[ADR 0008](docs/design/adr/0008-http-response-and-certificate-boundaries.md) defines ownership of HTTP error responses and the conditions for publishing a Kubernetes TLS Secret to Barbican.

The [feasibility assessment](docs/design/conformance-feasibility.md#phase-4-proof-cases) tracks the remaining mappings and the tests that would settle them.
These include precedence across HTTP actions, the required error responses, header modification, redirects that retain the request hostname, weighted backend selection, L7 input limits, and HTTPS certificate selection and recovery.
Keep a mapping open until the public API can express the required traffic behavior and preserve resource ownership.

### Develop and verify one feature at a time

1. Record the behavior, ownership, and verification cases in the relevant ADR.
2. Implement the model, adapter calls, status, and cleanup together.
3. Verify traffic through the Gateway, status after input changes, and the final ownership audit in an approved environment.
4. Run applicable upstream diagnostics and test interactions with existing features.

Work on independent features can proceed while an Octavia change is under review.
For a feature that needs an unreleased API, pin the service, library, and Amphora builds in an isolated deployment and check capabilities before mutation.
A shared cloud project cannot isolate changes to the Octavia service or its Amphora images.
The [incremental E2E plan](docs/testing-openstack-e2e.md#validate-changes-incrementally) describes which checks to repeat after each change.
Revalidate against the released dependencies before claiming compatibility.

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

**Status:** In development for one selected HTTPRoute per Gateway, including IPv4 Endpoint forwarding and fixed-hostname redirects.
The remaining Core work depends on the APIs and live checks below.

**Milestone:** `v0.5.0`

### Development scope

Complete the pinned GATEWAY-HTTP Core profile, including Gateway, HTTPRoute, ReferenceGrant, and HTTPS termination, in one documented IPv4 Amphora environment.
Use the existing Endpoint mode for the required Service inputs and Kubernetes TLS Secrets as the certificate source.
Preserve the existing NodePort contract without requiring a second conformance environment for this milestone.
Additional Extended features, network profiles, and policy APIs are separate follow-up work.
Every feature that the controller does declare still needs its full conformance coverage.

### Remaining work

#### Local implementation

The [logical HTTP model](docs/design/architecture.md#logical-http-model), per-Gateway Route bindings, listener grouping and partial validity, reference watches, and IPv4 Endpoint members are in place.
The controller identifies certificate revisions from the Secret UID and certificate chain.
An HTTPRoute can now use multiple fixed-hostname redirect rules on the same listener.
For a forwarding rule with one positive-weight backend, zero-weight references affect reference status but receive no traffic.
Forwarding across multiple rules or Routes still depends on the error handling and precedence below.
Both admission and the adapter enforce the translated [L7 input limits](docs/design/conformance-feasibility.md#l7-representation-limits).

#### External dependencies

The [feasibility assessment](docs/design/conformance-feasibility.md#upstream-work) records the API evidence and proposed upstream work.
Each row includes controller integration that remains after the dependency is available.
Neither a logical model nor a rejection test completes that integration.

| Feature | Missing dependency | Remaining controller work |
| --- | --- | --- |
| HTTP responses and general Route precedence | Select a winning match independently of its action and express unmatched 404 and rule-specific 500 responses. The REJECT-code proposal alone is insufficient. | Implement the response graph under ADR 0008, safe action transitions, concurrent Routes and rules, rule partial validity, and the required error response after Service grant revocation. |
| RequestHeaderModifier | Route-scoped header add, set, and remove operations. | Lower validated filters, reconcile their configuration, and preserve match-before-transformation ordering. |
| RequestRedirect without a replacement hostname | Redirect operations that retain request fields that the filter does not replace. | Connect the logical redirect to the API and verify it with forwarding and error actions. |
| Weighted Service backends | Selection that preserves forwarding and error shares, including empty and invalid groups. The evaluated single-pool normalization is excluded by ADR 0008. | Map backend groups, preserve weight zero and invalid shares, and reconcile endpoint and health changes without altering unrelated groups. |
| Managed Secret-based HTTPS | A maintained Go PKCS12 codec that can write and verify complete ownership attributes, detect duplicate markers, and bound decoding work. This is not an established requirement for a Barbican server extension. | Implement durable revision intent, publication and discovery, lost-response recovery, listener references, rotation, grant revocation, and cleanup under ADR 0008. |

Use the [pinned specification's precision allowance](https://github.com/kubernetes-sigs/gateway-api/blob/v1.6.1/apis/v1/shared_types.go#L300) for weighted distribution and a documented test tolerance.
The backend proof must include unequal endpoint counts, overlapping endpoints, empty groups, and health changes.
Certificate lifecycle code belongs in this repository, but the complete feature cannot be counted as independent of the codec dependency.
Basic TLS termination and Barbican storage already exist.
Treat atomic initial Barbican metadata as an alternative only if payload ownership proves insufficient.
The default and SNI references tested on Amphora could not select distinct certificates for exact and wildcard hostnames when their SANs overlapped.
The completed L7 boundary proofs also leave a full Core mapping gap for long paths, header values, and escaped hostnames.
An alternative representation or an upstream limit change still needs a scoped design, so the local proof does not mark those inputs as supported.

#### Live validation

The [compatibility record](docs/providers/compatibility.md#evidence-matrix) lists completed traffic and recovery checks.
Repeat affected scenarios when the controller, cloud dependencies, or network path changes.

- [x] Verify both parents of a single HTTPRoute, traffic through each VIP, and independent cleanup when one parent is removed.
- [x] Verify Pod replacement, controller restart, and HTTP listener replacement on the same Endpoint graph.
  Check that a named Service target port reaches each Pod when the port numbers differ.
- [x] Verify actual Node readiness loss, recovery, and worker replacement with Local NodePort members.
- [x] Verify that changing a Route and deleting its Gateway on one VIP network preserves traffic and resource IDs for a Gateway on another network.
- [x] Verify detection and recovery when a referenced NodePort rule or worker security group association is missing.
- [x] Verify that after an injected HTTP 429 the controller honors `Retry-After` for both Octavia reads and the next load balancer create.
- [x] Verify recovery from a client timeout and a lost load balancer create response, and finalization after a blocked delete.
  Confirm the VIP serves traffic again after the controller re-enables its listener or load balancer.
- [x] Verify that a Gateway reports an injected Floating IP quota error and resumes allocation and forwarding after it clears.
- [x] Recover the same Floating IP after losing its successful create response and verify traffic and cleanup without a second allocation.
- [ ] Verify a real project quota refusal, a failed Octavia resource, and an Octavia service outage through the [operator-driven checks](docs/testing-openstack-e2e.md#operator-driven-validation).
- [ ] Enable recurring Cluster and Local runs with leak checks using an immutable controller image.
- [x] Test the existing Octavia certificate references with overlapping SANs and exact and wildcard hostnames on one port.
- [ ] Design and verify a mapping that preserves each listener's certificate, including after rotation or removal.
- [ ] After resolving the codec dependency and implementing certificate lifecycle, verify Barbican discovery and recovery, real TLS traffic, rotation, reference revocation, restart, and cleanup.
  Record interruption limits and verify that unrelated listener traffic remains correct.
- [ ] Use the existing conformance runner for diagnostics that the implemented profile can exercise.
  Resolve missing suite setup requirements without weakening fixtures or advertising unverified features.
  Run all Core tests and all declared Extended tests after the external dependencies and their controller integration are complete.
  Retain the unmodified report and reproducible configuration.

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
Adapted HTTP diagnostics do not produce an eligible profile report.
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

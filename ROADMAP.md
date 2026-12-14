# Roadmap

The project is pre-alpha and targets a Conformant upstream listing for GATEWAY-HTTP.
The controller uses Gateway API v1.6.1 Standard Channel.
The planned development checks on a shared OpenStack project are complete for the current HTTP implementation.
Phase 4 still needs isolated cloud validation, and Phase 5 still needs upstream APIs, controller integration, and a passing profile report.
The [compatibility record](docs/providers/compatibility.md) describes what has been tested.

## Product contract

The controller provisions Octavia Amphora resources directly for HTTP traffic.
Terminated HTTPS is a Phase 5 goal.
One Gateway owns one load balancer and its dependent graph.
One deployment uses one OpenStack cloud, region, authenticated project, and credential scope.
The controller does not adopt existing resources, modify OCCM graphs, or manage tenant network topology.
Unsupported behavior is rejected through standard Gateway API status.
The [architecture](docs/design/architecture.md) defines the ownership and reconciliation rules that every phase must preserve.

## Phase overview

| Phase | Status | Outcome | Exit gate |
| --- | --- | --- | --- |
| 0: Feasibility (`phase-0-initialize`) | Historical | Establish Octavia and Neutron primitives and the OCCM ownership boundary | Retain the capability probe for environment discovery |
| 1: HTTP slice (`v0.1.0`) | Development-tested | First HTTP/NodePort path, immutable identities, finalizers and status | Publish reviewed release evidence before claiming compatibility |
| 2: Reconciliation (`v0.2.0`) | Development milestone complete | Bounded asynchronous reconciliation, drift observation, resumable finalization, indexed watches, and the ownership audit | Baseline OpenStack E2E passed |
| 3: Class API (`v0.3.0`) | Implemented | [Shared graph writer](docs/design/adr/0001-gateway-graph-writer.md), [frozen class bindings and worker selection](docs/design/adr/0002-class-configuration.md), and [project identity](docs/design/adr/0003-project-organization.md) | Release validation and outside testing |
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

## Phase 3 validation and release gates

Local tests cover frozen bindings, separate class topologies, worker eligibility, ownership conflicts, event bursts, and one mutation per graph pass.
Release archives include the matching CRD, RBAC, Kustomize resources, and examples.
The remaining work is:

- Repeat the [failure recovery checks](docs/providers/compatibility.md#evidence-matrix) on release artifacts and complete the outstanding operator-driven tests.
- Keep the Core gap analysis and diagnostic scope current as implementation changes.
- Measure rate limiter wait, Octavia pending duration, and convergence before increasing concurrency.
- Publish an immutable pre-alpha image for evaluation.
- Configure scheduled E2E and leak checks in an approved dedicated environment.

## Phase 4 - Core design, network, address, and security automation

**Milestone:** `v0.4.0`

The basic connectivity features and their shared-project development checks are complete.
[ADR 0004](docs/design/adr/0004-network-access-and-recovery.md) defines Floating IP recovery, read-only diagnostics, and the supported frontend and backend security modes.
The operator owns worker port security groups and their rules.
The remaining Core mappings and their [Octavia API dependencies](docs/design/adr/0005-core-resource-mapping.md#octavia-api-dependencies) must preserve both traffic behavior and resource ownership.

### Develop and verify one feature at a time

1. Record the behavior, ownership, and verification cases in the relevant ADR.
2. Implement the model, adapter calls, status, and cleanup together.
3. Verify traffic through the Gateway, status after input changes, and the final ownership audit in an approved environment.
4. Run applicable upstream diagnostics and test interactions with existing features.

Pin development builds of Octavia, octavia-lib, and Amphora in an isolated deployment when testing an unreleased API.
Repeat the affected checks on the released dependencies before claiming compatibility.

### Connectivity implementation and validation

The [compatibility record](docs/providers/compatibility.md#evidence-matrix) covers the completed Floating IP, backend security, worker lifecycle, topology isolation, and fault recovery checks.
The following checks still require a dedicated environment:

- Use an empty project with operator-controlled quotas to verify a real quota refusal and recovery.
- Run the Cluster and Local profiles on an immutable controller image and audit for leaks after each run.
- Verify frontend `Referenced` security groups with Octavia API 2.29 or later.
- Induce a failed load balancer and an Octavia service outage on an operator-controlled deployment.

A separate project on the same cloud can isolate quota changes, but still shares the Octavia service and its API version.
Follow the [operator procedures](docs/testing-openstack-e2e.md#operator-driven-validation) for these tests.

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

**Milestone:** `v0.5.0`

The current controller supports one selected HTTPRoute per Gateway.
Development builds cover the [HTTP and Endpoint features](README.md#current-implementation), including 1,024-character path replacement and status updates for denied Route attachments.
The [compatibility record](docs/providers/compatibility.md#evidence-matrix) tracks traffic and cleanup results.

The conformance target is the pinned GATEWAY-HTTP profile in one documented IPv4 Amphora environment.
Use Endpoint mode for the upstream Service inputs and Kubernetes TLS Secrets for certificates.
Keep the existing NodePort contract without requiring a second conformance environment for this milestone.

### External dependencies and controller integration

[ADR 0005](docs/design/adr/0005-core-resource-mapping.md#octavia-api-dependencies) records the Octavia limits behind these implementation tasks.

| Feature | Missing dependency | Remaining controller work |
| --- | --- | --- |
| HTTP responses and general Route precedence | Select a winning match independently of its action and express unmatched 404 and rule-specific 500 responses. The REJECT-code proposal alone is insufficient. | Implement the response graph under ADR 0008, safe action transitions, concurrent Routes and rules, rule partial validity, and the required error response after Service grant revocation. |
| RequestHeaderModifier | Route-scoped header add, set, and remove operations. | Lower validated filters, reconcile their configuration, and preserve match-before-transformation ordering. |
| RequestRedirect without a replacement hostname | Redirect operations that retain request fields that the filter does not replace. | Connect the logical redirect to the API and verify it with forwarding and error actions. |
| L7 match and redirect limits | The current API limits rule keys and values and redirect prefixes. Amphora's header fetch splits comma-separated values. | Map a complete header value and request hostname without combining matches from different values. Cover long header names, escaped hostnames, and fixed redirect targets whose URL exceeds the API limit. |
| Weighted Service backends | Selection that preserves forwarding and error shares, including empty and invalid groups. The evaluated single-pool normalization is excluded by ADR 0008. | Map backend groups, preserve weight zero and invalid shares, and reconcile endpoint and health changes without altering unrelated groups. |
| Managed Secret-based HTTPS | A maintained Go PKCS12 codec that can write and verify complete ownership attributes, detect duplicate markers, and bound decoding work. This is not an established requirement for a Barbican server extension. | Implement durable revision intent, publication and discovery, lost-response recovery, listener references, rotation, grant revocation, and cleanup under ADR 0008. |
| HTTPS listeners with overlapping certificate SANs | Octavia's default and SNI certificate references alone cannot bind an exact or wildcard listener hostname to a specific certificate in the tested Amphora configuration. | Connect the logical hostname and Secret revision to a verified selection mechanism, including rotation and removal on a shared port. |

Use the [Gateway API precision allowance](https://github.com/kubernetes-sigs/gateway-api/blob/v1.6.1/apis/v1/shared_types.go#L300) to set the tolerance for weighted traffic tests.
Include unequal endpoint counts, overlapping endpoints, empty groups, and health changes.
[ADR 0008](docs/design/adr/0008-http-response-and-certificate-boundaries.md#certificate-publication) explains why the certificate design uses payload ownership and when Barbican changes would be necessary.

### Live validation

After the dependencies above are available, verify the changed controller behavior through a real VIP.
For HTTPS, verify certificate selection for overlapping hostnames, rotation, grant revocation, restart recovery, and deletion without disrupting unrelated listeners.
For HTTP, verify action precedence, response codes, and the traffic and error shares required for weighted backends.

Run the [unmodified conformance suite](docs/testing-conformance.md#run-the-pinned-suite) on an approved dedicated cluster and OpenStack project.
Retain the suite-generated report and the configuration needed to reproduce it.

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

Submit the successful profile report and implementation metadata after the Phase 5 gate passes.
An eligible partial report may support an earlier listing while upstream accepts partial results.
It does not close this milestone.
Check the [publication guidance](docs/testing-conformance.md#publish-results) before submitting.

## Phase 6 - Production candidate and community evidence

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

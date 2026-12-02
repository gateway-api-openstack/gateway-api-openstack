# Amphora compatibility evidence

Amphora is the only provider accepted by the controller.
No controller release has a supported environment profile or Gateway API conformance report yet.
The [roadmap](../../ROADMAP.md) defines the evidence required for `probed`, `verified`, `supported`, and `conformant` claims.

## Development validation

Development runs have exercised HTTP traffic through a private VIP, Local and Cluster NodePort backends, restart recovery, frozen class settings, sequential classes, two-worker member transitions, and finalization with empty ownership audits.
Additional runs covered Floating IP detachment and recovery, external deletion and replacement, and traffic with referenced security groups.
A separate adapted `HTTPRouteSimpleSameNamespace` diagnostic also passed.
These results apply to their recorded source revisions and test harnesses.
They do not validate later changes or establish release compatibility.
Detailed run records remain private under the [test evidence policy](../../CONTRIBUTING.md#test-evidence-and-publication).

The table distinguishes this development evidence from validation still needed for a support claim.
Unit tests, adapter tests, and envtest complement live runs but do not establish real cloud behavior.

## Evidence matrix

| Capability | Available evidence | Remaining live validation |
| --- | --- | --- |
| Load balancer, listener, and L7 lifecycle | Development E2E covers creation, HTTP traffic, converged no-op observation, restarts, and deletion. Adapter tests cover administrative state repair and recreation. | External drift, partial creation, and recovery after cloud failures. |
| Multiple HTTP listeners and parents | Local tests cover physical listener grouping, hostname and match alternatives, exact headers, listener replacement, and unchanged sibling resources. Controller and API server tests cover per-Gateway bindings, optimistic conflicts, parent removal, rejected listener isolation, status, and cleanup indexes. The E2E runner includes shared-port and same-Gateway parent scenarios. | All traffic and lifecycle checks for the expanded mapping. Earlier single-listener E2E results do not cover this implementation. |
| Fixed-hostname redirects | Local tests cover listener-derived origins, 301 and 302, pool-free ownership, forwarding transitions, restart, no-op reconciliation, and cleanup. The opt-in `httpRedirect` scenario is prepared. | Actual `Location`, path and query preservation, action changes, and cleanup on Octavia API version 2.9 or later. General mixed-action precedence remains unsupported. |
| NodePort members and health monitors | Development E2E covers Local member removal and restoration and Cluster backend Pod transitions with both worker member IDs preserved. Local tests cover selected ports, IP families, Node lifecycle, and event bursts. | Actual Node readiness and replacement, affected regression profiles, and release leak checks. Pod scaling does not establish Node lifecycle behavior. |
| Direct endpoint members | Unit, adapter, and API server tests cover the opt-in IPv4 mode, frozen settings, endpoint resolution, draining, empty membership, and incremental updates. | All traffic validation, including forward and return routing, CNI and security behavior, endpoint replacement, draining, and cleanup. No environment is verified. |
| Backend groups and reference changes | Local tests cover shared input reads, distinct backend weights and errors, all-namespace inventory, Service authorization, dependency revalidation, and reference events. Envtest covers cache reindexing after backend and parent changes. | Cross-namespace forwarding and grant transitions need traffic evidence. Weighted backend traffic still needs a physical mapping. |
| Floating IP allocation and recovery | Development E2E covers allocation, detach recovery, external deletion and replacement, restored traffic, and cleanup. Adapter tests also cover quota recovery, lost responses, and ownership checks. | Quota failure and recovery, lost responses in the deployed path, and affected regression checks for the revision under test. |
| Referenced security groups | Development E2E covers prerequisite checks and traffic with existing referenced groups. Schema, controller, envtest, and adapter tests cover frozen group IDs, exact worker ports, and recovery after external rule repair. | Recovery after operator rule repair and release evidence for the claimed frontend and backend modes. |
| Environment diagnostics | Fake API tests enforce read-only requests and redacted output. | Real endpoint permissions, quota visibility, and optional Barbican metadata access. |
| Class configuration | Development E2E covers frozen settings and sequential classes on the same topology. Envtest covers separate topologies using a fake provider. | Simultaneous Gateways using different class topologies. |
| Failure recovery | Development E2E covers leader replacement and controller restart. Local tests cover classified errors and finalizer retention. | Timeout, quota, rate limiting, Octavia failure, external deletion, and blocked finalization. |
| Gateway API bundle handling | Unit tests cover version mismatches and cleanup. Envtest uses the pinned Standard Channel bundle. | Bundle upgrades and recovery in a deployed cluster. |
| Certificate inputs | Local and API server tests cover Secret metadata watches, authorization before payload reads, rotation, deletion, and reference indexes. Publication and HTTPS programming still need the implementation and dependencies listed in the roadmap. | SNI mapping can be tested independently. Controller publication, rotation traffic, recovery, and cleanup require the missing implementation first. |
| Gateway API conformance | One adapted upstream HTTP diagnostic passed. The pinned runner has local safety and compilation tests. No profile report has been submitted. | Every Core test and declared Extended test in the target profile. See the [conformance plan](../testing-conformance.md). |

Managed backend security, terminated HTTPS, and Barbican certificate lifecycle remain planned work.
The diagnostic metadata check does not establish certificate support.
See the [roadmap](../../ROADMAP.md) and [conformance feasibility review](../design/conformance-feasibility.md) for their design dependencies and known Amphora limitations.

## Reporting an environment

Use the OpenStack environment report issue template.
Identify the tested controller release or revision, relevant service versions, Amphora topology, network path, scope, and supporting evidence.
Mark unknown properties explicitly.
A compatibility claim applies only to that recorded artifact and environment.

Follow the [E2E guide](../testing-openstack-e2e.md) for execution and cleanup, and the [publication policy](../../CONTRIBUTING.md#test-evidence-and-publication) for the public summary.
Add a supported environment profile here only when a reviewed public report provides the required evidence.

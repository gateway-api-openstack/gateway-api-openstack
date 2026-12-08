# Amphora compatibility evidence

Amphora is the only provider accepted by the controller.
No controller release has a supported environment profile or Gateway API conformance report yet.
The [roadmap](../../ROADMAP.md) defines the evidence required for `probed`, `verified`, `supported`, and `conformant` claims.

## Development validation

The table lists traffic and lifecycle checks performed on development builds.
Results apply to the tested revision and environment.
Detailed run records remain private under the [test evidence policy](../../CONTRIBUTING.md#test-evidence-and-publication).

An earlier combined Endpoint and HTTP run exposed a listener replacement defect.
Gateway reported `Programmed=True` before Octavia removed the old listener.
The corrected controller removed the obsolete listener and served traffic on the replacement port in both NodePort and Endpoint runs.

## Evidence matrix

| Capability | Available evidence | Remaining live validation |
| --- | --- | --- |
| Load balancer, listener, and L7 lifecycle | Development E2E covers creation, HTTP traffic, converged no-op observation, restarts, and deletion. When the test listener and load balancer were each disabled in turn, the controller re-enabled the same resource and the VIP served traffic again. | Verify partial creation and recovery from a failed Octavia resource on release artifacts. |
| Multiple HTTP listeners and parents | Development E2E covers shared and distinct ports, hostname and header matches, PathPrefix boundaries, same-Gateway attachment changes, and sibling traffic. One HTTPRoute served traffic through two Gateway VIPs. Detaching one parent removed its forwarding resources and parent status. The other Gateway kept its resource IDs and served traffic. Both graphs passed the final cleanup audit. | The detached VIP returned HTTP 503 for an unmatched request. Core requires HTTP 404. |
| Fixed-hostname redirects | A specific path returned 302 to one host while the fallback returned 301 to another, preserving an encoded path and query. Removing the specific rule restored the fallback at that path and preserved the surviving policy and rule IDs. Development E2E also covers forwarding restoration and cleanup. | Verify general ordering across action types and redirects that retain the request hostname once mappings are available. |
| NodePort members and health monitors | Local and Cluster runs covered member transitions. In Local mode, a worker cordon, loss of Node readiness during a VM stop, and replacement through Cluster API each removed the affected member. The surviving member kept its ID and the VIP served traffic at each checkpoint. The pool returned to two healthy members after recovery and replacement. | Repeat the affected checks with release artifacts and check for leaks across runs. |
| Direct endpoint members | An isolated IPv4 path served ClusterIP, headless, and manually managed EndpointSlice backends and exercised draining at weight zero. Pod replacement preserved the surviving member, and the new Pod served traffic through the VIP. Controller restart, listener replacement, and cleanup passed on the same load balancer. In a separate run, one named Service target port resolved to a different port on each of two Pods. Both Octavia members used their respective EndpointSlice ports and both Pods answered through the VIP. | Repeat the affected checks on release artifacts. |
| Backend groups and reference changes | Development E2E covers cross-namespace forwarding, ReferenceGrant creation and revocation, and namespace attachment removal. With one positive-weight backend, granting access to a missing zero-weight Service, creating it and revoking access updated `ResolvedRefs` at each step. The positive-weight backend continued to serve the VIP and kept its cloud resource IDs. | Verify traffic shares across multiple positive-weight backends and the required HTTP 500 response when a positive-weight reference becomes invalid. |
| Floating IP allocation and recovery | Development E2E covers allocation, detach recovery, external deletion and replacement, and cleanup. After an injected quota refusal, the Gateway reported `NoResources` and resumed allocation when the fault cleared. In a separate test Neutron allocated a Floating IP and the test client discarded the successful response. The controller rediscovered the same address, served traffic through it, and cleaned it up without a second allocation. | Verify a real project quota refusal. Repeat affected checks on release artifacts. |
| Referenced security groups | Removing the required NodePort rule or disconnecting the referenced group from its worker port produced `DependencyNotReady` on the HTTPRoute. After each repair, the same load balancer and member served the backend again. A separate test removed the only ingress rule on an isolated Endpoint backend. The member entered `ERROR` and the VIP returned HTTP 503 until the rule was restored. | Repeat backend checks for release and verify the frontend `Referenced` mode on a cloud that supports it. |
| Environment diagnostics | The read-only command verified authentication, topology, worker identity, security group reads, Floating IP quota visibility, and Barbican metadata access in one development project. | Repeat with release credentials. Backend reachability and security group writes require separate checks. |
| Class configuration | Two GatewayClasses used different VIP networks and the same worker subnet. Each VIP served its own backend. Changing the hostname on one HTTPRoute and deleting its Gateway preserved the other VIP, its resource IDs, and its traffic. | Repeat topology isolation and cleanup on release artifacts. |
| Failure recovery | Development tests covered leader replacement, cold restart, and recreation of a deleted member. The controller recovered from a timeout and rediscovered the only load balancer after losing its create response. After an injected HTTP 429, the client held an immediate Octavia read locally and resumed requests after `Retry-After` expired. The Gateway retained its finalizer and binding through injected HTTP 503 responses and completed deletion when the fault cleared. | Verify a real quota refusal, a failed Octavia resource, and a service outage in isolation. |
| Gateway API bundle handling | With one CRD reporting a mismatched bundle version in envtest, the controller blocked new provisioning and repair, finalized the bound Gateway, and resumed provisioning after the annotation was restored. The test uses a local API server and a recording cloud provider. | Verify bundle upgrades and recovery in a dedicated cluster. |
| Certificate inputs | Local and API server tests cover Secret watches, authorization, rotation, deletion, and reference indexes. A direct Amphora HTTPS test with two Barbican certificates served traffic but returned the default certificate for both hostnames when their SANs overlapped. | Verify a mapping that selects the intended certificate per hostname. Controller-managed publication, rotation, recovery, and cleanup still require implementation. |
| Gateway API conformance | Adapted v1.6.1 checks for `HTTPRouteSimpleSameNamespace` and `HTTPRouteCrossNamespace` passed. | Run the unmodified [GATEWAY-HTTP profile](../testing-conformance.md) and all declared Extended tests. No profile report has been submitted. |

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

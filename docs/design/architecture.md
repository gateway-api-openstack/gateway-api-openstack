# Architecture

This document describes the constrained HTTP implementation and identifies features that remain planned.
The [architecture decision records](adr/README.md) document the ownership and mapping decisions behind this design.

## Problem statement

Kubernetes clusters on OpenStack need a Gateway API implementation backed directly by Octavia without coupling Gateway lifecycle to the cloud-provider-openstack Service controller or requiring an in-cluster proxy.
This controller supports only Octavia's Amphora provider.
It currently manages HTTP through Octavia and Neutron.
Terminated HTTPS and Barbican integration are planned.

cloud-provider-openstack's Octavia Ingress Controller is related prior art with a separate API and ownership graph.
This project does not adopt or migrate its resources.

## Product contract

- Users configure routing through Gateway API resources and infrastructure defaults through OpenStackGatewayClassConfig.
- One Gateway owns one Amphora load balancer and its dependent resources.
- One deployment uses one OpenStack cloud, region, authenticated project, and credential scope.
- User-provided Services supply backends through the class's frozen member mode.
- This controller never shares a cloud resource graph with the OpenStack Cloud Controller Manager (OCCM) or another controller.
- Existing OpenStack resources are not adopted.
- Unsupported or unrepresentable behavior is rejected through status.

The current profile supports multiple valid HTTP listeners and one selected HTTPRoute per Gateway.
The Route can forward through one rule or use multiple rules that each redirect to a fixed hostname.
It supports multiple parent Gateways, namespace-based attachment, authorized cross-namespace Service references, exact and wildcard hostnames, Exact or PathPrefix paths, and exact header matches.
NodePort is the default member mode.
[ADR 0007](adr/0007-direct-endpoint-members.md) adds opt-in IPv4 Endpoint mode for networks where Amphora can reach Pod addresses and receive their replies.
Concurrent Routes, HTTPS programming, requested addresses, and backend policies remain outside the current profile.

## Design principles

Gateway API defines the public routing and status contract.
Amphora is the only data plane, and unknown environment capabilities are unsupported.
Every Gateway has one complete desired graph and one mutation boundary.
Reconciliation rebuilds that graph after retries, cache changes, and process restarts.

Ownership checks precede mutations, and a converged observation issues no mutating OpenStack call.
Names and cached IDs can locate resources but cannot authorize changes.
The controller uses Gophercloud rather than shelling out to the OpenStack CLI.

### Installed Gateway API version

The controller uses Gateway API v1.6.1 Standard Channel.
It checks installed Gateway API CRD bundle annotations and reports the result through GatewayClass `SupportedVersion`.
A missing required CRD, missing version annotation, or mixed bundle blocks new bindings, provisioning, and repair.
It does not authorize deletion of an existing graph or prevent explicit finalization and cleanup after controller handoff.

Normal reconciliation uses the GatewayClass condition as its cached signal.
Before acquiring a binding or mutating the cloud, the controller checks the live controller selection and a metadata-only view of installed CRDs.
CRD watches and a slow retry on the GatewayClass restore progress after an upgrade.
A dependent object needs its own fallback only when the live check finds a mismatch before the class status changes.

## Ownership contract

### OCCM owns Service load balancers

OCCM owns Services of type `LoadBalancer` and the OpenStack resources it creates for them.
This controller does not use those Services as provisioning sources, create helper LoadBalancer Services, or depend on OCCM finalizers.
It does not manage Ingress, Traefik, Envoy, or another proxy controller.

### This controller owns its Gateway graph

An exact match with `GatewayClass.spec.controllerName` permits new provisioning.
Ownership of a Kubernetes resource covers only this controller's finalizers, binding annotations, and status fields.
Other controllers' fields and HTTPRoute parent status entries are preserved.

The cloud graph contains the Gateway's load balancer, listeners, optional Floating IP, and route pools, members, health monitors, L7 policies, and L7 rules.
A resource that stops selecting this controller remains its cleanup responsibility when a durable finalizer or binding records prior ownership.
That responsibility permits cleanup of the recorded graph, not provisioning for the new controller.

Reading Kubernetes dependencies or referenced OpenStack networks, security groups, and worker ports does not confer ownership.
The controller does not create tenant networks, subnets, routers, or routes as a side effect of a Gateway.
TLS Secret handling, backend policies, and Barbican resources require their remaining feature contracts.

### Shared fields require a separate decision

A worker's Neutron port belongs to CAPO, another controller, or the operator.
Attaching a controller-created security group would still modify that foreign port's shared `security_groups` field.
The current implementation does not perform this operation.

A future managed mode needs an accepted ADR and explicit class opt-in.
It must preserve foreign group IDs, validate project and Node-to-port identity, and use Neutron revisions where available.
An ambiguous mapping or concurrent change must stop the update.
Ownership of a security group alone is insufficient authority to change a port.

## Resource graph

| Kubernetes intent | OpenStack representation | Current boundary |
| --- | --- | --- |
| GatewayClass | Controller selection and a class configuration reference | Exact controller ownership and validated parameters. |
| OpenStackGatewayClassConfig | Resolved topology and class health defaults | Cluster-scoped `gateway-api-openstack.github.io/v1alpha1`. |
| Gateway | Amphora load balancer | One per Gateway. |
| Gateway address | Allocated Floating IP or load balancer VIP | Existing addresses are not adopted, and requested Gateway addresses are unsupported. |
| Listener | One HTTP listener per protocol and port | Logical listeners retain separate hostname constraints and status. Terminated HTTPS remains planned. |
| HTTPRoute rule and match | Pool per forwarding rule and L7 policies per match. A redirect has no backend pool. | One forwarding rule or several fixed-hostname redirect rules. Each rule can match multiple paths and hostnames. |
| NodePort mode | Members on eligible worker Node addresses and NodePorts | Requires a NodePort Service. |
| Endpoint mode | Members on resolved EndpointSlice addresses and ports | Opt-in IPv4 mode on an operator-provided network path. |
| Class health settings | HTTP health monitor for the route pool | Backend-specific policy is deferred. |
| TLS Secret | Planned PKCS12 certificate through the cloud key manager | Default source for future HTTPS. Publishing a recoverable, verifiably owned certificate remains unimplemented. |
| Frontend security | Octavia-managed or referenced VIP security groups | Referenced groups require API 2.29 and validated ingress prerequisites. Their rules remain operator-owned. |
| Backend security | Unmanaged or referenced existing groups | Referenced mode validates worker ports and rule prerequisites without modifying them. |

A pool and its children include the exact HTTPRoute identity.
Reusing a Service read within one reconciliation does not share its pool across routes.
Pool sharing would require an ADR covering ownership, protocol and policy compatibility, reconstruction, and deletion after the last reference disappears.
Pools are not shared across Gateways.

## Immutable cloud identity

Ownership uses the authenticated project, stable cluster ID, controller identity, Gateway namespace, name and UID, and resource role.
Route resources also contain the HTTPRoute namespace, name and UID.
Canonical child keys distinguish physical listeners, rule pools, matches, hostname alternatives, and predicates within that identity.
The [HTTP mapping in ADR 0005](adr/0005-core-resource-mapping.md#listener-and-route-mapping) defines those keys and their validation.
The release version is trace metadata, so an ordinary version change does not make an owned resource foreign.

For every mutation plan, the adapter discovers resources within the authenticated project, rejects duplicate candidates, validates the complete identity, and checks surrounding dependencies.
A mismatch returns an ownership conflict and stops mutation.
Recovery repeats discovery rather than trusting cached cloud IDs.
Resource types that cannot expose enough identity for safe recovery remain unsupported.

## Reconciliation model

```text
observe -> build desired graph -> validate -> diff -> mutate -> observe
```

The Kubernetes sources build provider-neutral desired values.
The adapter observes OpenStack, validates the complete relevant graph, calculates a deterministic plan, and executes at most its first mutation.
A later reconciliation observes the result again.
Pure model and diff functions remain separate from API reads and writes.

Forwarding creation follows dependencies:

```text
LoadBalancer -> Listener -> Pool -> Member/HealthMonitor -> L7Policy -> L7Rule
```

Fixed-hostname redirects use the same listener and policy ownership without backend resources, under [ADR 0005](adr/0005-core-resource-mapping.md#accepted-development-scope).
Deletion checks ownership and follows reverse dependency order.
Already absent owned resources count as deleted.
The controller never uses an unvalidated cascade.

### Logical HTTP model

`internal/controller/model` compiles supplied Kubernetes observations without API calls or cloud mutations.
It retains logical listeners, parent attachments, ordered HTTP matches, source object revisions, and Service backend groups with their weights and endpoint observations.
It also preserves Core request header operations and redirects in filter order, including omitted redirect fields that depend on the incoming request.
Runtime admission shares the filter validator and preserves `IncompatibleFilters` in parent status when filter conflicts reject the Route.
The physical mapper implements ordinary forwarding and the scoped fixed-hostname redirect.
It validates the same expanded path, hostname, and header predicates as the adapter before a new binding is acquired.
Redirects read no backend Service, EndpointSlice, or Node and do not require worker security checks.
Each rule records whether it forwards, redirects, or requires an HTTP response after matching.
Omitted backends and wholly invalid positive-weight backends require 500, while a mixture retains each invalid backend's weight and response alongside valid backends.
Each HTTP listener records an unmatched 404 separately from its ordered Route matches.
Invalid references and unsupported rules remain explicit diagnostics, so a consumer cannot discard their traffic shares or silently forward their requests to a broader route.
Endpoint conditions describe Kubernetes observations, not Amphora health or network reachability.

For supplied HTTPS inputs, the compiler checks Gateway-to-Secret grants before validating the Secret type, certificate chain, and private key agreement.
A certificate revision consists of the Secret UID and a SHA-256 digest of its ordered DER certificate chain.
Listeners referencing the same Secret share the result of one validation per reconciliation.
Gateway reconciliation watches Secret metadata and indexes certificate references.
It reads individual payloads through the uncached reader after validating live controller ownership and any required ReferenceGrant.
Rotation, deletion, and grant changes update listener diagnostics without storing payloads in the cache, bindings, or status.
Certificate publication and TLS programming remain disabled.

Both member modes use the model's normalized match and selected Service port, reusing the same EndpointSlice observation for member selection.
The graph source collects backend inputs for its complete current route inventory and compiles them once per observation.
Service and EndpointSlice reads are shared across rules and routes, while backend weights, authorization results, and diagnostics remain separate.
Cross-namespace targets are read only when an observed ReferenceGrant permits at least one referring route.
Namespace labels are collected when listener attachment uses a namespace selector.
The current single-route selection chooses the eligible Route without discarding unsupported rules or backend groups from validation.
After admission, the graph source lowers the admitted Routes together and distributes the result by Route UID.
This keeps policy priorities in one order across the Gateway and shares the Node observation across backend rules.
The HTTP lowerer groups listeners by protocol and port, assigns typed child keys, and orders matches within each physical listener.
It combines equivalent attachments without duplicating their cloud resources.
This translation does not authorize cleanup, which requires observed cloud identity and durable bindings.

The OpenStack adapter expands match priorities into contiguous policy positions, including each PathPrefix policy pair.
Local tests cover multiple listeners, Routes, and rules, reordering, child replacement, and converged no-op behavior.
The controller retains one selected Route per Gateway and limits forwarding to one rule because a missing backend must produce HTTP 500 without falling through to a broader match.
The required response and action-ordering APIs remain unresolved under [ADR 0005](adr/0005-core-resource-mapping.md).
Logical response outcomes do not enable those cloud actions or change the deployed unmatched-request behavior.
Rejected listeners do not contribute physical listeners or forwarding matches.
Valid listeners continue to reconcile, while conflicting listeners are all excluded rather than selecting a winner.
A Gateway with no valid HTTP listeners follows the existing rejection and cleanup path.

### One writer for each Gateway

[ADR 0001](adr/0001-gateway-graph-writer.md) defines the implemented shared writer.
Gateway and HTTPRoute reconcilers retain validation, binding checkpoints, and status ownership.
Both call `internal/controller/graph.Writer`, which acquires a Gateway UID lock and rebuilds the graph from live Kubernetes inputs.
The sole provider mutation entry point is `ReconcileGatewayGraph`.
`GetGateway` remains read-only.

Each Gateway and route component has an `Ensure`, `Preserve`, or `Delete` disposition.
Route cleanup preserves the Gateway component and deletes only exact detaching fragments.
Whole-Gateway cleanup may remove the entire graph after validation.
A preserved fragment cannot authorize restoring disabled parent traffic.

The route source lists HTTPRoutes across all namespaces through the uncached reader, including current parent references, bindings whose ParentRef has disappeared, and candidates that can affect selection.
It repeats that inventory before mutation and checks route UIDs and resource versions, then validates the required object revisions, bindings, finalizers, lifecycle, ownership, and API version.
It also reobserves backend dependencies once per graph to detect replacement objects, changed EndpointSlice membership, and revised reference permissions.
Binding creation performs the same inventory and dependency checks before persisting ownership.
Cleanup requests rely on durable bindings and do not require Service, EndpointSlice, or ReferenceGrant reads.
These checks detect observed changes without claiming an atomic Kubernetes snapshot.
Cached indexes drive event mapping, not proof of inventory completeness.

An HTTPRoute stores a typed binding list keyed by Gateway UID, with an explicit `Attached` or `Detaching` state for each entry.
The reconciler persists the applicable status and cleanup checkpoint before marking an entry `Detaching`.
It removes that entry only after its exact fragment is absent, preserving other Gateway bindings, finalizers, and parent status entries.
Malformed or conflicting bindings block graph work.

Before replacing listener resources, Gateway reconciliation persists a pending status for the evaluated generation and returns.
The writer checks that checkpoint before mutation, including when an HTTPRoute triggers reconciliation.
Listener replacement preserves the load balancer, frozen topology, and unrelated listener resources.

A missing Gateway does not erase an HTTPRoute's durable cleanup identity.
A detaching route can still remove its exact child graph with `Gateway=Preserve`.
It cannot recreate or delete Gateway infrastructure.

The writer has no persistent fragment registry or mutation plan.
Its coordinator is process-local, and multiple mutating replicas require leader election.
The lock is per Gateway UID, so different Gateway graphs can progress concurrently.
[ADR 0006](adr/0006-core-model-boundaries.md) defines the bounded worker direction and the separate design required for active controller sharding.
A restart reconstructs state from Kubernetes bindings and OpenStack identity.

### Component outcomes and administrative repair

A graph call returns a scheduling outcome and separate Gateway and route results.
Errors identify the affected component when known.
A route failure discovered during Gateway reconciliation does not become a Gateway provisioning failure, and a route transition does not clear a still-valid Gateway `Programmed` condition.

The desired load balancer and listener administrative state is enabled.
After validating all relevant fragments, the plan reconciles Gateway prerequisites, deletes detaching fragments, reconciles the attached fragment, enables the listener, and finally enables the load balancer.
It performs only one of these mutations per call.
Immutable topology and identity differences are conflicts, not fields to overwrite.

### Asynchronous operations and backend transitions

Octavia `PENDING_*` blocks mutations and returns bounded progress for a later observation.
Timeouts, retryable failures, rate limits, quota failures, terminal validation, failed resources, and ownership conflicts remain distinct.
A worker does not wait synchronously for an operation that takes minutes to complete.

For a valid backend change, the member plan removes obsolete members before adding replacements.
Unchanged members remain registered.
Replacing every address or NodePort can leave the pool empty between reconciliations, as covered by adapter transition tests.
Neither Octavia `ACTIVE` nor Gateway `Programmed=True` proves backend health or traffic continuity.
A different transition order requires a design that addresses health, mixed traffic, quota, rollback, and revoked backends.

### Kubernetes events and measurements

Manager indexes cover class ownership and parameters, parent Gateways, backend Services and target namespaces, cleanup bindings, and EndpointSlice Services.
Watch handlers use these relationships to enqueue affected objects.
Node mapping filters by the frozen NodePort mode and reuses parent, Service, and endpoint reads within one event.
Service, EndpointSlice, and ReferenceGrant mappers read each shared parent index once per invocation while retaining route contenders and direct cleanup requests.
ReferenceGrant events include denied references so both granting and revoking permission trigger reevaluation.
Namespace label changes follow routes in that namespace to parent listeners that use namespace selectors.
This temporary reuse does not replace the writer's live ownership checks or persist between events.

Predicates react to readiness, schedulability, deletion, relevant labels, and selected addresses.
Cached objects remain immutable.
External drift is observed through a slow resync with stable UID-based jitter, while pending Octavia work uses bounded shorter intervals.

The graph writer measures lock wait, Gateway input, route input, validation, and provider stages with bounded labels.
OpenStack client metrics record request outcomes and latency.
`gateway_api_openstack_openstack_request_starts_total` counts requests admitted by the shared limiter, using only service and method labels.
Completion counters remain separate because in-flight requests can finish in a later measurement window.
The provider stage includes waits within one call and does not measure full asynchronous convergence or traffic recovery.
Use the [measurement guide](../../CONTRIBUTING.md#measure-reconciliation-changes) before increasing worker concurrency.

## Controller responsibilities

GatewayClass reconciliation checks exact ownership, the API version, typed parameters, and visible topology capabilities.
It reports acceptance and protects the class while managed Gateways reference it.
Read-only capability checks do not prove permission or quota to create a complete graph.
`supportedFeatures` remains empty until the corresponding pinned conformance behavior is covered.

Gateway reconciliation validates listeners and bindings, checkpoints frozen topology, reports Gateway and listener status, and finalizes the recorded graph.
HTTPRoute reconciliation validates parent attachment, selection, matches and backends, checkpoints route lifecycle, and writes its own parent status entries.
The writer reuses those resource packages through small source interfaces and owns the shared mutation boundary.

## Backend connectivity

The [class configuration reference](../reference/class-configuration.md) defines NodePort and experimental Endpoint selection, lifecycle, and network prerequisites.
Member mode is fixed in the Gateway binding, and Endpoint mode does not depend on Node readiness or worker port identity.
The controller does not alter user Services or network configuration to establish connectivity.
Compatibility evidence must identify the forwarding mode, address family, CNI, routing, security, and actual traffic tested.
See the [compatibility record](../providers/compatibility.md#evidence-matrix) for tested paths.

## Class configuration and frozen topology

[ADR 0002](adr/0002-class-configuration.md) defines the class API and frozen binding contract.
The [class configuration reference](../reference/class-configuration.md) documents fields, selectors, capabilities, and worker eligibility.
Credentials, cloud, region, authenticated project, and controller and cluster identity remain deployment settings.

Before creating cloud resources, the Gateway binding durably records the resolved topology and parameter identity and generation.
Existing Gateways retain that snapshot when the class changes or disappears, including during listener replacement or invalid-spec cleanup.
Only complete deletion or controller handoff releases it.
A new Gateway can use the updated template.

Per-Gateway infrastructure settings, managed backend security, and per-backend policies need separate scope, precedence, and ownership decisions.

## HTTP and HTTPS boundaries

Gateway API matches are alternatives, with conjunctive conditions within each match.
The current path mapping uses ordered Octavia policies and rules.
PathPrefix `/foo` needs an exact `/foo` policy and a `/foo/` prefix policy so that `/foobar` does not match.

The [conformance guide](../testing-conformance.md) records current Core gaps.
The [feasibility assessment](conformance-feasibility.md) identifies Octavia API blockers and designs needed for the broader compiler.
The accepted [Core model boundaries](adr/0006-core-model-boundaries.md) and [HTTP mapping scope](adr/0005-core-resource-mapping.md#accepted-development-scope) guide implementation.
The [response and certificate decision](adr/0008-http-response-and-certificate-boundaries.md) establishes response ownership, preserves backend selection outcomes, and selects PKCS12 payload ownership as the first publication direction.
The corresponding action APIs, weighted selection representation, and certificate codec and recovery work remain incomplete.

Kubernetes TLS Secrets are the planned default certificate source, but stock Amphora still requires cloud key manager references.
Managed publication requires a certificate identity and lifecycle design, including rotation, rollback, SNI, and safe deletion.
Optional operator-managed certificate references remain a separate proposal and would not transfer certificate ownership to this controller.
The [certificate assessment](conformance-feasibility.md#certificate-transport-and-ownership) describes these paths and their limits.
Service and certificate references use ReferenceGrant authorization.
Certificate collection currently supplies diagnostics only, so it cannot authorize a TLS listener or Barbican resource.
An HTTP-only deployment does not need Barbican.

## Failure and recovery

The controller reports standard Gateway API conditions and reasons where available.
`ObservedGeneration` advances only for an evaluated result, and semantic no-op status patches are skipped.
Events and diagnostics contain useful fixed messages without credentials or raw private API bodies.

Finalization retains the durable binding and finalizers until the owned graph is confirmed absent.
A collision or incomplete identity stops mutation rather than triggering adoption or forced finalizer removal.
After an asynchronous transition, timeout, or lost response, recovery observes cloud identity again.

Floating IP discovery searches the authenticated project by complete Gateway identity, including when the load balancer is absent or the address is detached.
When its validated load balancer exists, the controller restores a detached owned address with a revision-conditional update to the exact VIP port and fixed IP.
Both allocation and reassociation wait for unresolved route fragments before restoring external access.
If the load balancer is absent, provisioning stops without allocating a duplicate address.
[ADR 0004](adr/0004-network-access-and-recovery.md) defines this recovery boundary.
Whole-Gateway deletion can clean up a uniquely owned, fully detached address after validating any remaining load balancer graph.
Duplicate candidates, inconsistent project identity, unexpected associations, and foreign addresses on the VIP port are ownership conflicts.
Route-only cleanup preserves the Gateway's Floating IP, and another user's address is never a cleanup target.

### Ownership audit

The experimental `openstack-gateway-audit` command compares durable Kubernetes bindings with resources discovered in the authenticated project.
Its proposed command and report contract still require an accepted ADR before being treated as stable.
The [operator recovery guide](../operator-recovery.md#run-the-ownership-audit) documents invocation, findings, and recovery steps.

The Kubernetes collector includes Gateways and HTTPRoutes with this controller's binding or finalizer, including deleting objects and cleanup after controller handoff.
Missing, incomplete, or conflicting bindings are reported as Kubernetes issues rather than ownership evidence.
Objects with neither a binding nor this controller's finalizer are ignored.
The scanner scopes OpenStack discovery by project, cluster, and controller identity, follows descendants only through verified parents, and reads every page before producing a report.
A required Kubernetes or OpenStack read failure stops the command without a partial report.

The experimental `formatVersion: v1alpha1` is independent of the Kubernetes API version.
The report contains generation and tool metadata, controller and cluster identity, binding and finding counts, object references, resource and parent IDs, and fixed advisories.
It excludes the project ID, complete ownership tuples, raw tags, descriptions, addresses, credentials, API response bodies, and provider error details.
The remaining identifiers still require private storage and review before publication.

The audit never authorizes mutation, adoption, or finalizer removal.
Kubernetes and OpenStack reads are not one transaction, so findings can change during collection.
A complete assessment means the observed bindings were valid, not that the desired graph is complete or safe to delete.
Missing bindings can make an apparent orphan unsafe to classify.

#### Discovery limits

The audit cannot find resources after all controller scope metadata is removed.
Members and L7 rules require a trusted ancestor, and an unmatched detached Floating IP cannot be attributed from its description digest alone.
An empty scoped report therefore does not prove project-wide cleanup, isolation, quota availability, or who changed another resource.
The [E2E guide](../testing-openstack-e2e.md#audit-and-evidence-limits) requires independent inventory comparison where appropriate.

Before stabilization, an ADR must define the command and format compatibility policy, support window, and whether machine consumers are in scope.
Any future cleanup command needs a separate design and fresh ownership validation at mutation time.
It cannot use a saved report as authority.


## Security and releases

Use Keystone application credentials and Kubernetes RBAC with only the permissions needed by enabled behavior.
Credentials remain in standard authentication inputs or Secrets and never enter topology bindings, Events, status, or public fixtures.
Worker-port mutation and Barbican certificate writes remain separate future privileges.
The optional diagnostic command can list Barbican metadata but never reads secret payloads.

The [compatibility record](../providers/compatibility.md) describes the current validation scope.
Release evidence and artifact requirements follow the [release workflow](../releasing.md) and [test evidence policy](../../CONTRIBUTING.md#test-evidence-and-publication).

Control-plane metrics describe reconciliation and API requests.
Traffic and Amphora health come from Octavia or the data plane and must be identified separately in dashboards.

## Explicit data plane boundary

```mermaid
flowchart LR
    C["Client"] --> A["Floating IP or VIP"]
    A --> O["Octavia Amphora HTTP listener"]
    O --> B["Worker NodePort or resolved IPv4 endpoint"]
```

An independently installed proxy may use OCCM and a LoadBalancer Service.
It does not share this controller's Gateway graph.

## Open design decisions

The [ADR index](adr/README.md) lists the decisions accepted for development.
The following contracts still need design or verification:

- public artifact registry, promotion, signing, and any future identity migration
- per-Gateway infrastructure parameters and merge semantics
- managed changes to worker security groups
- shared resource identity, reference counting, and uninstall behavior
- activation of concurrent routes and rules, partial validity, and ordering across different HTTP actions
- an Octavia representation for weighted backend groups and their individual error responses
- verification of certificate ownership in PKCS12, hostname selection, rotation, and rollback
- the backend policy API, whole-Service and port overlap, and conflict status
- support for additional CNI, routing, and address-family profiles beyond the IPv4 path in [ADR 0007](adr/0007-direct-endpoint-members.md)

Implementation that changes one of these public or safety contracts requires a design decision and appropriate evidence.

# ADR 0005: Core resource mapping and certificate lifecycle

Status: Partially accepted for development

Date: 2026-10-23

## Accepted development scope

On November 17, 2026, the project accepted HTTP listener grouping, typed child identities, per-Gateway Route bindings, and ordinary forwarding through the existing Gateway graph writer.
[ADR 0006](0006-core-model-boundaries.md) defines the logical model and [ADR 0007](0007-direct-endpoint-members.md) defines opt-in IPv4 Endpoint forwarding.
On November 27, [ADR 0008](0008-http-response-and-certificate-boundaries.md) settled ownership of HTTP responses and the direction for certificate publication, and ruled out a single pool of weighted members as a complete backend mapping.
The remaining OpenStack API changes below are proposals.

The current controller admits one HTTPRoute per Gateway.
It can program one forwarding rule when all positive-weight references resolve to the same Service port, or multiple rules that redirect to fixed hostnames.
A zero-weight backend receives no traffic and still counts when resolving references.
An older Route with an unrepresentable match or redirect target cannot reserve the Gateway ahead of a Route the controller can program.

Fixed-hostname redirects require Octavia API 2.9 or later and use `REDIRECT_PREFIX` with status 301 or 302.
The controller derives the scheme and port from the accepting HTTP listener and retains the request path and query.
A redirect rule has no backends and may include a valid RequestHeaderModifier in either filter order.
The listener returns the redirect directly, so there is no backend request to modify.
Forwarding with modified headers is a separate operation.

## Listener and route mapping

Within one Gateway, compatible HTTP listeners on the same protocol and port share an Octavia listener.
Each logical listener retains its own hostname, allowed namespaces, attachment count, and status.
An invalid listener can lose its forwarding rules while a valid sibling continues serving.
A listener change preserves the Gateway's load balancer and frozen topology.

These resource keys identify children within the immutable Gateway identity and, for Route resources, the HTTPRoute identity.

```text
Listener: listener/<protocol>/<port>
Single-backend rule pool: rule/<rule-index>
Policy: listener/<protocol>/<port>/rule/<rule-index>/match/<match-index>/host/<host-index>/path/<variant>
L7 rule: <policy-key>/predicate/<path|path-N|host|header-index>
```

For each rule and match on a physical listener, the writer collects the effective hostnames from all accepted logical listeners.
It normalizes, deduplicates, and sorts these hostnames before assigning slots, and orders the header predicates within each match.
The match values, action, and policy position can change while a slot keeps its identity.
Reordering or shortening a Route can leave a valid owned slot outside the range of the new spec.
Discovery must still verify its immutable identity and actual parent before removing it.
A malformed key, missing binding, duplicate candidate, or foreign parent stops mutation.
Gateway finalization can clean up recognized descendants after a Route disappears if the complete Gateway ownership and surrounding graph are verified.

Each match alternative has a separate policy.
All predicates in a policy must match the same request.
The controller computes Gateway API precedence on each listener and the adapter assigns contiguous Octavia positions after expanding PathPrefix matches.
A redirect uses the same Route, rule, and match keys as forwarding and has no backend pool, member, or health monitor.
The writer disables the policy before changing its predicates or action, observes the complete target and predicates before enabling it, and checks that no policy references the old pool before retiring it.
It rejects a mix of forwarding and redirect actions on a physical listener, including preserved fragments, until Octavia can honor the required precedence.

### L7 representation limits

Octavia 19.0.0 allows 255 characters per L7 rule key or value and 50 rules per policy.
Gateway API v1.6.1 allows paths of 1,024 characters, header names of 256, header values of 4,096, and hostnames of 253.
The limits apply to the expression sent to Octavia, including any escaping.
See the [Octavia rule types](https://github.com/openstack/octavia/blob/19.0.0/octavia/api/v2/types/l7rule.py), [database columns](https://github.com/openstack/octavia/blob/19.0.0/octavia/db/models.py), and [controller boundary tests](../../../internal/cloud/http_match_test.go).

A long Exact or PathPrefix match can use several PATH predicates in the same policy because each examines the same path.
Each predicate compares literal bytes at a fixed offset in request order, using the slots `path`, `path-1`, and so on.
The final comparison for an Exact path checks the end of the path.
A non-root PathPrefix has separate alternatives for the exact path element and its slash-delimited descendants.
The [OpenStack evidence matrix](../../providers/compatibility.md#evidence-matrix) records the VIP check for replacement and restoration.

Exact header values with whitespace need an anchored expression, such as `^blue[ ]green$` for `blue green`.
The expression must still fit the field.
Amphora splits comma-separated header values before comparison, so an incoming `blue,green` can match a predicate for `blue`.
Testing two parts of a header or hostname in separate rules could match different occurrences of the header.
Escaped hostname characters and the optional Host port can also exceed the field limit for a valid Gateway API hostname.
The controller checks the translated form during Route selection, and the adapter checks field lengths and predicate count before writing to Octavia.

## Parent bindings and live inventory

The Route carries a list of bindings sorted by Gateway UID.
Each entry records the Gateway namespace, name and UID, the frozen project, cluster and controller identities, and Attached or Detaching intent.
A binding must have its corresponding finalizer.
An incomplete, duplicate or conflicting binding stops mutation.

Several ParentRefs to one Gateway use one binding and retain separate parent status entries.
Removing a ParentRef removes its attachment and status.
Losing the last accepted attachment starts detachment for that Gateway after the cleanup decision is durable.
A listener counts distinct attached HTTPRoutes.
A rejected attachment can still have valid backend references.

Patch one binding from a fresh HTTPRoute revision with optimistic concurrency, preserving other bindings, parent statuses, and foreign finalizers.
On conflict, reread the Route and recompute the update.
Persist the binding and finalizers and return before cloud creation.
Remove the binding and its finalizer only after its graph is confirmed absent.
Keep the common Route finalizer while any binding remains.
Route deletion visits each recorded Gateway without holding two Gateway locks at once.

Under the Gateway UID coordinator, read all pages of the HTTPRoute inventory across namespaces and include both current ParentRefs and bindings for that UID.
Recheck Route revisions and permissions before mutation.
Cached indexes enqueue affected consumers, but they do not confer authority to change the cloud graph.
Cleanup and the ownership audit use the same binding parser.

## References and certificates

Authorize cross-namespace Service and Secret references against a ReferenceGrant in the target namespace.
Match the source group, kind and namespace, and the target group, kind and optional name.
Listener admission follows `allowedRoutes` independently.
When a listener rejects a Route, check its Service references without reading EndpointSlices or contacting OpenStack.
A transient read error must still allow a revoked attachment to be removed without advancing the reference condition to a generation that was never evaluated.

Check authorization before reading a Secret payload and again before publishing a new cloud graph.
Secret metadata, grant changes, and deletions are watch inputs.
Validate the TLS Secret type, certificate chain and matching private key, and keep payloads out of bindings, status, Events, logs, and metrics.
The current controller records certificate input revisions.
Publication to Barbican, rotation, and SNI selection follow the [certificate decision](0008-http-response-and-certificate-boundaries.md#certificate-publication).

## Octavia API dependencies

This assessment uses Gateway API v1.6.1 and the stock [Octavia 19.0.0 Amphora driver](https://github.com/openstack/octavia/tree/19.0.0/octavia/common/jinja/haproxy).
The [roadmap](../../../ROADMAP.md#external-dependencies-and-controller-integration) tracks controller integration and remaining live checks.

| Required behavior | Current constraint and verification |
| --- | --- |
| Match precedence and HTTP errors | Octavia gives [REJECT and redirect actions precedence over forwarding](https://docs.openstack.org/octavia/latest/user/guides/l7.html#policy-position). Verify a specific forward under a broad redirect, an invalid backend at its original priority, and a 404 for an unmatched request. |
| RequestHeaderModifier | Listener [header insertion](https://github.com/openstack/octavia/blob/19.0.0/octavia/api/v2/controllers/listener.py) supports a fixed set of forwarding and TLS headers. Core requires route-level add, set, and remove operations after matching the original request. Verify the header received by the backend and isolation between rules. |
| RequestRedirect with an omitted hostname | Octavia [validates a fixed absolute redirect URL](https://github.com/openstack/octavia/blob/19.0.0/octavia/common/validate.py). A wildcard or hostless listener must be able to retain the arbitrary hostname in the incoming request, along with the unchanged path and query. |
| Header, hostname, and redirect field lengths | A valid Gateway API input can exceed the [L7 representation limits](#l7-representation-limits) or the API field for a fixed redirect URL. A mapping must preserve the whole field, including commas and escaped bytes, for requests that match and for near misses. |
| Weighted Service backends | One [L7 policy](https://docs.openstack.org/api-ref/load-balancer/v2/index.html#create-an-l7-policy) redirects to one pool. [Member weights](https://docs.openstack.org/api-ref/load-balancer/v2/index.html#create-member) cannot express the error share of a backend with no usable members. [ADR 0008](0008-http-response-and-certificate-boundaries.md#backend-selection) gives the counterexample and required outcomes. |
| HTTPS | Octavia takes key manager references, and its Amphora driver does not attach a hostname selector to each certificate reference. [ADR 0008](0008-http-response-and-certificate-boundaries.md#certificate-publication) describes the PKCS12 codec requirements, lost-response recovery, and the observed SNI limitation. |

The [octavia-lib proposal](https://review.opendev.org/c/openstack/octavia-lib/+/1012714) carries `reject_http_code` to the provider, and the [Octavia proposal](https://review.opendev.org/c/openstack/octavia/+/1012715) applies it to a REJECT policy.
Operators could set or clear that code with the [proposed CLI option](https://review.opendev.org/c/openstack/python-octaviaclient/+/1021379).
The Gateway controller calls the Octavia API directly.

A separate [Octavia specification](https://review.opendev.org/c/openstack/octavia/+/1018604) proposes choosing the first matching policy by position across action types.
It preserves the existing behavior for unmatched requests, so the Gateway's default 404 still needs a verified mapping.

An unknown capability blocks new programming while allowing ownership-verified cleanup.
Development on a pinned upstream change must identify the provisional API, test its behavior and revisit those tests on the named release.
The [conformance guide](../../testing-conformance.md) defines the evidence needed to advertise supported features.

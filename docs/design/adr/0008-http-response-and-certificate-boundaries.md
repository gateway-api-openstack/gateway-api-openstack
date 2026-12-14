# ADR 0008: HTTP response ownership and certificate publication boundaries

Status: Accepted for development

Date: 2026-11-27

Owner: `jihyun-huh`

## Context

This decision settles three ownership and mapping questions left open by [ADR 0005](0005-core-resource-mapping.md#octavia-api-dependencies).
It covers development of HTTP response actions, backend selection, and certificate publication when their dependencies are available.

## Decision

### HTTP response ownership

The Gateway owns the unmatched 404 response for each physical listener.
It remains independent of Route identity and survives removal of the last Route while the listener exists.
The upstream action-ordering contract will determine whether this is a listener setting or a separate policy.
Do not assign a resource key for an API representation that has not been selected.

A rule's HTTP 500 response belongs to its HTTPRoute UID and existing rule and match slots.
Forwarding and response actions use the same ownership identity, with the action and status code treated as mutable configuration.
Response-only rules do not create a backend pool, member, or health monitor.
Mixed valid and invalid backends retain their individual traffic shares rather than converting the entire rule to an error response.

The Gateway graph writer remains the only mutation boundary.
Before replacing forwarding with a response, persist the affected status and validate ownership.
The transition must not expose a broader forwarding rule after a backend reference is revoked.
The upstream action contract must establish how an update or staged replacement preserves that boundary.
Confirm that no policy references the old pool before deleting its members, monitor, and pool.
The reverse transition prepares and observes the forwarding target before directing traffic to it.
Restart and deletion use the existing identity discovery and finalizer rules.

Only the winning match may execute its action.
Do not implement unmatched 404 with a catch-all REJECT policy under Octavia's current action ordering, because it would also reject requests that should forward.
The existing REJECT-code patch does not resolve this ordering requirement.

### Backend selection

Do not use the evaluated single-pool normalization as the complete Core backend mapping.
For weights of 3, 2, and 5 assigned to a ready Service, an empty Service, and an invalid reference, the required outcomes are forwarding, the selected empty-Service response, and HTTP 500 in those proportions.
This project follows the specification's recommended HTTP 503 for the empty Service.
Only the first group contributes usable member addresses, so redistributing weight across those addresses loses the other outcomes.
Improving integer rounding cannot correct that loss.

Member health can change in Octavia without a Kubernetes event.
A candidate mapping must preserve each group's share through changes in health and membership, including when two Services share an endpoint.
Gateway API permits [limited precision in the weight ratio](https://github.com/kubernetes-sigs/gateway-api/blob/v1.6.1/apis/v1/shared_types.go#L315).
Document the precision separately from the sampling tolerance in traffic tests.

When all weights are zero, the rule still occupies its match position and sends no traffic to any Service.
If any reference resolves, use HTTP 503 because there is no eligible target.
Gateway API specifies zero forwarding for these entries and leaves the response code open.
If every reference is invalid, or there are no backends and no filter that generates a response, use HTTP 500.
These outcomes need an ordered response action before the writer can program them.
The controller keeps the logical groups and rejects unrepresentable input before binding or cloud mutation.
The OpenStack API for selecting among these outcomes remains open.

### Certificate publication

Kubernetes TLS Secrets are the default source.
An [Octavia listener](https://github.com/openstack/octavia/blob/19.0.0/octavia/api/v2/types/listener.py) takes key manager references for its default and SNI certificates.
The planned writer publishes an owned [PKCS12 Secret](https://github.com/openstack/octavia/blob/19.0.0/releasenotes/notes/Support-PKCS12-certificate-objects-1c6e896be9d35977.yaml) to Barbican for each revision it needs.
One Gateway owns the revision and can share it across its own listeners.

Identify a revision by the source Secret UID and a digest of its ordered certificate chain after validating the matching private key.
Encode a versioned ownership marker in the PKCS12 bag attributes with the project, cluster, controller, Gateway namespace, name and UID, resource role, and revision identity.
On recovery, read every page within the authenticated project, use the exact locator name to narrow candidates, and verify the complete marker in each payload before mutation.
A name, creator, ACL, or digest alone cannot establish ownership.
Missing or conflicting ownership, duplicate candidates and payload read failures must stop deletion and retain the finalizer.

Local experiments recovered a synthetic ownership attribute and a usable certificate and key from the same bundle using [Octavia's PKCS12 consumer](https://github.com/openstack/octavia/blob/19.0.0/octavia/certificates/common/pkcs12.py) and a Go decoder.
The reviewed [Go codec at v0.8.0](https://github.com/SSLMate/go-pkcs12/blob/v0.8.0/pkcs12.go) does not expose this round trip through its normal certificate-and-key API.
A maintained codec must preserve duplicate attributes for validation, reject malformed markers, and bound payload size, chain and attribute counts, and [KDF work](https://github.com/SSLMate/go-pkcs12/blob/v0.8.0/crypto.go) before accepting untrusted candidates.

Barbican currently exposes separate operations for [Secret creation](https://docs.openstack.org/barbican/latest/api/reference/secrets.html) and [user metadata](https://docs.openstack.org/barbican/latest/api/reference/secret_metadata.html).
Losing the create response can leave a Secret with no ownership metadata or locally recorded ID.
If ownership in the payload proves insufficient, reconsider atomic initial metadata under the [Barbican metadata design](https://specs.openstack.org/openstack/barbican-specs/specs/mitaka/add-user-metadata.html#rest-api-impact).
The payload approach does not require a Barbican server change.

Persist the revision intent before creating the cloud Secret and discover candidates after an uncertain response.
The marker makes a discovered resource verifiable but does not make POST idempotent.
If a prior request may still complete, keep the attempt pending.
During rotation, publish the new immutable payload, switch the listener references, and observe the new configuration before retiring an old revision.
Keep an old revision recorded while any listener still uses it, including across a restart.
Revoking a grant must stop use of that Secret even if traffic would be interrupted.
Retain the Gateway finalizer until every owned revision is confirmed absent.
Do not set automatic expiration on managed Barbican Secrets, since cleanup relies on being able to discover them.

The [Amphora driver](https://github.com/openstack/octavia/blob/19.0.0/octavia/amphorae/drivers/haproxy/rest_api_driver.py#L430) writes certificate paths to the [HAProxy certificate list](https://docs.haproxy.org/3.0/configuration.html#5.1-crt-list) without hostname filters.
Two listeners with exact and wildcard names on one port served the same default certificate when their certificates had overlapping SANs, even after swapping the default and SNI references.
Both served HTTP traffic, so the handshake tests compared certificate fingerprints to detect the mismatch.
Verify hostname selection, rotation, and removal against that case before enabling shared-port HTTPS.

## Implementation and verification

The existing forwarding path remains available under its current admission limits.
Read-only inventory may recognize a Route-owned REJECT policy without a redirect pool when its complete identity and listener relationship are verified.
A matched inventory finding still grants no mutation authority and makes no claim about the policy's HTTP behavior.
Deletion validates the policy and predicates before removing them, without inventing a pool dependency.

Actual response programming, weighted selection, and certificate publication remain incomplete until their dependencies are implemented.
Required evidence includes action transitions and restart recovery, weighted invalid and empty outcomes, lost certificate-create responses, duplicate discovery, rotation, and SNI selection.
The [roadmap](../../../ROADMAP.md#phase-5---complete-gateway-http-conformance) retains live traffic and complete Core conformance as subsequent gates.

## API and upgrade impact

This decision adds no CRD fields, flags, microversions, or advertised Gateway API features.
It introduces no migration layer and does not authorize adopting external resources or changing a shared OpenStack deployment.

## Alternatives considered

An error backend or direct Amphora configuration changes would introduce another data path and ownership model.
Name-only certificate discovery cannot prove ownership after a lost response.
Waiting for Barbican atomic metadata before checking payload ownership would add a server dependency that has not been shown to be necessary.

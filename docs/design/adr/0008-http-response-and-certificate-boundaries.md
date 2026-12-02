# ADR 0008: HTTP response ownership and certificate publication boundaries

Status: Accepted for development

Date: 2026-11-27

Owner: `jihyun-huh`

## Context

The repository owner approved the recommended HTTP response, backend selection, and certificate ownership directions from ADR 0005.
This records approval to develop those directions without repeating the same design questions.
It does not establish an upstream API, enable an unavailable capability, or provide conformance evidence.
The [feasibility assessment](../conformance-feasibility.md) records the external dependencies.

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

Backend selection must preserve each group's outcome independently of member count and health.
Implement that contract when an Octavia primitive can represent both forwarding and error shares.
This does not select a weighted-pool API as the only possible representation.
Keep the logical groups and reject unrepresentable input before binding or cloud mutation.
Do not introduce an unused allocator or choose a precision allowance to bypass missing response behavior.

### Certificate publication

Keep Kubernetes TLS Secrets as the certificate source and pursue structured ownership within the PKCS12 payload before a Barbican server extension.
One Gateway owns each certificate revision, identified by the source Secret UID and validated certificate-chain revision as described in ADR 0005.
The encoded marker must carry the complete ownership tuple and a format version.
Its verification must reject missing, malformed, duplicate, or conflicting markers.
A locator name or certificate digest alone does not establish ownership.

Use a maintained Go codec that exposes the required bag attributes during both encoding and decoding.
Bound payload size, decoding work, and KDF iterations before parsing candidates from the cloud.
The current codec assessment is a publication dependency, not permission to copy the format experiment into the controller.
If that codec path cannot satisfy these requirements, reconsider atomic initial metadata in Barbican with a separate implementation proposal.

Persist the revision intent before creating the cloud Secret.
An uncertain create result enters discovery rather than another POST.
The marker makes a discovered resource verifiable but does not make POST idempotent.
When the controller cannot distinguish a request that was never sent from one that may still complete, keep the attempt pending for recovery rather than guessing that another creation is safe.
Retain the existing finalizer and ownership checks throughout publication, rotation, reference revocation, and cleanup.

The physical HTTPS mapping must also preserve each logical listener's hostname-to-certificate association.
PKCS12 publication alone does not establish SNI selection when certificate SANs overlap.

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

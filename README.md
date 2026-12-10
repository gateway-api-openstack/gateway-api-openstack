# Gateway API for OpenStack

> [!IMPORTANT]
> This project is pre-alpha and is not ready for production.
> No supported controller environment profile has been published.

gateway-api-openstack implements Kubernetes [Gateway API](https://gateway-api.sigs.k8s.io/) using OpenStack Octavia Amphora load balancers.
It currently supports a limited HTTP profile and aims to become a Conformant implementation for HTTP and terminated HTTPS.
It uses Octavia directly without an in-cluster proxy data plane.

## How it works

One Gateway owns one Octavia load balancer and its listeners, pools, members, health monitors, and L7 resources.
The controller reads backend Services, EndpointSlices, and Nodes and manages only its own cloud resources.
The OpenStack Cloud Controller Manager (OCCM) continues to manage Services of type `LoadBalancer` and their cloud resources.

```mermaid
flowchart TD
    S["Service of type LoadBalancer"] --> OCCM["cloud-provider-openstack"]
    OCCM --> SLB["Octavia LB owned by OCCM"]

    G["Gateway API resources"] --> CTRL["gateway-api-openstack"]
    CTRL --> OLB["Amphora LB owned by the Gateway"]
    CTRL --> K8S["Service, EndpointSlice, and Node reads"]
```

The controller leaves existing load balancers and tenant networks under their current owners.
Migrations from cloud-provider-openstack's [Octavia Ingress Controller](https://github.com/kubernetes/cloud-provider-openstack/tree/master/docs/octavia-ingress-controller) are outside its scope.
The [architecture](docs/design/architecture.md) defines ownership, resource mapping, reconciliation, and recovery.

## Current implementation

The controller uses Gateway API v1.6.1 Standard Channel and supports:

- Multiple HTTP listeners, grouped by protocol and port in Octavia, with valid listeners preserved when a sibling is rejected
- One selected HTTPRoute per Gateway, with multiple parent Gateways and listener attachments
- One forwarding rule or multiple fixed-hostname redirect rules, with exact or wildcard hostnames, Exact or PathPrefix paths up to 1,024 characters, and [single-valued header matching](docs/design/adr/0005-core-resource-mapping.md#l7-representation-limits)
- Forwarding when all positive weights select the same Service port, with reference status for zero-weight backends
- Namespace-based Route attachment and ReferenceGrant-authorized Service references
- Eligible worker NodePort members with Local or Cluster traffic policy
- An opt-in IPv4 Endpoint mode for ClusterIP, headless, and NodePort Services on a routable Pod network
- Typed GatewayClass configuration with topology settings fixed for each Gateway
- Optional Floating IP allocation and recovery after detachment
- Referenced frontend and backend security groups without changing their rules
- Read-only environment diagnostics
- Ownership validation, restart recovery, and ordered cleanup

The [class configuration reference](docs/reference/class-configuration.md) describes member modes and their network prerequisites.
Concurrent Routes and combinations of forwarding, redirect, and error actions still require an Octavia mapping that preserves match precedence.
TLS Secret references are observed and validated, but certificate publication and HTTPS programming remain unimplemented.
Fixed-hostname redirects support 301 and 302 on HTTP listeners with Octavia API version 2.9 or later.
Forwarding across distinct weighted backends, changing headers on forwarded requests, and redirects that retain the incoming hostname require further Octavia support.
OVN, non-HTTP Route kinds, existing resource adoption, and proxy data planes are outside the current product scope.

## Development status

The [compatibility record](docs/providers/compatibility.md) lists development traffic, status, and recovery results.
The [roadmap](ROADMAP.md#external-dependencies-and-controller-integration) tracks the work remaining for GATEWAY-HTTP Core.
The [conformance guide](docs/testing-conformance.md) describes the pinned suite and how to report its results.

## Getting started

The repository includes Kustomize manifests and a NodePort example for development.
Installation requires an operator-built controller image and a Secret containing OpenStack credentials.
Follow [Getting started](docs/getting-started.md) to install, verify, and remove the controller.
Use the [OpenStack E2E guide](docs/testing-openstack-e2e.md) for reusable traffic, recovery, and cleanup tests.

If finalization stops, keep the controller and its credentials available and follow [operator recovery](docs/operator-recovery.md).
Do not remove finalizers to bypass cleanup.

## Contributing

Start with [CONTRIBUTING.md](CONTRIBUTING.md) for local checks and contribution guidance.
Changes to public APIs, ownership, or recovery contracts follow the [ADR process](docs/design/adr/README.md).
Maintainers preparing artifacts follow the [release procedure](docs/releasing.md).

Project roles are described in [GOVERNANCE.md](GOVERNANCE.md), and the support boundary is in [SUPPORT.md](SUPPORT.md).
GitHub issues and pull requests are the project discussion channels.
This project is independently maintained and is not affiliated with or endorsed by Gateway API, cloud-provider-openstack, or OpenInfra.

## Security

Report vulnerabilities through [SECURITY.md](SECURITY.md), not a public issue.
Participation follows the [code of conduct](code-of-conduct.md).

## License

Licensed under the [Apache License 2.0](LICENSE).

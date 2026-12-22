# Run the OpenStack controller E2E checks

This guide covers HTTP lifecycle checks with NodePort or opt-in IPv4 Endpoint backends.
The checks use a real Kubernetes API server and an OpenStack Amphora data plane.
They do not run the Gateway API conformance suite and they do not establish general OpenStack compatibility.
See [compatibility evidence](providers/compatibility.md) for recorded coverage and its limits.

Follow the [test evidence policy](../CONTRIBUTING.md#test-evidence-and-publication) when retaining artifacts and summarizing results in a PR.

## Before you start

Use a Kubernetes cluster reserved for this test.
The runner deletes a leader Pod, scales its controller Deployment to zero during recovery testing, and creates cluster-scoped RBAC with names unique to the run.
The `kubernetes.dedicatedForE2E` setting is an operator acknowledgement.
The runner cannot prove that no one else uses the cluster.

Prepare all of the following:

- Gateway API v1.6.1 Standard Channel CRDs on the cluster.
- The OpenStackGatewayClassConfig CRD from the revision under test, installed by the operator before starting the runner.
- A kubeconfig and explicit context that can create, inspect, update, and delete the run-scoped workloads, controller objects, and cluster-scoped RBAC.
  The test gets Namespaces, including `kube-system` when the cluster identity is pinned, and its ConfigMaps and Secrets.
  It lists GatewayClasses, manages its own class configurations, and reads configuration and Gateway API CRDs, Gateways, HTTPRoutes, EndpointSlices, ReplicaSets, Pods, and the leader Lease.
  The optional backend Node selector also requires permission to list Nodes.
  It deletes the current leader Pod, updates the controller Deployment, uses the `pods/proxy` subresource for metrics, and lists Gateways and HTTPRoutes for the audit.
  The optional lifecycle checks also update their GatewayClass references, class configuration, and backend Deployment.
  HTTP routing checks manage an additional run-owned Namespace and ReferenceGrant, while Endpoint checks manage their own Services and manual EndpointSlices.
- An OpenStack project with Amphora and enough quota for the Gateway graph and an optional Floating IP.
- A controller image built from the revision under test and an `agnhost` backend image, both available to the cluster and pinned by digest.
- An approved VIP subnet, member subnet, and explicit choice about using an external network.
- Connectivity on each [runner, controller, and Amphora path](#choose-where-to-run-the-suite).
- A redacted project-wide inventory recorded before the run.

Install the configuration CRD using the intended test context:

```sh
kubectl --kubeconfig /absolute/path/to/e2e.kubeconfig \
  --context openstack-e2e apply -k config/crd
kubectl --kubeconfig /absolute/path/to/e2e.kubeconfig \
  --context openstack-e2e wait --for=condition=Established \
  crd/openstackgatewayclassconfigs.gateway-api-openstack.github.io
```

The runner validates the installed CRD but does not manage it.
See the [class configuration reference](reference/class-configuration.md) for its fields and lifecycle.

## Choose where to run the suite

The suite sends HTTP requests from the process running the test to the address published by the Gateway.
The kubeconfig selects the Kubernetes API but does not route those requests through the cluster.
Run the suite on a host that can reach the Gateway address, or in a temporary Pod in the test cluster when the VIP is private.
For a Pod, make the source, tools, private configuration files, and artifact directory available at the paths specified in the configuration.
Keep the explicit workload cluster context and identity checks when running inside a Pod.

Check these paths separately:

| Path | Purpose |
| --- | --- |
| Runner to Kubernetes and OpenStack APIs | Create test objects, observe reconciliation, and audit ownership. |
| Controller to Kubernetes and OpenStack APIs | Reconcile the test Gateway graph. |
| Runner to Gateway VIP or Floating IP | Verify the HTTP response through Amphora. |
| Amphora to worker NodePort or direct backend endpoint | Forward traffic and health checks, with a return route from the backend. |

Run any NodePort diagnostic from the relevant network, then verify the complete path through the VIP.

## Validate changes incrementally

Run the [foundation checks](#foundation-checks) with a single Gateway, then select the scenarios that exercise your change.
In a shared project, start with Local traffic policy on approved workers.
Cluster member transitions and Floating IP recovery require the [shared network test opt-in](#allow-network-checks-in-a-shared-project).

| Change | Live verification |
| --- | --- |
| NodePort member selection or endpoint handling | Add `scenarios.memberTransitions` with two workers to verify traffic and preservation of surviving member and parent resource identities. Local permits an approved shared project run. Shared Cluster runs require the network test opt-in and two pinned workers. |
| Referenced security or address handling | Add the relevant existing group settings or explicitly approved Floating IP scenarios. Rule repair and quota faults still need a separate reviewed test mechanism. |
| Direct endpoint forwarding | Select Endpoint mode and `scenarios.endpointBackends` after approving the Pod network path. Verify ClusterIP, headless, and manually managed EndpointSlice backends. |
| Listener and reference handling | Add `scenarios.httpRouting` for listener port changes, hostname and path matching, same-Gateway parent changes, invalid listener isolation, and Service ReferenceGrant transitions. |
| Fixed-hostname redirects | Add `scenarios.httpRedirect` with Octavia API version 2.9 or later to verify 301 and 302, retained path and query, pool-free ownership, and restoration of forwarding on the same Gateway. |
| Certificate ownership | Use a separate design experiment to prove safe Barbican creation and discovery. The E2E runner does not publish certificates. |
| A new listener, route, reference, HTTP action, or TLS behavior | Add a reusable E2E scenario with the implementation. Verify requests, status, input changes, affected existing traffic, and cleanup, then run the applicable upstream tests. |

The runner always runs its foundation checks and cannot resume a previous graph.
Use `memberTransitions` without `localLifecycle` when you only need the member check.
Verify cleanup before starting another run, and use more than one load balancer only when the scenario and resource budget have been approved.
Repeat affected tests when the controller, cloud APIs, Amphora image, or network path changes.
For tests using the upstream fixtures, follow the [conformance guide](testing-conformance.md#prepare-the-suite).

## Prepare one configuration file

Copy the synthetic example to a private path:

```sh
install -d -m 700 .local/e2e-config
install -m 600 test/e2e/openstack.example.yaml \
  .local/e2e-config/openstack.yaml
```

Replace every placeholder before running the test.
The parser rejects unknown fields, and every path value in the file must be absolute.
The settings below describe the defaults and optional scenarios.
To pin a cluster, set `kubernetes.expectedAPIServer` to its HTTPS API endpoint and `kubernetes.expectedClusterUID` to the UID of its `kube-system` Namespace.
Supply both fields together.
They are required for the optional Local lifecycle checks and are checked before installation.

### Choose the OpenStack project mode

A disposable, dedicated OpenStack project is preferred and is expected for release evidence.
Keep this pair when the project is reserved for the run and empty of unrelated resources:

```yaml
openstack:
  projectMode: dedicated
  dedicatedForE2E: true
```

Use this pair when other engineers share the OpenStack project:

```yaml
openstack:
  projectMode: shared
  acceptProjectWideCredentialRisk: true
```

The two OpenStack acknowledgements are mutually exclusive.
They state what the operator has checked and do not change Keystone permissions.
Both modes still require the dedicated Kubernetes cluster acknowledgement.

Shared mode narrows the controller and audit to a unique logical identity, but the credential can still consume project quota, use Octavia and Neutron API capacity, allocate a Floating IP, and reach anything its roles permit.
Do not run load tests, quota exhaustion, security group changes, or faults against unrelated cloud resources in a shared project.
Owned Floating IP faults require the additional opt-in below.
Keep the run within the approved Gateway graph and use existing network and worker access rules.

### Allow network checks in a shared project

Set `openstack.allowSharedNetworkTests: true` only after approving one Gateway graph and any selected Floating IP faults.
This opt-in requires Cluster traffic policy, `scenarios.memberTransitions: true`, two backend replicas, an explicit Node selector, both cluster identity fields, and `scenarios.localLifecycle: false`.
Record the two approved Nodes in `backend.expectedWorkers`:

```yaml
backend:
  externalTrafficPolicy: Cluster
  replicas: 2
  nodeSelector:
    e2e.example.test/backend: "true"
  expectedWorkers:
    - name: worker-a
      uid: 11111111-1111-4111-8111-111111111111
      providerID: openstack:///33333333-3333-4333-8333-333333333333
    - name: worker-b
      uid: 22222222-2222-4222-8222-222222222222
      providerID: openstack:///44444444-4444-4444-8444-444444444444
```

Use current Node values in the private configuration.
The runner verifies these identities before installation and before provisioning or fault injection.
An additional worker that is not excluded from load balancers rejects the run, even if it is unready or unschedulable.
These checks observe the cluster but do not lock it or change controller member selection.
Keep autoscaling and other worker changes inactive throughout the run.

The suite uses one load balancer and at most one Floating IP at a time.
Selecting address deletion allocates two addresses in total because the original address is deleted before its replacement.
Both faults validate the address's immutable ownership and VIP association immediately before a revision-conditional Neutron mutation.
Existing networks, routers, worker security groups, and unrelated addresses remain outside the test's mutation scope.
Check quota headroom and connectivity before execution, and keep the inventory and cleanup audit private.
Recurring Cluster and Local validation still requires a dedicated project.

### Set the project and network inputs

Set `openstack.expectedProjectID` to the exact project UUID approved for the run.
The runner authenticates the controller and audit configurations independently before it creates the controller, and both token projects must match this value.
The generated artifacts and public report must not contain the project ID.

Set `openstack.cloud` to the selected cloud entry and `openstack.region` to the exact region under test.
The runner fixes the provider to Amphora and defaults to NodePort members using `InternalIP`.
Set `backend.memberMode: Endpoint` explicitly for direct Pod addresses.
`openstack.microversion` defaults to `2.5` and must be at least `2.29` when frontend groups are referenced.

Set `openstack.vipSubnetID` and `openstack.memberSubnetID` to the approved network IDs.
Set `openstack.externalNetworkID` to an exact external network ID when the test should allocate a Floating IP, or to the literal `none` when it should not.
The runner does not choose networks, reserve quota, or prove that the network path is safe.
The baseline run creates one OpenStackGatewayClassConfig using these exact subnet and external network IDs.
The test GatewayClass references this object through `spec.parametersRef`.

### Select network checks

Optional `openstack.frontendSecurityGroupIDs` and `openstack.backendSecurityGroupIDs` select existing groups for the test class.
Each list accepts up to 16 unique UUIDs and enables the corresponding `Referenced` mode.
The suite verifies frozen group IDs, the load balancer's VIP groups, backend port prerequisites, and ordinary HTTP traffic.
It never changes group rules or worker associations, including in shared project mode.
See the [security configuration requirements](reference/class-configuration.md#security-groups) before selecting these checks.

`scenarios.floatingIPRecovery: true` opts into one conditional detachment of the suite's existing Floating IP.
It requires an external network, exact cluster identity checks, and either a dedicated project or the shared network test opt-in.
The scenario verifies the same Floating IP ID, address, and VIP association after recovery, then requires successful HTTP traffic and unchanged ownership inventory.
It does not create an additional address or load balancer.

`scenarios.floatingIPDeletion: true` uses the same project and cluster identity requirements.
It conditionally deletes only the run's owned, attached address and confirms its absence before observing a replacement.
The controller must recover through periodic observation without a Kubernetes spec edit, restore HTTP traffic, and preserve every other cloud resource ID.
The scenario replaces one address on the existing load balancer and does not retain two addresses at once.

These checks are disabled by default.
A passing report requires every selected check and the normal cleanup audit to pass.
Their availability is test coverage, not evidence of a completed OpenStack run.

### Set the credentials

`openstack.controllerCloudsYAML` must point to a file containing one self-contained cloud entry that uses an application credential.
TLS verification must remain enabled, so omit `verify` or set it to `true`.
The runner rejects profile inheritance, password or token authentication, `verify: false`, and references to additional CA, client certificate, or client key files.
It copies only the exact `clouds.yaml` bytes into the immutable controller Secret.
The `project_id` field may be omitted because the runner checks the project in the issued token.

The audit can use the controller credential in a dedicated evaluation project.
To use a separate credential, set `openstack.auditCloudsYAML` to its absolute path.
The audit file must follow the same one-entry, self-contained application credential and TLS verification rules because the runner authenticates its exact bytes before installation.
The OpenStack operator should grant this credential only the authentication and inventory permissions it needs.
The runner checks its project but cannot prove that its assigned roles are read-only.

### Pin the remaining inputs

Set `controller.domain` to a DNS domain you control.
Set `controller.image` to a complete image reference with a lowercase SHA-256 digest and set `controller.sourceRevision` to the full lowercase Git commit used to build it.
Set `backend.image` to a digest-pinned `agnhost` image.

Omit `runID` for normal runs so the runner generates a new DNS label.
An explicit `runID` must be between 8 and 32 characters and must not reuse a retained or previously recorded run.
Omit `artifacts` to write below `_artifacts/e2e/<run-id>`, or set `artifacts.root` to a non-root absolute directory.
The runner refuses to overwrite an existing run directory.

### Restrict a test backend to selected Nodes

The default backend uses two replicas with `externalTrafficPolicy: Cluster` and does not restrict Pod placement.
Set `backend.replicas` to `1` or `2` to match the selected worker capacity.
Nodes must satisfy the controller's [worker eligibility rules](reference/class-configuration.md#worker-nodeport-members).

Cluster mode can register every eligible worker even when backend Pods run on only a few Nodes.
For a shared project test restricted to selected workers, keep Local endpoint selection and a Node selector in the `backend` configuration:

```yaml
backend:
  externalTrafficPolicy: Local
  nodeSelector:
    e2e.example.test/backend: "true"
```

Replace the example label with one applied only to the intended worker Nodes, and keep those labels stable throughout the run.
The runner reads Node labels but does not change them.
For NodePort members, shared project mode requires Local traffic policy unless the network test opt-in is enabled.
Dedicated mode also allows Cluster, but Pod placement alone does not restrict its cloud members.

The suite requires at least as many matching Ready, schedulable worker Nodes as `backend.replicas` before it creates the backend.
Required Pod anti-affinity places replicas on distinct selected Nodes.
Before creating the Gateway, the suite checks that EndpointSlices contain ready endpoints on those Nodes.
Local mode registers only Nodes with eligible local endpoints.
The operator must still verify the Amphora-to-NodePort path for the selected Nodes.

Validate each traffic policy separately when making a support claim.

### Exercise HTTP listener and reference changes

Set `scenarios.httpRouting: true` with both `kubernetes.expectedAPIServer` and `kubernetes.expectedClusterUID`.
The scenario reuses one Gateway and first adds logical listeners on its existing port.
For each expected parent, it checks the Gateway, listener section, port, and conditions for the current HTTPRoute generation.
A request with the exact header, including its space and tab, must return the backend's echo.
While that route still forwards, the test records the status and body for an unmatched hostname on the same VIP and port.
It changes one whitespace character at a time and compares each response with both the recorded fallback and a fresh unmatched request.
The fallback can be HTTP 403, 404, or 503.
Removing one section ParentRef must preserve the other section's traffic.
For a Route with parents on different Gateways, use the [operator procedure](#operator-driven-validation).

Wildcard hostname checks accept one or several labels before the suffix and reject the bare suffix and unrelated hostnames.
PathPrefix checks accept `/echo` and `/echo/child` for `/echo` and reject `/echoes`.
Use the [operator procedure for long paths](#verify-long-paths-through-the-vip) to exercise a match that needs multiple Octavia rules.

The scenario then adds a physical HTTP listener on port `8080` alongside port `80`, replaces `8080` with `8081`, and restores the original listener set.
Requests verify that each hostname forwards only through its intended port.
Both listeners use the same Route rule and share its pool, health monitor, and members.
The test preserves the original load balancer, listener, Floating IP, pool, health monitor, and member IDs and confirms that the replaced listener is absent.
Approve the listener and L7 resource changes before execution.
Allow up to three physical listeners during replacement, one pool, one health monitor, and two members for a two-worker run.

Referenced frontend security groups must already allow approved runner traffic on ports `80`, `8080`, and `8081`.
With `OctaviaManaged` frontend security, Octavia owns the load balancer security groups and manages listener ingress.

The scenario moves the Route into a test namespace and changes the grant for its cross-namespace Service reference.
Without the grant, the parent stays accepted and reports `ResolvedRefs=False` with reason `RefNotPermitted`.
When the Namespace no longer matches the listener selector, the same parent reports `Accepted=False` with reason `NotAllowedByListeners` alongside `ResolvedRefs=True` for the authorized backend.
After grant revocation or namespace detachment, the request must match the recorded listener fallback.
The Core requirement for HTTP 500 after an invalid backend reference remains a separate [conformance gap](../ROADMAP.md#external-dependencies-and-controller-integration).
Adding a second positive weight for the same Service port must preserve VIP traffic and all owned resource IDs.
For a second backend with weight zero, it adds and revokes a grant and creates a selectorless ClusterIP Service.
At each change, it checks the Route's reference status, sends a request through the VIP to the active backend, and verifies that the owned OpenStack resources keep their IDs.
Removing and restoring the namespace selector label must detach and reattach the same Route, update the listener's route count, and restore VIP traffic.
It restores the original Route before later recovery checks and includes temporary objects in normal cleanup.

### Exercise fixed-hostname redirects

Set `scenarios.httpRedirect: true` and both Kubernetes cluster identity fields.
Choose an `openstack.microversion` of at least 2.9 that meets the class requirements.
The scenario changes the existing Route from forwarding to a 301 redirect, changes the target hostname and response to 302, and restores forwarding.
It verifies `Location`, escaped path and query preservation, unchanged Gateway infrastructure, and the absence of pools, members, and health monitors during redirect operation.
The client never follows the redirect or connects to the target hostname.
Set `scenarios.httpRedirectPrecedence: true` to add a more specific rule, check which redirect wins, and remove it to check that the broader rule still serves traffic.
This option temporarily uses one additional L7 policy and up to two L7 rules on the same load balancer.
Normal finalization checks cover removal of the graph.

This scenario creates no additional load balancer, but recreates the forwarding backend resources when restoring the Route.
Approve that resource lifecycle before execution.
It covers hostname replacement on HTTP listeners, not explicit scheme or port replacement, HTTPS termination, or precedence between concurrent forwarding and redirect rules.

### Exercise direct Endpoint backends

Use the existing configuration with these fields:

```yaml
backend:
  memberMode: Endpoint
  replicas: 2
  nodeSelector:
    e2e.example.test/backend: "true"
scenarios:
  endpointBackends: true
```

Provide both cluster identity fields and an approved Amphora-to-Pod network path before starting.
The path must also carry traffic and health checks for the replacement Pod address.
Omit `externalTrafficPolicy`, worker backend security groups, and the shared NodePort network test opt-in.
Do not combine this profile with `memberTransitions` or `localLifecycle`, which test worker NodePort behavior.
The Node selector controls workload placement rather than cloud member selection.

Endpoint mode uses a ClusterIP Service for the foundation checks.
The optional scenario reuses those Pods through a headless Service and then a selectorless Service with a manually managed EndpointSlice.
Both Pod members must pass the HTTP health monitor before the draining check begins.
A terminating endpoint with `serving: true` must retain its member ID at weight `0`.
The test then sets `serving: false`, waits for that member's removal, and restores the ready endpoint with a positive weight.
The restored member must pass the health monitor again.
It preserves unaffected member and parent resource IDs and checks HTTP traffic while another backend remains ready and after restoration.
The scenario restores the initial backend before recovery tests.
For Pod replacement, the test deletes one Pod of the run-owned Deployment and requires its replacement to have a different UID and IPv4 address.
It checks the named Service target port against the EndpointSlice port and Octavia member port, and sends a request through the VIP that must reach the new Pod.
Enable `httpRouting` in the same run to exercise listener replacement on this network before the foundation recovery and cleanup checks.
It uses the same load balancer and does not modify tenant routing, security groups, user Services, or existing EndpointSlices.
A local helper test does not establish that the selected CNI and return path work in OpenStack.

### Enable Local lifecycle checks

Set `scenarios.localLifecycle: true` to add class configuration and backend transition checks.
This profile requires `externalNetworkID: none`, Local traffic policy, an explicit Node selector, and both cluster identity fields.
It supports either project mode with the corresponding acknowledgement.
Update these fields in the existing configuration:

```yaml
kubernetes:
  expectedAPIServer: https://api.example.test:6443
  expectedClusterUID: 33333333-3333-4333-8333-333333333333
backend:
  replicas: 1
  externalTrafficPolicy: Local
  nodeSelector:
    e2e.example.test/backend: "true"
scenarios:
  localLifecycle: true
```

These are additions to the configuration, not a standalone file.
Use `replicas: 2` when two eligible workers are available.
The test does not provision workers or change Node labels.

The class checks use two configurations with the same approved subnets and different health monitor delays.
They change the first configuration and its GatewayClass reference, then verify that the existing Gateway keeps its frozen settings and cloud resource identities, including after controller restart.
A fresh route observation must issue no OpenStack mutations.
After deleting the first Gateway graph and confirming an empty ownership inventory, the test creates a Gateway for the second class.
This uses two sequential load balancer lifecycles with at most one load balancer at a time.
Approve both lifecycles before running the profile.
It does not test simultaneous Gateways on different topologies.

| Backend replicas | Transition check |
| --- | --- |
| `1` | Run the class configuration and restart checks without a member transition. |
| `2` | Run the member transition checks described below. |

### Enable member transition checks

Set `scenarios.memberTransitions: true` to run the two-worker transition without the additional class lifecycles.
Use two backend replicas, a Node selector matching exactly two eligible workers, and both cluster identity fields.
Local supports either project mode.
Cluster requires a dedicated project or the shared network test opt-in, and the selected workers must be exactly the cluster's two eligible workers.
The runner checks this before creating a Gateway graph.

The scenario scales backend replicas from two to one and back.
Local must remove one member and later add its replacement while preserving the surviving member.
Cluster must retain both members throughout.
Both preserve every parent resource ID and perform the normal cleanup audit.
The runner does not create, delete, relabel, or change the readiness of Nodes.

During the transition, the runner samples HTTP with fresh connections at the configured polling interval and records failed samples without retrying them away.
This tests the transition that retains a healthy backend, not arbitrary Node replacement or a general drain policy.
The cloud mutation budget is two attempts for Local and zero for Cluster.
The request admission budget is the configured QPS multiplied by the observation duration plus burst, with rounding to a whole request.
This bounds the complete observation window rather than measuring every subsecond burst.
The leader and controller process must remain unchanged so counters remain comparable.

## Run the suite

Check the configuration and environment without creating resources:

```sh
make test-e2e-preflight E2E_CONFIG="$PWD/.local/e2e-config/openstack.yaml"
```

This runs the runner with `--preflight-only`.
It checks local inputs, the selected cluster identity, installed CRDs, run identity collisions, credential projects, and the empty ownership audit scope.
It does not install a controller or create Kubernetes or OpenStack resources.
Image availability, creation permissions, quota, and data plane connectivity still require separate preparation or a live run.

Run the live suite with one command:

```sh
make test-e2e E2E_CONFIG="$PWD/.local/e2e-config/openstack.yaml"
```

The target builds the ownership audit, compiles the runner and tagged E2E suite, installs a controller dedicated to the run, and executes the live checks.
The runner selects `TestOpenStackE2E` in `test/e2e/openstack_e2e_test.go`.
The YAML file is the source of truth.
Inherited `GATEWAY_OPENSTACK_*` and `OS_*` variables do not override the generated test environment.

These local targets do not contact Kubernetes or OpenStack:

```sh
make test-e2e-unit
make test-e2e-compile
```

Live E2E remains opt-in and is not part of `make verify`.

### Recurring dedicated validation

`make test-e2e-recurring E2E_CONFIG=/absolute/private/path/openstack.yaml` resolves the configuration for Cluster and Local and runs them sequentially with separate identities.
It overrides only the backend traffic policy for each profile.
It requires a dedicated project, `scenarios.memberTransitions: true`, two selected workers, both cluster identity fields, no fixed `runID`, and `scenarios.localLifecycle` disabled.
Set `artifacts.root` to an existing absolute directory outside the checkout, including after resolving symlinks.
The second profile starts only after the first passes its audit and removes its controller installation.
Any failure or cancellation stops the sequence.

The workflow in `.github/workflows/openstack-e2e.yml` can run weekly or through manual dispatch.
It accepts only `main` in the project repository and remains disabled unless the repository variable `OPENSTACK_E2E_ENABLED` is `true`.
Configure the protected `openstack-e2e` environment and one dedicated Linux runner carrying the `openstack-e2e` label.
That runner must have the approved API and VIP connectivity, tools, credentials, and immutable images described above.
Set `OPENSTACK_E2E_CONFIG` to a private configuration file outside the checkout on persistent storage.
Keep the configuration path stable so successive jobs use the same pending marker.

Before checkout, the workflow creates an exclusive `<config-path>.pending` directory.
It retains that marker and any private test logs if checkout, setup, testing, or cleanup fails.
A later job refuses to start while the marker exists, and raw logs are not uploaded to GitHub.
After failure, follow the recovery procedure below and confirm the owned graph and installation are absent before removing the marker.
Changing the configuration path or replacing the runner's persistent storage is not a cleanup procedure.
Successful jobs remove the marker and keep the per-run reports in `artifacts.root`.

## Installation and isolation

Before creating objects, the runner validates the configuration, cluster identity, installed CRDs, unused run identity, and the authenticated project of both credentials.
It requires a complete, empty ownership audit for the exact controller name and cluster ID.
These scope checks do not restrict the credential's OpenStack permissions.

The runner creates its controller installation with unique names and create-only writes.
It verifies the installation identities, immutable configuration and credential inputs, expected image digest, two Ready controller Pods, and a live leader Lease before testing the Gateway graph.
After successful graph finalization and an empty audit, it removes only installation objects whose UID and run annotation still match the recorded inventory.
Deletion uses UID preconditions.

## Foundation checks

The automated run covers the following checks:

1. Validate the pinned Gateway API bundle and the run-scoped controller installation.
2. Create an isolated backend using the configured member mode.
3. Wait for the expected GatewayClass, Gateway, listener, and HTTPRoute status.
4. Require the active ownership audit to find both durable bindings and only matched OpenStack resources.
5. Send HTTP traffic through the address published in Gateway status.
6. Delete the current leader Pod and verify recovery with the same ownership inventory.
7. Stop and restore the controller Deployment and verify cold restart recovery.
8. Trigger a semantically equivalent HTTPRoute update and verify a fresh Octavia observation with no OpenStack mutation.
9. Delete HTTPRoute, Gateway, GatewayClass, and the workload Namespace in dependency order and wait for finalization.
10. Require the scoped ownership audit to return to its empty baseline.

The no-op check reads metrics from the current leader through the Kubernetes API.
It requires the OpenStack mutation counter to remain unchanged and the Octavia GET observation counter to increase while the leader and controller process remain stable.

The optional network scenarios inject only the approved owned-FIP detachment or deletion.
The runner does not inject quota, timeout, rate limiting, Octavia failure, blocked finalization, or referenced-security rule faults.
Keep these rows `Not run` in the automatic report.
Record client fault tests separately. Use a dedicated project for quota changes and an isolated Octavia deployment for service outages.
Unit, adapter, or envtest coverage does not turn an OpenStack E2E row into a pass.

## Operator-driven validation

Use these procedures for checks that require an operator or additional cloud resources.
Record their results separately from the automatic E2E report.
Use an operator-controlled installation and fixtures at the recorded revision, with the same exact project, controller, cluster, Gateway, and Route identities used by the ownership audit.
Do not assume the automatic runner can pause or resume around these operations.

Before each case, record the resource identities, active audit, status, traffic result, and relevant API counters privately.
Approve the specific fault, its restoration step, and any additional resources.
Inject one fault at a time and compare unchanged resources by identity, not by name alone.
After restoring the fault, verify traffic and status recovery, perform normal Kubernetes deletion, and require an empty owned inventory before removing the installation.
Retain the controller and bindings if finalization remains blocked.

| Case | Controlled operation | Required observations and restoration |
| --- | --- | --- |
| Node readiness | On an approved worker in a dedicated test cluster, stop its kubelet long enough for real readiness loss. Keep a second worker available. | In Local NodePort mode, remove only the ineligible member, preserve the surviving member and parent IDs, and retain reachable traffic. Restart the kubelet and verify readiness and member restoration. Pod scaling alone does not cover this case. |
| Worker replacement | Ask the cluster operator to replace one approved worker through its existing lifecycle manager. This requires separate VM creation and deletion approval. | Observe the old Node and member disappearing and the new eligible Node joining. Preserve the other worker and Gateway resources. Restore the intended worker count before cleanup. |
| One HTTPRoute with two Gateways | Create two test Gateways and one HTTPRoute with a parent on each. Allow two concurrent load balancers. | Check both parent conditions, listener attachment counts, and HTTP responses at each VIP. Remove one parent and check that its forwarding resources disappear while the other parent retains its resource IDs and serves traffic. Delete the fixtures and audit both graphs. |
| Simultaneous topologies | Use two approved, existing class topologies and allow at most two test load balancers. Create both Gateways concurrently. | Verify each graph uses its own topology and traffic path. Update and delete one while checking the other's traffic and resource IDs, then remove the second. Do not create networks or modify shared security groups. |
| Owned child deletion | Stop only the test controller. Verify the child's full ownership and parent relationship, then delete one owned L7 rule or member. | Restart the controller and require recreation of only the missing child, unchanged sibling and parent IDs, restored traffic, and successful finalization. |
| Blocked finalization | Use an isolated test controller to return an error for DELETE of one verified test-owned load balancer. Delete its Gateway normally. | Keep finalizers and bindings, publish stable diagnostics, and bound retries. Remove the fault and verify graph absence before finalizer removal. Never remove a finalizer manually. |
| API timeout and rate limiting | Scope an endpoint fault mechanism to the test controller's requests. Delay a selected response beyond its configured timeout or return HTTP 429 with `Retry-After`. | Measure retries and request spacing without load generation. An uncertain create must recover through ownership discovery. Restore normal responses and verify convergence without duplicate owned resources. Record these as injected API failures, not proof of a real cloud overload. |
| Quota failure | In an empty dedicated project, set the load balancer quota to zero and create one Gateway. Raise the limit to one to allow recovery. To test Floating IP quota, restrict only that quota on a separate run. | Record the API error, condition and retry interval. Octavia can return HTTP 403 for either quota or authorization. Verify that the same Gateway recovers, then delete it and restore the original quota. |
| Octavia service outage | In an isolated Octavia deployment, start with a programmed Gateway and one private VIP. Have the operator interrupt the selected service while a Route update is pending. | Observe API availability, the controller's diagnostics, and traffic through the existing VIP independently. Restore the service, verify that the pending update reaches the backend, and check cleanup. This case needs no second load balancer. |
| Failed Octavia resource | In an isolated deployment, have the operator induce a provisioning failure on the test load balancer. | Confirm its `provisioning_status` is `ERROR`, record the controller diagnostic and traffic separately, and verify recovery or cleanup after the underlying fault is resolved. |
| Referenced security repair | Remove the required NodePort rule from a test group, restore it, then detach and reattach only that group on one worker. Preserve all existing associations. | Check the HTTPRoute condition after each removal. After each repair, require the same member and load balancer to serve traffic. Other groups on the worker may still allow traffic while the prerequisite is missing. |
| Backend traffic interruption | Give a dedicated backend port one security group with a single ingress rule that permits member traffic and health checks. Remove and restore that rule. | Use fresh VIP connections to observe the backend response, the loss of that response, and recovery. Check the member's operating status at each step and verify that the same backend process answers after repair. |
| Gateway API bundle mismatch | In a dedicated test cluster, save the CRD metadata and change one bundle-version annotation to a mismatching value. | Require `SupportedVersion=False`, no provisioning or repair, and working finalization. Restore the annotation and verify recovery. This checks mismatch handling, not a real upgrade to another supported bundle. |

### Verify long paths through the VIP

Use one test Gateway with one HTTP listener, one exact hostname, one HTTPRoute with a single match and one Service backend.
Use an Exact match on `/control` and a backend that returns an identifiable HTTP 200 response on arbitrary paths, such as `agnhost netexec`.
Budget for two L7 policies and twelve rules on the existing listener.
In a shared project, check current quota usage and get approval before starting this manual test.

On a client that can reach the private VIP, set `vip_url` to the listener URL and `test_host` to the test hostname.
Generate a 1,024-character path and a replacement that differs only in its last byte.

```sh
long_path=$(python3 -c 'print("/" + "a" * 500 + "%41" + "b" * 520)')
replacement=${long_path%?}c
probe() {
  curl --silent --show-error --path-as-is --globoff --noproxy '*' --max-time 5 \
    --header "Host: $test_host" --write-out '\nHTTP %{http_code}\n' "$vip_url$1"
}
```

1. Run `probe /control` and `probe /unmatched`.
   Record the backend marker and the unmatched frontend's status and body so you can distinguish their responses.
2. Change the existing Route's path to `Exact` with value `$long_path`.
   After the Route reports `Accepted=True` and `ResolvedRefs=True` for its current generation, wait for the VIP to serve the backend on `$long_path` and `$long_path?q=1`.
   Requests for `$replacement`, `$long_path/child`, and the path with `%41` decoded to `A` must return the unmatched response.
3. Change the same match to `PathPrefix`.
   Verify that both `$long_path` and `$long_path/child` reach the backend and that `${long_path}suffix/child` returns the unmatched response.
   Check the scoped audit for two owned policies and twelve rules.
4. Replace the prefix with `$replacement`.
   Probe `${long_path%?}d` at low frequency during the update and check that it never reaches the backend.
   Once the replacement and its child reach the backend, the old path and its child must both return the unmatched response.
5. Restore the original Exact match on `/control`.
   Verify its traffic and the rejection of both long paths.
   Wait for the audit to show one policy and two rules and confirm the original load balancer, listener, pool, monitor, and members retain their IDs.
6. Delete the test Route and verify its policies and rules disappear.
   Finish normal Gateway cleanup and confirm the scoped ownership audit is empty.

Record the observed status for misses separately when checking the Gateway API requirement for a 404 response.

### Client fault tests

Build the test controller with `python3 test/e2e/lbfaults/build.py /path/to/test-controller`.
The default scenario exercises load balancer recovery.
Use `--scenario retry-after` for the HTTP 429 timing check or `--scenario fip-quota` for Floating IP allocation.
Give it a fresh private directory in `GATEWAY_E2E_FAULT_DIR` and a `scope.json` that contains `openStackProjectID`, `clusterID`, `controller`, `gatewayNamespace`, `gatewayName`, and the fixture's actual `gatewayUID`.
Use a dedicated controller name and a single Gateway.
With the test writer stopped, confirm that the owned inventory is empty, create the Kubernetes fixture, and record the new Gateway UID.
Start the test controller as the only writer for that controller name.

#### Load balancer requests

The test client uses a 350 ms request deadline and returns HTTP 429 on the next attempt.
It then forwards one create to Octavia and discards the successful response before the controller receives it.
Check the ownership discovery against an independent audit and the VIP response.
During deletion, verify the Gateway binding and finalizer while the client returns HTTP 503, then write the verified load balancer ID to `release-delete` in the same directory.
After finalization, check that the recorded load balancer is absent and the audit is empty.

#### HTTP 429 retry timing

Use one Gateway with a private VIP.
The test transport returns HTTP 429 with `Retry-After: 2` on the first load balancer create so that the production client receives the header.
The fixture immediately attempts to list load balancers scoped to the test Gateway through the same client.
Check that the client holds this read locally and that the first request forwarded to Octavia and the next create both occur after the two seconds expire.
Check that just one create reaches Octavia, that the Gateway serves the expected backend through the VIP, and that normal deletion leaves an empty ownership audit.

#### Floating IP quota

Use a class that allocates a Floating IP and a project with room for one test address.
The test client returns a Neutron `OverQuota` response on allocation while other requests reach their usual endpoints.
When the Gateway reports `Programmed=False` with reason `NoResources`, check the quota message and Warning Event.
Verify that the load balancer still exists and that no Floating IP belongs to the Gateway or is attached to its VIP port.
Independently verify the Gateway UID, VIP port, fixed VIP address, and external network.
Check quota headroom again, then atomically publish those values as `gatewayUID`, `portID`, `fixedIP`, and `externalNetworkID` in `release-fip.json` in the private directory.
Leave the Gateway unchanged while the controller retries.
Verify that it publishes the one allocated address and serves the intended backend through it.
After normal deletion, look up both recorded IDs and require an empty ownership audit.

#### Interrupted runs

If the test process stops, verify that the previous writer has exited.
Request deletion of the fixture Gateway with its recorded UID as a precondition and confirm that the Gateway is deleting or absent.
Start one normal controller with the same controller name, cluster ID, and project to finish cleanup.
Verify that the ownership audit is empty and that direct lookups of the recorded load balancer and any allocated Floating IP return HTTP 404.
If the Gateway is gone and either resource remains, retain its identity and follow the [operator recovery procedure](operator-recovery.md).

Where an endpoint fault mechanism or dedicated infrastructure is unavailable, leave the case unrun.
Do not install a fault mechanism on a shared OpenStack service or weaken TLS verification to redirect its clients.
Recurring Cluster and Local validation uses the existing scheduled runner in an approved dedicated environment and retains normal leak checks.

## Audit and evidence limits

The ownership audit is required in both project modes.
It observes resources in the exact controller name and cluster ID scope before, during, and after the scenario.
It does not establish project-wide cleanup or authorize deletion.
See the [ownership audit contract](design/architecture.md#ownership-audit) for its discovery limits.

The runner writes `report.json` and `report.md` in a new artifact directory.
They record the tested artifact, configuration summary, check results, and aggregate audit and metrics evidence without cloud resource IDs or backend selector values.
Failures retain a fixed classification and the failed check, while raw API and audit errors remain excluded from the report.
Review them under the [publication policy](../CONTRIBUTING.md#test-evidence-and-publication) before sharing.

The overall result is `Passed` only when every foundation check and selected lifecycle check passes, including active ownership evidence, finalization, and the post-test empty audit.
A failed assertion is `Failed`.
An optional check outside the run is `Skipped`.
A scenario that was not attempted or did not reach its assertion remains `Not run`.

## Summarize a run

Follow the [PR evidence policy](../CONTRIBUTING.md#test-evidence-and-publication).
For an OpenStack run, include the selected scenarios, project mode, Kubernetes and Gateway API versions, traffic policy, and the runner's path to the VIP or Floating IP.
Report finalization, the scoped audit, and the independent inventory comparison separately so the reader can tell which resources were checked.
Include dates when comparing manual runs and describe the CNI or service versions when they explain a result.

## Failure and cleanup

If local validation, project authentication, or the pre-install audit fails, the runner stops without installing the controller.
If installation fails before it attempts to create the Deployment, it removes a partial installation only when every object still has the UID and run annotation it recorded.
Once it attempts to create the Deployment, it does not run automatic controller cleanup after a create, rollout, suite, audit, or cancellation failure.
The remaining controller objects and clouds Secret stay available for investigation and finalization.

Do not remove the retained controller, revoke its credential, force a finalizer, or delete an OpenStack resource by name.
Follow the [operator recovery guide](operator-recovery.md) and use the read-only audit until the owned graph is confirmed absent.
Do not reuse the run ID while any retained object or report remains.

After a successful run, compare a redacted project-wide final inventory with the starting inventory.
In shared mode, review concurrent differences with the project users and record any change that cannot be attributed.
The runner does not delete an OpenStack project, application credential, network, or unrelated resource.

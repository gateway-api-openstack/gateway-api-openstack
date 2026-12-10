# Gateway API conformance

The target is Gateway API v1.6.1 Standard Channel and the `GATEWAY-HTTP` profile.
Its [Core feature set](https://github.com/kubernetes-sigs/gateway-api/blob/v1.6.1/conformance/utils/suite/profiles.go) contains Gateway, HTTPRoute, and ReferenceGrant, including HTTPS termination for HTTPRoute.
The opt-in runner in `test/conformance` uses the pinned upstream suite without changing its fixtures.
The [compatibility record](providers/compatibility.md#evidence-matrix) lists individual diagnostics and the [roadmap](../ROADMAP.md#external-dependencies-and-controller-integration) lists the outstanding Core behavior.

## Prepare the suite

Use a dedicated Kubernetes cluster and OpenStack project for this runner.
Install the pinned Standard CRDs and a controller with an accepted GatewayClass configured for Endpoint mode.
Verify that the runner can reach the Gateway VIP and that Amphora can reach the Pod backends.
The common [upstream fixture](https://github.com/kubernetes-sigs/gateway-api/blob/v1.6.1/conformance/base/manifests.yaml) creates four Gateways, including one that must serve HTTPS.
The [hostname intersection test](https://github.com/kubernetes-sigs/gateway-api/blob/v1.6.1/conformance/tests/httproute-hostname-intersection.yaml) adds two Gateways while the original four still exist.
At one load balancer per Gateway, allow for at least six load balancers plus their listeners, pools, Amphora instances, and ports.
Selecting a single test still runs the upstream setup.

The current controller cannot program the HTTPS fixture or declare all required Core features.
Use [targeted E2E checks](testing-openstack-e2e.md#validate-changes-incrementally) to investigate implemented behavior in a shared project.
A diagnostic that adapts the fixtures does not produce a profile result.

## Run the pinned suite

The runner verifies the configured Kubernetes context, API server, cluster UID, GatewayClass ownership, Gateway API bundle, and absence of fixture namespaces and classes.
It then reserves `gateway-api-openstack-conformance` to prevent competing runs.
The dedicated environment settings below record operator approval.
Check quota and connectivity before enabling them.

Create a private configuration with values for the test environment.

```yaml
formatVersion: v1alpha1
mode: diagnostic
kubeconfig: /absolute/private/kubeconfig
context: conformance
expectedAPIServer: https://kubernetes.example.test:6443
expectedClusterUID: replace-with-kube-system-uid
dedicatedCluster: true
dedicatedOpenStackProject: true
acceptUpstreamResourceFootprint: true
gatewayClassName: openstack-conformance
controllerName: gateway-api-openstack.github.io/gateway-api-openstack
artifactsDirectory: /absolute/private/results/run-001
implementation:
  organization: gateway-api-openstack
  project: gateway-api-openstack
  url: https://github.com/gateway-api-openstack/gateway-api-openstack
  version: replace-with-tested-revision
  contact:
    - https://github.com/gateway-api-openstack/gateway-api-openstack/issues
diagnostic:
  evaluationFeatures:
    - Gateway
    - HTTPRoute
    - ReferenceGrant
```

Diagnostic mode evaluates the full Core profile when `diagnostic.runTest` is omitted.
Set it to an upstream test's short name for a focused diagnostic, while retaining its unchanged setup.
Optional `timeoutConfig` fields use the upstream names and duration strings.
Use `mode: profile` without a `diagnostic` block to test the features advertised by GatewayClass, including all Core features and declared Extended features.
Profile mode rejects an incomplete Core declaration and does not allow increasing the upstream 30-second consistency limit.
After saving the upstream report, the runner checks that every required Core test and every test for the declared Extended features passed.
A missing result or a partial report fails this check.
Profile mode rejects Go subtest filters before creating any fixtures.

Use the following command to check the [Core test inventory](../test/design/core-mapping.json) against the pinned upstream source, compile the runner, and run its unit tests without a cluster.

```sh
make test-core-mapping test-conformance-unit test-conformance-compile
```

After approving the environment and resource budget, run the suite.

```sh
make test-conformance CONFORMANCE_CONFIG=/absolute/private/conformance.yaml
```

The artifact directory must be new.
The runner stores `upstream-report.yaml` without changing the suite's report and records the mode, configuration, Go test outcome, report consistency, and cleanup result separately in `run.yaml`.
If upstream setup fails, the runner records the failure in `run.yaml` without a profile report.
Keep these artifacts private under the publication policy, including any Kubernetes or cloud identifiers in test output.

Upstream cleanup runs before the runner checks that fixture namespaces and classes are absent.
That check does not replace the independent cloud ownership audit and leak checks.
Incomplete cleanup retains the run lock and requires operator recovery with the installed controller and credentials available.
Remove the lock only after verifying that the prior run's Kubernetes and owned cloud resources are absent.
Do not publish a conformance claim from a diagnostic run or an inconsistent report.

## Record conformance gaps

Keep exploratory records local under the [publication policy](../CONTRIBUTING.md#test-evidence-and-publication).
Record the controller revision, Gateway API version, environment, command, profile, selected features, and observed `GatewayClass.status.supportedFeatures`.
Include the original result, any fixture changes, and whether setup completed.
For a development build of Octavia, octavia-lib, or Amphora, retain the exact revision privately and identify the unreleased dependency in any public summary.

Report tests that ran as passed, failed, or skipped according to the upstream result.
Label a test that never started as unrun and explain any setup blocker.
For each gap, identify the failing assertion and whether the follow-up belongs in the controller, Octavia, the network setup, or the test harness.

## Publish results

For a Conformant listing, run the profile against an immutable version, with the controller's verified features declared in GatewayClass status.
The Phase 5 gate requires every Core test and every test for declared Extended features to pass.
The [upstream reporting rules](https://github.com/kubernetes-sigs/gateway-api/blob/main/conformance/reports/README.md) and [conformance policy](https://gateway-api.sigs.k8s.io/docs/conformance/levels/) define eligible results, including whether partial reports are accepted.
Check the version window and skip limit in the [list generator](https://github.com/kubernetes-sigs/gateway-api/blob/main/tools/implist/main.go) and [report validation](https://github.com/kubernetes-sigs/gateway-api/blob/main/conformance/apis/v1/conformancereport.go) before a submission run.

Submit the unmodified suite report and [ImplementationListDetails](https://github.com/kubernetes-sigs/gateway-api/blob/main/conformance/list/implementations/README.md) upstream.
Follow the [entry procedure](https://gateway-api.sigs.k8s.io/docs/implementations/list/#adding-new-entries) and generate the list with `make update-implist` in the upstream repository.

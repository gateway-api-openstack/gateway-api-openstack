# Contributing to gateway-api-openstack

The project welcomes bug reports, test results, design discussions, and focused code changes.

Please read the [code of conduct](code-of-conduct.md) before participating.
Project roles and the decision process are described in [GOVERNANCE.md](GOVERNANCE.md).

## Before you start

Search the issue tracker before opening a new issue.
Use the bug report for a controller defect, the environment report for results from an Amphora cloud, and the feature request for a new behavior.

Small fixes can go straight to a pull request.
Changes to public APIs, ownership, resource mapping, or other contracts listed in the [ADR process](docs/design/adr/README.md) need a design issue and an accepted decision before implementation.

If you are looking for a first contribution, issues labeled `good first issue` should be possible without access to an OpenStack cloud.
Issues labeled `help wanted` are expected to have enough context for somebody outside the current maintainer group to pick them up.
Ask on the issue if that is not true.

## Set up a development environment

Clone the canonical project repository:

```sh
git clone https://github.com/gateway-api-openstack/gateway-api-openstack.git
cd gateway-api-openstack
```

Use `github.com/gateway-api-openstack/gateway-api-openstack` for imports within this module.

Use the Go version in `go.mod`.
Unit tests use fake Kubernetes clients or fake OpenStack HTTP servers and do not need cloud credentials.

Run the normal checks with:

```sh
make verify
make test-race
```

`make verify` runs the E2E helper tests and conformance runner unit tests without a cluster.

Controller tests that need API server behavior use envtest:

```sh
make envtest-assets
make test-envtest
```

The first command downloads the pinned Kubernetes control plane binaries.
The envtest suite installs the Gateway API Standard Channel CRDs pinned by this repository.
It does not run Octavia, send traffic, or provide Gateway API conformance evidence.

Run `make lint` when `golangci-lint` is installed.
Use `make fmt` for Go source formatting.
Do not run `make manifests`, `make generate`, or Kubebuilder scaffolding commands.
This repository consumes upstream Gateway API types and maintains its class configuration API, CRD, Kustomize, and RBAC files by hand.

Never put `clouds.yaml`, application credential secrets, tokens, certificates, private addresses, project IDs, or customer information in an issue, test fixture, log, or pull request.

## Make a change

Keep a pull request focused.
A refactor should normally be separate from a behavior change, especially in reconciliation, finalization, and ownership code.
Add the Apache 2.0 boilerplate from `hack/boilerplate` to new Go files.

When a reconciler starts reading or writing another Kubernetes resource, update both its RBAC markers and `config/rbac/cluster_role.yaml`.
Preserve status fields owned by other controllers.

Every cloud lifecycle change should cover the relevant create, converged no-op, restart, partial graph, external deletion, drift, ownership conflict, and repeated deletion cases.
Count mutating provider calls where a minimal diff is part of the contract.

## Package layout

The command packages wire dependencies.
The controller packages read Kubernetes objects, build desired state, and update status.
Gateway and HTTPRoute reconciliation use the same writer in `internal/controller/graph`, which serializes cloud changes for each Gateway UID.
Keep request state in a reconciliation scope and patch owned fields at the end of the request.
Use indexed event handlers to find affected objects and check ownership again in the writer before a mutation.

`internal/cloud` defines the desired graph and provider interfaces without Kubernetes or SDK types.
The OpenStack adapter in `internal/cloud/openstack` owns Gophercloud clients, observation, and mutation planning.
Its `octavia` and `neutron` packages implement service operations.
Its inventory and diagnostics packages expose read-only observations.
See the [architecture](docs/design/architecture.md) for how these boundaries protect ownership and recovery.

Keep unit tests and benchmarks beside the code they exercise.
Check the package's existing helpers before adding a fixture or fake.
Prefer a package-local helper and share it across packages only when callers rely on the same behavior, including failures and recorded calls.
Give each test its own mutable state and keep scenario-specific assertions in the test so readers can see the expected outcome.

Use the [Cluster API reconciler](https://github.com/kubernetes-sigs/cluster-api/blob/main/core/reconcilers/cluster/cluster_controller.go) as a reference for scopes and deferred patching, and [Cluster API Provider OpenStack](https://github.com/kubernetes-sigs/cluster-api-provider-openstack/tree/78ef68d5853a85e48e6f6bf69a353b3a1d073526/pkg/cloud/services) for service boundaries.

### Measure reconciliation changes

Run these benchmarks on the same machine and Go toolchain before and after the change.

```sh
go test -run '^$' -bench BenchmarkNodePortModel -benchmem ./internal/controller/httproute
go test -run '^$' -bench 'Benchmark(Node|EndpointSlice)EventFanout' -benchmem ./internal/controller/httproute
go test -run '^$' -bench BenchmarkWriterCoordination -benchmem ./internal/controller/graph
go test -run '^$' -bench BenchmarkGatewayGraphCalculation -benchmem ./internal/cloud/openstack/graph
```

The benchmarks measure model calculation, event handling, and writer coordination.
Measure rate limiter wait, Octavia pending duration, and traffic recovery in the target environment before increasing concurrency.
See [Kubernetes events and measurements](docs/design/architecture.md#kubernetes-events-and-measurements) for the controller metrics.

## Open a pull request

Fill in the pull request template and include:

- the user or operator problem
- the important design choices
- exact tests run
- relevant, redacted environment details when cloud behavior was tested
- API, ownership, compatibility, and conformance impact

All required CI checks must pass.
Follow the [test evidence policy](#test-evidence-and-publication) when summarizing validation.

Reviewers check correctness and test coverage.
Approvers check the wider API, ownership, compatibility, and project direction.
The root `OWNERS` file is the current source for those roles.
Until the project has more than one approver, independent maintainer approval is not always possible.
Record that limitation openly rather than adding inactive names.

## Test evidence and publication

Commit reusable tests, synthetic fixtures, and execution instructions that protect a continuing contract.
Keep temporary diagnostics, environment setup scripts, and timing experiments local unless they produce a reusable regression test or fix.
Judge a test by the behavior it protects, not the development phase that introduced it.

| Material | Location |
| --- | --- |
| Validation for an ordinary change | PR testing section with the commands, tested revision, results, cleanup, and unresolved failures. |
| Generated reports, logs, metrics, and resource snapshots | Ignored local storage or reviewed CI artifacts. Publish only the excerpt needed to explain the result. |
| Internal cloud and cluster names, private endpoints and IDs, populated configuration, and local image references | Private run records. |
| Credentials, tokens, kubeconfig, certificates, and credential-bearing output | Protected storage outside the report bundle. Never publish them. |
| Release compatibility and conformance claims | Reviewed public evidence with relevant versions, topology, an immutable public artifact identity, results, limitations, and durable links. |

For local tests, commands and results are enough.
Use the [OpenStack validation summary](docs/testing-openstack-e2e.md#summarize-a-run) for cloud runs and the [conformance gap guidance](docs/testing-conformance.md#record-conformance-gaps) for upstream diagnostics.
Identify uncommitted changes so a result is not attributed to an untested PR revision.
Include an earlier unresolved failure even when a later retry passed.
Link public CI when available, or state that the run was local and detailed evidence is retained privately.
Do not link private filesystem paths in public reviews.

Use `.local/` for private tools and notes that must survive `make clean`, and `_artifacts/` or `test-results/` for disposable output.
Git ignore rules do not restrict file access.
Retain evidence through review and any related investigation.
Pin test images by digest, but include the digest publicly only when the image is accessible and its identity matters to the claim or defect.

For shared OpenStack projects, compare independent inventories before and after a run before claiming cleanup is complete.
Summarize the outcome and attribution limits without publishing tenant inventories or other users' resource counts.
CI artifacts may be public and may expire, so review their contents and access settings before uploading.
Preserve release evidence while the project relies on the claim it supports.
The [release guide](docs/releasing.md) defines the publication workflow.

These practices follow the separation of PR summaries and test artifacts used by [Cluster API](https://github.com/kubernetes-sigs/cluster-api/blob/main/CONTRIBUTING.md#triaging-pr-or-periodic-test-failures), [CAPO](https://cluster-api-openstack.sigs.k8s.io/development/ci#prow), and [cloud-provider-openstack](https://github.com/kubernetes/cloud-provider-openstack/blob/master/tests/ci-occm-e2e.sh).
The restrictions on internal cloud names and local image references are this project's policy.
[Prow's artifact guidance](https://docs.prow.k8s.io/docs/components/pod-utilities/) explains the exposure of public logs and uploaded files.

## Documentation

Write documentation in U.S. English and use the Kubernetes documentation style: direct sentences, sentence case headings, and standard Kubernetes and Gateway API terminology.
Describe current behavior separately from planned behavior.
Put each complete sentence on its own source line without wrapping it to a fixed width.
Preserve code blocks, tables, and syntax-significant indentation.
Do not use “supported,” “conformant,” or “production-ready” unless the matching evidence is published.

## License

By contributing, you agree that your contribution is licensed under the [Apache License 2.0](LICENSE).
The project does not currently run the CNCF CLA bot.
A future move into a community organization may require contributors to complete that organization's contribution process.

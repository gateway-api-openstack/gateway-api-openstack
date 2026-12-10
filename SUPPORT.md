# Support

gateway-api-openstack is pre-alpha, with no supported production release or guaranteed response time.
Use a disposable OpenStack project for development or follow the [shared project E2E procedure](docs/testing-openstack-e2e.md).

## Ask for help

Open a [project issue](https://github.com/gateway-api-openstack/gateway-api-openstack/issues) for questions about Gateway or HTTPRoute reconciliation, NodePort or Endpoint forwarding, or cleanup of controller-owned resources.
Include the controller revision, a redacted description of the problem, and the environment details requested by the issue template.
Keep credentials, private addresses, project IDs, customer data, and raw provider responses out of public reports.
Use the [security policy](SECURITY.md) to report a suspected vulnerability and the [code of conduct](code-of-conduct.md) to report a conduct incident.

Contact your OpenStack operator for problems with network routing, security groups, quotas, or Octavia service health.
For Services of type `LoadBalancer`, OCCM, Cinder CSI, or Manila CSI, contact [cloud-provider-openstack](https://github.com/kubernetes/cloud-provider-openstack).
The [Gateway API project](https://gateway-api.sigs.k8s.io/) handles questions about the API specification.

## Compatibility

The [compatibility record](docs/providers/compatibility.md) lists the controller behaviors tested on Amphora and the limits of that evidence.
Flags, annotations, and report formats may change during development.
Breaking changes require release notes with an upgrade and cleanup path.

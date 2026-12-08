"""Build an opt-in fault-injection controller without modifying production sources."""
import argparse
import json
from pathlib import Path
import subprocess
import tempfile


def replace_once(source, old, new):
    if source.count(old) != 1:
        raise ValueError("controller source changed; review the E2E build overlay")
    return source.replace(old, new)


def octavia_overlay(text):
    text = replace_once(text, '// LoadBalancer includes',
                        'var E2EFaultRun *lbfaults.Run\n\n// LoadBalancer includes')
    text = replace_once(text, 'return result.LoadBalancers, nil', '''
    candidates := make([]*loadbalancers.LoadBalancer, len(result.LoadBalancers))
    for i := range result.LoadBalancers {
        candidates[i] = &result.LoadBalancers[i].LoadBalancer
    }
    if err := E2EFaultRun.Observe(opts, candidates); err != nil { return nil, err }
    return result.LoadBalancers, nil''')
    text = replace_once(text, 'loadbalancers.Create(ctx, s.client, opts).Extract()',
                        'E2EFaultRun.Create(ctx, s.client, opts, opts.Tags)')
    return replace_once(text, 'loadbalancers.Delete(ctx, s.client, id, nil).ExtractErr()',
                        'E2EFaultRun.Delete(ctx, s.client, id)')


def neutron_overlay(text):
    text = replace_once(text, '// ListFloatingIPs lists',
                        'var E2EFaultRun *lbfaults.FIPQuota\n\n// ListFloatingIPs lists')
    return replace_once(text, 'floatingips.Create(ctx, s.client, opts).Extract()',
                        'E2EFaultRun.Create(ctx, s.client, opts)')


def build(output, scenario="lb-recovery"):
    root = Path(__file__).resolve().parents[3]
    module = 'github.com/gateway-api-openstack/gateway-api-openstack'
    fault_import = f'"{module}/test/e2e/lbfaults"'
    main = root / "cmd/openstack-gateway-controller/main.go"
    providers = root / "internal/cloud/openstack"
    def add_import(source):
        return replace_once(source.read_text(), 'import (', 'import (\n' + fault_import)

    imports = fault_import
    if scenario == "retry-after":
        service = providers / "octavia/loadbalancer.go"
        wire = providers / "clients/client.go"
        edits = {
            wire: replace_once(add_import(wire), 'next:    transport,',
                               'next:    lbfaults.RetryAfterWire{Next:transport},'),
            service: replace_once(add_import(service), 'loadbalancers.Create(ctx, s.client, opts).Extract()',
                                  'lbfaults.CreateRetryAfterLB(ctx, s.client, opts, opts.Tags)'),
        }
        setup = """
        faults, err := lbfaults.InstallRetryAfter(os.Getenv("GATEWAY_E2E_FAULT_DIR"), serviceClients.ProjectID, clusterID, controllerName, serviceClients.LoadBalancer)
        if err != nil { return err }
        defer faults.Close()
        """
    else:
        if scenario == "fip-quota":
            provider, source, opener, patch = "neutron", "floatingip.go", "OpenFIPQuota", neutron_overlay
        else:
            provider, source, opener, patch = "octavia", "loadbalancer.go", "Open", octavia_overlay
        imports += f'\n"{module}/internal/cloud/openstack/{provider}"'
        setup = f"""
        faults, err := lbfaults.{opener}(os.Getenv("GATEWAY_E2E_FAULT_DIR"), serviceClients.ProjectID, clusterID, controllerName)
        if err != nil {{ return err }}
        defer faults.Close()
        {provider}.E2EFaultRun = faults
        """
        service = providers / provider / source
        edits = {service: patch(add_import(service))}

    anchor = "controllerConfig.OpenStackProjectID = serviceClients.ProjectID"
    main_text = replace_once(main.read_text(), 'import (', 'import (\n' + imports)
    edits[main] = replace_once(main_text, anchor, setup + anchor)
    with tempfile.TemporaryDirectory() as scratch:
        d = Path(scratch)
        replacements = {}
        for source, text in edits.items():
            file = d / source.name
            file.write_text(text)
            replacements[str(source)] = str(file)
        overlay = d / 'overlay.json'
        overlay.write_text(json.dumps({'Replace': replacements}))
        subprocess.run(['go', 'build', '-trimpath', '-ldflags=-s -w', '-tags=e2e',
                        '-overlay', str(overlay), '-o', str(output.resolve()),
                        './cmd/openstack-gateway-controller'], cwd=root, check=True)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("output", type=Path)
    parser.add_argument("--scenario", choices=("lb-recovery", "fip-quota", "retry-after"), default="lb-recovery")
    args = parser.parse_args()
    build(args.output, args.scenario)

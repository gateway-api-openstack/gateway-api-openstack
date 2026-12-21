/*
Copyright 2026 The gateway-api-openstack Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package graph

import (
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/gateway-api-openstack/gateway-api-openstack/internal/cloud"
	"github.com/gateway-api-openstack/gateway-api-openstack/internal/cloud/openstack/internal/openstacktest"
	"github.com/gophercloud/gophercloud/v2/openstack/loadbalancer/v2/l7policies"
)

func TestPoolFreeRoutePolicyCleanupPreservesOtherRoutes(t *testing.T) {
	server, spec, policyID, ruleID := poolFreeRouteGraphFixture(t)
	want := server.ids()
	want["l7policies"] = slices.DeleteFunc(want["l7policies"], func(id string) bool { return id == policyID })
	want["rules"] = slices.DeleteFunc(want["rules"], func(id string) bool { return id == ruleID })
	spec.Routes[1].Disposition = cloud.GraphDelete
	spec.Routes[1].Spec.Rules = nil
	before := server.mutations
	convergeKeyedGraph(t, server, spec)
	if got := server.ids(); !reflect.DeepEqual(got, want) {
		t.Fatalf("pool-free Route cleanup changed surviving resources: got=%v want=%v", got, want)
	}
	// The only writes disable the response policy, delete its predicate, and
	// delete the policy. Octavia renumbers the survivor without another PUT.
	if mutations := server.mutations - before; mutations != 3 {
		t.Fatalf("cleanup performed %d mutations, want three response-policy operations", mutations)
	}
	before = server.mutations
	convergeKeyedGraph(t, server, spec)
	if server.mutations != before {
		t.Fatal("repeated cleanup mutated the surviving graph")
	}
}

func TestGatewayCleanupFindsPoolFreePolicyWithoutRouteInput(t *testing.T) {
	server, spec, _, _ := poolFreeRouteGraphFixture(t)
	spec.Gateway.Disposition = cloud.GraphDelete
	spec.Routes = nil
	convergeKeyedGraph(t, server, spec)
	for resource, items := range server.items {
		if len(items) != 0 {
			t.Fatalf("%s remains after Gateway cleanup: %v", resource, items)
		}
	}
	before := server.mutations
	convergeKeyedGraph(t, server, spec)
	if server.mutations != before {
		t.Fatal("repeated Gateway cleanup mutated an absent graph")
	}
}

func TestPoolFreePolicyConflictsBlockAllGraphMutations(t *testing.T) {
	for _, test := range []struct {
		name  string
		alter func(*keyedGraphServer, string, string)
	}{
		{name: "foreign policy", alter: func(server *keyedGraphServer, policyID, _ string) {
			server.items["l7policies"][policyID]["tags"] = []any{"owned-by=another-controller"}
		}},
		{name: "foreign predicate", alter: func(server *keyedGraphServer, _, ruleID string) {
			server.items["rules"][ruleID]["tags"] = []any{"owned-by=another-controller"}
		}},
		{name: "duplicate policy", alter: func(server *keyedGraphServer, policyID, _ string) {
			duplicate := cloneTestMap(server.items["l7policies"][policyID])
			duplicate["id"] = "duplicate-policy"
			server.items["l7policies"]["duplicate-policy"] = duplicate
		}},
		{name: "duplicate predicate", alter: func(server *keyedGraphServer, _, ruleID string) {
			duplicate := cloneTestMap(server.items["rules"][ruleID])
			duplicate["id"] = "duplicate-rule"
			server.items["rules"]["duplicate-rule"] = duplicate
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			server, spec, policyID, ruleID := poolFreeRouteGraphFixture(t)
			test.alter(server, policyID, ruleID)
			// A surviving pool needs repair, but a conflict anywhere in the
			// graph must prevent both that repair and response-policy cleanup.
			for _, pool := range server.items["pools"] {
				pool["admin_state_up"] = false
			}
			spec.Routes[1].Disposition = cloud.GraphDelete
			spec.Routes[1].Spec.Rules = nil
			before := server.mutations
			provider := newTestProvider(t, ServiceClients{ProjectID: "project-a", LoadBalancer: openstacktest.ServiceClient(server)}, ProviderConfig{})
			_, err := provider.ReconcileGatewayGraph(t.Context(), spec)
			if !errors.Is(err, cloud.ErrOwnershipConflict) || server.mutations != before {
				t.Fatalf("Route cleanup crossed an ownership conflict: error=%v mutations=%d", err, server.mutations-before)
			}
			spec.Gateway.Disposition = cloud.GraphDelete
			spec.Routes = nil
			_, err = provider.ReconcileGatewayGraph(t.Context(), spec)
			if !errors.Is(err, cloud.ErrOwnershipConflict) || server.mutations != before {
				t.Fatalf("Gateway cleanup crossed an ownership conflict: error=%v mutations=%d", err, server.mutations-before)
			}
		})
	}
}

// poolFreeRouteGraphFixture changes only the fake cloud's observed state. It
// exercises recovery of owned policies without enabling response provisioning.
func poolFreeRouteGraphFixture(t *testing.T) (*keyedGraphServer, cloud.GatewayGraphSpec, string, string) {
	t.Helper()
	identity := openstacktest.Identity(t)
	spec := multipleRouteSpec(identity)
	for i := range spec.Routes {
		spec.Routes[i].Spec.Gateway = cloud.GatewayState{}
	}
	spec.Routes[1].Spec.Rules[0].Matches[0].PathValue = "/error"
	server := newKeyedGraphServer(t, identity)
	convergeKeyedGraph(t, server, spec)
	ruleID := server.find("rules", func(rule map[string]any) bool { return rule["type"] == "PATH" && rule["value"] == "/error" })
	if ruleID == "" {
		t.Fatal("response-policy fixture has no path predicate")
	}
	policyID := server.items["rules"][ruleID]["l7policy_id"].(string)
	policy := server.items["l7policies"][policyID]
	poolID := policy["redirect_pool_id"].(string)
	for _, kind := range []string{"members", "healthmonitors"} {
		for id, item := range server.items[kind] {
			if item["pool_id"] == poolID {
				delete(server.items[kind], id)
			}
		}
	}
	delete(server.items["pools"], poolID)
	delete(policy, "redirect_pool_id")
	policy["action"] = string(l7policies.ActionReject)
	return server, spec, policyID, ruleID
}

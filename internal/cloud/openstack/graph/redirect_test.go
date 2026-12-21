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
	"context"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"testing"

	"github.com/gateway-api-openstack/gateway-api-openstack/internal/cloud"
	"github.com/gateway-api-openstack/gateway-api-openstack/internal/cloud/openstack/internal/openstacktest"
)

func TestRedirectGraphLifecyclePreservesOtherListener(t *testing.T) {
	identity := openstacktest.Identity(t)
	spec := completeGraphSpec(identity)
	spec.Routes[0].Spec.Gateway = cloud.GatewayState{}
	first := spec.Routes[0].Spec.Rules[0]
	secondListener := cloud.ListenerKey{Protocol: cloud.HTTPProtocol, Port: 8080}
	spec.Gateway.Spec.Listeners = append(spec.Gateway.Spec.Listeners, cloud.ListenerSpec{Key: secondListener})
	spec.Routes[0].Spec.Rules = append(spec.Routes[0].Spec.Rules, cloud.RouteRuleSpec{
		Index: 1, Members: slices.Clone(first.Members),
		Matches: []cloud.RouteMatchSpec{{Listener: secondListener, PathType: cloud.PathMatchPrefix, PathValue: "/"}},
	})
	setRuleRedirect(&spec.Routes[0].Spec.Rules[0], "http://new.example.test", http.StatusFound)
	server := newKeyedGraphServer(t, identity)
	convergeKeyedGraphAtVersion(t, server, spec, "2.9")
	if len(server.items["pools"]) != 1 || len(server.items["healthmonitors"]) != 1 {
		t.Fatalf("redirect created a backend: %v", server.ids())
	}
	backendID := server.findKey("pools", "rule/1")
	before := server.ids()
	for _, policy := range server.items["l7policies"] {
		key, _ := testStoredKey(policy)
		if key.RuleIndex == 0 && (policy["action"] != "REDIRECT_PREFIX" ||
			policy["redirect_prefix"] != "http://new.example.test" || policy["redirect_http_code"] != float64(302)) {
			t.Fatalf("redirect policy = %#v", policy)
		}
		if key.RuleIndex == 0 {
			// The fake retains fields until the serialized update clears them.
			// Exercise an obsolete field instead of relying on API sanitization.
			policy["redirect_url"] = "http://obsolete.example.test"
		}
	}
	setRuleRedirect(&spec.Routes[0].Spec.Rules[0], "http://replacement.example.test:8080", http.StatusMovedPermanently)
	convergeKeyedGraphAtVersion(t, server, spec, "2.9")
	if !reflect.DeepEqual(before, server.ids()) {
		t.Fatalf("redirect update replaced resource identities: before=%v after=%v", before, server.ids())
	}
	for _, policy := range server.items["l7policies"] {
		key, _ := testStoredKey(policy)
		if key.RuleIndex == 0 && (policy["redirect_prefix"] != "http://replacement.example.test:8080" ||
			policy["redirect_http_code"] != float64(301) || policy["redirect_url"] != nil || policy["redirect_pool_id"] != nil) {
			t.Fatalf("redirect update did not apply: %#v", policy)
		}
	}
	// Reuse the same rule and policy slots when changing between actions.
	spec.Routes[0].Spec.Rules[0].Members = slices.Clone(first.Members)
	for i := range spec.Routes[0].Spec.Rules[0].Matches {
		spec.Routes[0].Spec.Rules[0].Matches[i].Redirect = nil
	}
	convergeKeyedGraphAtVersion(t, server, spec, "2.9")
	if len(server.items["pools"]) != 2 || server.items["pools"][backendID] == nil {
		t.Fatalf("forwarding transition changed unrelated backend: %v", server.ids())
	}
	if !slices.Equal(before["l7policies"], server.ids()["l7policies"]) {
		t.Fatal("action transition replaced policy identities")
	}
	for _, policy := range server.items["l7policies"] {
		key, _ := testStoredKey(policy)
		if key.RuleIndex == 0 && (policy["action"] != "REDIRECT_TO_POOL" ||
			policy["redirect_prefix"] != nil || policy["redirect_url"] != nil || policy["redirect_pool_id"] == nil) {
			t.Fatalf("forwarding transition retained redirect fields: %#v", policy)
		}
	}
	setRuleRedirect(&spec.Routes[0].Spec.Rules[0], "http://new.example.test", http.StatusFound)
	convergeKeyedGraphAtVersion(t, server, spec, "2.9")
	if len(server.items["pools"]) != 1 || server.items["pools"][backendID] == nil {
		t.Fatalf("obsolete redirect backend remains or sibling changed: %v", server.ids())
	}
	if !reflect.DeepEqual(before, server.ids()) {
		t.Fatalf("action transitions replaced surviving identities: before=%v after=%v", before, server.ids())
	}
	mutations := server.mutations
	convergeKeyedGraphAtVersion(t, server, spec, "2.9")
	if server.mutations != mutations {
		t.Fatal("converged redirect graph issued a mutation")
	}
	spec.Gateway.Disposition = cloud.GraphDelete
	spec.Routes = nil
	convergeKeyedGraphAtVersion(t, server, spec, "2.9")
	for resource, items := range server.items {
		if len(items) != 0 {
			t.Fatalf("%s remains after finalization: %#v", resource, items)
		}
	}
}

func TestRedirectRulesShareListenerAndPreserveOrder(t *testing.T) {
	identity := openstacktest.Identity(t)
	spec := completeGraphSpec(identity)
	route := &spec.Routes[0].Spec
	route.Gateway = cloud.GatewayState{}
	listener := spec.Gateway.Spec.Listeners[0].Key
	route.Rules = []cloud.RouteRuleSpec{
		{Index: 0, Matches: []cloud.RouteMatchSpec{{Listener: listener, PathType: cloud.PathMatchPrefix, PathValue: "/", Priority: 1}}},
		{Index: 1, Matches: []cloud.RouteMatchSpec{{Listener: listener, PathType: cloud.PathMatchExact, PathValue: "/specific", Priority: 0}}},
	}
	setRuleRedirect(&route.Rules[0], "http://broad.example.test", http.StatusFound)
	setRuleRedirect(&route.Rules[1], "http://specific.example.test", http.StatusMovedPermanently)
	server := newKeyedGraphServer(t, identity)
	convergeKeyedGraphAtVersion(t, server, spec, "2.9")
	policies := server.items["l7policies"]
	if len(policies) != 2 || len(server.items["pools"]) != 0 || len(server.items["healthmonitors"]) != 0 {
		t.Fatalf("unexpected redirect graph: %v", server.ids())
	}
	var broadID string
	for id, policy := range policies {
		key, err := testStoredKey(policy)
		if err != nil {
			t.Fatal(err)
		}
		match := route.Rules[key.RuleIndex].Matches[0]
		if policy["position"] != float64(match.Priority+1) || policy["redirect_prefix"] != match.Redirect.Prefix || policy["redirect_http_code"] != float64(match.Redirect.StatusCode) {
			t.Fatalf("policy for rule %d = %#v", key.RuleIndex, policy)
		}
		if key.RuleIndex == 0 {
			broadID = id
		}
	}
	route.Rules = route.Rules[:1]
	route.Rules[0].Matches[0].Priority = 0
	convergeKeyedGraphAtVersion(t, server, spec, "2.9")
	if len(policies) != 1 || policies[broadID]["position"] != float64(1) {
		t.Fatalf("remaining policies after removing the specific rule: %#v", policies)
	}
}

func TestRedirectGraphRejectsUnsupportedInputsBeforeMutation(t *testing.T) {
	for _, test := range []struct {
		name    string
		version string
		change  func(*cloud.GatewayGraphSpec)
	}{
		{name: "unknown API version"},
		{name: "API version before redirect codes", version: "2.8"},
		{name: "backend on redirect", version: "2.9", change: func(spec *cloud.GatewayGraphSpec) {
			spec.Routes[0].Spec.Rules[0].Members = []cloud.Member{{Address: "10.0.0.1", Port: 30080}}
		}},
		{name: "path in origin", version: "2.9", change: func(spec *cloud.GatewayGraphSpec) {
			spec.Routes[0].Spec.Rules[0].Matches[0].Redirect.Prefix += "/replace"
		}},
		{name: "mixed actions on listener", version: "2.9", change: func(spec *cloud.GatewayGraphSpec) {
			match := spec.Routes[0].Spec.Rules[0].Matches[0]
			match.Redirect, match.Priority = nil, 10
			spec.Routes[0].Spec.Rules = append(spec.Routes[0].Spec.Rules, cloud.RouteRuleSpec{
				Index: 1, Members: []cloud.Member{{Address: "10.0.0.1", Port: 30080}}, Matches: []cloud.RouteMatchSpec{match},
			})
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			identity := openstacktest.Identity(t)
			spec := completeGraphSpec(identity)
			setRuleRedirect(&spec.Routes[0].Spec.Rules[0], "http://new.example.test", http.StatusFound)
			if test.change != nil {
				test.change(&spec)
			}
			server := newKeyedGraphServer(t, identity)
			client := openstacktest.ServiceClient(server)
			client.Microversion = test.version
			provider := newTestProvider(t, ServiceClients{ProjectID: "project-a", LoadBalancer: client}, ProviderConfig{})
			_, err := provider.ReconcileGatewayGraph(t.Context(), spec)
			var providerErr *cloud.ProviderError
			if err == nil || !errors.As(err, &providerErr) || server.mutations != 0 {
				t.Fatalf("invalid redirect reached mutations: err=%v mutations=%d", err, server.mutations)
			}
		})
	}
}

func TestRedirectGraphRejectsForeignPolicyBeforeRepairOrDeletion(t *testing.T) {
	for _, field := range []string{"project_id", "redirect_pool_id"} {
		t.Run(field, func(t *testing.T) {
			identity := openstacktest.Identity(t)
			spec := completeGraphSpec(identity)
			spec.Routes[0].Spec.Gateway = cloud.GatewayState{}
			setRuleRedirect(&spec.Routes[0].Spec.Rules[0], "http://new.example.test", http.StatusFound)
			server := newKeyedGraphServer(t, identity)
			convergeKeyedGraphAtVersion(t, server, spec, "2.9")
			for _, policy := range server.items["l7policies"] {
				policy[field] = "foreign"
				break
			}
			mutations := server.mutations
			client := openstacktest.ServiceClient(server)
			client.Microversion = "2.9"
			provider := newTestProvider(t, ServiceClients{ProjectID: "project-a", LoadBalancer: client}, ProviderConfig{})
			for _, disposition := range []cloud.GraphDisposition{cloud.GraphEnsure, cloud.GraphDelete} {
				spec.Gateway.Disposition = disposition
				if disposition == cloud.GraphDelete {
					spec.Routes = nil
				}
				_, err := provider.ReconcileGatewayGraph(context.Background(), spec)
				if !errors.Is(err, cloud.ErrOwnershipConflict) || server.mutations != mutations {
					t.Fatalf("foreign redirect policy was mutated: err=%v mutations=%d", err, server.mutations-mutations)
				}
			}
		})
	}
}

func TestRedirectGraphRejectsMixedPreservedActions(t *testing.T) {
	identity := openstacktest.Identity(t)
	spec := multipleRouteSpec(identity)
	for i := range spec.Routes {
		spec.Routes[i].Spec.Gateway = cloud.GatewayState{}
	}
	server := newKeyedGraphServer(t, identity)
	convergeKeyedGraph(t, server, spec)
	spec.Routes[1].Disposition = cloud.GraphPreserve
	setRuleRedirect(&spec.Routes[0].Spec.Rules[0], "http://new.example.test", http.StatusFound)
	mutations := server.mutations
	client := openstacktest.ServiceClient(server)
	client.Microversion = "2.9"
	provider := newTestProvider(t, ServiceClients{ProjectID: "project-a", LoadBalancer: client}, ProviderConfig{})
	_, err := provider.ReconcileGatewayGraph(t.Context(), spec)
	var providerErr *cloud.ProviderError
	if !errors.As(err, &providerErr) || providerErr.Category() != cloud.ErrorCategoryTerminalValidation || server.mutations != mutations {
		t.Fatalf("mixed preserved actions reached mutations: err=%v mutations=%d", err, server.mutations-mutations)
	}
}

func TestHTTPRedirectCapabilityUsesConfiguredMicroversion(t *testing.T) {
	for _, test := range []struct {
		version   string
		supported bool
	}{
		{version: ""},
		{version: "2.5"},
		{version: "2.8"},
		{version: "2.9", supported: true},
		{version: "2.10", supported: true},
		{version: "2.29", supported: true},
		{version: "3.0"},
		{version: "not-a-version"},
	} {
		t.Run(test.version, func(t *testing.T) {
			client := openstacktest.ServiceClient(http.NotFoundHandler())
			client.Microversion = test.version
			provider := newTestProvider(t, ServiceClients{ProjectID: "project-a", LoadBalancer: client}, ProviderConfig{})
			if got := provider.SupportsHTTPRedirects(); got != test.supported {
				t.Fatalf("SupportsHTTPRedirects() = %t, want %t", got, test.supported)
			}
		})
	}
}

func setRuleRedirect(rule *cloud.RouteRuleSpec, prefix string, code int) {
	rule.Members = nil
	for i := range rule.Matches {
		rule.Matches[i].Redirect = &cloud.HTTPRedirect{Prefix: prefix, StatusCode: code}
	}
}

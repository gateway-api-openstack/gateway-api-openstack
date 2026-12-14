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

package model

import (
	"net/http"
	"reflect"
	"slices"
	"testing"
	"time"

	discoveryv1 "k8s.io/api/discovery/v1"
	"k8s.io/utils/ptr"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
)

func TestCompileRuleActions(t *testing.T) {
	cases := []struct {
		name       string
		change     func(*gatewayv1.HTTPRouteRule)
		want       Action
		wantReason gatewayv1.RouteConditionReason
	}{
		{name: "resolved Service without endpoints", want: Action{Type: ActionForward}},
		{name: "omitted backends", change: func(rule *gatewayv1.HTTPRouteRule) {
			rule.BackendRefs = nil
		}, want: Action{Type: ActionResponse, StatusCode: http.StatusInternalServerError}},
		{name: "empty backends", change: func(rule *gatewayv1.HTTPRouteRule) {
			rule.BackendRefs = []gatewayv1.HTTPBackendRef{}
		}, want: Action{Type: ActionResponse, StatusCode: http.StatusInternalServerError}},
		{name: "headers without backends", change: func(rule *gatewayv1.HTTPRouteRule) {
			rule.BackendRefs = nil
			rule.Filters = []gatewayv1.HTTPRouteFilter{{
				Type: gatewayv1.HTTPRouteFilterRequestHeaderModifier, RequestHeaderModifier: &gatewayv1.HTTPHeaderFilter{Remove: []string{"X-Private"}},
			}}
		}, want: Action{Type: ActionResponse, StatusCode: http.StatusInternalServerError}},
		{name: "redirect without backends", change: func(rule *gatewayv1.HTTPRouteRule) {
			rule.BackendRefs = nil
			rule.Filters = []gatewayv1.HTTPRouteFilter{{
				Type: gatewayv1.HTTPRouteFilterRequestRedirect, RequestRedirect: &gatewayv1.HTTPRequestRedirectFilter{},
			}}
		}, want: Action{Type: ActionRedirect}},
		{name: "invalid backend", change: func(rule *gatewayv1.HTTPRouteRule) {
			rule.BackendRefs[0].Name = "missing"
		}, want: Action{Type: ActionResponse, StatusCode: http.StatusInternalServerError}},
		{name: "mixed backends", change: func(rule *gatewayv1.HTTPRouteRule) {
			rule.BackendRefs = append(rule.BackendRefs, backendReference("missing", ptr.To(int32(7))))
		}, want: Action{Type: ActionForward}},
		{name: "zero weight resolved backend", change: func(rule *gatewayv1.HTTPRouteRule) {
			rule.BackendRefs[0].Weight = ptr.To(int32(0))
			rule.BackendRefs = append(rule.BackendRefs, backendReference("missing", nil))
		}, want: Action{Type: ActionResponse, StatusCode: http.StatusInternalServerError}},
		{name: "all zero weights with a resolved Service", change: func(rule *gatewayv1.HTTPRouteRule) {
			rule.BackendRefs[0].Weight = ptr.To(int32(0))
			rule.BackendRefs = append(rule.BackendRefs, backendReference("missing", ptr.To(int32(0))))
		}, want: Action{Type: ActionResponse, StatusCode: http.StatusServiceUnavailable}},
		{name: "all zero weights with only invalid backends", change: func(rule *gatewayv1.HTTPRouteRule) {
			rule.BackendRefs = []gatewayv1.HTTPBackendRef{backendReference("missing", ptr.To(int32(0)))}
		}, want: Action{Type: ActionResponse, StatusCode: http.StatusInternalServerError}},
		{name: "negative weight alongside a forwarding backend", change: func(rule *gatewayv1.HTTPRouteRule) {
			rule.BackendRefs = append(rule.BackendRefs, backendReference("backend", ptr.To(int32(-1))))
		}, wantReason: gatewayv1.RouteReasonUnsupportedValue},
		{name: "unsupported rule option", change: func(rule *gatewayv1.HTTPRouteRule) {
			rule.BackendRefs = nil
			rule.Name = ptr.To(gatewayv1.SectionName("named"))
		}, wantReason: gatewayv1.RouteReasonUnsupportedValue},
		{name: "unsupported match", change: func(rule *gatewayv1.HTTPRouteRule) {
			rule.BackendRefs = nil
			rule.Matches[0].Method = ptr.To(gatewayv1.HTTPMethodGet)
		}, wantReason: gatewayv1.RouteReasonUnsupportedValue},
		{name: "malformed redirect", change: func(rule *gatewayv1.HTTPRouteRule) {
			rule.BackendRefs = nil
			rule.Filters = []gatewayv1.HTTPRouteFilter{{Type: gatewayv1.HTTPRouteFilterRequestRedirect}}
		}, wantReason: gatewayv1.RouteReasonUnsupportedValue},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			route := logicalRoute("route", "/")
			if tc.change != nil {
				tc.change(&route.Spec.Rules[0])
			}
			got := compileLogical(t, forwardingInput(route))
			compiled := got.Routes[0]
			rule := compiled.Rules[0]
			if rule.Action != tc.want {
				t.Fatalf("action = %#v, want %#v", rule.Action, tc.want)
			}
			if tc.wantReason != "" {
				if len(rule.Diagnostics) != 1 || rule.Diagnostics[0].Reason != string(tc.wantReason) || rule.Diagnostics[0].Scope != ScopeRule {
					t.Fatalf("diagnostics = %#v, want %s at rule scope", rule.Diagnostics, tc.wantReason)
				}
				if compiled.Parents[0].State != AttachmentRejected || len(got.Listeners[0].Rules) != 0 {
					t.Fatal("unsupported rule became an attached response")
				}
				return
			}
			if len(rule.Diagnostics) != 0 || compiled.Parents[0].State != AttachmentAccepted || len(got.Listeners[0].Rules) != 1 {
				t.Fatalf("logical action lost its attachment: %#v", compiled)
			}
		})
	}
}

func TestCompilePreservesInvalidBackendResponseShares(t *testing.T) {
	cases := []struct {
		name   string
		change func(*gatewayv1.HTTPBackendRef)
		reason gatewayv1.RouteConditionReason
	}{
		{name: "missing Service", change: func(ref *gatewayv1.HTTPBackendRef) { ref.Name = "missing" }, reason: gatewayv1.RouteReasonBackendNotFound},
		{name: "missing port", change: func(ref *gatewayv1.HTTPBackendRef) { ref.Port = ptr.To(gatewayv1.PortNumber(81)) }, reason: gatewayv1.RouteReasonBackendNotFound},
		{name: "invalid kind", change: func(ref *gatewayv1.HTTPBackendRef) { ref.Kind = ptr.To(gatewayv1.Kind("Secret")) }, reason: gatewayv1.RouteReasonInvalidKind},
		{name: "denied reference", change: func(ref *gatewayv1.HTTPBackendRef) { ref.Namespace = ptr.To(gatewayv1.Namespace("other")) }, reason: gatewayv1.RouteReasonRefNotPermitted},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			route := logicalRoute("route", "/private")
			route.Spec.Rules[0].BackendRefs = []gatewayv1.HTTPBackendRef{
				backendReference("backend", ptr.To(int32(2))), backendReference("backend", ptr.To(int32(3))),
				backendReference("missing", ptr.To(int32(0))),
			}
			tc.change(&route.Spec.Rules[0].BackendRefs[1])
			slice := backendSlice("backend", "192.0.2.10", "192.0.2.11")
			slice.Namespace = route.Namespace
			input := forwardingInput(route)
			input.EndpointSlices = []discoveryv1.EndpointSlice{slice}
			// Removing endpoints changes availability, not reference validity or
			// the required two-fifths forwarding and three-fifths error shares.
			for _, endpoints := range [][]discoveryv1.Endpoint{slice.Endpoints, nil} {
				input.EndpointSlices[0].Endpoints = endpoints
				rule := compileLogical(t, input).Routes[0].Rules[0]
				if rule.Action.Type != ActionForward || len(rule.Diagnostics) != 0 || len(rule.Backends) != 3 {
					t.Fatalf("mixed backend action = %#v", rule)
				}
				for index, weight := range []int32{2, 3, 0} {
					if rule.Backends[index].Weight != weight {
						t.Errorf("backend %d weight = %d, want %d", index, rule.Backends[index].Weight, weight)
					}
				}
				valid, invalid, zero := rule.Backends[0], rule.Backends[1], rule.Backends[2]
				if valid.State != BackendResolved || valid.ResponseStatusCode() != 0 || valid.Diagnostic != nil || len(valid.Endpoints) != len(endpoints) {
					t.Fatalf("valid Service availability changed its outcome: %#v", valid)
				}
				if invalid.ResponseStatusCode() != http.StatusInternalServerError || invalid.Diagnostic == nil || invalid.Diagnostic.Reason != string(tc.reason) {
					t.Fatalf("invalid backend lost its required response or diagnostic: %#v", invalid)
				}
				if zero.ResponseStatusCode() != http.StatusInternalServerError || zero.Weight != 0 {
					t.Fatalf("zero-weight invalid backend gained a traffic share: %#v", zero)
				}
			}
		})
	}
}

func TestCompileWeightedFailuresWithHeadersBeforeRedirect(t *testing.T) {
	weighted := logicalRoute("a-weighted", "/private")
	weighted.Spec.Rules[0].BackendRefs = []gatewayv1.HTTPBackendRef{
		backendReference("backend", ptr.To(int32(3))),
		backendReference("empty", ptr.To(int32(2))),
		backendReference("missing", ptr.To(int32(5))),
		backendReference("ignored", ptr.To(int32(0))),
	}
	weighted.Spec.Rules[0].Filters = []gatewayv1.HTTPRouteFilter{{
		Type: gatewayv1.HTTPRouteFilterRequestHeaderModifier,
		RequestHeaderModifier: &gatewayv1.HTTPHeaderFilter{
			Set: []gatewayv1.HTTPHeader{{Name: "X-Route", Value: "weighted"}},
		},
	}}
	redirect := logicalRoute("b-redirect", "/")
	redirect.Spec.Rules[0].BackendRefs = nil
	redirect.Spec.Rules[0].Filters = []gatewayv1.HTTPRouteFilter{{
		Type: gatewayv1.HTTPRouteFilterRequestRedirect, RequestRedirect: &gatewayv1.HTTPRequestRedirectFilter{},
	}}
	input := forwardingInput(redirect, weighted)
	empty := backendService("empty")
	empty.Namespace = weighted.Namespace
	input.Services = append(input.Services, empty)
	slice := backendSlice("backend", "192.0.2.10", "192.0.2.11")
	slice.Namespace = weighted.Namespace
	input.EndpointSlices = []discoveryv1.EndpointSlice{slice}

	compiled := compileLogical(t, input)
	rule := compiled.Routes[0].Rules[0]
	if rule.Action.Type != ActionForward || len(rule.Diagnostics) != 0 || len(rule.Backends) != 4 {
		t.Fatalf("weighted rule with headers = %#v", rule)
	}
	if len(rule.Filters) != 1 || !reflect.DeepEqual(rule.Filters[0].RequestHeaders, &RequestHeaders{Set: []Header{{Name: "x-route", Value: "weighted"}}}) {
		t.Fatalf("weighted failures changed header operations: %#v", rule.Filters)
	}
	for index, weight := range []int32{3, 2, 5, 0} {
		if rule.Backends[index].Weight != weight {
			t.Fatalf("backend %d weight = %d, want %d", index, rule.Backends[index].Weight, weight)
		}
	}
	// Only three tenths of requests have a ready destination. The empty
	// Service keeps its two-tenths availability share, and invalid references
	// retain their five-tenths 500 share independently of the header filter.
	ready, emptyGroup := rule.Backends[0], rule.Backends[1]
	if ready.State != BackendResolved || len(ready.Endpoints) != 2 || ready.ResponseStatusCode() != 0 {
		t.Fatalf("ready backend = %#v", ready)
	}
	if emptyGroup.State != BackendResolved || len(emptyGroup.Endpoints) != 0 || emptyGroup.ResponseStatusCode() != 0 || emptyGroup.Diagnostic != nil {
		t.Fatalf("empty Service became an invalid reference: %#v", emptyGroup)
	}
	for _, backend := range rule.Backends[2:] {
		if backend.State != BackendInvalid || backend.ResponseStatusCode() != http.StatusInternalServerError || backend.Diagnostic == nil || backend.Diagnostic.Reason != string(gatewayv1.RouteReasonBackendNotFound) {
			t.Fatalf("invalid backend lost its response: %#v", backend)
		}
	}
	if matches := compiled.Listeners[0].Rules; len(matches) != 2 || matches[0].Route.Name != weighted.Name || matches[1].Route.Name != redirect.Name {
		t.Fatalf("weighted failure moved below the broader redirect: %#v", matches)
	}
	if compiled.Routes[1].Rules[0].Action.Type != ActionRedirect {
		t.Fatal("the broader redirect lost its action")
	}
	slices.Reverse(input.Routes)
	if reversed := compileLogical(t, input); !reflect.DeepEqual(compiled, reversed) {
		t.Fatal("weighted failure and redirect ordering depends on input order")
	}
}

func TestCompileOrdersMixedActionsByMatch(t *testing.T) {
	actions := []ActionType{ActionResponse, ActionRedirect, ActionForward}
	for rotation := range len(actions) {
		routes := []gatewayv1.HTTPRoute{
			logicalRoute("exact", "/private"), logicalRoute("prefix", "/private"), logicalRoute("fallback", "/"),
		}
		routes[0].Spec.Rules[0].Matches[0].Path.Type = ptr.To(gatewayv1.PathMatchExact)
		for i := range routes {
			rule := &routes[i].Spec.Rules[0]
			switch actions[(i+rotation)%len(actions)] {
			case ActionResponse:
				rule.BackendRefs[0].Name = "missing"
			case ActionRedirect:
				rule.BackendRefs = nil
				rule.Filters = []gatewayv1.HTTPRouteFilter{{Type: gatewayv1.HTTPRouteFilterRequestRedirect, RequestRedirect: &gatewayv1.HTTPRequestRedirectFilter{}}}
			}
		}
		input := forwardingInput(routes...)
		compiled := compileLogical(t, input)
		var names []string
		for _, match := range compiled.Listeners[0].Rules {
			names = append(names, match.Route.Name)
		}
		if want := []string{"exact", "prefix", "fallback"}; !slices.Equal(names, want) {
			t.Fatalf("rotation %d order = %v, want %v", rotation, names, want)
		}
		slices.Reverse(input.Routes)
		if reversed := compileLogical(t, input); !reflect.DeepEqual(compiled, reversed) {
			t.Fatalf("rotation %d action ordering depends on input order", rotation)
		}
	}
}

func TestCompileMixedActionTiesUseRouteAndRuleOrder(t *testing.T) {
	older := logicalRoute("z-older", "/")
	older.Spec.Rules[0].BackendRefs[0].Name = "missing"
	forward := logicalRoute("a-forward", "/")
	forward.CreationTimestamp.Time = forward.CreationTimestamp.Add(time.Second)
	forward.Spec.Rules = append(forward.Spec.Rules, *older.Spec.Rules[0].DeepCopy())
	redirect := logicalRoute("b-redirect", "/")
	redirect.CreationTimestamp = forward.CreationTimestamp
	redirect.Spec.Rules[0].BackendRefs = nil
	redirect.Spec.Rules[0].Filters = []gatewayv1.HTTPRouteFilter{{
		Type: gatewayv1.HTTPRouteFilterRequestRedirect, RequestRedirect: &gatewayv1.HTTPRequestRedirectFilter{},
	}}
	input := forwardingInput(redirect, forward, older)
	compiled := compileLogical(t, input)
	want := []struct {
		name string
		rule int
	}{{"z-older", 0}, {"a-forward", 0}, {"a-forward", 1}, {"b-redirect", 0}}
	if len(compiled.Listeners[0].Rules) != len(want) {
		t.Fatalf("ordered matches = %#v", compiled.Listeners[0].Rules)
	}
	for i, match := range compiled.Listeners[0].Rules {
		if match.Route.Name != want[i].name || match.RuleIndex != want[i].rule {
			t.Fatalf("match %d = %s/%d, want %s/%d", i, match.Route.Name, match.RuleIndex, want[i].name, want[i].rule)
		}
	}
	slices.Reverse(input.Routes)
	if reversed := compileLogical(t, input); !reflect.DeepEqual(compiled, reversed) {
		t.Fatal("mixed action tie-breaking depends on input order")
	}
}

func TestCompileRetainsUnmatchedResponse(t *testing.T) {
	gateway := logicalGateway()
	gateway.Spec.Listeners = append(gateway.Spec.Listeners, gatewayv1.Listener{Name: "tcp", Port: 8080, Protocol: gatewayv1.TCPProtocolType})
	route := logicalRoute("invalid-backend", "/private")
	for _, routes := range [][]gatewayv1.HTTPRoute{nil, {route}} {
		compiled := compileLogical(t, Input{Gateway: gateway, Routes: routes})
		listener := compiled.Listeners[0]
		if listener.UnmatchedStatusCode != http.StatusNotFound || len(listener.Rules) != len(routes) {
			t.Fatalf("HTTP unmatched response became a Route match: %#v", listener)
		}
		if compiled.Listeners[1].UnmatchedStatusCode != 0 {
			t.Fatal("unsupported TCP listener acquired an HTTP response")
		}
	}
}

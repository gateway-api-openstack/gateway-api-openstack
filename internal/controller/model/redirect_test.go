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
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"k8s.io/utils/ptr"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"github.com/gateway-api-openstack/gateway-api-openstack/internal/cloud"
)

func TestFixedHostnameRedirectUsesEachListenerOrigin(t *testing.T) {
	for _, code := range []*int{nil, ptr.To(http.StatusMovedPermanently), ptr.To(http.StatusFound)} {
		route := logicalRoute("redirect", "/api")
		route.Spec.Rules[0].BackendRefs = nil
		route.Spec.Rules[0].Filters = []gatewayv1.HTTPRouteFilter{{
			Type:            gatewayv1.HTTPRouteFilterRequestRedirect,
			RequestRedirect: &gatewayv1.HTTPRequestRedirectFilter{Hostname: ptr.To(gatewayv1.PreciseHostname("target.example.test")), StatusCode: code},
		}}
		gateway := logicalGateway()
		gateway.Spec.Listeners = []gatewayv1.Listener{
			{Name: "http", Protocol: gatewayv1.HTTPProtocolType, Port: 80},
			{Name: "alternate", Protocol: gatewayv1.HTTPProtocolType, Port: 8080},
		}
		logical := compileLogical(t, Input{Gateway: gateway, Routes: []gatewayv1.HTTPRoute{route}})
		before, err := json.Marshal(logical)
		if err != nil {
			t.Fatal(err)
		}
		got, err := LowerHTTPRouting(logical)
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Routes) != 1 || len(got.Routes[0].Rules) != 1 {
			t.Fatalf("route mapping = %#v", got)
		}
		rule := got.Routes[0].Rules[0]
		if rule.Backend != nil || len(rule.Spec.Members) != 0 || len(rule.Spec.Matches) != 2 {
			t.Fatalf("redirect gained a backend or lost a listener: %#v", rule)
		}
		for _, match := range rule.Spec.Matches {
			prefix := "http://target.example.test"
			if match.Listener.Port == 8080 {
				prefix += ":8080"
			}
			status := http.StatusFound
			if code != nil {
				status = *code
			}
			if match.Redirect == nil || *match.Redirect != (cloud.HTTPRedirect{Prefix: prefix, StatusCode: status}) || match.PathValue != "/api" {
				t.Fatalf("redirect changed the listener origin or match: %#v", match)
			}
		}
		after, err := json.Marshal(logical)
		if err != nil || string(after) != string(before) {
			t.Fatal("lowering modified the logical input")
		}
	}
}

func TestFixedHostnameRedirectRejectsUnrepresentableTargets(t *testing.T) {
	for _, hostname := range []string{"", "*.example.test", "192.0.2.1", "example.test/path", strings.Repeat("a.", 124) + "a"} {
		t.Run(hostname, func(t *testing.T) {
			route := logicalRoute("redirect", "/")
			route.Spec.Rules[0].BackendRefs = nil
			route.Spec.Rules[0].Filters = []gatewayv1.HTTPRouteFilter{{
				Type:            gatewayv1.HTTPRouteFilterRequestRedirect,
				RequestRedirect: &gatewayv1.HTTPRequestRedirectFilter{Hostname: ptr.To(gatewayv1.PreciseHostname(hostname))},
			}}
			got, err := LowerHTTPRouting(compileLogical(t, Input{Gateway: logicalGateway(), Routes: []gatewayv1.HTTPRoute{route}}))
			if err == nil || !reflect.DeepEqual(got, HTTPRouting{}) {
				t.Fatalf("invalid target returned a plan: %#v, %v", got, err)
			}
		})
	}
}

func TestHTTPRoutingRejectsMixedActionsOnOneListener(t *testing.T) {
	forward := logicalRoute("forward", "/api")
	redirect := logicalRoute("redirect", "/")
	redirect.Spec.Rules[0].BackendRefs = nil
	redirect.Spec.Rules[0].Filters = []gatewayv1.HTTPRouteFilter{{
		Type:            gatewayv1.HTTPRouteFilterRequestRedirect,
		RequestRedirect: &gatewayv1.HTTPRequestRedirectFilter{Hostname: ptr.To(gatewayv1.PreciseHostname("target.example.test"))},
	}}
	got, err := LowerHTTPRouting(compileLogical(t, forwardingInput(forward, redirect)))
	if err == nil || !strings.Contains(err.Error(), "ordered actions") || !reflect.DeepEqual(got, HTTPRouting{}) {
		t.Fatalf("mixed actions bypassed the ordering boundary: %#v, %v", got, err)
	}
}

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

func TestCoreRedirectOnHTTPAndTerminatedHTTPSListeners(t *testing.T) {
	secret := tlsTestSecret(t)
	https := tlsTestListener()
	alternate := *https.DeepCopy()
	alternate.Name, alternate.Port = "https-alternate", 8443
	missing := *https.DeepCopy()
	missing.Name, missing.Port = "missing-secret", 9443
	missing.TLS.CertificateRefs[0].Name = "absent"
	gateway := logicalGateway()
	gateway.Spec.Listeners = append(gateway.Spec.Listeners,
		gatewayv1.Listener{Name: "http-alternate", Protocol: gatewayv1.HTTPProtocolType, Port: 8080},
		https, alternate, missing,
	)
	wantPrefix := map[gatewayv1.SectionName]string{
		"http":            "http://target.example.test",
		"http-alternate":  "http://target.example.test:8080",
		"https":           "https://target.example.test",
		"https-alternate": "https://target.example.test:8443",
	}
	for _, hostname := range []*gatewayv1.PreciseHostname{nil, ptr.To(gatewayv1.PreciseHostname("target.example.test"))} {
		route := logicalRoute("redirect", "/path")
		route.Spec.Rules[0].BackendRefs = nil
		route.Spec.Rules[0].Filters = []gatewayv1.HTTPRouteFilter{{
			Type: gatewayv1.HTTPRouteFilterRequestRedirect, RequestRedirect: &gatewayv1.HTTPRequestRedirectFilter{Hostname: hostname},
		}}
		logical := compileLogical(t, Input{Gateway: gateway, Routes: []gatewayv1.HTTPRoute{route}, Certificates: observedCertificates(secret)})
		for _, listener := range logical.Listeners {
			if listener.Name == missing.Name {
				if listener.TLS != nil {
					t.Fatal("unresolved certificate produced TLS settings")
				}
				for _, match := range listener.Rules {
					if match.Redirect != nil {
						t.Fatal("unresolved certificate produced a redirect target")
					}
				}
				continue
			}
			if len(listener.Rules) != 1 || listener.UnmatchedStatusCode != http.StatusNotFound {
				t.Fatalf("listener %s lost its match or unmatched response: %#v", listener.Name, listener)
			}
			target := listener.Rules[0].Redirect
			scheme := "http"
			if listener.Protocol == gatewayv1.HTTPSProtocolType {
				scheme = "https"
			}
			if target == nil || target.Scheme != scheme || target.Port != listener.Port || target.StatusCode != http.StatusFound || !reflect.DeepEqual(target.Hostname, hostname) {
				t.Fatalf("listener %s resolved redirect target %#v for hostname %v", listener.Name, target, hostname)
			}
			if hostname != nil {
				fixed, err := lowerFixedHostnameRedirect(target)
				if err != nil || fixed == nil || fixed.Prefix != wantPrefix[listener.Name] {
					t.Fatalf("listener %s prefix = %#v, %v", listener.Name, fixed, err)
				}
			}
		}
		routing, err := LowerHTTPRouting(logical)
		if hostname == nil {
			if err == nil || !reflect.DeepEqual(routing, HTTPRouting{}) {
				t.Fatalf("request-hostname redirect unexpectedly returned a cloud plan: %#v, %v", routing, err)
			}
		} else {
			if err != nil || len(routing.Listeners) != 2 {
				t.Fatalf("cloud plan must include only the two HTTP listeners: %#v, %v", routing, err)
			}
			for _, listener := range routing.Listeners {
				if listener.Key.Protocol != cloud.HTTPProtocol {
					t.Fatalf("cloud plan included listener %v", listener.Key)
				}
			}
		}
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

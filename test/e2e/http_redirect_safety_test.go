//go:build e2e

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

package e2e

import (
	"context"
	"net/http"
	"testing"

	"github.com/gateway-api-openstack/gateway-api-openstack/internal/audit"
)

func TestRedirectProbeDoesNotFollowTheTarget(t *testing.T) {
	const path = "/echo%20path/child?msg=a%2Fb&msg=c+d"
	const target = "http://target.example.test" + path
	requests := 0
	handler := http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests++
		if request.URL.Host != "192.0.2.10:80" || request.Host != "route.example.test" || request.URL.RequestURI() != path {
			t.Errorf("redirect probe changed request or followed its target")
		}
		writer.Header().Set("Location", target)
		writer.WriteHeader(http.StatusMovedPermanently)
	})
	suite := &openStackSuite{hostname: "route.example.test", httpClient: &http.Client{Transport: networkTestTransport{handler}}}
	matched := suite.probeRedirect(context.Background(), "192.0.2.10", path, http.StatusMovedPermanently, target)
	if !matched || requests != 1 {
		t.Fatalf("redirect probe = %v, requests = %d", matched, requests)
	}
	if suite.probeRedirect(context.Background(), "192.0.2.10", path, http.StatusFound, target) {
		t.Fatal("redirect probe accepted a different status code")
	}
	if suite.httpClient.CheckRedirect != nil {
		t.Fatal("redirect probe changed the shared HTTP client")
	}
}

func TestRedirectLocationPreservesRequestFields(t *testing.T) {
	const expected = "http://target.example.test/echo%20path?msg=a%2Fb&msg=c+d"
	for _, test := range []struct {
		name, location string
		matches        bool
	}{
		{"unchanged path and query", expected, true},
		{"explicit default port", "http://target.example.test:80/echo%20path?msg=a%2Fb&msg=c+d", true},
		{"changed path", "http://target.example.test/echo?msg=a%2Fb&msg=c+d", false},
		{"changed query", "http://target.example.test/echo%20path?msg=a%2Fb", false},
		{"changed encoding", "http://target.example.test/echo%20path?msg=a/b&msg=c+d", false},
		{"changed port", "http://target.example.test:8080/echo%20path?msg=a%2Fb&msg=c+d", false},
		{"changed scheme", "https://target.example.test/echo%20path?msg=a%2Fb&msg=c+d", false},
		{"relative target", "/echo%20path?msg=a%2Fb&msg=c+d", false},
		{"invalid target", "http://target.example.test/%invalid", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := redirectLocationMatches(test.location, expected); got != test.matches {
				t.Fatalf("redirectLocationMatches() = %v, want %v", got, test.matches)
			}
		})
	}
}

func TestRedirectInventoryRequiresPoliciesWithoutBackends(t *testing.T) {
	for _, test := range []struct {
		name      string
		resources []audit.ResourceFinding
		wantError bool
	}{
		{name: "redirect", resources: []audit.ResourceFinding{{Type: "L7Policy"}, {Type: "L7Rule"}}},
		{name: "missing policy", resources: []audit.ResourceFinding{{Type: "L7Rule"}}, wantError: true},
		{name: "missing predicate", resources: []audit.ResourceFinding{{Type: "L7Policy"}}, wantError: true},
		{name: "obsolete second policy", resources: []audit.ResourceFinding{{Type: "L7Policy"}, {Type: "L7Rule"}, {Type: "L7Policy"}, {Type: "L7Rule"}}, wantError: true},
		{name: "retained pool", resources: []audit.ResourceFinding{{Type: "L7Policy"}, {Type: "L7Rule"}, {Type: "Pool"}}, wantError: true},
		{name: "retained member", resources: []audit.ResourceFinding{{Type: "L7Policy"}, {Type: "L7Rule"}, {Type: "Member"}}, wantError: true},
		{name: "retained monitor", resources: []audit.ResourceFinding{{Type: "L7Policy"}, {Type: "L7Rule"}, {Type: "HealthMonitor"}}, wantError: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := requireRedirectOnlyGraph(audit.Report{Resources: test.resources}, 1)
			if (err != nil) != test.wantError {
				t.Fatalf("requireRedirectOnlyGraph() = %v, want error = %v", err, test.wantError)
			}
		})
	}
}

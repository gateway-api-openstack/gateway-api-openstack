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
	"strings"
	"testing"

	"github.com/gateway-api-openstack/gateway-api-openstack/internal/cloud"
	"github.com/gateway-api-openstack/gateway-api-openstack/internal/cloud/openstack/internal/openstacktest"
)

func TestGraphRejectsUnrepresentableMatchesBeforeCloudReads(t *testing.T) {
	for _, test := range []struct {
		name   string
		change func(*cloud.RouteMatchSpec)
	}{
		{name: "path exceeds Gateway API limit", change: func(match *cloud.RouteMatchSpec) {
			match.PathType, match.PathValue = cloud.PathMatchPrefix, "/"+strings.Repeat("a", 1024)
		}},
		{name: "hostname escaping exceeds value limit", change: func(match *cloud.RouteMatchSpec) {
			match.Hostname = strings.Repeat("a.", 120) + "a"
		}},
		{name: "header value exceeds limit", change: func(match *cloud.RouteMatchSpec) {
			match.Headers = []cloud.HeaderMatch{{Name: "x-value", Value: strings.Repeat("a", 256)}}
		}},
		{name: "comma-separated header cannot preserve literal value", change: func(match *cloud.RouteMatchSpec) {
			match.Headers = []cloud.HeaderMatch{{Name: "x-value", Value: "blue, green"}}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			spec := completeGraphSpec(openstacktest.Identity(t))
			test.change(&spec.Routes[0].Spec.Rules[0].Matches[0])
			rejectRequest := http.HandlerFunc(func(_ http.ResponseWriter, request *http.Request) {
				t.Errorf("cloud request for an unrepresentable graph: %s %s", request.Method, request.URL)
			})
			provider := newTestProvider(t, ServiceClients{
				LoadBalancer: openstacktest.ServiceClient(rejectRequest), Network: openstacktest.ServiceClient(rejectRequest), ProjectID: "project-a",
			}, ProviderConfig{})
			if _, err := provider.ReconcileGatewayGraph(context.Background(), spec); !errors.Is(err, cloud.ErrTerminalValidation) {
				t.Fatalf("validation error=%v, want terminal validation", err)
			}
		})
	}
}

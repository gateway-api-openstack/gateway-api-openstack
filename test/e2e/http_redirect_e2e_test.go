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
	"fmt"
	"net"
	"net/http"
	"net/url"
	"reflect"

	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"github.com/gateway-api-openstack/gateway-api-openstack/internal/audit"
)

// verifyHTTPRedirect replaces the only forwarding rule, updates its redirect,
// and restores forwarding on the same Gateway. It never follows the target.
func (s *openStackSuite) verifyHTTPRedirect(ctx context.Context) error {
	key := client.ObjectKey{Namespace: s.config.Namespace, Name: routeName}
	var route gatewayv1.HTTPRoute
	if err := s.client.Get(ctx, key, &route); err != nil {
		return err
	}
	original := route.Spec.DeepCopy()
	before, err := s.readOwnershipAudit(ctx, false)
	if err != nil {
		return err
	}
	for _, check := range []struct {
		filter gatewayv1.HTTPRequestRedirectFilter
		prefix string
	}{
		{
			filter: gatewayv1.HTTPRequestRedirectFilter{Hostname: ptr.To(gatewayv1.PreciseHostname("redirect.example.test")), StatusCode: ptr.To(http.StatusMovedPermanently)},
			prefix: "http://redirect.example.test",
		},
		{
			filter: gatewayv1.HTTPRequestRedirectFilter{Hostname: ptr.To(gatewayv1.PreciseHostname("updated.example.test")), StatusCode: ptr.To(http.StatusFound)},
			prefix: "http://updated.example.test",
		},
	} {
		spec := original.DeepCopy()
		spec.Rules[0].BackendRefs = nil
		spec.Rules[0].Filters = []gatewayv1.HTTPRouteFilter{{Type: gatewayv1.HTTPRouteFilterRequestRedirect, RequestRedirect: &check.filter}}
		if err := s.patchRoutingRoute(ctx, key, s.routeUID, *spec); err != nil {
			return err
		}
		if err := s.waitForHTTPRoute(ctx); err != nil {
			return err
		}
		if err := s.waitForGateway(ctx, 1); err != nil {
			return err
		}
		if err := s.verifyRedirectTraffic(ctx, *check.filter.StatusCode, check.prefix); err != nil {
			return err
		}
		after, err := s.readOwnershipAudit(ctx, false)
		if err != nil {
			return err
		}
		if err := requireRedirectOnlyGraph(after); err != nil {
			return err
		}
		if !reflect.DeepEqual(routingParentIDs(before), routingParentIDs(after)) {
			return fmt.Errorf("redirect replaced or added Gateway infrastructure")
		}
	}
	if err := s.patchRoutingRoute(ctx, key, s.routeUID, *original); err != nil {
		return err
	}
	if err := s.waitForHTTPRoute(ctx); err != nil {
		return err
	}
	if err := s.waitForGateway(ctx, 1); err != nil {
		return err
	}
	if err := s.verifyExternalTraffic(ctx); err != nil {
		return err
	}
	if err := s.verifyRoutingParentsUnchanged(ctx, before); err != nil {
		return err
	}
	return s.verifyActiveOwnershipInventoryAudit(ctx)
}

func (s *openStackSuite) verifyRedirectTraffic(ctx context.Context, statusCode int, prefix string) error {
	return wait.PollUntilContextCancel(ctx, s.config.PollInterval, true, func(ctx context.Context) (bool, error) {
		address, err := s.gatewayAddress(ctx)
		if err != nil {
			return false, err
		}
		for _, path := range []string{"/", "/echo%20path/child?msg=a%2Fb&msg=c+d"} {
			if !s.probeRedirect(ctx, address, path, statusCode, prefix+path) {
				return false, nil
			}
		}
		return true, nil
	})
}

func (s *openStackSuite) probeRedirect(ctx context.Context, address, path string, statusCode int, location string) bool {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+net.JoinHostPort(address, "80")+path, nil)
	if err != nil {
		return false
	}
	request.Host = s.hostname
	request.Close = true
	// Keep this probe safe even when a caller supplies a different HTTP client.
	client := *s.httpClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Do(request)
	if err != nil {
		return false
	}
	matched := response.StatusCode == statusCode && redirectLocationMatches(response.Header.Get("Location"), location)
	return response.Body.Close() == nil && matched
}

func redirectLocationMatches(observed, expected string) bool {
	actual, err := url.Parse(observed)
	if err != nil {
		return false
	}
	// Explicit default ports and omitted default ports identify the same target.
	if actual.Scheme == "http" && actual.Port() == "80" || actual.Scheme == "https" && actual.Port() == "443" {
		actual.Host = actual.Hostname()
	}
	return actual.String() == expected
}

func requireRedirectOnlyGraph(report audit.Report) error {
	var policies, predicates int
	for _, resource := range report.Resources {
		switch resource.Type {
		case "Pool", "Member", "HealthMonitor":
			return fmt.Errorf("redirect retained forwarding backend resources")
		case "L7Policy":
			policies++
		case "L7Rule":
			predicates++
		}
	}
	if policies == 0 || predicates == 0 {
		return fmt.Errorf("redirect ownership inventory has no policy or predicates")
	}
	return nil
}

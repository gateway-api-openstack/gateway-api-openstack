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
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"github.com/gateway-api-openstack/gateway-api-openstack/internal/audit"
)

func (s *openStackSuite) verifyWildcardPrefixRouting(ctx context.Context, gatewaySpec gatewayv1.GatewaySpec, routeSpec gatewayv1.HTTPRouteSpec) error {
	// netexec serves its root handler for these paths. Check that behavior before
	// narrowing the Route so a backend 404 cannot pass as a rejected request.
	if err := s.waitHTTPMappingTraffic(ctx, []httpMappingProbe{
		{port: listenerPort, hostname: s.hostname, path: "/echo/child", response: mappingRoot},
		{port: listenerPort, hostname: s.hostname, path: "/echoes", response: mappingRoot},
	}); err != nil {
		return fmt.Errorf("check backend path responses: %w", err)
	}
	gateway, route := gatewaySpec.DeepCopy(), routeSpec.DeepCopy()
	suffix := "wildcard." + s.hostname
	wildcard := gatewayv1.Hostname("*." + suffix)
	gateway.Listeners = append(gateway.Listeners, gatewayv1.Listener{
		Name: "wildcard", Protocol: gatewayv1.HTTPProtocolType, Port: listenerPort, Hostname: &wildcard,
	})
	route.Hostnames = append(route.Hostnames, wildcard)
	route.ParentRefs = append(route.ParentRefs, listenerParentRef("wildcard"))
	route.Rules[0].Matches = []gatewayv1.HTTPRouteMatch{{Path: &gatewayv1.HTTPPathMatch{
		Type: ptr.To(gatewayv1.PathMatchPathPrefix), Value: ptr.To("/echo"),
	}}}
	if err := s.patchRoutingGateway(ctx, *gateway); err != nil {
		return err
	}
	key := client.ObjectKey{Namespace: s.config.Namespace, Name: routeName}
	if err := s.patchRoutingRoute(ctx, key, s.routeUID, *route); err != nil {
		return err
	}
	if err := s.waitRoutingParents(ctx, key, route.ParentRefs); err != nil {
		return fmt.Errorf("wait for wildcard Route parents: %w", err)
	}
	if err := s.waitRoutingListeners(ctx, map[gatewayv1.SectionName]int32{listenerName: 1, "wildcard": 1}, ""); err != nil {
		return fmt.Errorf("wait for wildcard listener status: %w", err)
	}
	if err := s.waitHTTPMappingTraffic(ctx, []httpMappingProbe{
		{port: listenerPort, hostname: s.hostname, path: "/echo", response: mappingEcho},
		{port: listenerPort, hostname: "one." + suffix, path: "/echo", response: mappingEcho},
		{port: listenerPort, hostname: "two.one." + suffix, path: "/echo/child", response: mappingRoot},
		{port: listenerPort, hostname: "one." + suffix, path: "/echoes", response: mappingRejected},
		{port: listenerPort, hostname: suffix, path: "/echo", response: mappingRejected},
		{port: listenerPort, hostname: "outside." + s.hostname, path: "/echo", response: mappingRejected},
	}); err != nil {
		return err
	}
	return s.restoreRoutingSpecs(ctx, gatewaySpec, routeSpec)
}

func (s *openStackSuite) verifyPhysicalListenerPorts(ctx context.Context, gatewaySpec gatewayv1.GatewaySpec, routeSpec gatewayv1.HTTPRouteSpec) error {
	before, err := s.readOwnershipAudit(ctx, false)
	if err != nil {
		return err
	}
	gateway, route := physicalListenerRoutingSpecs(gatewaySpec, routeSpec, s.hostname)
	alternate := *gateway.Listeners[1].Hostname
	if err := s.patchRoutingGateway(ctx, *gateway); err != nil {
		return err
	}
	key := client.ObjectKey{Namespace: s.config.Namespace, Name: routeName}
	if err := s.patchRoutingRoute(ctx, key, s.routeUID, *route); err != nil {
		return err
	}
	var previous audit.Report
	for _, port := range []gatewayv1.PortNumber{8080, 8081} {
		if port == 8081 {
			// Change the port on the existing logical listener. Octavia may
			// create the replacement before deleting its old listener.
			gateway.Listeners[1].Port = port
			if err := s.patchRoutingGateway(ctx, *gateway); err != nil {
				return err
			}
		}
		if err := s.waitRoutingParents(ctx, key, route.ParentRefs); err != nil {
			return fmt.Errorf("wait for Route parents at port %d: %w", port, err)
		}
		if err := s.waitRoutingListeners(ctx, map[gatewayv1.SectionName]int32{listenerName: 1, "alternate-port": 1}, ""); err != nil {
			return fmt.Errorf("wait for listener port %d status: %w", port, err)
		}
		if err := s.waitHTTPMappingTraffic(ctx, []httpMappingProbe{
			{port: listenerPort, hostname: s.hostname, path: "/echo", response: mappingEcho},
			{port: port, hostname: string(alternate), path: "/echo", response: mappingEcho},
			{port: listenerPort, hostname: string(alternate), path: "/echo", response: mappingRejected},
			{port: port, hostname: s.hostname, path: "/echo", response: mappingRejected},
		}); err != nil {
			return fmt.Errorf("verify listener port %d traffic: %w", port, err)
		}
		current, err := s.readOwnershipAudit(ctx, false)
		if err != nil {
			return err
		}
		if err := requireRoutingGraphExtension(before, current, 2); err != nil {
			return fmt.Errorf("verify listener port %d inventory: %w", port, err)
		}
		if port == 8081 {
			if err := requireReplacedRoutingResourcesAbsent(before, previous, current); err != nil {
				return err
			}
		}
		previous = current
	}
	if err := s.restoreRoutingSpecs(ctx, gatewaySpec, routeSpec); err != nil {
		return err
	}
	after, err := s.readOwnershipAudit(ctx, false)
	if err != nil {
		return err
	}
	return requireRoutingGraphExtension(before, after, 1)
}

func physicalListenerRoutingSpecs(gatewaySpec gatewayv1.GatewaySpec, routeSpec gatewayv1.HTTPRouteSpec, hostname string) (*gatewayv1.GatewaySpec, *gatewayv1.HTTPRouteSpec) {
	gateway, route := gatewaySpec.DeepCopy(), routeSpec.DeepCopy()
	// The baseline listener accepts every hostname. Constrain it explicitly so
	// requests for the other listener's hostname must not forward on this port.
	gateway.Listeners[0].Hostname = ptr.To(gatewayv1.Hostname(hostname))
	alternate := gatewayv1.Hostname("port." + hostname)
	gateway.Listeners = append(gateway.Listeners, gatewayv1.Listener{
		Name: "alternate-port", Protocol: gatewayv1.HTTPProtocolType, Port: 8080, Hostname: &alternate,
	})
	route.Hostnames = append(route.Hostnames, alternate)
	route.ParentRefs = append(route.ParentRefs, listenerParentRef("alternate-port"))
	return gateway, route
}

func (s *openStackSuite) restoreRoutingSpecs(ctx context.Context, gateway gatewayv1.GatewaySpec, route gatewayv1.HTTPRouteSpec) error {
	if err := s.patchRoutingRoute(ctx, client.ObjectKey{Namespace: s.config.Namespace, Name: routeName}, s.routeUID, route); err != nil {
		return err
	}
	if err := s.patchRoutingGateway(ctx, gateway); err != nil {
		return err
	}
	if err := s.waitForHTTPRoute(ctx); err != nil {
		return err
	}
	if err := s.waitForGateway(ctx, 1); err != nil {
		return err
	}
	return s.verifyExternalTraffic(ctx)
}

type mappingResponseKind string

const (
	mappingEcho     mappingResponseKind = "echo"
	mappingHealth   mappingResponseKind = "backend health"
	mappingRoot     mappingResponseKind = "backend root"
	mappingRejected mappingResponseKind = "unmatched frontend"
)

type httpMappingProbe struct {
	port     gatewayv1.PortNumber
	hostname string
	path     string
	header   string
	response mappingResponseKind
}

type mappingHTTPResponse struct {
	status int
	body   string
}

func (s *openStackSuite) waitHTTPMappingTraffic(ctx context.Context, probes []httpMappingProbe) error {
	var lastErr error
	err := wait.PollUntilContextCancel(ctx, s.config.PollInterval, true, func(ctx context.Context) (bool, error) {
		address, err := s.gatewayAddress(ctx)
		if err != nil {
			return false, err
		}
		unmatched := map[gatewayv1.PortNumber]mappingHTTPResponse{}
		for _, probe := range probes {
			if probe.response == mappingRejected {
				if _, found := unmatched[probe.port]; !found {
					baseline, err := s.requestHTTPMapping(ctx, address, s.unmatchedMappingProbe(probe.port))
					if err != nil {
						lastErr = fmt.Errorf("probe unmatched listener port %d: %w", probe.port, err)
						return false, nil
					}
					unmatched[probe.port] = baseline
				}
			}
			if err := s.checkHTTPMapping(ctx, address, probe, unmatched[probe.port]); err != nil {
				lastErr = err
				return false, nil
			}
		}
		return true, nil
	})
	if err != nil {
		return errors.Join(err, lastErr)
	}
	return nil
}

func (s *openStackSuite) mappingEchoBody() string {
	return "gateway-api-openstack-e2e-" + s.config.RunID
}

func (s *openStackSuite) unmatchedMappingProbe(port gatewayv1.PortNumber) httpMappingProbe {
	return httpMappingProbe{port: port, hostname: "unmatched." + s.hostname + ".invalid", path: "/echo", header: s.routingHeaderValue(), response: mappingRejected}
}

func (s *openStackSuite) checkHTTPMapping(ctx context.Context, address string, probe httpMappingProbe, unmatched mappingHTTPResponse) error {
	response, err := s.requestHTTPMapping(ctx, address, probe)
	if err != nil {
		return fmt.Errorf("probe port %d path %s: %w", probe.port, probe.path, err)
	}
	if !mappingResponseMatches(response, probe.response, s.mappingEchoBody(), unmatched) {
		return fmt.Errorf("port %d path %s returned HTTP %d, expected %s", probe.port, probe.path, response.status, probe.response)
	}
	return nil
}

func (s *openStackSuite) requestHTTPMapping(ctx context.Context, address string, probe httpMappingProbe) (mappingHTTPResponse, error) {
	probe.path += "?msg=" + url.QueryEscape(s.mappingEchoBody())
	response, err := s.requestVIP(ctx, address, probe)
	if err != nil {
		return mappingHTTPResponse{}, err
	}
	body, readErr := io.ReadAll(io.LimitReader(response.Body, 4097))
	closeErr := response.Body.Close()
	if readErr != nil || closeErr != nil {
		return mappingHTTPResponse{}, errors.Join(readErr, closeErr)
	}
	if len(body) > 4096 {
		return mappingHTTPResponse{}, fmt.Errorf("HTTP mapping response exceeds 4096 bytes")
	}
	return mappingHTTPResponse{status: response.StatusCode, body: string(body)}, nil
}

func (s *openStackSuite) requestVIP(ctx context.Context, address string, probe httpMappingProbe) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet,
		"http://"+net.JoinHostPort(address, strconv.Itoa(int(probe.port)))+probe.path, nil)
	if err != nil {
		return nil, err
	}
	request.Host = probe.hostname
	// A new connection samples the current data path during member changes.
	request.Close = true
	if probe.header != "" {
		request.Header.Set("X-E2E-Route", probe.header)
	}
	httpClient := *s.httpClient
	httpClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return httpClient.Do(request)
}

func mappingResponseMatches(response mappingHTTPResponse, kind mappingResponseKind, echo string, unmatched mappingHTTPResponse) bool {
	switch kind {
	case mappingEcho:
		return response.status == http.StatusOK && response.body == echo
	case mappingHealth:
		return response.status == http.StatusOK && response.body == ""
	case mappingRoot:
		return response.status == http.StatusOK && strings.HasPrefix(response.body, "NOW: ")
	case mappingRejected:
		// Compare with the same listener's unmatched response. A backend error
		// or a redirect does not establish that the frontend rejected a match.
		return response == unmatched && unmatched.isListenerFallback(echo)
	default:
		return false
	}
}

func (response mappingHTTPResponse) isListenerFallback(echo string) bool {
	switch response.status {
	case http.StatusForbidden, http.StatusNotFound, http.StatusServiceUnavailable:
		return response.body != "" && !strings.Contains(response.body, echo) && !strings.HasPrefix(response.body, "NOW: ")
	default:
		return false
	}
}

// A forwarding rule shares its pool and members across physical listeners.
// Capture the original graph to verify that a port change preserves them.
func routingStableResources(report audit.Report) map[string]audit.ResourceFinding {
	resources := map[string]audit.ResourceFinding{}
	for _, resource := range report.Resources {
		switch resource.Type {
		case "LoadBalancer", "FloatingIP", "Listener", "Pool", "Member", "HealthMonitor":
			resources[resource.Type+"/"+resource.ID] = resource
		}
	}
	return resources
}

func requireRoutingGraphExtension(before, after audit.Report, listeners int) error {
	original, current := routingStableResources(before), routingStableResources(after)
	counts := map[string]int{}
	for key, resource := range original {
		observed, found := current[key]
		if !found || observed.ParentID != resource.ParentID || observed.Role != resource.Role {
			return fmt.Errorf("listener change replaced or reparented the original %s", resource.Type)
		}
		multiplier := 1
		if resource.Type == "Listener" {
			multiplier = listeners
		}
		counts[resource.Type] += multiplier
	}
	if counts["LoadBalancer"] != 1 || counts["Listener"] != listeners || counts["Pool"] != 1 || counts["HealthMonitor"] != 1 || counts["Member"] == 0 {
		return fmt.Errorf("listener check requires a complete original forwarding graph")
	}
	for _, resource := range current {
		counts[resource.Type]--
	}
	for _, kind := range []string{"LoadBalancer", "FloatingIP", "Listener", "Pool", "Member", "HealthMonitor"} {
		if counts[kind] != 0 {
			return fmt.Errorf("listener change left an unexpected %s resource count", kind)
		}
	}
	return nil
}

func requireReplacedRoutingResourcesAbsent(original, previous, current audit.Report) error {
	preserved, before, after := routingStableResources(original), routingStableResources(previous), routingStableResources(current)
	for key, resource := range before {
		if _, unchanged := preserved[key]; unchanged {
			continue
		}
		if _, exists := after[key]; exists {
			return fmt.Errorf("port replacement retained the old %s", resource.Type)
		}
	}
	return nil
}

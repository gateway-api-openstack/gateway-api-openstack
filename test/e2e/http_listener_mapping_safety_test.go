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
	"net/http"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"github.com/gateway-api-openstack/gateway-api-openstack/internal/audit"
)

func TestHTTPMappingResponsesDistinguishFrontendAndBackend(t *testing.T) {
	const echo = "test-run-echo"
	unmatched := mappingHTTPResponse{status: http.StatusNotFound, body: "<html>frontend did not match</html>"}
	for _, test := range []struct {
		name     string
		response mappingHTTPResponse
		kind     mappingResponseKind
		want     bool
	}{
		{"echo marker", mappingHTTPResponse{http.StatusOK, echo}, mappingEcho, true},
		{"wrong echo", mappingHTTPResponse{http.StatusOK, "other-run"}, mappingEcho, false},
		{"netexec health", mappingHTTPResponse{http.StatusOK, ""}, mappingHealth, true},
		{"wrong health response", mappingHTTPResponse{http.StatusOK, "other backend"}, mappingHealth, false},
		{"backend nested path", mappingHTTPResponse{http.StatusOK, "NOW: 2026-12-04"}, mappingRoot, true},
		{"unknown backend path", mappingHTTPResponse{http.StatusNotFound, "404 page not found"}, mappingRoot, false},
		{"frontend rejection", unmatched, mappingRejected, true},
		{"backend 404 is not frontend rejection", mappingHTTPResponse{http.StatusNotFound, "404 page not found"}, mappingRejected, false},
		{"forwarded root is not rejection", mappingHTTPResponse{http.StatusOK, "NOW: 2026-12-04"}, mappingRejected, false},
		{"forwarded echo is not rejection", mappingHTTPResponse{http.StatusOK, echo}, mappingRejected, false},
		{"redirect is not rejection", mappingHTTPResponse{http.StatusFound, "redirect"}, mappingRejected, false},
		{"different frontend error", mappingHTTPResponse{http.StatusServiceUnavailable, unmatched.body}, mappingRejected, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := mappingResponseMatches(test.response, test.kind, echo, unmatched); got != test.want {
				t.Fatalf("mappingResponseMatches() = %v, want %v", got, test.want)
			}
		})
	}
	for _, unsafe := range []mappingHTTPResponse{
		{http.StatusOK, echo}, {http.StatusFound, "redirect"}, {http.StatusInternalServerError, "error"},
		{http.StatusNotFound, ""}, {http.StatusNotFound, echo}, {http.StatusNotFound, "backend: " + echo}, {http.StatusNotFound, "NOW: timestamp"},
	} {
		if mappingResponseMatches(unsafe, mappingRejected, echo, unsafe) {
			t.Fatal("accepted a backend or empty response as the unmatched frontend baseline")
		}
	}
}

func TestPhysicalListenerFixtureConstrainsBothHostnames(t *testing.T) {
	const hostname = "route.example.test"
	originalGateway := gatewayv1.GatewaySpec{Listeners: []gatewayv1.Listener{{Name: listenerName, Port: listenerPort, Protocol: gatewayv1.HTTPProtocolType}}}
	originalRoute := gatewayv1.HTTPRouteSpec{
		CommonRouteSpec: gatewayv1.CommonRouteSpec{ParentRefs: []gatewayv1.ParentReference{{Name: gatewayName, SectionName: ptr.To(gatewayv1.SectionName(listenerName))}}},
		Hostnames:       []gatewayv1.Hostname{hostname},
	}
	gateway, route := physicalListenerRoutingSpecs(originalGateway, originalRoute, hostname)
	if len(gateway.Listeners) != 2 || len(route.ParentRefs) != 2 || len(route.Hostnames) != 2 {
		t.Fatal("physical listener fixture lacks two explicit attachments")
	}
	for index, expected := range []gatewayv1.Hostname{hostname, "port." + hostname} {
		listener := gateway.Listeners[index]
		if listener.Hostname == nil || *listener.Hostname != expected || route.Hostnames[index] != expected ||
			route.ParentRefs[index].SectionName == nil || *route.ParentRefs[index].SectionName != listener.Name {
			t.Fatalf("listener %d does not isolate its intended hostname", index)
		}
	}
	if gateway.Listeners[0].Port != listenerPort || gateway.Listeners[1].Port != 8080 {
		t.Fatal("physical listener fixture does not use distinct ports")
	}
	gateway.Listeners[1].Port = 8081
	if originalGateway.Listeners[0].Hostname != nil || len(originalGateway.Listeners) != 1 || len(originalRoute.Hostnames) != 1 || len(originalRoute.ParentRefs) != 1 {
		t.Fatal("physical listener fixture changed the original Gateway or Route")
	}
}

func TestHTTPMappingProbePreservesPortHostAndDoesNotFollowRedirects(t *testing.T) {
	requests := 0
	handler := http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests++
		if request.URL.Host != "192.0.2.10:8081" || request.Host != "one.wildcard.example.test" || request.URL.Path != "/echo/child" ||
			request.URL.Query().Get("msg") != "gateway-api-openstack-e2e-run-1234" || request.Header.Get("X-E2E-Route") != "run run-1234\tactive" || !request.Close {
			t.Errorf("HTTP mapping probe changed the requested destination or backend marker")
		}
		writer.Header().Set("Location", "http://must-not-follow.example.test/")
		writer.WriteHeader(http.StatusFound)
		_, _ = fmt.Fprint(writer, "redirect")
	})
	suite := &openStackSuite{config: e2eConfig{RunID: "run-1234"}, httpClient: &http.Client{Transport: networkTestTransport{handler}}}
	response, err := suite.requestHTTPMapping(context.Background(), "192.0.2.10", httpMappingProbe{
		port: 8081, hostname: "one.wildcard.example.test", path: "/echo/child", header: suite.routingHeaderValue(),
	})
	if err != nil || response.status != http.StatusFound || requests != 1 {
		t.Fatalf("HTTP mapping probe = %#v, %v, requests = %d", response, err, requests)
	}
	if suite.httpClient.CheckRedirect != nil {
		t.Fatal("HTTP mapping probe modified the shared client")
	}
	suite.httpClient.Transport = networkTestTransport{http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(writer, strings.Repeat("x", 4097))
	})}
	if _, err := suite.requestHTTPMapping(context.Background(), "192.0.2.10", httpMappingProbe{port: 80, path: "/echo"}); err == nil {
		t.Fatal("accepted an oversized HTTP response")
	}
}

func newHTTPMappingSuite(t *testing.T, handler http.HandlerFunc) *openStackSuite {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := gatewayv1.Install(scheme); err != nil {
		t.Fatal(err)
	}
	gateway := &gatewayv1.Gateway{ObjectMeta: metav1.ObjectMeta{Namespace: "e2e", Name: gatewayName}, Status: gatewayv1.GatewayStatus{
		Addresses: []gatewayv1.GatewayStatusAddress{{Type: ptr.To(gatewayv1.IPAddressType), Value: "192.0.2.10"}},
	}}
	return &openStackSuite{
		config:     e2eConfig{Namespace: "e2e", RunID: "run-1234", PollInterval: time.Millisecond},
		client:     fake.NewClientBuilder().WithScheme(scheme).WithObjects(gateway).Build(),
		hostname:   "route.example.test",
		httpClient: &http.Client{Transport: networkTestTransport{handler}},
	}
}

func TestHTTPMappingTimeoutIncludesLastProbeFailure(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	suite := newHTTPMappingSuite(t, func(writer http.ResponseWriter, _ *http.Request) {
		writer.WriteHeader(http.StatusServiceUnavailable)
		cancel()
	})
	err := suite.waitHTTPMappingTraffic(ctx, []httpMappingProbe{{port: 8081, hostname: "route.example.test", path: "/echo", response: mappingEcho}})
	if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "port 8081 path /echo returned HTTP 503, expected echo") {
		t.Fatalf("lost HTTP mapping failure diagnostic: %v", err)
	}
}

func TestRoutingRejectionUsesHealthyListenerBaseline(t *testing.T) {
	const frontendBody = "no matching frontend"
	fallback := mappingHTTPResponse{http.StatusServiceUnavailable, frontendBody}
	for _, tc := range []struct {
		name      string
		unmatched mappingHTTPResponse
		candidate mappingHTTPResponse
		wantOK    bool
	}{
		{"same fallback after revocation", fallback, fallback, true},
		{"backend still forwards", fallback, mappingHTTPResponse{http.StatusOK, "gateway-api-openstack-e2e-run-1234"}, false},
		{"backend HTTP 404", fallback, mappingHTTPResponse{http.StatusNotFound, "404 page not found"}, false},
		{"backend HTTP 500", fallback, mappingHTTPResponse{http.StatusInternalServerError, frontendBody}, false},
		{"backend HTTP 503", fallback, mappingHTTPResponse{http.StatusServiceUnavailable, "backend unavailable"}, false},
		{"redirect", fallback, mappingHTTPResponse{http.StatusFound, "redirect"}, false},
		{"new error on both hosts", mappingHTTPResponse{http.StatusServiceUnavailable, "outage"}, mappingHTTPResponse{http.StatusServiceUnavailable, "outage"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			forwarding := true
			suite := newHTTPMappingSuite(t, func(w http.ResponseWriter, req *http.Request) {
				if req.URL.Host != "192.0.2.10:80" || req.URL.Path != "/echo" {
					t.Fatalf("unexpected request to %s", req.URL)
				}
				if req.Header.Get("X-E2E-Route") != "run run-1234\tactive" {
					t.Fatal("request to the listener lost its exact header")
				}
				response := tc.candidate
				switch req.Host {
				case "route.example.test":
					if forwarding {
						_, _ = fmt.Fprint(w, req.URL.Query().Get("msg"))
						return
					}
				case "unmatched.route.example.test.invalid":
					response = tc.unmatched
					if forwarding {
						response = fallback
					}
				default:
					t.Fatalf("unexpected Host %q", req.Host)
				}
				w.WriteHeader(response.status)
				_, _ = fmt.Fprint(w, response.body)
			})
			baseline, err := suite.routingFallback(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			forwarding = false
			err = suite.verifyRoutingRejected(t.Context(), baseline, suite.routingHeaderValue())
			if (err == nil) != tc.wantOK {
				t.Fatalf("verifyRoutingRejected() = %v, want success %v", err, tc.wantOK)
			}
		})
	}
}

func TestRoutingFallbackRequiresMatchingBackendEcho(t *testing.T) {
	suite := newHTTPMappingSuite(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, "some other backend")
	})
	if _, err := suite.routingFallback(t.Context()); err == nil {
		t.Fatal("established a listener baseline without the run's backend echo")
	}
}

func TestRoutingPredicatesSendBothHeaderMismatches(t *testing.T) {
	headers := map[string]int{}
	health := 0
	suite := newHTTPMappingSuite(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Host == "route.example.test" {
			if r.URL.Path == "/healthz" {
				if r.Header.Values("X-E2E-Route") != nil {
					t.Fatal("alternate path carried the exact-match header")
				}
				health++
				return
			}
			headers[r.Header.Get("X-E2E-Route")]++
		}
		w.WriteHeader(http.StatusForbidden)
		_, _ = fmt.Fprint(w, "no matching frontend")
	})
	baseline := listenerFallback{"192.0.2.10", mappingHTTPResponse{http.StatusForbidden, "no matching frontend"}}
	if err := suite.verifyRoutingPredicates(t.Context(), baseline); err != nil {
		t.Fatal(err)
	}
	if health != 1 || len(headers) != 2 || headers["run\trun-1234\tactive"] != 1 || headers["run run-1234 active"] != 1 {
		t.Fatalf("received %d health checks and /echo headers %v", health, headers)
	}
}

func TestRoutingGraphExtensionPreservesExistingInfrastructure(t *testing.T) {
	before := routingMappingAudit("")
	if err := requireRoutingGraphExtension(audit.Report{}, audit.Report{}, 2); err == nil {
		t.Fatal("accepted an empty original graph")
	}
	for _, test := range []struct {
		name  string
		alter func(*audit.Report)
	}{
		{"replaced original listener", func(report *audit.Report) { report.Resources[1].ID = "replacement" }},
		{"replaced original pool", func(report *audit.Report) { report.Resources[2].ID = "replacement" }},
		{"reparented original member", func(report *audit.Report) { report.Resources[3].ParentID = "other-pool" }},
		{"missing original member", func(report *audit.Report) { report.Resources = append(report.Resources[:3], report.Resources[4:]...) }},
		{"extra listener", func(report *audit.Report) {
			report.Resources = append(report.Resources, audit.ResourceFinding{Type: "Listener", ID: "third-listener"})
		}},
		{"duplicated rule pool", func(report *audit.Report) {
			report.Resources = append(report.Resources, audit.ResourceFinding{Type: "Pool", ID: "second-pool", ParentID: "lb"})
		}},
		{"duplicated backend members", func(report *audit.Report) {
			report.Resources = append(report.Resources, audit.ResourceFinding{Type: "Member", ID: "duplicate-member", ParentID: "pool"})
		}},
		{"duplicated health monitor", func(report *audit.Report) {
			report.Resources = append(report.Resources, audit.ResourceFinding{Type: "HealthMonitor", ID: "second-monitor", ParentID: "pool"})
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			after := routingMappingAudit("8080")
			test.alter(&after)
			if err := requireRoutingGraphExtension(before, after, 2); err == nil {
				t.Fatal("accepted unexpected replacement or resource count")
			}
		})
	}
	for _, extra := range []string{"8080", "8081"} {
		if err := requireRoutingGraphExtension(before, routingMappingAudit(extra), 2); err != nil {
			t.Fatal(err)
		}
	}
	if err := requireRoutingGraphExtension(before, routingMappingAudit(""), 1); err != nil {
		t.Fatal(err)
	}
}

func TestPortReplacementRequiresOldResourcesAbsent(t *testing.T) {
	original, previous := routingMappingAudit(""), routingMappingAudit("8080")
	if err := requireReplacedRoutingResourcesAbsent(original, previous, routingMappingAudit("8081")); err != nil {
		t.Fatal(err)
	}
	for _, resource := range previous.Resources[len(original.Resources):] {
		t.Run(resource.Type, func(t *testing.T) {
			current := routingMappingAudit("8081")
			current.Resources = append(current.Resources, resource)
			if err := requireReplacedRoutingResourcesAbsent(original, previous, current); err == nil {
				t.Fatal("old port resource remained after replacement")
			}
		})
	}
}

func routingMappingAudit(extra string) audit.Report {
	report := audit.Report{Resources: []audit.ResourceFinding{
		{Type: "LoadBalancer", ID: "lb"},
		{Type: "Listener", ID: "listener-80", ParentID: "lb"},
		{Type: "Pool", ID: "pool", ParentID: "lb"},
		{Type: "Member", ID: "member-a", ParentID: "pool"},
		{Type: "Member", ID: "member-b", ParentID: "pool"},
		{Type: "HealthMonitor", ID: "monitor", ParentID: "pool"},
	}}
	if extra != "" {
		report.Resources = append(report.Resources, audit.ResourceFinding{Type: "Listener", ID: "listener-" + extra, ParentID: "lb"})
	}
	return report
}

func TestRoutingListenerReadinessRequiresCurrentGeneration(t *testing.T) {
	gateway := &gatewayv1.Gateway{ObjectMeta: metav1.ObjectMeta{Generation: 2}, Status: gatewayv1.GatewayStatus{
		Addresses:  []gatewayv1.GatewayStatusAddress{{Type: ptr.To(gatewayv1.IPAddressType), Value: "192.0.2.10"}},
		Conditions: []metav1.Condition{{Type: "Programmed", Status: metav1.ConditionTrue, Reason: "Programmed", ObservedGeneration: 2}},
	}}
	for _, name := range []gatewayv1.SectionName{listenerName, "alternate-port"} {
		gateway.Status.Listeners = append(gateway.Status.Listeners, gatewayv1.ListenerStatus{Name: name, AttachedRoutes: 1, Conditions: []metav1.Condition{
			{Type: "Accepted", Status: metav1.ConditionTrue, Reason: "Accepted", ObservedGeneration: 2},
			{Type: "ResolvedRefs", Status: metav1.ConditionTrue, Reason: "ResolvedRefs", ObservedGeneration: 2},
			{Type: "Programmed", Status: metav1.ConditionTrue, Reason: "Programmed", ObservedGeneration: 2},
			{Type: "Conflicted", Status: metav1.ConditionFalse, Reason: "NoConflicts", ObservedGeneration: 2},
		}})
	}
	attached := map[gatewayv1.SectionName]int32{listenerName: 1, "alternate-port": 1}
	if !routingListenersReady(gateway, attached, "") {
		t.Fatal("current listener status was not ready")
	}
	for _, alter := range []func(*gatewayv1.Gateway){
		func(gateway *gatewayv1.Gateway) { gateway.Status.Conditions[0].ObservedGeneration-- },
		func(gateway *gatewayv1.Gateway) {
			// Listener conditions can be ready while the graph still removes
			// obsolete resources from a port replacement.
			gateway.Status.Conditions[0].Status = metav1.ConditionFalse
			gateway.Status.Conditions[0].Reason = string(gatewayv1.GatewayReasonPending)
		},
		func(gateway *gatewayv1.Gateway) { gateway.Status.Listeners[1].Conditions[2].ObservedGeneration-- },
		func(gateway *gatewayv1.Gateway) { gateway.Status.Listeners[1].AttachedRoutes = 0 },
		func(gateway *gatewayv1.Gateway) { gateway.Status.Listeners = gateway.Status.Listeners[:1] },
		func(gateway *gatewayv1.Gateway) { gateway.Status.Listeners[1] = gateway.Status.Listeners[0] },
	} {
		stale := gateway.DeepCopy()
		alter(stale)
		if routingListenersReady(stale, attached, "") {
			t.Fatal("stale or incomplete listener status was ready")
		}
	}
	gateway.Status.Listeners = append(gateway.Status.Listeners, gatewayv1.ListenerStatus{Name: "unsupported", Conditions: []metav1.Condition{
		{Type: "Accepted", Status: metav1.ConditionFalse, Reason: "UnsupportedProtocol", ObservedGeneration: 2},
	}})
	if !routingListenersReady(gateway, attached, "unsupported") {
		t.Fatal("rejected sibling prevented valid listener readiness")
	}
	gateway.Status.Listeners[1] = gateway.Status.Listeners[2]
	if routingListenersReady(gateway, attached, "unsupported") {
		t.Fatal("a duplicate rejected listener hid a missing attached listener")
	}
}

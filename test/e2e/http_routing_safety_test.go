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
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	configv1alpha1 "github.com/gateway-api-openstack/gateway-api-openstack/api/v1alpha1"
)

func TestRoutingParentsReadyWithUnresolvedReference(t *testing.T) {
	const controllerName = "example.test/gateway"
	route := gatewayv1.HTTPRoute{ObjectMeta: metav1.ObjectMeta{Generation: 2}}
	parents := []gatewayv1.ParentReference{listenerParentRef(listenerName)}
	parent := gatewayv1.RouteParentStatus{ParentRef: parents[0], ControllerName: controllerName, Conditions: []metav1.Condition{
		{Type: "Accepted", Status: metav1.ConditionTrue, Reason: "Accepted", ObservedGeneration: 2},
		{Type: "ResolvedRefs", Status: metav1.ConditionFalse, Reason: "RefNotPermitted", ObservedGeneration: 2},
		{Type: "example.test/Programmed", Status: metav1.ConditionTrue, Reason: "Programmed", ObservedGeneration: 2},
	}}
	route.Status.Parents = []gatewayv1.RouteParentStatus{parent, {ControllerName: "other.test/gateway"}}
	check := func(reason gatewayv1.RouteConditionReason, want bool) {
		t.Helper()
		if got := routingParentsReady(&route, controllerName, parents, reason); got != want {
			t.Fatalf("routingParentsReady with %s returned %t, want %t", reason, got, want)
		}
	}
	check(gatewayv1.RouteReasonRefNotPermitted, true)
	route.Status.Parents[0].ParentRef = listenerParentRef("removed")
	check(gatewayv1.RouteReasonRefNotPermitted, false)
	route.Status.Parents[0].ParentRef = parents[0]
	check(gatewayv1.RouteReasonBackendNotFound, false)
	check(gatewayv1.RouteReasonResolvedRefs, false)
	route.Status.Parents[0].Conditions[2].Status = metav1.ConditionFalse
	check(gatewayv1.RouteReasonRefNotPermitted, false)
	route.Status.Parents[0].Conditions[2].Status = metav1.ConditionTrue
	route.Generation++
	check(gatewayv1.RouteReasonRefNotPermitted, false)
}

func TestRoutingParentStatuses(t *testing.T) {
	const controllerName = "example.test/gateway"
	const routeNamespace gatewayv1.Namespace = "routes"
	first := listenerParentRef("http")
	second := listenerParentRef("alternate")
	second.Namespace = ptr.To(gatewayv1.Namespace("gateways"))
	second.Port = ptr.To(gatewayv1.PortNumber(8080))
	parents := []gatewayv1.ParentReference{first, second}
	explicit := first
	explicit.Group = ptr.To(gatewayv1.Group(gatewayv1.GroupName))
	explicit.Kind = ptr.To(gatewayv1.Kind("Gateway"))
	explicit.Namespace = ptr.To(routeNamespace)
	status := func(ref gatewayv1.ParentReference) gatewayv1.RouteParentStatus {
		return gatewayv1.RouteParentStatus{ParentRef: ref, ControllerName: controllerName, Conditions: []metav1.Condition{
			{Type: "Accepted", Status: metav1.ConditionFalse, Reason: "NotAllowedByListeners", ObservedGeneration: 3},
			{Type: "ResolvedRefs", Status: metav1.ConditionTrue, Reason: "ResolvedRefs", ObservedGeneration: 3},
		}}
	}
	foreign := status(second)
	foreign.ControllerName = "other.test/gateway"
	stale := status(second)
	stale.Conditions[0].ObservedGeneration--
	check := func(t *testing.T, want bool, statuses ...gatewayv1.RouteParentStatus) {
		t.Helper()
		route := &gatewayv1.HTTPRoute{ObjectMeta: metav1.ObjectMeta{Namespace: string(routeNamespace), Generation: 3}}
		route.Status.Parents = statuses
		got := routingParentsDenied(route, controllerName, parents, gatewayv1.RouteReasonNotAllowedByListeners, gatewayv1.RouteReasonResolvedRefs)
		if got != want {
			t.Errorf("routingParentsDenied returned %t, want %t", got, want)
		}
	}
	t.Run("reordered with explicit defaults and a foreign status", func(t *testing.T) {
		check(t, true, foreign, status(second), status(explicit))
	})
	t.Run("missing second parent", func(t *testing.T) { check(t, false, status(first)) })
	t.Run("duplicate under defaulting", func(t *testing.T) { check(t, false, status(first), status(explicit)) })
	t.Run("unexpected extra parent", func(t *testing.T) {
		check(t, false, status(first), status(second), status(listenerParentRef("removed")))
	})
	t.Run("only a foreign status for second parent", func(t *testing.T) { check(t, false, status(first), foreign) })
	t.Run("stale condition on second parent", func(t *testing.T) { check(t, false, status(first), stale) })
	t.Run("rejected listener with stale backend status", func(t *testing.T) {
		mixed := status(second)
		mixed.Conditions[1].ObservedGeneration--
		check(t, false, status(first), mixed)
	})
	for _, test := range []struct {
		name   string
		change func(*gatewayv1.ParentReference)
	}{
		{"core API group", func(ref *gatewayv1.ParentReference) { ref.Group = ptr.To(gatewayv1.Group("")) }},
		{"Service parent", func(ref *gatewayv1.ParentReference) { ref.Kind = ptr.To(gatewayv1.Kind("Service")) }},
		{"missing cross-namespace target", func(ref *gatewayv1.ParentReference) { ref.Namespace = nil }},
		{"different Gateway", func(ref *gatewayv1.ParentReference) { ref.Name = "another-gateway" }},
		{"different section", func(ref *gatewayv1.ParentReference) { ref.SectionName = first.SectionName }},
		{"different port", func(ref *gatewayv1.ParentReference) { ref.Port = ptr.To(gatewayv1.PortNumber(80)) }},
		{"missing port", func(ref *gatewayv1.ParentReference) { ref.Port = nil }},
	} {
		t.Run(test.name, func(t *testing.T) {
			other := second
			test.change(&other)
			check(t, false, status(first), status(other))
		})
	}
}

func TestRoutingParentsDeniedByMissingGrant(t *testing.T) {
	const controllerName = "example.test/gateway"
	route := &gatewayv1.HTTPRoute{ObjectMeta: metav1.ObjectMeta{Namespace: "routes", Generation: 2}}
	parent := gatewayv1.ParentReference{Name: gatewayName, Namespace: ptr.To(gatewayv1.Namespace("gateways"))}
	parents := []gatewayv1.ParentReference{parent}
	route.Status.Parents = []gatewayv1.RouteParentStatus{{
		ParentRef: parent, ControllerName: controllerName, Conditions: []metav1.Condition{
			{Type: "Accepted", Status: metav1.ConditionTrue, Reason: "Accepted", ObservedGeneration: 2},
			{Type: "ResolvedRefs", Status: metav1.ConditionFalse, Reason: "RefNotPermitted", ObservedGeneration: 2},
		},
	}}
	denied := func() bool {
		return routingParentsDenied(route, controllerName, parents, gatewayv1.RouteReasonAccepted, gatewayv1.RouteReasonRefNotPermitted)
	}
	if !denied() {
		t.Fatal("missing grant should leave the parent accepted and the backend reference unresolved")
	}
	accepted := &route.Status.Parents[0].Conditions[0]
	accepted.Status, accepted.Reason = metav1.ConditionFalse, "NotAllowedByListeners"
	if denied() {
		t.Fatal("unresolved reference hid an unexpected attachment rejection")
	}
}

func TestRoutingUpdatesRejectReplacedObjects(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := gatewayv1.Install(scheme); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name   string
		uid    types.UID
		marker string
	}{
		{"replacement", "other-uid", "run-1234"}, {"foreign run", "expected-uid", "another-run"},
	} {
		t.Run(test.name, func(t *testing.T) {
			metadata := metav1.ObjectMeta{Namespace: "e2e", UID: test.uid, Annotations: map[string]string{runAnnotation: test.marker}}
			gateway := &gatewayv1.Gateway{ObjectMeta: *metadata.DeepCopy()}
			gateway.Name = gatewayName
			route := &gatewayv1.HTTPRoute{ObjectMeta: *metadata.DeepCopy()}
			route.Name = routeName
			kube := fake.NewClientBuilder().WithScheme(scheme).WithObjects(gateway, route).Build()
			suite := &openStackSuite{client: kube, config: e2eConfig{Namespace: "e2e", RunID: "run-1234"}, gatewayUID: "expected-uid"}
			if err := suite.patchRoutingGateway(context.Background(), gatewayv1.GatewaySpec{}); err == nil {
				t.Fatal("updated unowned Gateway")
			}
			if err := suite.patchRoutingRoute(context.Background(), client.ObjectKeyFromObject(route), "expected-uid", gatewayv1.HTTPRouteSpec{}); err == nil {
				t.Fatal("updated unowned HTTPRoute")
			}
		})
	}
}

func TestEndpointFixtureUsesServiceInputsWithoutNodePorts(t *testing.T) {
	suite := &openStackSuite{config: e2eConfig{Namespace: "e2e", RunID: "run-1234", BackendMemberMode: configv1alpha1.MemberModeEndpoint}}
	service := suite.backendService()
	if service.Spec.Type != corev1.ServiceTypeClusterIP || service.Spec.ExternalTrafficPolicy != "" || service.Spec.Ports[0].NodePort != 0 {
		t.Fatal("Endpoint fixture depends on NodePort")
	}
	endpoints := []discoveryv1.Endpoint{{Addresses: []string{"10.0.0.10"}, Conditions: discoveryv1.EndpointConditions{Ready: ptr.To(true)}}}
	manual := endpointSliceForService(service, endpoints, suite.config.RunID)
	if len(manual.OwnerReferences) != 0 || manual.Labels[discoveryv1.LabelServiceName] != service.Name || manual.Ports[0].Port == nil || *manual.Ports[0].Port != backendPort {
		t.Fatal("manual EndpointSlice mapping is invalid")
	}
	manual.Endpoints[0].Addresses[0] = "10.0.0.20"
	*manual.Endpoints[0].Conditions.Ready = false
	if endpoints[0].Addresses[0] != "10.0.0.10" || !*endpoints[0].Conditions.Ready {
		t.Fatal("manual EndpointSlice aliases observed inputs")
	}
}

func TestEndpointCollectionRejectsForeignPodAndAddress(t *testing.T) {
	for _, test := range []struct {
		name      string
		alter     func(*corev1.Pod, *appsv1.ReplicaSet, *discoveryv1.EndpointSlice)
		wantError bool
	}{
		{name: "owned IPv4 endpoint"},
		{name: "foreign ReplicaSet", alter: func(_ *corev1.Pod, rs *appsv1.ReplicaSet, _ *discoveryv1.EndpointSlice) {
			rs.OwnerReferences[0].UID = "foreign"
		}, wantError: true},
		{name: "stale Pod", alter: func(p *corev1.Pod, _ *appsv1.ReplicaSet, _ *discoveryv1.EndpointSlice) { p.UID = "new-pod" }, wantError: true},
		{name: "unrelated address", alter: func(_ *corev1.Pod, _ *appsv1.ReplicaSet, e *discoveryv1.EndpointSlice) {
			e.Endpoints[0].Addresses[0] = "10.0.0.99"
		}, wantError: true},
		{name: "duplicate address", alter: func(_ *corev1.Pod, _ *appsv1.ReplicaSet, e *discoveryv1.EndpointSlice) {
			e.Endpoints = append(e.Endpoints, e.Endpoints[0])
		}, wantError: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			scheme := runtime.NewScheme()
			for _, add := range []func(*runtime.Scheme) error{corev1.AddToScheme, appsv1.AddToScheme, discoveryv1.AddToScheme} {
				if err := add(scheme); err != nil {
					t.Fatal(err)
				}
			}
			suite := &openStackSuite{config: e2eConfig{Namespace: "e2e", RunID: "run-1234", BackendReplicas: 1}, backendServiceUID: "service-uid", backendDeploymentUID: "deployment-uid"}
			service := suite.backendService()
			service.UID = suite.backendServiceUID
			rs := &appsv1.ReplicaSet{ObjectMeta: metav1.ObjectMeta{Namespace: "e2e", Name: "replicas", UID: "replicas-uid", OwnerReferences: []metav1.OwnerReference{{Kind: "Deployment", UID: suite.backendDeploymentUID, Controller: ptr.To(true)}}}}
			pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "e2e", Name: "backend-pod", UID: "pod-uid", OwnerReferences: []metav1.OwnerReference{{Kind: "ReplicaSet", Name: rs.Name, UID: rs.UID, Controller: ptr.To(true)}}}, Status: corev1.PodStatus{Phase: corev1.PodRunning, PodIP: "10.0.0.10", Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}}}
			endpoints := endpointSliceForService(service, []discoveryv1.Endpoint{{Addresses: []string{pod.Status.PodIP}, Conditions: discoveryv1.EndpointConditions{Ready: ptr.To(true)}, TargetRef: &corev1.ObjectReference{Kind: "Pod", Namespace: pod.Namespace, Name: pod.Name, UID: pod.UID}}}, suite.config.RunID)
			endpoints.OwnerReferences = []metav1.OwnerReference{{Kind: "Service", UID: service.UID, Controller: ptr.To(true)}}
			if test.alter != nil {
				test.alter(pod, rs, endpoints)
			}
			suite.client = fake.NewClientBuilder().WithScheme(scheme).WithObjects(service, rs, pod, endpoints).Build()
			result, err := suite.ownedBackendEndpoints(context.Background())
			if (err != nil) != test.wantError {
				t.Fatalf("ownedBackendEndpoints returned %d endpoints, %v", len(result), err)
			}
		})
	}
}

func TestExpandedChecksRequireSelectedResults(t *testing.T) {
	config := reportTestConfig(projectModeShared)
	config.HTTPRouting, config.EndpointBackends = true, true
	config.HTTPRedirect = true
	report := newE2EReport(time.Now(), config)
	for i := range report.Checks {
		report.Checks[i].Status = statusPassed
	}
	for _, name := range []string{checkHTTPRouting, checkHTTPRedirect, checkEndpointBackends} {
		if err := report.setCheck(name, statusNotRun, checkSummaryFailed); err != nil {
			t.Fatal(err)
		}
		if overallStatus(report.Checks, report.requiredChecks...) != statusNotRun {
			t.Fatal("unexecuted expanded scenario reported success")
		}
		if err := report.setCheck(name, statusPassed, checkSummaryPassed); err != nil {
			t.Fatal(err)
		}
	}
}

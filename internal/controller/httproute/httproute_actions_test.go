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

package httproute

import (
	"errors"
	"strings"
	"testing"
	"time"

	apiequality "k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"github.com/gateway-api-openstack/gateway-api-openstack/internal/controller/graph"
)

func TestUnprogrammableRoutesDoNotBindOrProvision(t *testing.T) {
	backend := gatewayv1.HTTPBackendRef{BackendRef: gatewayv1.BackendRef{
		BackendObjectReference: gatewayv1.BackendObjectReference{Name: "backend", Port: ptr.To(gatewayv1.PortNumber(80))},
	}}
	crossNamespaceBackend := *backend.DeepCopy()
	crossNamespaceBackend.Namespace = ptr.To(gatewayv1.Namespace("shared"))
	weightedBackend := *backend.DeepCopy()
	weightedBackend.Weight = ptr.To(int32(3))
	secondBackend := *backend.DeepCopy()
	secondBackend.Name, secondBackend.Weight = "second", ptr.To(int32(2))
	missingBackend := *backend.DeepCopy()
	missingBackend.Name, missingBackend.Weight = "missing", ptr.To(int32(5))
	zeroBackend := *backend.DeepCopy()
	zeroBackend.Weight = ptr.To(int32(0))
	otherPort := *backend.DeepCopy()
	otherPort.Port = ptr.To(gatewayv1.PortNumber(8080))
	wrongGroup, wrongKind := backend, backend
	wrongGroup.Group, wrongKind.Kind = ptr.To(gatewayv1.Group("example.test")), ptr.To(gatewayv1.Kind("Secret"))
	filtered := *backend.DeepCopy()
	filtered.Filters = []gatewayv1.HTTPRouteFilter{{Type: gatewayv1.HTTPRouteFilterRequestHeaderModifier, RequestHeaderModifier: &gatewayv1.HTTPHeaderFilter{}}}
	headers := []gatewayv1.HTTPRouteFilter{{
		Type: gatewayv1.HTTPRouteFilterRequestHeaderModifier,
		RequestHeaderModifier: &gatewayv1.HTTPHeaderFilter{
			Add:    []gatewayv1.HTTPHeader{{Name: "X-Added", Value: "one"}},
			Set:    []gatewayv1.HTTPHeader{{Name: "X-Replaced", Value: "two"}},
			Remove: []string{"X-Removed"},
		},
	}}
	for _, test := range []struct {
		name           string
		filters        []gatewayv1.HTTPRouteFilter
		backends       []gatewayv1.HTTPBackendRef
		readyServices  []string
		emptyServices  []string
		message        string
		acceptedReason gatewayv1.RouteConditionReason
		resolvedReason gatewayv1.RouteConditionReason
	}{
		{name: "request headers with backend", filters: headers, backends: []gatewayv1.HTTPBackendRef{backend}, message: "route-scoped header operations"},
		{name: "request headers without backend", filters: headers, message: "route-scoped header operations"},
		{name: "empty header filter without backend", filters: []gatewayv1.HTTPRouteFilter{{
			Type: gatewayv1.HTTPRouteFilterRequestHeaderModifier, RequestHeaderModifier: &gatewayv1.HTTPHeaderFilter{},
		}}, message: "HTTP 500"},
		{name: "request hostname redirect", filters: []gatewayv1.HTTPRouteFilter{{
			Type:            gatewayv1.HTTPRouteFilterRequestRedirect,
			RequestRedirect: &gatewayv1.HTTPRequestRedirectFilter{},
		}}, message: "request-hostname preservation"},
		{name: "redirect without configured capability", filters: []gatewayv1.HTTPRouteFilter{{
			Type:            gatewayv1.HTTPRouteFilterRequestRedirect,
			RequestRedirect: &gatewayv1.HTTPRequestRedirectFilter{Hostname: ptr.To(gatewayv1.PreciseHostname("example.test"))},
		}}, message: "Octavia API version 2.9"},
		{name: "duplicate header filters", filters: []gatewayv1.HTTPRouteFilter{headers[0], headers[0]},
			message: "cannot be repeated", acceptedReason: gatewayv1.RouteReasonIncompatibleFilters},
		{name: "redirect with rewrite", filters: []gatewayv1.HTTPRouteFilter{
			{Type: gatewayv1.HTTPRouteFilterRequestRedirect, RequestRedirect: &gatewayv1.HTTPRequestRedirectFilter{}},
			{Type: gatewayv1.HTTPRouteFilterURLRewrite, URLRewrite: &gatewayv1.HTTPURLRewriteFilter{}},
		}, message: "cannot be combined", acceptedReason: gatewayv1.RouteReasonIncompatibleFilters},
		{name: "redirect with backend", filters: []gatewayv1.HTTPRouteFilter{{
			Type: gatewayv1.HTTPRouteFilterRequestRedirect, RequestRedirect: &gatewayv1.HTTPRequestRedirectFilter{},
		}}, backends: []gatewayv1.HTTPBackendRef{backend}, message: "cannot be combined", acceptedReason: gatewayv1.RouteReasonIncompatibleFilters},
		{name: "conflicting header operations", filters: []gatewayv1.HTTPRouteFilter{{
			Type: gatewayv1.HTTPRouteFilterRequestHeaderModifier,
			RequestHeaderModifier: &gatewayv1.HTTPHeaderFilter{
				Set: []gatewayv1.HTTPHeader{{Name: "X-Value", Value: "set"}}, Remove: []string{"x-value"},
			},
		}}, message: "only one operation", acceptedReason: gatewayv1.RouteReasonIncompatibleFilters},
		{name: "missing header configuration", filters: []gatewayv1.HTTPRouteFilter{{Type: gatewayv1.HTTPRouteFilterRequestHeaderModifier}},
			message: "requires requestHeaderModifier"},
		{name: "unknown filter after conflicting filters", filters: []gatewayv1.HTTPRouteFilter{headers[0], headers[0], {Type: "FutureFilter"}},
			message: "FutureFilter"},
		{name: "extended redirect scheme", filters: []gatewayv1.HTTPRouteFilter{{
			Type: gatewayv1.HTTPRouteFilterRequestRedirect, RequestRedirect: &gatewayv1.HTTPRequestRedirectFilter{Scheme: ptr.To("https")},
		}}, message: "outside the Core HTTP profile"},
		{name: "omitted backend", message: "HTTP 500"},
		{name: "empty backends", backends: []gatewayv1.HTTPBackendRef{}, message: "HTTP 500"},
		{name: "multiple positive backend weights", backends: []gatewayv1.HTTPBackendRef{weightedBackend, secondBackend},
			readyServices: []string{"backend", "second"}, message: "must select the same Service port"},
		{name: "same name in different namespaces", backends: []gatewayv1.HTTPBackendRef{backend, crossNamespaceBackend},
			message: "must select the same Service port"},
		{name: "same Service with different ports", backends: []gatewayv1.HTTPBackendRef{backend, otherPort},
			message: "must select the same Service port"},
		{name: "same name with a different group", backends: []gatewayv1.HTTPBackendRef{backend, wrongGroup},
			message: "core Service", resolvedReason: gatewayv1.RouteReasonInvalidKind},
		{name: "same name with a different kind", backends: []gatewayv1.HTTPBackendRef{backend, wrongKind},
			message: "core Service", resolvedReason: gatewayv1.RouteReasonInvalidKind},
		{name: "backend filter on a repeated reference", backends: []gatewayv1.HTTPBackendRef{backend, filtered},
			message: "backendRef filters are not supported"},
		{name: "weighted empty and invalid backend shares", backends: []gatewayv1.HTTPBackendRef{weightedBackend, secondBackend, missingBackend},
			readyServices: []string{"backend"}, emptyServices: []string{"second"}, message: "must select the same Service port"},
		{name: "all backend weights zero", backends: []gatewayv1.HTTPBackendRef{zeroBackend},
			readyServices: []string{"backend"}, message: "positive weight"},
		{name: "missing Service", backends: []gatewayv1.HTTPBackendRef{backend}, message: "not found", resolvedReason: gatewayv1.RouteReasonBackendNotFound},
		{name: "denied Service reference", backends: []gatewayv1.HTTPBackendRef{crossNamespaceBackend}, message: "not permitted", resolvedReason: gatewayv1.RouteReasonRefNotPermitted},
	} {
		t.Run(test.name, func(t *testing.T) {
			cfg := testConfig()
			class, gateway := providerRouteParentObjects(cfg)
			route := mapperTestHTTPRoute(gateway.Namespace, "route", gatewayv1.ParentReference{Name: gatewayv1.ObjectName(gateway.Name)}, "backend")
			route.UID, route.Generation = "route-uid", 1
			route.Spec.Rules[0].Filters = test.filters
			route.Spec.Rules[0].BackendRefs = test.backends
			route.Annotations = map[string]string{"example.test/foreign": "preserve"}
			route.Finalizers = []string{"example.test/foreign"}
			foreignParent := gatewayv1.RouteParentStatus{
				ParentRef: gatewayv1.ParentReference{Name: "other"}, ControllerName: "example.test/foreign",
				Conditions: []metav1.Condition{{Type: "Accepted", Status: metav1.ConditionTrue, Reason: "Accepted", LastTransitionTime: metav1.NewTime(time.Unix(1, 0).UTC())}},
			}
			route.Status.Parents = []gatewayv1.RouteParentStatus{foreignParent}
			objects := []client.Object{class, gateway, route}
			for i, name := range test.readyServices {
				service, endpoints, node := validNodePortBackend(gateway.Namespace, name)
				service.Spec.Ports[0].NodePort += int32(i)
				objects = append(objects, service, endpoints)
				if i == 0 {
					objects = append(objects, node)
				}
			}
			for i, name := range test.emptyServices {
				service, _, _ := validNodePortBackend(gateway.Namespace, name)
				service.Spec.Ports[0].NodePort += int32(len(test.readyServices) + i)
				objects = append(objects, service)
			}
			kubeClient := indexedFakeClientBuilder(testScheme(t), cfg).WithStatusSubresource(route).WithObjects(objects...).Build()
			provider := &recordingProvider{}
			r := newTestReconciler(Reconciler{Client: kubeClient, APIReader: kubeClient, Config: cfg, Coordinator: &graph.Coordinator{}}, provider)
			_, err := r.buildRouteModelWithReader(t.Context(), kubeClient, route, gateway)
			if err == nil || !strings.Contains(err.Error(), test.message) {
				t.Fatalf("route model error=%v, want %q", err, test.message)
			}
			if test.resolvedReason == "" {
				var unsupported *routeBuildError
				kind := routeErrorUnsupported
				if test.acceptedReason == gatewayv1.RouteReasonIncompatibleFilters {
					kind = routeErrorIncompatibleFilters
				}
				if !errors.As(err, &unsupported) || unsupported.kind != kind {
					t.Fatalf("unsupported action error=%v", err)
				}
			}
			request := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(route)}
			for range 2 {
				if _, err := r.Reconcile(t.Context(), request); err != nil {
					t.Fatal(err)
				}
			}
			var current gatewayv1.HTTPRoute
			if err := kubeClient.Get(t.Context(), request.NamespacedName, &current); err != nil {
				t.Fatal(err)
			}
			if !apiequality.Semantic.DeepEqual(current.Annotations, route.Annotations) || !apiequality.Semantic.DeepEqual(current.Finalizers, route.Finalizers) || len(current.Status.Parents) != 2 {
				t.Fatalf("unprogrammable route acquired binding metadata or lost foreign status: %#v", current)
			}
			for _, parent := range current.Status.Parents {
				if parent.ControllerName == foreignParent.ControllerName {
					if !apiequality.Semantic.DeepEqual(parent, foreignParent) {
						t.Fatalf("foreign parent status changed: got=%#v want=%#v", parent, foreignParent)
					}
					continue
				}
				acceptedStatus, acceptedReason := metav1.ConditionFalse, gatewayv1.RouteReasonUnsupportedValue
				if test.acceptedReason != "" {
					acceptedReason = test.acceptedReason
				}
				resolvedStatus, resolvedReason := metav1.ConditionUnknown, gatewayv1.RouteReasonPending
				if test.resolvedReason != "" {
					acceptedStatus, acceptedReason = metav1.ConditionTrue, gatewayv1.RouteReasonAccepted
					resolvedStatus, resolvedReason = metav1.ConditionFalse, test.resolvedReason
				}
				accepted := meta.FindStatusCondition(parent.Conditions, string(gatewayv1.RouteConditionAccepted))
				if accepted == nil || accepted.Status != acceptedStatus || accepted.Reason != string(acceptedReason) || accepted.ObservedGeneration != route.Generation {
					t.Fatalf("Accepted condition=%#v", accepted)
				}
				resolved := meta.FindStatusCondition(parent.Conditions, string(gatewayv1.RouteConditionResolvedRefs))
				if resolved == nil || resolved.Status != resolvedStatus || resolved.Reason != string(resolvedReason) || resolved.ObservedGeneration != route.Generation {
					t.Fatalf("ResolvedRefs condition=%#v", resolved)
				}
			}
			if len(provider.GatewaySpecs())+len(provider.RouteSpecs())+len(provider.DeletedGateways())+len(provider.DeletedRoutes()) != 0 {
				t.Fatal("unprogrammable route called the cloud provider")
			}
		})
	}
}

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
	"context"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"github.com/gateway-api-openstack/gateway-api-openstack/internal/controller/graph"
)

func TestRedirectBindsBeforeProvisioningWithoutBackendReads(t *testing.T) {
	cfg := testConfig()
	cfg.SupportsHTTPRedirects = true
	class, gateway := providerRouteParentObjects(cfg)
	route := mapperTestHTTPRoute(gateway.Namespace, "redirect", gatewayv1.ParentReference{Name: gatewayv1.ObjectName(gateway.Name)}, "unused")
	route.UID, route.Generation = "redirect-uid", 1
	route.Spec.Rules[0].BackendRefs = nil
	route.Spec.Rules[0].Filters = []gatewayv1.HTTPRouteFilter{{
		Type:            gatewayv1.HTTPRouteFilterRequestRedirect,
		RequestRedirect: &gatewayv1.HTTPRequestRedirectFilter{Hostname: ptr.To(gatewayv1.PreciseHostname("target.example.test"))},
	}}
	specific := route.Spec.Rules[0].DeepCopy()
	specific.Filters[0].RequestRedirect.Hostname = ptr.To(gatewayv1.PreciseHostname("other.example.test"))
	specific.Matches = []gatewayv1.HTTPRouteMatch{{Path: &gatewayv1.HTTPPathMatch{
		Type: ptr.To(gatewayv1.PathMatchExact), Value: ptr.To("/specific"),
	}}}
	route.Spec.Rules = append(route.Spec.Rules, *specific)
	kube := indexedFakeClientBuilder(testScheme(t), cfg).WithStatusSubresource(route).WithObjects(class, gateway, route).Build()
	reader := interceptor.NewClient(kube, interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, object client.Object, opts ...client.GetOption) error {
			if _, ok := object.(*corev1.Service); ok {
				t.Fatal("redirect read a backend Service")
			}
			return c.Get(ctx, key, object, opts...)
		},
		List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			switch list.(type) {
			case *corev1.NodeList, *discoveryv1.EndpointSliceList:
				t.Fatalf("redirect listed backend inputs: %T", list)
			}
			return c.List(ctx, list, opts...)
		},
	})
	provider := &recordingProvider{}
	r := newTestReconciler(Reconciler{Client: reader, APIReader: reader, Config: cfg, Coordinator: &graph.Coordinator{}}, provider)
	request := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(route)}
	if _, err := r.Reconcile(t.Context(), request); err != nil {
		t.Fatal(err)
	}
	current := &gatewayv1.HTTPRoute{}
	if err := kube.Get(t.Context(), request.NamespacedName, current); err != nil {
		t.Fatal(err)
	}
	if !routeHasBindingAnnotations(cfg, current) || len(provider.Calls) != 0 {
		t.Fatalf("redirect provisioned before durable binding: finalizers=%v calls=%d", current.Finalizers, len(provider.Calls))
	}
	for range 4 {
		if _, err := r.Reconcile(t.Context(), request); err != nil {
			t.Fatal(err)
		}
	}
	specs := provider.RouteSpecs()
	if len(specs) == 0 {
		t.Fatal("redirect never reached the graph provider")
	}
	desired := specs[len(specs)-1]
	if len(desired.Rules) != 2 {
		t.Fatalf("redirect rules = %#v", desired.Rules)
	}
	for i, wantTarget := range []string{"http://target.example.test", "http://other.example.test"} {
		rule := desired.Rules[i]
		if rule.Index != i || len(rule.Members) != 0 || len(rule.Matches) != 1 {
			t.Fatalf("rule %d = %#v", i, rule)
		}
		match := rule.Matches[0]
		if match.Redirect == nil || match.Redirect.Prefix != wantTarget || match.Priority != 1-i {
			t.Fatalf("redirect match on rule %d = %#v", i, match)
		}
	}
	if err := kube.Get(t.Context(), request.NamespacedName, current); err != nil {
		t.Fatal(err)
	}
	if len(current.Status.Parents) != 1 {
		t.Fatalf("parent statuses=%#v", current.Status.Parents)
	}
	for _, kind := range []string{string(gatewayv1.RouteConditionAccepted), string(gatewayv1.RouteConditionResolvedRefs)} {
		condition := meta.FindStatusCondition(current.Status.Parents[0].Conditions, kind)
		if condition == nil || condition.Status != metav1.ConditionTrue || condition.ObservedGeneration != route.Generation {
			t.Fatalf("redirect condition %s = %#v", kind, condition)
		}
	}
	programmed := meta.FindStatusCondition(current.Status.Parents[0].Conditions, cfg.Domain()+"/Programmed")
	if programmed == nil || programmed.Status != metav1.ConditionTrue || programmed.ObservedGeneration != route.Generation ||
		programmed.Message != "Octavia has programmed the HTTPRoute rules" {
		t.Fatalf("redirect Programmed condition = %#v", programmed)
	}

	// Adding a backend to the more specific rule must not leave the broad
	// redirect active after the whole Route is rejected.
	forward := mapperTestHTTPRoute(route.Namespace, route.Name, route.Spec.ParentRefs[0], "unavailable")
	current.Spec.Rules[1] = forward.Spec.Rules[0]
	current.Generation++
	if err := kube.Update(t.Context(), current); err != nil {
		t.Fatal(err)
	}
	for range 5 {
		if _, err := r.Reconcile(t.Context(), request); err != nil {
			t.Fatal(err)
		}
	}
	if err := kube.Get(t.Context(), request.NamespacedName, current); err != nil {
		t.Fatal(err)
	}
	accepted := meta.FindStatusCondition(current.Status.Parents[0].Conditions, string(gatewayv1.RouteConditionAccepted))
	if accepted == nil || accepted.Status != metav1.ConditionFalse || accepted.ObservedGeneration != current.Generation ||
		routeHasBindingAnnotations(cfg, current) || len(provider.DeletedRoutes()) != 1 {
		t.Fatalf("mixed-action edit: accepted=%#v bindings=%t deletes=%v", accepted, routeHasBindingAnnotations(cfg, current), provider.DeletedRoutes())
	}
}

func TestUnrepresentableMatchesDoNotAcquireRouteBinding(t *testing.T) {
	for _, name := range []string{"path", "redirect prefix"} {
		t.Run(name, func(t *testing.T) {
			cfg := testConfig()
			cfg.SupportsHTTPRedirects = true
			class, gateway := providerRouteParentObjects(cfg)
			route := mapperTestHTTPRoute(gateway.Namespace, "route", gatewayv1.ParentReference{Name: gatewayv1.ObjectName(gateway.Name)}, "backend")
			route.UID, route.Generation = "route-uid", 1
			objects := []client.Object{class, gateway, route}
			if name == "path" {
				route.Spec.Rules[0].Matches = []gatewayv1.HTTPRouteMatch{{Path: &gatewayv1.HTTPPathMatch{Type: ptr.To(gatewayv1.PathMatchExact), Value: ptr.To("/" + strings.Repeat("a", 1024))}}}
				service, slices, node := validNodePortBackend(gateway.Namespace, "backend")
				objects = append(objects, service, slices, node)
			} else {
				route.Spec.Rules[0].BackendRefs = nil
				route.Spec.Rules[0].Filters = []gatewayv1.HTTPRouteFilter{{Type: gatewayv1.HTTPRouteFilterRequestRedirect, RequestRedirect: &gatewayv1.HTTPRequestRedirectFilter{Hostname: ptr.To(gatewayv1.PreciseHostname(strings.Repeat("a.", 124) + "a"))}}}
			}
			kube := indexedFakeClientBuilder(testScheme(t), cfg).WithStatusSubresource(route).WithObjects(objects...).Build()
			provider := &recordingProvider{}
			r := newTestReconciler(Reconciler{Client: kube, APIReader: kube, Config: cfg, Coordinator: &graph.Coordinator{}}, provider)
			request := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(route)}
			for range 2 {
				if _, err := r.Reconcile(t.Context(), request); err != nil {
					t.Fatal(err)
				}
			}
			current := &gatewayv1.HTTPRoute{}
			if err := kube.Get(t.Context(), request.NamespacedName, current); err != nil {
				t.Fatal(err)
			}
			if routeHasBindingAnnotations(cfg, current) || len(current.Finalizers) != 0 || len(provider.Calls) != 0 {
				t.Fatalf("unrepresentable input acquired resources: annotations=%v finalizers=%v calls=%d", current.Annotations, current.Finalizers, len(provider.Calls))
			}
			if len(current.Status.Parents) != 1 {
				t.Fatalf("missing rejection: %#v", current.Status)
			}
			accepted := meta.FindStatusCondition(current.Status.Parents[0].Conditions, string(gatewayv1.RouteConditionAccepted))
			if accepted == nil || accepted.Status != metav1.ConditionFalse || accepted.Reason != string(gatewayv1.RouteReasonUnsupportedValue) {
				t.Fatalf("rejection=%#v", accepted)
			}
		})
	}
}

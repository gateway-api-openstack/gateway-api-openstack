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
	if len(desired.Rules) != 1 || len(desired.Rules[0].Members) != 0 || len(desired.Rules[0].Matches) != 1 || desired.Rules[0].Matches[0].Redirect == nil {
		t.Fatalf("redirect graph = %#v", desired)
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
				route.Spec.Rules[0].Matches = []gatewayv1.HTTPRouteMatch{{Path: &gatewayv1.HTTPPathMatch{Type: ptr.To(gatewayv1.PathMatchExact), Value: ptr.To("/" + strings.Repeat("a", 255))}}}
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

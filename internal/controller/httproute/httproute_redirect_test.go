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
	// The modifier applies only to requests sent to a backend. Neither filter
	// order changes the Location or turns the redirect into a forwarding rule.
	modifier := gatewayv1.HTTPRouteFilter{Type: gatewayv1.HTTPRouteFilterRequestHeaderModifier,
		RequestHeaderModifier: &gatewayv1.HTTPHeaderFilter{Set: []gatewayv1.HTTPHeader{{Name: "X-Target", Value: "unused"}}}}
	route.Spec.Rules[0].Filters = append(route.Spec.Rules[0].Filters, modifier)
	specific.Filters = append([]gatewayv1.HTTPRouteFilter{modifier}, specific.Filters...)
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

func TestUnrepresentableRouteCannotReserveGateway(t *testing.T) {
	for _, name := range []string{"header", "redirect prefix", "HTTPS hostname"} {
		t.Run(name, func(t *testing.T) {
			cfg := testConfig()
			cfg.SupportsHTTPRedirects = true
			class, gateway := providerRouteParentObjects(cfg)
			route := mapperTestHTTPRoute(gateway.Namespace, "route", gatewayv1.ParentReference{Name: gatewayv1.ObjectName(gateway.Name)}, "backend")
			route.UID, route.Generation = "route-uid", 1
			wantReason := gatewayv1.RouteReasonUnsupportedValue
			switch name {
			case "header":
				route.Spec.Rules[0].Matches = []gatewayv1.HTTPRouteMatch{{Headers: []gatewayv1.HTTPHeaderMatch{{Name: "x-list", Value: "one,two"}}}}
			case "redirect prefix":
				route.Spec.Rules[0].BackendRefs = nil
				route.Spec.Rules[0].Filters = []gatewayv1.HTTPRouteFilter{{Type: gatewayv1.HTTPRouteFilterRequestRedirect, RequestRedirect: &gatewayv1.HTTPRequestRedirectFilter{Hostname: ptr.To(gatewayv1.PreciseHostname(strings.Repeat("a.", 124) + "a"))}}}
			case "HTTPS hostname":
				gateway.Spec.Listeners[0].Hostname = ptr.To(gatewayv1.Hostname("http.example.test"))
				gateway.Spec.Listeners = append(gateway.Spec.Listeners, gatewayv1.Listener{
					Name: "https", Port: 443, Protocol: gatewayv1.HTTPSProtocolType, Hostname: ptr.To(gatewayv1.Hostname("tls.example.test")),
					TLS: &gatewayv1.ListenerTLSConfig{CertificateRefs: []gatewayv1.SecretObjectReference{{Name: "tls"}}},
				})
				route.Spec.Hostnames = []gatewayv1.Hostname{"tls.example.test"}
				wantReason = gatewayv1.RouteReasonNoMatchingListenerHostname
			}
			// At the same timestamp the first Route wins by name, if its
			// matches and action can actually be programmed.
			valid := mapperTestHTTPRoute(gateway.Namespace, "second", route.Spec.ParentRefs[0], "backend")
			valid.UID, valid.Generation = "second-uid", 1
			if name == "HTTPS hostname" {
				valid.Spec.ParentRefs = nil
				for _, section := range []gatewayv1.SectionName{"http", "https"} {
					ref := route.Spec.ParentRefs[0]
					ref.SectionName = ptr.To(section)
					valid.Spec.ParentRefs = append(valid.Spec.ParentRefs, ref)
				}
			}
			service, endpoints, node := validNodePortBackend(gateway.Namespace, "backend")
			kube := indexedFakeClientBuilder(testScheme(t), cfg).WithStatusSubresource(route).WithObjects(class, gateway, route, valid, service, endpoints, node).Build()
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
			if accepted == nil || accepted.Status != metav1.ConditionFalse || accepted.Reason != string(wantReason) {
				t.Fatalf("rejection=%#v", accepted)
			}
			request.NamespacedName = client.ObjectKeyFromObject(valid)
			for range 4 {
				if _, err := r.Reconcile(t.Context(), request); err != nil {
					t.Fatal(err)
				}
			}
			if len(provider.RouteSpecs()) == 0 {
				t.Fatal("an unrepresentable Route blocked its eligible sibling")
			}
			for _, spec := range provider.RouteSpecs() {
				if spec.Identity.RouteUID != string(valid.UID) {
					t.Fatalf("programmed unexpected Route %#v", spec.Identity)
				}
			}
			if name == "HTTPS hostname" {
				if err := kube.Get(t.Context(), request.NamespacedName, valid); err != nil {
					t.Fatal(err)
				}
				if len(valid.Status.Parents) != 2 {
					t.Fatalf("expected status for each section: %#v", valid.Status.Parents)
				}
				for _, parent := range valid.Status.Parents {
					want := metav1.ConditionFalse
					if ptr.Deref(parent.ParentRef.SectionName, "") == "http" {
						want = metav1.ConditionTrue
					}
					accepted := meta.FindStatusCondition(parent.Conditions, string(gatewayv1.RouteConditionAccepted))
					if accepted == nil || accepted.Status != want {
						t.Fatalf("parent %#v Accepted = %#v, want %s", parent.ParentRef, accepted, want)
					}
					refs := meta.FindStatusCondition(parent.Conditions, string(gatewayv1.RouteConditionResolvedRefs))
					if refs == nil || refs.Status != metav1.ConditionTrue || refs.Reason != string(gatewayv1.RouteReasonResolvedRefs) || refs.ObservedGeneration != valid.Generation {
						t.Fatalf("parent %#v ResolvedRefs = %#v, want current resolved references", parent.ParentRef, refs)
					}
				}
			}
			// Once corrected, the first Route is eligible again.
			switch name {
			case "header":
				current.Spec.Rules[0].Matches[0].Headers[0].Value = "one"
			case "redirect prefix":
				current.Spec.Rules[0].Filters[0].RequestRedirect.Hostname = ptr.To(gatewayv1.PreciseHostname("target.example.test"))
			case "HTTPS hostname":
				current.Spec.Hostnames = []gatewayv1.Hostname{"http.example.test"}
			}
			current.Generation++
			if err := kube.Update(t.Context(), current); err != nil {
				t.Fatal(err)
			}
			for _, candidate := range []*gatewayv1.HTTPRoute{valid, current} {
				request.NamespacedName = client.ObjectKeyFromObject(candidate)
				for range 4 {
					if _, err := r.Reconcile(t.Context(), request); err != nil {
						t.Fatal(err)
					}
				}
			}
			specs := provider.RouteSpecs()
			if specs[len(specs)-1].Identity.RouteUID != string(current.UID) || len(provider.DeletedRoutes()) != 1 {
				t.Fatalf("corrected Route did not regain precedence: last=%#v, deletes=%#v", specs[len(specs)-1].Identity, provider.DeletedRoutes())
			}
		})
	}
}

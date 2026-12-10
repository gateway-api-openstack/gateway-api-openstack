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
	"errors"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"github.com/gateway-api-openstack/gateway-api-openstack/internal/cloud"
	"github.com/gateway-api-openstack/gateway-api-openstack/internal/controller"
	"github.com/gateway-api-openstack/gateway-api-openstack/internal/controller/graph"
)

func TestZeroWeightReferenceLifecycle(t *testing.T) {
	cfg := testConfig()
	class, gateway := providerRouteParentObjects(cfg)
	route := mapperTestHTTPRoute(gateway.Namespace, "weighted", gatewayv1.ParentReference{Name: gatewayv1.ObjectName(gateway.Name)}, "primary")
	route.UID, route.Generation = "route-uid", 1
	primary := route.Spec.Rules[0].BackendRefs[0]
	inactive := *primary.DeepCopy()
	inactive.Name, inactive.Namespace, inactive.Weight = "standby", ptr.To(gatewayv1.Namespace("other")), ptr.To(int32(0))
	alias := *primary.DeepCopy()
	alias.Namespace, alias.Weight = ptr.To(gatewayv1.Namespace(route.Namespace)), ptr.To(int32(7))
	route.Spec.Rules[0].BackendRefs = []gatewayv1.HTTPBackendRef{inactive, primary, alias}
	service, endpoints, worker := validNodePortBackend(route.Namespace, "primary")
	standby, standbyEndpoints, _ := validNodePortBackend("other", "standby")
	standby.Spec.Ports[0].NodePort = 31080
	grant := serviceReferenceGrant("other", route.Namespace, "standby")
	var granted, promoted bool
	base := indexedFakeClientBuilder(testScheme(t), cfg).WithObjects(class, gateway, route, service, endpoints, worker).
		WithStatusSubresource(route).Build()
	kube := interceptor.NewClient(base, interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if _, ok := obj.(*corev1.Service); ok && key == client.ObjectKeyFromObject(standby) && !granted {
				t.Fatal("denied reference caused a Service read")
			}
			return c.Get(ctx, key, obj, opts...)
		},
		List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			if _, ok := list.(*discoveryv1.EndpointSliceList); ok && (&client.ListOptions{}).ApplyOptions(opts).Namespace == standby.Namespace && (!granted || !promoted) {
				t.Fatal("inactive or denied reference caused an EndpointSlice read")
			}
			return c.List(ctx, list, opts...)
		},
	})
	provider := &recordingProvider{}
	r := newTestReconciler(Reconciler{Client: kube, APIReader: kube, Config: cfg, Coordinator: &graph.Coordinator{}}, provider)
	request := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(route)}
	reconcile := func() {
		t.Helper()
		if _, err := r.Reconcile(t.Context(), request); err != nil {
			t.Fatal(err)
		}
		if err := kube.Get(t.Context(), request.NamespacedName, route); err != nil {
			t.Fatal(err)
		}
	}
	check := func(reason gatewayv1.RouteConditionReason, programmed metav1.ConditionStatus, port int) {
		t.Helper()
		reconcile()
		if len(route.Status.Parents) != 1 || !routeHasBindingAnnotations(cfg, route) {
			t.Fatal("reference failure detached a route with a usable backend")
		}
		conditions := route.Status.Parents[0].Conditions
		resolved := meta.FindStatusCondition(conditions, string(gatewayv1.RouteConditionResolvedRefs))
		accepted := meta.FindStatusCondition(conditions, string(gatewayv1.RouteConditionAccepted))
		active := meta.FindStatusCondition(conditions, cfg.Domain()+"/Programmed")
		want := metav1.ConditionFalse
		if reason == gatewayv1.RouteReasonResolvedRefs {
			want = metav1.ConditionTrue
		}
		if resolved == nil || resolved.Reason != string(reason) || resolved.Status != want || resolved.ObservedGeneration != route.Generation ||
			accepted == nil || accepted.Status != metav1.ConditionTrue || active == nil || active.Status != programmed {
			t.Fatalf("conditions = %#v, want Accepted, ResolvedRefs %s/%s, Programmed %s", conditions, want, reason, programmed)
		}
		specs := provider.RouteSpecs()
		if len(specs) == 0 {
			t.Fatal("expected a forwarded route")
		}
		rules := specs[len(specs)-1].Rules
		if len(rules) != 1 || len(rules[0].Members) != 1 || rules[0].Members[0].Port != port {
			t.Fatalf("rules = %#v, want only the backend on port %d", rules, port)
		}
	}

	reconcile() // Persist the route binding before any cloud mutation.
	check(gatewayv1.RouteReasonRefNotPermitted, metav1.ConditionTrue, 30080)
	if got := r.enqueueHTTPRoutesForNode(t.Context(), worker); len(got) != 1 || got[0] != request {
		t.Fatalf("Node did not enqueue the active Service in the second reference: %v", got)
	}
	if err := kube.Create(t.Context(), grant); err != nil {
		t.Fatal(err)
	}
	granted = true
	check(gatewayv1.RouteReasonBackendNotFound, metav1.ConditionTrue, 30080)
	for _, obj := range []client.Object{standby, standbyEndpoints} {
		if err := kube.Create(t.Context(), obj); err != nil {
			t.Fatal(err)
		}
	}
	check(gatewayv1.RouteReasonResolvedRefs, metav1.ConditionTrue, 30080)
	observed, err := r.ObserveRouteGraph(t.Context(), graph.Request{Action: graph.Ensure, Route: route, Gateway: gateway, Identity: controller.RouteIdentity(cfg, gateway, route)}, gateway)
	if err != nil {
		t.Fatal(err)
	}
	if err := kube.Delete(t.Context(), grant); err != nil {
		t.Fatal(err)
	}
	granted = false
	if err := observed.Validate(t.Context()); !errors.Is(err, controller.ErrGraphInputChanged) {
		t.Fatalf("grant revocation did not invalidate the observed graph: %v", err)
	}
	provider.Respond = singleRouteGraphResponse(t, cloud.RouteProgressingResult("pending", time.Second), nil)
	check(gatewayv1.RouteReasonRefNotPermitted, metav1.ConditionFalse, 30080)
	provider.Respond = singleRouteGraphResponse(t, cloud.RouteResult{}, cloud.NewProviderError(cloud.ErrorCategoryQuota, errors.New("injected")))
	check(gatewayv1.RouteReasonRefNotPermitted, metav1.ConditionFalse, 30080)
	provider.Respond = nil
	check(gatewayv1.RouteReasonRefNotPermitted, metav1.ConditionTrue, 30080)

	endpoints.Endpoints[0].Conditions.Ready = ptr.To(false)
	if err := kube.Update(t.Context(), endpoints); err != nil {
		t.Fatal(err)
	}
	checkNoReadyEndpoints := func(want metav1.ConditionStatus, reason gatewayv1.RouteConditionReason) {
		t.Helper()
		for range 4 {
			reconcile()
		}
		conditions := route.Status.Parents[0].Conditions
		refs := meta.FindStatusCondition(conditions, string(gatewayv1.RouteConditionResolvedRefs))
		active := meta.FindStatusCondition(conditions, cfg.Domain()+"/Programmed")
		if refs == nil || refs.Status != want || refs.Reason != string(reason) || refs.ObservedGeneration != route.Generation ||
			active == nil || active.Status != metav1.ConditionFalse || active.Reason != "Pending" {
			t.Fatalf("status without ready endpoints = %#v", conditions)
		}
	}
	checkNoReadyEndpoints(metav1.ConditionFalse, gatewayv1.RouteReasonRefNotPermitted)
	grant.ResourceVersion = ""
	if err := kube.Create(t.Context(), grant); err != nil {
		t.Fatal(err)
	}
	granted = true
	checkNoReadyEndpoints(metav1.ConditionTrue, gatewayv1.RouteReasonResolvedRefs)
	endpoints.Endpoints[0].Conditions.Ready = ptr.To(true)
	if err := kube.Update(t.Context(), endpoints); err != nil {
		t.Fatal(err)
	}
	reconcile()
	check(gatewayv1.RouteReasonResolvedRefs, metav1.ConditionTrue, 30080)

	promoted = true
	route.Spec.Rules[0].BackendRefs[0].Weight, route.Spec.Rules[0].BackendRefs[1].Weight = nil, ptr.To(int32(0))
	route.Spec.Rules[0].BackendRefs[2].Weight = ptr.To(int32(0))
	route.Generation++
	if err := kube.Update(t.Context(), route); err != nil {
		t.Fatal(err)
	}
	calls := len(provider.Calls)
	reconcile()
	if len(provider.Calls) != calls {
		t.Fatal("backend promotion changed the cloud before its status checkpoint")
	}
	check(gatewayv1.RouteReasonResolvedRefs, metav1.ConditionTrue, 31080)
	if err := kube.Delete(t.Context(), grant); err != nil {
		t.Fatal(err)
	}
	granted = false
	for range 4 {
		reconcile()
	}
	resolved := meta.FindStatusCondition(route.Status.Parents[0].Conditions, string(gatewayv1.RouteConditionResolvedRefs))
	if resolved == nil || resolved.Reason != string(gatewayv1.RouteReasonRefNotPermitted) || routeHasBindingAnnotations(cfg, route) {
		t.Fatal("loss of authorization for the positive-weight backend preserved forwarding")
	}
	if got := r.enqueueHTTPRoutesForNode(t.Context(), worker); len(got) != 0 {
		t.Fatalf("denied active Service enqueued a Node update: %v", got)
	}

	// Reattach A, then promote B while its grant is still absent. No
	// positive traffic share may be transferred to the old, zero-weight A.
	route.Spec.Rules[0].BackendRefs[0].Weight, route.Spec.Rules[0].BackendRefs[1].Weight = ptr.To(int32(0)), nil
	route.Generation++
	if err := kube.Update(t.Context(), route); err != nil {
		t.Fatal(err)
	}
	reconcile()
	check(gatewayv1.RouteReasonRefNotPermitted, metav1.ConditionTrue, 30080)
	forwards := len(provider.RouteSpecs())
	route.Spec.Rules[0].BackendRefs[0].Weight, route.Spec.Rules[0].BackendRefs[1].Weight = nil, ptr.To(int32(0))
	route.Generation++
	if err := kube.Update(t.Context(), route); err != nil {
		t.Fatal(err)
	}
	for range 4 {
		reconcile()
	}
	if len(provider.RouteSpecs()) != forwards || routeHasBindingAnnotations(cfg, route) {
		t.Fatal("promoting the unauthorized backend fell back to the old graph")
	}
}

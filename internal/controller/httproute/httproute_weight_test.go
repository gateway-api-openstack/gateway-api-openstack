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
	access := standbyAccess{service: client.ObjectKeyFromObject(standby), grant: serviceReferenceGrant(standby.Namespace, route.Namespace, standby.Name)}
	base := indexedFakeClientBuilder(testScheme(t), cfg).WithObjects(class, gateway, route, service, endpoints, worker).
		WithStatusSubresource(route).Build()
	kube := access.guardReads(t, base)
	provider := &recordingProvider{}
	r := newTestReconciler(Reconciler{Client: kube, APIReader: kube, Config: cfg, Coordinator: &graph.Coordinator{}}, provider)
	reconcile := func(steps int) {
		t.Helper()
		reconcileRoute(t, r, route, steps)
	}
	checkForwarding := func(reason gatewayv1.RouteConditionReason, programmed metav1.ConditionStatus, port int) {
		t.Helper()
		reconcile(1)
		if len(route.Status.Parents) != 1 || !routeHasBindingAnnotations(cfg, route) {
			t.Fatal("reference failure detached a route with a usable backend")
		}
		parent := route.Status.Parents[0]
		assertResolvedRefs(t, parent, route.Generation, reason)
		if !meta.IsStatusConditionTrue(parent.Conditions, string(gatewayv1.RouteConditionAccepted)) ||
			!meta.IsStatusConditionPresentAndEqual(parent.Conditions, cfg.Domain()+"/Programmed", programmed) {
			t.Fatalf("parent conditions = %#v, want Accepted True and Programmed %s", parent.Conditions, programmed)
		}
		assertForwardedPort(t, provider, port)
	}
	setActiveBackend := func(index int) {
		t.Helper()
		refs := route.Spec.Rules[0].BackendRefs
		for i := range refs {
			refs[i].Weight = ptr.To(int32(0))
		}
		// Omitting a weight gives the selected backend the default positive weight.
		refs[index].Weight = nil
		access.active = refs[index].Name == inactive.Name
		route.Generation++
		if err := kube.Update(t.Context(), route); err != nil {
			t.Fatal(err)
		}
	}

	reconcile(1)
	if !routeHasBindingAnnotations(cfg, route) || len(provider.Calls) != 0 {
		t.Fatal("expected a durable route binding before the first cloud mutation")
	}
	checkForwarding(gatewayv1.RouteReasonRefNotPermitted, metav1.ConditionTrue, 30080)
	assertRouteRequests(t, r.enqueueHTTPRoutesForNode(t.Context(), worker), route)
	access.setGrant(t, kube, true)
	checkForwarding(gatewayv1.RouteReasonBackendNotFound, metav1.ConditionTrue, 30080)
	for _, obj := range []client.Object{standby, standbyEndpoints} {
		if err := kube.Create(t.Context(), obj); err != nil {
			t.Fatal(err)
		}
	}
	checkForwarding(gatewayv1.RouteReasonResolvedRefs, metav1.ConditionTrue, 30080)
	observed, err := r.ObserveRouteGraph(t.Context(), graph.Request{Action: graph.Ensure, Route: route, Gateway: gateway, Identity: controller.RouteIdentity(cfg, gateway, route)}, gateway)
	if err != nil {
		t.Fatal(err)
	}
	access.setGrant(t, kube, false)
	if err := observed.Validate(t.Context()); !errors.Is(err, controller.ErrGraphInputChanged) {
		t.Fatalf("grant revocation did not invalidate the observed graph: %v", err)
	}
	provider.Respond = singleRouteGraphResponse(t, cloud.RouteProgressingResult("pending", time.Second), nil)
	checkForwarding(gatewayv1.RouteReasonRefNotPermitted, metav1.ConditionFalse, 30080)
	provider.Respond = singleRouteGraphResponse(t, cloud.RouteResult{}, cloud.NewProviderError(cloud.ErrorCategoryQuota, errors.New("injected")))
	checkForwarding(gatewayv1.RouteReasonRefNotPermitted, metav1.ConditionFalse, 30080)
	provider.Respond = nil
	checkForwarding(gatewayv1.RouteReasonRefNotPermitted, metav1.ConditionTrue, 30080)

	endpoints.Endpoints[0].Conditions.Ready = ptr.To(false)
	if err := kube.Update(t.Context(), endpoints); err != nil {
		t.Fatal(err)
	}
	checkNoReadyEndpoints := func(reason gatewayv1.RouteConditionReason) {
		t.Helper()
		reconcile(4)
		if len(route.Status.Parents) != 1 {
			t.Fatalf("status without ready endpoints = %#v", route.Status)
		}
		parent := route.Status.Parents[0]
		assertResolvedRefs(t, parent, route.Generation, reason)
		active := meta.FindStatusCondition(parent.Conditions, cfg.Domain()+"/Programmed")
		if active == nil || active.Status != metav1.ConditionFalse || active.Reason != "Pending" {
			t.Fatalf("Programmed without ready endpoints = %#v, want False/Pending", active)
		}
	}
	checkNoReadyEndpoints(gatewayv1.RouteReasonRefNotPermitted)
	access.setGrant(t, kube, true)
	checkNoReadyEndpoints(gatewayv1.RouteReasonResolvedRefs)
	endpoints.Endpoints[0].Conditions.Ready = ptr.To(true)
	if err := kube.Update(t.Context(), endpoints); err != nil {
		t.Fatal(err)
	}
	reconcile(1)
	checkForwarding(gatewayv1.RouteReasonResolvedRefs, metav1.ConditionTrue, 30080)

	const standbyRef, primaryRef = 0, 1
	setActiveBackend(standbyRef)
	calls := len(provider.Calls)
	reconcile(1)
	if len(provider.Calls) != calls {
		t.Fatal("backend promotion changed the cloud before its status checkpoint")
	}
	checkForwarding(gatewayv1.RouteReasonResolvedRefs, metav1.ConditionTrue, 31080)
	access.setGrant(t, kube, false)
	reconcile(4)
	if len(route.Status.Parents) != 1 {
		t.Fatalf("status after grant revocation = %#v", route.Status)
	}
	assertResolvedRefs(t, route.Status.Parents[0], route.Generation, gatewayv1.RouteReasonRefNotPermitted)
	if routeHasBindingAnnotations(cfg, route) {
		t.Fatal("loss of authorization for the positive-weight backend preserved forwarding")
	}
	if got := r.enqueueHTTPRoutesForNode(t.Context(), worker); len(got) != 0 {
		t.Fatalf("denied active Service enqueued a Node update: %v", got)
	}

	// Reattach the primary, then promote the standby while its grant is still absent.
	setActiveBackend(primaryRef)
	reconcile(1)
	checkForwarding(gatewayv1.RouteReasonRefNotPermitted, metav1.ConditionTrue, 30080)
	forwards := len(provider.RouteSpecs())
	setActiveBackend(standbyRef)
	reconcile(4)
	if len(provider.RouteSpecs()) != forwards || routeHasBindingAnnotations(cfg, route) {
		t.Fatal("promoting the unauthorized backend fell back to the old graph")
	}
}

func assertForwardedPort(t *testing.T, provider *recordingProvider, port int) {
	t.Helper()
	specs := provider.RouteSpecs()
	if len(specs) == 0 {
		t.Fatal("expected a forwarded route")
	}
	rules := specs[len(specs)-1].Rules
	if len(rules) != 1 || len(rules[0].Members) != 1 || rules[0].Members[0].Port != port {
		t.Fatalf("rules = %#v, want only the backend on port %d", rules, port)
	}
}

// standbyAccess checks which backend reads a zero-weight cross-namespace reference permits.
type standbyAccess struct {
	service client.ObjectKey
	grant   *gatewayv1.ReferenceGrant
	granted bool
	active  bool
}

func (s *standbyAccess) guardReads(t *testing.T, base client.WithWatch) client.WithWatch {
	t.Helper()
	return interceptor.NewClient(base, interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if _, ok := obj.(*corev1.Service); ok && key == s.service && !s.granted {
				t.Fatal("denied reference caused a Service read")
			}
			return c.Get(ctx, key, obj, opts...)
		},
		List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			if _, ok := list.(*discoveryv1.EndpointSliceList); ok && (&client.ListOptions{}).ApplyOptions(opts).Namespace == s.service.Namespace && (!s.granted || !s.active) {
				t.Fatal("inactive or denied reference caused an EndpointSlice read")
			}
			return c.List(ctx, list, opts...)
		},
	})
}

func (s *standbyAccess) setGrant(t *testing.T, kube client.Client, allow bool) {
	t.Helper()
	if allow {
		s.grant.ResourceVersion = ""
		if err := kube.Create(t.Context(), s.grant); err != nil {
			t.Fatal(err)
		}
	} else if err := kube.Delete(t.Context(), s.grant); err != nil {
		t.Fatal(err)
	}
	s.granted = allow
}

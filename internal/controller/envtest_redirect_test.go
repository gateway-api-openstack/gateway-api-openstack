//go:build envtest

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

package controller_test

import (
	"context"
	"net/http"
	"slices"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"github.com/gateway-api-openstack/gateway-api-openstack/internal/cloud"
	"github.com/gateway-api-openstack/gateway-api-openstack/internal/controller"
	"github.com/gateway-api-openstack/gateway-api-openstack/internal/controller/graph"
	httproutecontroller "github.com/gateway-api-openstack/gateway-api-openstack/internal/controller/httproute"
)

func testHTTPRouteRedirectTransitions(t *testing.T, apiClient, cacheClient client.Client, config controller.Config, gateway *gatewayv1.Gateway) {
	t.Helper()
	config.SupportsHTTPRedirects = true
	route := envtestHTTPRoute(gateway.Namespace, "redirect-transitions", gateway.Name, "backend")
	const headerValue = "blue green\tcanary"
	route.Spec.Rules[0].Matches = []gatewayv1.HTTPRouteMatch{{
		Headers: []gatewayv1.HTTPHeaderMatch{{Name: "X-Stage", Value: headerValue}},
	}}
	if err := apiClient.Create(t.Context(), route); err != nil {
		t.Fatal(err)
	}
	key := client.ObjectKeyFromObject(route)
	waitForRoute := func() {
		t.Helper()
		if err := apiClient.Get(t.Context(), key, route); err != nil {
			t.Fatal(err)
		}
		waitForEnvtest(t, func(ctx context.Context) (bool, error) {
			var cached gatewayv1.HTTPRoute
			err := cacheClient.Get(ctx, key, &cached)
			return err == nil && cached.ResourceVersion == route.ResourceVersion, client.IgnoreNotFound(err)
		})
	}
	waitForRoute()
	provider := &recordingProvider{}
	gatewayReconciler := newEnvtestGatewayReconciler(cacheClient, apiClient, provider, config)
	reconciler := gatewayReconciler.Writer.(*graph.Writer).Routes.(*httproutecontroller.Reconciler)
	request := ctrl.Request{NamespacedName: key}
	reconcile := func() {
		t.Helper()
		if _, err := reconciler.Reconcile(t.Context(), request); err != nil {
			t.Fatal(err)
		}
		waitForRoute()
	}

	reconcile()
	if len(provider.Calls) != 0 {
		t.Fatal("HTTPRoute provisioned before its binding was durable")
	}
	binding, present, err := controller.StoredRouteBinding(config, route, string(gateway.UID))
	if err != nil || !present || binding.Lifecycle != controller.RouteAttached {
		t.Fatalf("initial binding=%#v present=%t error=%v", binding, present, err)
	}
	finalizers := slices.Clone(route.Finalizers)
	backendRefs := slices.Clone(route.Spec.Rules[0].BackendRefs)

	assertGraph := func(redirect *cloud.HTTPRedirect) {
		t.Helper()
		before := len(provider.Calls)
		// Drive the durable status checkpoints through the real cache before
		// expecting a graph call, just as subsequent workqueue events would.
		waitForEnvtest(t, func(ctx context.Context) (bool, error) {
			if err := apiClient.Get(ctx, key, route); err != nil {
				return false, err
			}
			var cached gatewayv1.HTTPRoute
			if err := cacheClient.Get(ctx, key, &cached); err != nil {
				return false, err
			}
			if cached.ResourceVersion != route.ResourceVersion {
				return false, nil
			}
			_, err := reconciler.Reconcile(ctx, request)
			return len(provider.Calls) > before, err
		})
		waitForRoute()
		if len(provider.Calls) != before+1 {
			t.Fatalf("graph calls=%d, want one", len(provider.Calls)-before)
		}
		call := provider.Calls[before]
		if len(call.Routes) != 1 || call.Routes[0].Disposition != cloud.GraphEnsure || call.Routes[0].Spec.Identity.RouteUID != string(route.UID) {
			t.Fatalf("unexpected Route graph for redirect=%v: dispositions=%#v status=%#v", redirect, call.Routes, route.Status)
		}
		rules := call.Routes[0].Spec.Rules
		if len(rules) != 1 || len(rules[0].Matches) != 1 {
			t.Fatalf("unexpected Route rules: %#v", rules)
		}
		match := rules[0].Matches[0]
		if !slices.Equal(match.Headers, []cloud.HeaderMatch{{Name: "x-stage", Value: headerValue}}) {
			t.Fatalf("exact header changed during action transition: %#v", match.Headers)
		}
		got := match.Redirect
		if redirect == nil {
			if got != nil || len(rules[0].Members) == 0 {
				t.Fatalf("forwarding graph=%#v", rules[0])
			}
		} else if got == nil || *got != *redirect || len(rules[0].Members) != 0 {
			t.Fatalf("redirect graph=%#v, want %#v without members", rules[0], redirect)
		}
		current, found, err := controller.StoredRouteBinding(config, route, string(gateway.UID))
		if err != nil || !found || current != binding || !slices.Equal(route.Finalizers, finalizers) {
			t.Fatalf("action transition changed ownership: binding=%#v finalizers=%v error=%v", current, route.Finalizers, err)
		}
		if len(route.Status.Parents) != 1 {
			t.Fatalf("parent statuses=%#v", route.Status.Parents)
		}
		for _, kind := range []string{string(gatewayv1.RouteConditionAccepted), string(gatewayv1.RouteConditionResolvedRefs)} {
			condition := meta.FindStatusCondition(route.Status.Parents[0].Conditions, kind)
			if condition == nil || condition.Status != metav1.ConditionTrue || condition.ObservedGeneration != route.Generation {
				t.Fatalf("condition %s=%#v at generation %d", kind, condition, route.Generation)
			}
		}
	}
	assertBackendIndex := func(want bool) {
		t.Helper()
		waitForEnvtest(t, func(ctx context.Context) (bool, error) {
			var routes gatewayv1.HTTPRouteList
			if err := cacheClient.List(ctx, &routes, client.MatchingFields{controller.IndexHTTPRouteByBackendService: gateway.Namespace + "/backend"}); err != nil {
				return false, err
			}
			found := slices.ContainsFunc(routes.Items, func(item gatewayv1.HTTPRoute) bool { return item.UID == route.UID })
			return found == want, nil
		})
	}

	assertGraph(nil)
	assertBackendIndex(true)
	route.Spec.Rules[0].BackendRefs = nil
	route.Spec.Rules[0].Filters = []gatewayv1.HTTPRouteFilter{{Type: gatewayv1.HTTPRouteFilterRequestRedirect, RequestRedirect: &gatewayv1.HTTPRequestRedirectFilter{
		Hostname: ptr.To(gatewayv1.PreciseHostname("redirect.example.test")), StatusCode: ptr.To(http.StatusMovedPermanently),
	}}}
	if err := apiClient.Update(t.Context(), route); err != nil {
		t.Fatalf("replace backend with redirect through the API: %v", err)
	}
	waitForRoute()
	assertBackendIndex(false)
	assertGraph(&cloud.HTTPRedirect{Prefix: "http://redirect.example.test", StatusCode: http.StatusMovedPermanently})

	route.Spec.Rules[0].Filters = nil
	// Restore the same Service port through both implicit and explicit references.
	alias := *backendRefs[0].DeepCopy()
	alias.Group, alias.Kind = ptr.To(gatewayv1.Group("")), ptr.To(gatewayv1.Kind("Service"))
	alias.Namespace, alias.Weight = ptr.To(gatewayv1.Namespace(route.Namespace)), ptr.To(int32(3))
	route.Spec.Rules[0].BackendRefs = append(backendRefs, alias)
	if err := apiClient.Update(t.Context(), route); err != nil {
		t.Fatalf("restore backend through the API: %v", err)
	}
	waitForRoute()
	assertBackendIndex(true)
	assertGraph(nil)

	if err := apiClient.Delete(t.Context(), route); err != nil {
		t.Fatal(err)
	}
	waitForRoute()
	reconcile()
	if _, err := reconciler.Reconcile(t.Context(), request); err != nil {
		t.Fatal(err)
	}
	waitForEnvtest(t, func(ctx context.Context) (bool, error) {
		err := apiClient.Get(ctx, key, &gatewayv1.HTTPRoute{})
		return apierrors.IsNotFound(err), client.IgnoreNotFound(err)
	})
	assertBackendIndex(false)
}

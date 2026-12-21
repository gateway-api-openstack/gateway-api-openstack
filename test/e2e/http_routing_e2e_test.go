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
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"github.com/gateway-api-openstack/gateway-api-openstack/internal/audit"
	"github.com/gateway-api-openstack/gateway-api-openstack/internal/controller"
)

// verifyHTTPRouting reuses one Gateway and one forwarding rule across listener
// and reference changes. It adds no load balancer.
func (s *openStackSuite) verifyHTTPRouting(ctx context.Context) error {
	var gateway gatewayv1.Gateway
	if err := s.client.Get(ctx, client.ObjectKey{Namespace: s.config.Namespace, Name: gatewayName}, &gateway); err != nil {
		return err
	}
	var route gatewayv1.HTTPRoute
	routeKey := client.ObjectKey{Namespace: s.config.Namespace, Name: routeName}
	if err := s.client.Get(ctx, routeKey, &route); err != nil {
		return err
	}
	originalGateway, originalRoute := gateway.Spec.DeepCopy(), route.Spec.DeepCopy()
	before, err := s.readOwnershipAudit(ctx, false)
	if err != nil {
		return err
	}
	alternate := gatewayv1.Hostname("alternate-" + s.hostname)
	listeners := []gatewayv1.Listener{
		{Name: listenerName, Protocol: gatewayv1.HTTPProtocolType, Port: listenerPort, Hostname: ptr.To(gatewayv1.Hostname(s.hostname))},
		{Name: "alternate", Protocol: gatewayv1.HTTPProtocolType, Port: listenerPort, Hostname: &alternate},
		{Name: "unsupported", Protocol: gatewayv1.UDPProtocolType, Port: 8081},
	}
	gateway.Spec.Listeners = listeners
	if err := s.patchRoutingGateway(ctx, gateway.Spec); err != nil {
		return err
	}
	route.Spec.Hostnames = append(route.Spec.Hostnames, alternate)
	route.Spec.Rules[0].Matches = []gatewayv1.HTTPRouteMatch{
		{Path: &gatewayv1.HTTPPathMatch{Type: ptr.To(gatewayv1.PathMatchExact), Value: ptr.To("/echo")}, Headers: []gatewayv1.HTTPHeaderMatch{{Name: "X-E2E-Route", Value: s.routingHeaderValue()}}},
		{Path: &gatewayv1.HTTPPathMatch{Type: ptr.To(gatewayv1.PathMatchExact), Value: ptr.To("/healthz")}},
	}
	route.Spec.ParentRefs = append(route.Spec.ParentRefs, listenerParentRef("alternate"))
	if err := s.patchRoutingRoute(ctx, routeKey, s.routeUID, route.Spec); err != nil {
		return err
	}
	if err := s.waitRoutingParents(ctx, routeKey, route.Spec.ParentRefs); err != nil {
		return err
	}
	if err := s.waitRoutingListeners(ctx, map[gatewayv1.SectionName]int32{listenerName: 1, "alternate": 1}, "unsupported"); err != nil {
		return err
	}
	if err := s.verifyRoutingHosts(ctx, s.hostname, string(alternate)); err != nil {
		return err
	}
	if err := s.verifyRoutingParentsUnchanged(ctx, before); err != nil {
		return err
	}
	fallback, err := s.routingFallback(ctx)
	if err != nil {
		return err
	}
	if err := s.verifyRoutingPredicates(ctx, fallback); err != nil {
		return err
	}

	// Removing one section must preserve the other attachment on the same port.
	route.Spec.ParentRefs = route.Spec.ParentRefs[1:]
	if err := s.patchRoutingRoute(ctx, routeKey, s.routeUID, route.Spec); err != nil {
		return err
	}
	if err := s.waitRoutingParents(ctx, routeKey, route.Spec.ParentRefs); err != nil {
		return err
	}
	if err := s.waitRoutingListeners(ctx, map[gatewayv1.SectionName]int32{listenerName: 0, "alternate": 1}, "unsupported"); err != nil {
		return err
	}
	if err := s.verifyRoutingHosts(ctx, string(alternate)); err != nil {
		return err
	}
	if err := s.verifyRoutingRejected(ctx, fallback, s.routingHeaderValue()); err != nil {
		return fmt.Errorf("removed listener attachment: %w", err)
	}
	if err := s.patchRoutingRoute(ctx, routeKey, s.routeUID, *originalRoute); err != nil {
		return err
	}
	if err := s.patchRoutingGateway(ctx, *originalGateway); err != nil {
		return err
	}
	if err := s.waitForHTTPRoute(ctx); err != nil {
		return err
	}
	if err := s.waitForGateway(ctx, 1); err != nil {
		return err
	}
	if err := s.verifyWildcardPrefixRouting(ctx, *originalGateway, *originalRoute); err != nil {
		return fmt.Errorf("wildcard hostname and PathPrefix routing: %w", err)
	}
	if err := s.verifyPhysicalListenerPorts(ctx, *originalGateway, *originalRoute); err != nil {
		return fmt.Errorf("physical HTTP listener ports: %w", err)
	}
	if err := s.verifyCrossNamespaceRouting(ctx, *originalGateway, *originalRoute); err != nil {
		return err
	}
	if err := s.verifyRoutingParentsUnchanged(ctx, before); err != nil {
		return err
	}
	return s.verifyActiveOwnershipInventoryAudit(ctx)
}

func (s *openStackSuite) patchRoutingGateway(ctx context.Context, spec gatewayv1.GatewaySpec) error {
	var current gatewayv1.Gateway
	if err := s.client.Get(ctx, client.ObjectKey{Namespace: s.config.Namespace, Name: gatewayName}, &current); err != nil {
		return err
	}
	if current.UID != s.gatewayUID || current.Annotations[runAnnotation] != s.config.RunID {
		return fmt.Errorf("Gateway identity changed during routing check")
	}
	base := current.DeepCopy()
	current.Spec = spec
	return s.client.Patch(ctx, &current, controller.OptimisticMergeFrom(base))
}

func (s *openStackSuite) patchRoutingRoute(ctx context.Context, key client.ObjectKey, uid types.UID, spec gatewayv1.HTTPRouteSpec) error {
	var current gatewayv1.HTTPRoute
	if err := s.client.Get(ctx, key, &current); err != nil {
		return err
	}
	if current.UID != uid || current.Annotations[runAnnotation] != s.config.RunID {
		return fmt.Errorf("HTTPRoute identity changed during routing check")
	}
	base := current.DeepCopy()
	current.Spec = spec
	return s.client.Patch(ctx, &current, controller.OptimisticMergeFrom(base))
}

func (s *openStackSuite) waitRoutingListeners(ctx context.Context, attached map[gatewayv1.SectionName]int32, rejected gatewayv1.SectionName) error {
	return wait.PollUntilContextCancel(ctx, s.config.PollInterval, true, func(ctx context.Context) (bool, error) {
		var gateway gatewayv1.Gateway
		if err := s.client.Get(ctx, client.ObjectKey{Namespace: s.config.Namespace, Name: gatewayName}, &gateway); err != nil {
			return false, err
		}
		return routingListenersReady(&gateway, attached, rejected), nil
	})
}

func routingListenersReady(gateway *gatewayv1.Gateway, attached map[gatewayv1.SectionName]int32, rejected gatewayv1.SectionName) bool {
	if !gatewayHasReadyAddress(gateway) || !exactCondition(gateway.Status.Conditions, string(gatewayv1.GatewayConditionProgrammed), metav1.ConditionTrue, string(gatewayv1.GatewayReasonProgrammed), gateway.Generation) {
		return false
	}
	remaining := maps.Clone(attached)
	for _, listener := range gateway.Status.Listeners {
		if rejected != "" && listener.Name == rejected {
			if !exactCondition(listener.Conditions, string(gatewayv1.ListenerConditionAccepted), metav1.ConditionFalse, string(gatewayv1.ListenerReasonUnsupportedProtocol), gateway.Generation) {
				return false
			}
			rejected = ""
			continue
		}
		count, known := remaining[listener.Name]
		if !known || listener.AttachedRoutes != count || !gatewayListenerConditionsReady(listener.Conditions, gateway.Generation) {
			return false
		}
		delete(remaining, listener.Name)
	}
	return len(remaining) == 0 && rejected == ""
}

func (s *openStackSuite) waitForRouteStatus(ctx context.Context, key client.ObjectKey, matches func(*gatewayv1.HTTPRoute) bool) error {
	return wait.PollUntilContextCancel(ctx, s.config.PollInterval, true, func(ctx context.Context) (bool, error) {
		var route gatewayv1.HTTPRoute
		if err := s.client.Get(ctx, key, &route); err != nil {
			return false, err
		}
		return matches(&route), nil
	})
}

func (s *openStackSuite) waitRoutingParents(ctx context.Context, key client.ObjectKey, parents []gatewayv1.ParentReference) error {
	return s.waitRoutingRefs(ctx, key, parents, gatewayv1.RouteReasonResolvedRefs)
}

func (s *openStackSuite) waitRoutingRefs(ctx context.Context, key client.ObjectKey, parents []gatewayv1.ParentReference, reason gatewayv1.RouteConditionReason) error {
	return s.waitForRouteStatus(ctx, key, func(route *gatewayv1.HTTPRoute) bool {
		return routingParentsReady(route, s.config.ControllerName, parents, reason)
	})
}

func routingParentsReady(route *gatewayv1.HTTPRoute, controllerName string, parents []gatewayv1.ParentReference, reason gatewayv1.RouteConditionReason) bool {
	domain, _, _ := strings.Cut(controllerName, "/")
	return routingParentsMatch(route, controllerName, parents, func(conditions []metav1.Condition) bool {
		return routeParentConditionsMatch(conditions, route.Generation, gatewayv1.RouteReasonAccepted, reason) &&
			exactCondition(conditions, domain+"/Programmed", metav1.ConditionTrue, "Programmed", route.Generation)
	})
}

func (s *openStackSuite) waitRoutingDenied(ctx context.Context, key client.ObjectKey, parents []gatewayv1.ParentReference, accepted, resolved gatewayv1.RouteConditionReason) error {
	return s.waitForRouteStatus(ctx, key, func(route *gatewayv1.HTTPRoute) bool {
		return routingParentsDenied(route, s.config.ControllerName, parents, accepted, resolved)
	})
}

func routingParentsDenied(route *gatewayv1.HTTPRoute, controllerName string, parents []gatewayv1.ParentReference, accepted, resolved gatewayv1.RouteConditionReason) bool {
	config := controller.Config{ControllerName: gatewayv1.GatewayController(controllerName)}
	if controller.RouteHasControllerBinding(config, route) {
		return false
	}
	return routingParentsMatch(route, controllerName, parents, func(conditions []metav1.Condition) bool {
		return routeParentConditionsMatch(conditions, route.Generation, accepted, resolved)
	})
}

func routeParentConditionsMatch(conditions []metav1.Condition, generation int64, accepted, resolved gatewayv1.RouteConditionReason) bool {
	matches := func(typ gatewayv1.RouteConditionType, reason, success gatewayv1.RouteConditionReason) bool {
		status := metav1.ConditionFalse
		if reason == success {
			status = metav1.ConditionTrue
		}
		return exactCondition(conditions, string(typ), status, string(reason), generation)
	}
	return matches(gatewayv1.RouteConditionAccepted, accepted, gatewayv1.RouteReasonAccepted) &&
		matches(gatewayv1.RouteConditionResolvedRefs, resolved, gatewayv1.RouteReasonResolvedRefs)
}

func routingParentsMatch(route *gatewayv1.HTTPRoute, controllerName string, parents []gatewayv1.ParentReference, matches func([]metav1.Condition) bool) bool {
	seen := make([]bool, len(parents))
	for _, status := range route.Status.Parents {
		if string(status.ControllerName) != controllerName {
			continue
		}
		i := slices.IndexFunc(parents, func(want gatewayv1.ParentReference) bool {
			return sameRoutingParent(status.ParentRef, want, gatewayv1.Namespace(route.Namespace))
		})
		if i < 0 || seen[i] || !matches(status.Conditions) {
			return false
		}
		seen[i] = true
	}
	return len(parents) > 0 && !slices.Contains(seen, false)
}

func sameRoutingParent(got, want gatewayv1.ParentReference, routeNamespace gatewayv1.Namespace) bool {
	return got.Name == want.Name &&
		ptr.Deref(got.Group, gatewayv1.GroupName) == ptr.Deref(want.Group, gatewayv1.GroupName) &&
		ptr.Deref(got.Kind, "Gateway") == ptr.Deref(want.Kind, "Gateway") &&
		ptr.Deref(got.Namespace, routeNamespace) == ptr.Deref(want.Namespace, routeNamespace) &&
		ptr.Equal(got.SectionName, want.SectionName) && ptr.Equal(got.Port, want.Port)
}

func (s *openStackSuite) verifyRoutingHosts(ctx context.Context, hosts ...string) error {
	probes := make([]httpMappingProbe, 0, len(hosts))
	for _, host := range hosts {
		probes = append(probes, s.routingEchoProbe(host))
	}
	return s.waitHTTPMappingTraffic(ctx, probes)
}

func (s *openStackSuite) verifyRoutingParentsUnchanged(ctx context.Context, before audit.Report) error {
	after, err := s.readOwnershipAudit(ctx, false)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(routingParentIDs(before), routingParentIDs(after)) {
		return fmt.Errorf("routing change replaced or added Gateway infrastructure")
	}
	return nil
}

func routingParentIDs(report audit.Report) map[string]string {
	ids := map[string]string{}
	for _, resource := range report.Resources {
		if resource.Type == "LoadBalancer" || resource.Type == "Listener" || resource.Type == "FloatingIP" {
			ids[resource.Service+"/"+resource.Type+"/"+resource.ID] = resource.ParentID
		}
	}
	return ids
}

func (s *openStackSuite) routingNamespaceName() string { return "gao-e2e-routes-" + s.config.RunID }

func (s *openStackSuite) verifyCrossNamespaceRouting(ctx context.Context, gatewaySpec gatewayv1.GatewaySpec, routeSpec gatewayv1.HTTPRouteSpec) error {
	fallback, err := s.routingFallback(ctx)
	if err != nil {
		return err
	}
	// The original Route is fully removed before its cross-namespace replacement.
	if err := s.deleteHTTPRoute(ctx); err != nil {
		return err
	}
	if err := s.waitForGateway(ctx, 0); err != nil {
		return err
	}
	const selectorLabel = "e2e.gateway-api-openstack.github.io/run"
	selector := &metav1.LabelSelector{MatchLabels: map[string]string{selectorLabel: s.config.RunID}}
	namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name: s.routingNamespaceName(), Annotations: map[string]string{runAnnotation: s.config.RunID},
		Labels: maps.Clone(selector.MatchLabels),
	}}
	s.routingNamespaceCreated = true
	if err := s.client.Create(ctx, namespace); err != nil {
		return err
	}
	s.routingNamespaceUID = namespace.UID
	original := gatewaySpec.DeepCopy()
	gatewaySpec.Listeners[0].AllowedRoutes = &gatewayv1.AllowedRoutes{Namespaces: &gatewayv1.RouteNamespaces{From: ptr.To(gatewayv1.NamespacesFromSelector), Selector: selector}}
	if err := s.patchRoutingGateway(ctx, gatewaySpec); err != nil {
		return err
	}
	route := &gatewayv1.HTTPRoute{ObjectMeta: metav1.ObjectMeta{Namespace: namespace.Name, Name: routeName, Annotations: map[string]string{runAnnotation: s.config.RunID}}, Spec: *routeSpec.DeepCopy()}
	route.Spec.ParentRefs[0].Namespace = ptr.To(gatewayv1.Namespace(s.config.Namespace))
	route.Spec.Rules[0].BackendRefs[0].Namespace = ptr.To(gatewayv1.Namespace(s.config.Namespace))
	if err := s.client.Create(ctx, route); err != nil {
		return err
	}
	s.crossRouteUID = route.UID
	key := client.ObjectKeyFromObject(route)
	checkDeniedReference := func() error {
		if err := s.waitRoutingDenied(ctx, key, route.Spec.ParentRefs, gatewayv1.RouteReasonAccepted, gatewayv1.RouteReasonRefNotPermitted); err != nil {
			return err
		}
		return s.verifyRoutingRejected(ctx, fallback, s.routingHeaderValue())
	}
	if err := checkDeniedReference(); err != nil {
		return fmt.Errorf("Service reference without a grant: %w", err)
	}
	for attempt := 0; attempt < 2; attempt++ {
		grant := s.routingBackendGrant(route.Namespace, backendName)
		if err := s.client.Create(ctx, grant); err != nil {
			return err
		}
		if err := s.waitRoutingParents(ctx, key, route.Spec.ParentRefs); err != nil {
			return err
		}
		if err := s.verifyExternalTraffic(ctx); err != nil {
			return err
		}
		if attempt == 0 {
			uid := grant.UID
			if err := s.deleteMarkedAndWait(ctx, grant, &uid); err != nil {
				return err
			}
			if err := checkDeniedReference(); err != nil {
				return fmt.Errorf("revoked Service reference: %w", err)
			}
		}
	}
	if err := s.verifyBackendReferenceChanges(ctx, route); err != nil {
		return fmt.Errorf("backend reference changes: %w", err)
	}
	// Namespace selector removal must detach the Route independently of its grant.
	base := namespace.DeepCopy()
	delete(namespace.Labels, selectorLabel)
	if err := s.client.Patch(ctx, namespace, controller.OptimisticMergeFrom(base)); err != nil {
		return err
	}
	if err := s.waitRoutingDenied(ctx, key, route.Spec.ParentRefs, gatewayv1.RouteReasonNotAllowedByListeners, gatewayv1.RouteReasonResolvedRefs); err != nil {
		return err
	}
	if err := s.waitForGateway(ctx, 0); err != nil {
		return err
	}
	if err := s.verifyRoutingRejected(ctx, fallback, s.routingHeaderValue()); err != nil {
		return fmt.Errorf("namespace selector removed: %w", err)
	}
	base = namespace.DeepCopy()
	metav1.SetMetaDataLabel(&namespace.ObjectMeta, selectorLabel, s.config.RunID)
	if err := s.client.Patch(ctx, namespace, controller.OptimisticMergeFrom(base)); err != nil {
		return err
	}
	if err := s.waitRoutingParents(ctx, key, route.Spec.ParentRefs); err != nil {
		return err
	}
	if err := s.waitForGateway(ctx, 1); err != nil {
		return err
	}
	if err := s.verifyExternalTraffic(ctx); err != nil {
		return fmt.Errorf("namespace selector restored: %w", err)
	}
	if err := s.deleteCrossNamespaceRoute(ctx); err != nil {
		return err
	}
	if err := s.patchRoutingGateway(ctx, *original); err != nil {
		return err
	}
	if err := s.createHTTPRoute(ctx); err != nil {
		return err
	}
	if err := s.verifyExternalTraffic(ctx); err != nil {
		return err
	}
	return s.deleteRoutingNamespace(ctx)
}

func (s *openStackSuite) routingBackendGrant(fromNamespace, service string) *gatewayv1.ReferenceGrant {
	return &gatewayv1.ReferenceGrant{
		ObjectMeta: metav1.ObjectMeta{Namespace: s.config.Namespace, Name: "routing-" + service, Annotations: map[string]string{runAnnotation: s.config.RunID}},
		Spec: gatewayv1.ReferenceGrantSpec{
			From: []gatewayv1.ReferenceGrantFrom{{Group: gatewayv1.GroupName, Kind: "HTTPRoute", Namespace: gatewayv1.Namespace(fromNamespace)}},
			To:   []gatewayv1.ReferenceGrantTo{{Group: "", Kind: "Service", Name: ptr.To(gatewayv1.ObjectName(service))}},
		},
	}
}

func (s *openStackSuite) verifyBackendReferenceChanges(ctx context.Context, route *gatewayv1.HTTPRoute) error {
	before, err := s.readOwnershipAudit(ctx, false)
	if err != nil {
		return err
	}
	fingerprint := ownershipAuditFingerprint(before.Resources)
	key := client.ObjectKeyFromObject(route)
	check := func(reason gatewayv1.RouteConditionReason) error {
		if err := s.waitRoutingRefs(ctx, key, route.Spec.ParentRefs, reason); err != nil {
			return fmt.Errorf("wait for ResolvedRefs reason %s: %w", reason, err)
		}
		if err := s.verifyExternalTraffic(ctx); err != nil {
			return err
		}
		after, err := s.readOwnershipAudit(ctx, false)
		if err != nil {
			return err
		}
		if ownershipAuditFingerprint(after.Resources) != fingerprint {
			return fmt.Errorf("changing backend references to the same forwarding destination changed the owned resource IDs")
		}
		return nil
	}
	spec := route.Spec.DeepCopy()
	second := spec.Rules[0].BackendRefs[0].DeepCopy()
	second.Weight = ptr.To(int32(3))
	spec.Rules[0].BackendRefs = append(spec.Rules[0].BackendRefs, *second)
	if err := s.patchRoutingRoute(ctx, key, route.UID, *spec); err != nil {
		return err
	}
	if err := check(gatewayv1.RouteReasonResolvedRefs); err != nil {
		return fmt.Errorf("repeated reference to the same Service port: %w", err)
	}
	const standby = "standby"
	refs := spec.Rules[0].BackendRefs
	refs[1].Name, refs[1].Weight = standby, ptr.To(int32(0))
	if err := s.patchRoutingRoute(ctx, key, route.UID, *spec); err != nil {
		return err
	}
	if err := check(gatewayv1.RouteReasonRefNotPermitted); err != nil {
		return err
	}
	grant := s.routingBackendGrant(route.Namespace, standby)
	if err := s.client.Create(ctx, grant); err != nil {
		return err
	}
	if err := check(gatewayv1.RouteReasonBackendNotFound); err != nil {
		return err
	}
	// A zero-weight backend needs a valid Service port but no endpoints.
	service := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Namespace: s.config.Namespace, Name: standby, Annotations: map[string]string{runAnnotation: s.config.RunID}},
		Spec:       corev1.ServiceSpec{Type: corev1.ServiceTypeClusterIP, Ports: []corev1.ServicePort{{Name: "http", Port: listenerPort}}},
	}
	if err := s.client.Create(ctx, service); err != nil {
		return err
	}
	if err := check(gatewayv1.RouteReasonResolvedRefs); err != nil {
		return err
	}
	if err := s.deleteMarkedAndWait(ctx, grant, &grant.UID); err != nil {
		return err
	}
	if err := check(gatewayv1.RouteReasonRefNotPermitted); err != nil {
		return err
	}
	if err := s.deleteMarkedAndWait(ctx, service, &service.UID); err != nil {
		return err
	}
	if err := s.patchRoutingRoute(ctx, key, route.UID, route.Spec); err != nil {
		return err
	}
	return check(gatewayv1.RouteReasonResolvedRefs)
}

func (s *openStackSuite) deleteCrossNamespaceRoute(ctx context.Context) error {
	if !s.routingNamespaceCreated {
		return nil
	}
	route := &gatewayv1.HTTPRoute{ObjectMeta: metav1.ObjectMeta{Namespace: s.routingNamespaceName(), Name: routeName}}
	if err := s.deleteMarkedAndWait(ctx, route, &s.crossRouteUID); err != nil {
		return err
	}
	return nil
}

func (s *openStackSuite) deleteRoutingNamespace(ctx context.Context) error {
	if !s.routingNamespaceCreated {
		return nil
	}
	namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: s.routingNamespaceName()}}
	if err := s.deleteMarkedAndWait(ctx, namespace, &s.routingNamespaceUID); err != nil {
		return err
	}
	s.routingNamespaceCreated = false
	s.routingNamespaceUID = ""
	s.crossRouteUID = ""
	return nil
}

type listenerFallback struct {
	address  string
	response mappingHTTPResponse
}

// Capture the listener's unmatched response while a known Route still forwards.
// Grant revocation and namespace detachment can remove the only usable backend.
func (s *openStackSuite) routingFallback(ctx context.Context) (listenerFallback, error) {
	address, err := s.gatewayAddress(ctx)
	if err != nil {
		return listenerFallback{}, err
	}
	if err := s.checkHTTPMapping(ctx, address, s.routingEchoProbe(s.hostname), mappingHTTPResponse{}); err != nil {
		return listenerFallback{}, fmt.Errorf("check backend echo before sampling the unmatched listener: %w", err)
	}
	unmatched, err := s.requestHTTPMapping(ctx, address, s.unmatchedMappingProbe(listenerPort))
	if err != nil {
		return listenerFallback{}, err
	}
	if !unmatched.isListenerFallback(s.mappingEchoBody()) {
		return listenerFallback{}, fmt.Errorf("unmatched listener returned an unusable baseline (HTTP %d)", unmatched.status)
	}
	return listenerFallback{address, unmatched}, nil
}

func (s *openStackSuite) verifyRoutingPredicates(ctx context.Context, fallback listenerFallback) error {
	probe := httpMappingProbe{port: listenerPort, hostname: s.hostname, path: "/healthz", response: mappingHealth}
	if err := s.checkHTTPMapping(ctx, fallback.address, probe, mappingHTTPResponse{}); err != nil {
		return err
	}
	header := s.routingHeaderValue()
	return s.verifyRoutingRejected(ctx, fallback, strings.ReplaceAll(header, " ", "\t"), strings.ReplaceAll(header, "\t", " "))
}

func (s *openStackSuite) verifyRoutingRejected(ctx context.Context, fallback listenerFallback, headers ...string) error {
	address, err := s.gatewayAddress(ctx)
	if err != nil {
		return err
	}
	if address != fallback.address {
		return fmt.Errorf("Gateway address changed after sampling the unmatched listener")
	}
	if err := s.checkHTTPMapping(ctx, address, s.unmatchedMappingProbe(listenerPort), fallback.response); err != nil {
		return fmt.Errorf("check unmatched listener: %w", err)
	}
	for _, header := range headers {
		probe := httpMappingProbe{port: listenerPort, hostname: s.hostname, path: "/echo", header: header, response: mappingRejected}
		if err := s.checkHTTPMapping(ctx, address, probe, fallback.response); err != nil {
			return fmt.Errorf("check X-E2E-Route %q: %w", header, err)
		}
	}
	return nil
}

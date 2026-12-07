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

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"github.com/gateway-api-openstack/gateway-api-openstack/internal/controller"
	"github.com/gateway-api-openstack/gateway-api-openstack/internal/controller/graph"
	"github.com/gateway-api-openstack/gateway-api-openstack/internal/controller/model"
)

func (r *Reconciler) enqueueHTTPRoutePeers(ctx context.Context, object client.Object) []reconcile.Request {
	route, ok := object.(*gatewayv1.HTTPRoute)
	if !ok {
		return nil
	}
	keys := map[types.NamespacedName]struct{}{}
	for _, gatewayKey := range controller.ParentGatewayKeys(route) {
		var routes gatewayv1.HTTPRouteList
		if err := r.List(ctx, &routes, client.MatchingFields{controller.IndexHTTPRouteByParentGateway: gatewayKey}); err != nil {
			log.FromContext(ctx).Error(err, "Could not list HTTPRoutes for parent Gateway", "gateway", gatewayKey)
			continue
		}
		for index := range routes.Items {
			keys[client.ObjectKeyFromObject(&routes.Items[index])] = struct{}{}
		}
	}
	return controller.SortedRequests(keys)
}

func (r *Reconciler) enqueueHTTPRoutesForGateway(ctx context.Context, object client.Object) []reconcile.Request {
	gateway, ok := object.(*gatewayv1.Gateway)
	if !ok {
		return nil
	}
	gatewayKey := controller.ObjectKeyString(client.ObjectKeyFromObject(gateway))
	keys := map[types.NamespacedName]struct{}{}
	for _, indexName := range []string{controller.IndexHTTPRouteByParentGateway, controller.IndexHTTPRouteByStatusGateway, controller.IndexHTTPRouteByBoundGateway} {
		var routes gatewayv1.HTTPRouteList
		if err := r.List(ctx, &routes, client.MatchingFields{indexName: gatewayKey}); err != nil {
			log.FromContext(ctx).Error(err, "Could not list HTTPRoutes for Gateway", "gateway", client.ObjectKeyFromObject(gateway))
			continue
		}
		for index := range routes.Items {
			keys[client.ObjectKeyFromObject(&routes.Items[index])] = struct{}{}
		}
	}
	return controller.SortedRequests(keys)
}

func (r *Reconciler) routesForBackendService(ctx context.Context, serviceKey types.NamespacedName) []gatewayv1.HTTPRoute {
	var direct gatewayv1.HTTPRouteList
	if err := r.List(ctx, &direct, client.MatchingFields{
		controller.IndexHTTPRouteByBackendService: controller.ObjectKeyString(serviceKey),
	}); err != nil {
		log.FromContext(ctx).Error(err, "Could not list HTTPRoutes for Service", "service", serviceKey)
		return nil
	}
	return direct.Items
}

func (r *Reconciler) enqueueHTTPRoutesForServiceKey(ctx context.Context, serviceKey types.NamespacedName) []reconcile.Request {
	return r.enqueueHTTPRouteConsumers(ctx, r.routesForBackendService(ctx, serviceKey))
}

// enqueueHTTPRouteConsumers includes contenders because a dependency change can
// change the selected route for every parent shared by a direct consumer.
func (r *Reconciler) enqueueHTTPRouteConsumers(ctx context.Context, routes []gatewayv1.HTTPRoute) []reconcile.Request {
	keys := map[types.NamespacedName]struct{}{}
	observedParents := map[string]struct{}{}
	for index := range routes {
		route := &routes[index]
		keys[client.ObjectKeyFromObject(route)] = struct{}{}
		for _, gatewayKey := range controller.ParentGatewayKeys(route) {
			if _, observed := observedParents[gatewayKey]; observed {
				continue
			}
			// Contenders sharing a parent need one indexed read per event,
			// including when that read fails. Later events observe it again.
			observedParents[gatewayKey] = struct{}{}
			var peers gatewayv1.HTTPRouteList
			if err := r.List(ctx, &peers, client.MatchingFields{controller.IndexHTTPRouteByParentGateway: gatewayKey}); err != nil {
				log.FromContext(ctx).Error(err, "Could not list HTTPRoute contenders", "gateway", gatewayKey)
				continue
			}
			for peerIndex := range peers.Items {
				keys[client.ObjectKeyFromObject(&peers.Items[peerIndex])] = struct{}{}
			}
		}
	}
	return controller.SortedRequests(keys)
}

func (r *Reconciler) enqueueHTTPRoutesForService(ctx context.Context, object client.Object) []reconcile.Request {
	return r.enqueueHTTPRoutesForServiceKey(ctx, client.ObjectKeyFromObject(object))
}

func (r *Reconciler) enqueueHTTPRoutesForEndpointSlice(ctx context.Context, object client.Object) []reconcile.Request {
	serviceName := object.GetLabels()[discoveryv1.LabelServiceName]
	if serviceName == "" {
		return nil
	}
	key := types.NamespacedName{Namespace: object.GetNamespace(), Name: serviceName}
	var consumers []gatewayv1.HTTPRoute
	for _, route := range r.routesForBackendService(ctx, key) {
		if usesBackendEndpoints(&route, key) {
			consumers = append(consumers, route)
		}
	}
	return r.enqueueHTTPRouteConsumers(ctx, consumers)
}

// A zero-weight reference still needs Service and ReferenceGrant updates for
// ResolvedRefs, but its endpoints cannot change the forwarding graph.
func usesBackendEndpoints(route *gatewayv1.HTTPRoute, service types.NamespacedName) bool {
	for _, rule := range route.Spec.Rules {
		for _, backend := range rule.BackendRefs {
			key, ok := model.BackendServiceReference(route.Namespace, backend.BackendObjectReference)
			if ok && key == service && ptr.Deref(backend.Weight, 1) > 0 {
				return true
			}
		}
	}
	return false
}

func (r *Reconciler) enqueueHTTPRoutesForNode(ctx context.Context, object client.Object) []reconcile.Request {
	node, ok := object.(*corev1.Node)
	if !ok {
		return nil
	}
	var routes gatewayv1.HTTPRouteList
	if err := r.List(ctx, &routes, client.MatchingFields{controller.IndexHTTPRouteByNodeBackend: controller.NodeBackendIndexValue}); err != nil {
		log.FromContext(ctx).Error(err, "Could not list HTTPRoutes for Node", "node", node.Name)
		return nil
	}
	keys := map[types.NamespacedName]struct{}{}
	inputs := nodeEventInputs{
		parents:   make(map[string]nodeEligibilityObservation),
		services:  make(map[types.NamespacedName]*nodeServiceObservation),
		endpoints: make(map[types.NamespacedName]nodeEligibilityObservation),
	}
	for index := range routes.Items {
		route := &routes.Items[index]
		if !structurallySupportedRoute(route) || isRedirectRule(route.Spec.Rules[0]) {
			continue
		}
		managed, err := inputs.hasNodePortParent(ctx, r, route)
		if err != nil {
			log.FromContext(ctx).Error(err, "Could not resolve HTTPRoute parents for Node", "httpRoute", client.ObjectKeyFromObject(route), "node", node.Name)
			continue
		}
		if !managed {
			continue
		}
		backend := forwardingReference(route.Spec.Rules[0])
		serviceKey := types.NamespacedName{Namespace: route.Namespace, Name: string(backend.Name)}
		if backend.Namespace != nil {
			serviceKey.Namespace = string(*backend.Namespace)
		}
		if serviceKey.Namespace != route.Namespace {
			allowed, err := inputs.referenceAllowed(ctx, r.Client, route.Namespace, serviceKey)
			if err != nil {
				log.FromContext(ctx).Error(err, "Could not resolve ReferenceGrant for Node backend", "service", serviceKey)
			}
			if !allowed {
				continue
			}
		}
		service, err := inputs.service(ctx, r.Client, serviceKey)
		if err != nil {
			if !apierrors.IsNotFound(err) {
				log.FromContext(ctx).Error(err, "Could not get backend Service for Node", "service", serviceKey, "node", node.Name)
			}
			continue
		}
		if service.Spec.Type != corev1.ServiceTypeNodePort {
			continue
		}
		if service.Spec.ExternalTrafficPolicy == corev1.ServiceExternalTrafficPolicyLocal {
			local, err := inputs.hasReadyEndpoint(ctx, r, serviceKey, node.Name)
			if err != nil {
				log.FromContext(ctx).Error(err, "Could not list local endpoints for Node", "service", serviceKey, "node", node.Name)
				continue
			}
			if !local {
				continue
			}
		}
		keys[client.ObjectKeyFromObject(route)] = struct{}{}
	}
	return controller.SortedRequests(keys)
}

func (r *Reconciler) nodeHasReadyEndpoint(ctx context.Context, serviceKey types.NamespacedName, nodeName string) (bool, error) {
	var slices discoveryv1.EndpointSliceList
	if err := r.List(ctx, &slices, client.MatchingFields{
		controller.IndexEndpointSliceByService: controller.ObjectKeyString(serviceKey),
	}); err != nil {
		return false, err
	}
	for _, slice := range slices.Items {
		for _, endpoint := range slice.Endpoints {
			if endpoint.NodeName != nil && *endpoint.NodeName == nodeName && endpointReady(endpoint.Conditions) {
				return true, nil
			}
		}
	}
	return false, nil
}

// SetupWithManager registers HTTPRoute reconciliation and dependency watches.
func (r *Reconciler) SetupWithManager(manager ctrl.Manager) error {
	if r.Coordinator == nil {
		return graph.ErrCoordinatorRequired
	}
	if r.APIReader == nil {
		return controller.ErrAPIReaderRequired
	}
	if r.Writer == nil {
		return errors.New("gateway graph writer is required")
	}
	return ctrl.NewControllerManagedBy(manager).
		For(&gatewayv1.HTTPRoute{}, builder.WithPredicates(controller.HTTPRouteReconcilePredicate(r.Config))).
		// A create, spec change, or completed deletion can change the sole
		// selected route for a Gateway. Requeue routes for the same
		// parent Gateway and ignore status updates made by this controller.
		Watches(&gatewayv1.HTTPRoute{}, handler.EnqueueRequestsFromMapFunc(r.enqueueHTTPRoutePeers), builder.WithPredicates(controller.HTTPRoutePeerPredicate())).
		Watches(&gatewayv1.Gateway{}, handler.EnqueueRequestsFromMapFunc(r.enqueueHTTPRoutesForGateway), builder.WithPredicates(controller.GatewayForHTTPRoutePredicate(r.Config))).
		Watches(&corev1.Service{}, handler.EnqueueRequestsFromMapFunc(r.enqueueHTTPRoutesForService), builder.WithPredicates(controller.ServicePredicate())).
		Watches(&discoveryv1.EndpointSlice{}, handler.EnqueueRequestsFromMapFunc(r.enqueueHTTPRoutesForEndpointSlice), builder.WithPredicates(controller.EndpointSlicePredicate())).
		Watches(&gatewayv1.ReferenceGrant{}, handler.EnqueueRequestsFromMapFunc(r.enqueueHTTPRoutesForReferenceGrant), builder.WithPredicates(controller.GenerationOrDeletionChangedPredicate())).
		Watches(&corev1.Namespace{}, handler.EnqueueRequestsFromMapFunc(r.enqueueHTTPRoutesForNamespace), builder.WithPredicates(controller.NamespacePredicate())).
		Watches(&corev1.Node{}, handler.EnqueueRequestsFromMapFunc(r.enqueueHTTPRoutesForNode), builder.WithPredicates(controller.NodePredicate(""))).
		Named("httproute").
		Complete(r)
}

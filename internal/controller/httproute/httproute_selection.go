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
	"fmt"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"github.com/gateway-api-openstack/gateway-api-openstack/internal/cloud"
	"github.com/gateway-api-openstack/gateway-api-openstack/internal/controller"
	"github.com/gateway-api-openstack/gateway-api-openstack/internal/controller/model"
)

func (r *Reconciler) isSelectedRoute(ctx context.Context, route *gatewayv1.HTTPRoute, parent managedRouteParent) (bool, error) {
	return r.isSelectedRouteWithReader(ctx, r.Client, route, parent, true)
}

func (r *Reconciler) isSelectedRouteWithReader(
	ctx context.Context,
	reader client.Reader,
	route *gatewayv1.HTTPRoute,
	parent managedRouteParent,
	useCacheIndex bool,
) (bool, error) {
	var routes gatewayv1.HTTPRouteList
	listOptions := []client.ListOption{}
	if useCacheIndex {
		listOptions = append(listOptions, client.MatchingFields{
			controller.IndexHTTPRouteByParentGateway: controller.ObjectKeyString(client.ObjectKeyFromObject(parent.gateway)),
		})
	}
	if err := reader.List(ctx, &routes, listOptions...); err != nil {
		return false, fmt.Errorf("list HTTPRoutes for attachment selection: %w", err)
	}
	return selectRouteCandidate(route, parent, routes.Items, func(candidate *gatewayv1.HTTPRoute) (routeSlotDecision, error) {
		logical, err := readRouteAttachmentModel(ctx, reader, candidate, parent.gateway)
		if err != nil {
			return routeSlotDecision{}, err
		}
		if len(logical.Routes) == 0 {
			return routeSlotDecision{}, nil
		}
		if err := validateCandidateMatches(logical.Routes[0], logical.Listeners); err != nil {
			return routeSlotDecision{rejection: err}, nil
		}
		return r.evaluateRouteSlotWithReader(ctx, reader, candidate, parent.gateway)
	})
}

func selectRouteCandidate(route *gatewayv1.HTTPRoute, parent managedRouteParent, routes []gatewayv1.HTTPRoute, evaluate func(*gatewayv1.HTTPRoute) (routeSlotDecision, error)) (bool, error) {
	winner := route
	for index := range routes {
		candidate := &routes[index]
		if candidate.Namespace == route.Namespace && candidate.Name == route.Name || !candidate.DeletionTimestamp.IsZero() {
			continue
		}
		if !routePrecedes(candidate, winner) || !structurallySupportedRoute(candidate) {
			continue
		}
		attached := false
		for _, ref := range candidate.Spec.ParentRefs {
			candidateParent := managedRouteParent{ref: ref, gateway: parent.gateway}
			if parentTargetsGateway(ref, candidate.Namespace, parent.gateway) && validateRouteParent(candidate, candidateParent) == nil {
				attached = true
				break
			}
		}
		if !attached {
			continue
		}
		decision, err := evaluate(candidate)
		if err != nil {
			return false, err
		}
		if !decision.canReserve {
			continue
		}
		winner = candidate
	}
	return winner.UID == route.UID && winner.Namespace == route.Namespace && winner.Name == route.Name, nil
}

type routeSlotDecision struct {
	canReserve bool
	rejection  error
}

func validateCandidateMatches(route model.Route, listeners []model.Listener) error {
	parents := programmableRouteParents(route, listeners)
	for _, parent := range parents {
		if parent.State == model.AttachmentAccepted {
			if err := model.ValidateHTTPRouteMatches(route, listeners); err != nil {
				return newRouteBuildError(routeErrorUnsupported, "%s", err)
			}
			return nil
		}
	}
	if len(parents) > 0 && len(parents[0].Diagnostics) > 0 {
		return routeAttachmentError(parents[0].Diagnostics[0])
	}
	return newRouteBuildError(routeErrorNotAllowed, "no listener accepts the Route")
}

// evaluateRouteSlotWithReader excludes rejected Service profiles using the
// Gateway's frozen mode. Missing dependencies retain deterministic selection.
func (r *Reconciler) evaluateRouteSlotWithReader(
	ctx context.Context,
	reader client.Reader,
	route *gatewayv1.HTTPRoute,
	gateway *gatewayv1.Gateway,
) (routeSlotDecision, error) {
	if err := r.validateRouteCapabilities(route); err != nil {
		return routeSlotDecision{rejection: err}, nil
	}
	if isRedirectRule(route.Spec.Rules[0]) {
		return routeSlotDecision{canReserve: true}, nil
	}
	if !controller.HasGatewayTopologyBinding(r.Config, gateway) {
		return routeSlotDecision{canReserve: true}, nil
	}
	topology, err := controller.StoredGatewayTopology(r.Config, gateway)
	if err != nil {
		return routeSlotDecision{}, err
	}
	backend, err := forwardingService(route.Namespace, route.Spec.Rules[0])
	if err != nil {
		return routeSlotDecision{rejection: err}, nil
	}
	if backend.service.Namespace != route.Namespace {
		var grants gatewayv1.ReferenceGrantList
		if err := reader.List(ctx, &grants, client.InNamespace(backend.service.Namespace)); err != nil {
			return routeSlotDecision{}, fmt.Errorf("list candidate backend ReferenceGrants: %w", err)
		}
		if !model.BackendReferenceAllowed(route.Namespace, backend.service, grants.Items) {
			// A denied backend retains its position until the Route changes. Do
			// not inspect the Service or allow a different Route to take over.
			return routeSlotDecision{canReserve: true}, nil
		}
	}
	var service corev1.Service
	if err := reader.Get(ctx, backend.service, &service); err != nil {
		if apierrors.IsNotFound(err) {
			return routeSlotDecision{canReserve: true}, nil
		}
		return routeSlotDecision{}, fmt.Errorf("get candidate backend Service: %w", err)
	}
	return routeSlotForService(&service, backend.port, topology.Topology.MemberMode), nil
}

func routeSlotForService(service *corev1.Service, port gatewayv1.PortNumber, mode cloud.MemberMode) routeSlotDecision {
	if service == nil {
		return routeSlotDecision{canReserve: true}
	}
	if err := validateBackendServicePort(service, port, mode); err != nil {
		var buildError *routeBuildError
		if errors.As(err, &buildError) && buildError.kind == routeErrorPending {
			return routeSlotDecision{canReserve: true}
		}
		return routeSlotDecision{rejection: err}
	}
	return routeSlotDecision{canReserve: true}
}

func routePrecedes(left, right *gatewayv1.HTTPRoute) bool {
	if !left.CreationTimestamp.Equal(&right.CreationTimestamp) {
		return left.CreationTimestamp.Before(&right.CreationTimestamp)
	}
	return left.Namespace+"/"+left.Name < right.Namespace+"/"+right.Name
}

func parentTargetsGateway(ref gatewayv1.ParentReference, namespace string, gateway *gatewayv1.Gateway) bool {
	if !controller.IsGatewayParentRef(ref) {
		return false
	}
	if ref.Namespace != nil {
		namespace = string(*ref.Namespace)
	}
	return namespace == gateway.Namespace && string(ref.Name) == gateway.Name
}

// Redirect-only rules use the same Octavia action and have no backend that
// could be revoked. With multiple rules, a forwarding backend that becomes
// invalid would need a 500 response in its original position.
func validateRuntimeRouteProfile(route *gatewayv1.HTTPRoute) error {
	if len(route.Spec.Rules) == 0 {
		return newRouteBuildError(routeErrorUnsupported, "at least one HTTPRoute rule is required")
	}
	if len(route.Spec.Rules) > 1 {
		for _, rule := range route.Spec.Rules {
			if !isRedirectRule(rule) {
				return newRouteBuildError(routeErrorUnsupported, "multiple HTTPRoute rules require fixed-hostname redirects on every rule")
			}
		}
	}
	return nil
}

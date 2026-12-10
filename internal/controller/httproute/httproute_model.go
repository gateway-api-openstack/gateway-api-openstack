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
	"fmt"
	"slices"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"github.com/gateway-api-openstack/gateway-api-openstack/internal/cloud"
	"github.com/gateway-api-openstack/gateway-api-openstack/internal/controller"
	"github.com/gateway-api-openstack/gateway-api-openstack/internal/controller/model"
)

type routeErrorKind string

const (
	routeErrorUnsupported         routeErrorKind = "Unsupported"
	routeErrorIncompatibleFilters routeErrorKind = "IncompatibleFilters"
	routeErrorInvalidKind         routeErrorKind = "InvalidKind"
	routeErrorRefNotPermitted     routeErrorKind = "RefNotPermitted"
	routeErrorUnsupportedProtocol routeErrorKind = "UnsupportedProtocol"
	routeErrorNoMatchingParent    routeErrorKind = "NoMatchingParent"
	routeErrorNoMatchingHostname  routeErrorKind = "NoMatchingListenerHostname"
	routeErrorNotAllowed          routeErrorKind = "NotAllowedByListeners"
	routeErrorPending             routeErrorKind = "Pending"
)

type routeBuildError struct {
	kind       routeErrorKind
	message    string
	references *metav1.Condition
}

func (e *routeBuildError) Error() string { return e.message }

func newRouteBuildError(kind routeErrorKind, format string, args ...any) error {
	return &routeBuildError{kind: kind, message: fmt.Sprintf(format, args...)}
}

func structurallySupportedRoute(route *gatewayv1.HTTPRoute) bool {
	return validateRuntimeRouteProfile(route) == nil && validateRouteStructure(route) == nil
}

func validateRouteStructure(route *gatewayv1.HTTPRoute) error {
	if len(route.Spec.Rules) == 0 {
		return newRouteBuildError(routeErrorUnsupported, "at least one HTTPRoute rule is required")
	}
	for _, rule := range route.Spec.Rules {
		if !model.RuleOptionsSupported(rule) {
			return newRouteBuildError(routeErrorUnsupported, "named rules, timeouts, retries, and session persistence are not supported")
		}
		if err := compileRouteAction(rule); err != nil {
			return err
		}
		for _, match := range rule.Matches {
			if _, err := model.NormalizeMatch(match); err != nil {
				return newRouteBuildError(routeErrorUnsupported, "%s", err)
			}
		}
		if isRedirectRule(rule) {
			continue
		}
		if _, err := forwardingService(route.Namespace, rule); err != nil {
			return err
		}
	}
	return nil
}

type servicePortRef struct {
	service types.NamespacedName
	port    gatewayv1.PortNumber
}

// Multiple references can share a pool when every positive weight selects
// the same Service port. Zero-weight references still contribute to status.
func forwardingService(namespace string, rule gatewayv1.HTTPRouteRule) (servicePortRef, error) {
	var selected servicePortRef
	for _, ref := range rule.BackendRefs {
		if len(ref.Filters) != 0 {
			return servicePortRef{}, newRouteBuildError(routeErrorUnsupported, "backendRef filters are not supported")
		}
		weight := ptr.Deref(ref.Weight, 1)
		if weight == 0 {
			continue
		}
		if weight < 0 {
			return servicePortRef{}, newRouteBuildError(routeErrorUnsupported, "backendRef weight must not be negative")
		}
		service, supported := model.BackendServiceReference(namespace, ref.BackendObjectReference)
		if !supported {
			return servicePortRef{}, newRouteBuildError(routeErrorInvalidKind, "backendRef must refer to a core Service")
		}
		if ref.Port == nil || *ref.Port <= 0 {
			return servicePortRef{}, newRouteBuildError(routeErrorUnsupported, "backendRef port is required")
		}
		target := servicePortRef{service: service, port: *ref.Port}
		if selected.port != 0 && selected != target {
			return servicePortRef{}, newRouteBuildError(routeErrorUnsupported, "positive-weight backendRefs must select the same Service port")
		}
		selected = target
	}
	if selected.port == 0 {
		return servicePortRef{}, newRouteBuildError(routeErrorUnsupported, "at least one backendRef must have positive weight")
	}
	return selected, nil
}

func (r *Reconciler) buildRouteModelWithReader(
	ctx context.Context,
	reader client.Reader,
	route *gatewayv1.HTTPRoute,
	gateway *gatewayv1.Gateway,
) (cloud.RouteSpec, error) {
	if err := validateRouteStructure(route); err != nil {
		return cloud.RouteSpec{}, err
	}
	inputs, err := collectRouteModelInputs(ctx, reader, gateway, []gatewayv1.HTTPRoute{*route})
	if err != nil {
		return cloud.RouteSpec{}, err
	}
	desired, err := r.buildValidatedRouteModels(ctx, reader, []*gatewayv1.HTTPRoute{route}, gateway, inputs)
	return routeModelResult(desired, route.UID, err)
}

func (r *Reconciler) buildRouteModelFromInputs(
	ctx context.Context,
	reader client.Reader,
	route *gatewayv1.HTTPRoute,
	gateway *gatewayv1.Gateway,
	inputs *routeModelInputs,
) (cloud.RouteSpec, error) {
	desired, err := r.buildRouteModelsFromInputs(ctx, reader, []*gatewayv1.HTTPRoute{route}, gateway, inputs)
	return routeModelResult(desired, route.UID, err)
}

func routeModelResult(models map[types.UID]cloud.RouteSpec, uid types.UID, err error) (cloud.RouteSpec, error) {
	if err != nil {
		return cloud.RouteSpec{}, err
	}
	desired, found := models[uid]
	if !found {
		return cloud.RouteSpec{}, errHTTPRouteChanged
	}
	return desired, nil
}

func (r *Reconciler) buildRouteModelsFromInputs(
	ctx context.Context,
	reader client.Reader,
	routes []*gatewayv1.HTTPRoute,
	gateway *gatewayv1.Gateway,
	inputs *routeModelInputs,
) (map[types.UID]cloud.RouteSpec, error) {
	for _, route := range routes {
		if err := validateRouteStructure(route); err != nil {
			return nil, &cloud.GraphError{Identity: controller.RouteIdentity(r.Config, gateway, route), Err: err}
		}
	}
	return r.buildValidatedRouteModels(ctx, reader, routes, gateway, inputs)
}

// buildValidatedRouteModels lowers the complete admitted set before selecting
// members. All Routes share match order and a single observation of the Nodes.
// The caller validates rule structure before collecting or using backend inputs.
func (r *Reconciler) buildValidatedRouteModels(
	ctx context.Context,
	reader client.Reader,
	routes []*gatewayv1.HTTPRoute,
	gateway *gatewayv1.Gateway,
	inputs *routeModelInputs,
) (map[types.UID]cloud.RouteSpec, error) {
	for _, route := range routes {
		if err := r.validateRouteCapabilities(route); err != nil {
			return nil, &cloud.GraphError{Identity: controller.RouteIdentity(r.Config, gateway, route), Err: err}
		}
	}
	topology, err := controller.StoredGatewayTopology(r.Config, gateway)
	if err != nil {
		return nil, err
	}
	mode := topology.Topology.MemberMode
	identities := make(map[types.UID]cloud.Identity, len(routes))
	for _, route := range routes {
		identity := controller.RouteIdentity(r.Config, gateway, route)
		if err := validateRouteBackendInputs(route, mode, inputs); err != nil {
			return nil, inputs.backendError(identity, err)
		}
		identities[route.UID] = identity
	}

	logical, err := inputs.admittedRoutes(routes)
	if err != nil {
		return nil, err
	}
	forwarding, err := model.LowerHTTPRouting(logical)
	if err != nil {
		rejection := newRouteBuildError(routeErrorUnsupported, "%s", err)
		if len(routes) == 1 {
			return nil, &cloud.GraphError{Identity: identities[routes[0].UID], Err: rejection}
		}
		return nil, rejection
	}
	if len(forwarding.Routes) != len(routes) {
		for _, candidate := range logical.Routes {
			for _, parent := range candidate.Parents {
				if len(parent.Diagnostics) != 0 {
					return nil, &cloud.GraphError{Identity: identities[candidate.Source.UID], Err: routeAttachmentError(parent.Diagnostics[0])}
				}
			}
		}
		return nil, newRouteBuildError(routeErrorNotAllowed, "no listener accepts this HTTPRoute")
	}
	result := make(map[types.UID]cloud.RouteSpec, len(routes))
	var nodes *corev1.NodeList
	for _, route := range forwarding.Routes {
		desired := cloud.RouteSpec{
			Identity: identities[route.Source.UID],
			GatewayRequirements: cloud.GatewayRequirements{
				Provider:          "amphora",
				VIPSubnetID:       topology.Topology.VIPSubnetID,
				ExternalNetworkID: topology.Topology.ExternalNetworkID,
				FlavorID:          topology.Topology.FlavorID, AvailabilityZone: topology.Topology.AvailabilityZone,
				VIPSecurityGroupIDs: slices.Clone(topology.Topology.VIPSecurityGroupIDs),
			},
			MemberMode:     mode,
			MemberSubnetID: topology.Topology.MemberSubnetID,
			HealthMonitor:  topology.HealthMonitor,
		}
		for _, rule := range route.Rules {
			lowered := rule.Spec
			if rule.Backend == nil {
				desired.Rules = append(desired.Rules, lowered)
				continue
			}
			desired.BackendSecurityGroupIDs = slices.Clone(topology.Topology.BackendSecurityGroupIDs)
			service := inputs.service(rule.Backend.Service)
			if mode == cloud.MemberModeEndpoint {
				lowered.Members, err = endpointMembers(service, rule.Backend.Endpoints)
			} else {
				localNodes, nodeErr := readyBackendNodes(service, rule.Backend.Port, inputs.endpointSlices(rule.Backend.Service))
				if nodeErr != nil {
					return nil, inputs.backendError(desired.Identity, nodeErr)
				}
				if nodes == nil {
					nodes = &corev1.NodeList{}
					if err := reader.List(ctx, nodes); err != nil {
						return nil, fmt.Errorf("list backend Nodes: %w", err)
					}
				}
				lowered.Members, err = nodePortMembersForNodes(service, rule.Backend.Port.NodePort, topology.NodeAddressType, localNodes, nodes.Items)
			}
			if err != nil {
				return nil, inputs.backendError(desired.Identity, err)
			}
			desired.Rules = append(desired.Rules, lowered)
		}
		result[route.Source.UID] = desired
	}
	return result, nil
}

func validateRouteBackendInputs(route *gatewayv1.HTTPRoute, mode cloud.MemberMode, inputs *routeModelInputs) error {
	for _, rule := range route.Spec.Rules {
		if isRedirectRule(rule) {
			continue
		}
		backend, err := forwardingService(route.Namespace, rule)
		if err != nil {
			return err
		}
		key := backend.service
		if !model.BackendReferenceAllowed(route.Namespace, key, inputs.input.ReferenceGrants) {
			return newRouteBuildError(routeErrorRefNotPermitted, "backend Service %s is not permitted by a ReferenceGrant", key)
		}
		service := inputs.service(key)
		if service == nil {
			return fmt.Errorf("get backend Service: %w", apierrors.NewNotFound(corev1.Resource("services"), key.Name))
		}
		if err := validateBackendServicePort(service, backend.port, mode); err != nil {
			return err
		}
	}
	return nil
}

func routeAttachmentError(diagnostic model.Diagnostic) error {
	kind := routeErrorNotAllowed
	switch diagnostic.Reason {
	case string(gatewayv1.RouteReasonIncompatibleFilters):
		kind = routeErrorIncompatibleFilters
	case string(gatewayv1.RouteReasonUnsupportedValue):
		kind = routeErrorUnsupported
	case string(gatewayv1.RouteReasonNoMatchingParent):
		kind = routeErrorNoMatchingParent
	case string(gatewayv1.RouteReasonNoMatchingListenerHostname):
		kind = routeErrorNoMatchingHostname
	}
	return newRouteBuildError(kind, "%s", diagnostic.Message)
}

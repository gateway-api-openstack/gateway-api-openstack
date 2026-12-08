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
	"reflect"
	"sort"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"github.com/gateway-api-openstack/gateway-api-openstack/internal/cloud"
	"github.com/gateway-api-openstack/gateway-api-openstack/internal/controller"
	"github.com/gateway-api-openstack/gateway-api-openstack/internal/controller/graph"
)

// ObserveRouteGraph rebuilds every bound fragment from a complete cluster-wide read.
// Cached indexes cannot establish completeness for a destructive cloud plan.
func (r *Reconciler) ObserveRouteGraph(ctx context.Context, request graph.Request, gateway *gatewayv1.Gateway) (graph.RouteInputs, error) {
	if r.APIReader == nil {
		return graph.RouteInputs{}, controller.ErrAPIReaderRequired
	}
	routes, err := r.liveGraphRoutes(ctx, request.Identity)
	if err != nil {
		return graph.RouteInputs{}, err
	}
	var backends *routeModelInputs
	if request.Action == graph.Ensure {
		// Cleanup requests use durable ownership without requiring backend reads.
		backends, err = collectRouteModelInputs(ctx, r.APIReader, gateway, routes)
		if err != nil {
			return graph.RouteInputs{}, err
		}
	}
	input := graph.RouteInputs{Nodes: make([]cloud.RouteGraphNode, 0, len(routes))}
	fences := make([]func(context.Context) error, 0, len(routes))
	var admitted []*gatewayv1.HTTPRoute
	foundRequested := request.Route == nil
	for i := range routes {
		route := &routes[i]
		binding, present, err := controller.StoredRouteBinding(r.Config, route, request.Identity.GatewayUID)
		identity := binding.Identity
		if err != nil {
			return graph.RouteInputs{}, err
		}
		if !present || !controller.SameGatewayIdentity(identity, request.Identity) {
			continue
		}
		if request.Route != nil && route.UID == request.Route.UID {
			foundRequested = true
			if !sameHTTPRouteRevision(route, request.Route.UID, request.Route.Generation, !request.Route.DeletionTimestamp.IsZero()) {
				return graph.RouteInputs{}, errHTTPRouteChanged
			}
		}
		node := cloud.RouteGraphNode{Spec: cloud.RouteSpec{Identity: identity}, Disposition: cloud.GraphPreserve}
		lifecycle := binding.Lifecycle
		switch lifecycle {
		case controller.RouteAttached, controller.RouteDetaching:
		default:
			return graph.RouteInputs{}, fmt.Errorf("%w: HTTPRoute fragment lifecycle is missing or invalid", cloud.ErrOwnershipConflict)
		}
		if request.Action == graph.DeleteGateway {
			input.Nodes = append(input.Nodes, node)
			continue
		}
		if lifecycle == controller.RouteDetaching {
			node.Disposition = cloud.GraphDelete
			snapshot := routeCleanupSnapshot{route: route, identity: identity, disposition: routeCleanupRequired}
			fences = append(fences, func(ctx context.Context) error { return r.sealRouteCleanupSnapshot(ctx, snapshot) })
		} else if request.Action == graph.Ensure {
			if gateway == nil {
				return graph.RouteInputs{}, errors.New("gateway is required for an attached route")
			}
			if routeProgrammedCheckpointNeeded(r.Config, route, gateway) {
				return graph.RouteInputs{}, errHTTPRouteChanged
			}
			snapshot, err := r.observeAdmittedRouteSnapshot(ctx, route, gateway, backends)
			if err != nil {
				return graph.RouteInputs{}, &cloud.GraphError{Identity: identity, Err: err}
			}
			if snapshot.disposition != routeValidationReady {
				return graph.RouteInputs{}, &cloud.GraphError{Identity: identity, Err: errHTTPRouteChanged}
			}
			node.Disposition = cloud.GraphEnsure
			admitted = append(admitted, snapshot.route)
			fences = append(fences, func(ctx context.Context) error {
				return r.sealRouteOwnershipSnapshot(ctx, snapshot, routeBindingRequired)
			})
		}
		if request.Action == graph.DeleteRoute && request.Route != nil && route.UID == request.Route.UID && node.Disposition != cloud.GraphDelete {
			return graph.RouteInputs{}, errHTTPRouteChanged
		}
		input.Nodes = append(input.Nodes, node)
	}
	if !foundRequested {
		return graph.RouteInputs{}, errHTTPRouteChanged
	}
	if len(admitted) > 1 {
		return graph.RouteInputs{}, newRouteBuildError(routeErrorUnsupported, "multiple active HTTPRoutes require HTTP error and action-ordering support")
	}
	if len(admitted) != 0 {
		desired, err := r.buildRouteModelsFromInputs(ctx, r.APIReader, admitted, gateway, backends)
		if err != nil {
			var graphError *cloud.GraphError
			if !errors.As(err, &graphError) && len(admitted) == 1 {
				err = &cloud.GraphError{Identity: controller.RouteIdentity(r.Config, gateway, admitted[0]), Err: err}
			}
			return graph.RouteInputs{}, err
		}
		if request.Route != nil {
			input.RouteReferences = backends.resolvedReferences(request.Route.UID)
		}
		for i := range input.Nodes {
			node := &input.Nodes[i]
			if node.Disposition == cloud.GraphEnsure {
				model, found := desired[types.UID(node.Spec.Identity.RouteUID)]
				if !found {
					return graph.RouteInputs{}, &cloud.GraphError{Identity: node.Spec.Identity, Err: errHTTPRouteChanged}
				}
				node.Spec = model
			}
		}
	}
	input.Validate = func(ctx context.Context) error {
		current, err := r.liveGraphRoutes(ctx, request.Identity)
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(routeGraphRevisions(routes), routeGraphRevisions(current)) {
			return errHTTPRouteChanged
		}
		for _, fence := range fences {
			if err := fence(ctx); err != nil {
				return err
			}
		}
		if backends != nil {
			return backends.validate(ctx, r.APIReader)
		}
		return nil
	}
	return input, nil
}

// observeAdmittedRouteSnapshot validates route authority and admission without
// assigning policy order. The graph source lowers all admitted Routes together.
func (r *Reconciler) observeAdmittedRouteSnapshot(ctx context.Context, route *gatewayv1.HTTPRoute, gateway *gatewayv1.Gateway, inputs *routeModelInputs) (routeValidationSnapshot, error) {
	snapshot, parent, err := r.observeRouteValidationSnapshot(ctx, route, gateway, routeSnapshotForEnsure)
	if err != nil || snapshot.disposition == routeValidationGatewayPending {
		return snapshot, err
	}
	snapshot.selection, err = r.selectRouteModel(snapshot, parent, routeSnapshotForEnsure, inputs)
	if err != nil {
		return routeValidationSnapshot{}, err
	}
	snapshot.backends = inputs
	if err := r.finishRouteBindingSnapshot(&snapshot, routeSnapshotForEnsure); err != nil {
		return routeValidationSnapshot{}, err
	}
	return snapshot, nil
}

func (r *Reconciler) liveGraphRoutes(ctx context.Context, identity cloud.Identity) ([]gatewayv1.HTTPRoute, error) {
	const inventoryPageSize int64 = 500
	var result []gatewayv1.HTTPRoute
	continueToken := ""
	for {
		var list gatewayv1.HTTPRouteList
		if err := r.APIReader.List(ctx, &list, client.Limit(inventoryPageSize), client.Continue(continueToken)); err != nil {
			return nil, fmt.Errorf("list Gateway route fragments: %w", err)
		}
		for _, route := range list.Items {
			binding, present, err := controller.StoredRouteBinding(r.Config, &route, identity.GatewayUID)
			if err != nil {
				return nil, err
			}
			if present && controller.SameGatewayIdentity(binding.Identity, identity) {
				result = append(result, route)
				continue
			}
			for _, parent := range route.Spec.ParentRefs {
				namespace := route.Namespace
				if parent.Namespace != nil {
					namespace = string(*parent.Namespace)
				}
				if controller.IsGatewayParentRef(parent) && namespace == identity.GatewayNamespace && string(parent.Name) == identity.GatewayName {
					result = append(result, route)
					break
				}
			}
		}
		continueToken = list.Continue
		if continueToken == "" {
			break
		}
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].Namespace+"/"+result[i].Name < result[j].Namespace+"/"+result[j].Name
	})
	return result, nil
}

func routeGraphRevisions(routes []gatewayv1.HTTPRoute) []string {
	revisions := make([]string, 0, len(routes))
	for _, route := range routes {
		revisions = append(revisions, string(route.UID)+"/"+route.ResourceVersion)
	}
	return revisions
}

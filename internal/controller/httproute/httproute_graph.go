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

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"github.com/gateway-api-openstack/gateway-api-openstack/internal/cloud"
	"github.com/gateway-api-openstack/gateway-api-openstack/internal/controller"
	"github.com/gateway-api-openstack/gateway-api-openstack/internal/controller/graph"
)

type routeBindingState uint8

const (
	routeBindingUnknown routeBindingState = iota
	routeBindingGatewayPending
	routeBindingPersisted
	routeBindingStatusPending
	routeBindingReady
)

type routeGraphResult struct {
	references   *metav1.Condition
	bindingState routeBindingState
	outcome      cloud.Outcome
}

type routeBindingCheckpointError struct {
	err error
}

func (e *routeBindingCheckpointError) Error() string {
	return e.err.Error()
}

func (e *routeBindingCheckpointError) Unwrap() error {
	return e.err
}

func (r *Reconciler) ensureRouteGraph(
	ctx context.Context,
	expectedRoute *gatewayv1.HTTPRoute,
	expectedGateway *gatewayv1.Gateway,
) (routeGraphResult, error) {
	if r.APIReader == nil {
		return routeGraphResult{}, controller.ErrAPIReaderRequired
	}
	if r.Writer == nil {
		return routeGraphResult{}, fmt.Errorf("gateway graph writer is required")
	}
	prepared, err := r.prepareRouteGraphBinding(ctx, expectedRoute, expectedGateway)
	if err != nil {
		return routeGraphResult{}, err
	}
	if prepared.bindingState != routeBindingReady {
		return prepared, nil
	}
	if routeProgrammedCheckpointNeeded(r.Config, expectedRoute, expectedGateway) {
		prepared.bindingState = routeBindingStatusPending
		return prepared, nil
	}
	expectedIdentity := controller.RouteIdentity(r.Config, expectedGateway, expectedRoute)
	result, err := r.Writer.ReconcileGraph(ctx, graph.Request{
		Identity: expectedIdentity,
		Action:   graph.Ensure, Gateway: expectedGateway, Route: expectedRoute,
	})
	prepared.references = result.RouteReferences
	if err != nil {
		return prepared, err
	}
	var component *cloud.RouteGraphResult
	for i := range result.Routes {
		route := &result.Routes[i]
		if route.Identity.RouteUID != expectedIdentity.RouteUID {
			continue
		}
		if route.Identity != expectedIdentity || component != nil {
			return routeGraphResult{}, fmt.Errorf("provider returned an inconsistent HTTPRoute component identity")
		}
		component = route
	}
	if component != nil {
		if err := component.Result.Outcome.Validate(); err != nil {
			return routeGraphResult{}, fmt.Errorf("validate HTTPRoute component outcome: %w", err)
		}
		prepared.outcome = component.Result.Outcome
		return prepared, nil
	}
	if result.Outcome.State == cloud.OutcomeProgressing {
		prepared.outcome = result.Outcome
		return prepared, nil
	}
	return routeGraphResult{}, fmt.Errorf("provider omitted the ensured HTTPRoute component result")
}

// prepareRouteGraphBinding persists the binding before the writer can create resources.
func (r *Reconciler) prepareRouteGraphBinding(ctx context.Context, route *gatewayv1.HTTPRoute, gateway *gatewayv1.Gateway) (routeGraphResult, error) {
	release, err := graph.Acquire(ctx, r.Coordinator, string(gateway.UID))
	if err != nil {
		return routeGraphResult{}, fmt.Errorf("acquire Gateway graph: %w", err)
	}
	defer release()
	snapshot, parent, err := r.observeRouteValidationSnapshot(ctx, route, gateway, routeSnapshotForEnsure)
	if err != nil {
		return routeGraphResult{}, err
	}
	if snapshot.disposition == routeValidationGatewayPending {
		return routeGraphResult{bindingState: routeBindingGatewayPending}, nil
	}

	// An unchanged binding needs no checkpoint model. The writer rebuilds the
	// complete graph under its lock and validates fresh inputs before mutation.
	// Other bindings and status checkpoints keep the full validation order.
	bound := snapshot
	if err := r.finishRouteBindingSnapshot(&bound, routeSnapshotForEnsure); err == nil &&
		bound.disposition == routeValidationReady && !routeProgrammedCheckpointNeeded(r.Config, snapshot.route, snapshot.gateway) {
		return routeGraphResult{bindingState: routeBindingReady}, nil
	}
	snapshot, err = r.completeRouteValidationSnapshot(ctx, snapshot, parent, routeSnapshotForEnsure)
	if err != nil {
		return routeGraphResult{}, err
	}
	switch snapshot.disposition {
	case routeValidationGatewayPending:
		return routeGraphResult{bindingState: routeBindingGatewayPending}, nil
	case routeValidationBindingRequired:
		if _, err := r.bindRouteFromSnapshot(ctx, route, gateway, snapshot); err != nil {
			return routeGraphResult{}, &routeBindingCheckpointError{err: err}
		}
		return routeGraphResult{bindingState: routeBindingPersisted}, nil
	case routeValidationReady:
		return routeGraphResult{bindingState: routeBindingReady, references: snapshot.backends.resolvedReferences(route.UID)}, nil
	default:
		return routeGraphResult{}, fmt.Errorf("invalid HTTPRoute validation disposition %d", snapshot.disposition)
	}
}

// A changed spec must stop reporting successful programming before old child
// resources can be removed by the provider's desired-state diff.
func routeProgrammedCheckpointNeeded(config controller.Config, route *gatewayv1.HTTPRoute, gateway *gatewayv1.Gateway) bool {
	for _, parent := range route.Status.Parents {
		if parent.ControllerName != config.ControllerName || !parentTargetsGateway(parent.ParentRef, route.Namespace, gateway) {
			continue
		}
		condition := meta.FindStatusCondition(parent.Conditions, config.Domain()+"/Programmed")
		if condition != nil && condition.Status == metav1.ConditionTrue && condition.ObservedGeneration != route.Generation {
			return true
		}
	}
	return false
}

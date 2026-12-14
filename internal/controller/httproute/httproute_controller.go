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
	"sort"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"github.com/gateway-api-openstack/gateway-api-openstack/internal/cloud"
	"github.com/gateway-api-openstack/gateway-api-openstack/internal/controller"
	"github.com/gateway-api-openstack/gateway-api-openstack/internal/controller/graph"
)

var errHTTPRouteChanged = controller.ErrGraphInputChanged

type cachedRouteDisposition int

const (
	cachedRouteUnknown cachedRouteDisposition = iota
	cachedRouteDetach
	cachedRouteReady
)

// cachedRouteDecision records the Kubernetes cache view used for status and
// lifecycle routing. Provider mutations build and seal a separate live
// routeValidationSnapshot while holding the Gateway graph lock.
type cachedRouteDecision struct {
	parent        managedRouteParent
	statusUpdates []parentStatusUpdate
	disposition   cachedRouteDisposition
}

// Reconciler owns the route-scoped Octavia resources for the current
// HTTP forwarding profile.
type Reconciler struct {
	// Client reads and patches cached Kubernetes objects.
	client.Client
	// Writer rebuilds and reconciles the complete Gateway graph.
	Writer graph.Reconciler
	// Coordinator serializes graph mutation by Gateway UID.
	Coordinator *graph.Coordinator
	// APIReader performs safety-sensitive live reads.
	APIReader client.Reader
	// Recorder publishes Kubernetes Events.
	Recorder events.EventRecorder
	// Config contains immutable controller configuration.
	Config controller.Config
}

// Reconcile evaluates one HTTPRoute and converges the route resources in its
// bound Gateway graph.
// +kubebuilder:rbac:groups=gateway.networking.k8s.io,resources=httproutes,verbs=get;list;watch;update;patch
// +kubebuilder:rbac:groups=gateway.networking.k8s.io,resources=httproutes/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=gateway.networking.k8s.io,resources=httproutes/finalizers,verbs=update
// +kubebuilder:rbac:groups=gateway.networking.k8s.io,resources=gateways;gatewayclasses,verbs=get;list;watch
// +kubebuilder:rbac:groups=gateway.networking.k8s.io,resources=referencegrants,verbs=list;watch
// +kubebuilder:rbac:groups="",resources=services;nodes;namespaces,verbs=get;list;watch
// +kubebuilder:rbac:groups=discovery.k8s.io,resources=endpointslices,verbs=get;list;watch
// +kubebuilder:rbac:groups=events.k8s.io,resources=events,verbs=create;patch;update
func (r *Reconciler) Reconcile(
	ctx context.Context,
	req ctrl.Request,
) (result ctrl.Result, retErr error) {
	logger := log.FromContext(ctx).WithValues("httpRoute", req.NamespacedName)
	ctx = log.IntoContext(ctx, logger)

	scope, responsible, err := r.newHTTPRouteScope(ctx, req)
	if err != nil || !responsible {
		return ctrl.Result{}, err
	}
	defer func() {
		if err := r.patchHTTPRoute(ctx, scope); err != nil {
			result = ctrl.Result{}
			retErr = errors.Join(retErr, scope.patchCause, err)
		}
	}()

	logger.V(4).Info("Reconciling HTTPRoute", "generation", scope.route.Generation)
	if !scope.route.DeletionTimestamp.IsZero() {
		return r.reconcileDelete(ctx, scope)
	}
	return r.reconcileNormal(ctx, scope)
}

func (r *Reconciler) reconcileDelete(ctx context.Context, scope *httpRouteScope) (ctrl.Result, error) {
	log.FromContext(ctx).V(1).Info("Finalizing HTTPRoute")
	result, err := r.finalizeRoute(ctx, scope)
	if err == nil && result.RequeueAfter == 0 && !controllerutil.ContainsFinalizer(scope.route, r.Config.RouteFinalizer()) {
		scope.skipPatch = true
	}
	return result, err
}

func (r *Reconciler) reconcileNormal(ctx context.Context, scope *httpRouteScope) (ctrl.Result, error) {
	parents, err := r.managedParents(ctx, scope.route)
	if err != nil {
		return ctrl.Result{}, err
	}
	bindings, err := controller.StoredRouteBindings(r.Config, scope.route)
	if err != nil {
		return ctrl.Result{}, err
	}
	if len(parents) == 0 && len(bindings) == 0 {
		scope.skipPatch = true
		return ctrl.Result{}, nil
	}
	groups := make(map[string]*httpRouteScope)
	for _, binding := range bindings {
		groups[binding.Identity.GatewayUID] = &httpRouteScope{route: scope.route, identity: binding.Identity}
	}
	for _, parent := range parents {
		uid := string(parent.gateway.UID)
		child := groups[uid]
		if child == nil {
			child = &httpRouteScope{route: scope.route, identity: controller.RouteIdentity(r.Config, parent.gateway, scope.route)}
			groups[uid] = child
		}
		child.parents = append(child.parents, parent)
	}
	ids := make([]string, 0, len(groups))
	for uid := range groups {
		ids = append(ids, uid)
	}
	sort.Strings(ids)
	// An empty plan removes status for ParentRefs that disappeared while
	// preserving every current parent that this pass does not evaluate.
	scope.setStatuses(nil)
	var result ctrl.Result
	var resultErr error
	for _, uid := range ids {
		child := groups[uid]
		scope.children = append(scope.children, child)
		current, err := r.reconcileGatewayParents(ctx, child)
		result = mergeRouteResults(result, current)
		resultErr = errors.Join(resultErr, err, child.rejectedParentReferenceError)
	}
	return result, resultErr
}

func (r *Reconciler) reconcileGatewayParents(ctx context.Context, scope *httpRouteScope) (ctrl.Result, error) {
	binding, present, err := controller.StoredRouteBinding(r.Config, scope.route, scope.identity.GatewayUID)
	if err != nil {
		return ctrl.Result{}, err
	}
	if present && binding.Lifecycle == controller.RouteDetaching {
		return r.finalizeRoute(ctx, scope)
	}
	if len(scope.parents) == 0 {
		return r.setRouteStatusesAndDetach(ctx, scope, nil)
	}
	if !managedParentsSupportInstalledVersion(scope.parents) {
		return r.setRouteUnsupportedVersion(ctx, scope)
	}
	if err := r.observeParentAttachments(ctx, scope); err != nil {
		return ctrl.Result{}, err
	}
	decision := cachedRouteDecision{}
	parent := scope.parents[0]
	for _, candidate := range scope.parents {
		if scope.parentAttachmentError(candidate.ref) == nil {
			parent = candidate
			break
		}
	}
	if scope.rejectedParentReferences != nil || scope.rejectedParentReferenceError != nil {
		if err := scope.parentAttachmentError(parent.ref); err != nil {
			status := parentStatusUpdate{parent: parent.ref, status: statusForRouteBuildError(err)}
			return r.setRouteStatusesAndDetach(ctx, scope, []parentStatusUpdate{status})
		}
	}
	decision, err = r.validateCachedRouteDecision(ctx, scope.route, parent, decision)
	if err != nil {
		return ctrl.Result{}, err
	}
	switch decision.disposition {
	case cachedRouteDetach:
		return r.setRouteStatusesAndDetach(ctx, scope, decision.statusUpdates)
	case cachedRouteReady:
		return r.reconcileSelectedRouteGraph(ctx, scope, decision.parent)
	default:
		return ctrl.Result{}, fmt.Errorf("invalid cached HTTPRoute decision disposition %d", decision.disposition)
	}
}

func mergeRouteResults(left, right ctrl.Result) ctrl.Result {
	if left == (ctrl.Result{Requeue: true}) || right == (ctrl.Result{Requeue: true}) {
		return ctrl.Result{Requeue: true}
	}
	if left.RequeueAfter == 0 || right.RequeueAfter > 0 && right.RequeueAfter < left.RequeueAfter {
		return right
	}
	return left
}

func (r *Reconciler) validateCachedRouteDecision(
	ctx context.Context,
	route *gatewayv1.HTTPRoute,
	parent managedRouteParent,
	decision cachedRouteDecision,
) (cachedRouteDecision, error) {
	decision.parent = parent
	if err := validateRuntimeRouteProfile(route); err != nil {
		decision.disposition = cachedRouteDetach
		decision.statusUpdates = []parentStatusUpdate{{parent: parent.ref, status: statusForRouteBuildError(err)}}
		return decision, nil
	}
	if validationErr := validateRouteParent(route, parent); validationErr != nil {
		decision.disposition = cachedRouteDetach
		decision.statusUpdates = []parentStatusUpdate{{
			parent: parent.ref,
			status: statusForRouteBuildError(validationErr),
		}}
		return decision, nil
	}
	if validateRouteStructure(route) == nil {
		slot, err := r.evaluateRouteSlotWithReader(ctx, r.Client, route, parent.gateway)
		if err != nil {
			return cachedRouteDecision{}, err
		}
		if !slot.canReserve {
			decision.disposition = cachedRouteDetach
			decision.statusUpdates = []parentStatusUpdate{{
				parent: parent.ref,
				status: rejectedServiceProfileStatus(slot.rejection),
			}}
			return decision, nil
		}
	}
	selected, err := r.isSelectedRoute(ctx, route, parent)
	if err != nil {
		return cachedRouteDecision{}, err
	}
	if !selected {
		decision.disposition = cachedRouteDetach
		decision.statusUpdates = []parentStatusUpdate{{
			parent: parent.ref,
			status: rejectedRouteStatus(
				string(gatewayv1.RouteReasonUnsupportedValue),
				"only one HTTPRoute per Gateway is supported. An older route is already selected",
			),
		}}
		return decision, nil
	}
	decision.disposition = cachedRouteReady
	return decision, nil
}

func managedParentsSupportInstalledVersion(parents []managedRouteParent) bool {
	for _, parent := range parents {
		if !controller.GatewayClassSupportsInstalledVersion(parent.gatewayClass) {
			return false
		}
	}
	return true
}

func (r *Reconciler) reconcileSelectedRouteGraph(
	ctx context.Context,
	scope *httpRouteScope,
	parent managedRouteParent,
) (ctrl.Result, error) {
	httpRoute := scope.route
	graphResult, err := r.ensureRouteGraph(ctx, httpRoute, parent.gateway)
	if err != nil {
		if errors.Is(err, controller.ErrUnsupportedGatewayAPIVersion) {
			return r.setRouteUnsupportedVersion(ctx, scope)
		}
		var bindingError *routeBindingCheckpointError
		if errors.As(err, &bindingError) {
			return ctrl.Result{}, fmt.Errorf("bind HTTPRoute to Gateway: %w", bindingError)
		}
		var semanticError *routeBuildError
		if errors.As(err, &semanticError) || apierrors.IsNotFound(err) {
			status := statusForRouteBuildError(err)
			return r.setRouteStatusesAndDetach(ctx, scope, []parentStatusUpdate{{parent: parent.ref, status: status}})
		}
		if errors.Is(err, errHTTPRouteChanged) {
			return ctrl.Result{}, err
		}
		return r.handleRouteProviderFailure(scope, parent.ref, graphResult.references, err, "EnsureHTTPRoute")
	}
	switch graphResult.bindingState {
	case routeBindingPersisted:
		return ctrl.Result{Requeue: true}, nil
	case routeBindingStatusPending:
		scope.setStatuses([]parentStatusUpdate{{parent: parent.ref, status: pendingRouteStatus("HTTPRoute changes are being reconciled").withReferences(graphResult.references)}})
		return ctrl.Result{Requeue: true}, nil
	case routeBindingGatewayPending:
		status := pendingRouteStatus("Controller-owned Octavia load balancer or listener is not ready").withReferences(graphResult.references)
		scope.setStatuses([]parentStatusUpdate{{parent: parent.ref, status: status}})
		return ctrl.Result{RequeueAfter: 5 * time.Second}, nil
	case routeBindingReady:
		// The graph writer returned a validated cloud outcome.
	default:
		return ctrl.Result{}, fmt.Errorf("invalid HTTPRoute binding state %d", graphResult.bindingState)
	}
	if graphResult.outcome.State == cloud.OutcomeProgressing {
		message := controller.ProviderProgressMessage(graphResult.outcome, "Octavia resources for the HTTPRoute are still progressing")
		status := pendingRouteStatus(message).withReferences(graphResult.references)
		scope.setStatuses([]parentStatusUpdate{{parent: parent.ref, status: status}})
		return ctrl.Result{RequeueAfter: controller.ProviderProgressRequeueAfter(graphResult.outcome, httpRoute.UID)}, nil
	}
	scope.setStatuses([]parentStatusUpdate{{parent: parent.ref, status: programmedRouteStatus().withReferences(graphResult.references)}})
	log.FromContext(ctx).V(1).Info("Programmed HTTPRoute", "gateway", client.ObjectKeyFromObject(parent.gateway))
	return ctrl.Result{RequeueAfter: controller.OpenStackResyncAfter(r.Config.OpenStackResyncInterval, httpRoute.UID)}, nil
}

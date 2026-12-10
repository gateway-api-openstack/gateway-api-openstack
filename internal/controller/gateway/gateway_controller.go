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

package gateway

import (
	"context"
	"errors"
	"fmt"

	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"github.com/gateway-api-openstack/gateway-api-openstack/internal/cloud"
	"github.com/gateway-api-openstack/gateway-api-openstack/internal/controller"
	"github.com/gateway-api-openstack/gateway-api-openstack/internal/controller/classconfig"
	"github.com/gateway-api-openstack/gateway-api-openstack/internal/controller/graph"
)

// Reconciler owns the Gateway-scoped Octavia resources.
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
	// TopologyResolver resolves class infrastructure before the initial binding.
	TopologyResolver cloud.TopologyResolver
	// Config contains immutable controller configuration.
	Config controller.Config
}

var (
	errGatewayChanged = controller.ErrGraphInputChanged
)

// Reconcile evaluates one Gateway and converges the graph owned by it.
// +kubebuilder:rbac:groups=gateway-api-openstack.github.io,resources=openstackgatewayclassconfigs,verbs=get;list;watch
// +kubebuilder:rbac:groups=gateway.networking.k8s.io,resources=gateways,verbs=get;list;watch;update;patch
// +kubebuilder:rbac:groups=gateway.networking.k8s.io,resources=gateways/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=gateway.networking.k8s.io,resources=gateways/finalizers,verbs=update
// +kubebuilder:rbac:groups=gateway.networking.k8s.io,resources=gatewayclasses;httproutes,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=namespaces,verbs=get;list;watch
// +kubebuilder:rbac:groups=events.k8s.io,resources=events,verbs=create;patch;update
func (r *Reconciler) Reconcile(
	ctx context.Context,
	req ctrl.Request,
) (result ctrl.Result, retErr error) {
	logger := log.FromContext(ctx).WithValues("gateway", req.NamespacedName)
	ctx = log.IntoContext(ctx, logger)
	logger.V(4).Info("Reconciling Gateway")

	scope, responsible, err := r.newGatewayScope(ctx, req)
	if err != nil || !responsible {
		return ctrl.Result{}, err
	}
	defer func() {
		if err := r.patchGateway(ctx, scope); err != nil {
			result = ctrl.Result{}
			retErr = errors.Join(retErr, scope.patchCause, err)
		}
	}()

	if !scope.gateway.DeletionTimestamp.IsZero() {
		return r.reconcileDelete(ctx, scope)
	}
	return r.reconcileNormal(ctx, scope)
}

func (r *Reconciler) reconcileDelete(ctx context.Context, scope *gatewayScope) (ctrl.Result, error) {
	result, err := r.cleanupGateway(ctx, scope)
	if err != nil || result.RequeueAfter > 0 {
		return result, err
	}
	log.FromContext(ctx).V(1).Info("Cleaned up OpenStack resources for Gateway")
	return ctrl.Result{}, nil
}

func (r *Reconciler) reconcileNormal(ctx context.Context, scope *gatewayScope) (ctrl.Result, error) {
	if scope.managed && controller.GatewayClassSupportsInstalledVersion(scope.gatewayClass) && controller.ValidateGatewayBinding(r.Config, scope.gateway) == nil {
		input, err := r.collectListenerInputs(ctx, scope.gateway)
		if err != nil {
			return ctrl.Result{}, err
		}
		evaluation := evaluateGatewayListeners(input)
		scope.listeners = &evaluation
	}
	decision := r.decideGatewayPhase(scope)
	switch decision.phase {
	case gatewayPhaseIgnore:
		return ctrl.Result{}, nil
	case gatewayPhaseCleanupUnmanaged:
		return r.reconcileUnmanagedGateway(ctx, scope)
	case gatewayPhaseUnsupportedVersion:
		return r.setGatewayUnsupportedVersion(ctx, scope)
	case gatewayPhaseInvalidBinding:
		r.setGatewayFailureReason(scope.gateway, gatewayv1.GatewayReasonInvalidParameters, decision.validation.Error())
		return ctrl.Result{}, nil
	case gatewayPhaseInvalidSpec:
		return r.reconcileRejectedGateway(ctx, scope, decision)
	case gatewayPhaseCheckpoint:
		return r.reconcileGatewayCheckpoint(ctx, scope, decision)
	case gatewayPhaseBind:
		return r.reconcileGatewayBinding(ctx, scope, decision)
	case gatewayPhaseEnsure:
		return r.reconcileGatewayGraph(ctx, scope, decision)
	default:
		return ctrl.Result{}, fmt.Errorf("unsupported Gateway reconciliation phase %d", decision.phase)
	}
}

func (r *Reconciler) reconcileUnmanagedGateway(ctx context.Context, scope *gatewayScope) (ctrl.Result, error) {
	result, err := r.cleanupGateway(ctx, scope)
	if err == nil && result.RequeueAfter == 0 {
		log.FromContext(ctx).V(1).Info("Cleaned up OpenStack resources for unmanaged Gateway")
	}
	return result, err
}

func (r *Reconciler) reconcileRejectedGateway(
	ctx context.Context,
	scope *gatewayScope,
	decision gatewayPhaseDecision,
) (ctrl.Result, error) {
	r.setGatewayFailure(scope.gateway, decision.validation)
	return r.cleanupGatewayAfterStatusCheckpoint(ctx, scope)
}

func (r *Reconciler) reconcileGatewayCheckpoint(
	ctx context.Context,
	scope *gatewayScope,
	decision gatewayPhaseDecision,
) (ctrl.Result, error) {
	message := "Gateway configuration changed and requires reconciliation"
	if err := r.setGatewayProgressing(ctx, scope.gateway, decision.listeners, message); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{Requeue: true}, nil
}

func (r *Reconciler) cleanupGatewayAfterStatusCheckpoint(
	ctx context.Context,
	scope *gatewayScope,
) (ctrl.Result, error) {
	if scope.statusChanged() {
		return ctrl.Result{Requeue: true}, nil
	}
	return r.cleanupGateway(ctx, scope)
}

func (r *Reconciler) reconcileGatewayBinding(
	ctx context.Context,
	scope *gatewayScope,
	decision gatewayPhaseDecision,
) (ctrl.Result, error) {
	if err := r.bindGateway(ctx, scope.gateway); err != nil {
		var invalid *classconfig.InvalidParametersError
		if errors.As(err, &invalid) {
			r.setGatewayFailureReason(scope.gateway, gatewayv1.GatewayReasonInvalidParameters, invalid.Error())
			return ctrl.Result{}, nil
		}

		if errors.Is(err, controller.ErrUnsupportedGatewayAPIVersion) {
			return r.setGatewayUnsupportedVersion(ctx, scope)
		}
		if _, classified := controller.ProviderFailurePolicyFor(err); classified {
			return r.handleGatewayProviderFailure(ctx, scope, decision.listeners, err)
		}
		return ctrl.Result{}, err
	}
	log.FromContext(ctx).V(1).Info("Added finalizer and OpenStack resource binding to Gateway")
	return ctrl.Result{Requeue: true}, nil
}

func (r *Reconciler) reconcileGatewayGraph(
	ctx context.Context,
	scope *gatewayScope,
	decision gatewayPhaseDecision,
) (ctrl.Result, error) {
	graphResult, err := r.ensureGateway(ctx, scope.gateway)
	if err != nil {
		if errors.Is(err, controller.ErrUnsupportedGatewayAPIVersion) {
			return r.setGatewayUnsupportedVersion(ctx, scope)
		}
		if errors.Is(err, errGatewayChanged) {
			return ctrl.Result{}, err
		}
		var componentError *cloud.GraphError
		if errors.As(err, &componentError) && componentError.Identity.RouteUID != "" {
			if policy, classified := controller.ProviderFailurePolicyFor(err); classified {
				return controller.ProviderFailureResult(policy, err, string(scope.gateway.UID))
			}
			return ctrl.Result{}, controller.SafeProviderReconcileError(controller.ProviderFailurePolicy{Message: "The HTTPRoute graph could not be reconciled"}, err)
		}
		return r.handleGatewayProviderFailure(ctx, scope, decision.listeners, err)
	}
	gatewayResult := graphResult.Gateway
	if err := gatewayResult.Outcome.Validate(); err != nil {
		return ctrl.Result{}, fmt.Errorf("validate Gateway component outcome: %w", err)
	}
	if gatewayResult.Outcome.State == cloud.OutcomeProgressing {
		message := controller.ProviderProgressMessage(gatewayResult.Outcome, "Octavia resources for the Gateway are still progressing")
		if err := r.setGatewayProgressing(ctx, scope.gateway, decision.listeners, message); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{RequeueAfter: controller.ProviderProgressRequeueAfter(gatewayResult.Outcome, scope.gateway.UID)}, nil
	}
	gatewayState := gatewayResult.State
	log.FromContext(ctx).V(1).Info("Ensured OpenStack resources for Gateway", "loadBalancerID", gatewayState.LoadBalancerID, "listeners", len(gatewayState.Listeners))
	if err := r.setGatewayProgrammed(ctx, scope.gateway, decision.listeners, gatewayState); err != nil {
		return ctrl.Result{}, err
	}
	if graphResult.Outcome.State == cloud.OutcomeProgressing {
		return ctrl.Result{RequeueAfter: controller.ProviderProgressRequeueAfter(graphResult.Outcome, scope.gateway.UID)}, nil
	}
	return ctrl.Result{RequeueAfter: controller.OpenStackResyncAfter(r.Config.OpenStackResyncInterval, scope.gateway.UID)}, nil
}

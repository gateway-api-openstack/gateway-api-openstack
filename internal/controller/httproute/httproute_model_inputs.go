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
	discoveryv1 "k8s.io/api/discovery/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"github.com/gateway-api-openstack/gateway-api-openstack/internal/cloud"
	"github.com/gateway-api-openstack/gateway-api-openstack/internal/controller/graph"
	"github.com/gateway-api-openstack/gateway-api-openstack/internal/controller/model"
)

// routeModelInputs keeps selection and lowering on the same request-local
// observation. The graph source supplies the complete current route inventory.
type routeModelInputs struct {
	input   model.Input
	logical model.Gateway
}

func collectRouteModelInputs(ctx context.Context, reader client.Reader, gateway *gatewayv1.Gateway, routes []gatewayv1.HTTPRoute) (*routeModelInputs, error) {
	input, err := graph.CollectBackendInputs(ctx, reader, gateway, routes)
	if err != nil {
		return nil, err
	}
	logical, err := model.Compile(input)
	if err != nil {
		return nil, fmt.Errorf("compile Gateway backend model: %w", err)
	}
	return &routeModelInputs{input: input, logical: logical}, nil
}

func (inputs *routeModelInputs) validate(ctx context.Context, reader client.Reader) error {
	current, err := graph.CollectBackendInputs(ctx, reader, inputs.input.Gateway, inputs.input.Routes)
	if err != nil {
		return err
	}
	// Re-list membership as well as revisions: a newly created Service, grant,
	// or EndpointSlice can invalidate the model just as an updated object can.
	if !equality.Semantic.DeepEqual(inputs.input, current) {
		return errHTTPRouteChanged
	}
	return nil
}

// resolvedReferences reports every declared backend, including references with
// no traffic share. The caller separately validates the forwarding backend.
func (inputs *routeModelInputs) resolvedReferences(uid types.UID) *metav1.Condition {
	for _, route := range inputs.logical.Routes {
		if route.Source.UID == uid {
			return inputs.routeReferences(route)
		}
	}
	return nil
}

func (inputs *routeModelInputs) routeReferences(route model.Route) *metav1.Condition {
	condition := resolvedRouteReferences()
	condition.ObservedGeneration = route.Source.Generation
	for _, rule := range route.Rules {
		for _, backend := range rule.Backends {
			diagnostic := backend.Diagnostic
			if diagnostic == nil {
				continue
			}
			// A terminating forwarding Service still resolves while programming
			// waits for deletion. Other references retain their own diagnostics.
			if backend.Weight > 0 && diagnostic.Reason == string(gatewayv1.RouteReasonBackendNotFound) {
				if service := inputs.service(backend.Service); service != nil && !service.DeletionTimestamp.IsZero() {
					continue
				}
			}
			condition.Status = metav1.ConditionFalse
			condition.Reason = diagnostic.Reason
			condition.Message = diagnostic.Message
			return condition
		}
	}
	return condition
}

// Waiting for a Service or its members does not change which references resolved.
func (inputs *routeModelInputs) backendError(identity cloud.Identity, err error) error {
	if pending, ok := err.(*routeBuildError); ok && pending.kind == routeErrorPending {
		pending.references = inputs.resolvedReferences(types.UID(identity.RouteUID))
	}
	return &cloud.GraphError{Identity: identity, Err: err}
}

func (inputs *routeModelInputs) service(key types.NamespacedName) *corev1.Service {
	for i := range inputs.input.Services {
		service := &inputs.input.Services[i]
		if client.ObjectKeyFromObject(service) == key {
			return service
		}
	}
	return nil
}

func (inputs *routeModelInputs) endpointSlices(key types.NamespacedName) []discoveryv1.EndpointSlice {
	var result []discoveryv1.EndpointSlice
	for _, slice := range inputs.input.EndpointSlices {
		if slice.Namespace == key.Namespace && slice.Labels[discoveryv1.LabelServiceName] == key.Name {
			result = append(result, slice)
		}
	}
	return result
}

// admittedRoutes restricts the observed inventory to the admitted set without
// changing the shared model. Lowering this set together preserves match order
// across Routes and rules. Admission remains the caller's responsibility.
func (inputs *routeModelInputs) admittedRoutes(routes []*gatewayv1.HTTPRoute) (model.Gateway, error) {
	admitted := make(map[types.UID]types.NamespacedName, len(routes))
	for _, route := range routes {
		if _, duplicate := admitted[route.UID]; duplicate {
			return model.Gateway{}, fmt.Errorf("duplicate admitted HTTPRoute UID %s", route.UID)
		}
		admitted[route.UID] = client.ObjectKeyFromObject(route)
	}
	contains := func(source model.Source) bool {
		key, found := admitted[source.UID]
		return found && key.Namespace == source.Namespace && key.Name == source.Name
	}
	logical := inputs.logical
	logical.Routes = nil
	for _, candidate := range inputs.logical.Routes {
		if contains(candidate.Source) {
			logical.Routes = append(logical.Routes, candidate)
		}
	}
	if len(logical.Routes) != len(admitted) {
		return model.Gateway{}, errHTTPRouteChanged
	}
	logical.Listeners = slices.Clone(logical.Listeners)
	for i := range logical.Listeners {
		listener := &logical.Listeners[i]
		listener.Rules = nil
		for _, rule := range inputs.logical.Listeners[i].Rules {
			if contains(rule.Route) {
				listener.Rules = append(listener.Rules, rule)
			}
		}
	}
	return logical, nil
}

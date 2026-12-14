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
	"slices"

	"sigs.k8s.io/controller-runtime/pkg/client"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"github.com/gateway-api-openstack/gateway-api-openstack/internal/controller/graph"
	"github.com/gateway-api-openstack/gateway-api-openstack/internal/controller/model"
)

func (r *Reconciler) observeParentAttachments(ctx context.Context, scope *httpRouteScope) error {
	logical, err := readRouteAttachmentModel(ctx, r.Client, scope.route, scope.parents[0].gateway)
	if err != nil {
		return err
	}
	if len(logical.Routes) == 0 {
		return nil
	}
	route := logical.Routes[0]
	scope.attachments = programmableRouteParents(route, logical.Listeners)
	// A rejected parent never needs a forwarding model, but its status still
	// reports whether the Route can refer to its Services.
	if !slices.ContainsFunc(scope.attachments, func(parent model.ParentAttachment) bool {
		return parent.State == model.AttachmentRejected && len(parent.Diagnostics) > 0 && parent.Diagnostics[0].Scope != model.ScopeRoute
	}) {
		return nil
	}
	input := model.Input{Routes: []gatewayv1.HTTPRoute{*scope.route}}
	if err := graph.CollectBackendReferences(ctx, r.Client, &input); err != nil {
		scope.rejectedParentReferenceError = err
		return nil
	}
	for i, rule := range scope.route.Spec.Rules {
		route.Rules[i].Backends = model.ResolveBackends(scope.route, rule, input)
	}
	inputs := routeModelInputs{input: input}
	scope.rejectedParentReferences = inputs.routeReferences(route)
	return nil
}

// readRouteAttachmentModel evaluates the Route's listeners and matches without
// reading its backends. Live graph collection later seals the complete inputs.
func readRouteAttachmentModel(ctx context.Context, reader client.Reader, route *gatewayv1.HTTPRoute, gateway *gatewayv1.Gateway) (model.Gateway, error) {
	input := model.Input{Gateway: gateway, Routes: []gatewayv1.HTTPRoute{*route}}
	if err := graph.CollectRouteNamespaces(ctx, reader, &input); err != nil {
		return model.Gateway{}, err
	}
	return model.Compile(input)
}

// The logical model includes terminated HTTPS. A parent accepted only by such
// a listener cannot reserve the HTTP graph or share a programmed parent status.
func programmableRouteParents(route model.Route, listeners []model.Listener) []model.ParentAttachment {
	parents := slices.Clone(route.Parents)
	eligible := make(map[gatewayv1.SectionName]bool, len(listeners))
	for _, listener := range listeners {
		eligible[listener.Name] = listener.CanProgramHTTP()
	}
	for i := range parents {
		parent := &parents[i]
		if parent.State != model.AttachmentAccepted {
			continue
		}
		diagnostic := model.Diagnostic{Condition: string(gatewayv1.RouteConditionAccepted), Reason: string(gatewayv1.RouteReasonUnsupportedValue), Message: "selected listeners do not support plain HTTP forwarding"}
		parent.State = model.AttachmentRejected
		for _, attachment := range parent.Listeners {
			if !eligible[attachment.Name] {
				continue
			}
			if attachment.State == model.AttachmentAccepted {
				parent.State = model.AttachmentAccepted
				break
			}
			if len(attachment.Diagnostics) != 0 && diagnostic.Reason != string(gatewayv1.RouteReasonNoMatchingListenerHostname) {
				diagnostic = attachment.Diagnostics[0]
			}
		}
		if parent.State == model.AttachmentRejected {
			parent.Diagnostics = []model.Diagnostic{diagnostic}
		}
	}
	return parents
}

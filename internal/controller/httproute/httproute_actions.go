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
	"net/http"
	"slices"

	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"github.com/gateway-api-openstack/gateway-api-openstack/internal/controller/model"
)

// compileRouteAction rejects actions that the current Amphora model cannot emit.
// Validate all filters before reporting the first unavailable cloud action.
func compileRouteAction(rule gatewayv1.HTTPRouteRule) error {
	_, diagnostics := model.CompileFilters(rule)
	for _, diagnostic := range diagnostics {
		if diagnostic.Scope == model.ScopeRoute {
			return newRouteBuildError(routeErrorUnsupported, "%s", diagnostic.Message)
		}
	}
	for _, diagnostic := range diagnostics {
		if diagnostic.Reason == string(gatewayv1.RouteReasonIncompatibleFilters) {
			return newRouteBuildError(routeErrorIncompatibleFilters, "%s", diagnostic.Message)
		}
	}
	if len(diagnostics) != 0 {
		return newRouteBuildError(routeErrorUnsupported, "%s", diagnostics[0].Message)
	}
	if len(rule.Filters) == 0 {
		if len(rule.BackendRefs) == 0 {
			return compileHTTPResponse(http.StatusInternalServerError)
		}
		return nil
	}
	for _, filter := range rule.Filters {
		switch filter.Type {
		case gatewayv1.HTTPRouteFilterRequestHeaderModifier:
			return compileRequestHeaderModifier(filter.RequestHeaderModifier)
		case gatewayv1.HTTPRouteFilterRequestRedirect:
			if err := compileRequestRedirect(filter.RequestRedirect); err != nil {
				return err
			}
		default:
			return newRouteBuildError(routeErrorUnsupported, "HTTPRoute filter %s is not supported", filter.Type)
		}
	}
	return nil
}

func compileRequestHeaderModifier(_ *gatewayv1.HTTPHeaderFilter) error {
	// TODO(octavia): Lower route-scoped header add, set, and remove operations
	// when a released Octavia API and Amphora implementation expose them.
	// Listener insert_headers cannot represent these operations.
	return newRouteBuildError(routeErrorUnsupported, "RequestHeaderModifier requires route-scoped header operations in Octavia")
}

func compileRequestRedirect(redirect *gatewayv1.HTTPRequestRedirectFilter) error {
	if redirect != nil && redirect.Hostname != nil {
		return nil
	}
	// TODO(octavia): Lower redirects that preserve the request hostname when
	// the public API supports dynamic redirects with the required semantics.
	return newRouteBuildError(routeErrorUnsupported, "RequestRedirect without hostname requires request-hostname preservation in Octavia")
}

func isRedirectRule(rule gatewayv1.HTTPRouteRule) bool {
	return slices.ContainsFunc(rule.Filters, func(filter gatewayv1.HTTPRouteFilter) bool {
		return filter.Type == gatewayv1.HTTPRouteFilterRequestRedirect
	})
}

func (r *Reconciler) validateRouteCapabilities(route *gatewayv1.HTTPRoute) error {
	if !r.Config.SupportsHTTPRedirects && slices.ContainsFunc(route.Spec.Rules, isRedirectRule) {
		return newRouteBuildError(routeErrorUnsupported, "fixed-hostname redirects require Octavia API version 2.9 or later")
	}
	return nil
}

func compileHTTPResponse(statusCode int) error {
	// TODO(octavia): Lower explicit 404 and 500 responses when the public API
	// provides fixed responses and an unmatched-route fallback. L7 REJECT
	// returns 403, and an empty pool returns 503, so neither is a substitute.
	return newRouteBuildError(routeErrorUnsupported, "HTTP %d responses require a fixed-response action in Octavia", statusCode)
}

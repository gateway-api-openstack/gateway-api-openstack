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

package model

import (
	"net/http"

	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
)

// ActionType identifies the logical outcome after a rule matches.
type ActionType string

const (
	// ActionForward selects a backend group using its declared weight.
	ActionForward ActionType = "Forward"
	// ActionRedirect applies the redirect retained in the rule's filters.
	ActionRedirect ActionType = "Redirect"
	// ActionResponse returns an HTTP response without forwarding the request.
	ActionResponse ActionType = "Response"
)

// Action records a logical outcome without claiming a data plane capability.
// The zero value means diagnostics prevent resolving the action.
type Action struct {
	Type ActionType
	// StatusCode is set only for ActionResponse. Redirects retain their status
	// and request-dependent replacements in the rule's filters.
	StatusCode int
}

func compileAction(rule Rule) (Action, *Diagnostic) {
	for _, filter := range rule.Filters {
		if filter.Type == gatewayv1.HTTPRouteFilterRequestRedirect {
			return Action{Type: ActionRedirect}, nil
		}
	}
	if len(rule.Backends) == 0 {
		return Action{Type: ActionResponse, StatusCode: http.StatusInternalServerError}, nil
	}
	var hasWeight, hasResolvedBackend bool
	for _, backend := range rule.Backends {
		if backend.Weight <= 0 {
			continue
		}
		hasWeight = true
		hasResolvedBackend = hasResolvedBackend || backend.State == BackendResolved
	}
	if !hasWeight {
		return Action{}, unsupported("backendRefs with only zero weights are not implemented", ScopeRule)
	}
	if !hasResolvedBackend {
		return Action{Type: ActionResponse, StatusCode: http.StatusInternalServerError}, nil
	}
	return Action{Type: ActionForward}, nil
}

// ResponseStatusCode returns the required response if this backend is selected.
// Selection preserves Weight: a zero-weight group receives no traffic, even if
// invalid. A resolved Service with no ready endpoints remains a forwarding
// target, whose availability response belongs to the data plane.
func (b BackendGroup) ResponseStatusCode() int {
	if b.State == BackendInvalid {
		return http.StatusInternalServerError
	}
	return 0
}

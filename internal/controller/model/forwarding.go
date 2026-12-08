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
	"cmp"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"github.com/gateway-api-openstack/gateway-api-openstack/internal/cloud"
)

// HTTPRouting contains the physical HTTP mapping before member selection.
// It does not establish bindings or authorize mutating the observed graph.
type HTTPRouting struct {
	Listeners []cloud.ListenerSpec
	Routes    []RouteMapping
}

// RouteMapping keeps every lowered rule within its exact source identity.
type RouteMapping struct {
	Source Source
	Rules  []RuleMapping
}

// RuleMapping connects physical matches to a Service group or a redirect.
// Member selection is performed separately using the Gateway's frozen mode.
type RuleMapping struct {
	Spec     cloud.RouteRuleSpec
	Backend  *BackendGroup
	redirect *Redirect
}

type forwardingRuleKey struct {
	route types.NamespacedName
	uid   types.UID
	rule  int
}

type forwardingRulePosition struct {
	route int
	rule  int
}

type forwardingMatchKey struct {
	forwardingRuleKey
	match int
}

// LowerHTTPRouting maps forwarding and fixed-hostname redirects without I/O.
// It rejects unsupported actions and invalid backend groups
// before returning any plan, rather than creating a hole in the routing order.
// The listener's unmatched response is not implemented by this limited mapping.
// Runtime admission remains responsible for the lifecycle behaviors that need
// response APIs not yet exposed by Octavia.
func LowerHTTPRouting(logical Gateway) (HTTPRouting, error) {
	if len(logical.Diagnostics) != 0 {
		return HTTPRouting{}, &logical.Diagnostics[0]
	}
	physical := make(map[cloud.ListenerKey][]RouteMatch)
	eligible := make(map[gatewayv1.SectionName]bool)
	for _, listener := range logical.Listeners {
		if len(listener.Diagnostics) != 0 || listener.Protocol != gatewayv1.HTTPProtocolType || listener.TLS != nil {
			continue
		}
		eligible[listener.Name] = true
		key := cloud.ListenerKey{Protocol: cloud.HTTPProtocol, Port: int(listener.Port)}
		physical[key] = append(physical[key], listener.Rules...)
	}

	if len(physical) == 0 {
		return HTTPRouting{}, unsupported("Gateway has no valid HTTP listeners", ScopeRoute)
	}
	result := HTTPRouting{}
	positions := make(map[forwardingRuleKey]forwardingRulePosition)
	for _, route := range logical.Routes {
		if !hasEligibleListener(route, eligible) {
			continue
		}
		if len(route.Diagnostics) != 0 {
			return HTTPRouting{}, fmt.Errorf("lower HTTPRoute %s/%s: %w", route.Source.Namespace, route.Source.Name, &route.Diagnostics[0])
		}
		forwarding := RouteMapping{Source: route.Source}
		for _, rule := range route.Rules {
			lowered, err := lowerHTTPRule(rule)
			if err != nil {
				return HTTPRouting{}, fmt.Errorf("lower HTTPRoute %s/%s rule %d: %w", route.Source.Namespace, route.Source.Name, rule.Index, err)
			}
			positions[ruleKey(route.Source, rule.Index)] = forwardingRulePosition{route: len(result.Routes), rule: len(forwarding.Rules)}
			forwarding.Rules = append(forwarding.Rules, lowered)
		}
		result.Routes = append(result.Routes, forwarding)
	}

	keys := make([]cloud.ListenerKey, 0, len(physical))
	for key := range physical {
		keys = append(keys, key)
	}
	slices.SortFunc(keys, func(a, b cloud.ListenerKey) int {
		return cmp.Or(cmp.Compare(a.Protocol, b.Protocol), cmp.Compare(a.Port, b.Port))
	})
	for _, key := range keys {
		result.Listeners = append(result.Listeners, cloud.ListenerSpec{Key: key})
		matches := physical[key]
		var hasForwarding, hasRedirect bool
		slices.SortFunc(matches, compareMatches)
		matches = slices.CompactFunc(matches, sameForwardingMatch)
		hostnames := forwardingHostnames(matches)
		for priority, match := range matches {
			rule := ruleKey(match.Route, match.RuleIndex)
			position, found := positions[rule]
			if !found {
				return HTTPRouting{}, fmt.Errorf("listener %s refers to an unlowered HTTPRoute rule", key)
			}
			hostIndex, _ := slices.BinarySearch(hostnames[forwardingMatchKey{forwardingRuleKey: rule, match: match.MatchIndex}], match.Hostname)
			lowered := cloud.RouteMatchSpec{
				Listener: key, MatchIndex: match.MatchIndex, HostIndex: hostIndex, Priority: priority,
				Hostname: match.Hostname, PathType: cloud.PathMatchType(match.Match.PathType), PathValue: match.Match.PathValue,
			}
			for _, header := range match.Match.Headers {
				lowered.Headers = append(lowered.Headers, cloud.HeaderMatch{Name: header.Name, Value: header.Value})
			}
			forwarding := &result.Routes[position.route].Rules[position.rule]
			if forwarding.redirect != nil {
				redirect, err := lowerFixedHostnameRedirect(forwarding.redirect, key)
				if err != nil {
					return HTTPRouting{}, err
				}
				lowered.Redirect = redirect
				hasRedirect = true
			} else {
				hasForwarding = true
			}
			if hasForwarding && hasRedirect {
				return HTTPRouting{}, unsupported("forwarding and redirect actions on one listener require ordered actions in Octavia", ScopeRoute)
			}
			if _, err := cloud.ExpandHTTPMatch(lowered); err != nil {
				return HTTPRouting{}, unsupported(err.Error(), ScopeRule)
			}
			forwarding.Spec.Matches = append(forwarding.Spec.Matches, lowered)
		}
	}
	return result, nil
}

func lowerHTTPRule(rule Rule) (RuleMapping, error) {
	if len(rule.Diagnostics) != 0 {
		return RuleMapping{}, &rule.Diagnostics[0]
	}
	result := RuleMapping{Spec: cloud.RouteRuleSpec{Index: rule.Index}}
	if rule.Action.Type == ActionRedirect {
		if len(rule.Filters) != 1 || rule.Filters[0].Type != gatewayv1.HTTPRouteFilterRequestRedirect || rule.Filters[0].Redirect == nil || len(rule.Backends) != 0 {
			return RuleMapping{}, unsupported("redirect rules require one redirect filter and no backends", ScopeRule)
		}
		result.redirect = rule.Filters[0].Redirect
		return result, nil
	}
	backend, err := forwardingBackend(rule)
	if err != nil {
		return RuleMapping{}, err
	}
	result.Backend = &backend
	return result, nil
}

// lowerFixedHostnameRedirect preserves the path and query through Octavia's
// redirect prefix. Omitted scheme and port come from the accepting listener,
// never the request Host header or the controller's management endpoint.
func lowerFixedHostnameRedirect(redirect *Redirect, listener cloud.ListenerKey) (*cloud.HTTPRedirect, error) {
	if redirect == nil || redirect.Hostname == nil {
		return nil, unsupported("RequestRedirect without hostname requires request-hostname preservation in Octavia", ScopeRule)
	}
	if redirect.Scheme != nil || redirect.Port != nil || redirect.Path != nil {
		return nil, unsupported("redirect scheme, port, and path replacement are outside the Core HTTP profile", ScopeRule)
	}
	if listener.Protocol != cloud.HTTPProtocol || listener.Port < 1 || listener.Port > 65535 {
		return nil, unsupported("fixed-hostname redirects require a valid HTTP listener", ScopeRule)
	}
	hostname := strings.ToLower(string(*redirect.Hostname))
	if len(validation.IsDNS1123Subdomain(hostname)) != 0 || net.ParseIP(hostname) != nil {
		return nil, unsupported("redirect hostname must be a precise DNS hostname", ScopeRule)
	}
	if redirect.StatusCode != http.StatusMovedPermanently && redirect.StatusCode != http.StatusFound {
		return nil, unsupported("redirect status code is outside the Core HTTP profile", ScopeRule)
	}
	if listener.Port != 80 {
		hostname = net.JoinHostPort(hostname, strconv.Itoa(listener.Port))
	}
	prefix := (&url.URL{Scheme: "http", Host: hostname}).String()
	result := &cloud.HTTPRedirect{Prefix: prefix, StatusCode: redirect.StatusCode}
	if err := result.Validate(); err != nil {
		return nil, unsupported(err.Error(), ScopeRule)
	}
	return result, nil
}

func ruleKey(source Source, rule int) forwardingRuleKey {
	return forwardingRuleKey{route: types.NamespacedName{Namespace: source.Namespace, Name: source.Name}, uid: source.UID, rule: rule}
}

func hasEligibleListener(route Route, eligible map[gatewayv1.SectionName]bool) bool {
	for _, parent := range route.Parents {
		for _, listener := range parent.Listeners {
			if listener.State == AttachmentAccepted && eligible[listener.Name] {
				return true
			}
		}
	}
	return false
}

func forwardingBackend(rule Rule) (BackendGroup, error) {
	if len(rule.Diagnostics) != 0 {
		return BackendGroup{}, &rule.Diagnostics[0]
	}
	if len(rule.Filters) != 0 {
		return BackendGroup{}, unsupported("HTTP filters require an implemented Octavia action mapping", ScopeRule)
	}
	var selected *BackendGroup
	for i := range rule.Backends {
		backend := &rule.Backends[i]
		if backend.Weight == 0 {
			continue
		}
		if selected != nil || backend.Weight < 0 {
			return BackendGroup{}, unsupported("forwarding requires exactly one backend with positive weight", ScopeRule)
		}
		if backend.Diagnostic != nil {
			return BackendGroup{}, backend.Diagnostic
		}
		selected = backend
	}
	switch rule.Action.Type {
	case ActionForward:
	case ActionResponse:
		return BackendGroup{}, unsupported(fmt.Sprintf("HTTP %d responses require an ordered response action in Octavia", rule.Action.StatusCode), ScopeRule)
	default:
		return BackendGroup{}, unsupported("HTTP rule has no implemented forwarding action", ScopeRule)
	}
	if selected == nil {
		return BackendGroup{}, unsupported("forwarding requires one backend with positive weight", ScopeRule)
	}
	backend := *selected
	if backend.Authorization != BackendAuthorizationAllowed || backend.State != BackendResolved || backend.Port == nil {
		return BackendGroup{}, unsupported("forwarding requires an authorized and resolved Service port", ScopeRule)
	}
	return backend, nil
}

func sameForwardingMatch(a, b RouteMatch) bool {
	return ruleKey(a.Route, a.RuleIndex) == ruleKey(b.Route, b.RuleIndex) && a.MatchIndex == b.MatchIndex && a.Hostname == b.Hostname
}

func forwardingHostnames(matches []RouteMatch) map[forwardingMatchKey][]string {
	hostnames := make(map[forwardingMatchKey][]string)
	for _, match := range matches {
		key := forwardingMatchKey{forwardingRuleKey: ruleKey(match.Route, match.RuleIndex), match: match.MatchIndex}
		hostnames[key] = append(hostnames[key], match.Hostname)
	}
	for key, names := range hostnames {
		slices.Sort(names)
		hostnames[key] = slices.Compact(names)
	}
	return hostnames
}

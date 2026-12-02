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

package graph

import (
	"errors"
	"fmt"
	"net/netip"
	"sort"
	"strings"

	"github.com/gateway-api-openstack/gateway-api-openstack/internal/cloud"
	"github.com/gophercloud/gophercloud/v2/openstack/loadbalancer/v2/l7policies"
)

type desiredPolicy struct {
	role        string
	key         cloud.ResourceKey
	match       *cloud.RouteMatchSpec
	position    int32
	compareType l7policies.CompareType
	path        string
}

type desiredRule struct {
	role        string
	key         cloud.ResourceKey
	header      string
	ruleType    l7policies.RuleType
	compareType l7policies.CompareType
	value       string
}

type desiredRoute struct {
	identity      Identity
	spec          cloud.RouteSpec
	rule          cloud.RouteRuleSpec
	members       []cloud.Member
	healthMonitor cloud.HealthMonitorConfig
	policies      []desiredPolicy
}

func (p *Provider) buildDesiredRule(spec cloud.RouteSpec, rule cloud.RouteRuleSpec) (desiredRoute, error) {
	identity, err := p.identity(spec.Identity)
	if err != nil {
		return desiredRoute{}, err
	}
	invalid := func(err error) (desiredRoute, error) {
		return desiredRoute{}, cloud.NewProviderError(cloud.ErrorCategoryTerminalValidation, err)
	}
	if rule.Index < 0 {
		return invalid(errors.New("route rule index must not be negative"))
	}
	policies, err := policiesFor(rule)
	if err != nil {
		return invalid(err)
	}
	if rule.Matches[0].Redirect != nil {
		if !p.redirectsSupported {
			return invalid(errors.New("HTTP redirects require Octavia API version 2.9 or newer"))
		}
		if len(rule.Members) != 0 {
			return invalid(errors.New("redirect rules must not contain backend members"))
		}
		return desiredRoute{identity: identity, spec: spec, rule: rule, policies: policies}, nil
	}
	for _, role := range []string{rolePool, roleMember, roleMonitor} {
		if _, err := identity.ChildTags(role, cloud.ResourceKey{Kind: cloud.ResourceRule, RuleIndex: rule.Index}); err != nil {
			return invalid(err)
		}
	}
	switch spec.MemberMode {
	case "", cloud.MemberModeNodePort:
		spec.MemberMode = cloud.MemberModeNodePort
	case cloud.MemberModeEndpoint:
		if len(spec.BackendSecurityGroupIDs) != 0 {
			return invalid(errors.New("endpoint members require unmanaged backend security"))
		}
	default:
		return invalid(fmt.Errorf("unsupported member mode %q", spec.MemberMode))
	}
	if len(rule.Members) == 0 && spec.MemberMode != cloud.MemberModeEndpoint {
		return invalid(errors.New("at least one ready backend member is required"))
	}
	if strings.TrimSpace(spec.MemberSubnetID) == "" {
		return invalid(errors.New("member subnet ID must not be empty"))
	}

	membersByKey := make(map[string]cloud.Member, len(rule.Members))
	for _, member := range rule.Members {
		if member.Port < 1 || member.Port > 65535 {
			return invalid(fmt.Errorf("member %s has invalid port %d", member.Address, member.Port))
		}
		address, err := netip.ParseAddr(member.Address)
		if err != nil {
			return invalid(fmt.Errorf("member address %q is not a valid IP address: %w", member.Address, err))
		}
		if spec.MemberMode == cloud.MemberModeEndpoint {
			if !address.Is4() || !address.IsGlobalUnicast() || address.IsLoopback() || address.IsLinkLocalUnicast() {
				return invalid(errors.New("endpoint members require unicast IPv4 destinations"))
			}
			if member.ProviderID != "" {
				return invalid(errors.New("endpoint members must not identify a worker provider instance"))
			}
		} else if member.Draining {
			return invalid(errors.New("draining members require endpoint mode"))
		}
		member.Address = address.String()
		key := memberKey(member.Address, member.Port)
		if existing, duplicate := membersByKey[key]; duplicate && (existing.ProviderID != member.ProviderID || existing.Draining != member.Draining) {
			return invalid(errors.New("members with the same address and port must have consistent state"))
		}
		membersByKey[key] = member
	}
	keys := make([]string, 0, len(membersByKey))
	for key := range membersByKey {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	members := make([]cloud.Member, 0, len(keys))
	for _, key := range keys {
		members = append(members, membersByKey[key])
	}

	monitor := spec.HealthMonitor
	if !strings.HasPrefix(monitor.Path, "/") {
		return invalid(fmt.Errorf("health check path %q must start with /", monitor.Path))
	}
	if monitor.Delay < 1 || monitor.Timeout < 1 || monitor.Timeout >= monitor.Delay ||
		monitor.MaxRetries < 1 || monitor.MaxRetries > 10 || monitor.MaxRetriesDown < 1 || monitor.MaxRetriesDown > 10 {
		return invalid(errors.New("health monitor requires positive intervals, timeout below delay, and retry counts within 1-10"))
	}
	return desiredRoute{
		identity:      identity,
		spec:          spec,
		rule:          rule,
		members:       members,
		healthMonitor: monitor,
		policies:      policies,
	}, nil
}

// policiesFor expands each alternative only after the complete listener order
// has been calculated by the controller. Key ordinals are independent of values.
func policiesFor(rule cloud.RouteRuleSpec) ([]desiredPolicy, error) {
	if len(rule.Matches) == 0 {
		return nil, errors.New("route rule requires at least one match")
	}
	var policies []desiredPolicy
	keys := make(map[cloud.ResourceKey]struct{})
	for _, match := range rule.Matches {
		if (match.Redirect != nil) != (rule.Matches[0].Redirect != nil) {
			return nil, errors.New("route rule must use one action type across its matches")
		}
		if match.Redirect != nil {
			if err := match.Redirect.Validate(); err != nil {
				return nil, err
			}
		}
		variants, err := cloud.ExpandHTTPMatch(match)
		if err != nil {
			return nil, err
		}
		for _, variant := range variants {
			key := cloud.ResourceKey{Kind: cloud.ResourcePolicy, Listener: match.Listener, RuleIndex: rule.Index,
				MatchIndex: match.MatchIndex, HostIndex: match.HostIndex, Variant: variant.Variant}
			policy := desiredPolicy{role: rolePolicyExact, key: key, match: &match,
				compareType: l7policies.CompareTypeEqual, path: variant.PathValue}
			if variant.PathType == cloud.PathMatchPrefix {
				policy.role = rolePolicyPrefix
				policy.compareType = l7policies.CompareTypeStartWith
			}
			if _, exists := keys[policy.key]; exists {
				return nil, errors.New("duplicate policy child key")
			}
			keys[policy.key] = struct{}{}
			policies = append(policies, policy)
		}
	}
	return policies, nil
}

func rulesFor(policy desiredPolicy) []desiredRule {
	variant := cloud.HTTPMatchVariant{Variant: policy.key.Variant, PathType: cloud.PathMatchExact, PathValue: policy.path}
	if policy.compareType == l7policies.CompareTypeStartWith {
		variant.PathType = cloud.PathMatchPrefix
	}
	predicates := cloud.HTTPMatchPredicates(*policy.match, variant)
	rules := make([]desiredRule, 0, len(predicates))
	for _, predicate := range predicates {
		key := policy.key
		key.Kind = cloud.ResourcePredicate
		key.Predicate = predicate.Slot
		role := roleRulePath
		switch predicate.Type {
		case cloud.HTTPPredicateHostname:
			role = roleRuleHost
		case cloud.HTTPPredicateHeader:
			role = roleRuleHeader
		}
		rules = append(rules, desiredRule{role: role, key: key, ruleType: l7policies.RuleType(predicate.Type),
			compareType: l7policies.CompareType(predicate.Comparison), header: predicate.HeaderName, value: predicate.Value})
	}
	return rules
}

func memberKey(address string, port int) string {
	parsed, err := netip.ParseAddr(address)
	if err != nil || port < 1 || port > 65535 {
		return fmt.Sprintf("%s:%d", address, port)
	}
	return netip.AddrPortFrom(parsed, uint16(port)).String()
}

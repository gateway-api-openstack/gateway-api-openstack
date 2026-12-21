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

package openstacktest

import (
	"testing"

	"github.com/gateway-api-openstack/gateway-api-openstack/internal/cloud"
	openstackidentity "github.com/gateway-api-openstack/gateway-api-openstack/internal/cloud/openstack/identity"
)

// Identity returns a fresh Gateway and Route identity for OpenStack fixtures.
func Identity(t *testing.T) openstackidentity.Identity {
	t.Helper()
	identity, err := openstackidentity.NewIdentity(cloud.Identity{
		OpenStackProjectID: "project-a",
		ClusterID:          "test-cluster",
		Controller:         "example.com/openstack-gateway-controller",
		GatewayNamespace:   "gateway-system",
		GatewayName:        "example-gateway",
		GatewayUID:         "gateway-uid",
		RouteNamespace:     "application",
		RouteName:          "example-route",
		RouteUID:           "route-uid",
	})
	if err != nil {
		t.Fatalf("NewIdentity() error = %v", err)
	}
	return identity
}

// LoadBalancerTags returns the ownership tags for the fixture load balancer.
func LoadBalancerTags(t *testing.T, identity openstackidentity.Identity) []string {
	t.Helper()
	tags, err := identity.GatewayTags(openstackidentity.RoleLoadBalancer)
	if err != nil {
		t.Fatalf("build load balancer tags: %v", err)
	}
	return tags
}

// ChildTags returns the tags for a keyed resource in the fixture.
func ChildTags(t *testing.T, identity openstackidentity.Identity, role string) []string {
	t.Helper()
	tags, err := identity.ChildTags(role, ChildKey(role))
	if err != nil {
		t.Fatalf("ChildTags(%q) error = %v", role, err)
	}
	return tags
}

// ChildKey returns the fixture key for a resource on its HTTP listener.
func ChildKey(role string) cloud.ResourceKey {
	listener := cloud.ListenerKey{Protocol: cloud.HTTPProtocol, Port: 80}
	key := cloud.ResourceKey{Kind: cloud.ResourcePredicate, Listener: listener, Variant: "exact"}
	switch role {
	case openstackidentity.RoleListener:
		return cloud.ResourceKey{Kind: cloud.ResourceListener, Listener: listener}
	case openstackidentity.RolePolicyExact:
		return cloud.ResourceKey{Kind: cloud.ResourcePolicy, Listener: listener, Variant: "exact"}
	case openstackidentity.RolePolicyPrefix:
		return cloud.ResourceKey{Kind: cloud.ResourcePolicy, Listener: listener, Variant: "prefix"}
	case openstackidentity.RoleRulePath:
		key.Predicate = "path"
	case openstackidentity.RoleRuleHost:
		key.Predicate = "host"
	case openstackidentity.RoleRuleHeader:
		key.Predicate = "header-0"
	default:
		return cloud.ResourceKey{Kind: cloud.ResourceRule}
	}
	return key
}

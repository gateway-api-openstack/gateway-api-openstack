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

package inventory

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/gateway-api-openstack/gateway-api-openstack/internal/audit"
	"github.com/gateway-api-openstack/gateway-api-openstack/internal/cloud/openstack/internal/openstacktest"
	"github.com/gophercloud/gophercloud/v2/openstack/loadbalancer/v2/l7policies"
)

func TestScanClassifiesPolicyActionsWithoutAssumingAPool(t *testing.T) {
	for _, test := range []struct {
		name      string
		action    string
		configure func(*auditScanFixture)
		want      audit.Disposition
		reason    string
	}{
		{
			name: "pool-free rejection", action: string(l7policies.ActionReject),
			want: audit.DispositionMatched, reason: auditReasonExactBinding,
		},
		{
			name: "pool-free prefix redirect", action: string(l7policies.ActionRedirectPrefix),
			want: audit.DispositionMatched, reason: auditReasonExactBinding,
		},
		{
			name: "forwarding without its required pool", action: string(l7policies.ActionRedirectToPool),
			want: audit.DispositionUnresolved, reason: auditReasonMissingBackendPool,
		},
		{
			name: "missing action", want: audit.DispositionUnresolved, reason: auditReasonUnverifiedPolicyAction,
		},
		{
			name: "unknown action", action: "private-provider-action",
			want: audit.DispositionUnresolved, reason: auditReasonUnverifiedPolicyAction,
		},
		{
			name: "redirect outside the audit model", action: string(l7policies.ActionRedirectToURL),
			want: audit.DispositionUnresolved, reason: auditReasonUnverifiedPolicyAction,
		},
		{
			name: "rejection with an unobserved pool", action: string(l7policies.ActionReject),
			configure: func(f *auditScanFixture) { f.policies[0]["redirect_pool_id"] = "missing-pool" },
			want:      audit.DispositionUnresolved, reason: auditReasonMissingBackendPool,
		},
		{
			name: "rejection with a foreign parent", action: string(l7policies.ActionReject),
			configure: func(f *auditScanFixture) {
				f.listeners[0]["tags"] = replaceAuditTag(f.listeners[0]["tags"].([]string), "uid", encode("other-gateway"))
			},
			want: audit.DispositionOwnershipConflict, reason: auditReasonParentMismatch,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			identity := openstacktest.Identity(t)
			fixture := newAuditScanFixture(t, identity)
			fixture.paginate = true
			fixture.pools, fixture.members, fixture.monitors = nil, nil, nil
			delete(fixture.policies[0], "redirect_pool_id")
			if test.action == "" {
				delete(fixture.policies[0], "action")
			} else {
				fixture.policies[0]["action"] = test.action
			}
			if test.configure != nil {
				test.configure(fixture)
			}
			inventory, err := fixture.provider().Scan(t.Context(), auditTestScope(identity.Value()), auditTestRecords(identity.Value()))
			if err != nil {
				t.Fatal(err)
			}
			policy := auditFindingByID(t, inventory.Resources, "policy-1")
			if policy.Disposition != test.want || policy.Reason != test.reason {
				t.Fatalf("policy finding = %#v, want %s/%s", policy, test.want, test.reason)
			}
			rule := auditFindingByID(t, inventory.Resources, "rule-1")
			if rule.Disposition != test.want {
				t.Fatalf("predicate ignored its parent's finding: %#v", rule)
			}
			for _, request := range fixture.recordedRequests() {
				if request.method != http.MethodGet {
					t.Fatalf("audit mutated %s", request.path)
				}
			}
			encoded, err := json.Marshal(inventory)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(encoded), "private-provider-action") {
				t.Fatal("audit published an unknown provider action")
			}
		})
	}
}

func TestScanValidatesPoolLinksOnRejectionPolicies(t *testing.T) {
	for _, foreign := range []bool{false, true} {
		identity := openstacktest.Identity(t)
		fixture := newAuditScanFixture(t, identity)
		fixture.policies[0]["action"] = string(l7policies.ActionReject)
		if foreign {
			fixture.pools[0]["tags"] = replaceAuditTag(fixture.pools[0]["tags"].([]string), "route-uid", encode("other-route"))
		}
		inventory, err := fixture.provider().Scan(t.Context(), auditTestScope(identity.Value()), auditTestRecords(identity.Value()))
		if err != nil {
			t.Fatal(err)
		}
		policy := auditFindingByID(t, inventory.Resources, "policy-1")
		if foreign {
			if policy.Disposition != audit.DispositionOwnershipConflict || policy.Reason != auditReasonParentMismatch {
				t.Fatalf("foreign redirect pool was ignored: %#v", policy)
			}
		} else if policy.Disposition != audit.DispositionMatched {
			t.Fatalf("valid pool ownership was rejected because of the action: %#v", policy)
		}
	}
}

func TestAuditDetectsPolicyActionChangesDuringObservation(t *testing.T) {
	identity := openstacktest.Identity(t)
	candidate := auditCandidate{
		service: auditServiceOctavia, resourceType: auditTypeL7Policy,
		id: "policy-1", projectID: identity.Value().OpenStackProjectID,
		tags: openstacktest.ChildTags(t, identity, rolePolicyExact), policyAction: string(l7policies.ActionReject),
		reportedParents: singletonStringSet("listener-1"), observedParents: singletonStringSet("listener-1"),
	}
	candidates := auditCandidateSet{}
	candidates.add(candidate)
	candidate.policyAction = string(l7policies.ActionRedirectToPool)
	candidates.add(candidate)
	findings := classifyAuditCandidates(candidates, nil, auditTestScopeTags(identity.Value()), identity.Value().OpenStackProjectID)
	policy := auditFindingByID(t, findings, candidate.id)
	if policy.Disposition != audit.DispositionUnresolved || policy.Reason != auditReasonObservationChanged {
		t.Fatalf("changed action passed a stale ownership assessment: %#v", policy)
	}
}

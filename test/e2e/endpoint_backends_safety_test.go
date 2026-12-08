//go:build e2e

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

package e2e

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/gateway-api-openstack/gateway-api-openstack/internal/audit"
	"github.com/gateway-api-openstack/gateway-api-openstack/internal/cloud/openstack"
	"github.com/gophercloud/gophercloud/v2"
	"github.com/gophercloud/gophercloud/v2/openstack/loadbalancer/v2/pools"
)

func TestAuditedEndpointMemberSelection(t *testing.T) {
	for _, test := range []struct {
		name      string
		change    func([]audit.ResourceFinding, []pools.Member)
		wantError bool
	}{
		{name: "select by endpoint address"},
		{name: "pool omitted by member response", change: func(_ []audit.ResourceFinding, members []pools.Member) { members[0].PoolID = "" }},
		{name: "foreign audit finding", change: func(resources []audit.ResourceFinding, _ []pools.Member) {
			resources[0].Disposition = audit.DispositionOwnershipConflict
		}, wantError: true},
		{name: "missing pool identity", change: func(resources []audit.ResourceFinding, _ []pools.Member) { resources[0].ParentID = "" }, wantError: true},
		{name: "foreign project", change: func(_ []audit.ResourceFinding, members []pools.Member) { members[0].ProjectID = "foreign" }, wantError: true},
		{name: "different resource", change: func(_ []audit.ResourceFinding, members []pools.Member) { members[0].ID = "replacement" }, wantError: true},
		{name: "different pool", change: func(_ []audit.ResourceFinding, members []pools.Member) { members[0].PoolID = "foreign" }, wantError: true},
		{name: "wrong port", change: func(_ []audit.ResourceFinding, members []pools.Member) { members[0].ProtocolPort++ }, wantError: true},
		{name: "missing endpoint", change: func(_ []audit.ResourceFinding, members []pools.Member) { members[0].Address = "192.0.2.30" }, wantError: true},
		{name: "duplicate endpoint", change: func(_ []audit.ResourceFinding, members []pools.Member) { members[1].Address = members[0].Address }, wantError: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			first := endpointMemberTestObservation()
			second := first.member
			second.ID, second.Address = "member-b", "192.0.2.20"
			members := []pools.Member{first.member, second}
			resources := []audit.ResourceFinding{
				{Service: "Octavia", Type: "Member", ID: first.member.ID, ParentID: first.poolID, Disposition: audit.DispositionMatched},
				{Service: "Octavia", Type: "Member", ID: second.ID, ParentID: first.poolID, Disposition: audit.DispositionMatched},
			}
			if test.change != nil {
				test.change(resources, members)
			}
			requests := 0
			suite := endpointMemberTestSuite(t, http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				requests++
				for i, resource := range resources {
					if request.URL.Path == "/lbaas/pools/"+resource.ParentID+"/members/"+resource.ID {
						if resource.Disposition != audit.DispositionMatched || resource.ParentID == "" {
							t.Error("read a member without its matched audit identity")
						}
						_ = json.NewEncoder(writer).Encode(map[string]any{"member": members[i]})
						return
					}
				}
				t.Errorf("read outside the audited member scope: %s", request.URL.Path)
				writer.WriteHeader(http.StatusNotFound)
			}))
			observed, err := suite.readEndpointMember(t.Context(), audit.Report{Resources: resources}, first.member.Address)
			if (err != nil) != test.wantError {
				t.Fatalf("readEndpointMember() error = %v, want error %v", err, test.wantError)
			}
			if err == nil && (observed.member.ID != first.member.ID || observed.poolID != first.poolID || requests != 2) {
				t.Fatalf("did not select the expected audited endpoint: %#v, requests %d", observed, requests)
			}
		})
	}
}

func TestEndpointMemberWeightWaitsForActiveAndHealthyConfiguration(t *testing.T) {
	for _, test := range []struct {
		name                 string
		weight, observations int
	}{
		{name: "draining", weight: 0, observations: 3},
		{name: "restored", weight: 1, observations: 4},
	} {
		t.Run(test.name, func(t *testing.T) {
			weight := test.weight
			baseline := endpointMemberTestObservation()
			requests := 0
			suite := endpointMemberTestSuite(t, http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				requests++
				member := baseline.member
				switch requests {
				case 1:
					member.Weight = 1 - weight
				case 2:
					member.Weight, member.ProvisioningStatus = weight, "PENDING_UPDATE"
				case 3:
					member.Weight, member.OperatingStatus = weight, "OFFLINE"
				default:
					member.Weight = weight
				}
				if weight == 0 {
					member.OperatingStatus = "DRAINING"
				}
				_ = json.NewEncoder(writer).Encode(map[string]any{"member": member})
			}))
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			if err := suite.waitEndpointMemberWeight(ctx, baseline, weight); err != nil || requests != test.observations {
				t.Fatalf("waitEndpointMemberWeight() = %v, requests %d; want %d observations before the member is ready", err, requests, test.observations)
			}
		})
	}
}

func TestEndpointMemberWeightRejectsIdentityChanges(t *testing.T) {
	for _, test := range []struct {
		name   string
		change func(*pools.Member)
	}{
		{"member", func(m *pools.Member) { m.ID = "replacement" }},
		{"project", func(m *pools.Member) { m.ProjectID = "foreign" }},
		{"pool", func(m *pools.Member) { m.PoolID = "foreign" }},
		{"address", func(m *pools.Member) { m.Address = "192.0.2.99" }},
		{"port", func(m *pools.Member) { m.ProtocolPort++ }},
		{"subnet", func(m *pools.Member) { m.SubnetID = "foreign" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			baseline := endpointMemberTestObservation()
			requests := 0
			suite := endpointMemberTestSuite(t, http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				requests++
				member := baseline.member
				member.Weight = 0
				test.change(&member)
				_ = json.NewEncoder(writer).Encode(map[string]any{"member": member})
			}))
			err := suite.waitEndpointMemberWeight(t.Context(), baseline, 0)
			if err == nil || !strings.Contains(err.Error(), "identity changed") || requests != 1 {
				t.Fatalf("identity change was not rejected immediately: %v, requests %d", err, requests)
			}
		})
	}
}

func TestEndpointMemberWeightRequiresAnEnabledMember(t *testing.T) {
	baseline := endpointMemberTestObservation()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	suite := endpointMemberTestSuite(t, http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		member := baseline.member
		member.Weight, member.AdminStateUp = 0, false
		_ = json.NewEncoder(writer).Encode(map[string]any{"member": member})
		cancel()
	}))
	if err := suite.waitEndpointMemberWeight(ctx, baseline, 0); err == nil {
		t.Fatal("disabled member was accepted as draining")
	}
}

func TestEndpointMemberReadFailureStopsObservation(t *testing.T) {
	requests := 0
	suite := endpointMemberTestSuite(t, http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests++
		writer.WriteHeader(http.StatusServiceUnavailable)
	}))
	if err := suite.waitEndpointMemberWeight(t.Context(), endpointMemberTestObservation(), 0); err == nil || requests != 1 {
		t.Fatalf("API failure was hidden or retried: %v, requests %d", err, requests)
	}
}

func endpointMemberTestObservation() endpointMemberObservation {
	return endpointMemberObservation{poolID: "pool-a", member: pools.Member{
		ID: "member-a", ProjectID: "project-a", PoolID: "pool-a", Address: "192.0.2.10", ProtocolPort: backendPort,
		SubnetID: "member-subnet", Weight: 1, AdminStateUp: true, ProvisioningStatus: "ACTIVE", OperatingStatus: "ONLINE",
	}}
}

func endpointMemberTestSuite(t *testing.T, handler http.Handler) *openStackSuite {
	t.Helper()
	readOnly := http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodGet {
			t.Fatalf("unexpected mutation: %s", request.Method)
		}
		if _, present := request.Context().Deadline(); !present {
			t.Error("member observation has no deadline")
		}
		writer.Header().Set("Content-Type", "application/json")
		handler.ServeHTTP(writer, request)
	})
	service := &gophercloud.ServiceClient{ProviderClient: &gophercloud.ProviderClient{HTTPClient: http.Client{Transport: networkTestTransport{readOnly}}}, Endpoint: "http://octavia.test/"}
	config := reportTestConfig(projectModeShared)
	config.Project.ExpectedProjectID, config.PollInterval = "project-a", time.Millisecond
	return &openStackSuite{config: config, cloudClients: &openstack.ServiceClients{LoadBalancer: service, ProjectID: "project-a"}}
}

func TestReplacementEndpointRequiresNewUIDAndAddress(t *testing.T) {
	endpoint := func(uid types.UID, addr string) discoveryv1.Endpoint {
		return discoveryv1.Endpoint{TargetRef: &corev1.ObjectReference{UID: uid}, Addresses: []string{addr}}
	}
	old, survivor := endpoint("old", "10.0.0.10"), endpoint("survivor", "10.0.0.11")
	newPod := endpoint("new", "10.0.0.12")
	before := []discoveryv1.Endpoint{old, survivor}
	for _, tc := range []struct {
		name      string
		after     []discoveryv1.Endpoint
		want      types.UID
		wantError bool
	}{
		{"replaced", []discoveryv1.Endpoint{survivor, newPod}, "new", false},
		{"not replaced yet", before, "", false},
		{"recycled IP", []discoveryv1.Endpoint{survivor, endpoint("new", old.Addresses[0])}, "", true},
		{"both addresses changed", []discoveryv1.Endpoint{newPod, endpoint("other", "10.0.0.13")}, "", true},
		{"survivor IP changed", []discoveryv1.Endpoint{newPod, endpoint("survivor", "10.0.0.13")}, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			replacement, err := replacementEndpoint(before, tc.after, old)
			if (err != nil) != tc.wantError || (replacement != nil) != (tc.want != "") || replacement != nil && replacement.TargetRef.UID != tc.want {
				t.Fatalf("replacement = %v, err = %v", replacement, err)
			}
		})
	}
}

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

package lbfaults

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sync"

	"github.com/gophercloud/gophercloud/v2"
	"github.com/gophercloud/gophercloud/v2/openstack/networking/v2/extensions/layer3/floatingips"

	"github.com/gateway-api-openstack/gateway-api-openstack/internal/cloud/openstack/identity"
)

// FIPQuota returns Neutron OverQuota for one Gateway until the operator releases its VIP.
type FIPQuota struct {
	*fixture
	mu        sync.Mutex
	blocked   fipTarget
	forwarded bool
}

type fipTarget struct {
	GatewayUID        string `json:"gatewayUID"`
	PortID            string `json:"portID"`
	FixedIP           string `json:"fixedIP"`
	ExternalNetworkID string `json:"externalNetworkID"`
}

// OpenFIPQuota opens a fresh private run for the authenticated project and controller.
func OpenFIPQuota(dir, project, cluster, controller string) (*FIPQuota, error) {
	f, err := openFixture(dir, project, cluster, controller)
	if err != nil {
		return nil, err
	}
	return &FIPQuota{fixture: f}, nil
}

// Create intercepts only a Floating IP allocation for the fixture's Gateway and VIP.
// An uncertain real request consumes the allowance, so a retry cannot allocate twice.
func (q *FIPQuota) Create(ctx context.Context, client *gophercloud.ServiceClient, opts floatingips.CreateOpts) (*floatingips.FloatingIP, error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	target := fipTarget{q.scope.Value().GatewayUID, opts.PortID, opts.FixedIP, opts.FloatingNetworkID}
	if !q.scope.MatchesGatewayDescription(opts.Description, identity.RoleFloatingIP) ||
		target.PortID == "" || target.FixedIP == "" || target.ExternalNetworkID == "" ||
		opts.ProjectID != "" || opts.TenantID != "" || opts.SubnetID != "" || opts.FloatingIP != "" {
		return nil, errors.New("floating IP create is outside the test fixture")
	}
	if q.blocked.GatewayUID != "" && q.blocked != target {
		return nil, errors.New("floating IP request changed after quota injection")
	}
	if q.forwarded {
		return nil, errors.New("test fixture already forwarded its Floating IP create")
	}

	b, err := os.ReadFile(filepath.Join(q.dir, "release-fip.json"))
	if errors.Is(err, os.ErrNotExist) {
		if err := q.recordID("fip-quota-blocked", target.PortID); err != nil {
			return nil, err
		}
		q.blocked = target
		return floatingips.Create(ctx, syntheticClient(http.StatusConflict), opts).Extract()
	}
	if err != nil {
		return nil, err
	}
	var released fipTarget
	if err := json.Unmarshal(b, &released); err != nil {
		return nil, err
	}
	if q.blocked != target || released != target {
		return nil, errors.New("quota release must identify the previously blocked Gateway and VIP")
	}
	if err := q.recordID("fip-create-forwarded", target.PortID); err != nil {
		return nil, err
	}
	q.forwarded = true
	fip, err := floatingips.Create(ctx, client, opts).Extract()
	if err != nil {
		return nil, err
	}
	project := q.scope.Value().OpenStackProjectID
	if fip == nil || fip.ID == "" || fip.FloatingIP == "" || fip.Description != opts.Description ||
		(fip.ProjectID != project && fip.TenantID != project) ||
		(fip.ProjectID != "" && fip.ProjectID != project) || (fip.TenantID != "" && fip.TenantID != project) ||
		fip.PortID != target.PortID || fip.FixedIP != target.FixedIP || fip.FloatingNetworkID != target.ExternalNetworkID {
		return nil, errors.New("created Floating IP response does not match the test fixture")
	}
	if err := q.recordID("fip-created", fip.ID); err != nil {
		return nil, err
	}
	return fip, nil
}

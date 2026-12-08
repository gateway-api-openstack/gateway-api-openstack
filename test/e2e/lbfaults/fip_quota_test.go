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
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gophercloud/gophercloud/v2"
	"github.com/gophercloud/gophercloud/v2/openstack/networking/v2/extensions/layer3/floatingips"

	"github.com/gateway-api-openstack/gateway-api-openstack/internal/cloud"
	"github.com/gateway-api-openstack/gateway-api-openstack/internal/cloud/openstack/apierrors"
	"github.com/gateway-api-openstack/gateway-api-openstack/internal/cloud/openstack/identity"
)

func TestFloatingIPQuota(t *testing.T) {
	for _, scenario := range []string{"success", "lost-response", "foreign-response"} {
		t.Run(scenario, func(t *testing.T) {
			dir, scope := faultFixture(t)
			q, err := OpenFIPQuota(dir, scope.OpenStackProjectID, scope.ClusterID, scope.Controller)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = q.Close() })
			opts := floatingips.CreateOpts{PortID: "vip-port", FixedIP: "192.0.2.8", FloatingNetworkID: "external",
				Description: q.scope.GatewayDescription(identity.RoleFloatingIP)}
			realCalls := 0
			realClient := &gophercloud.ServiceClient{Endpoint: "https://fixture.invalid/", ProviderClient: &gophercloud.ProviderClient{
				HTTPClient: http.Client{Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
					realCalls++
					if req.Method != http.MethodPost || req.URL.Path != "/floatingips" {
						t.Fatalf("unexpected SDK request %s %s", req.Method, req.URL.Path)
					}
					defer func() { _ = req.Body.Close() }()
					var payload struct {
						FIP floatingips.CreateOpts `json:"floatingip"`
					}
					if err := json.NewDecoder(req.Body).Decode(&payload); err != nil || payload.FIP != opts {
						t.Fatalf("unexpected floating IP request: %+v, %v", payload, err)
					}
					if scenario == "lost-response" {
						return nil, io.ErrUnexpectedEOF
					}
					project := scope.OpenStackProjectID
					if scenario == "foreign-response" {
						project = "other-project"
					}
					resp, err := json.Marshal(map[string]any{"floatingip": map[string]string{
						"id": "test-fip", "project_id": project, "port_id": opts.PortID, "fixed_ip_address": opts.FixedIP,
						"floating_ip_address": "198.51.100.7", "description": opts.Description, "floating_network_id": opts.FloatingNetworkID,
					}})
					if err != nil {
						t.Fatal(err)
					}
					return &http.Response{Request: req, StatusCode: http.StatusCreated, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(string(resp)))}, nil
				})},
			}}

			release := fipTarget{scope.GatewayUID, opts.PortID, opts.FixedIP, opts.FloatingNetworkID}
			releasePath := filepath.Join(dir, "release-fip.json")
			writeRelease := func(target fipTarget) {
				t.Helper()
				b, err := json.Marshal(target)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(releasePath, b, 0600); err != nil {
					t.Fatal(err)
				}
			}
			reject := func(input floatingips.CreateOpts) {
				t.Helper()
				if _, err := q.Create(t.Context(), realClient, input); err == nil || gophercloud.ResponseCodeIs(err, http.StatusConflict) {
					t.Fatalf("did not reject out-of-sequence or out-of-scope request: %v", err)
				}
			}
			foreign := opts
			foreign.Description = "another gateway"
			reject(foreign)
			foreign = opts
			foreign.ProjectID = "another project"
			reject(foreign)
			writeRelease(release)
			reject(opts)
			if err := os.Remove(releasePath); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				_, err := q.Create(t.Context(), realClient, opts)
				if !gophercloud.ResponseCodeIs(err, http.StatusConflict) || !errors.Is(apierrors.Classify(err), cloud.ErrQuotaExceeded) {
					t.Fatalf("expected structured Neutron OverQuota: %v", err)
				}
			}
			foreign = opts
			foreign.PortID = "another VIP"
			reject(foreign)
			incorrect := release
			incorrect.GatewayUID = "other UID"
			writeRelease(incorrect)
			reject(opts)
			if realCalls != 0 {
				t.Fatalf("forwarded %d requests before release", realCalls)
			}
			writeRelease(release)
			fip, err := q.Create(t.Context(), realClient, opts)
			if scenario == "success" {
				if err != nil || fip == nil || fip.ID != "test-fip" {
					t.Fatalf("expected released FIP: %v, %v", fip, err)
				}
			} else if err == nil || fip != nil {
				t.Fatal("accepted an uncertain or foreign response")
			}
			reject(opts)
			if realCalls != 1 {
				t.Fatalf("forwarded %d allocations, want 1", realCalls)
			}
		})
	}
}

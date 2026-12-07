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
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gophercloud/gophercloud/v2"
	"github.com/gophercloud/gophercloud/v2/openstack/loadbalancer/v2/loadbalancers"

	"github.com/gateway-api-openstack/gateway-api-openstack/internal/cloud"
	"github.com/gateway-api-openstack/gateway-api-openstack/internal/cloud/openstack/identity"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (rt roundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return rt(req) }

func faultFixture(t *testing.T) (string, cloud.Identity) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "private")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	scope := cloud.Identity{OpenStackProjectID: "project", ClusterID: "cluster", Controller: "test.example/fixture",
		GatewayNamespace: "test-ns", GatewayName: "gateway", GatewayUID: "uid"}
	raw, err := json.Marshal(scope)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "scope.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	return dir, scope
}

func TestFailuresAndScopedRecovery(t *testing.T) {
	ctx := t.Context()
	dir, scope := faultFixture(t)
	if _, err := Open(dir, "wrong-project", scope.ClusterID, scope.Controller); err == nil {
		t.Fatal("armed a foreign project")
	}
	run, err := Open(dir, scope.OpenStackProjectID, scope.ClusterID, scope.Controller)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := run.Close(); err != nil {
			t.Error(err)
		}
	})
	if _, err := Open(dir, scope.OpenStackProjectID, scope.ClusterID, scope.Controller); err == nil {
		t.Fatal("overwrote an earlier journal")
	}
	tags, err := run.scope.GatewayTags(identity.RoleLoadBalancer)
	if err != nil {
		t.Fatal(err)
	}
	discovery, err := run.scope.GatewayDiscoveryTags(identity.RoleLoadBalancer)
	if err != nil {
		t.Fatal(err)
	}
	opts := loadbalancers.CreateOpts{Tags: tags}
	lb := loadbalancers.LoadBalancer{ID: "test-lb", ProjectID: "project", Tags: tags}
	var methods []string
	client := &gophercloud.ServiceClient{Endpoint: "https://fixture.invalid/", ProviderClient: &gophercloud.ProviderClient{
		HTTPClient: http.Client{Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
			methods = append(methods, req.Method)
			if req.Body != nil {
				_ = req.Body.Close()
			}
			status := http.StatusNoContent
			body := ""
			if req.Method == http.MethodPost {
				status = http.StatusAccepted
				encoded, err := json.Marshal(map[string]any{"loadbalancer": map[string]any{"id": lb.ID, "project_id": lb.ProjectID, "tags": lb.Tags}})
				if err != nil {
					t.Fatal(err)
				}
				body = string(encoded)
			}
			return &http.Response{Request: req, StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
		})},
	}}
	if _, err := run.Create(ctx, client, opts, tags[:len(tags)-1]); err == nil {
		t.Fatal("accepted incomplete owner tags")
	}
	if _, err := run.Create(ctx, client, opts, tags); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("first create = %v", err)
	}
	if _, err := run.Create(ctx, client, opts, tags); !gophercloud.ResponseCodeIs(err, 429) {
		t.Fatalf("second create = %v", err)
	} else {
		var resp gophercloud.ErrUnexpectedResponseCode
		if !errors.As(err, &resp) || resp.ResponseHeader.Get("Retry-After") != "2" {
			t.Fatal("missing Retry-After")
		}
	}
	if _, err := run.Create(ctx, client, opts, tags); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("lost response = %v", err)
	}
	if _, err := run.Create(ctx, client, opts, tags); err == nil {
		t.Fatal("allowed second real create")
	}
	wanted := loadbalancers.ListOpts{ProjectID: "project", Tags: discovery}
	restricted := []loadbalancers.ListOpts{
		{ProjectID: "other", Tags: discovery}, {ProjectID: "project", Tags: discovery[1:]},
		{ProjectID: "project", Tags: append(slices.Clone(discovery), "extra")},
		{ProjectID: "project", Tags: discovery, Limit: 1}, {ProjectID: "project", Tags: discovery, Marker: "after"},
		{ProjectID: "project", Tags: discovery, Name: "filtered"},
	}
	for _, opts := range restricted {
		if err := run.Observe(opts, []*loadbalancers.LoadBalancer{&lb}); err != nil {
			t.Fatal(err)
		}
	}
	if err := run.Observe(wanted, []*loadbalancers.LoadBalancer{&lb, &lb}); err != nil {
		t.Fatal(err)
	}
	if err := run.Delete(ctx, client, lb.ID); err == nil || gophercloud.ResponseCodeIs(err, 503) {
		t.Fatal("allowed deletion without unambiguous complete discovery")
	}
	if err := run.Observe(wanted, []*loadbalancers.LoadBalancer{&lb}); err != nil {
		t.Fatal(err)
	}
	if err := run.Delete(ctx, client, "foreign"); err == nil {
		t.Fatal("allowed delete outside scope")
	}
	if err := run.Delete(ctx, client, lb.ID); !gophercloud.ResponseCodeIs(err, 503) {
		t.Fatalf("blocked delete = %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "release-delete"), []byte("foreign"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run.Delete(ctx, client, lb.ID); err == nil {
		t.Fatal("allowed mismatched release")
	}
	if err := os.WriteFile(filepath.Join(dir, "release-delete"), []byte(lb.ID), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run.Delete(ctx, client, lb.ID); err != nil {
		t.Fatal(err)
	}
	for _, opts := range restricted {
		if err := run.Observe(opts, nil); err != nil {
			t.Fatal(err)
		}
	}
	if run.absent {
		t.Fatal("recorded absence from an incomplete or foreign list")
	}
	if err := run.Observe(wanted, nil); err != nil {
		t.Fatal(err)
	}
	if !run.absent {
		t.Fatal("missing post-delete discovery")
	}
	if !slices.Equal(methods, []string{http.MethodPost, http.MethodDelete}) {
		t.Fatalf("forwarded requests = %v", methods)
	}
}

// The overlay binds to the actual SDK and controller source. Building it here
// detects stale anchors before an operator starts an OpenStack test.
func TestBuildFaultController(t *testing.T) {
	for _, scenario := range []string{"lb-recovery", "fip-quota", "retry-after"} {
		t.Run(scenario, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), "python3", "build.py", "--scenario", scenario, filepath.Join(t.TempDir(), "fault-controller"))
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("build isolated controller: %v\n%s", err, out)
			}
		})
	}
}

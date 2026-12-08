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
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gophercloud/gophercloud/v2"
	"github.com/gophercloud/gophercloud/v2/openstack/loadbalancer/v2/loadbalancers"

	"github.com/gateway-api-openstack/gateway-api-openstack/internal/cloud"
	"github.com/gateway-api-openstack/gateway-api-openstack/internal/cloud/openstack/identity"
)

func TestRetryAfterMeasurement(t *testing.T) {
	for _, test := range []struct {
		name string
		gate bool
	}{
		{"deferred before wire", true}, {"probe caught at wire", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir, scope := faultFixture(t)
			id, err := identity.NewIdentity(scope)
			if err != nil {
				t.Fatal(err)
			}
			tags, err := id.GatewayTags(identity.RoleLoadBalancer)
			if err != nil {
				t.Fatal(err)
			}
			var methods []string
			real := roundTrip(func(req *http.Request) (*http.Response, error) {
				methods = append(methods, req.Method)
				if req.Body != nil {
					_ = req.Body.Close()
				}
				body := "{}"
				status := http.StatusOK
				if req.Method == http.MethodPost {
					encoded, err := json.Marshal(map[string]any{"loadbalancer": map[string]any{"id": "lb-id", "project_id": scope.OpenStackProjectID, "tags": tags}})
					if err != nil {
						t.Fatal(err)
					}
					body = string(encoded)
					status = http.StatusAccepted
				}
				return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
			})
			wire := RetryAfterWire{Next: real}
			cooldown := false
			provider := &gophercloud.ProviderClient{HTTPClient: http.Client{Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
				if cooldown && test.gate {
					if req.Body != nil {
						_ = req.Body.Close()
					}
					return nil, cloud.ErrRateLimited
				}
				resp, err := wire.RoundTrip(req)
				if resp != nil && resp.StatusCode == 429 {
					if resp.Header.Get("Retry-After") != "2" {
						t.Fatal("wrong Retry-After")
					}
					cooldown = true
				}
				return resp, err
			})}}
			client := &gophercloud.ServiceClient{ProviderClient: provider, Endpoint: "https://example.invalid/octavia/v2/"}
			fixture, err := InstallRetryAfter(dir, scope.OpenStackProjectID, scope.ClusterID, scope.Controller, client)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = fixture.Close() })
			opts := loadbalancers.CreateOpts{Tags: tags}
			ctx := t.Context()
			if _, err := CreateRetryAfterLB(ctx, client, opts, []string{"foreign"}); err == nil {
				t.Fatal("accepted foreign identity")
			}
			if _, err := loadbalancers.Create(ctx, client, opts).Extract(); err == nil {
				t.Fatal("accepted unmarked create")
			}
			_, err = CreateRetryAfterLB(ctx, client, opts, tags)
			if !gophercloud.ResponseCodeIs(err, 429) {
				t.Fatalf("first scoped create: %v", err)
			}
			if len(methods) != 0 {
				t.Fatalf("forwarded %v during injection/probe", methods)
			}
			if test.gate {
				_, err := loadbalancers.List(client, loadbalancers.ListOpts{}).AllPages(ctx)
				if !errors.Is(err, cloud.ErrRateLimited) {
					t.Fatalf("cooldown read = %v", err)
				}
			}
			cooldown = false
			lb, err := CreateRetryAfterLB(ctx, client, opts, tags)
			if err != nil || lb.ID != "lb-id" {
				t.Fatalf("real create %#v, %v", lb, err)
			}
			if _, err := CreateRetryAfterLB(ctx, client, opts, tags); err == nil {
				t.Fatal("allowed duplicate")
			}
			if !slices.Equal(methods, []string{http.MethodPost}) {
				t.Fatalf("forwarded %v", methods)
			}
			want := []string{"octavia-429", "probe-attempt", "probe-wire", "probe-not-deferred", "octavia-attempt-after-429", "octavia-wire-after-429", "lb-create-forwarded", "lb-created"}
			if test.gate {
				want = []string{"octavia-429", "probe-attempt", "probe-deferred", "octavia-attempt-after-429", "octavia-retry-deferred", "octavia-wire-after-429", "lb-create-forwarded", "lb-created"}
			}
			raw, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			d := json.NewDecoder(strings.NewReader(string(raw)))
			for {
				var e event
				if err := d.Decode(&e); errors.Is(err, io.EOF) {
					break
				} else if err != nil {
					t.Fatal(err)
				}
				got = append(got, e.Kind)
				if e.Kind == "lb-created" && e.ID != "lb-id" {
					t.Fatal("missing verified response ID")
				}
			}
			if !slices.Equal(got, want) {
				t.Fatalf("journal %v, want %v", got, want)
			}
		})
	}
}

// A context-free wire wrapper must preserve ordinary SDK traffic during startup.
func TestRetryWireBeforeAuthentication(t *testing.T) {
	next := roundTrip(func(r *http.Request) (*http.Response, error) {
		return &http.Response{Request: r, StatusCode: http.StatusOK, Body: http.NoBody}, nil
	})
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://example.invalid/v3", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := (RetryAfterWire{Next: next}).RoundTrip(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("startup request: %#v, %v", resp, err)
	}
	_ = resp.Body.Close()
}

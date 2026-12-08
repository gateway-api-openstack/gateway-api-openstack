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

// Package lbfaults exercises an opt-in test controller's recovery for one Gateway.
package lbfaults

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/gophercloud/gophercloud/v2"
	"github.com/gophercloud/gophercloud/v2/openstack/loadbalancer/v2/loadbalancers"

	"github.com/gateway-api-openstack/gateway-api-openstack/internal/cloud"
	"github.com/gateway-api-openstack/gateway-api-openstack/internal/cloud/openstack/identity"
)

// Run belongs to a single controller process. A new journal prevents an
// interrupted run from replaying an uncertain create.
type Run struct {
	*fixture
	mu             sync.Mutex
	attempt        int
	lbID           string
	discovered     bool
	deleteAccepted bool
	absent         bool
}

type fixture struct {
	scope   identity.Identity
	dir     string
	journal *os.File
}

// Open checks the fixture identity against the authenticated controller and
// opens a new journal in a private, operator-controlled directory.
func Open(dir, project, cluster, controller string) (*Run, error) {
	f, err := openFixture(dir, project, cluster, controller)
	if err != nil {
		return nil, err
	}
	return &Run{fixture: f}, nil
}

func openFixture(dir, project, cluster, controller string) (*fixture, error) {
	if !filepath.IsAbs(dir) {
		return nil, errors.New("fault directory must be an absolute path")
	}
	info, err := os.Stat(dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("fault directory must be private")
	}
	raw, err := os.ReadFile(filepath.Join(dir, "scope.json"))
	if err != nil {
		return nil, err
	}
	var scope cloud.Identity
	if err := json.Unmarshal(raw, &scope); err != nil {
		return nil, err
	}
	if project == "" || project != scope.OpenStackProjectID || cluster != scope.ClusterID || controller != scope.Controller ||
		scope.RouteUID != "" || scope.RouteName != "" || scope.RouteNamespace != "" {
		return nil, errors.New("fault fixture does not match the authenticated controller")
	}
	id, err := identity.NewIdentity(scope)
	if err != nil {
		return nil, err
	}
	file, err := os.OpenFile(filepath.Join(dir, "events.jsonl"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	return &fixture{scope: id, dir: dir, journal: file}, nil
}

// Close releases the private journal.
func (f *fixture) Close() error { return f.journal.Close() }

type event struct {
	At     time.Time `json:"at"`
	Kind   string    `json:"kind"`
	ID     string    `json:"id,omitempty"`
	Method string    `json:"method,omitempty"`
}

func (r *Run) record(kind string) error {
	return r.recordID(kind, r.lbID)
}

func (f *fixture) recordID(kind, id string) error {
	return f.writeEvent(event{At: time.Now().UTC(), Kind: kind, ID: id})
}

func (f *fixture) recordMethod(kind, method string) error {
	return f.writeEvent(event{At: time.Now().UTC(), Kind: kind, Method: method})
}

func (f *fixture) writeEvent(e event) error {
	if err := json.NewEncoder(f.journal).Encode(e); err != nil {
		return err
	}
	return f.journal.Sync()
}

// Create allows exactly one real create for the bound Gateway. The two
// preceding attempts use Gophercloud with a credential-free in-memory client.
func (r *Run) Create(ctx context.Context, client *gophercloud.ServiceClient, opts loadbalancers.CreateOptsBuilder, tags []string) (*loadbalancers.LoadBalancer, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.scope.MatchesGateway(tags, identity.RoleLoadBalancer) {
		return nil, errors.New("LB create is outside the test fixture")
	}
	r.attempt++
	switch r.attempt {
	case 1:
		if err := r.record("create-timeout"); err != nil {
			return nil, err
		}
		request, cancel := context.WithTimeout(ctx, 350*time.Millisecond)
		defer cancel()
		return loadbalancers.Create(request, syntheticClient(0), opts).Extract()
	case 2:
		if err := r.record("create-429-retry-after-2"); err != nil {
			return nil, err
		}
		return loadbalancers.Create(ctx, syntheticClient(http.StatusTooManyRequests), opts).Extract()
	case 3:
		if err := r.record("create-forwarded"); err != nil {
			return nil, err
		}
		lb, err := loadbalancers.Create(ctx, client, opts).Extract()
		if err != nil {
			return nil, err
		}
		if lb == nil || lb.ID == "" || lb.ProjectID != r.scope.Value().OpenStackProjectID || !r.scope.MatchesGateway(lb.Tags, identity.RoleLoadBalancer) {
			return nil, errors.New("created LB response does not match the fault fixture")
		}
		r.lbID = lb.ID
		if err := r.record("create-response-discarded"); err != nil {
			return nil, err
		}
		return nil, context.DeadlineExceeded
	default:
		if err := r.record("unexpected-repeat-create"); err != nil {
			return nil, err
		}
		return nil, errors.New("duplicate LB create prevented by the E2E ceiling")
	}
}

// Observe records an unambiguous match after a lost create response and an
// empty scoped list after deletion. The caller supplies all pages from Octavia.
func (r *Run) Observe(opts loadbalancers.ListOpts, candidates []*loadbalancers.LoadBalancer) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.lbID == "" || r.absent || len(candidates) > 1 || (r.discovered && !r.deleteAccepted) {
		return nil
	}
	tags, err := r.scope.GatewayDiscoveryTags(identity.RoleLoadBalancer)
	if err != nil {
		return err
	}
	// Another filter, marker, or limit could hide an owned resource.
	filter := loadbalancers.ListOpts{ProjectID: r.scope.Value().OpenStackProjectID, Tags: tags}
	if !reflect.DeepEqual(opts, filter) {
		return nil
	}
	if len(candidates) == 0 {
		if r.deleteAccepted {
			if err := r.record("absence-observed"); err != nil {
				return err
			}
			r.absent = true
		}
		return nil
	}
	lb := candidates[0]
	if r.discovered || lb == nil || lb.ID != r.lbID || lb.ProjectID != opts.ProjectID || !r.scope.MatchesGateway(lb.Tags, identity.RoleLoadBalancer) {
		return nil
	}
	if err := r.record("rediscovered-by-ownership"); err != nil {
		return err
	}
	r.discovered = true
	return nil
}

// Delete holds only the rediscovered LB until the operator releases its ID.
func (r *Run) Delete(ctx context.Context, client *gophercloud.ServiceClient, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.discovered || id == "" || id != r.lbID {
		return errors.New("LB delete is outside the verified fault fixture")
	}
	b, err := os.ReadFile(filepath.Join(r.dir, "release-delete"))
	if errors.Is(err, os.ErrNotExist) {
		if err := r.record("delete-blocked-503"); err != nil {
			return err
		}
		return loadbalancers.Delete(ctx, syntheticClient(http.StatusServiceUnavailable), id, nil).ExtractErr()
	}
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(b)) != id {
		return errors.New("release does not identify the test LB")
	}
	if err := r.record("delete-forwarded"); err != nil {
		return err
	}
	if err := loadbalancers.Delete(ctx, client, id, nil).ExtractErr(); err != nil {
		return err
	}
	r.deleteAccepted = true
	return nil
}

type responseCode int

func syntheticClient(code int) *gophercloud.ServiceClient {
	return &gophercloud.ServiceClient{Endpoint: "https://e2e.invalid/", ProviderClient: &gophercloud.ProviderClient{
		HTTPClient: http.Client{Transport: responseCode(code)},
	}}
}

func (code responseCode) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Body != nil {
		_ = req.Body.Close()
	}
	if code == 0 {
		<-req.Context().Done()
		return nil, req.Context().Err()
	}
	header := make(http.Header)
	body := "{}"
	if int(code) == http.StatusConflict {
		body = `{"NeutronError":{"type":"OverQuota","message":"Quota exceeded for resources: ['floatingip'].","detail":""}}`
	}
	if int(code) == http.StatusTooManyRequests {
		header.Set("Retry-After", "2")
	}
	return &http.Response{Request: req, StatusCode: int(code), Status: fmt.Sprintf("%d %s", code, http.StatusText(int(code))),
		Header: header, Body: io.NopCloser(strings.NewReader(body))}, nil
}

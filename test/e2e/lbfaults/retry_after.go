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
	"errors"
	"net/http"
	"strings"
	"sync"

	"github.com/gophercloud/gophercloud/v2"
	"github.com/gophercloud/gophercloud/v2/openstack/loadbalancer/v2/loadbalancers"

	"github.com/gateway-api-openstack/gateway-api-openstack/internal/cloud"
	"github.com/gateway-api-openstack/gateway-api-openstack/internal/cloud/openstack/identity"
)

// RetryAfter measures one scoped create through the controller's production transports.
type RetryAfter struct {
	*fixture
	client      *gophercloud.ServiceClient
	next        http.RoundTripper
	mu          sync.Mutex
	injected    bool
	armed       bool
	attempted   bool
	reachedWire bool
	forwarded   bool
}

type retryAttempt struct {
	fixture  *RetryAfter
	probe    bool
	after429 bool
	injected bool
}

type attemptKey struct{}
type createKey struct{}
type probeKey struct{}

// InstallRetryAfter arms an authenticated client before the controller starts its workers.
func InstallRetryAfter(dir, project, cluster, controller string, client *gophercloud.ServiceClient) (*RetryAfter, error) {
	f, err := openFixture(dir, project, cluster, controller)
	if err != nil {
		return nil, err
	}
	r := &RetryAfter{fixture: f, client: client, next: client.HTTPClient.Transport}
	client.HTTPClient.Transport = r
	return r, nil
}

// CreateRetryAfterLB marks verified creates and records the ID returned by the real service.
func CreateRetryAfterLB(ctx context.Context, client *gophercloud.ServiceClient, opts loadbalancers.CreateOptsBuilder, tags []string) (*loadbalancers.LoadBalancer, error) {
	r, ok := client.HTTPClient.Transport.(*RetryAfter)
	if !ok || r.client != client || !r.scope.MatchesGateway(tags, identity.RoleLoadBalancer) {
		return nil, errors.New("load balancer create is outside the retry fixture")
	}
	lb, err := loadbalancers.Create(context.WithValue(ctx, createKey{}, r), client, opts).Extract()
	if err != nil {
		return nil, err
	}
	if lb == nil || lb.ID == "" || lb.ProjectID != r.scope.Value().OpenStackProjectID || !r.scope.MatchesGateway(lb.Tags, identity.RoleLoadBalancer) {
		return nil, errors.New("created load balancer does not match the retry fixture")
	}
	if err := r.recordID("lb-created", lb.ID); err != nil {
		return nil, err
	}
	return lb, nil
}

// RoundTrip records admission attempts outside the production cooldown.
func (r *RetryAfter) RoundTrip(req *http.Request) (*http.Response, error) {
	base := strings.TrimSuffix(r.client.ResourceBaseURL(), "/")
	raw := req.URL.Scheme + "://" + req.URL.Host + req.URL.EscapedPath()
	if raw != base && !strings.HasPrefix(raw, base+"/") {
		return r.next.RoundTrip(req)
	}
	a := &retryAttempt{fixture: r, probe: req.Context().Value(probeKey{}) == r}
	r.mu.Lock()
	a.after429 = r.armed
	first := a.after429 && !a.probe && !r.attempted
	if first {
		r.attempted = true
	}
	r.mu.Unlock()
	if first {
		if err := r.recordMethod("octavia-attempt-after-429", req.Method); err != nil {
			return rejectRequest(req, err)
		}
	}
	resp, err := r.next.RoundTrip(req.WithContext(context.WithValue(req.Context(), attemptKey{}, a)))
	if a.injected {
		r.mu.Lock()
		r.armed = true
		r.mu.Unlock()
		// The original 429 has now passed through the production transport.
		// Try an immediate scoped read even if reconcile schedules its next run later.
		if probeErr := r.probe(req.Context()); probeErr != nil {
			if resp != nil {
				_ = resp.Body.Close()
			}
			return nil, probeErr
		}
	}
	if first && errors.Is(err, cloud.ErrRateLimited) {
		if recordErr := r.recordMethod("octavia-retry-deferred", req.Method); recordErr != nil {
			return nil, recordErr
		}
	}
	return resp, err
}

func (r *RetryAfter) probe(ctx context.Context) error {
	tags, err := r.scope.GatewayDiscoveryTags(identity.RoleLoadBalancer)
	if err != nil {
		return err
	}
	if err := r.recordMethod("probe-attempt", http.MethodGet); err != nil {
		return err
	}
	opts := loadbalancers.ListOpts{ProjectID: r.scope.Value().OpenStackProjectID, Tags: tags}
	_, err = loadbalancers.List(r.client, opts).AllPages(context.WithValue(ctx, probeKey{}, r))
	if errors.Is(err, cloud.ErrRateLimited) {
		return r.recordMethod("probe-deferred", http.MethodGet)
	}
	// Keep the original 429 visible to the reconciler even when the probe fails.
	return r.recordMethod("probe-not-deferred", http.MethodGet)
}

// RetryAfterWire sits immediately above the real HTTP transport in the test build.
// Unmarked requests, including authentication, follow their original transport.
type RetryAfterWire struct{ Next http.RoundTripper }

func (w RetryAfterWire) RoundTrip(req *http.Request) (*http.Response, error) {
	a, _ := req.Context().Value(attemptKey{}).(*retryAttempt)
	if a == nil {
		return w.Next.RoundTrip(req)
	}
	r := a.fixture
	if a.probe {
		if err := r.recordMethod("probe-wire", req.Method); err != nil {
			return rejectRequest(req, err)
		}
		return rejectRequest(req, errors.New("immediate Octavia read reached the wire"))
	}
	create := req.Method == http.MethodPost && req.URL.String() == r.client.ServiceURL("lbaas", "loadbalancers")
	if create && req.Context().Value(createKey{}) != r {
		return rejectRequest(req, errors.New("unmarked load balancer create"))
	}
	inject, err := r.atWire(req.Method, create, a.after429)
	if err != nil {
		return rejectRequest(req, err)
	}
	if inject {
		a.injected = true
		return responseCode(http.StatusTooManyRequests).RoundTrip(req)
	}
	return w.Next.RoundTrip(req)
}

func (r *RetryAfter) atWire(method string, create, after429 bool) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.injected {
		if !create {
			return false, nil
		}
		r.injected = true
		return true, r.recordMethod("octavia-429", method)
	}
	if after429 && !r.reachedWire {
		if err := r.recordMethod("octavia-wire-after-429", method); err != nil {
			return false, err
		}
		r.reachedWire = true
	}
	if !create {
		return false, nil
	}
	if r.forwarded {
		return false, errors.New("test fixture already forwarded a load balancer create")
	}
	r.forwarded = true
	return false, r.recordMethod("lb-create-forwarded", method)
}

func rejectRequest(req *http.Request, err error) (*http.Response, error) {
	if req.Body != nil {
		_ = req.Body.Close()
	}
	return nil, err
}

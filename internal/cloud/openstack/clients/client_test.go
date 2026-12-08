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

package clients

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gateway-api-openstack/gateway-api-openstack/internal/cloud"
	"github.com/gateway-api-openstack/gateway-api-openstack/internal/cloud/openstack/internal/openstacktest"
	"github.com/gophercloud/gophercloud/v2"
	tokensv3 "github.com/gophercloud/gophercloud/v2/openstack/identity/v3/tokens"
	"golang.org/x/time/rate"
)

func TestAuthenticatedProjectIDFallsBackToExplicitTenantID(t *testing.T) {
	provider := &gophercloud.ProviderClient{}
	projectID, err := authenticatedProjectID(provider, gophercloud.AuthOptions{TenantID: "project-id"})
	if err != nil {
		t.Fatalf("authenticatedProjectID() error = %v", err)
	}
	if projectID != "project-id" {
		t.Fatalf("authenticatedProjectID() = %q, want project-id", projectID)
	}
	if _, err := authenticatedProjectID(provider, gophercloud.AuthOptions{}); err == nil {
		t.Fatal("authenticatedProjectID() accepted unscoped authentication")
	}
}

func TestNewServiceClientsClassifiesInvalidConfiguration(t *testing.T) {
	_, err := NewServiceClients(context.Background(), ClientConfig{
		Microversion: "2.4",
		APIQPS:       DefaultAPIQPS,
		APIBurst:     DefaultAPIBurst,
	})
	if !errors.Is(err, cloud.ErrTerminalValidation) {
		t.Fatalf("NewServiceClients() error = %v, want terminal validation category", err)
	}
}

func TestClientConfigValidatesRequestLimits(t *testing.T) {
	valid := ClientConfig{Microversion: "2.5", APIQPS: DefaultAPIQPS, APIBurst: DefaultAPIBurst}
	if err := valid.Validate(); err != nil {
		t.Fatalf("ClientConfig.Validate() error = %v", err)
	}
	tests := []struct {
		name   string
		mutate func(*ClientConfig)
	}{
		{name: "zero QPS", mutate: func(cfg *ClientConfig) { cfg.APIQPS = 0 }},
		{name: "negative QPS", mutate: func(cfg *ClientConfig) { cfg.APIQPS = -1 }},
		{name: "NaN QPS", mutate: func(cfg *ClientConfig) { cfg.APIQPS = math.NaN() }},
		{name: "infinite QPS", mutate: func(cfg *ClientConfig) { cfg.APIQPS = math.Inf(1) }},
		{name: "zero burst", mutate: func(cfg *ClientConfig) { cfg.APIBurst = 0 }},
		{name: "negative burst", mutate: func(cfg *ClientConfig) { cfg.APIBurst = -1 }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cfg := valid
			test.mutate(&cfg)
			if err := cfg.Validate(); err == nil {
				t.Fatal("ClientConfig.Validate() unexpectedly succeeded")
			}
		})
	}
}

func TestRateLimitedHTTPClientPreservesTLSConfig(t *testing.T) {
	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS13, ServerName: "identity.example.test"}
	limited := newRateLimitedTransport(tlsConfig, DefaultAPIQPS, DefaultAPIBurst)
	transport, ok := limited.next.(*http.Transport)
	if !ok {
		t.Fatalf("wrapped transport = %T, want http.Transport", limited.next)
	}
	if transport.TLSClientConfig == tlsConfig {
		t.Fatal("HTTP transport retained the caller's mutable TLS config")
	}
	if transport.TLSClientConfig == nil || transport.TLSClientConfig.MinVersion != tls.VersionTLS13 ||
		transport.TLSClientConfig.ServerName != "identity.example.test" {
		t.Fatalf("HTTP transport TLS config = %#v", transport.TLSClientConfig)
	}
}

func TestRateLimitedRoundTripperHonorsRequestDeadline(t *testing.T) {
	requestCount := 0
	transport := &rateLimitedRoundTripper{
		limiter: rate.NewLimiter(0, 1),
		next: testRoundTripper(func(*http.Request) (*http.Response, error) {
			requestCount++
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: http.NoBody}, nil
		}),
	}
	first, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://openstack.example.test", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := transport.RoundTrip(first); err != nil {
		t.Fatalf("first RoundTrip() error = %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	second, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://openstack.example.test", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := transport.RoundTrip(second); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("second RoundTrip() error = %v, want context deadline exceeded", err)
	}
	if requestCount != 1 {
		t.Fatalf("wrapped transport requests = %d, want 1", requestCount)
	}
}

type testRoundTripper func(*http.Request) (*http.Response, error)

func TestServiceRetryAfterAdmission(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const base = "https://api.openstack.test"
		var wire []string
		var observer recordingRequestObserver
		transport := newRateLimitedTransport(nil, float64(rate.Inf), 1)
		transport.configureServices(&gophercloud.ProviderClient{IdentityEndpoint: base + "/identity"},
			&gophercloud.ServiceClient{Endpoint: base + "/lb"}, &gophercloud.ServiceClient{Endpoint: base + "/network"}, &observer)
		transport.next = testRoundTripper(func(req *http.Request) (*http.Response, error) {
			wire = append(wire, req.URL.Path)
			resp := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: http.NoBody}
			switch req.URL.Path {
			case "/lb/first":
				resp.StatusCode = http.StatusTooManyRequests
				resp.Header.Set("Retry-After", "8")
			case "/lb/unavailable":
				resp.StatusCode = http.StatusServiceUnavailable
				resp.Header.Set("Retry-After", "60")
			}
			return resp, nil
		})
		send := func(path string) (*http.Response, error) {
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, base+path, nil)
			if err != nil {
				t.Fatal(err)
			}
			return transport.RoundTrip(req)
		}
		if r, err := send("/lb/first"); err != nil || r.StatusCode != http.StatusTooManyRequests {
			t.Fatalf("original 429 response = %v, %v", r, err)
		}
		// A shorter hint from an already in-flight response cannot release the service.
		transport.recordRetryAfter(RequestServiceOctavia, time.Now().Add(time.Second))
		for _, path := range []string{"/identity/tokens", "/network/ports", "/other"} {
			if r, err := send(path); err != nil || r.StatusCode != http.StatusOK {
				t.Fatalf("unrelated request %s = %v, %v", path, r, err)
			}
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		canceled, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/lb/canceled", nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := transport.RoundTrip(canceled); !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled request during cooldown = %v", err)
		}
		time.Sleep(7 * time.Second)
		if _, err := send("/lb/other-gateway"); !errors.Is(err, cloud.ErrRateLimited) || cloud.RateLimitRetryAfter(err) != time.Second {
			t.Fatalf("early request error = %v, delay = %v", err, cloud.RateLimitRetryAfter(err))
		}
		time.Sleep(time.Second)
		if r, err := send("/lb/unavailable"); err != nil || r.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("request at expiry = %v, %v", r, err)
		}
		if r, err := send("/lb/other-gateway"); err != nil || r.StatusCode != http.StatusOK {
			t.Fatalf("request immediately after 503 = %v, %v", r, err)
		}
		if len(wire) != 6 || len(observer.startSnapshot()) != len(wire) || len(observer.snapshot()) != len(wire) {
			t.Fatalf("observations or requests include a locally deferred operation: wire %v", wire)
		}
	})
}

func TestRateLimitWhileRequestWaitsForCapacity(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const endpoint = "https://octavia.test/"
		transport := newRateLimitedTransport(nil, 1, 1)
		transport.classifier = newRequestServiceClassifier(serviceEndpoint{service: RequestServiceOctavia, rawURL: endpoint})
		reply := make(chan struct{})
		var wire int
		transport.next = testRoundTripper(func(*http.Request) (*http.Response, error) {
			wire++
			<-reply
			return &http.Response{StatusCode: http.StatusTooManyRequests, Header: http.Header{"Retry-After": {"5"}}, Body: http.NoBody}, nil
		})
		send := func() <-chan error {
			done := make(chan error, 1)
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, endpoint, nil)
			if err != nil {
				t.Fatal(err)
			}
			go func() {
				_, err := transport.RoundTrip(req)
				done <- err
			}()
			synctest.Wait()
			return done
		}
		first := send()
		second := send()
		close(reply)
		if err := <-first; err != nil {
			t.Fatalf("first response: %v", err)
		}
		if err := <-second; !errors.Is(err, cloud.ErrRateLimited) || wire != 1 {
			t.Fatalf("queued request = %v, wire count = %d", err, wire)
		}
	})
}

func (roundTrip testRoundTripper) RoundTrip(request *http.Request) (*http.Response, error) {
	return roundTrip(request)
}

func safetyServiceClient(handler http.Handler) *gophercloud.ServiceClient {
	return openstacktest.ServiceClient(handler)
}

func safetyWriteJSON(t *testing.T, writer http.ResponseWriter, value any) {
	t.Helper()
	writer.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(writer).Encode(value); err != nil {
		t.Fatalf("encode JSON response: %v", err)
	}
}

func TestAuthenticatedProjectIDUsesValidatedTokenResult(t *testing.T) {
	identityClient := safetyServiceClient(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodGet || request.URL.Path != "/auth/tokens" {
			t.Errorf("unexpected token validation request: %s %s", request.Method, request.URL.RequestURI())
			http.Error(w, "unexpected request", http.StatusNotFound)
			return
		}
		w.Header().Set("X-Subject-Token", "validated-token")
		safetyWriteJSON(t, w, map[string]any{"token": map[string]any{"project": map[string]string{"id": "project-from-token"}}})
	}))
	result := tokensv3.Get(context.Background(), identityClient, "input-token")
	provider := &gophercloud.ProviderClient{}
	if err := provider.SetTokenAndAuthResult(result); err != nil {
		t.Fatalf("SetTokenAndAuthResult() error = %v", err)
	}
	projectID, err := authenticatedProjectID(provider, gophercloud.AuthOptions{})
	if err != nil {
		t.Fatalf("authenticatedProjectID() error = %v", err)
	}
	if projectID != "project-from-token" {
		t.Fatalf("authenticatedProjectID() = %q, want project-from-token", projectID)
	}
}

func TestAllowReauthentication(t *testing.T) {
	projectScope := &gophercloud.AuthScope{ProjectID: "project-id"}
	tests := []struct {
		name string
		opts gophercloud.AuthOptions
		want bool
	}{
		{name: "renewable credentials", opts: gophercloud.AuthOptions{Username: "user", Password: "secret"}, want: true},
		{name: "passthrough token", opts: gophercloud.AuthOptions{TokenID: "token"}, want: false},
		{name: "passthrough token with empty scope", opts: gophercloud.AuthOptions{TokenID: "token", Scope: &gophercloud.AuthScope{}}, want: false},
		{name: "scoped token", opts: gophercloud.AuthOptions{TokenID: "token", Scope: projectScope}, want: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := allowReauthentication(test.opts); got != test.want {
				t.Fatalf("allowReauthentication() = %t, want %t", got, test.want)
			}
		})
	}
}

func TestValidateMicroversionUsesNumericComponents(t *testing.T) {
	for _, value := range []string{"2.5", "2.10", "3.0"} {
		if err := ValidateMicroversion(value); err != nil {
			t.Errorf("ValidateMicroversion(%q) error = %v", value, err)
		}
	}
	for _, value := range []string{"2.4", "1.99", "2", "two.five"} {
		if err := ValidateMicroversion(value); err == nil {
			t.Errorf("ValidateMicroversion(%q) unexpectedly succeeded", value)
		}
	}
}

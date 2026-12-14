//go:build conformance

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

package conformance

import (
	"context"
	"errors"
	"testing"
	"testing/fstest"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
	upstream "sigs.k8s.io/gateway-api/conformance"
	confv1 "sigs.k8s.io/gateway-api/conformance/apis/v1"
	"sigs.k8s.io/gateway-api/conformance/utils/suite"
	"sigs.k8s.io/gateway-api/pkg/features"
)

func TestFixtureIsolationIncludesNamespacesAndClusterScopedObjects(t *testing.T) {
	fixtures, err := isolationFixtures(upstream.Manifests)
	if err != nil {
		t.Fatal(err)
	}
	names := make(map[string]bool)
	for _, fixture := range fixtures {
		names[fixture.GetObjectKind().GroupVersionKind().Kind+"/"+fixture.GetName()] = true
	}
	for _, name := range []string{"Namespace/gateway-conformance-infra", "Namespace/gateway-conformance-app-backend", "Namespace/gateway-conformance-web-backend", "GatewayClass/gatewayclass-observed-generation-bump"} {
		if !names[name] {
			t.Errorf("missing upstream isolation boundary %s", name)
		}
	}
	invalid := fstest.MapFS{"base/manifests.yaml": {Data: []byte("kind: [invalid\n")}}
	if _, err := isolationFixtures(invalid); err == nil {
		t.Fatal("malformed upstream inventory accepted")
	}
}

func TestCleanupDoesNotRemoveFinalizers(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "gateway-conformance-infra", Finalizers: []string{"example.test/retain"}}}
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(namespace).Build()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if err := waitForFixtureCleanup(ctx, kubeClient, []client.Object{namespace}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected blocked cleanup, got %v", err)
	}
	var current corev1.Namespace
	if err := kubeClient.Get(t.Context(), client.ObjectKeyFromObject(namespace), &current); err != nil {
		t.Fatal(err)
	}
	if len(current.Finalizers) != 1 || current.Finalizers[0] != "example.test/retain" {
		t.Fatal("cleanup changed finalizers")
	}
}

func TestProfileRequiresResultsForEveryDeclaredTest(t *testing.T) {
	profile := suite.GatewayHTTPConformanceProfile
	var declared []gatewayv1.SupportedFeature
	for feature := range profile.CoreFeatures {
		declared = append(declared, gatewayv1.SupportedFeature{Name: gatewayv1.FeatureName(feature)})
	}
	const method = features.SupportHTTPRouteMethodMatching
	inventory := []suite.ConformanceTest{
		{ShortName: "Core", Features: []features.FeatureName{features.SupportHTTPRoute}},
		{ShortName: "Method", Features: []features.FeatureName{features.SupportHTTPRoute, method}},
		{ShortName: "MethodAndQuery", Features: []features.FeatureName{method, features.SupportHTTPRouteQueryParamMatching}},
	}
	pass := confv1.Status{Result: confv1.Success, Statistics: confv1.Statistics{Passed: 1}}
	report := confv1.ConformanceReport{ProfileReports: []confv1.ProfileReport{{Name: string(profile.Name), Core: pass}}}
	check := func(wantOK bool) {
		t.Helper()
		if err := validateProfileCoverage(&report, declared, inventory); (err == nil) != wantOK {
			t.Fatalf("coverage for %#v: %v, want success %t", report.ProfileReports, err, wantOK)
		}
	}
	check(true)
	r := &report.ProfileReports[0]
	r.Core.Passed = 0
	check(false)
	r.Core = pass
	declared = append(declared, gatewayv1.SupportedFeature{Name: gatewayv1.FeatureName(method)})
	check(false)
	r.Extended = &confv1.ExtendedStatus{Status: pass, SupportedFeatures: []string{string(method)}}
	check(true)
	r.Extended.Result = confv1.Partial
	r.Extended.Skipped = 1
	check(false)
	r.Extended.Status = pass
	r.Extended.SupportedFeatures = []string{string(features.SupportHTTPRouteQueryParamMatching)}
	check(false)
	// A declaration copied into the report still needs an applicable test.
	// Query matching requires method matching in this synthetic inventory.
	declared[len(declared)-1].Name = gatewayv1.FeatureName(features.SupportHTTPRouteQueryParamMatching)
	r.Extended.Passed = 0
	check(false)
	report.ProfileReports = nil
	check(false)
}

func TestProfileRejectsGoSubtestFilters(t *testing.T) {
	for _, tt := range []struct {
		run, skip string
		wantOK    bool
	}{
		{wantOK: true},
		{run: "^TestConformance$", wantOK: true},
		{run: "TestConformance/Upstream/HTTPRouteSimpleSameNamespace"},
		{skip: "TestConformance/Upstream/GatewayWithAttachedRoutes"},
	} {
		if err := validateProfileTestFlags(tt.run, tt.skip); (err == nil) != tt.wantOK {
			t.Errorf("run %q, skip %q: %v, want success %t", tt.run, tt.skip, err, tt.wantOK)
		}
	}
}

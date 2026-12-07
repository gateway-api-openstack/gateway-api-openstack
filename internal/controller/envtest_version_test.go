//go:build envtest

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

package controller_test

import (
	"testing"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
	gatewayconsts "sigs.k8s.io/gateway-api/pkg/consts"

	"github.com/gateway-api-openstack/gateway-api-openstack/internal/controller"
	"github.com/gateway-api-openstack/gateway-api-openstack/internal/controller/gatewayclass"
)

func testGatewayAPIBundleMismatch(t *testing.T, apiClient, cacheClient client.Client, config controller.Config, namespace, className string) {
	t.Helper()
	ctx := t.Context()
	// The API server and metadata patches are real. The provider records the
	// graph writer's calls without creating OpenStack resources.
	provider := &recordingProvider{}
	gateways := newEnvtestGatewayReconciler(cacheClient, apiClient, provider, config)
	classes := &gatewayclass.Reconciler{Client: cacheClient, APIReader: apiClient, TopologyResolver: provider, Config: config}
	classKey := client.ObjectKey{Name: className}
	checkClass := func(want metav1.ConditionStatus) {
		t.Helper()
		if _, err := classes.Reconcile(ctx, ctrl.Request{NamespacedName: classKey}); err != nil {
			t.Fatal(err)
		}
		var class gatewayv1.GatewayClass
		if err := apiClient.Get(ctx, classKey, &class); err != nil {
			t.Fatal(err)
		}
		condition := meta.FindStatusCondition(class.Status.Conditions, string(gatewayv1.GatewayClassConditionStatusSupportedVersion))
		if condition == nil || condition.Status != want || condition.ObservedGeneration != class.Generation {
			t.Fatalf("GatewayClass SupportedVersion = %#v, want %s", condition, want)
		}
		waitForGatewayClassResourceVersion(t, cacheClient, class.Name, class.ResourceVersion)
	}
	reconcileGateway := func(gateway *gatewayv1.Gateway) {
		t.Helper()
		key := client.ObjectKeyFromObject(gateway)
		if _, err := gateways.Reconcile(ctx, ctrl.Request{NamespacedName: key}); err != nil {
			t.Fatal(err)
		}
		if err := apiClient.Get(ctx, key, gateway); err != nil {
			t.Fatal(err)
		}
		waitForGatewayResourceVersion(t, cacheClient, key, gateway.ResourceVersion, false)
	}

	bound := createEnvtestGateway(t, apiClient, cacheClient, namespace, "bound-before-mismatch", className)
	testGatewayBindingCheckpoint(t, apiClient, cacheClient, config, bound)
	reconcileGateway(bound)
	if len(provider.GatewaySpecs()) != 1 || len(bound.Status.Addresses) != 1 {
		t.Fatal("the bound Gateway was not programmed before the bundle change")
	}
	checkClass(metav1.ConditionTrue)
	setVersion := func(value string) {
		t.Helper()
		var crd apiextensionsv1.CustomResourceDefinition
		if err := apiClient.Get(ctx, client.ObjectKey{Name: "httproutes." + gatewayv1.GroupName}, &crd); err != nil {
			t.Fatal(err)
		}
		base := crd.DeepCopy()
		crd.Annotations[gatewayconsts.BundleVersionAnnotation] = value
		if err := apiClient.Patch(ctx, &crd, client.MergeFrom(base)); err != nil {
			t.Fatal(err)
		}
	}
	var fresh *gatewayv1.Gateway
	setVersion("v0.0.0-test")
	func() {
		defer setVersion(gatewayconsts.BundleVersion)
		checkClass(metav1.ConditionFalse)
		fresh = createEnvtestGateway(t, apiClient, cacheClient, namespace, "new-during-mismatch", className)
		calls := len(provider.Calls)
		reconcileGateway(bound)
		reconcileGateway(fresh)
		if len(provider.Calls) != calls || !controller.HasGatewayTopologyBinding(config, bound) || len(bound.Status.Addresses) != 1 ||
			controllerutil.ContainsFinalizer(fresh, config.GatewayFinalizer()) || controller.HasGatewayTopologyBinding(config, fresh) {
			t.Fatal("bundle mismatch changed the bound graph or acquired the new Gateway")
		}
		if err := apiClient.Delete(ctx, bound); err != nil {
			t.Fatal(err)
		}
		key := client.ObjectKeyFromObject(bound)
		waitForGatewayResourceVersion(t, cacheClient, key, "", true)
		if _, err := gateways.Reconcile(ctx, ctrl.Request{NamespacedName: key}); err != nil {
			t.Fatal(err)
		}
		waitForGatewayDeletion(t, apiClient, key)
		deleted := provider.DeletedGateways()
		if len(provider.Calls) != calls+1 || len(deleted) != 1 || deleted[0].GatewayUID != string(bound.UID) {
			t.Fatal("finalization did not delete exactly the previously bound graph")
		}
	}()
	checkClass(metav1.ConditionTrue)
	reconcileGateway(fresh)
	if !controller.HasGatewayTopologyBinding(config, fresh) || len(provider.GatewaySpecs()) != 1 {
		t.Fatal("recovery did not persist the new Gateway binding before provisioning")
	}
	reconcileGateway(fresh)
	if len(provider.GatewaySpecs()) != 2 || len(fresh.Status.Addresses) != 1 {
		t.Fatal("the new Gateway did not resume provisioning after restoring the bundle")
	}
	if err := apiClient.Delete(ctx, fresh); err != nil {
		t.Fatal(err)
	}
	key := client.ObjectKeyFromObject(fresh)
	waitForGatewayResourceVersion(t, cacheClient, key, "", true)
	if _, err := gateways.Reconcile(ctx, ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
	waitForGatewayDeletion(t, cacheClient, key)
}

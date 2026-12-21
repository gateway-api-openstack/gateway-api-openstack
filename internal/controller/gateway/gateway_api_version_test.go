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

package gateway

import (
	"context"
	"errors"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"github.com/gateway-api-openstack/gateway-api-openstack/internal/controller"
	"github.com/gateway-api-openstack/gateway-api-openstack/internal/controller/graph"
	"github.com/gateway-api-openstack/gateway-api-openstack/internal/controller/internal/controllertest"
)

func TestGatewayMutationBoundaryChecksLiveGatewayAPIVersion(t *testing.T) {
	cfg := testConfig()
	gatewayClass := &gatewayv1.GatewayClass{
		ObjectMeta: metav1.ObjectMeta{Name: "openstack", Generation: 1},
		Spec:       gatewayv1.GatewayClassSpec{ControllerName: cfg.ControllerName},
	}
	gateway := programmedTestGateway(cfg)
	cachedClient := indexedFakeClientBuilder(testScheme(t), cfg).WithObjects(gatewayClass, gateway).Build()
	liveReader := &controllertest.VersionReader{Reader: cachedClient, MixedBundle: true}
	provider := &recordingProvider{}
	reconciler := newTestReconciler(Reconciler{
		Client:    cachedClient,
		APIReader: liveReader,

		Coordinator: &graph.Coordinator{},
		Config:      cfg,
	}, provider)

	_, err := reconciler.ensureGateway(context.Background(), gateway.DeepCopy())
	if !errors.Is(err, controller.ErrUnsupportedGatewayAPIVersion) {
		t.Fatalf("ensureGateway() error = %v, want unsupported Gateway API version", err)
	}
	if len(provider.GatewaySpecs()) != 0 {
		t.Fatalf("Gateway Ensure requests = %d, want 0", len(provider.GatewaySpecs()))
	}
}

func TestGatewayReconcileChecksLiveVersionBeforeBinding(t *testing.T) {
	cfg := testConfig()
	gatewayClass := &gatewayv1.GatewayClass{
		ObjectMeta: metav1.ObjectMeta{Name: "openstack", Generation: 1},
		Spec:       gatewayv1.GatewayClassSpec{ControllerName: cfg.ControllerName},
	}
	gateway := &gatewayv1.Gateway{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "edge", UID: "gateway-uid", Generation: 1},
		Spec: gatewayv1.GatewaySpec{
			GatewayClassName: "openstack",
			Listeners:        []gatewayv1.Listener{{Name: "http", Protocol: gatewayv1.HTTPProtocolType, Port: 80}},
		},
	}
	cachedClient := indexedFakeClientBuilder(testScheme(t), cfg).
		WithStatusSubresource(gateway).
		WithObjects(gatewayClass, gateway).
		Build()
	liveReader := &controllertest.VersionReader{Reader: cachedClient, MixedBundle: true}
	provider := &recordingProvider{}
	reconciler := newTestReconciler(Reconciler{
		Client: cachedClient, APIReader: liveReader,
		Coordinator: &graph.Coordinator{}, Config: cfg,
	}, provider)

	result, err := reconciler.Reconcile(context.Background(), ctrl.Request{
		NamespacedName: client.ObjectKeyFromObject(gateway),
	})
	if err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}
	if result.RequeueAfter == 0 {
		t.Fatal("live Gateway API version mismatch did not schedule a fallback recheck")
	}
	var got gatewayv1.Gateway
	if err := cachedClient.Get(context.Background(), client.ObjectKeyFromObject(gateway), &got); err != nil {
		t.Fatal(err)
	}
	if controller.GatewayHasControllerBinding(cfg, &got) {
		t.Fatalf("Gateway binding = finalizers %#v, annotations %#v; want none", got.Finalizers, got.Annotations)
	}
	if len(provider.GatewaySpecs()) != 0 || len(provider.DeletedGateways()) != 0 {
		t.Fatalf("provider calls = ensures %d, deletes %d; want none", len(provider.GatewaySpecs()), len(provider.DeletedGateways()))
	}
}

func TestGatewayReconcileChecksLiveVersionBeforeReplacementCleanup(t *testing.T) {
	cfg := testConfig()
	gatewayClass := &gatewayv1.GatewayClass{
		ObjectMeta: metav1.ObjectMeta{Name: "openstack", Generation: 1},
		Spec:       gatewayv1.GatewayClassSpec{ControllerName: cfg.ControllerName},
	}
	gateway := programmedTestGateway(cfg)
	gateway.Spec.Listeners[0].Port = 443
	cachedClient := indexedFakeClientBuilder(testScheme(t), cfg).
		WithStatusSubresource(gateway).
		WithObjects(gatewayClass, gateway).
		Build()
	liveReader := &controllertest.VersionReader{Reader: cachedClient, MixedBundle: true}
	provider := &recordingProvider{}
	reconciler := newTestReconciler(Reconciler{
		Client: cachedClient, APIReader: liveReader,
		Coordinator: &graph.Coordinator{}, Config: cfg,
	}, provider)

	if _, err := reconciler.Reconcile(context.Background(), ctrl.Request{
		NamespacedName: client.ObjectKeyFromObject(gateway),
	}); err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}
	if len(provider.DeletedGateways()) != 0 || len(provider.GatewaySpecs()) != 0 {
		t.Fatalf("provider calls = deletes %d, ensures %d; want none", len(provider.DeletedGateways()), len(provider.GatewaySpecs()))
	}
	var got gatewayv1.Gateway
	if err := cachedClient.Get(context.Background(), client.ObjectKeyFromObject(gateway), &got); err != nil {
		t.Fatal(err)
	}
	if !controller.GatewayHasControllerBinding(cfg, &got) {
		t.Fatal("Gateway replacement cleanup removed the stored binding during a CRD version mismatch")
	}
}

func TestGatewayCleanupRechecksControllerHandoffWithSupportedBundle(t *testing.T) {
	cfg := testConfig()
	cachedClass := &gatewayv1.GatewayClass{
		ObjectMeta: metav1.ObjectMeta{Name: "openstack", Generation: 2},
		Spec:       gatewayv1.GatewayClassSpec{ControllerName: "other.example/controller"},
	}
	liveClass := cachedClass.DeepCopy()
	liveClass.Spec.ControllerName = cfg.ControllerName
	SetCondition(&liveClass.Status.Conditions, Condition(
		string(gatewayv1.GatewayClassConditionStatusSupportedVersion),
		metav1.ConditionTrue,
		string(gatewayv1.GatewayClassReasonSupportedVersion),
		"Gateway API version is supported",
		liveClass.Generation,
	))
	gateway := programmedTestGateway(cfg)
	cachedClient := indexedFakeClientBuilder(testScheme(t), cfg).
		WithStatusSubresource(gateway).
		WithObjects(cachedClass, gateway).
		Build()
	liveReader := &controllertest.VersionReader{Reader: cachedClient, GatewayClass: liveClass}
	provider := &recordingProvider{}
	reconciler := newTestReconciler(Reconciler{
		Client: cachedClient, APIReader: liveReader,
		Coordinator: &graph.Coordinator{}, Config: cfg,
	}, provider)

	_, err := reconciler.Reconcile(context.Background(), ctrl.Request{
		NamespacedName: client.ObjectKeyFromObject(gateway),
	})
	if !errors.Is(err, errGatewayChanged) {
		t.Fatalf("Reconcile() error = %v, want %v", err, errGatewayChanged)
	}
	if len(provider.DeletedGateways()) != 0 {
		t.Fatalf("Gateway Delete requests = %d, want 0", len(provider.DeletedGateways()))
	}
}

func TestGatewayBindingChecksLiveControllerOwnership(t *testing.T) {
	cfg := testConfig()
	cachedClass := &gatewayv1.GatewayClass{
		ObjectMeta: metav1.ObjectMeta{Name: "openstack", Generation: 1},
		Spec:       gatewayv1.GatewayClassSpec{ControllerName: cfg.ControllerName},
	}
	liveClass := cachedClass.DeepCopy()
	liveClass.Spec.ControllerName = "other.example/controller"
	gateway := &gatewayv1.Gateway{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "edge", UID: "gateway-uid", Generation: 1},
		Spec: gatewayv1.GatewaySpec{
			GatewayClassName: "openstack",
			Listeners:        []gatewayv1.Listener{{Name: "http", Protocol: gatewayv1.HTTPProtocolType, Port: 80}},
		},
	}
	kubeClient := indexedFakeClientBuilder(testScheme(t), cfg).
		WithStatusSubresource(gateway).
		WithObjects(cachedClass, gateway).
		Build()
	liveReader := &controllertest.VersionReader{Reader: kubeClient, GatewayClass: liveClass}
	reconciler := newTestReconciler(Reconciler{
		Client: kubeClient, APIReader: liveReader,
		Coordinator: &graph.Coordinator{}, Config: cfg,
	}, &recordingProvider{})

	_, err := reconciler.Reconcile(context.Background(), ctrl.Request{
		NamespacedName: client.ObjectKeyFromObject(gateway),
	})
	if !errors.Is(err, errGatewayChanged) {
		t.Fatalf("Reconcile() error = %v, want %v", err, errGatewayChanged)
	}
	var got gatewayv1.Gateway
	if err := kubeClient.Get(context.Background(), client.ObjectKeyFromObject(gateway), &got); err != nil {
		t.Fatal(err)
	}
	if controller.GatewayHasControllerBinding(cfg, &got) {
		t.Fatal("Gateway received a binding after live controller handoff")
	}
}

func TestGatewayProviderMutationRechecksControllerOwnership(t *testing.T) {
	cfg := testConfig()
	gatewayClass := &gatewayv1.GatewayClass{
		ObjectMeta: metav1.ObjectMeta{Name: "openstack", Generation: 1},
		Spec:       gatewayv1.GatewayClassSpec{ControllerName: cfg.ControllerName},
	}
	foreignClass := gatewayClass.DeepCopy()
	foreignClass.Spec.ControllerName = "other.example/controller"
	gateway := programmedTestGateway(cfg)
	kubeClient := indexedFakeClientBuilder(testScheme(t), cfg).
		WithObjects(gatewayClass, gateway).
		Build()
	liveReader := &controllertest.GatewayClassAfterFirstRead{Reader: kubeClient, GatewayClass: foreignClass}
	provider := &recordingProvider{}
	reconciler := newTestReconciler(Reconciler{
		Client: kubeClient, APIReader: liveReader,
		Coordinator: &graph.Coordinator{}, Config: cfg,
	}, provider)

	if _, err := reconciler.ensureGateway(context.Background(), gateway); !errors.Is(err, errGatewayChanged) {
		t.Fatalf("ensureGateway() error = %v, want %v", err, errGatewayChanged)
	}
	if len(provider.GatewaySpecs()) != 0 {
		t.Fatalf("Gateway Ensure requests = %d, want 0 after live controller handoff", len(provider.GatewaySpecs()))
	}
}

func TestGatewayProviderMutationRechecksBinding(t *testing.T) {
	cfg := testConfig()
	gatewayClass := &gatewayv1.GatewayClass{
		ObjectMeta: metav1.ObjectMeta{Name: "openstack", Generation: 1},
		Spec:       gatewayv1.GatewayClassSpec{ControllerName: cfg.ControllerName},
	}
	gateway := programmedTestGateway(cfg)
	changedGateway := gateway.DeepCopy()
	changedGateway.Annotations[cfg.GatewayProjectIDAnnotation()] = "changed-project"
	kubeClient := indexedFakeClientBuilder(testScheme(t), cfg).
		WithObjects(gatewayClass, gateway).
		Build()
	liveReader := &controllertest.GatewayAfterFirstRead{Reader: kubeClient, Gateway: changedGateway}
	provider := &recordingProvider{}
	reconciler := newTestReconciler(Reconciler{
		Client: kubeClient, APIReader: liveReader,
		Coordinator: &graph.Coordinator{}, Config: cfg,
	}, provider)

	if _, err := reconciler.ensureGateway(context.Background(), gateway); !errors.Is(err, errGatewayChanged) {
		t.Fatalf("ensureGateway() error = %v, want %v", err, errGatewayChanged)
	}
	if len(provider.GatewaySpecs()) != 0 {
		t.Fatalf("Gateway Ensure requests = %d, want 0 after the binding changed", len(provider.GatewaySpecs()))
	}
}

func TestGatewayBindingMutationRechecksControllerOwnership(t *testing.T) {
	cfg := testConfig()
	gatewayClass := &gatewayv1.GatewayClass{
		ObjectMeta: metav1.ObjectMeta{Name: "openstack", Generation: 1},
		Spec:       gatewayv1.GatewayClassSpec{ControllerName: cfg.ControllerName},
	}
	foreignClass := gatewayClass.DeepCopy()
	foreignClass.Spec.ControllerName = "other.example/controller"
	gateway := &gatewayv1.Gateway{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "edge", UID: "gateway-uid", Generation: 1},
		Spec: gatewayv1.GatewaySpec{
			GatewayClassName: "openstack",
			Listeners:        []gatewayv1.Listener{{Name: "http", Protocol: gatewayv1.HTTPProtocolType, Port: 80}},
		},
	}
	kubeClient := indexedFakeClientBuilder(testScheme(t), cfg).
		WithObjects(gatewayClass, gateway).
		Build()
	liveReader := &controllertest.GatewayClassAfterFirstRead{Reader: kubeClient, GatewayClass: foreignClass}
	reconciler := newTestReconciler(Reconciler{
		Client: kubeClient, APIReader: liveReader,
		Coordinator: &graph.Coordinator{}, Config: cfg,
	}, &recordingProvider{})

	if err := reconciler.bindGateway(context.Background(), gateway); !errors.Is(err, errGatewayChanged) {
		t.Fatalf("bindGateway() error = %v, want %v", err, errGatewayChanged)
	}
	var got gatewayv1.Gateway
	if err := kubeClient.Get(context.Background(), client.ObjectKeyFromObject(gateway), &got); err != nil {
		t.Fatal(err)
	}
	if controller.GatewayHasControllerBinding(cfg, &got) {
		t.Fatal("Gateway received a binding after live controller handoff")
	}
}

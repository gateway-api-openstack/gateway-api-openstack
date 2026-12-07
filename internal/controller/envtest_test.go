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
	"context"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/controller-runtime/pkg/event"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	configv1alpha1 "github.com/gateway-api-openstack/gateway-api-openstack/api/v1alpha1"
	"github.com/gateway-api-openstack/gateway-api-openstack/internal/cloud"
	"github.com/gateway-api-openstack/gateway-api-openstack/internal/controller"
	"github.com/gateway-api-openstack/gateway-api-openstack/internal/controller/gatewayclass"
	"github.com/gateway-api-openstack/gateway-api-openstack/internal/controller/graph"
	httproutecontroller "github.com/gateway-api-openstack/gateway-api-openstack/internal/controller/httproute"
)

const envtestWaitTimeout = 15 * time.Second

func TestControllerEnvtest(t *testing.T) {
	assetsDirectory := requiredEnvtestDirectory(t, "KUBEBUILDER_ASSETS")
	for _, binary := range []string{"kube-apiserver", "etcd", "kubectl"} {
		if _, err := os.Stat(filepath.Join(assetsDirectory, binary)); err != nil {
			t.Fatalf("read envtest binary %q: %v", binary, err)
		}
	}
	crdDirectory := requiredEnvtestDirectory(t, "GATEWAY_API_CRD_PATH")
	scheme := testScheme(t)

	testEnvironment := &envtest.Environment{
		Scheme:                   scheme,
		CRDDirectoryPaths:        []string{crdDirectory, "../../config/crd"},
		ErrorIfCRDPathMissing:    true,
		DownloadBinaryAssets:     false,
		BinaryAssetsDirectory:    assetsDirectory,
		ControlPlaneStartTimeout: time.Minute,
		ControlPlaneStopTimeout:  time.Minute,
		AttachControlPlaneOutput: false,
	}
	restConfig, err := testEnvironment.Start()
	if err != nil {
		t.Fatalf("start envtest control plane: %v", err)
	}
	t.Cleanup(func() {
		if err := testEnvironment.Stop(); err != nil {
			t.Errorf("stop envtest control plane: %v", err)
		}
	})

	manager, err := ctrl.NewManager(restConfig, ctrl.Options{
		Scheme:                 scheme,
		Metrics:                metricsserver.Options{BindAddress: "0"},
		HealthProbeBindAddress: "0",
	})
	if err != nil {
		t.Fatalf("create envtest manager: %v", err)
	}
	config := testConfig()
	if err := controller.SetupIndexes(t.Context(), manager.GetFieldIndexer(), config); err != nil {
		t.Fatalf("set up controller indexes: %v", err)
	}

	managerContext, stopManager := context.WithCancel(context.Background())
	managerResult := make(chan error, 1)
	go func() {
		managerResult <- manager.Start(managerContext)
	}()
	t.Cleanup(func() {
		stopManager()
		select {
		case err := <-managerResult:
			if err != nil {
				t.Errorf("stop envtest manager: %v", err)
			}
		case <-time.After(time.Minute):
			t.Error("envtest manager did not stop")
		}
	})
	if synced := manager.GetCache().WaitForCacheSync(t.Context()); !synced {
		select {
		case err := <-managerResult:
			t.Fatalf("start envtest manager: %v", err)
		default:
			t.Fatal("envtest manager cache did not sync")
		}
	}

	apiClient, err := client.New(restConfig, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatalf("create envtest API client: %v", err)
	}
	cacheClient := manager.GetClient()
	namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "controller-envtest"}}
	if err := apiClient.Create(t.Context(), namespace); err != nil {
		t.Fatalf("create test Namespace: %v", err)
	}
	t.Run("Cleanup UID precondition", func(t *testing.T) {
		testCleanupUIDPrecondition(t, apiClient, namespace.Name)
	})

	// These phases share one API server scenario. Each phase leaves the durable
	// state that the next phase needs to exercise.
	testClassConfigurationAPIServer(t, apiClient)
	testServicePortUpdatePredicate(t, apiClient, namespace.Name)
	gatewayClass := createEnvtestGatewayClass(t, apiClient, cacheClient, config)
	testGatewayClassStatusSubresource(t, apiClient, cacheClient, config, gatewayClass)
	t.Run("Gateway API bundle mismatch", func(t *testing.T) {
		testGatewayAPIBundleMismatch(t, apiClient, cacheClient, config, namespace.Name, gatewayClass.Name)
	})
	t.Run("Gateway certificate inputs", func(t *testing.T) {
		testGatewayCertificateInputs(t, apiClient, cacheClient, config, gatewayClass.Name)
	})
	testGatewayBindingConflict(t, apiClient, cacheClient, config, namespace.Name, gatewayClass.Name)

	gateway := createEnvtestGateway(t, apiClient, cacheClient, namespace.Name, "edge", gatewayClass.Name)
	testGatewayBindingCheckpoint(t, apiClient, cacheClient, config, gateway)
	testGatewayTopologySnapshot(t, apiClient, cacheClient, config, gateway)
	testCacheFieldIndexes(t, apiClient, cacheClient, gateway)
	t.Run("HTTPRoute reference index updates", func(t *testing.T) {
		testHTTPRouteReferenceIndexUpdates(t, apiClient, cacheClient)
	})
	t.Run("HTTPRoute binding conflicts and indexes", func(t *testing.T) {
		testHTTPRouteBindingConflictsAndIndexes(t, apiClient, cacheClient, config)
	})
	testGraphWriterTriggerEquivalence(t, apiClient, cacheClient, config, gateway)
	t.Run("HTTPRoute redirect transitions", func(t *testing.T) {
		testHTTPRouteRedirectTransitions(t, apiClient, cacheClient, config, gateway)
	})
	testFinalizersWithNewReconciler(t, apiClient, cacheClient, config, gatewayClass, gateway)
	t.Run("GatewayClass topology isolation", func(t *testing.T) {
		testGatewayClassTopologyIsolation(t, apiClient, cacheClient, config)
	})
	t.Run("Gateway dependency watches", func(t *testing.T) {
		testGatewayDependencyWatches(t, restConfig)
	})
}

func requiredEnvtestDirectory(t *testing.T, environmentName string) string {
	t.Helper()
	directory := os.Getenv(environmentName)
	if directory == "" {
		t.Fatalf("%s is required; prepare assets with make envtest-assets and run make test-envtest", environmentName)
	}
	info, err := os.Stat(directory)
	if err != nil {
		t.Fatalf("read directory from %s: %v", environmentName, err)
	}
	if !info.IsDir() {
		t.Fatalf("%s path %q is not a directory", environmentName, directory)
	}
	return directory
}

func createEnvtestGatewayClass(
	t *testing.T,
	apiClient client.Client,
	cacheClient client.Client,
	config controller.Config,
) *gatewayv1.GatewayClass {
	t.Helper()
	parameters := envtestClassParameters("openstack-envtest")
	if err := apiClient.Create(t.Context(), parameters); err != nil {
		t.Fatalf("create class parameters: %v", err)
	}
	gatewayClass := &gatewayv1.GatewayClass{
		ObjectMeta: metav1.ObjectMeta{Name: "openstack-envtest"},
		Spec: gatewayv1.GatewayClassSpec{
			ControllerName: config.ControllerName,
			ParametersRef:  &gatewayv1.ParametersReference{Group: configv1alpha1.GroupName, Kind: configv1alpha1.GatewayClassConfigKind, Name: parameters.Name},
		},
	}
	if err := apiClient.Create(t.Context(), gatewayClass); err != nil {
		t.Fatalf("create GatewayClass: %v", err)
	}

	current := &gatewayv1.GatewayClass{}
	if err := apiClient.Get(t.Context(), client.ObjectKeyFromObject(gatewayClass), current); err != nil {
		t.Fatalf("get GatewayClass for status seed: %v", err)
	}
	current.Status.Conditions = []metav1.Condition{{
		Type:               "example.net/ExternalReady",
		Status:             metav1.ConditionTrue,
		Reason:             "ExternalController",
		Message:            "Preserve this condition",
		ObservedGeneration: current.Generation,
		LastTransitionTime: metav1.Now(),
	}}
	if err := apiClient.Status().Update(t.Context(), current); err != nil {
		t.Fatalf("seed GatewayClass status: %v", err)
	}
	waitForGatewayClassResourceVersion(t, cacheClient, current.Name, current.ResourceVersion)
	return current
}

func testGatewayClassStatusSubresource(
	t *testing.T,
	apiClient client.Client,
	cacheClient client.Client,
	config controller.Config,
	gatewayClass *gatewayv1.GatewayClass,
) {
	t.Helper()
	beforeResourceVersion := gatewayClass.ResourceVersion
	reconciler := &gatewayclass.Reconciler{
		Client:           cacheClient,
		APIReader:        apiClient,
		TopologyResolver: &recordingProvider{},
		Config:           config,
	}
	request := ctrl.Request{NamespacedName: types.NamespacedName{Name: gatewayClass.Name}}
	if _, err := reconciler.Reconcile(t.Context(), request); err != nil {
		t.Fatalf("reconcile GatewayClass: %v", err)
	}

	current := &gatewayv1.GatewayClass{}
	if err := apiClient.Get(t.Context(), client.ObjectKeyFromObject(gatewayClass), current); err != nil {
		t.Fatalf("get reconciled GatewayClass: %v", err)
	}
	if current.ResourceVersion == beforeResourceVersion {
		t.Fatal("GatewayClass status patch did not advance resourceVersion")
	}
	if current.Spec.ControllerName != config.ControllerName {
		t.Fatalf("GatewayClass controllerName = %q, want %q", current.Spec.ControllerName, config.ControllerName)
	}
	accepted := meta.FindStatusCondition(current.Status.Conditions, string(gatewayv1.GatewayClassConditionStatusAccepted))
	if accepted == nil || accepted.Status != metav1.ConditionTrue || accepted.ObservedGeneration != current.Generation {
		t.Fatalf("GatewayClass Accepted condition = %#v", accepted)
	}
	supportedVersion := meta.FindStatusCondition(current.Status.Conditions, string(gatewayv1.GatewayClassConditionStatusSupportedVersion))
	if supportedVersion == nil || supportedVersion.Status != metav1.ConditionTrue {
		t.Fatalf("GatewayClass SupportedVersion condition = %#v", supportedVersion)
	}
	if external := meta.FindStatusCondition(current.Status.Conditions, "example.net/ExternalReady"); external == nil || external.Reason != "ExternalController" {
		t.Fatalf("foreign GatewayClass condition was not preserved: %#v", external)
	}

	waitForGatewayClassResourceVersion(t, cacheClient, current.Name, current.ResourceVersion)
	convergedResourceVersion := current.ResourceVersion
	if _, err := reconciler.Reconcile(t.Context(), request); err != nil {
		t.Fatalf("reconcile converged GatewayClass: %v", err)
	}
	if err := apiClient.Get(t.Context(), client.ObjectKeyFromObject(current), current); err != nil {
		t.Fatalf("get converged GatewayClass: %v", err)
	}
	if current.ResourceVersion != convergedResourceVersion {
		t.Fatalf("converged GatewayClass resourceVersion = %s, want %s", current.ResourceVersion, convergedResourceVersion)
	}
	*gatewayClass = *current
}

func createEnvtestGateway(
	t *testing.T,
	apiClient client.Client,
	cacheClient client.Client,
	namespace string,
	name string,
	className string,
) *gatewayv1.Gateway {
	t.Helper()
	gateway := &gatewayv1.Gateway{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name},
		Spec: gatewayv1.GatewaySpec{
			GatewayClassName: gatewayv1.ObjectName(className),
			Listeners: []gatewayv1.Listener{{
				Name:     "http",
				Protocol: gatewayv1.HTTPProtocolType,
				Port:     80,
			}},
		},
	}
	if err := apiClient.Create(t.Context(), gateway); err != nil {
		t.Fatalf("create Gateway: %v", err)
	}
	waitForGatewayResourceVersion(t, cacheClient, client.ObjectKeyFromObject(gateway), gateway.ResourceVersion, false)
	return gateway
}

func testGatewayBindingConflict(
	t *testing.T,
	apiClient client.Client,
	cacheClient client.Client,
	config controller.Config,
	namespace string,
	className string,
) {
	t.Helper()
	gateway := createEnvtestGateway(t, apiClient, cacheClient, namespace, "binding-conflict", className)
	provider := &recordingProvider{}
	conflictClient := &gatewayBindingConflictClient{
		Client:    cacheClient,
		apiClient: apiClient,
		key:       client.ObjectKeyFromObject(gateway),
		config:    config,
	}
	reconciler := newEnvtestGatewayReconciler(conflictClient, apiClient, provider, config)
	request := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(gateway)}
	_, err := reconciler.Reconcile(t.Context(), request)
	if !apierrors.IsConflict(err) {
		t.Fatalf("Gateway binding error = %v, want resourceVersion conflict", err)
	}
	if !conflictClient.injected {
		t.Fatal("binding test did not submit a stale patch to the API server")
	}
	if len(provider.GatewaySpecs()) != 0 || len(provider.DeletedGateways()) != 0 {
		t.Fatalf("provider mutations after binding conflict = ensures %d, deletes %d", len(provider.GatewaySpecs()), len(provider.DeletedGateways()))
	}

	current := &gatewayv1.Gateway{}
	if err := apiClient.Get(t.Context(), client.ObjectKeyFromObject(gateway), current); err != nil {
		t.Fatalf("get Gateway after binding conflict: %v", err)
	}
	if current.Annotations["example.net/external-writer"] != "preserve" {
		t.Fatalf("external annotation = %q, want preserve", current.Annotations["example.net/external-writer"])
	}
	if controllerutil.ContainsFinalizer(current, config.GatewayFinalizer()) ||
		current.Annotations[config.GatewayClusterIDAnnotation()] != "" ||
		current.Annotations[config.GatewayProjectIDAnnotation()] != "" {
		t.Fatalf("stale binding was persisted: finalizers %#v, annotations %#v", current.Finalizers, current.Annotations)
	}
	if err := apiClient.Delete(t.Context(), current); err != nil {
		t.Fatalf("delete conflict test Gateway: %v", err)
	}
	waitForGatewayDeletion(t, cacheClient, client.ObjectKeyFromObject(current))
}

func testGatewayBindingCheckpoint(
	t *testing.T,
	apiClient client.Client,
	cacheClient client.Client,
	config controller.Config,
	gateway *gatewayv1.Gateway,
) {
	t.Helper()
	provider := &recordingProvider{}
	reconciler := newEnvtestGatewayReconciler(cacheClient, apiClient, provider, config)
	request := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(gateway)}
	result, err := reconciler.Reconcile(t.Context(), request)
	if err != nil {
		t.Fatalf("reconcile Gateway binding checkpoint: %v", err)
	}
	if result != (ctrl.Result{Requeue: true}) {
		t.Fatalf("Gateway binding result = %#v, want immediate requeue", result)
	}
	if len(provider.GatewaySpecs()) != 0 || len(provider.DeletedGateways()) != 0 {
		t.Fatalf("provider mutations before binding checkpoint = ensures %d, deletes %d", len(provider.GatewaySpecs()), len(provider.DeletedGateways()))
	}

	current := &gatewayv1.Gateway{}
	if err := apiClient.Get(t.Context(), client.ObjectKeyFromObject(gateway), current); err != nil {
		t.Fatalf("get bound Gateway: %v", err)
	}
	if !controllerutil.ContainsFinalizer(current, config.GatewayFinalizer()) {
		t.Fatal("Gateway finalizer was not persisted")
	}
	if current.Annotations[config.GatewayClusterIDAnnotation()] != config.ClusterID ||
		current.Annotations[config.GatewayProjectIDAnnotation()] != config.OpenStackProjectID {
		t.Fatalf("Gateway binding annotations = %#v", current.Annotations)
	}
	waitForGatewayResourceVersion(t, cacheClient, client.ObjectKeyFromObject(current), current.ResourceVersion, false)
	result, err = reconciler.Reconcile(t.Context(), request)
	if err != nil || result != (ctrl.Result{Requeue: true}) || len(provider.GatewaySpecs()) != 0 {
		t.Fatalf("initial Gateway status checkpoint: result=%#v error=%v provider calls=%d", result, err, len(provider.GatewaySpecs()))
	}
	if err := apiClient.Get(t.Context(), client.ObjectKeyFromObject(gateway), current); err != nil {
		t.Fatal(err)
	}
	waitForGatewayResourceVersion(t, cacheClient, client.ObjectKeyFromObject(current), current.ResourceVersion, false)
	*gateway = *current
}

func testCacheFieldIndexes(
	t *testing.T,
	apiClient client.Client,
	cacheClient client.Client,
	gateway *gatewayv1.Gateway,
) {
	t.Helper()
	parentKey := client.ObjectKeyFromObject(gateway).String()
	var gateways gatewayv1.GatewayList
	if err := cacheClient.List(t.Context(), &gateways, client.MatchingFields{
		controller.IndexGatewayByClass: string(gateway.Spec.GatewayClassName),
	}); err != nil {
		t.Fatalf("list Gateways through class index: %v", err)
	}
	if len(gateways.Items) != 1 || gateways.Items[0].Name != gateway.Name {
		t.Fatalf("class index returned Gateways %#v", objectNames(gateways.Items))
	}

	route := envtestHTTPRoute(gateway.Namespace, "api", gateway.Name, "backend")
	unrelated := envtestHTTPRoute(gateway.Namespace, "unrelated", "other", "other-backend")
	if err := apiClient.Create(t.Context(), route); err != nil {
		t.Fatalf("create indexed HTTPRoute: %v", err)
	}
	if err := apiClient.Create(t.Context(), unrelated); err != nil {
		t.Fatalf("create unrelated HTTPRoute: %v", err)
	}

	waitForIndexedHTTPRoute(t, cacheClient, controller.IndexHTTPRouteByParentGateway, parentKey, route.Name)
	waitForIndexedHTTPRoute(
		t,
		cacheClient,
		controller.IndexHTTPRouteByBackendService,
		client.ObjectKey{Namespace: route.Namespace, Name: "backend"}.String(),
		route.Name,
	)
}

func testFinalizersWithNewReconciler(
	t *testing.T,
	apiClient client.Client,
	cacheClient client.Client,
	config controller.Config,
	gatewayClass *gatewayv1.GatewayClass,
	gateway *gatewayv1.Gateway,
) {
	t.Helper()
	classReconciler := &gatewayclass.Reconciler{Client: cacheClient, APIReader: apiClient, TopologyResolver: &recordingProvider{}, Config: config}
	classRequest := ctrl.Request{NamespacedName: types.NamespacedName{Name: gatewayClass.Name}}
	if _, err := classReconciler.Reconcile(t.Context(), classRequest); err != nil {
		t.Fatalf("add GatewayClass reference finalizer: %v", err)
	}
	currentClass := &gatewayv1.GatewayClass{}
	if err := apiClient.Get(t.Context(), client.ObjectKeyFromObject(gatewayClass), currentClass); err != nil {
		t.Fatalf("get finalized GatewayClass: %v", err)
	}
	if !controllerutil.ContainsFinalizer(currentClass, gatewayv1.GatewayClassFinalizerGatewaysExist) {
		t.Fatal("GatewayClass reference finalizer was not persisted through the cache index")
	}
	waitForGatewayClassResourceVersion(t, cacheClient, currentClass.Name, currentClass.ResourceVersion)
	if err := apiClient.Delete(t.Context(), currentClass); err != nil {
		t.Fatalf("delete GatewayClass: %v", err)
	}
	waitForGatewayClassDeletionTimestamp(t, cacheClient, currentClass.Name)

	if err := apiClient.Delete(t.Context(), gateway); err != nil {
		t.Fatalf("delete Gateway: %v", err)
	}
	waitForGatewayResourceVersion(t, cacheClient, client.ObjectKeyFromObject(gateway), "", true)

	progressing := cloud.ProgressingOutcome("OpenStack cleanup is progressing", time.Second)
	provider := &recordingProvider{}
	provider.Respond = func(_ context.Context, spec cloud.GatewayGraphSpec) (cloud.GatewayGraphResult, error) {
		if spec.Gateway.Disposition != cloud.GraphDelete {
			t.Fatalf("cleanup requested Gateway disposition %s", spec.Gateway.Disposition)
		}
		return cloud.GatewayGraphResult{Outcome: progressing, Gateway: cloud.GatewayResult{Outcome: progressing}}, nil
	}
	firstReconciler := newEnvtestGatewayReconciler(cacheClient, apiClient, provider, config)
	request := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(gateway)}
	result, err := firstReconciler.Reconcile(t.Context(), request)
	if err != nil {
		t.Fatalf("observe progressing Gateway finalization: %v", err)
	}
	if result.RequeueAfter <= 0 {
		t.Fatalf("progressing Gateway finalization result = %#v", result)
	}
	currentGateway := &gatewayv1.Gateway{}
	if err := apiClient.Get(t.Context(), client.ObjectKeyFromObject(gateway), currentGateway); err != nil {
		t.Fatalf("get progressing Gateway deletion: %v", err)
	}
	if !controllerutil.ContainsFinalizer(currentGateway, config.GatewayFinalizer()) ||
		currentGateway.Annotations[config.GatewayClusterIDAnnotation()] == "" {
		t.Fatalf("progressing deletion dropped Gateway ownership: finalizers %#v, annotations %#v", currentGateway.Finalizers, currentGateway.Annotations)
	}

	provider.Respond = nil
	secondReconciler := newEnvtestGatewayReconciler(cacheClient, apiClient, provider, config)
	if _, err := secondReconciler.Reconcile(t.Context(), request); err != nil {
		t.Fatalf("resume Gateway finalization with a new reconciler: %v", err)
	}
	if len(provider.DeletedGateways()) != 2 {
		t.Fatalf("DeleteGateway calls = %d, want 2", len(provider.DeletedGateways()))
	}
	if provider.DeletedGateways()[0] != provider.DeletedGateways()[1] ||
		provider.DeletedGateways()[0].GatewayUID != string(gateway.UID) {
		t.Fatalf("Gateway deletion identities = %#v", provider.DeletedGateways())
	}
	waitForGatewayDeletion(t, apiClient, client.ObjectKeyFromObject(gateway))
	waitForGatewayClassIndexEmpty(t, cacheClient, gatewayClass.Name)

	if _, err := classReconciler.Reconcile(t.Context(), classRequest); err != nil {
		t.Fatalf("remove GatewayClass reference finalizer: %v", err)
	}
	waitForGatewayClassDeletion(t, apiClient, currentClass.Name)
}

type gatewayBindingConflictClient struct {
	client.Client
	apiClient client.Client
	key       client.ObjectKey
	config    controller.Config
	once      sync.Once
	injected  bool
	err       error
}

func (c *gatewayBindingConflictClient) Patch(
	ctx context.Context,
	object client.Object,
	patch client.Patch,
	options ...client.PatchOption,
) error {
	gateway, ok := object.(*gatewayv1.Gateway)
	if !ok || client.ObjectKeyFromObject(gateway) != c.key ||
		!controllerutil.ContainsFinalizer(gateway, c.config.GatewayFinalizer()) {
		return c.Client.Patch(ctx, object, patch, options...)
	}
	c.once.Do(func() {
		current := &gatewayv1.Gateway{}
		if err := c.apiClient.Get(ctx, c.key, current); err != nil {
			c.err = err
			return
		}
		if current.Annotations == nil {
			current.Annotations = map[string]string{}
		}
		current.Annotations["example.net/external-writer"] = "preserve"
		c.err = c.apiClient.Update(ctx, current)
		c.injected = c.err == nil
	})
	if c.err != nil {
		return c.err
	}
	return c.Client.Patch(ctx, object, patch, options...)
}

func envtestHTTPRoute(namespace, name, parent, backend string) *gatewayv1.HTTPRoute {
	port := gatewayv1.PortNumber(80)
	return &gatewayv1.HTTPRoute{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name},
		Spec: gatewayv1.HTTPRouteSpec{
			CommonRouteSpec: gatewayv1.CommonRouteSpec{ParentRefs: []gatewayv1.ParentReference{{
				Name: gatewayv1.ObjectName(parent),
			}}},
			Rules: []gatewayv1.HTTPRouteRule{{BackendRefs: []gatewayv1.HTTPBackendRef{{
				BackendRef: gatewayv1.BackendRef{BackendObjectReference: gatewayv1.BackendObjectReference{
					Name: gatewayv1.ObjectName(backend),
					Port: &port,
				}},
			}}}},
		},
	}
}

func waitForGatewayClassResourceVersion(t *testing.T, reader client.Reader, name, resourceVersion string) {
	t.Helper()
	waitForEnvtest(t, func(ctx context.Context) (bool, error) {
		current := &gatewayv1.GatewayClass{}
		if err := reader.Get(ctx, client.ObjectKey{Name: name}, current); err != nil {
			return false, client.IgnoreNotFound(err)
		}
		return current.ResourceVersion == resourceVersion, nil
	})
}

func waitForGatewayClassDeletionTimestamp(t *testing.T, reader client.Reader, name string) {
	t.Helper()
	waitForEnvtest(t, func(ctx context.Context) (bool, error) {
		current := &gatewayv1.GatewayClass{}
		if err := reader.Get(ctx, client.ObjectKey{Name: name}, current); err != nil {
			return false, client.IgnoreNotFound(err)
		}
		return !current.DeletionTimestamp.IsZero(), nil
	})
}

func waitForGatewayClassIndexEmpty(t *testing.T, reader client.Reader, className string) {
	t.Helper()
	waitForEnvtest(t, func(ctx context.Context) (bool, error) {
		var gateways gatewayv1.GatewayList
		if err := reader.List(ctx, &gateways, client.MatchingFields{controller.IndexGatewayByClass: className}); err != nil {
			return false, err
		}
		return len(gateways.Items) == 0, nil
	})
}

func waitForGatewayClassDeletion(t *testing.T, reader client.Reader, name string) {
	t.Helper()
	waitForEnvtest(t, func(ctx context.Context) (bool, error) {
		err := reader.Get(ctx, client.ObjectKey{Name: name}, &gatewayv1.GatewayClass{})
		return apierrors.IsNotFound(err), client.IgnoreNotFound(err)
	})
}

func waitForGatewayResourceVersion(
	t *testing.T,
	reader client.Reader,
	key client.ObjectKey,
	resourceVersion string,
	wantDeleting bool,
) {
	t.Helper()
	waitForEnvtest(t, func(ctx context.Context) (bool, error) {
		current := &gatewayv1.Gateway{}
		if err := reader.Get(ctx, key, current); err != nil {
			return false, client.IgnoreNotFound(err)
		}
		if wantDeleting {
			return !current.DeletionTimestamp.IsZero(), nil
		}
		return current.ResourceVersion == resourceVersion, nil
	})
}

func waitForIndexedHTTPRoute(
	t *testing.T,
	reader client.Reader,
	field string,
	value string,
	wantName string,
) {
	t.Helper()
	waitForEnvtest(t, func(ctx context.Context) (bool, error) {
		var routes gatewayv1.HTTPRouteList
		if err := reader.List(ctx, &routes, client.MatchingFields{field: value}); err != nil {
			return false, err
		}
		return len(routes.Items) == 1 && routes.Items[0].Name == wantName, nil
	})
}

func waitForGatewayDeletion(t *testing.T, reader client.Reader, key client.ObjectKey) {
	t.Helper()
	waitForEnvtest(t, func(ctx context.Context) (bool, error) {
		err := reader.Get(ctx, key, &gatewayv1.Gateway{})
		return apierrors.IsNotFound(err), client.IgnoreNotFound(err)
	})
}

func waitForEnvtest(t *testing.T, condition wait.ConditionWithContextFunc) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), envtestWaitTimeout)
	defer cancel()
	if err := wait.PollUntilContextTimeout(ctx, 50*time.Millisecond, envtestWaitTimeout, true, condition); err != nil {
		t.Fatalf("wait for envtest state: %v", err)
	}
}

func objectNames(objects []gatewayv1.Gateway) []string {
	names := make([]string, 0, len(objects))
	for _, object := range objects {
		names = append(names, object.Namespace+"/"+object.Name)
	}
	return names
}

func envtestClassParameters(name string) *configv1alpha1.OpenStackGatewayClassConfig {
	return &configv1alpha1.OpenStackGatewayClassConfig{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec: configv1alpha1.OpenStackGatewayClassConfigSpec{
			VIPSubnet: configv1alpha1.ResourceReference{ID: "11111111-1111-1111-1111-111111111111"}, MemberSubnet: configv1alpha1.ResourceReference{ID: "22222222-2222-2222-2222-222222222222"},
		},
	}
}

func testClassConfigurationAPIServer(t *testing.T, apiClient client.Client) {
	t.Helper()
	parameters := envtestClassParameters("schema-defaults")
	if err := apiClient.Create(t.Context(), parameters); err != nil {
		t.Fatalf("create default class parameters: %v", err)
	}
	if parameters.Spec.MemberMode != configv1alpha1.MemberModeNodePort || parameters.Spec.NodeAddressType != "InternalIP" || parameters.Spec.FloatingIP.Mode != configv1alpha1.FloatingIPNone || parameters.Spec.HealthMonitor.Delay == nil || *parameters.Spec.HealthMonitor.Delay != 10 || parameters.Spec.HealthMonitor.Timeout == nil || *parameters.Spec.HealthMonitor.Timeout != 5 {
		t.Fatalf("API server defaults = %#v", parameters.Spec)
	}
	parameters.Spec.VIPSubnet.Name = "ambiguous"
	if err := apiClient.Update(t.Context(), parameters); !apierrors.IsInvalid(err) {
		t.Fatalf("mutually exclusive selector error = %v", err)
	}
	if err := apiClient.Get(t.Context(), client.ObjectKeyFromObject(parameters), parameters); err != nil {
		t.Fatal(err)
	}
	timeout := int32(10)
	parameters.Spec.HealthMonitor.Timeout = &timeout
	if err := apiClient.Update(t.Context(), parameters); !apierrors.IsInvalid(err) {
		t.Fatalf("health monitor CEL error = %v", err)
	}
	if err := apiClient.Get(t.Context(), client.ObjectKeyFromObject(parameters), parameters); err != nil {
		t.Fatal(err)
	}
	parameters.Spec.MemberMode = configv1alpha1.MemberModeEndpoint
	if err := apiClient.Update(t.Context(), parameters); err != nil {
		t.Fatalf("select Endpoint member mode: %v", err)
	}
	if parameters.Spec.MemberMode != configv1alpha1.MemberModeEndpoint || parameters.Spec.BackendSecurity.Mode != configv1alpha1.BackendUnmanaged {
		t.Fatalf("Endpoint configuration = %#v", parameters.Spec)
	}
	parameters.Spec.BackendSecurity = configv1alpha1.BackendSecurityConfig{
		Mode: configv1alpha1.BackendReferenced, Groups: []configv1alpha1.ResourceReference{{Name: "workers"}},
	}
	if err := apiClient.Update(t.Context(), parameters); !apierrors.IsInvalid(err) {
		t.Fatalf("Endpoint referenced backend CEL error = %v", err)
	}
	if err := apiClient.Delete(t.Context(), parameters); err != nil {
		t.Fatal(err)
	}
}

func testServicePortUpdatePredicate(t *testing.T, apiClient client.Client, namespace string) {
	t.Helper()
	service := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "service-port-update"},
		Spec: corev1.ServiceSpec{
			Ports: []corev1.ServicePort{{Name: "http", Port: 80}},
		},
	}
	if err := apiClient.Create(t.Context(), service); err != nil {
		t.Fatalf("create Service for predicate test: %v", err)
	}
	before := service.DeepCopy()
	service.Spec.Ports[0].Port = 8080
	if err := apiClient.Update(t.Context(), service); err != nil {
		t.Fatalf("update Service port: %v", err)
	}
	if service.Generation != before.Generation {
		t.Fatalf("Service generation changed from %d to %d", before.Generation, service.Generation)
	}
	if !controller.ServicePredicate().Update(event.UpdateEvent{ObjectOld: before, ObjectNew: service}) {
		t.Fatal("Service port update was ignored despite unchanged generation")
	}
	before = service.DeepCopy()
	service.Labels = map[string]string{"example.net/description": "changed"}
	if err := apiClient.Update(t.Context(), service); err != nil {
		t.Fatalf("update Service label: %v", err)
	}
	if controller.ServicePredicate().Update(event.UpdateEvent{ObjectOld: before, ObjectNew: service}) {
		t.Fatal("unrelated Service label update triggered reconciliation")
	}
	if err := apiClient.Delete(t.Context(), service); err != nil {
		t.Fatal(err)
	}
}

func testGatewayTopologySnapshot(t *testing.T, apiClient, cacheClient client.Client, config controller.Config, gateway *gatewayv1.Gateway) {
	t.Helper()
	before, err := controller.StoredGatewayTopology(config, gateway)
	if err != nil {
		t.Fatal(err)
	}
	if before.Topology.MemberMode != cloud.MemberModeNodePort {
		t.Fatalf("initial member mode = %s, want NodePort", before.Topology.MemberMode)
	}
	parameters := &configv1alpha1.OpenStackGatewayClassConfig{}
	if err := apiClient.Get(t.Context(), client.ObjectKey{Name: before.ParametersName}, parameters); err != nil {
		t.Fatal(err)
	}
	parameters.Spec.VIPSubnet.ID = "33333333-3333-3333-3333-333333333333"
	parameters.Spec.MemberMode = configv1alpha1.MemberModeEndpoint
	if err := apiClient.Update(t.Context(), parameters); err != nil {
		t.Fatal(err)
	}
	if err := apiClient.Delete(t.Context(), parameters); err != nil {
		t.Fatal(err)
	}
	classReconciler := &gatewayclass.Reconciler{Client: cacheClient, APIReader: apiClient, Config: config, TopologyResolver: &recordingProvider{}}
	classRequest := ctrl.Request{NamespacedName: types.NamespacedName{Name: string(gateway.Spec.GatewayClassName)}}
	currentClass := &gatewayv1.GatewayClass{}
	for range 2 {
		if _, err := classReconciler.Reconcile(t.Context(), classRequest); err != nil {
			t.Fatal(err)
		}
		if err := apiClient.Get(t.Context(), classRequest.NamespacedName, currentClass); err != nil {
			t.Fatal(err)
		}
		waitForGatewayClassResourceVersion(t, cacheClient, currentClass.Name, currentClass.ResourceVersion)
	}
	accepted := meta.FindStatusCondition(currentClass.Status.Conditions, string(gatewayv1.GatewayClassConditionStatusAccepted))
	if accepted == nil || accepted.Status != metav1.ConditionFalse || accepted.Reason != string(gatewayv1.GatewayClassReasonInvalidParameters) {
		t.Fatalf("missing parameters condition=%#v", accepted)
	}
	provider := &recordingProvider{}
	reconciler := newEnvtestGatewayReconciler(cacheClient, apiClient, provider, config)
	if _, err := reconciler.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(gateway)}); err != nil {
		t.Fatalf("reconcile after class parameters changed and disappeared: %v", err)
	}
	if len(provider.GatewaySpecs()) != 1 || provider.GatewaySpecs()[0].VIPSubnetID != before.Topology.VIPSubnetID {
		t.Fatalf("Gateway did not use persisted topology: %#v", provider.GatewaySpecs())
	}
	current := &gatewayv1.Gateway{}
	if err := apiClient.Get(t.Context(), client.ObjectKeyFromObject(gateway), current); err != nil {
		t.Fatal(err)
	}
	after, err := controller.StoredGatewayTopology(config, current)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("topology changed from %#v to %#v", before, after)
	}
	waitForGatewayResourceVersion(t, cacheClient, client.ObjectKeyFromObject(current), current.ResourceVersion, false)
	*gateway = *current
}

func testGraphWriterTriggerEquivalence(t *testing.T, apiClient, cacheClient client.Client, config controller.Config, gateway *gatewayv1.Gateway) {
	t.Helper()
	service := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: gateway.Namespace, Name: "backend"}, Spec: corev1.ServiceSpec{Type: corev1.ServiceTypeNodePort, Ports: []corev1.ServicePort{{Name: "http", Protocol: corev1.ProtocolTCP, Port: 80, NodePort: 31080}}}}
	if err := apiClient.Create(t.Context(), service); err != nil {
		t.Fatal(err)
	}
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "envtest-worker"}}
	if err := apiClient.Create(t.Context(), node); err != nil {
		t.Fatal(err)
	}
	node.Status.Addresses = []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: "10.0.0.11"}}
	node.Status.Conditions = []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue, Reason: "EnvtestReady", LastTransitionTime: metav1.Now()}}
	if err := apiClient.Status().Update(t.Context(), node); err != nil {
		t.Fatal(err)
	}
	ready := true
	endpointSlice := &discoveryv1.EndpointSlice{ObjectMeta: metav1.ObjectMeta{Namespace: gateway.Namespace, Name: "backend-endpoints", Labels: map[string]string{discoveryv1.LabelServiceName: service.Name}}, AddressType: discoveryv1.AddressTypeIPv4, Ports: []discoveryv1.EndpointPort{{Name: ptr.To("http"), Port: ptr.To(int32(80))}}, Endpoints: []discoveryv1.Endpoint{{Addresses: []string{"10.1.0.10"}, NodeName: &node.Name, Conditions: discoveryv1.EndpointConditions{Ready: &ready}}}}
	if err := apiClient.Create(t.Context(), endpointSlice); err != nil {
		t.Fatal(err)
	}
	for _, object := range []client.Object{service, node, endpointSlice} {
		waitForEnvtest(t, func(ctx context.Context) (bool, error) {
			cached := object.DeepCopyObject().(client.Object)
			err := cacheClient.Get(ctx, client.ObjectKeyFromObject(object), cached)
			return err == nil && cached.GetResourceVersion() == object.GetResourceVersion(), client.IgnoreNotFound(err)
		})
	}
	route := &gatewayv1.HTTPRoute{}
	routeKey := client.ObjectKey{Namespace: gateway.Namespace, Name: "api"}
	if err := apiClient.Get(t.Context(), routeKey, route); err != nil {
		t.Fatal(err)
	}
	provider := &recordingProvider{}
	gatewayReconciler := newEnvtestGatewayReconciler(cacheClient, apiClient, provider, config)
	writer := gatewayReconciler.Writer.(*graph.Writer)
	routeReconciler := writer.Routes.(*httproutecontroller.Reconciler)
	routeRequest := ctrl.Request{NamespacedName: routeKey}
	if _, err := routeReconciler.Reconcile(t.Context(), routeRequest); err != nil {
		t.Fatalf("bind real HTTPRoute: %v", err)
	}
	if len(provider.Calls) != 0 {
		t.Fatal("route binding mutated the cloud before persistence")
	}
	if err := apiClient.Get(t.Context(), routeKey, route); err != nil {
		t.Fatal(err)
	}
	binding, present, err := controller.StoredRouteBinding(config, route, string(gateway.UID))
	if err != nil || !present || binding.Lifecycle != controller.RouteAttached {
		t.Fatalf("route binding=%#v present=%t error=%v", binding, present, err)
	}
	waitForEnvtest(t, func(ctx context.Context) (bool, error) {
		cached := &gatewayv1.HTTPRoute{}
		err := cacheClient.Get(ctx, routeKey, cached)
		return err == nil && cached.ResourceVersion == route.ResourceVersion, client.IgnoreNotFound(err)
	})
	if _, err := gatewayReconciler.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(gateway)}); err != nil {
		t.Fatalf("Gateway-triggered complete graph: %v", err)
	}
	if err := apiClient.Get(t.Context(), client.ObjectKeyFromObject(gateway), gateway); err != nil {
		t.Fatal(err)
	}
	waitForGatewayResourceVersion(t, cacheClient, client.ObjectKeyFromObject(gateway), gateway.ResourceVersion, false)
	if _, err := routeReconciler.Reconcile(t.Context(), routeRequest); err != nil {
		t.Fatalf("HTTPRoute-triggered complete graph: %v", err)
	}
	if len(provider.Calls) != 2 || !reflect.DeepEqual(provider.Calls[0], provider.Calls[1]) {
		t.Fatalf("writer triggers produced different graphs: %#v", provider.Calls)
	}
	if len(provider.Calls[0].Routes) != 1 || provider.Calls[0].Gateway.Disposition != cloud.GraphEnsure || provider.Calls[0].Routes[0].Disposition != cloud.GraphEnsure {
		t.Fatalf("writer did not build complete graph: %#v", provider.Calls[0])
	}
	if err := apiClient.Get(t.Context(), routeKey, route); err != nil {
		t.Fatal(err)
	}
	if err := apiClient.Delete(t.Context(), route); err != nil {
		t.Fatal(err)
	}
	waitForEnvtest(t, func(ctx context.Context) (bool, error) {
		cached := &gatewayv1.HTTPRoute{}
		err := cacheClient.Get(ctx, routeKey, cached)
		return err == nil && !cached.DeletionTimestamp.IsZero(), client.IgnoreNotFound(err)
	})
	if _, err := routeReconciler.Reconcile(t.Context(), routeRequest); err != nil {
		t.Fatalf("checkpoint route deletion: %v", err)
	}
	if err := apiClient.Get(t.Context(), routeKey, route); err != nil {
		t.Fatal(err)
	}
	waitForEnvtest(t, func(ctx context.Context) (bool, error) {
		cached := &gatewayv1.HTTPRoute{}
		err := cacheClient.Get(ctx, routeKey, cached)
		return err == nil && cached.ResourceVersion == route.ResourceVersion, client.IgnoreNotFound(err)
	})
	if _, err := routeReconciler.Reconcile(t.Context(), routeRequest); err != nil {
		t.Fatalf("finalize bound route: %v", err)
	}
	waitForEnvtest(t, func(ctx context.Context) (bool, error) {
		err := apiClient.Get(ctx, routeKey, &gatewayv1.HTTPRoute{})
		return apierrors.IsNotFound(err), client.IgnoreNotFound(err)
	})
}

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

package controller

import (
	"context"
	"fmt"
	"sort"

	configv1alpha1 "github.com/gateway-api-openstack/gateway-api-openstack/api/v1alpha1"
	"github.com/gateway-api-openstack/gateway-api-openstack/internal/controller/model"
	discoveryv1 "k8s.io/api/discovery/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
)

const (
	// IndexGatewayClassByController indexes GatewayClasses by controller name.
	IndexGatewayClassByController = "spec.controllerName"
	// IndexGatewayClassByParameters indexes exact supported class parameter references.
	IndexGatewayClassByParameters = "spec.openStackParameters"
	// IndexGatewayByClass indexes Gateways by GatewayClass name.
	IndexGatewayByClass = "spec.gatewayClassName"
	// IndexGatewayByCertificateSecret indexes normalized certificate references.
	IndexGatewayByCertificateSecret = "spec.certificateSecret"
	// IndexGatewayByCertificateNamespace indexes cross-namespace certificate references.
	IndexGatewayByCertificateNamespace = "spec.certificateNamespace"
	// IndexHTTPRouteByParentGateway indexes HTTPRoutes by parent Gateway key.
	IndexHTTPRouteByParentGateway = "spec.parentGateway"
	// IndexHTTPRouteByStatusGateway indexes HTTPRoutes by status parent Gateway key.
	IndexHTTPRouteByStatusGateway = "status.parentGateway"
	// IndexHTTPRouteByBackendService indexes HTTPRoutes by backend Service key.
	IndexHTTPRouteByBackendService = "spec.backendService"
	// IndexHTTPRouteByBackendNamespace indexes cross-namespace Service references.
	IndexHTTPRouteByBackendNamespace = "spec.backendNamespace"
	// IndexHTTPRouteByBoundGateway indexes HTTPRoutes by bound Gateway key.
	IndexHTTPRouteByBoundGateway = "metadata.boundGateway"
	// IndexHTTPRouteByBoundGatewayUID indexes HTTPRoutes by bound Gateway UID.
	IndexHTTPRouteByBoundGatewayUID = "metadata.boundGatewayUID"
	// IndexHTTPRouteByNodeBackend indexes routes that use Node backends.
	IndexHTTPRouteByNodeBackend = "spec.nodeBackend"
	// IndexEndpointSliceByService indexes EndpointSlices by Service key.
	IndexEndpointSliceByService = "metadata.service"
	// NodeBackendIndexValue is the field value for routes that use Node backends.
	NodeBackendIndexValue = "true"
)

type controllerFieldIndex struct {
	object  client.Object
	field   string
	extract client.IndexerFunc
}

// SetupIndexes registers the field indexes shared by the Gateway API
// reconcilers and their watch mappers.
func SetupIndexes(ctx context.Context, indexer client.FieldIndexer, config Config) error {
	for _, index := range controllerFieldIndexes(config) {
		if err := indexer.IndexField(ctx, index.object, index.field, index.extract); err != nil {
			return fmt.Errorf("register %q field index: %w", index.field, err)
		}
	}
	return nil
}

func controllerFieldIndexes(config Config) []controllerFieldIndex {
	return []controllerFieldIndex{
		{object: &gatewayv1.GatewayClass{}, field: IndexGatewayClassByParameters, extract: gatewayClassParametersKeys},
		{object: &gatewayv1.Gateway{}, field: IndexGatewayByCertificateSecret, extract: gatewayCertificateSecretKeys},
		{object: &gatewayv1.Gateway{}, field: IndexGatewayByCertificateNamespace, extract: gatewayCertificateNamespaceKeys},
		{
			object: &gatewayv1.GatewayClass{},
			field:  IndexGatewayClassByController,
			extract: func(object client.Object) []string {
				gatewayClass, ok := object.(*gatewayv1.GatewayClass)
				if !ok || gatewayClass.Spec.ControllerName == "" {
					return nil
				}
				return []string{string(gatewayClass.Spec.ControllerName)}
			},
		},
		{
			object: &gatewayv1.Gateway{},
			field:  IndexGatewayByClass,
			extract: func(object client.Object) []string {
				gateway, ok := object.(*gatewayv1.Gateway)
				if !ok || gateway.Spec.GatewayClassName == "" {
					return nil
				}
				return []string{string(gateway.Spec.GatewayClassName)}
			},
		},
		{
			object: &gatewayv1.HTTPRoute{},
			field:  IndexHTTPRouteByParentGateway,
			extract: func(object client.Object) []string {
				route, ok := object.(*gatewayv1.HTTPRoute)
				if !ok {
					return nil
				}
				return ParentGatewayKeys(route)
			},
		},
		{
			object: &gatewayv1.HTTPRoute{},
			field:  IndexHTTPRouteByStatusGateway,
			extract: func(object client.Object) []string {
				route, ok := object.(*gatewayv1.HTTPRoute)
				if !ok {
					return nil
				}
				return statusParentGatewayKeys(config, route)
			},
		},
		{
			object: &gatewayv1.HTTPRoute{},
			field:  IndexHTTPRouteByBackendService,
			extract: func(object client.Object) []string {
				route, ok := object.(*gatewayv1.HTTPRoute)
				if !ok {
					return nil
				}
				return backendServiceKeys(route)
			},
		},
		{
			object:  &gatewayv1.HTTPRoute{},
			field:   IndexHTTPRouteByBackendNamespace,
			extract: backendNamespaceKeys,
		},
		{
			object: &gatewayv1.HTTPRoute{},
			field:  IndexHTTPRouteByBoundGateway,
			extract: func(object client.Object) []string {
				route, ok := object.(*gatewayv1.HTTPRoute)
				if !ok {
					return nil
				}
				return boundGatewayKeys(config, route)
			},
		},
		{
			object: &gatewayv1.HTTPRoute{},
			field:  IndexHTTPRouteByBoundGatewayUID,
			extract: func(object client.Object) []string {
				route, ok := object.(*gatewayv1.HTTPRoute)
				if !ok {
					return nil
				}
				bindings, err := StoredRouteBindings(config, route)
				if err != nil {
					return nil
				}
				var keys []string
				for _, binding := range bindings {
					keys = append(keys, binding.Identity.GatewayUID)
				}
				return keys
			},
		},
		{
			object: &gatewayv1.HTTPRoute{},
			field:  IndexHTTPRouteByNodeBackend,
			extract: func(object client.Object) []string {
				route, ok := object.(*gatewayv1.HTTPRoute)
				if !ok || !hasCoreServiceBackend(route) {
					return nil
				}
				return []string{NodeBackendIndexValue}
			},
		},
		{
			object: &discoveryv1.EndpointSlice{},
			field:  IndexEndpointSliceByService,
			extract: func(object client.Object) []string {
				endpointSlice, ok := object.(*discoveryv1.EndpointSlice)
				if !ok {
					return nil
				}
				serviceName := endpointSlice.Labels[discoveryv1.LabelServiceName]
				if endpointSlice.Namespace == "" || serviceName == "" {
					return nil
				}
				return []string{ObjectKeyString(types.NamespacedName{
					Namespace: endpointSlice.Namespace,
					Name:      serviceName,
				})}
			},
		},
	}
}

func gatewayCertificateSecretKeys(object client.Object) []string {
	keys := make(map[string]struct{})
	for _, key := range gatewayCertificateReferences(object) {
		keys[ObjectKeyString(key)] = struct{}{}
	}
	return sortedIndexKeys(keys)
}

func gatewayCertificateNamespaceKeys(object client.Object) []string {
	keys := make(map[string]struct{})
	for _, key := range gatewayCertificateReferences(object) {
		if key.Namespace != object.GetNamespace() {
			keys[key.Namespace] = struct{}{}
		}
	}
	return sortedIndexKeys(keys)
}

func gatewayCertificateReferences(object client.Object) []types.NamespacedName {
	gateway, ok := object.(*gatewayv1.Gateway)
	if !ok {
		return nil
	}
	var keys []types.NamespacedName
	for _, listener := range gateway.Spec.Listeners {
		if listener.Protocol != gatewayv1.HTTPSProtocolType || listener.TLS == nil {
			continue
		}
		for _, reference := range listener.TLS.CertificateRefs {
			key, supported := model.CertificateSecretReference(gateway.Namespace, reference)
			if supported && key.Namespace != "" && key.Name != "" {
				keys = append(keys, key)
			}
		}
	}
	return keys
}

// ObjectKeyString returns the stable namespace and name representation used by
// field indexes.
func ObjectKeyString(key types.NamespacedName) string {
	return key.String()
}

// ParentGatewayKeys returns the distinct Gateway keys referenced by an
// HTTPRoute, in deterministic order.
func ParentGatewayKeys(route *gatewayv1.HTTPRoute) []string {
	keys := make(map[string]struct{}, len(route.Spec.ParentRefs))
	for _, parent := range route.Spec.ParentRefs {
		if !IsGatewayParentRef(parent) || parent.Name == "" {
			continue
		}
		namespace := route.Namespace
		if parent.Namespace != nil {
			namespace = string(*parent.Namespace)
		}
		if namespace == "" {
			continue
		}
		keys[ObjectKeyString(types.NamespacedName{
			Namespace: namespace,
			Name:      string(parent.Name),
		})] = struct{}{}
	}
	return sortedIndexKeys(keys)
}

func statusParentGatewayKeys(config Config, route *gatewayv1.HTTPRoute) []string {
	keys := make(map[string]struct{}, len(route.Status.Parents))
	for _, parent := range route.Status.Parents {
		if parent.ControllerName != config.ControllerName || !IsGatewayParentRef(parent.ParentRef) || parent.ParentRef.Name == "" {
			continue
		}
		namespace := route.Namespace
		if parent.ParentRef.Namespace != nil {
			namespace = string(*parent.ParentRef.Namespace)
		}
		if namespace == "" {
			continue
		}
		keys[ObjectKeyString(types.NamespacedName{
			Namespace: namespace,
			Name:      string(parent.ParentRef.Name),
		})] = struct{}{}
	}
	return sortedIndexKeys(keys)
}

func backendServiceKeys(route *gatewayv1.HTTPRoute) []string {
	keys := make(map[string]struct{})
	for _, rule := range route.Spec.Rules {
		for _, backend := range rule.BackendRefs {
			key, supported := model.BackendServiceReference(route.Namespace, backend.BackendObjectReference)
			if supported && key.Namespace != "" && key.Name != "" {
				keys[ObjectKeyString(key)] = struct{}{}
			}
		}
	}
	return sortedIndexKeys(keys)
}

func backendNamespaceKeys(object client.Object) []string {
	route, ok := object.(*gatewayv1.HTTPRoute)
	if !ok {
		return nil
	}
	keys := make(map[string]struct{})
	for _, rule := range route.Spec.Rules {
		for _, backend := range rule.BackendRefs {
			key, supported := model.BackendServiceReference(route.Namespace, backend.BackendObjectReference)
			if supported && key.Namespace != "" && key.Name != "" && key.Namespace != route.Namespace {
				keys[key.Namespace] = struct{}{}
			}
		}
	}
	return sortedIndexKeys(keys)
}

func isCoreServiceBackend(backend gatewayv1.BackendObjectReference) bool {
	return (backend.Group == nil || *backend.Group == gatewayv1.Group("")) &&
		(backend.Kind == nil || *backend.Kind == gatewayv1.Kind("Service"))
}

func hasCoreServiceBackend(route *gatewayv1.HTTPRoute) bool {
	for _, rule := range route.Spec.Rules {
		for _, backend := range rule.BackendRefs {
			if isCoreServiceBackend(backend.BackendObjectReference) && ptr.Deref(backend.Weight, 1) > 0 {
				return true
			}
		}
	}
	return false
}

func boundGatewayKeys(config Config, route *gatewayv1.HTTPRoute) []string {
	bindings, err := StoredRouteBindings(config, route)
	if err != nil {
		return nil
	}
	keys := make(map[string]struct{}, len(bindings))
	for _, binding := range bindings {
		keys[ObjectKeyString(types.NamespacedName{Namespace: binding.Identity.GatewayNamespace, Name: binding.Identity.GatewayName})] = struct{}{}
	}
	return sortedIndexKeys(keys)
}

func sortedIndexKeys(keys map[string]struct{}) []string {
	if len(keys) == 0 {
		return nil
	}
	result := make([]string, 0, len(keys))
	for key := range keys {
		result = append(result, key)
	}
	sort.Strings(result)
	return result
}

func gatewayClassParametersKeys(object client.Object) []string {
	class, ok := object.(*gatewayv1.GatewayClass)
	if !ok || class.Spec.ParametersRef == nil {
		return nil
	}
	ref := class.Spec.ParametersRef
	if ref.Group != gatewayv1.Group(configv1alpha1.GroupName) || ref.Kind != gatewayv1.Kind(configv1alpha1.GatewayClassConfigKind) || ref.Namespace != nil || ref.Name == "" {
		return nil
	}
	return []string{ref.Name}
}

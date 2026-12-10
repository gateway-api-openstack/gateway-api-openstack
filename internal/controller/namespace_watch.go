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

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
)

// NamespaceSelectorConsumers finds Routes in a namespace and their parent Gateways
// whose listener selection can change when that namespace's labels change.
func NamespaceSelectorConsumers(ctx context.Context, reader client.Reader, object client.Object) ([]gatewayv1.HTTPRoute, []reconcile.Request) {
	namespace, ok := object.(*corev1.Namespace)
	if !ok {
		return nil, nil
	}
	var routes gatewayv1.HTTPRouteList
	// The cache's namespace index bounds this read to possible consumers of the
	// changed labels. Parent lookups then avoid scanning all Gateways.
	if err := reader.List(ctx, &routes, client.InNamespace(namespace.Name)); err != nil {
		log.FromContext(ctx).Error(err, "Could not list HTTPRoutes for Namespace", "namespace", namespace.Name)
		return nil, nil
	}
	gateways := make(map[types.NamespacedName]*gatewayv1.Gateway)
	keys := make(map[types.NamespacedName]struct{})
	var consumers []gatewayv1.HTTPRoute
	for _, route := range routes.Items {
		matched := false
		for _, parent := range route.Spec.ParentRefs {
			key, ok := parentGatewayKey(route.Namespace, parent)
			if !ok {
				continue
			}
			gateway, observed := gateways[key]
			if !observed {
				gateway = &gatewayv1.Gateway{}
				if err := reader.Get(ctx, key, gateway); err != nil {
					if !apierrors.IsNotFound(err) {
						log.FromContext(ctx).Error(err, "Could not get Gateway for Namespace", "gateway", key, "namespace", namespace.Name)
					}
					gateway = nil
				}
				gateways[key] = gateway
			}
			if gateway != nil && parentUsesNamespaceSelector(gateway, parent) {
				keys[key] = struct{}{}
				matched = true
			}
		}
		if matched {
			consumers = append(consumers, route)
		}
	}
	return consumers, SortedRequests(keys)
}

func parentUsesNamespaceSelector(gateway *gatewayv1.Gateway, parent gatewayv1.ParentReference) bool {
	for _, listener := range gateway.Spec.Listeners {
		if parent.SectionName != nil && *parent.SectionName != listener.Name || parent.Port != nil && *parent.Port != listener.Port {
			continue
		}
		allowed := listener.AllowedRoutes
		if allowed != nil && allowed.Namespaces != nil && allowed.Namespaces.From != nil && *allowed.Namespaces.From == gatewayv1.NamespacesFromSelector {
			return true
		}
	}
	return false
}

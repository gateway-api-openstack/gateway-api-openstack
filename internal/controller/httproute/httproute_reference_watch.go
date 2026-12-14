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

package httproute

import (
	"context"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"github.com/gateway-api-openstack/gateway-api-openstack/internal/controller"
)

func (r *Reconciler) enqueueHTTPRoutesForReferenceGrant(ctx context.Context, object client.Object) []reconcile.Request {
	grant, ok := object.(*gatewayv1.ReferenceGrant)
	if !ok {
		return nil
	}
	// Index the declared references, including denied and unresolved references,
	// so adding the first grant or revoking an existing grant wakes its consumers.
	var consumers []gatewayv1.HTTPRoute
	observed := make(map[types.NamespacedName]struct{})
	for _, from := range grant.Spec.From {
		if from.Group != gatewayv1.GroupName || from.Kind != "HTTPRoute" || string(from.Namespace) == grant.Namespace {
			continue
		}
		for _, to := range grant.Spec.To {
			if to.Group != "" || to.Kind != "Service" {
				continue
			}
			query := types.NamespacedName{Namespace: string(from.Namespace)}
			field, value := controller.IndexHTTPRouteByBackendNamespace, grant.Namespace
			if to.Name != nil {
				query.Name = string(*to.Name)
				field = controller.IndexHTTPRouteByBackendService
				value = controller.ObjectKeyString(types.NamespacedName{Namespace: grant.Namespace, Name: query.Name})
			}
			if _, found := observed[query]; found {
				continue
			}
			observed[query] = struct{}{}
			var routes gatewayv1.HTTPRouteList
			if err := r.List(ctx, &routes, client.InNamespace(query.Namespace), client.MatchingFields{field: value}); err != nil {
				log.FromContext(ctx).Error(err, "Could not list HTTPRoutes for ReferenceGrant", "referenceGrant", client.ObjectKeyFromObject(grant))
				continue
			}
			consumers = append(consumers, routes.Items...)
		}
	}
	return r.enqueueHTTPRouteConsumers(ctx, consumers)
}

func (r *Reconciler) enqueueHTTPRoutesForNamespace(ctx context.Context, object client.Object) []reconcile.Request {
	routes, _ := controller.NamespaceSelectorConsumers(ctx, r.Client, object)
	return r.enqueueHTTPRouteConsumers(ctx, routes)
}

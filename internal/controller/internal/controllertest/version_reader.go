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

package controllertest

import (
	"context"
	"sync/atomic"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
)

// VersionReader overrides the live GatewayClass or CRD bundle independently of the cache.
type VersionReader struct {
	client.Reader
	GatewayClass     *gatewayv1.GatewayClass
	MixedBundle      bool
	MixedBundleLists atomic.Int32
}

func (r *VersionReader) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if class, ok := obj.(*gatewayv1.GatewayClass); ok && r.GatewayClass != nil && key.Name == r.GatewayClass.Name {
		r.GatewayClass.DeepCopyInto(class)
		return nil
	}
	return r.Reader.Get(ctx, key, obj, opts...)
}

func (r *VersionReader) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	if !r.MixedBundle {
		return r.Reader.List(ctx, list, opts...)
	}
	switch typed := list.(type) {
	case *apiextensionsv1.CustomResourceDefinitionList:
		typed.Items = nil
		for _, crd := range MixedGatewayAPICRDs() {
			typed.Items = append(typed.Items, *crd.(*apiextensionsv1.CustomResourceDefinition))
		}
	case *metav1.PartialObjectMetadataList:
		if typed.GroupVersionKind() != apiextensionsv1.SchemeGroupVersion.WithKind("CustomResourceDefinitionList") {
			return r.Reader.List(ctx, list, opts...)
		}
		typed.Items = nil
		for _, crd := range MixedGatewayAPICRDs() {
			typed.Items = append(typed.Items, metav1.PartialObjectMetadata{ObjectMeta: crd.(*apiextensionsv1.CustomResourceDefinition).ObjectMeta})
		}
	default:
		return r.Reader.List(ctx, list, opts...)
	}
	r.MixedBundleLists.Add(1)
	return nil
}

// GatewayClassAfterFirstRead serves the replacement class after the first matching read.
type GatewayClassAfterFirstRead struct {
	client.Reader
	GatewayClass *gatewayv1.GatewayClass
	seen         atomic.Bool
}

func (r *GatewayClassAfterFirstRead) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if class, ok := obj.(*gatewayv1.GatewayClass); ok && key.Name == r.GatewayClass.Name && r.seen.Swap(true) {
		r.GatewayClass.DeepCopyInto(class)
		return nil
	}
	return r.Reader.Get(ctx, key, obj, opts...)
}

// GatewayAfterFirstRead serves the replacement Gateway after the first matching read.
type GatewayAfterFirstRead struct {
	client.Reader
	Gateway *gatewayv1.Gateway
	seen    atomic.Bool
}

func (r *GatewayAfterFirstRead) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if gateway, ok := obj.(*gatewayv1.Gateway); ok && key == client.ObjectKeyFromObject(r.Gateway) && r.seen.Swap(true) {
		r.Gateway.DeepCopyInto(gateway)
		return nil
	}
	return r.Reader.Get(ctx, key, obj, opts...)
}
